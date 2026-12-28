package firestore

import (
	"context"
	"os"
	"slices"
	"testing"
	"time"

	"oneTrick/core/domain"
	"oneTrick/core/gamemode"

	"cloud.google.com/go/firestore"
)

func TestFirestoreEmulatorAggregateSnapshotStateGuards(t *testing.T) {
	if os.Getenv("FIRESTORE_EMULATOR_HOST") == "" {
		t.Skip("FIRESTORE_EMULATOR_HOST is required")
	}
	ctx := t.Context()
	db, err := firestore.NewClient(ctx, "gruntt-destiny-test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	prefix := "ot200-" + db.Collection(snapshotsCollection).NewDoc().ID
	userID := prefix + "-user"
	charID := prefix + "-char"
	otherCharID := prefix + "-other-char"
	snapA := prefix + "-snap-a"
	snapB := prefix + "-snap-b"
	sesID := prefix + "-ses-1"
	now := time.Now().UTC().Truncate(time.Second)

	staleRebindAgg := prefix + "-agg-rebind"
	staleCreateAgg := prefix + "-agg-create"
	staleMergeAgg := prefix + "-agg-merge"
	sharedMergeAgg := prefix + "-agg-shared"

	t.Cleanup(func() {
		cleanupCtx := context.Background()
		for _, id := range []string{snapA, snapB} {
			_, _ = db.Collection(snapshotsCollection).Doc(id).Delete(cleanupCtx)
		}
		for _, id := range []string{staleRebindAgg, staleCreateAgg, staleMergeAgg, sharedMergeAgg} {
			_, _ = db.Collection(aggregatesCollection).Doc(id).Delete(cleanupCtx)
		}
		_, _ = snapshotMetricsRef(db, charID).Delete(cleanupCtx)
		_, _ = snapshotMetricsRef(db, otherCharID).Delete(cleanupCtx)
	})

	aggStore, _ := NewSnapshotMetricsStores(db, SnapshotMetricsConfig{})
	for _, s := range []domain.CharacterSnapshot{
		{ID: snapA, UserID: userID, CharacterID: charID},
		{ID: snapB, UserID: userID, CharacterID: charID},
	} {
		if _, err := db.Collection(snapshotsCollection).Doc(s.ID).Set(ctx, toSnapshotDoc(s)); err != nil {
			t.Fatal(err)
		}
	}

	makePerf := func(kills float64) domain.Performance {
		return domain.Performance{
			PlayerStats: domain.PlayerStats{
				Kills:    domain.StatValuePair{Value: kills, Present: true},
				Deaths:   domain.StatValuePair{Value: 2, Present: true},
				Assists:  domain.StatValuePair{Value: 1, Present: true},
				Standing: domain.StatValuePair{Value: 0, Present: true},
			},
		}
	}

	if _, err := db.Collection(aggregatesCollection).Doc(staleRebindAgg).Set(ctx, toAggregateDoc(domain.Aggregate{
		ID:              staleRebindAgg,
		ActivityID:      staleRebindAgg,
		ActivityDetails: domain.ActivityInfo{InstanceID: staleRebindAgg, EstimatedGameMode: gamemode.IronBanner, Period: now},
		CharacterIDs:    []string{charID},
		SnapshotIDs:     []string{snapA},
		SnapshotLinks: map[string]domain.SnapshotLink{
			charID: {CharacterID: charID, SnapshotID: snapA, ConfidenceLevel: domain.ConfidenceHigh, ConfidenceSource: domain.ConfidenceSourceSystem, CreatedAt: now},
		},
		Performance: map[string]domain.Performance{charID: makePerf(5)},
	})); err != nil {
		t.Fatal(err)
	}
	if updated, err := aggStore.RebindSnapshotLinks(ctx, charID, []string{snapA}, snapB); err != nil || updated != 0 {
		t.Fatalf("expected stale RebindSnapshotLinks to skip active A, got updated=%d err=%v", updated, err)
	}

	created, err := aggStore.Create(ctx, domain.Aggregate{
		ID:              staleCreateAgg,
		ActivityID:      staleCreateAgg,
		ActivityDetails: domain.ActivityInfo{InstanceID: staleCreateAgg, EstimatedGameMode: gamemode.IronBanner, Period: now},
		CharacterIDs:    []string{charID},
		SessionIDs:      []string{sesID},
		SnapshotIDs:     []string{snapB},
		SnapshotLinks: map[string]domain.SnapshotLink{
			charID: {CharacterID: charID, SnapshotID: snapB, OriginalSnapshotID: snapA, SessionID: sesID, ConfidenceLevel: domain.ConfidenceHigh, ConfidenceSource: domain.ConfidenceSourceSystem, CreatedAt: now},
		},
		Performance: map[string]domain.Performance{charID: makePerf(6)},
	})
	if err != nil {
		t.Fatalf("stale Create failed: %v", err)
	}
	if link := created.SnapshotLinks[charID]; link.SnapshotID != snapA || link.OriginalSnapshotID != "" || !slices.Equal(created.SnapshotIDs, []string{snapA}) {
		t.Fatalf("expected stale Create rewritten to A, got ids=%v link=%+v", created.SnapshotIDs, link)
	}

	if _, err := db.Collection(aggregatesCollection).Doc(staleMergeAgg).Set(ctx, toAggregateDoc(domain.Aggregate{
		ID:              staleMergeAgg,
		ActivityID:      staleMergeAgg,
		ActivityDetails: domain.ActivityInfo{InstanceID: staleMergeAgg, EstimatedGameMode: gamemode.IronBanner, Period: now},
		CharacterIDs:    []string{charID},
		SnapshotIDs:     []string{snapB},
		SnapshotLinks: map[string]domain.SnapshotLink{
			charID: {CharacterID: charID, SnapshotID: snapB, OriginalSnapshotID: snapA, ConfidenceLevel: domain.ConfidenceHigh, ConfidenceSource: domain.ConfidenceSourceSystem, CreatedAt: now, DisplayName: "Guardian#1234"},
		},
		Performance: map[string]domain.Performance{charID: makePerf(5)},
	})); err != nil {
		t.Fatal(err)
	}
	if _, _, err := aggStore.MergeSessionActivity(ctx, staleMergeAgg, charID, domain.SnapshotLink{
		CharacterID: charID, SnapshotID: snapB, OriginalSnapshotID: snapA, ConfidenceLevel: domain.ConfidenceHigh, ConfidenceSource: domain.ConfidenceSourceSystem, CreatedAt: now,
	}, makePerf(5), []string{sesID}, []string{snapB}, []string{charID}, gamemode.IronBanner); err != nil {
		t.Fatalf("stale MergeSessionActivity failed: %v", err)
	}
	mergedDoc, err := db.Collection(aggregatesCollection).Doc(staleMergeAgg).Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	mergedAgg, err := decodeAggregateDoc(mergedDoc)
	if err != nil {
		t.Fatal(err)
	}
	if link := mergedAgg.SnapshotLinks[charID]; link.SnapshotID != snapA || link.OriginalSnapshotID != "" || link.DisplayName != "Guardian#1234" || !slices.Equal(mergedAgg.SnapshotIDs, []string{snapA}) {
		t.Fatalf("unexpected single-char MergeSessionActivity result: ids=%v link=%+v", mergedAgg.SnapshotIDs, link)
	}
	rawLink := mergedDoc.Data()["snapshotLinks"].(map[string]any)[charID].(map[string]any)
	if _, hasOrig := rawLink["originalSnapshotId"]; hasOrig {
		t.Fatalf("expected originalSnapshotId deleted, got %v", rawLink)
	}

	if _, err := db.Collection(aggregatesCollection).Doc(sharedMergeAgg).Set(ctx, toAggregateDoc(domain.Aggregate{
		ID:              sharedMergeAgg,
		ActivityID:      sharedMergeAgg,
		ActivityDetails: domain.ActivityInfo{InstanceID: sharedMergeAgg, EstimatedGameMode: gamemode.IronBanner, Period: now},
		CharacterIDs:    []string{charID, otherCharID},
		SnapshotIDs:     []string{snapB},
		SnapshotLinks: map[string]domain.SnapshotLink{
			charID:      {CharacterID: charID, SnapshotID: snapB, OriginalSnapshotID: snapA, ConfidenceLevel: domain.ConfidenceHigh, ConfidenceSource: domain.ConfidenceSourceSystem, CreatedAt: now},
			otherCharID: {CharacterID: otherCharID, SnapshotID: snapB, ConfidenceLevel: domain.ConfidenceHigh, ConfidenceSource: domain.ConfidenceSourceSystem, CreatedAt: now},
		},
		Performance: map[string]domain.Performance{charID: makePerf(5), otherCharID: makePerf(4)},
	})); err != nil {
		t.Fatal(err)
	}
	if _, _, err := aggStore.MergeSessionActivity(ctx, sharedMergeAgg, charID, domain.SnapshotLink{
		CharacterID: charID, SnapshotID: snapB, OriginalSnapshotID: snapA, ConfidenceLevel: domain.ConfidenceHigh, ConfidenceSource: domain.ConfidenceSourceSystem, CreatedAt: now,
	}, makePerf(5), []string{sesID}, []string{snapB}, []string{charID}, gamemode.IronBanner); err != nil {
		t.Fatalf("shared stale MergeSessionActivity failed: %v", err)
	}
	sharedDoc, err := db.Collection(aggregatesCollection).Doc(sharedMergeAgg).Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	sharedAgg, err := decodeAggregateDoc(sharedDoc)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(sharedAgg.SnapshotIDs, snapA) || !slices.Contains(sharedAgg.SnapshotIDs, snapB) {
		t.Fatalf("expected shared aggregate to retain both A and B, got %v", sharedAgg.SnapshotIDs)
	}

	// Verify A->B rewritten to A->C preserves stamped participant metadata,
	// and replacing stored C with {B, orig=A} resolved to D removes stale C.
	snapC := prefix + "-snap-c"
	snapD := prefix + "-snap-d"
	keepMetaAgg := prefix + "-agg-keep-meta"
	dropStoredCAgg := prefix + "-agg-drop-c"
	t.Cleanup(func() {
		cleanupCtx := context.Background()
		for _, id := range []string{snapC, snapD} {
			_, _ = db.Collection(snapshotsCollection).Doc(id).Delete(cleanupCtx)
		}
		for _, id := range []string{keepMetaAgg, dropStoredCAgg} {
			_, _ = db.Collection(aggregatesCollection).Doc(id).Delete(cleanupCtx)
		}
	})
	for _, s := range []domain.CharacterSnapshot{
		{ID: snapC, UserID: userID, CharacterID: charID, MergedIntoID: snapD},
		{ID: snapD, UserID: userID, CharacterID: charID},
	} {
		if _, err := db.Collection(snapshotsCollection).Doc(s.ID).Set(ctx, toSnapshotDoc(s)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Collection(snapshotsCollection).Doc(snapA).Update(ctx, []firestore.Update{
		{Path: "mergedIntoId", Value: snapC},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Collection(aggregatesCollection).Doc(keepMetaAgg).Set(ctx, toAggregateDoc(domain.Aggregate{
		ID:              keepMetaAgg,
		ActivityID:      keepMetaAgg,
		ActivityDetails: domain.ActivityInfo{InstanceID: keepMetaAgg, EstimatedGameMode: gamemode.IronBanner, Period: now},
		CharacterIDs:    []string{charID},
		SnapshotIDs:     []string{snapB},
		SnapshotLinks: map[string]domain.SnapshotLink{
			charID: {CharacterID: charID, SnapshotID: snapB, OriginalSnapshotID: snapA, ConfidenceLevel: domain.ConfidenceHigh, ConfidenceSource: domain.ConfidenceSourceSystem, CreatedAt: now, DisplayName: "MetaKeeper#9999", EmblemURL: "/emblem.png"},
		},
		Performance: map[string]domain.Performance{charID: makePerf(7)},
	})); err != nil {
		t.Fatal(err)
	}
	if _, _, err := aggStore.MergeSessionActivity(ctx, keepMetaAgg, charID, domain.SnapshotLink{
		CharacterID: charID, SnapshotID: snapB, OriginalSnapshotID: snapA, ConfidenceLevel: domain.ConfidenceHigh, ConfidenceSource: domain.ConfidenceSourceSystem, CreatedAt: now,
	}, makePerf(7), []string{sesID}, []string{snapB}, []string{charID}, gamemode.IronBanner); err != nil {
		t.Fatalf("MergeSessionActivity A->B rewritten to A->D failed: %v", err)
	}
	keepMetaDoc, err := db.Collection(aggregatesCollection).Doc(keepMetaAgg).Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	keepMetaAggAfter, err := decodeAggregateDoc(keepMetaDoc)
	if err != nil {
		t.Fatal(err)
	}
	if link := keepMetaAggAfter.SnapshotLinks[charID]; link.SnapshotID != snapD || link.OriginalSnapshotID != snapA || link.DisplayName != "MetaKeeper#9999" || link.EmblemURL != "/emblem.png" {
		t.Fatalf("expected metadata preserved and link moved to D with orig=A, got %+v", link)
	}

	if _, err := db.Collection(aggregatesCollection).Doc(dropStoredCAgg).Set(ctx, toAggregateDoc(domain.Aggregate{
		ID:              dropStoredCAgg,
		ActivityID:      dropStoredCAgg,
		ActivityDetails: domain.ActivityInfo{InstanceID: dropStoredCAgg, EstimatedGameMode: gamemode.IronBanner, Period: now},
		CharacterIDs:    []string{charID},
		SnapshotIDs:     []string{snapC},
		SnapshotLinks: map[string]domain.SnapshotLink{
			charID: {CharacterID: charID, SnapshotID: snapC, ConfidenceLevel: domain.ConfidenceHigh, ConfidenceSource: domain.ConfidenceSourceSystem, CreatedAt: now},
		},
		Performance: map[string]domain.Performance{charID: makePerf(3)},
	})); err != nil {
		t.Fatal(err)
	}
	gotLink, gotIDs, err := aggStore.MergeSessionActivity(ctx, dropStoredCAgg, charID, domain.SnapshotLink{
		CharacterID: charID, SnapshotID: snapB, OriginalSnapshotID: snapA, ConfidenceLevel: domain.ConfidenceHigh, ConfidenceSource: domain.ConfidenceSourceSystem, CreatedAt: now,
	}, makePerf(3), []string{sesID}, []string{snapB}, []string{charID}, gamemode.IronBanner)
	if err != nil {
		t.Fatalf("MergeSessionActivity replacing stored C with resolved D failed: %v", err)
	}
	if gotLink.SnapshotID != snapD || !slices.Equal(gotIDs, []string{snapD}) {
		t.Fatalf("expected committed link/ids to report D, got ids=%v link=%+v", gotIDs, gotLink)
	}
	dropCDoc, err := db.Collection(aggregatesCollection).Doc(dropStoredCAgg).Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	dropCAggAfter, err := decodeAggregateDoc(dropCDoc)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(dropCAggAfter.SnapshotIDs, []string{snapD}) || dropCAggAfter.SnapshotLinks[charID].SnapshotID != snapD {
		t.Fatalf("expected stale stored C removed and only D in snapshotIds, got ids=%v link=%+v", dropCAggAfter.SnapshotIDs, dropCAggAfter.SnapshotLinks[charID])
	}

	// Verify a direct link {snapshotId: A} with empty originalSnapshotId is forwarded to {D, orig=A}
	// when A is already archived (A -> C -> D).
	directAgg := prefix + "-agg-direct-forwarded"
	t.Cleanup(func() {
		_, _ = db.Collection(aggregatesCollection).Doc(directAgg).Delete(context.Background())
	})
	createdDirect, err := aggStore.Create(ctx, domain.Aggregate{
		ID:              directAgg,
		ActivityID:      directAgg,
		ActivityDetails: domain.ActivityInfo{InstanceID: directAgg, EstimatedGameMode: gamemode.IronBanner, Period: now},
		CharacterIDs:    []string{charID},
		SnapshotIDs:     []string{snapA},
		SnapshotLinks: map[string]domain.SnapshotLink{
			charID: {CharacterID: charID, SnapshotID: snapA, ConfidenceLevel: domain.ConfidenceHigh, ConfidenceSource: domain.ConfidenceSourceSystem, CreatedAt: now},
		},
		Performance: map[string]domain.Performance{charID: makePerf(4)},
	})
	if err != nil {
		t.Fatalf("direct link Create failed: %v", err)
	}
	if link := createdDirect.SnapshotLinks[charID]; link.SnapshotID != snapD || link.OriginalSnapshotID != snapA || !slices.Equal(createdDirect.SnapshotIDs, []string{snapD}) {
		t.Fatalf("expected direct link on archived A forwarded to D with orig=A, got ids=%v link=%+v", createdDirect.SnapshotIDs, link)
	}
}
