package firestore

import (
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
)

func TestFirestoreEmulatorMakePrimary(t *testing.T) {
	if os.Getenv("FIRESTORE_EMULATOR_HOST") == "" {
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
	removeOnCleanup(snapshotMetricsRef(db, characterID))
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
	assertTotals := func(snapshotID string) {
		t.Helper()
		got, err := statsStore.GetSnapshotMatchTotals(ctx, characterID, "")
		if err != nil || !maps.Equal(got, map[string]stats.SnapshotMatchTotals{snapshotID: wantTotals}) {
			t.Fatalf("totals = %v, %v, want %+v on %s", got, err, wantTotals, snapshotID)
		}
	}
	assertTotals(oldRef.ID)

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

	if updated, err := aggStore.RebindSnapshotLinksForMakePrimary(ctx, characterID, oldRef.ID, newRef.ID); err != nil || updated != len(matches) {
		t.Fatalf("rebind updated %d aggregates, %v, want %d", updated, err, len(matches))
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
	assertTotals(newRef.ID)

	if updated, err := aggStore.RebindSnapshotLinksForMakePrimary(ctx, characterID, oldRef.ID, newRef.ID); err != nil || updated != 0 {
		t.Fatalf("repeated rebind updated %d aggregates, %v, want 0", updated, err)
	}
	assertTotals(newRef.ID)
}
