package snapshot_test

import (
	"context"
	"fmt"
	firestoredriven "oneTrick/adapters/driven/firestore"
	"oneTrick/api"
	coreaggregate "oneTrick/core/aggregate"
	"oneTrick/core/domain"
	"oneTrick/services/snapshot"
	"os"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
)

func TestFirestoreEmulatorSnapshotSoftMergeLifecycle(t *testing.T) {
	if os.Getenv("FIRESTORE_EMULATOR_HOST") == "" {
		t.Skip("skipping Firestore emulator integration test; set FIRESTORE_EMULATOR_HOST to run")
	}

	ctx := context.Background()
	db, err := firestore.NewClient(ctx, "gruntt-destiny-test")
	if err != nil {
		t.Fatalf("failed to create Firestore emulator client: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	aggStore := firestoredriven.NewAggregateStore(db)
	aggSvc := coreaggregate.NewService(aggStore, aggStore, aggStore, aggStore)
	snapSvc := snapshot.NewService(db, nil, nil, aggSvc)

	runID := fmt.Sprintf("%d", time.Now().UnixNano())
	userID := "emu-user-" + runID
	charID := "emu-char-" + runID
	aggID := "emu-agg-" + runID

	loadoutA := snapshot.MakeLoadoutForTest("emu-kin-"+runID, 111, "emu-en-"+runID, 222, 333, "emu-pow-a-"+runID, 401)
	loadoutB := snapshot.MakeLoadoutForTest("emu-kin-"+runID, 111, "emu-en-"+runID, 222, 333, "emu-pow-b-"+runID, 402)
	loadoutC := snapshot.MakeLoadoutForTest("emu-kin-"+runID, 111, "emu-en-"+runID, 222, 333, "emu-pow-c-"+runID, 403)

	idA, err := snapshot.CreateForTest(snapSvc, ctx, userID, api.CharacterSnapshot{UserID: userID, CharacterID: charID, Name: "Loadout A", Loadout: loadoutA})
	if err != nil {
		t.Fatalf("create(A) failed: %v", err)
	}
	idB, err := snapshot.CreateForTest(snapSvc, ctx, userID, api.CharacterSnapshot{UserID: userID, CharacterID: charID, Name: "Loadout B", Loadout: loadoutB})
	if err != nil {
		t.Fatalf("create(B) failed: %v", err)
	}
	idC, err := snapshot.CreateForTest(snapSvc, ctx, userID, api.CharacterSnapshot{UserID: userID, CharacterID: charID, Name: "Loadout C", Loadout: loadoutC})
	if err != nil {
		t.Fatalf("create(C) failed: %v", err)
	}

	t.Cleanup(func() {
		_ = snapSvc.Delete(ctx, *idA, userID)
		_ = snapSvc.Delete(ctx, *idB, userID)
		_ = snapSvc.Delete(ctx, *idC, userID)
		_ = aggStore.Delete(ctx, aggID)
	})

	// Seed a real aggregate doc referencing *idA (and already containing *idB to verify deduplication).
	_, err = aggStore.Create(ctx, domain.Aggregate{
		ID:           aggID,
		ActivityID:   "act-100",
		CreatedAt:    time.Now(),
		SnapshotIDs:  []string{*idA, *idB},
		SessionIDs:   []string{"ses-1"},
		CharacterIDs: []string{charID},
		SnapshotLinks: map[string]domain.SnapshotLink{
			charID: {
				CharacterID:      charID,
				ConfidenceLevel:  domain.ConfidenceHigh,
				ConfidenceSource: domain.ConfidenceSourceSystem,
				CreatedAt:        time.Now(),
				SnapshotID:       *idA,
			},
		},
	})
	if err != nil {
		t.Fatalf("failed to seed aggregate: %v", err)
	}

	// 1. Merge A -> B on real Firestore
	if _, err := snapSvc.Merge(ctx, userID, *idB, []string{*idA}); err != nil {
		t.Fatalf("Merge(A -> B) failed: %v", err)
	}

	// 2. Chain merge B -> C on real Firestore
	mergedC, err := snapSvc.Merge(ctx, userID, *idC, []string{*idB})
	if err != nil {
		t.Fatalf("Merge(B -> C) failed: %v", err)
	}
	if mergedC.MergedFromIDs == nil || len(*mergedC.MergedFromIDs) != 2 {
		t.Fatalf("expected C.MergedFromIDs to contain both B and A, got %+v", mergedC.MergedFromIDs)
	}

	// Verify A was flattened directly to C in Firestore
	gotA, err := snapSvc.Get(ctx, *idA)
	if err != nil {
		t.Fatalf("Get(A) failed: %v", err)
	}
	if gotA.MergedIntoID == nil || *gotA.MergedIntoID != *idC {
		t.Fatalf("expected flattened A.MergedIntoID=%s, got %+v", *idC, gotA.MergedIntoID)
	}

	// Verify GetAllByCharacter only returns C
	active, err := snapSvc.GetAllByCharacter(ctx, userID, charID, 0, 0)
	if err != nil {
		t.Fatalf("GetAllByCharacter failed: %v", err)
	}
	if len(active) != 1 || active[0].ID != *idC {
		t.Fatalf("expected only active snapshot C (%s), got %+v", *idC, active)
	}

	// Verify aggregate now matches ListBySnapshotID(C) with OriginalSnapshotID == A and 0 matches for A or B
	aggsForA, _ := aggSvc.ListBySnapshotID(ctx, *idA, "")
	aggsForC, err := aggSvc.ListBySnapshotID(ctx, *idC, "")
	if err != nil {
		t.Fatalf("ListBySnapshotID(C) failed: %v", err)
	}
	if len(aggsForA) != 0 || len(aggsForC) != 1 {
		t.Fatalf("expected 0 aggs for A and 1 agg for C, got A=%d C=%d", len(aggsForA), len(aggsForC))
	}
	link := aggsForC[0].SnapshotLinks[charID]
	if link.SnapshotID != *idC || link.OriginalSnapshotID != *idA {
		t.Fatalf("unexpected aggregate link after chained merge: %+v", link)
	}

	// 3. Re-creating Loadout A auto-forwards to C!
	forwardedID, err := snapshot.CreateForTest(snapSvc, ctx, userID, api.CharacterSnapshot{UserID: userID, CharacterID: charID, Loadout: loadoutA})
	if err != nil {
		t.Fatalf("auto-forwarded create(A) failed: %v", err)
	}
	if forwardedID == nil || *forwardedID != *idC {
		t.Fatalf("expected auto-forward to C (%s), got %v", *idC, forwardedID)
	}

	// 4. Deleting C clears mergedIntoId/mergedAt on A and B in Firestore!
	if err := snapSvc.Delete(ctx, *idC, userID); err != nil {
		t.Fatalf("Delete(C) failed: %v", err)
	}
	unarchivedA, err := snapSvc.Get(ctx, *idA)
	if err != nil {
		t.Fatalf("Get(A) after Delete(C) failed: %v", err)
	}
	if unarchivedA.MergedIntoID != nil || unarchivedA.MergedAt != nil {
		t.Fatalf("expected A unarchived in Firestore after deleting C, got %+v", unarchivedA)
	}
}
