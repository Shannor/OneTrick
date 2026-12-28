package firestore

import (
	"context"
	"os"
	"slices"
	"testing"
	"time"

	"oneTrick/core/aggregate"
	"oneTrick/core/domain"
	"oneTrick/core/gamemode"
	"oneTrick/core/snapshot"
	"oneTrick/core/stats"

	"cloud.google.com/go/firestore"
)

func TestFirestoreEmulatorRestoreMergedLoadout(t *testing.T) {
	if os.Getenv("FIRESTORE_EMULATOR_HOST") == "" {
		t.Skip("FIRESTORE_EMULATOR_HOST is required")
	}
	ctx := t.Context()
	db, err := firestore.NewClient(ctx, "gruntt-destiny-test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	prefix := "ot170-" + db.Collection(snapshotsCollection).NewDoc().ID
	userID := prefix + "-user"
	charID := prefix + "-char"
	otherCharID := prefix + "-other-char"
	snapAID := prefix + "-snap-a"
	snapA2ID := prefix + "-snap-a2"
	snapBID := prefix + "-snap-b"
	sesID := prefix + "-ses-1"
	actIDs := []string{
		prefix + "-act-pre-a",
		prefix + "-act-post-a",
		prefix + "-act-own-b",
		prefix + "-act-sib-a2",
		prefix + "-act-shared",
	}

	t.Cleanup(func() {
		cleanupCtx := context.Background()
		for _, snapID := range []string{snapAID, snapA2ID, snapBID} {
			histDocs, _ := db.Collection(snapshotsCollection).Doc(snapID).Collection(historiesCollection).Documents(cleanupCtx).GetAll()
			for _, hd := range histDocs {
				_, _ = hd.Ref.Delete(cleanupCtx)
			}
			_, _ = db.Collection(snapshotsCollection).Doc(snapID).Delete(cleanupCtx)
		}
		for _, id := range actIDs {
			aggDocs, _ := db.Collection(aggregatesCollection).Where("activityId", "==", id).Documents(cleanupCtx).GetAll()
			for _, ad := range aggDocs {
				_, _ = ad.Ref.Delete(cleanupCtx)
			}
		}
		_, _ = snapshotMetricsRef(db, charID).Delete(cleanupCtx)
		_, _ = snapshotMetricsRef(db, otherCharID).Delete(cleanupCtx)
	})

	loadoutA := makeStoreTestLoadout("kin-"+prefix, 111, "en-"+prefix, 222, 333, "pow-a-"+prefix, 401)
	loadoutA2 := makeStoreTestLoadout("kin-"+prefix, 111, "en-"+prefix, 222, 333, "pow-a2-"+prefix, 402)
	loadoutB := makeStoreTestLoadout("kin-"+prefix, 111, "en-"+prefix, 222, 333, "pow-b-"+prefix, 403)
	hashA, _ := loadoutA.Hash()
	hashA2, _ := loadoutA2.Hash()
	hashB, _ := loadoutB.Hash()

	now := time.Now().UTC().Truncate(time.Second)
	mergedAt := now.Add(-1 * time.Hour)
	snapStore := NewSnapshotStore(db)
	aggStore, statsStore := NewSnapshotMetricsStores(db, SnapshotMetricsConfig{})

	seedSnap := func(snap domain.CharacterSnapshot) {
		t.Helper()
		if _, err := db.Collection(snapshotsCollection).Doc(snap.ID).Set(ctx, toSnapshotDoc(snap)); err != nil {
			t.Fatal(err)
		}
	}
	seedSnap(domain.CharacterSnapshot{
		ID:            snapBID,
		UserID:        userID,
		CharacterID:   charID,
		Hash:          hashB,
		Loadout:       loadoutB,
		MergedFromIDs: []string{snapAID, snapA2ID},
		CreatedAt:     now.Add(-4 * time.Hour),
		UpdatedAt:     mergedAt,
	})
	seedSnap(domain.CharacterSnapshot{
		ID:           snapAID,
		UserID:       userID,
		CharacterID:  charID,
		Hash:         hashA,
		Loadout:      loadoutA,
		MergedIntoID: snapBID,
		MergedAt:     &mergedAt,
		CreatedAt:    now.Add(-5 * time.Hour),
		UpdatedAt:    mergedAt,
	})
	seedSnap(domain.CharacterSnapshot{
		ID:           snapA2ID,
		UserID:       userID,
		CharacterID:  charID,
		Hash:         hashA2,
		Loadout:      loadoutA2,
		MergedIntoID: snapBID,
		MergedAt:     &mergedAt,
		CreatedAt:    now.Add(-6 * time.Hour),
		UpdatedAt:    mergedAt,
	})

	makePerf := func(kills, deaths, assists, standing float64) domain.Performance {
		return domain.Performance{
			PlayerStats: domain.PlayerStats{
				Kills:    domain.StatValuePair{Value: kills, Present: true},
				Deaths:   domain.StatValuePair{Value: deaths, Present: true},
				Assists:  domain.StatValuePair{Value: assists, Present: true},
				Standing: domain.StatValuePair{Value: standing, Present: true},
			},
		}
	}

	aggSvc := aggregate.NewService(aggStore, aggStore, nil)
	seedAgg := func(actID, char string, link domain.SnapshotLink, perf domain.Performance, period time.Time) {
		t.Helper()
		link.CharacterID = char
		link.SessionID = sesID
		if _, err := aggSvc.UpsertSessionActivity(ctx, char, domain.ActivityInfo{
			InstanceID:        actID,
			Mode:              "Iron Banner",
			EstimatedGameMode: gamemode.IronBanner,
			Period:            period,
		}, link, perf); err != nil {
			t.Fatalf("seed aggregate %s failed: %v", actID, err)
		}
	}

	// Pre-merge A match (rebound by merge -> ConfidenceSourceUser, OriginalSnapshotID=A).
	seedAgg(actIDs[0], charID, domain.SnapshotLink{
		SnapshotID:         snapBID,
		OriginalSnapshotID: snapAID,
		ConfidenceLevel:    domain.ConfidenceHigh,
		ConfidenceSource:   domain.ConfidenceSourceUser,
		CreatedAt:          now.Add(-3 * time.Hour),
	}, makePerf(10, 4, 2, 0), now.Add(-3*time.Hour))

	// Post-merge A match (OT-168 attribution -> ConfidenceSourceSystem, OriginalSnapshotID=A).
	seedAgg(actIDs[1], charID, domain.SnapshotLink{
		SnapshotID:         snapBID,
		OriginalSnapshotID: snapAID,
		ConfidenceLevel:    domain.ConfidenceHigh,
		ConfidenceSource:   domain.ConfidenceSourceSystem,
		CreatedAt:          now.Add(-30 * time.Minute),
	}, makePerf(12, 6, 3, 1), now.Add(-30*time.Minute))

	// B's own match.
	seedAgg(actIDs[2], charID, domain.SnapshotLink{
		SnapshotID:       snapBID,
		ConfidenceLevel:  domain.ConfidenceHigh,
		ConfidenceSource: domain.ConfidenceSourceSystem,
		CreatedAt:        now.Add(-2 * time.Hour),
	}, makePerf(8, 2, 4, 0), now.Add(-2*time.Hour))

	// Sibling A2's match.
	seedAgg(actIDs[3], charID, domain.SnapshotLink{
		SnapshotID:         snapBID,
		OriginalSnapshotID: snapA2ID,
		ConfidenceLevel:    domain.ConfidenceHigh,
		ConfidenceSource:   domain.ConfidenceSourceUser,
		CreatedAt:          now.Add(-90 * time.Minute),
	}, makePerf(5, 5, 1, 1), now.Add(-90*time.Minute))

	// Multi-character aggregate: charID played A (merged into B), otherCharID played B directly.
	seedAgg(actIDs[4], charID, domain.SnapshotLink{
		SnapshotID:         snapBID,
		OriginalSnapshotID: snapAID,
		ConfidenceLevel:    domain.ConfidenceHigh,
		ConfidenceSource:   domain.ConfidenceSourceSystem,
		CreatedAt:          now.Add(-20 * time.Minute),
	}, makePerf(7, 3, 2, 0), now.Add(-20*time.Minute))
	seedAgg(actIDs[4], otherCharID, domain.SnapshotLink{
		SnapshotID:       snapBID,
		ConfidenceLevel:  domain.ConfidenceHigh,
		ConfidenceSource: domain.ConfidenceSourceSystem,
		CreatedAt:        now.Add(-20 * time.Minute),
	}, makePerf(4, 1, 1, 0), now.Add(-20*time.Minute))

	// Warm persisted characterSnapshotMetrics so restore exercises incremental deltas.
	beforeTotals, err := statsStore.GetSnapshotMatchTotals(ctx, charID, "")
	if err != nil {
		t.Fatal(err)
	}
	wantBeforeB := stats.SnapshotMatchTotals{Games: 5, Kills: 42, Deaths: 20, Assists: 12, Wins: 3}
	if beforeTotals[snapBID] != wantBeforeB {
		t.Fatalf("unexpected warmed totals for B: got %+v, want %+v", beforeTotals[snapBID], wantBeforeB)
	}

	// Verify ApplyRestoreBatch rejects stale revision.
	metaA, err := snapStore.GetWithMeta(ctx, snapAID)
	if err != nil {
		t.Fatal(err)
	}
	metaB, err := snapStore.GetWithMeta(ctx, snapBID)
	if err != nil {
		t.Fatal(err)
	}
	if err := snapStore.ApplyRestoreBatch(ctx, snapshot.RestoreBatchWrite{
		SourceID:       snapAID,
		SourceRevision: metaA.Revision.Add(-time.Second),
		Targets: []snapshot.RestoreTargetWrite{
			{
				ID:            snapBID,
				Revision:      metaB.Revision,
				MergedFromIDs: []string{snapA2ID},
			},
		},
		UpdatedAt: now,
	}); err != domain.ErrSnapshotRevisionConflict {
		t.Fatalf("expected ErrSnapshotRevisionConflict for stale source revision, got %v", err)
	}

	live := &emulatorLiveLoadoutReader{loadout: loadoutA, ts: now}
	snapSvc := snapshot.NewService(snapStore, nil, live, aggStore, nil)

	restoredA, err := snapSvc.Restore(ctx, userID, snapAID)
	if err != nil {
		t.Fatalf("Restore(A) failed: %v", err)
	}
	if restoredA.IsArchived() || restoredA.MergedAt != nil {
		t.Fatalf("expected restored A active, got %+v", restoredA)
	}

	// Verify archive fields were actually deleted from Firestore document A.
	rawDocA, err := db.Collection(snapshotsCollection).Doc(snapAID).Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, has := rawDocA.Data()["mergedIntoId"]; has {
		t.Fatalf("expected mergedIntoId deleted from Firestore doc A, data=%v", rawDocA.Data())
	}
	if _, has := rawDocA.Data()["mergedAt"]; has {
		t.Fatalf("expected mergedAt deleted from Firestore doc A, data=%v", rawDocA.Data())
	}

	gotB, err := snapStore.Get(ctx, snapBID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(gotB.MergedFromIDs, []string{snapA2ID}) {
		t.Fatalf("expected B.MergedFromIDs=[%s], got %v", snapA2ID, gotB.MergedFromIDs)
	}

	// Verify pre-merge and post-merge A matches returned to A with originalSnapshotId deleted.
	for _, actID := range []string{actIDs[0], actIDs[1]} {
		aggDoc, found, err := aggStore.GetByActivityID(ctx, actID)
		if err != nil || !found {
			t.Fatalf("GetByActivityID(%s) failed: found=%v err=%v", actID, found, err)
		}
		if !slices.Equal(aggDoc.SnapshotIDs, []string{snapAID}) {
			t.Fatalf("%s: expected snapshotIds=[%s], got %v", actID, snapAID, aggDoc.SnapshotIDs)
		}
		link := aggDoc.SnapshotLinks[charID]
		if link.SnapshotID != snapAID || link.OriginalSnapshotID != "" {
			t.Fatalf("%s: expected link on A with empty originalSnapshotId, got %+v", actID, link)
		}
		rawAgg, err := db.Collection(aggregatesCollection).Doc(aggDoc.ID).Get(ctx)
		if err != nil {
			t.Fatal(err)
		}
		rawLinks := rawAgg.Data()["snapshotLinks"].(map[string]any)
		rawCharLink := rawLinks[charID].(map[string]any)
		if _, hasOrig := rawCharLink["originalSnapshotId"]; hasOrig {
			t.Fatalf("%s: expected originalSnapshotId deleted from Firestore link, got %v", actID, rawCharLink)
		}
	}

	// Verify B's own match and sibling A2's match stayed on B.
	ownB, _, err := aggStore.GetByActivityID(ctx, actIDs[2])
	if err != nil || ownB.SnapshotLinks[charID].SnapshotID != snapBID || !slices.Equal(ownB.SnapshotIDs, []string{snapBID}) {
		t.Fatalf("expected B own match untouched, got %+v err=%v", ownB, err)
	}
	sibA2, _, err := aggStore.GetByActivityID(ctx, actIDs[3])
	if err != nil || sibA2.SnapshotLinks[charID].SnapshotID != snapBID || sibA2.SnapshotLinks[charID].OriginalSnapshotID != snapA2ID {
		t.Fatalf("expected sibling A2 match untouched on B, got %+v err=%v", sibA2, err)
	}

	// Verify multi-character aggregate kept B for otherCharID while moving charID to A.
	shared, _, err := aggStore.GetByActivityID(ctx, actIDs[4])
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(shared.SnapshotIDs, snapAID) || !slices.Contains(shared.SnapshotIDs, snapBID) {
		t.Fatalf("expected shared aggregate snapshotIds to contain both A and B, got %v", shared.SnapshotIDs)
	}
	if shared.SnapshotLinks[charID].SnapshotID != snapAID || shared.SnapshotLinks[otherCharID].SnapshotID != snapBID {
		t.Fatalf("unexpected shared aggregate links: %+v", shared.SnapshotLinks)
	}

	// Verify persisted characterSnapshotMetrics doc conserves exact totals (incremental delta).
	afterSnap, err := snapshotMetricsRef(db, charID).Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	afterDoc, err := readSnapshotMetricsDoc(afterSnap)
	if err != nil {
		t.Fatal(err)
	}
	afterTotals, err := afterDoc.decodeTotals()
	if err != nil {
		t.Fatal(err)
	}
	wantA := stats.SnapshotMatchTotals{Games: 3, Kills: 29, Deaths: 13, Assists: 7, Wins: 2}
	wantB := stats.SnapshotMatchTotals{Games: 2, Kills: 13, Deaths: 7, Assists: 5, Wins: 1}
	for _, mode := range []string{"", gamemode.IronBanner} {
		if got := afterTotals[mode][snapAID]; got != wantA {
			t.Fatalf("mode=%q: unexpected A totals %+v, want %+v", mode, got, wantA)
		}
		if got := afterTotals[mode][snapBID]; got != wantB {
			t.Fatalf("mode=%q: unexpected B totals %+v, want %+v", mode, got, wantB)
		}
	}

	// Subsequent check-in and FindBestFit wearing A attribute directly to A.
	checkIn, err := snapSvc.SaveSessionCheckIn(ctx, userID, "4611686018467484863", charID, snapshot.SessionCheckInOptions{
		MembershipType: 3,
	})
	if err != nil {
		t.Fatalf("post-restore SaveSessionCheckIn failed: %v", err)
	}
	if checkIn.SnapshotID != snapAID || !checkIn.HistoryRecorded {
		t.Fatalf("expected post-restore check-in directly on A (%s), got %+v", snapAID, checkIn)
	}
	matchedSnap, link, err := snapSvc.FindBestFit(ctx, userID, charID, time.Now().UTC(), map[string]domain.WeaponMetrics{
		"111": {ReferenceID: 111},
		"222": {ReferenceID: 222},
		"401": {ReferenceID: 401},
	})
	if err != nil {
		t.Fatalf("post-restore FindBestFit failed: %v", err)
	}
	if matchedSnap == nil || matchedSnap.ID != snapAID || link.SnapshotID != snapAID || link.OriginalSnapshotID != "" {
		t.Fatalf("expected post-restore FindBestFit directly on A, got snap=%+v link=%+v", matchedSnap, link)
	}

	// Restore last sibling A2 -> mergedFromIds field is deleted from B and totals conserve.
	if _, err := snapSvc.Restore(ctx, userID, snapA2ID); err != nil {
		t.Fatalf("Restore(A2) failed: %v", err)
	}
	rawDocB, err := db.Collection(snapshotsCollection).Doc(snapBID).Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, hasMergedFrom := rawDocB.Data()["mergedFromIds"]; hasMergedFrom {
		t.Fatalf("expected mergedFromIds deleted after restoring last source, data=%v", rawDocB.Data())
	}
	finalTotals, err := statsStore.GetSnapshotMatchTotals(ctx, charID, "")
	if err != nil {
		t.Fatal(err)
	}
	wantA2 := stats.SnapshotMatchTotals{Games: 1, Kills: 5, Deaths: 5, Assists: 1, Wins: 0}
	wantFinalB := stats.SnapshotMatchTotals{Games: 1, Kills: 8, Deaths: 2, Assists: 4, Wins: 1}
	if finalTotals[snapA2ID] != wantA2 || finalTotals[snapBID] != wantFinalB || finalTotals[snapAID] != wantA {
		t.Fatalf("totals not conserved after restoring A2: got=%+v", finalTotals)
	}
	otherTotals, err := statsStore.GetSnapshotMatchTotals(ctx, otherCharID, "")
	if err != nil {
		t.Fatal(err)
	}
	wantOtherB := stats.SnapshotMatchTotals{Games: 1, Kills: 4, Deaths: 1, Assists: 1, Wins: 1}
	if otherTotals[snapBID] != wantOtherB {
		t.Fatalf("expected otherCharID totals untouched on B: got=%+v want=%+v", otherTotals[snapBID], wantOtherB)
	}

	// Verify stale Merge RebindSnapshotLinks cannot move restored A's match back onto B.
	staleRebindCount, err := aggStore.RebindSnapshotLinks(ctx, charID, snapAID, snapBID)
	if err != nil || staleRebindCount != 0 {
		t.Fatalf("expected stale RebindSnapshotLinks on restored A to be no-op, got count=%d err=%v", staleRebindCount, err)
	}

	// Verify stale Ticker Create & MergeSessionActivity rewrite {B, orig=A} to {A, orig=""} once A is restored.
	staleCreateActID := prefix + "-act-stale-create"
	staleMergeActID := prefix + "-act-stale-merge"
	t.Cleanup(func() {
		cleanupCtx := context.Background()
		for _, id := range []string{staleCreateActID, staleMergeActID} {
			aggDocs, _ := db.Collection(aggregatesCollection).Where("activityId", "==", id).Documents(cleanupCtx).GetAll()
			for _, ad := range aggDocs {
				_, _ = ad.Ref.Delete(cleanupCtx)
			}
		}
	})
	createdStale, err := aggStore.Create(ctx, domain.Aggregate{
		ActivityID: staleCreateActID,
		ActivityDetails: domain.ActivityInfo{
			InstanceID:        staleCreateActID,
			Mode:              "Iron Banner",
			EstimatedGameMode: gamemode.IronBanner,
			Period:            now,
		},
		CharacterIDs: []string{charID},
		SessionIDs:   []string{sesID},
		SnapshotIDs:  []string{snapBID},
		SnapshotLinks: map[string]domain.SnapshotLink{
			charID: {
				CharacterID:        charID,
				SnapshotID:         snapBID,
				OriginalSnapshotID: snapAID,
				SessionID:          sesID,
				ConfidenceLevel:    domain.ConfidenceHigh,
				ConfidenceSource:   domain.ConfidenceSourceSystem,
				CreatedAt:          now,
			},
		},
		Performance: map[string]domain.Performance{charID: makePerf(6, 2, 1, 0)},
	})
	if err != nil {
		t.Fatalf("stale Create failed: %v", err)
	}
	if link := createdStale.SnapshotLinks[charID]; link.SnapshotID != snapAID || link.OriginalSnapshotID != "" || !slices.Equal(createdStale.SnapshotIDs, []string{snapAID}) {
		t.Fatalf("expected stale Create rewritten directly to A, got ids=%v link=%+v", createdStale.SnapshotIDs, link)
	}
	if err := aggStore.MergeSessionActivity(ctx, staleMergeActID, charID, domain.SnapshotLink{
		CharacterID:        charID,
		SnapshotID:         snapBID,
		OriginalSnapshotID: snapAID,
		SessionID:          sesID,
		ConfidenceLevel:    domain.ConfidenceHigh,
		ConfidenceSource:   domain.ConfidenceSourceSystem,
		CreatedAt:          now,
	}, makePerf(5, 1, 1, 0), []string{sesID}, []string{snapBID}, []string{charID}, gamemode.IronBanner); err != nil {
		t.Fatalf("stale MergeSessionActivity failed: %v", err)
	}
	mergedDoc, err := db.Collection(aggregatesCollection).Doc(staleMergeActID).Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	mergedAgg, err := decodeAggregateDoc(mergedDoc)
	if err != nil {
		t.Fatal(err)
	}
	if link := mergedAgg.SnapshotLinks[charID]; link.SnapshotID != snapAID || link.OriginalSnapshotID != "" || !slices.Equal(mergedAgg.SnapshotIDs, []string{snapAID}) {
		t.Fatalf("expected stale MergeSessionActivity rewritten directly to A, got ids=%v link=%+v", mergedAgg.SnapshotIDs, link)
	}

	// Verify stale MergeSessionActivity on an EXISTING B/A aggregate removes B from snapshotIds
	// when no other character uses B, keeps B when another character still links to B,
	// clears originalSnapshotId, and preserves stamped participant metadata.
	existingMergeActID := prefix + "-act-existing-merge"
	sharedMergeActID := prefix + "-act-existing-shared-merge"
	t.Cleanup(func() {
		_, _ = db.Collection(aggregatesCollection).Doc(existingMergeActID).Delete(context.Background())
		_, _ = db.Collection(aggregatesCollection).Doc(sharedMergeActID).Delete(context.Background())
	})
	if _, err := db.Collection(aggregatesCollection).Doc(existingMergeActID).Set(ctx, toAggregateDoc(domain.Aggregate{
		ID:         existingMergeActID,
		ActivityID: existingMergeActID,
		ActivityDetails: domain.ActivityInfo{
			InstanceID:        existingMergeActID,
			EstimatedGameMode: gamemode.IronBanner,
			Period:            now,
		},
		CharacterIDs: []string{charID},
		SnapshotIDs:  []string{snapBID},
		SnapshotLinks: map[string]domain.SnapshotLink{
			charID: {
				CharacterID:        charID,
				SnapshotID:         snapBID,
				OriginalSnapshotID: snapAID,
				ConfidenceLevel:    domain.ConfidenceHigh,
				ConfidenceSource:   domain.ConfidenceSourceSystem,
				CreatedAt:          now,
				DisplayName:        "Guardian#1234",
			},
		},
		Performance: map[string]domain.Performance{charID: makePerf(5, 1, 1, 0)},
	})); err != nil {
		t.Fatal(err)
	}
	if err := aggStore.MergeSessionActivity(ctx, existingMergeActID, charID, domain.SnapshotLink{
		CharacterID:        charID,
		SnapshotID:         snapBID,
		OriginalSnapshotID: snapAID,
		ConfidenceLevel:    domain.ConfidenceHigh,
		ConfidenceSource:   domain.ConfidenceSourceSystem,
		CreatedAt:          now,
	}, makePerf(5, 1, 1, 0), []string{sesID}, []string{snapBID}, []string{charID}, gamemode.IronBanner); err != nil {
		t.Fatalf("stale MergeSessionActivity on existing doc failed: %v", err)
	}
	existingMergedDoc, err := db.Collection(aggregatesCollection).Doc(existingMergeActID).Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	existingMergedAgg, err := decodeAggregateDoc(existingMergedDoc)
	if err != nil {
		t.Fatal(err)
	}
	if link := existingMergedAgg.SnapshotLinks[charID]; link.SnapshotID != snapAID ||
		link.OriginalSnapshotID != "" ||
		link.DisplayName != "Guardian#1234" ||
		!slices.Equal(existingMergedAgg.SnapshotIDs, []string{snapAID}) {
		t.Fatalf("expected existing stale MergeSessionActivity rewritten to A without stale B or wiped metadata, got ids=%v link=%+v", existingMergedAgg.SnapshotIDs, link)
	}
	rawExistingLinks := existingMergedDoc.Data()["snapshotLinks"].(map[string]any)[charID].(map[string]any)
	if _, hasOrig := rawExistingLinks["originalSnapshotId"]; hasOrig {
		t.Fatalf("expected originalSnapshotId deleted on existing MergeSessionActivity doc, got %v", rawExistingLinks)
	}

	if _, err := db.Collection(aggregatesCollection).Doc(sharedMergeActID).Set(ctx, toAggregateDoc(domain.Aggregate{
		ID:         sharedMergeActID,
		ActivityID: sharedMergeActID,
		ActivityDetails: domain.ActivityInfo{
			InstanceID:        sharedMergeActID,
			EstimatedGameMode: gamemode.IronBanner,
			Period:            now,
		},
		CharacterIDs: []string{charID, otherCharID},
		SnapshotIDs:  []string{snapBID},
		SnapshotLinks: map[string]domain.SnapshotLink{
			charID: {
				CharacterID:        charID,
				SnapshotID:         snapBID,
				OriginalSnapshotID: snapAID,
				ConfidenceLevel:    domain.ConfidenceHigh,
				ConfidenceSource:   domain.ConfidenceSourceSystem,
				CreatedAt:          now,
			},
			otherCharID: {
				CharacterID:      otherCharID,
				SnapshotID:       snapBID,
				ConfidenceLevel:  domain.ConfidenceHigh,
				ConfidenceSource: domain.ConfidenceSourceSystem,
				CreatedAt:        now,
			},
		},
		Performance: map[string]domain.Performance{
			charID:      makePerf(5, 1, 1, 0),
			otherCharID: makePerf(4, 1, 0, 0),
		},
	})); err != nil {
		t.Fatal(err)
	}
	if err := aggStore.MergeSessionActivity(ctx, sharedMergeActID, charID, domain.SnapshotLink{
		CharacterID:        charID,
		SnapshotID:         snapBID,
		OriginalSnapshotID: snapAID,
		ConfidenceLevel:    domain.ConfidenceHigh,
		ConfidenceSource:   domain.ConfidenceSourceSystem,
		CreatedAt:          now,
	}, makePerf(5, 1, 1, 0), []string{sesID}, []string{snapBID}, []string{charID}, gamemode.IronBanner); err != nil {
		t.Fatalf("stale MergeSessionActivity on shared doc failed: %v", err)
	}
	sharedMergedDoc, err := db.Collection(aggregatesCollection).Doc(sharedMergeActID).Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	sharedMergedAgg, err := decodeAggregateDoc(sharedMergedDoc)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(sharedMergedAgg.SnapshotIDs, snapAID) || !slices.Contains(sharedMergedAgg.SnapshotIDs, snapBID) {
		t.Fatalf("expected shared stale MergeSessionActivity to retain both A and B in snapshotIds, got %v", sharedMergedAgg.SnapshotIDs)
	}

	// Verify RestoreSnapshotLinks still moves A's match back to A if B concurrently merged into C.
	snapCID := prefix + "-snap-c"
	concurrentMovedAggID := prefix + "-act-b-merged-to-c"
	t.Cleanup(func() {
		_, _ = db.Collection(snapshotsCollection).Doc(snapCID).Delete(context.Background())
		_, _ = db.Collection(aggregatesCollection).Doc(concurrentMovedAggID).Delete(context.Background())
	})
	if _, err := db.Collection(snapshotsCollection).Doc(snapCID).Set(ctx, toSnapshotDoc(domain.CharacterSnapshot{
		ID:          snapCID,
		UserID:      userID,
		CharacterID: charID,
	})); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Collection(aggregatesCollection).Doc(concurrentMovedAggID).Set(ctx, toAggregateDoc(domain.Aggregate{
		ID:         concurrentMovedAggID,
		ActivityID: concurrentMovedAggID,
		ActivityDetails: domain.ActivityInfo{
			InstanceID:        concurrentMovedAggID,
			EstimatedGameMode: gamemode.IronBanner,
			Period:            now,
		},
		CharacterIDs: []string{charID},
		SnapshotIDs:  []string{snapCID},
		SnapshotLinks: map[string]domain.SnapshotLink{
			charID: {
				CharacterID:        charID,
				SnapshotID:         snapCID,
				OriginalSnapshotID: snapAID,
				ConfidenceLevel:    domain.ConfidenceHigh,
				ConfidenceSource:   domain.ConfidenceSourceUser,
				CreatedAt:          now,
			},
		},
		Performance: map[string]domain.Performance{charID: makePerf(9, 2, 3, 0)},
	})); err != nil {
		t.Fatal(err)
	}
	beforeMovedTotals, err := statsStore.GetSnapshotMatchTotals(ctx, charID, "")
	if err != nil {
		t.Fatal(err)
	}
	movedRestoredCount, err := aggStore.RestoreSnapshotLinks(ctx, charID, snapBID, snapAID)
	if err != nil || movedRestoredCount != 1 {
		t.Fatalf("expected RestoreSnapshotLinks to move A match from C back to A, got count=%d err=%v", movedRestoredCount, err)
	}
	movedDoc, err := db.Collection(aggregatesCollection).Doc(concurrentMovedAggID).Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	movedAgg, err := decodeAggregateDoc(movedDoc)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(movedAgg.SnapshotIDs, []string{snapAID}) || movedAgg.SnapshotLinks[charID].SnapshotID != snapAID || movedAgg.SnapshotLinks[charID].OriginalSnapshotID != "" {
		t.Fatalf("expected match moved from C back to A, got ids=%v link=%+v", movedAgg.SnapshotIDs, movedAgg.SnapshotLinks[charID])
	}
	afterMovedTotals, err := statsStore.GetSnapshotMatchTotals(ctx, charID, "")
	if err != nil {
		t.Fatal(err)
	}
	if afterMovedTotals[snapCID].Games != 0 || afterMovedTotals[snapAID].Games != beforeMovedTotals[snapAID].Games+1 || afterMovedTotals[snapAID].Kills != beforeMovedTotals[snapAID].Kills+9 {
		t.Fatalf("expected metrics moved from C to A, before=%+v after=%+v", beforeMovedTotals, afterMovedTotals)
	}

	// Verify stale RestoreSnapshotLinks is a no-op if A has been re-merged into B.
	remergeAt := now.Add(time.Minute)
	if _, err := db.Collection(snapshotsCollection).Doc(snapAID).Update(ctx, []firestore.Update{
		{Path: "mergedIntoId", Value: snapBID},
		{Path: "mergedAt", Value: remergeAt},
	}); err != nil {
		t.Fatal(err)
	}
	staleRestoreAggID := prefix + "-act-remerged"
	t.Cleanup(func() {
		_, _ = db.Collection(aggregatesCollection).Doc(staleRestoreAggID).Delete(context.Background())
	})
	if _, err := aggStore.Create(ctx, domain.Aggregate{
		ID:         staleRestoreAggID,
		ActivityID: staleRestoreAggID,
		ActivityDetails: domain.ActivityInfo{
			InstanceID:        staleRestoreAggID,
			EstimatedGameMode: gamemode.IronBanner,
			Period:            remergeAt,
		},
		CharacterIDs: []string{charID},
		SnapshotIDs:  []string{snapBID},
		SnapshotLinks: map[string]domain.SnapshotLink{
			charID: {
				CharacterID:        charID,
				SnapshotID:         snapBID,
				OriginalSnapshotID: snapAID,
				ConfidenceLevel:    domain.ConfidenceHigh,
				ConfidenceSource:   domain.ConfidenceSourceSystem,
				CreatedAt:          remergeAt,
			},
		},
		Performance: map[string]domain.Performance{charID: makePerf(3, 1, 0, 0)},
	}); err != nil {
		t.Fatal(err)
	}
	staleRestoreCount, err := aggStore.RestoreSnapshotLinks(ctx, charID, snapBID, snapAID)
	if err != nil || staleRestoreCount != 0 {
		t.Fatalf("expected stale RestoreSnapshotLinks on re-merged A to be no-op, got count=%d err=%v", staleRestoreCount, err)
	}
}

func TestFirestoreEmulatorRestoreLegacyChain(t *testing.T) {
	if os.Getenv("FIRESTORE_EMULATOR_HOST") == "" {
		t.Skip("FIRESTORE_EMULATOR_HOST is required")
	}
	ctx := t.Context()
	db, err := firestore.NewClient(ctx, "gruntt-destiny-test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	prefix := "ot170-chain-" + db.Collection(snapshotsCollection).NewDoc().ID
	userID := prefix + "-user"
	charID := prefix + "-char"
	snapA := prefix + "-a"
	snapB := prefix + "-b"
	snapC := prefix + "-c"
	aggOnB := prefix + "-agg-b"
	aggOnC := prefix + "-agg-c"
	now := time.Now().UTC().Truncate(time.Second)

	t.Cleanup(func() {
		cleanupCtx := context.Background()
		for _, id := range []string{snapA, snapB, snapC} {
			_, _ = db.Collection(snapshotsCollection).Doc(id).Delete(cleanupCtx)
		}
		for _, id := range []string{aggOnB, aggOnC} {
			_, _ = db.Collection(aggregatesCollection).Doc(id).Delete(cleanupCtx)
		}
		_, _ = snapshotMetricsRef(db, charID).Delete(cleanupCtx)
	})

	snapStore := NewSnapshotStore(db)
	aggStore, statsStore := NewSnapshotMetricsStores(db, SnapshotMetricsConfig{})
	seedSnap := func(s domain.CharacterSnapshot) {
		t.Helper()
		if _, err := db.Collection(snapshotsCollection).Doc(s.ID).Set(ctx, toSnapshotDoc(s)); err != nil {
			t.Fatal(err)
		}
	}
	seedSnap(domain.CharacterSnapshot{ID: snapA, UserID: userID, CharacterID: charID, MergedIntoID: snapB, MergedAt: &now})
	seedSnap(domain.CharacterSnapshot{ID: snapB, UserID: userID, CharacterID: charID, MergedIntoID: snapC, MergedAt: &now, MergedFromIDs: []string{snapA}})
	seedSnap(domain.CharacterSnapshot{ID: snapC, UserID: userID, CharacterID: charID, MergedFromIDs: []string{snapB, snapA}})

	perf := func(kills float64) domain.Performance {
		return domain.Performance{
			PlayerStats: domain.PlayerStats{
				Kills:    domain.StatValuePair{Value: kills, Present: true},
				Deaths:   domain.StatValuePair{Value: 2, Present: true},
				Assists:  domain.StatValuePair{Value: 1, Present: true},
				Standing: domain.StatValuePair{Value: 0, Present: true},
			},
		}
	}
	for _, item := range []struct {
		aggID    string
		parentID string
		kills    float64
	}{
		{aggOnB, snapB, 10},
		{aggOnC, snapC, 14},
	} {
		if _, err := db.Collection(aggregatesCollection).Doc(item.aggID).Set(ctx, toAggregateDoc(domain.Aggregate{
			ID:              item.aggID,
			ActivityID:      item.aggID,
			ActivityDetails: domain.ActivityInfo{InstanceID: item.aggID, Period: now},
			CharacterIDs:    []string{charID},
			SnapshotIDs:     []string{item.parentID},
			SnapshotLinks: map[string]domain.SnapshotLink{
				charID: {CharacterID: charID, SnapshotID: item.parentID, OriginalSnapshotID: snapA, ConfidenceLevel: domain.ConfidenceHigh, ConfidenceSource: domain.ConfidenceSourceUser},
			},
			Performance: map[string]domain.Performance{charID: perf(item.kills)},
		})); err != nil {
			t.Fatal(err)
		}
		seededDoc, err := db.Collection(aggregatesCollection).Doc(item.aggID).Get(ctx)
		if err != nil {
			t.Fatal(err)
		}
		seededAgg, err := decodeAggregateDoc(seededDoc)
		if err != nil {
			t.Fatal(err)
		}
		if seededAgg.SnapshotLinks[charID].SnapshotID != item.parentID {
			t.Fatalf("expected seeded aggregate %s on %s before restore, got %+v", item.aggID, item.parentID, seededAgg.SnapshotLinks[charID])
		}
	}
	if _, err := statsStore.GetSnapshotMatchTotals(ctx, charID, ""); err != nil {
		t.Fatal(err)
	}

	svc := snapshot.NewService(snapStore, nil, nil, aggStore, nil)
	if _, err := svc.Restore(ctx, userID, snapA); err != nil {
		t.Fatalf("Restore(chain A) failed: %v", err)
	}

	rawB, err := db.Collection(snapshotsCollection).Doc(snapB).Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, has := rawB.Data()["mergedFromIds"]; has {
		t.Fatalf("expected stale mergedFromIds deleted from B, data=%v", rawB.Data())
	}
	gotC, err := snapStore.Get(ctx, snapC)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(gotC.MergedFromIDs, []string{snapB}) {
		t.Fatalf("expected C.MergedFromIDs=[%s], got %v", snapB, gotC.MergedFromIDs)
	}
	for _, aggID := range []string{aggOnB, aggOnC} {
		doc, err := db.Collection(aggregatesCollection).Doc(aggID).Get(ctx)
		if err != nil {
			t.Fatal(err)
		}
		agg, err := decodeAggregateDoc(doc)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(agg.SnapshotIDs, []string{snapA}) || agg.SnapshotLinks[charID].SnapshotID != snapA || agg.SnapshotLinks[charID].OriginalSnapshotID != "" {
			t.Fatalf("%s: expected rebound to A, got ids=%v link=%+v", aggID, agg.SnapshotIDs, agg.SnapshotLinks[charID])
		}
	}
	totals, err := statsStore.GetSnapshotMatchTotals(ctx, charID, "")
	if err != nil {
		t.Fatal(err)
	}
	wantA := stats.SnapshotMatchTotals{Games: 2, Kills: 24, Deaths: 4, Assists: 2, Wins: 2}
	if totals[snapA] != wantA || totals[snapB].Games != 0 || totals[snapC].Games != 0 {
		t.Fatalf("unexpected totals after chain restore: %+v", totals)
	}
}
