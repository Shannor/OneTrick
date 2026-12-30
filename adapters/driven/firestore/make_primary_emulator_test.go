package firestore

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"os"
	"slices"
	"testing"
	"time"

	"oneTrick/core/domain"
	"oneTrick/core/gamemode"
	"oneTrick/core/snapshot"
	"oneTrick/core/stats"

	"cloud.google.com/go/firestore"
	firestorepb "cloud.google.com/go/firestore/apiv1/firestorepb"
	"google.golang.org/api/option"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

func TestFirestoreEmulatorMakePrimary(t *testing.T) {
	host := os.Getenv("FIRESTORE_EMULATOR_HOST")
	if host == "" {
		t.Skip("FIRESTORE_EMULATOR_HOST is required")
	}
	ctx := t.Context()
	db, err := firestore.NewClient(ctx, "gruntt-destiny-test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	col := db.Collection(snapshotsCollection)
	oldRef, newRef, siblingRef := col.NewDoc(), col.NewDoc(), col.NewDoc()
	characterID := oldRef.ID
	removeOnCleanup := func(ref *firestore.DocumentRef) {
		t.Cleanup(func() { _, _ = ref.Delete(context.Background()) })
	}
	metricsRef := snapshotMetricsRef(db, characterID)
	removeOnCleanup(metricsRef)
	now := time.Now().UTC().Truncate(time.Second)
	mergedAt := now.Add(-time.Hour)
	seedSnapshot := func(ref *firestore.DocumentRef, fields map[string]any) time.Time {
		t.Helper()
		removeOnCleanup(ref)
		fields["userId"] = "make-primary-test"
		fields["characterId"] = characterID
		write, err := ref.Set(ctx, fields)
		if err != nil {
			t.Fatal(err)
		}
		return write.UpdateTime
	}
	oldRevision := seedSnapshot(oldRef, map[string]any{"mergedFromIds": []string{newRef.ID, siblingRef.ID}})
	newRevision := seedSnapshot(newRef, map[string]any{
		"mergedIntoId": oldRef.ID, "mergedAt": mergedAt, "isFocused": true, "focusedAt": mergedAt,
	})
	siblingRevision := seedSnapshot(siblingRef, map[string]any{"mergedIntoId": oldRef.ID, "mergedAt": mergedAt})
	getDoc := func(ref *firestore.DocumentRef) *firestore.DocumentSnapshot {
		t.Helper()
		doc, err := ref.Get(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return doc
	}

	snapStore := NewSnapshotStore(db)
	batch := snapshot.MakePrimaryBatchWrite{
		NewPrimaryID: newRef.ID, NewPrimaryRevision: newRevision,
		OldPrimaryID: oldRef.ID, OldPrimaryRevision: oldRevision,
		MergedFromIDs: []string{oldRef.ID, siblingRef.ID},
		Siblings:      []snapshot.MakePrimarySiblingWrite{{ID: siblingRef.ID, Revision: siblingRevision.Add(-time.Second)}},
		UpdatedAt:     now,
	}
	if err := snapStore.ApplyMakePrimaryBatch(ctx, batch); !errors.Is(err, domain.ErrSnapshotRevisionConflict) {
		t.Fatalf("stale sibling revision: got %v, want revision conflict", err)
	}
	for ref, revision := range map[*firestore.DocumentRef]time.Time{oldRef: oldRevision, newRef: newRevision, siblingRef: siblingRevision} {
		if got := getDoc(ref).UpdateTime; !got.Equal(revision) {
			t.Fatalf("stale batch changed snapshot %s: revision = %v, want %v", ref.ID, got, revision)
		}
	}

	aggStore, statsStore := NewSnapshotMetricsStores(db, SnapshotMetricsConfig{})
	type match struct {
		ref          *firestore.DocumentRef
		original     string
		wantOriginal string
	}
	aggs := db.Collection(aggregatesCollection)
	matches := []match{
		{ref: aggs.NewDoc(), wantOriginal: oldRef.ID},
		{ref: aggs.NewDoc(), original: newRef.ID},
		{ref: aggs.NewDoc(), original: siblingRef.ID, wantOriginal: siblingRef.ID},
	}
	for _, match := range matches {
		removeOnCleanup(match.ref)
		agg := domain.Aggregate{
			ID: match.ref.ID, ActivityID: match.ref.ID,
			ActivityDetails: domain.ActivityInfo{InstanceID: match.ref.ID, Period: mergedAt, EstimatedGameMode: gamemode.IronBanner},
			CharacterIDs:    []string{characterID},
			SnapshotIDs:     []string{oldRef.ID},
			SnapshotLinks: map[string]domain.SnapshotLink{
				characterID: {CharacterID: characterID, SnapshotID: oldRef.ID, OriginalSnapshotID: match.original},
			},
			Performance: map[string]domain.Performance{characterID: {PlayerStats: domain.PlayerStats{
				Kills:    domain.StatValuePair{Value: 7, Present: true},
				Deaths:   domain.StatValuePair{Value: 3, Present: true},
				Assists:  domain.StatValuePair{Value: 2, Present: true},
				Standing: domain.StatValuePair{Value: 0, Present: true},
			}}},
		}
		if _, err := match.ref.Set(ctx, toAggregateDoc(agg)); err != nil {
			t.Fatal(err)
		}
	}
	wantTotals := stats.SnapshotMatchTotals{Games: 3, Kills: 21, Deaths: 9, Assists: 6, Wins: 3}
	assertPersistedTotals := func(want map[string]stats.SnapshotMatchTotals) {
		t.Helper()
		stored, err := readSnapshotMetricsDoc(getDoc(metricsRef))
		if err != nil {
			t.Fatal(err)
		}
		got, err := stored.decodeTotals()
		if err != nil {
			t.Fatal(err)
		}
		for _, mode := range []string{"", gamemode.IronBanner} {
			if !maps.Equal(got[mode], want) {
				t.Fatalf("persisted totals for mode %q = %v, want %v", mode, got[mode], want)
			}
		}
	}
	if _, err := statsStore.GetSnapshotMatchTotals(ctx, characterID, ""); err != nil {
		t.Fatal(err)
	}
	assertPersistedTotals(map[string]stats.SnapshotMatchTotals{oldRef.ID: wantTotals})

	batch.Siblings[0].Revision = siblingRevision
	if err := snapStore.ApplyMakePrimaryBatch(ctx, batch); err != nil {
		t.Fatal(err)
	}
	promoted := getDoc(newRef).Data()
	if _, exists := promoted["focusedAt"]; exists || promoted["isFocused"] != false {
		t.Fatalf("promoted snapshot retained stale focus: %v", promoted)
	}
	promotedSnapshot, err := snapStore.Get(ctx, newRef.ID)
	if err != nil || promotedSnapshot.IsArchived() || !slices.Equal(promotedSnapshot.MergedFromIDs, batch.MergedFromIDs) {
		t.Fatalf("unexpected promoted snapshot: %+v, %v", promotedSnapshot, err)
	}
	archived, err := snapStore.Get(ctx, oldRef.ID)
	if err != nil || archived.MergedIntoID != newRef.ID || archived.MergedAt == nil || !archived.MergedAt.Equal(now) || len(archived.MergedFromIDs) != 0 {
		t.Fatalf("unexpected archived primary: %+v, %v", archived, err)
	}
	sibling, err := snapStore.Get(ctx, siblingRef.ID)
	if err != nil || sibling.MergedIntoID != newRef.ID || sibling.MergedAt == nil || !sibling.MergedAt.Equal(mergedAt) {
		t.Fatalf("unexpected sibling after promotion: %+v, %v", sibling, err)
	}

	if !t.Run("query stream fails before any updates", func(t *testing.T) {
		// Supply a connection explicitly so the emulator setting does not override it.
		t.Setenv("FIRESTORE_EMULATOR_HOST", "")
		queryFailure := errors.New("injected rebind query failure")
		conn, err := grpc.NewClient(host,
			grpc.WithTransportCredentials(insecure.NewCredentials()),
			grpc.WithStreamInterceptor(func(ctx context.Context, desc *grpc.StreamDesc, conn *grpc.ClientConn,
				method string, streamer grpc.Streamer, opts ...grpc.CallOption) (grpc.ClientStream, error) {
				stream, err := streamer(ctx, desc, conn, method, opts...)
				if err == nil && method == "/google.firestore.v1.Firestore/RunQuery" {
					stream = &failAfterFirstQueryDocument{ClientStream: stream, err: queryFailure}
				}
				return stream, err
			}),
		)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		ctx := t.Context()
		failingDB, err := firestore.NewClient(ctx, "gruntt-destiny-test", option.WithGRPCConn(conn))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = failingDB.Close() })
		failingStore, _ := NewSnapshotMetricsStores(failingDB, SnapshotMetricsConfig{})
		updated, err := failingStore.RebindSnapshotLinksForMakePrimary(ctx, characterID, oldRef.ID, newRef.ID)
		if updated != 0 || !errors.Is(err, queryFailure) {
			t.Fatalf("interrupted rebind updated %d aggregates, %v, want 0 and %v", updated, err, queryFailure)
		}
	}) {
		return
	}
	assertPersistedTotals(map[string]stats.SnapshotMatchTotals{oldRef.ID: wantTotals})

	// Preserve the revisions of the documents that contain the links, IDs, and totals.
	unchanged := map[*firestore.DocumentRef]time.Time{metricsRef: getDoc(metricsRef).UpdateTime}
	for _, match := range matches {
		unchanged[match.ref] = getDoc(match.ref).UpdateTime
	}
	for _, tc := range []struct {
		name    string
		ref     *firestore.DocumentRef
		updates []firestore.Update
	}{
		{name: "missing new primary", ref: newRef},
		{name: "missing old primary", ref: oldRef},
		{
			name:    "delete-fenced new primary",
			ref:     newRef,
			updates: []firestore.Update{{Path: "deletingUntil", Value: now.Add(time.Hour)}},
		},
	} {
		original := getDoc(tc.ref).Data()
		if !t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			t.Cleanup(func() {
				if _, err := tc.ref.Set(context.Background(), original); err != nil {
					t.Errorf("restore snapshot %s: %v", tc.ref.ID, err)
				}
			})
			if len(tc.updates) == 0 {
				if _, err := tc.ref.Delete(ctx); err != nil {
					t.Fatal(err)
				}
			} else if _, err := tc.ref.Update(ctx, tc.updates); err != nil {
				t.Fatal(err)
			}
			if updated, err := aggStore.RebindSnapshotLinksForMakePrimary(ctx, characterID, oldRef.ID, newRef.ID); err != nil || updated != 0 {
				t.Fatalf("rebind updated %d aggregates, %v, want 0 and nil", updated, err)
			}
			for ref, revision := range unchanged {
				doc, err := ref.Get(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if !doc.UpdateTime.Equal(revision) {
					t.Errorf("rebind changed %s: revision = %v, want %v", ref.Path, doc.UpdateTime, revision)
				}
			}
		}) {
			return
		}
	}

	if updated, err := aggStore.RebindSnapshotLinksForMakePrimary(ctx, characterID, oldRef.ID, newRef.ID); err != nil || updated != len(matches) {
		t.Fatalf("rebind retry updated %d aggregates, %v, want %d", updated, err, len(matches))
	}
	for _, match := range matches {
		agg, err := decodeAggregateDoc(getDoc(match.ref))
		if err != nil {
			t.Fatal(err)
		}
		link := agg.SnapshotLinks[characterID]
		if !slices.Equal(agg.SnapshotIDs, []string{newRef.ID}) || link.SnapshotID != newRef.ID || link.OriginalSnapshotID != match.wantOriginal {
			t.Fatalf("aggregate %s: snapshot IDs = %v, link = %+v, want destination %s and original %q", agg.ID, agg.SnapshotIDs, link, newRef.ID, match.wantOriginal)
		}
	}
	assertPersistedTotals(map[string]stats.SnapshotMatchTotals{newRef.ID: wantTotals})

	if updated, err := aggStore.RebindSnapshotLinksForMakePrimary(ctx, characterID, oldRef.ID, newRef.ID); err != nil || updated != 0 {
		t.Fatalf("repeated rebind updated %d aggregates, %v, want 0", updated, err)
	}
	assertPersistedTotals(map[string]stats.SnapshotMatchTotals{newRef.ID: wantTotals})
}

type failAfterFirstQueryDocument struct {
	grpc.ClientStream
	receivedDocument bool
	err              error
}

func (s *failAfterFirstQueryDocument) RecvMsg(message any) error {
	if s.receivedDocument {
		return s.err
	}
	if err := s.ClientStream.RecvMsg(message); err != nil {
		return err
	}
	s.receivedDocument = message.(*firestorepb.RunQueryResponse).GetDocument() != nil
	return nil
}

func TestFirestoreEmulatorMakePrimaryBatchPreconditions(t *testing.T) {
	if os.Getenv("FIRESTORE_EMULATOR_HOST") == "" {
		t.Skip("FIRESTORE_EMULATOR_HOST is required")
	}
	db, err := firestore.NewClient(t.Context(), "gruntt-destiny-test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	store := NewSnapshotStore(db)
	col := db.Collection(snapshotsCollection)
	now := time.Now().UTC().Truncate(time.Second)
	focusedAt := now.Add(-time.Hour)
	const unrelatedID = "unrelated-snapshot"
	for _, tc := range []struct {
		name           string
		oldMergedInto  string
		newMergedInto  string
		sibMergedInto  string
		oldDeleteFence time.Time
		newDeleteFence time.Time
		sibDeleteFence time.Time
		wantErr        error
	}{
		{name: "transfer focus"},
		{name: "delete-fenced old primary", oldDeleteFence: now.Add(time.Minute), wantErr: domain.ErrSnapshotRevisionConflict},
		{name: "delete-fenced new primary", newDeleteFence: now.Add(time.Minute), wantErr: domain.ErrSnapshotNotFound},
		{name: "delete-fenced sibling", sibDeleteFence: now.Add(time.Minute), wantErr: domain.ErrSnapshotRevisionConflict},
		{name: "archived old primary", oldMergedInto: unrelatedID, wantErr: domain.ErrSnapshotRevisionConflict},
		{name: "misdirected new primary", newMergedInto: unrelatedID, wantErr: domain.ErrSnapshotRevisionConflict},
		{name: "misdirected sibling", sibMergedInto: unrelatedID, wantErr: domain.ErrSnapshotRevisionConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			oldRef, newRef, siblingRef := col.NewDoc(), col.NewDoc(), col.NewDoc()
			seed := func(ref *firestore.DocumentRef, fields map[string]any) time.Time {
				t.Helper()
				t.Cleanup(func() { _, _ = ref.Delete(context.Background()) })
				write, err := ref.Set(ctx, fields)
				if err != nil {
					t.Fatal(err)
				}
				return write.UpdateTime
			}
			oldRevision := seed(oldRef, map[string]any{
				"mergedIntoId": tc.oldMergedInto, "mergedFromIds": []string{newRef.ID, siblingRef.ID},
				"isFocused": true, "focusedAt": focusedAt, "deletingUntil": tc.oldDeleteFence,
			})
			newRevision := seed(newRef, map[string]any{
				"mergedIntoId": cmp.Or(tc.newMergedInto, oldRef.ID), "mergedAt": focusedAt, "deletingUntil": tc.newDeleteFence,
			})
			siblingRevision := seed(siblingRef, map[string]any{
				"mergedIntoId": cmp.Or(tc.sibMergedInto, oldRef.ID), "mergedAt": focusedAt, "deletingUntil": tc.sibDeleteFence,
			})
			batch := snapshot.MakePrimaryBatchWrite{
				NewPrimaryID: newRef.ID, NewPrimaryRevision: newRevision,
				OldPrimaryID: oldRef.ID, OldPrimaryRevision: oldRevision,
				MergedFromIDs: []string{oldRef.ID, siblingRef.ID},
				Siblings:      []snapshot.MakePrimarySiblingWrite{{ID: siblingRef.ID, Revision: siblingRevision}},
				TransferFocus: true, FocusedAt: new(focusedAt), UpdatedAt: now,
			}
			if err := store.ApplyMakePrimaryBatch(ctx, batch); !errors.Is(err, tc.wantErr) {
				t.Fatalf("ApplyMakePrimaryBatch error = %v, want %v", err, tc.wantErr)
			}
			getDoc := func(ref *firestore.DocumentRef) *firestore.DocumentSnapshot {
				t.Helper()
				doc, err := ref.Get(ctx)
				if err != nil {
					t.Fatal(err)
				}
				return doc
			}
			if tc.wantErr != nil {
				for ref, revision := range map[*firestore.DocumentRef]time.Time{
					oldRef: oldRevision, newRef: newRevision, siblingRef: siblingRevision,
				} {
					if got := getDoc(ref).UpdateTime; !got.Equal(revision) {
						t.Errorf("snapshot %s revision = %v, want unchanged revision %v", ref.ID, got, revision)
					}
				}
				return
			}

			promoted := getDoc(newRef).Data()
			if got, ok := promoted["focusedAt"].(time.Time); promoted["isFocused"] != true || !ok || !got.Equal(focusedAt) {
				t.Errorf("promoted snapshot focus = %v at %v, want true at %v", promoted["isFocused"], promoted["focusedAt"], focusedAt)
			}
			archived := getDoc(oldRef).Data()
			if _, exists := archived["focusedAt"]; archived["isFocused"] != false || exists {
				t.Errorf("archived snapshot focus = %v at %v, want false and no timestamp", archived["isFocused"], archived["focusedAt"])
			}
		})
	}
}
