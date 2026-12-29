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

	// Verify MergeSessionActivity direct-link race updates stored link/index on existing aggregate.
	directMergeAgg := prefix + "-agg-direct-merge-race"
	t.Cleanup(func() {
		_, _ = db.Collection(aggregatesCollection).Doc(directMergeAgg).Delete(context.Background())
	})
	if _, err := db.Collection(aggregatesCollection).Doc(directMergeAgg).Set(ctx, toAggregateDoc(domain.Aggregate{
		ID:              directMergeAgg,
		ActivityID:      directMergeAgg,
		ActivityDetails: domain.ActivityInfo{InstanceID: directMergeAgg, EstimatedGameMode: gamemode.IronBanner, Period: now},
		CharacterIDs:    []string{charID},
		SnapshotIDs:     []string{snapA},
		SnapshotLinks: map[string]domain.SnapshotLink{
			charID: {CharacterID: charID, SnapshotID: snapA, ConfidenceLevel: domain.ConfidenceHigh, ConfidenceSource: domain.ConfidenceSourceSystem, CreatedAt: now},
		},
		Performance: map[string]domain.Performance{charID: makePerf(2)},
	})); err != nil {
		t.Fatal(err)
	}
	directMergeLink, directMergeIDs, err := aggStore.MergeSessionActivity(ctx, directMergeAgg, charID, domain.SnapshotLink{
		CharacterID: charID, SnapshotID: snapA, ConfidenceLevel: domain.ConfidenceHigh, ConfidenceSource: domain.ConfidenceSourceSystem, CreatedAt: now,
	}, makePerf(2), []string{sesID}, []string{snapA}, []string{charID}, gamemode.IronBanner)
	if err != nil {
		t.Fatalf("MergeSessionActivity direct-link race failed: %v", err)
	}
	if directMergeLink.SnapshotID != snapD || directMergeLink.OriginalSnapshotID != snapA || !slices.Equal(directMergeIDs, []string{snapD}) {
		t.Fatalf("expected direct-link merge race to return D orig=A, got ids=%v link=%+v", directMergeIDs, directMergeLink)
	}
	directMergeDoc, err := db.Collection(aggregatesCollection).Doc(directMergeAgg).Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	directMergeAfter, err := decodeAggregateDoc(directMergeDoc)
	if err != nil {
		t.Fatal(err)
	}
	if link := directMergeAfter.SnapshotLinks[charID]; link.SnapshotID != snapD || link.OriginalSnapshotID != snapA || !slices.Equal(directMergeAfter.SnapshotIDs, []string{snapD}) {
		t.Fatalf("expected persisted direct-link merge race to point to D orig=A, got ids=%v link=%+v", directMergeAfter.SnapshotIDs, link)
	}

	// Verify linkChanged == false merge race replaces stored snapshotIds (C -> D) cleanly.
	alreadyResolvedMergeAgg := prefix + "-agg-already-resolved-merge"
	t.Cleanup(func() {
		_, _ = db.Collection(aggregatesCollection).Doc(alreadyResolvedMergeAgg).Delete(context.Background())
	})
	if _, err := db.Collection(aggregatesCollection).Doc(alreadyResolvedMergeAgg).Set(ctx, toAggregateDoc(domain.Aggregate{
		ID:              alreadyResolvedMergeAgg,
		ActivityID:      alreadyResolvedMergeAgg,
		ActivityDetails: domain.ActivityInfo{InstanceID: alreadyResolvedMergeAgg, EstimatedGameMode: gamemode.IronBanner, Period: now},
		CharacterIDs:    []string{charID},
		SnapshotIDs:     []string{snapC},
		SnapshotLinks: map[string]domain.SnapshotLink{
			charID: {CharacterID: charID, SnapshotID: snapC, ConfidenceLevel: domain.ConfidenceHigh, ConfidenceSource: domain.ConfidenceSourceSystem, CreatedAt: now, DisplayName: "RaceKeep#1234"},
		},
		Performance: map[string]domain.Performance{charID: makePerf(5)},
	})); err != nil {
		t.Fatal(err)
	}
	resolvedMergeLink, resolvedMergeIDs, err := aggStore.MergeSessionActivity(ctx, alreadyResolvedMergeAgg, charID, domain.SnapshotLink{
		CharacterID: charID, SnapshotID: snapD, OriginalSnapshotID: snapA, ConfidenceLevel: domain.ConfidenceHigh, ConfidenceSource: domain.ConfidenceSourceSystem, CreatedAt: now,
	}, makePerf(5), []string{sesID}, []string{snapD}, []string{charID}, gamemode.IronBanner)
	if err != nil {
		t.Fatalf("MergeSessionActivity already-resolved merge race failed: %v", err)
	}
	if resolvedMergeLink.SnapshotID != snapD || !slices.Equal(resolvedMergeIDs, []string{snapD}) {
		t.Fatalf("expected already-resolved merge race to return [D], got ids=%v link=%+v", resolvedMergeIDs, resolvedMergeLink)
	}
	resolvedMergeDoc, err := db.Collection(aggregatesCollection).Doc(alreadyResolvedMergeAgg).Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	resolvedMergeAfter, err := decodeAggregateDoc(resolvedMergeDoc)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(resolvedMergeAfter.SnapshotIDs, []string{snapD}) || resolvedMergeAfter.SnapshotLinks[charID].DisplayName != "RaceKeep#1234" {
		t.Fatalf("expected stored C dropped and DisplayName preserved, got ids=%v link=%+v", resolvedMergeAfter.SnapshotIDs, resolvedMergeAfter.SnapshotLinks[charID])
	}

	// Verify linkChanged == false restore race replaces stored snapshotIds (B -> A), deletes
	// stale originalSnapshotId, and preserves stamped metadata.
	snapRestored := prefix + "-snap-restored"
	restoreRaceAgg := prefix + "-agg-restore-race"
	t.Cleanup(func() {
		_, _ = db.Collection(snapshotsCollection).Doc(snapRestored).Delete(context.Background())
		_, _ = db.Collection(aggregatesCollection).Doc(restoreRaceAgg).Delete(context.Background())
	})
	if _, err := db.Collection(snapshotsCollection).Doc(snapRestored).Set(ctx, toSnapshotDoc(domain.CharacterSnapshot{
		ID: snapRestored, UserID: userID, CharacterID: charID,
	})); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Collection(aggregatesCollection).Doc(restoreRaceAgg).Set(ctx, toAggregateDoc(domain.Aggregate{
		ID:              restoreRaceAgg,
		ActivityID:      restoreRaceAgg,
		ActivityDetails: domain.ActivityInfo{InstanceID: restoreRaceAgg, EstimatedGameMode: gamemode.IronBanner, Period: now},
		CharacterIDs:    []string{charID},
		SnapshotIDs:     []string{snapB},
		SnapshotLinks: map[string]domain.SnapshotLink{
			charID: {CharacterID: charID, SnapshotID: snapB, OriginalSnapshotID: snapRestored, ConfidenceLevel: domain.ConfidenceHigh, ConfidenceSource: domain.ConfidenceSourceSystem, CreatedAt: now, DisplayName: "RestoreKeep#4321"},
		},
		Performance: map[string]domain.Performance{charID: makePerf(6)},
	})); err != nil {
		t.Fatal(err)
	}
	restoreRaceLink, restoreRaceIDs, err := aggStore.MergeSessionActivity(ctx, restoreRaceAgg, charID, domain.SnapshotLink{
		CharacterID: charID, SnapshotID: snapRestored, ConfidenceLevel: domain.ConfidenceHigh, ConfidenceSource: domain.ConfidenceSourceSystem, CreatedAt: now,
	}, makePerf(6), []string{sesID}, []string{snapRestored}, []string{charID}, gamemode.IronBanner)
	if err != nil {
		t.Fatalf("MergeSessionActivity restore race failed: %v", err)
	}
	if restoreRaceLink.SnapshotID != snapRestored || restoreRaceLink.OriginalSnapshotID != "" || !slices.Equal(restoreRaceIDs, []string{snapRestored}) {
		t.Fatalf("expected restore race to return [restored] with empty orig, got ids=%v link=%+v", restoreRaceIDs, restoreRaceLink)
	}
	restoreRaceDoc, err := db.Collection(aggregatesCollection).Doc(restoreRaceAgg).Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	restoreRaceAfter, err := decodeAggregateDoc(restoreRaceDoc)
	if err != nil {
		t.Fatal(err)
	}
	if link := restoreRaceAfter.SnapshotLinks[charID]; !slices.Equal(restoreRaceAfter.SnapshotIDs, []string{snapRestored}) || link.SnapshotID != snapRestored || link.OriginalSnapshotID != "" || link.DisplayName != "RestoreKeep#4321" {
		t.Fatalf("expected restore race to drop B, delete originalSnapshotId, and keep metadata, got ids=%v link=%+v", restoreRaceAfter.SnapshotIDs, link)
	}

	// Verify unmatched participant refresh (empty snapshotIDs) still returns other participants' snapshotIds.
	unmatchedAgg := prefix + "-agg-unmatched-keeps-ids"
	t.Cleanup(func() {
		_, _ = db.Collection(aggregatesCollection).Doc(unmatchedAgg).Delete(context.Background())
	})
	if _, err := db.Collection(aggregatesCollection).Doc(unmatchedAgg).Set(ctx, toAggregateDoc(domain.Aggregate{
		ID:              unmatchedAgg,
		ActivityID:      unmatchedAgg,
		ActivityDetails: domain.ActivityInfo{InstanceID: unmatchedAgg, EstimatedGameMode: gamemode.IronBanner, Period: now},
		CharacterIDs:    []string{charID, otherCharID},
		SnapshotIDs:     []string{snapRestored},
		SnapshotLinks: map[string]domain.SnapshotLink{
			otherCharID: {CharacterID: otherCharID, SnapshotID: snapRestored, ConfidenceLevel: domain.ConfidenceHigh, ConfidenceSource: domain.ConfidenceSourceSystem, CreatedAt: now},
		},
		Performance: map[string]domain.Performance{otherCharID: makePerf(1)},
	})); err != nil {
		t.Fatal(err)
	}
	_, unmatchedIDs, err := aggStore.MergeSessionActivity(ctx, unmatchedAgg, charID, domain.SnapshotLink{
		CharacterID: charID, ConfidenceSource: domain.ConfidenceSourceSystem, CreatedAt: now,
	}, makePerf(2), []string{sesID}, nil, []string{charID}, gamemode.IronBanner)
	if err != nil {
		t.Fatalf("MergeSessionActivity unmatched participant failed: %v", err)
	}
	if !slices.Equal(unmatchedIDs, []string{snapRestored}) {
		t.Fatalf("expected unmatched refresh to return existing snapshotIds [%s], got %v", snapRestored, unmatchedIDs)
	}

	// Verify direct link on archived snapshot whose merge target is missing preserves origin attribution and metrics.
	snapOrphanSrc := prefix + "-snap-orphan-src"
	snapMissingDst := prefix + "-snap-missing-dst"
	orphanAgg := prefix + "-agg-missing-dst"
	t.Cleanup(func() {
		_, _ = db.Collection(snapshotsCollection).Doc(snapOrphanSrc).Delete(context.Background())
		_, _ = db.Collection(aggregatesCollection).Doc(orphanAgg).Delete(context.Background())
	})
	if _, err := db.Collection(snapshotsCollection).Doc(snapOrphanSrc).Set(ctx, toSnapshotDoc(domain.CharacterSnapshot{
		ID: snapOrphanSrc, UserID: userID, CharacterID: charID, MergedIntoID: snapMissingDst,
	})); err != nil {
		t.Fatal(err)
	}
	createdOrphan, err := aggStore.Create(ctx, domain.Aggregate{
		ID:              orphanAgg,
		ActivityID:      orphanAgg,
		ActivityDetails: domain.ActivityInfo{InstanceID: orphanAgg, EstimatedGameMode: gamemode.IronBanner, Period: now},
		CharacterIDs:    []string{charID},
		SnapshotIDs:     []string{snapOrphanSrc},
		SnapshotLinks: map[string]domain.SnapshotLink{
			charID: {CharacterID: charID, SnapshotID: snapOrphanSrc, ConfidenceLevel: domain.ConfidenceHigh, ConfidenceSource: domain.ConfidenceSourceSystem, CreatedAt: now},
		},
		Performance: map[string]domain.Performance{charID: makePerf(8)},
	})
	if err != nil {
		t.Fatalf("orphan Create failed: %v", err)
	}
	if link := createdOrphan.SnapshotLinks[charID]; link.SnapshotID != snapOrphanSrc || link.OriginalSnapshotID != "" || !slices.Equal(createdOrphan.SnapshotIDs, []string{snapOrphanSrc}) {
		t.Fatalf("expected direct link preserved on orphan source when target missing, got ids=%v link=%+v", createdOrphan.SnapshotIDs, link)
	}
	statsStore := NewStatsStore(db)
	orphanTotals, err := statsStore.GetSnapshotMatchTotals(ctx, charID, "")
	if err != nil {
		t.Fatal(err)
	}
	if orphanTotals[snapMissingDst].Games != 0 || orphanTotals[snapOrphanSrc].Games != 1 {
		t.Fatalf("expected metrics credited to orphan source (not missing target), got %+v", orphanTotals)
	}

	// Verify batched RebindSnapshotLinks with mixed rejected (active) and valid (merged) sources
	// continues past the rejected source and rebinds the valid source.
	snapMixedValid := prefix + "-snap-mixed-valid"
	aggMixedRejected := prefix + "-agg-00-mixed-rejected"
	aggMixedValid := prefix + "-agg-zz-mixed-valid"
	t.Cleanup(func() {
		_, _ = db.Collection(snapshotsCollection).Doc(snapMixedValid).Delete(context.Background())
		_, _ = db.Collection(aggregatesCollection).Doc(aggMixedRejected).Delete(context.Background())
		_, _ = db.Collection(aggregatesCollection).Doc(aggMixedValid).Delete(context.Background())
	})
	if _, err := db.Collection(snapshotsCollection).Doc(snapMixedValid).Set(ctx, toSnapshotDoc(domain.CharacterSnapshot{
		ID: snapMixedValid, UserID: userID, CharacterID: charID, MergedIntoID: snapD,
	})); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		aggID  string
		snapID string
	}{
		{aggMixedRejected, snapRestored},
		{aggMixedValid, snapMixedValid},
	} {
		if _, err := db.Collection(aggregatesCollection).Doc(tc.aggID).Set(ctx, toAggregateDoc(domain.Aggregate{
			ID:              tc.aggID,
			ActivityID:      tc.aggID,
			ActivityDetails: domain.ActivityInfo{InstanceID: tc.aggID, EstimatedGameMode: gamemode.IronBanner, Period: now},
			CharacterIDs:    []string{charID},
			SnapshotIDs:     []string{tc.snapID},
			SnapshotLinks: map[string]domain.SnapshotLink{
				charID: {CharacterID: charID, SnapshotID: tc.snapID, ConfidenceLevel: domain.ConfidenceHigh, ConfidenceSource: domain.ConfidenceSourceSystem, CreatedAt: now},
			},
			Performance: map[string]domain.Performance{charID: makePerf(3)},
		})); err != nil {
			t.Fatal(err)
		}
	}
	movedMixed, err := aggStore.RebindSnapshotLinks(ctx, charID, []string{snapRestored, snapMixedValid}, snapD)
	if err != nil || movedMixed != 1 {
		t.Fatalf("expected mixed batch to rebind only valid source (1), got moved=%d err=%v", movedMixed, err)
	}
	rejectedDoc, _ := db.Collection(aggregatesCollection).Doc(aggMixedRejected).Get(ctx)
	rejectedAfter, _ := decodeAggregateDoc(rejectedDoc)
	if rejectedAfter.SnapshotLinks[charID].SnapshotID != snapRestored {
		t.Fatalf("expected rejected active source unchanged, got %+v", rejectedAfter.SnapshotLinks[charID])
	}
	validDoc, _ := db.Collection(aggregatesCollection).Doc(aggMixedValid).Get(ctx)
	validAfter, _ := decodeAggregateDoc(validDoc)
	if validAfter.SnapshotLinks[charID].SnapshotID != snapD || validAfter.SnapshotLinks[charID].OriginalSnapshotID != snapMixedValid {
		t.Fatalf("expected valid merged source rebound to D orig=%s, got %+v", snapMixedValid, validAfter.SnapshotLinks[charID])
	}
}
