package firestore

import (
	"context"
	"os"
	"testing"
	"time"

	"oneTrick/core/aggregate"
	"oneTrick/core/domain"
	"oneTrick/core/inventory"
	"oneTrick/core/snapshot"

	"cloud.google.com/go/firestore"
)

type emulatorLiveLoadoutReader struct {
	loadout domain.Loadout
	ts      time.Time
}

func (r *emulatorLiveLoadoutReader) GetEquippedLoadout(context.Context, int64, int64, int64) (domain.Loadout, bool, error) {
	return r.loadout, true, nil
}

func (r *emulatorLiveLoadoutReader) GetLiveLoadout(context.Context, int64, int64, string) (domain.LiveLoadout, error) {
	return domain.LiveLoadout{Loadout: r.loadout, MintedAt: &r.ts}, nil
}

func (r *emulatorLiveLoadoutReader) HydrateLiveLoadout(context.Context, int64, int64, string, domain.LiveProfile) (domain.LiveLoadout, error) {
	return domain.LiveLoadout{Loadout: r.loadout, MintedAt: &r.ts}, nil
}

func TestFirestoreEmulatorArchivedLoadoutAttribution(t *testing.T) {
	if os.Getenv("FIRESTORE_EMULATOR_HOST") == "" {
		t.Skip("FIRESTORE_EMULATOR_HOST is required")
	}
	ctx := t.Context()
	db, err := firestore.NewClient(ctx, "gruntt-destiny-test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	prefix := "ot168-" + db.Collection(snapshotsCollection).NewDoc().ID
	userID := prefix + "-user"
	charID := prefix + "-char"
	snapAID := prefix + "-snap-a"
	snapBID := prefix + "-snap-b"
	actBaselineID := prefix + "-act-baseline"
	actID := prefix + "-act-1"
	sesID := prefix + "-ses-1"

	t.Cleanup(func() {
		cleanupCtx := context.Background()
		for _, snapID := range []string{snapAID, snapBID} {
			histDocs, _ := db.Collection(snapshotsCollection).Doc(snapID).Collection(historiesCollection).Documents(cleanupCtx).GetAll()
			for _, hd := range histDocs {
				_, _ = hd.Ref.Delete(cleanupCtx)
			}
			_, _ = db.Collection(snapshotsCollection).Doc(snapID).Delete(cleanupCtx)
		}
		for _, id := range []string{actBaselineID, actID} {
			aggDocs, _ := db.Collection(aggregatesCollection).Where("activityId", "==", id).Documents(cleanupCtx).GetAll()
			for _, ad := range aggDocs {
				_, _ = ad.Ref.Delete(cleanupCtx)
			}
		}
		_, _ = snapshotMetricsRef(db, charID).Delete(cleanupCtx)
	})

	loadoutA := domain.Loadout{
		inventory.KineticKey: {
			ItemHash: 111,
			Details:  domain.ItemProperties{BaseInfo: domain.BaseItemInfo{Name: "Kinetic Shared", InstanceID: "kin-1"}},
		},
		inventory.EnergyKey: {
			ItemHash: 222,
			Details:  domain.ItemProperties{BaseInfo: domain.BaseItemInfo{Name: "Energy Shared", InstanceID: "en-1"}},
		},
		inventory.PowerKey: {
			ItemHash: 401,
			Details:  domain.ItemProperties{BaseInfo: domain.BaseItemInfo{Name: "Archived Power Weapon", InstanceID: "pow-a"}},
		},
	}
	hashA, err := loadoutA.Hash()
	if err != nil {
		t.Fatal(err)
	}
	loadoutB := domain.Loadout{
		inventory.KineticKey: {
			ItemHash: 111,
			Details:  domain.ItemProperties{BaseInfo: domain.BaseItemInfo{Name: "Kinetic Shared", InstanceID: "kin-1"}},
		},
		inventory.EnergyKey: {
			ItemHash: 222,
			Details:  domain.ItemProperties{BaseInfo: domain.BaseItemInfo{Name: "Energy Shared", InstanceID: "en-1"}},
		},
		inventory.PowerKey: {
			ItemHash: 402,
			Details:  domain.ItemProperties{BaseInfo: domain.BaseItemInfo{Name: "Primary Power Weapon", InstanceID: "pow-b"}},
		},
	}
	hashB, err := loadoutB.Hash()
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC().Truncate(time.Second)
	snapStore := NewSnapshotStore(db)
	aggStore, statsStore := NewSnapshotMetricsStores(db, SnapshotMetricsConfig{})

	if _, err := db.Collection(snapshotsCollection).Doc(snapBID).Set(ctx, toSnapshotDoc(domain.CharacterSnapshot{
		ID:            snapBID,
		UserID:        userID,
		CharacterID:   charID,
		Hash:          hashB,
		Loadout:       loadoutB,
		MergedFromIDs: []string{snapAID},
		CreatedAt:     now.Add(-2 * time.Hour),
		UpdatedAt:     now.Add(-2 * time.Hour),
	})); err != nil {
		t.Fatal(err)
	}
	mergedAt := now.Add(-1 * time.Hour)
	if _, err := db.Collection(snapshotsCollection).Doc(snapAID).Set(ctx, toSnapshotDoc(domain.CharacterSnapshot{
		ID:           snapAID,
		UserID:       userID,
		CharacterID:  charID,
		Hash:         hashA,
		Loadout:      loadoutA,
		MergedIntoID: snapBID,
		MergedAt:     &mergedAt,
		CreatedAt:    now.Add(-3 * time.Hour),
		UpdatedAt:    now.Add(-1 * time.Hour),
	})); err != nil {
		t.Fatal(err)
	}

	live := &emulatorLiveLoadoutReader{loadout: loadoutA, ts: now}
	snapSvc := snapshot.NewService(snapStore, nil, live, aggStore, nil)
	aggSvc := aggregate.NewService(aggStore, aggStore, nil)

	checkInOpts := snapshot.SessionCheckInOptions{
		MembershipType:    3,
		HeartbeatInterval: 30 * time.Minute,
	}
	first, err := snapSvc.SaveSessionCheckIn(ctx, userID, "4611686018467484863", charID, checkInOpts)
	if err != nil {
		t.Fatalf("first SaveSessionCheckIn failed: %v", err)
	}
	if !first.HistoryRecorded || first.SnapshotID != snapBID || first.SnapshotHash != hashA {
		t.Fatalf("unexpected first check-in: %+v (want SnapshotID=%s Hash=%s)", first, snapBID, hashA)
	}

	histA, err := db.Collection(snapshotsCollection).Doc(snapAID).Collection(historiesCollection).Documents(ctx).GetAll()
	if err != nil {
		t.Fatal(err)
	}
	histB, err := db.Collection(snapshotsCollection).Doc(snapBID).Collection(historiesCollection).Documents(ctx).GetAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(histA) != 1 || len(histB) != 0 {
		t.Fatalf("expected 1 history doc under A and 0 under B, got A=%d B=%d", len(histA), len(histB))
	}
	var rawHist historyDoc
	if err := histA[0].DataTo(&rawHist); err != nil {
		t.Fatal(err)
	}
	if rawHist.Meta.PowerID != "401" {
		t.Fatalf("expected history meta PowerID=401, got %q", rawHist.Meta.PowerID)
	}

	checkInOpts.LastSnapshotID = first.SnapshotID
	checkInOpts.LastSnapshotHash = first.SnapshotHash
	checkInOpts.LastSnapshotRecordedAt = first.RecordedAt
	second, err := snapSvc.SaveSessionCheckIn(ctx, userID, "4611686018467484863", charID, checkInOpts)
	if err != nil {
		t.Fatalf("second SaveSessionCheckIn failed: %v", err)
	}
	if second.HistoryRecorded || second.SnapshotID != snapBID || second.SnapshotHash != hashA {
		t.Fatalf("expected throttled second check-in pointing at B with hashA, got %+v", second)
	}
	histAAfter, err := db.Collection(snapshotsCollection).Doc(snapAID).Collection(historiesCollection).Documents(ctx).GetAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(histAAfter) != 1 {
		t.Fatalf("expected heartbeat throttle to skip second write under A, got %d", len(histAAfter))
	}

	weapons := map[string]domain.WeaponMetrics{
		"111": {ReferenceID: 111},
		"222": {ReferenceID: 222},
		"401": {ReferenceID: 401},
	}
	matchedSnap, link, err := snapSvc.FindBestFit(ctx, userID, charID, time.Now().UTC(), weapons)
	if err != nil {
		t.Fatalf("FindBestFit failed: %v", err)
	}
	if matchedSnap == nil || matchedSnap.ID != snapAID {
		t.Fatalf("expected FindBestFit to return archived A (%s), got %+v", snapAID, matchedSnap)
	}
	if link.SnapshotID != snapBID || link.OriginalSnapshotID != snapAID {
		t.Fatalf("expected link snapshotId=%s originalSnapshotId=%s, got %+v", snapBID, snapAID, link)
	}

	perf := matchedSnap.EnrichPerformance(domain.Performance{
		HasWeaponStats: true,
		Weapons:        weapons,
		PlayerStats: domain.PlayerStats{
			Kills:    domain.StatValuePair{Value: 11, Present: true},
			Deaths:   domain.StatValuePair{Value: 4, Present: true},
			Assists:  domain.StatValuePair{Value: 3, Present: true},
			Standing: domain.StatValuePair{Value: 0, Present: true},
		},
	})
	if got := perf.Weapons["401"].Properties; got == nil || got.BaseInfo.Name != "Archived Power Weapon" || got.BaseInfo.InstanceID != "pow-a" {
		t.Fatalf("expected performance.Weapons[401] enriched from A, got %+v", got)
	}

	// Seed a baseline match on B and warm the persisted characterSnapshotMetrics document
	// so the post-upsert assertion proves an incremental delta was applied (not a cold rebuild).
	if _, err := aggSvc.UpsertSessionActivity(ctx, charID, domain.ActivityInfo{
		InstanceID: actBaselineID,
		Mode:       "Iron Banner",
		Period:     now.Add(-90 * time.Minute),
	}, domain.SnapshotLink{
		CharacterID:      charID,
		SessionID:        sesID,
		SnapshotID:       snapBID,
		ConfidenceLevel:  domain.ConfidenceHigh,
		ConfidenceSource: domain.ConfidenceSourceSystem,
		CreatedAt:        now.Add(-90 * time.Minute),
	}, domain.Performance{
		PlayerStats: domain.PlayerStats{
			Kills:    domain.StatValuePair{Value: 7, Present: true},
			Deaths:   domain.StatValuePair{Value: 3, Present: true},
			Assists:  domain.StatValuePair{Value: 2, Present: true},
			Standing: domain.StatValuePair{Value: 0, Present: true},
		},
	}); err != nil {
		t.Fatalf("seed baseline aggregate failed: %v", err)
	}
	if initialTotals, err := statsStore.GetSnapshotMatchTotals(ctx, charID, ""); err != nil {
		t.Fatalf("warming GetSnapshotMatchTotals failed: %v", err)
	} else if gotB := initialTotals[snapBID]; gotB.Games != 1 || gotB.Kills != 7 {
		t.Fatalf("expected warmed baseline totals for B (games=1 kills=7), got %+v", gotB)
	}
	warmSnap, err := snapshotMetricsRef(db, charID).Get(ctx)
	if err != nil {
		t.Fatalf("expected warmed characterSnapshotMetrics doc before upsert: %v", err)
	}
	warmDoc, err := readSnapshotMetricsDoc(warmSnap)
	if err != nil {
		t.Fatal(err)
	}
	warmTotals, err := warmDoc.decodeTotals()
	if err != nil || warmTotals[""][snapBID].Games != 1 || warmTotals[""][snapBID].Kills != 7 {
		t.Fatalf("expected persisted warm metrics doc for B before upsert, got %+v err=%v", warmTotals, err)
	}

	link.SessionID = sesID
	_, err = aggSvc.UpsertSessionActivity(ctx, charID, domain.ActivityInfo{
		InstanceID: actID,
		Mode:       "Iron Banner",
		Period:     now.Add(2 * time.Minute),
	}, link, perf)
	if err != nil {
		t.Fatalf("UpsertSessionActivity failed: %v", err)
	}

	aggDoc, found, err := aggStore.GetByActivityID(ctx, actID)
	if err != nil || !found {
		t.Fatalf("GetByActivityID failed: found=%v err=%v", found, err)
	}
	savedLink := aggDoc.SnapshotLinks[charID]
	if savedLink.SnapshotID != snapBID || savedLink.OriginalSnapshotID != snapAID {
		t.Fatalf("expected persisted aggregate link snapshotId=%s originalSnapshotId=%s, got %+v", snapBID, snapAID, savedLink)
	}
	if got := aggDoc.Performance[charID].Weapons["401"].Properties; got == nil || got.BaseInfo.Name != "Archived Power Weapon" {
		t.Fatalf("expected persisted performance.Weapons[401] from A, got %+v", got)
	}

	afterSnap, err := snapshotMetricsRef(db, charID).Get(ctx)
	if err != nil {
		t.Fatalf("expected persisted characterSnapshotMetrics doc after upsert: %v", err)
	}
	afterDoc, err := readSnapshotMetricsDoc(afterSnap)
	if err != nil {
		t.Fatal(err)
	}
	afterTotals, err := afterDoc.decodeTotals()
	if err != nil {
		t.Fatal(err)
	}
	if gotB := afterTotals[""][snapBID]; gotB.Games != 2 || gotB.Kills != 18 {
		t.Fatalf("expected persisted metrics B incremented to games=2 kills=18, got %+v (all=%+v)", gotB, afterTotals[""])
	}
	if gotA, exists := afterTotals[""][snapAID]; exists {
		t.Fatalf("expected no characterSnapshotMetrics entry for archived A (%s), got %+v", snapAID, gotA)
	}

	// Add a stale history entry (>24h old) on A to verify CopyHistoryToTarget bounds
	// copies by the pending-tick window and fences concurrent check-ins on A.
	staleTime := now.Add(-48 * time.Hour)
	if _, err := snapStore.CreateHistory(ctx, domain.HistoryEntry{
		ParentID:    snapAID,
		UserID:      userID,
		CharacterID: charID,
		Timestamp:   staleTime,
		Meta:        loadoutA.HistoryMeta(),
	}, staleTime); err != nil {
		t.Fatalf("seed stale history failed: %v", err)
	}

	// Verify deleting archived A preserves only recent history under B.
	if err := snapSvc.Delete(ctx, snapAID, userID); err != nil {
		t.Fatalf("Delete(snapA) failed: %v", err)
	}
	reparentedHistB, err := db.Collection(snapshotsCollection).Doc(snapBID).Collection(historiesCollection).Documents(ctx).GetAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(reparentedHistB) != 1 {
		t.Fatalf("expected 1 recent history doc copied under B after deleting A, got %d", len(reparentedHistB))
	}
	var preservedRaw historyDoc
	if err := reparentedHistB[0].DataTo(&preservedRaw); err != nil {
		t.Fatal(err)
	}
	if preservedRaw.ParentID != snapBID || preservedRaw.Meta.PowerID != "401" {
		t.Fatalf("expected preserved history parentId=%s powerId=401, got parentId=%s powerId=%s", snapBID, preservedRaw.ParentID, preservedRaw.Meta.PowerID)
	}

	// Verify CopyHistoryToTarget fences concurrent writes on a deleting snapshot
	// through both CreateHistoryForArchived and CreateHistory without writing any docs.
	snapCID := prefix + "-snap-c"
	snapDID := prefix + "-snap-d"
	t.Cleanup(func() {
		cleanupCtx := context.Background()
		for _, id := range []string{snapCID, snapDID} {
			histDocs, _ := db.Collection(snapshotsCollection).Doc(id).Collection(historiesCollection).Documents(cleanupCtx).GetAll()
			for _, hd := range histDocs {
				_, _ = hd.Ref.Delete(cleanupCtx)
			}
			_, _ = db.Collection(snapshotsCollection).Doc(id).Delete(cleanupCtx)
		}
	})
	if _, err := db.Collection(snapshotsCollection).Doc(snapCID).Set(ctx, toSnapshotDoc(domain.CharacterSnapshot{
		ID:           snapCID,
		UserID:       userID,
		CharacterID:  charID,
		Hash:         hashA + "-c",
		Loadout:      loadoutA,
		MergedIntoID: snapBID,
		MergedAt:     &mergedAt,
		CreatedAt:    now.Add(-3 * time.Hour),
		UpdatedAt:    now.Add(-1 * time.Hour),
	})); err != nil {
		t.Fatal(err)
	}
	if _, err := snapStore.CopyHistoryToTarget(ctx, snapCID, snapBID, now.Add(-24*time.Hour)); err != nil {
		t.Fatalf("CopyHistoryToTarget(snapC) failed: %v", err)
	}
	if _, err := snapStore.CreateHistoryForArchived(ctx, domain.HistoryEntry{
		ParentID:    snapCID,
		UserID:      userID,
		CharacterID: charID,
		Timestamp:   now,
		Meta:        loadoutA.HistoryMeta(),
	}, snapBID, now); err != domain.ErrSnapshotNotFound {
		t.Fatalf("expected ErrSnapshotNotFound from CreateHistoryForArchived on deleting snapshot, got %v", err)
	}
	if _, err := snapStore.CreateHistory(ctx, domain.HistoryEntry{
		ParentID:    snapCID,
		UserID:      userID,
		CharacterID: charID,
		Timestamp:   now,
		Meta:        loadoutA.HistoryMeta(),
	}, now); err != domain.ErrSnapshotNotFound {
		t.Fatalf("expected ErrSnapshotNotFound from CreateHistory on deleting snapshot, got %v", err)
	}
	if histC, err := db.Collection(snapshotsCollection).Doc(snapCID).Collection(historiesCollection).Documents(ctx).GetAll(); err != nil || len(histC) != 0 {
		t.Fatalf("expected 0 histories written to fenced snapC, got %d err=%v", len(histC), err)
	}

	// Verify CopyHistoryToTarget returns ErrSnapshotRevisionConflict and releases the fence
	// when the destination snapshot has been archived concurrently.
	if _, err := db.Collection(snapshotsCollection).Doc(snapCID).Update(ctx, []firestore.Update{
		{Path: "deletingUntil", Value: firestore.Delete},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Collection(snapshotsCollection).Doc(snapDID).Set(ctx, toSnapshotDoc(domain.CharacterSnapshot{
		ID:           snapDID,
		UserID:       userID,
		CharacterID:  charID,
		Hash:         hashA + "-d",
		Loadout:      loadoutA,
		MergedIntoID: prefix + "-missing-mid",
		MergedAt:     &mergedAt,
		CreatedAt:    now.Add(-3 * time.Hour),
		UpdatedAt:    now.Add(-1 * time.Hour),
	})); err != nil {
		t.Fatal(err)
	}
	if _, err := snapStore.CopyHistoryToTarget(ctx, snapCID, snapDID, now.Add(-24*time.Hour)); err != domain.ErrSnapshotRevisionConflict {
		t.Fatalf("expected ErrSnapshotRevisionConflict when target is archived, got %v", err)
	}
	// Fence should have been released so check-in on snapC succeeds immediately.
	if _, err := snapStore.CreateHistoryForArchived(ctx, domain.HistoryEntry{
		ParentID:    snapCID,
		UserID:      userID,
		CharacterID: charID,
		Timestamp:   now,
		Meta:        loadoutA.HistoryMeta(),
	}, snapBID, now); err != nil {
		t.Fatalf("expected fence released after failed CopyHistoryToTarget, got %v", err)
	}

	// Verify CreateHistoryForArchived returns ErrSnapshotRevisionConflict when A points to a missing intermediate snapshot.
	if _, err := snapStore.CreateHistoryForArchived(ctx, domain.HistoryEntry{
		ParentID:    snapDID,
		UserID:      userID,
		CharacterID: charID,
		Timestamp:   now,
		Meta:        loadoutA.HistoryMeta(),
	}, snapBID, now); err != domain.ErrSnapshotRevisionConflict {
		t.Fatalf("expected ErrSnapshotRevisionConflict for missing intermediate snapshot, got %v", err)
	}
}
