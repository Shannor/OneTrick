package firestore

import (
	"context"
	"errors"
	"fmt"
	"oneTrick/core/domain"
	"oneTrick/core/inventory"
	coresnapshot "oneTrick/core/snapshot"
	"os"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
)

func makeStoreTestLoadout(kinInst string, kinHash int64, enInst string, enHash int64, subHash int64, powInst string, powHash int64) domain.Loadout {
	kinBucket := int64(inventory.Kinetic)
	enBucket := int64(inventory.Energy)
	subBucket := int64(inventory.SubClass)
	powBucket := int64(inventory.Power)
	return domain.Loadout{
		inventory.KineticKey: {
			InstanceID: kinInst,
			ItemHash:   kinHash,
			BucketHash: &kinBucket,
			Name:       "Kinetic Weapon",
			Details: domain.ItemProperties{
				CharacterID: "char-1",
				BaseInfo:    domain.BaseItemInfo{InstanceID: kinInst, ItemHash: kinHash, BucketHash: inventory.Kinetic},
				Perks:       []domain.Perk{{Hash: 101, Name: "Perk 1", Description: "Desc"}},
				Stats:       map[string]domain.GunStat{"range": {Hash: 1, Value: 75, Name: "Range"}},
				HasSockets:  true,
				Sockets:     []domain.Socket{{PlugHash: 500, Name: "Mod"}},
			},
		},
		inventory.EnergyKey: {
			InstanceID: enInst,
			ItemHash:   enHash,
			BucketHash: &enBucket,
			Details: domain.ItemProperties{
				BaseInfo: domain.BaseItemInfo{InstanceID: enInst, ItemHash: enHash, BucketHash: inventory.Energy},
			},
		},
		inventory.SubClassKey: {
			InstanceID: "sub-inst",
			ItemHash:   subHash,
			BucketHash: &subBucket,
			Details: domain.ItemProperties{
				BaseInfo: domain.BaseItemInfo{InstanceID: "sub-inst", ItemHash: subHash, BucketHash: inventory.SubClass},
			},
		},
		inventory.PowerKey: {
			InstanceID: powInst,
			ItemHash:   powHash,
			BucketHash: &powBucket,
			Details: domain.ItemProperties{
				BaseInfo: domain.BaseItemInfo{InstanceID: powInst, ItemHash: powHash, BucketHash: inventory.Power},
			},
		},
	}
}

func TestSnapshotAndHistoryDocRoundTrip(t *testing.T) {
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	mergedAt := now.Add(5 * time.Minute)
	orig := domain.CharacterSnapshot{
		ID:            "snap-1",
		Name:          "Trials Loadout",
		Description:   "Flawless run",
		UserID:        "user-1",
		Hash:          "hash-1",
		CharacterID:   "char-1",
		CreatedAt:     now,
		UpdatedAt:     mergedAt,
		Loadout:       makeStoreTestLoadout("kin-1", 111, "en-1", 222, 333, "pow-1", 444),
		Stats:         map[string]domain.ClassStat{"mobility": {Name: "Mobility", StatCategory: 1, AggregationType: 2, Value: 100}},
		MergedIntoID:  "snap-target",
		MergedAt:      &mergedAt,
		MergedFromIDs: []string{"snap-old"},
		ArmorSetBonuses: []domain.ArmorSetBonus{
			{
				SetHash:     1000,
				SetName:     "Techsec",
				ActiveCount: 2,
				ActivePerks: []domain.ArmorSetBonusPerk{
					{RequiredSetCount: 2, Hash: 9001, Name: "Bonus", Description: "Shield", IconPath: "/icon.png"},
				},
			},
		},
	}

	roundTripped := fromSnapshotDoc(toSnapshotDoc(orig))
	if roundTripped.ID != orig.ID || roundTripped.Name != orig.Name || roundTripped.Description != orig.Description {
		t.Fatalf("basic fields mismatch: %+v", roundTripped)
	}
	if roundTripped.MergedIntoID != "snap-target" || !slices.Equal(roundTripped.MergedFromIDs, []string{"snap-old"}) {
		t.Fatalf("merge fields mismatch: %+v", roundTripped)
	}
	gotStat := roundTripped.Stats["mobility"]
	if gotStat.StatCategory != 1 || gotStat.AggregationType != 2 || gotStat.Value != 100 {
		t.Fatalf("class stat fields mismatch: %+v", gotStat)
	}
	if len(roundTripped.ArmorSetBonuses) != 1 || roundTripped.ArmorSetBonuses[0].ActivePerks[0].Description != "Shield" {
		t.Fatalf("armor set bonuses mismatch: %+v", roundTripped.ArmorSetBonuses)
	}
	if !roundTripped.Loadout[inventory.KineticKey].Details.HasSockets || len(roundTripped.Loadout[inventory.KineticKey].Details.Sockets) != 1 {
		t.Fatalf("sockets mismatch: %+v", roundTripped.Loadout[inventory.KineticKey].Details)
	}

	hist := domain.HistoryEntry{
		ID:          "h-1",
		UserID:      "user-1",
		CharacterID: "char-1",
		ParentID:    "snap-1",
		Timestamp:   now,
		Meta:        domain.HistoryMeta{KineticID: "111", EnergyID: "222", PowerID: "444"},
	}
	gotHist := fromHistoryDoc(toHistoryDoc(hist))
	if !reflect.DeepEqual(gotHist, hist) {
		t.Fatalf("history round-trip mismatch: got %+v, want %+v", gotHist, hist)
	}
}

type staticLiveLoadout struct {
	loadout domain.Loadout
	ts      time.Time
}

func (s *staticLiveLoadout) GetEquippedLoadout(context.Context, int64, int64, int64) (domain.Loadout, bool, error) {
	return s.loadout, true, nil
}

func (s *staticLiveLoadout) GetLiveLoadout(_ context.Context, _ int64, _ int64, _ string) (domain.LiveLoadout, error) {
	return domain.LiveLoadout{
		Loadout:  s.loadout,
		Stats:    map[string]domain.ClassStat{},
		MintedAt: &s.ts,
	}, nil
}

func (s *staticLiveLoadout) HydrateLiveLoadout(ctx context.Context, membershipID, membershipType int64, characterID string, _ domain.LiveProfile) (domain.LiveLoadout, error) {
	return s.GetLiveLoadout(ctx, membershipID, membershipType, characterID)
}

type staticUserReader struct{}

func (staticUserReader) GetUser(_ context.Context, userID string) (domain.User, error) {
	return domain.User{
		ID:          userID,
		Memberships: []domain.Membership{{ID: "4611686018467484863", Type: 3}},
	}, nil
}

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

	aggStore := NewAggregateStore(db)
	snapStore := NewSnapshotStore(db)

	runID := fmt.Sprintf("%d", time.Now().UnixNano())
	userID := "emu-user-" + runID
	charID := "emu-char-" + runID
	aggID := "emu-agg-" + runID
	now := time.Now()

	loadoutA := makeStoreTestLoadout("emu-kin-"+runID, 111, "emu-en-"+runID, 222, 333, "emu-pow-a-"+runID, 401)
	loadoutB := makeStoreTestLoadout("emu-kin-"+runID, 111, "emu-en-"+runID, 222, 333, "emu-pow-b-"+runID, 402)
	loadoutC := makeStoreTestLoadout("emu-kin-"+runID, 111, "emu-en-"+runID, 222, 333, "emu-pow-c-"+runID, 403)

	live := &staticLiveLoadout{loadout: loadoutA, ts: now}
	snapSvc := coresnapshot.NewService(snapStore, staticUserReader{}, live, aggStore, nil)

	snapA, err := snapSvc.Save(ctx, userID, "4611686018467484863", charID)
	if err != nil {
		t.Fatalf("Save(A) failed: %v", err)
	}
	live.loadout = loadoutB
	snapB, err := snapSvc.Save(ctx, userID, "4611686018467484863", charID)
	if err != nil {
		t.Fatalf("Save(B) failed: %v", err)
	}
	live.loadout = loadoutC
	snapC, err := snapSvc.Save(ctx, userID, "4611686018467484863", charID)
	if err != nil {
		t.Fatalf("Save(C) failed: %v", err)
	}

	t.Cleanup(func() {
		_ = snapSvc.Delete(ctx, snapA.ID, userID)
		_ = snapSvc.Delete(ctx, snapB.ID, userID)
		_ = snapSvc.Delete(ctx, snapC.ID, userID)
		_ = aggStore.Delete(ctx, aggID)
	})

	_, err = aggStore.Create(ctx, domain.Aggregate{
		ID:           aggID,
		ActivityID:   "act-100",
		CreatedAt:    now,
		SnapshotIDs:  []string{snapA.ID, snapB.ID},
		SessionIDs:   []string{"ses-1"},
		CharacterIDs: []string{charID},
		SnapshotLinks: map[string]domain.SnapshotLink{
			charID: {
				CharacterID:      charID,
				ConfidenceLevel:  domain.ConfidenceHigh,
				ConfidenceSource: domain.ConfidenceSourceSystem,
				CreatedAt:        now,
				SnapshotID:       snapA.ID,
			},
		},
	})
	if err != nil {
		t.Fatalf("failed to seed aggregate: %v", err)
	}

	focusedA, err := snapSvc.SetFocus(ctx, userID, snapA.ID, true)
	if err != nil {
		t.Fatalf("SetFocus(A, true) failed: %v", err)
	}
	if !focusedA.IsFocused || focusedA.FocusedAt == nil {
		t.Fatalf("expected focusedA focused with timestamp, got %+v", focusedA)
	}

	mergedB, err := snapSvc.Merge(ctx, userID, snapB.ID, []string{snapA.ID})
	if err != nil {
		t.Fatalf("Merge(A -> B) failed: %v", err)
	}
	if !mergedB.IsFocused || mergedB.FocusedAt == nil {
		t.Fatalf("expected focus transferred to B on merge, got %+v", mergedB)
	}
	mergedC, err := snapSvc.Merge(ctx, userID, snapC.ID, []string{snapB.ID})
	if err != nil {
		t.Fatalf("Merge(B -> C) failed: %v", err)
	}
	if len(mergedC.MergedFromIDs) != 2 {
		t.Fatalf("expected C.MergedFromIDs len 2, got %v", mergedC.MergedFromIDs)
	}
	if !mergedC.IsFocused || mergedC.FocusedAt == nil {
		t.Fatalf("expected focus transferred to C on chained merge, got %+v", mergedC)
	}

	gotA, err := snapSvc.Get(ctx, snapA.ID)
	if err != nil {
		t.Fatalf("Get(A) failed: %v", err)
	}
	if gotA.MergedIntoID != snapC.ID {
		t.Fatalf("expected flattened A.MergedIntoID=%s, got %q", snapC.ID, gotA.MergedIntoID)
	}
	if gotA.IsFocused || gotA.FocusedAt != nil {
		t.Fatalf("expected archived A focus cleared in Firestore, got %+v", gotA)
	}

	aggsForA, _ := aggStore.ListBySnapshotID(ctx, snapA.ID, "")
	aggsForC, err := aggStore.ListBySnapshotID(ctx, snapC.ID, "")
	if err != nil {
		t.Fatalf("ListBySnapshotID(C) failed: %v", err)
	}
	if len(aggsForA) != 0 || len(aggsForC) != 1 {
		t.Fatalf("expected 0 aggs for A and 1 agg for C, got A=%d C=%d", len(aggsForA), len(aggsForC))
	}
	if link := aggsForC[0].SnapshotLinks[charID]; link.SnapshotID != snapC.ID || link.OriginalSnapshotID != snapA.ID {
		t.Fatalf("unexpected aggregate link after chained merge: %+v", link)
	}

	live.loadout = loadoutA
	forwarded, err := snapSvc.Save(ctx, userID, "4611686018467484863", charID)
	if err != nil {
		t.Fatalf("auto-forwarded Save(A) failed: %v", err)
	}
	if forwarded.ID != snapC.ID {
		t.Fatalf("expected auto-forward to %s, got %s", snapC.ID, forwarded.ID)
	}

	if _, err := snapSvc.Update(ctx, userID, snapC.ID, coresnapshot.UpdateInput{
		Name:           "Trials C",
		Description:    "Temp notes",
		HasDescription: true,
	}); err != nil {
		t.Fatalf("Update(set description) failed: %v", err)
	}
	clearedC, err := snapSvc.Update(ctx, userID, snapC.ID, coresnapshot.UpdateInput{
		Description:    "",
		HasDescription: true,
	})
	if err != nil {
		t.Fatalf("Update(clear description) failed: %v", err)
	}
	if clearedC.Name != "Trials C" || clearedC.Description != "" {
		t.Fatalf("expected cleared description on snapC, got %+v", clearedC)
	}

	if err := snapSvc.Delete(ctx, snapC.ID, userID); err != nil {
		t.Fatalf("Delete(C) failed: %v", err)
	}
	_, createHistErr := snapStore.CreateHistory(ctx, domain.HistoryEntry{
		ParentID:    snapC.ID,
		UserID:      userID,
		CharacterID: charID,
		Timestamp:   now.Add(time.Minute),
	}, now.Add(time.Minute))
	if !errors.Is(createHistErr, domain.ErrSnapshotNotFound) {
		t.Fatalf("expected ErrSnapshotNotFound when CreateHistory targets deleted snapshot, got %v", createHistErr)
	}
	if parentDoc, getErr := db.Collection(snapshotsCollection).Doc(snapC.ID).Get(ctx); getErr == nil && parentDoc.Exists() {
		t.Fatalf("expected deleted snapC not to be resurrected by CreateHistory, got %v", parentDoc.Data())
	}
	remHistories, err := db.Collection(snapshotsCollection).Doc(snapC.ID).Collection(historiesCollection).Documents(ctx).GetAll()
	if err != nil {
		t.Fatalf("fetching snapC histories after Delete failed: %v", err)
	}
	if len(remHistories) != 0 {
		t.Fatalf("expected 0 remaining histories for deleted snapC, got %d", len(remHistories))
	}
	unarchivedA, err := snapSvc.Get(ctx, snapA.ID)
	if err != nil {
		t.Fatalf("Get(A) after Delete(C) failed: %v", err)
	}
	if unarchivedA.IsArchived() || unarchivedA.MergedAt != nil || unarchivedA.IsFocused || unarchivedA.FocusedAt != nil {
		t.Fatalf("expected A unarchived and unfocused after deleting C, got %+v", unarchivedA)
	}
}

func TestSnapshotDocFocusRoundTrip(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	focusedAt := now.Add(-30 * time.Minute)

	active := domain.CharacterSnapshot{
		ID:          "snap-focused",
		Name:        "Focus Build",
		UserID:      "u1",
		CharacterID: "c1",
		CreatedAt:   now,
		UpdatedAt:   now,
		IsFocused:   true,
		FocusedAt:   new(focusedAt),
	}
	doc := toSnapshotDoc(active)
	if !doc.IsFocused || doc.FocusedAt == nil || !doc.FocusedAt.Equal(focusedAt) {
		t.Fatalf("expected focused snapshotDoc, got %+v", doc)
	}
	decoded := fromSnapshotDoc(doc)
	if !decoded.IsFocused || decoded.FocusedAt == nil || !decoded.FocusedAt.Equal(focusedAt) {
		t.Fatalf("expected focused domain snapshot after round trip, got %+v", decoded)
	}

	archived := active
	archived.MergedIntoID = "target-1"
	archivedDoc := toSnapshotDoc(archived)
	if archivedDoc.IsFocused || archivedDoc.FocusedAt != nil {
		t.Fatalf("expected archived snapshotDoc to clear focus fields, got %+v", archivedDoc)
	}
}

func TestFirestoreEmulatorConcurrentSetFocusEnforcesCap(t *testing.T) {
	if os.Getenv("FIRESTORE_EMULATOR_HOST") == "" {
		t.Skip("set FIRESTORE_EMULATOR_HOST to run Firestore emulator integration tests")
	}

	ctx := t.Context()
	db, err := firestore.NewClient(ctx, "demo-onetrick")
	if err != nil {
		t.Fatalf("failed to create Firestore emulator client: %v", err)
	}
	defer db.Close()

	snapStore := NewSnapshotStore(db)
	snapSvc := coresnapshot.NewService(snapStore, nil, nil, nil, nil)

	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	userID := "user-focus-race-" + suffix
	charID := "char-focus-race-" + suffix
	now := time.Now().UTC().Truncate(time.Microsecond)

	ids := make([]string, 0, 4)
	for i := range 4 {
		created, err := snapStore.Create(ctx, domain.CharacterSnapshot{
			ID:          fmt.Sprintf("snap-race-%s-%d", suffix, i),
			Name:        fmt.Sprintf("Build %d", i),
			UserID:      userID,
			CharacterID: charID,
			Hash:        fmt.Sprintf("hash-%s-%d", suffix, i),
			CreatedAt:   now,
			UpdatedAt:   now,
			Loadout:     makeStoreTestLoadout(fmt.Sprintf("k-%d", i), 1001, fmt.Sprintf("e-%d", i), 2001, 3001, "p-1", 4001),
		})
		if err != nil {
			t.Fatalf("Create snapshot %d failed: %v", i, err)
		}
		ids = append(ids, created.ID)
	}
	t.Cleanup(func() {
		for _, id := range ids {
			_ = snapSvc.Delete(ctx, id, userID)
		}
	})

	start := make(chan struct{})
	var succeeded atomic.Int32
	var capErrors atomic.Int32
	var unexpectedErrs sync.Mutex
	var otherErrs []error

	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Go(func() {
			<-start
			_, err := snapSvc.SetFocus(ctx, userID, id, true)
			switch {
			case err == nil:
				succeeded.Add(1)
			case errors.Is(err, coresnapshot.ErrFocusLimitReached):
				capErrors.Add(1)
			default:
				unexpectedErrs.Lock()
				otherErrs = append(otherErrs, err)
				unexpectedErrs.Unlock()
			}
		})
	}
	close(start)
	wg.Wait()

	if len(otherErrs) > 0 {
		t.Fatalf("unexpected concurrent SetFocus errors: %v", otherErrs)
	}
	if succeeded.Load() != coresnapshot.MaxFocusedSnapshotsPerCharacter || capErrors.Load() != 1 {
		t.Fatalf("expected exactly %d successes and 1 ErrFocusLimitReached, got ok=%d capErr=%d",
			coresnapshot.MaxFocusedSnapshotsPerCharacter, succeeded.Load(), capErrors.Load())
	}

	all, err := snapStore.ListByCharacter(ctx, userID, charID)
	if err != nil {
		t.Fatalf("ListByCharacter failed: %v", err)
	}
	focusedInDB := 0
	for _, s := range all {
		if s.IsActiveFocus() {
			focusedInDB++
		}
	}
	if focusedInDB != coresnapshot.MaxFocusedSnapshotsPerCharacter {
		t.Fatalf("expected %d focused snapshots persisted in Firestore, got %d", coresnapshot.MaxFocusedSnapshotsPerCharacter, focusedInDB)
	}
}

func TestFirestoreEmulatorSnapshotRevisionCASAndConcurrentMerges(t *testing.T) {
	if os.Getenv("FIRESTORE_EMULATOR_HOST") == "" {
		t.Skip("set FIRESTORE_EMULATOR_HOST to run Firestore emulator integration tests")
	}

	ctx := t.Context()
	db, err := firestore.NewClient(ctx, "demo-onetrick")
	if err != nil {
		t.Fatalf("failed to create Firestore emulator client: %v", err)
	}
	defer db.Close()

	aggStore := NewAggregateStore(db)
	snapStore := NewSnapshotStore(db)
	snapSvc := coresnapshot.NewService(snapStore, nil, nil, aggStore, nil)

	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	userID := "user-merge-race-" + suffix
	charID := "char-merge-race-" + suffix
	now := time.Now().UTC().Truncate(time.Microsecond)

	createSnap := func(id string, powHash int64) string {
		t.Helper()
		created, err := snapStore.Create(ctx, domain.CharacterSnapshot{
			ID:          id,
			Name:        id,
			UserID:      userID,
			CharacterID: charID,
			Hash:        "hash-" + id,
			CreatedAt:   now,
			UpdatedAt:   now,
			Loadout:     makeStoreTestLoadout("k-"+suffix, 1001, "e-"+suffix, 2001, 3001, "p-"+id, powHash),
		})
		if err != nil {
			t.Fatalf("Create %s failed: %v", id, err)
		}
		t.Cleanup(func() {
			_ = snapSvc.Delete(ctx, created.ID, userID)
		})
		return created.ID
	}

	t.Run("UpdateFocusIfUnchanged and ApplyMergeBatch enforce revision preconditions", func(t *testing.T) {
		snapID := createSnap("snap-cas-"+suffix, 4100)
		meta, err := snapStore.GetWithMeta(ctx, snapID)
		if err != nil || meta.Revision.IsZero() {
			t.Fatalf("expected non-zero revision on GetWithMeta, got meta=%+v err=%v", meta, err)
		}

		if err := snapStore.UpdateFocusIfUnchanged(ctx, coresnapshot.FocusWrite{
			SnapshotID: snapID,
			Revision:   time.Time{},
			IsFocused:  true,
			FocusedAt:  new(now),
			UpdatedAt:  now,
		}, nil); !errors.Is(err, domain.ErrSnapshotRevisionConflict) {
			t.Fatalf("expected ErrSnapshotRevisionConflict for zero revision, got %v", err)
		}

		if err := snapStore.UpdateFocusIfUnchanged(ctx, coresnapshot.FocusWrite{
			SnapshotID: snapID,
			Revision:   meta.Revision,
			IsFocused:  true,
			FocusedAt:  new(now),
			UpdatedAt:  now,
		}, nil); err != nil {
			t.Fatalf("expected valid UpdateFocusIfUnchanged to succeed, got %v", err)
		}

		if err := snapStore.UpdateFocusIfUnchanged(ctx, coresnapshot.FocusWrite{
			SnapshotID: snapID,
			Revision:   meta.Revision,
			IsFocused:  false,
			UpdatedAt:  now.Add(time.Second),
		}, nil); !errors.Is(err, domain.ErrSnapshotRevisionConflict) {
			t.Fatalf("expected ErrSnapshotRevisionConflict for stale revision, got %v", err)
		}

		staleGuard := &coresnapshot.CharacterSnapshotSetGuard{
			UserID:            userID,
			CharacterID:       charID,
			ExpectedRevisions: map[string]time.Time{snapID: meta.Revision},
		}
		freshMeta, err := snapStore.GetWithMeta(ctx, snapID)
		if err != nil {
			t.Fatalf("GetWithMeta fresh failed: %v", err)
		}
		if err := snapStore.UpdateFocusIfUnchanged(ctx, coresnapshot.FocusWrite{
			SnapshotID: snapID,
			Revision:   freshMeta.Revision,
			IsFocused:  false,
			UpdatedAt:  now.Add(2 * time.Second),
		}, staleGuard); !errors.Is(err, domain.ErrSnapshotRevisionConflict) {
			t.Fatalf("expected ErrSnapshotRevisionConflict for stale guard, got %v", err)
		}

		targetID := createSnap("snap-cas-target-"+suffix, 4101)
		targetMeta, err := snapStore.GetWithMeta(ctx, targetID)
		if err != nil {
			t.Fatalf("GetWithMeta target failed: %v", err)
		}
		if err := snapStore.ApplyMergeBatch(ctx, coresnapshot.MergeBatchWrite{
			TargetID:            targetID,
			TargetRevision:      targetMeta.Revision,
			TargetMergedFromIDs: []string{snapID},
			Sources:             []coresnapshot.SnapshotRevision{{ID: snapID, Revision: meta.Revision}},
			MergedAt:            now.Add(3 * time.Second),

			PendingRebindSourceIDs: []string{snapID},
		}, nil); !errors.Is(err, domain.ErrSnapshotRevisionConflict) {
			t.Fatalf("expected ErrSnapshotRevisionConflict for stale source revision in ApplyMergeBatch, got %v", err)
		}
		unchanged, err := snapStore.GetWithMeta(ctx, targetID)
		if err != nil || !unchanged.Revision.Equal(targetMeta.Revision) || len(unchanged.Snapshot.PendingRebindSourceIDs) != 0 {
			t.Fatalf("rejected merge changed target: %+v, %v", unchanged, err)
		}

		// Clean up so subsequent subtests start with exact focus counts.
		if _, err := snapSvc.SetFocus(ctx, userID, snapID, false); err != nil {
			t.Fatalf("unfocus cleanup failed: %v", err)
		}
	})

	t.Run("concurrent merges of same source allow exactly one winner", func(t *testing.T) {
		srcID := createSnap("snap-cm-src-"+suffix, 4200)
		targetAID := createSnap("snap-cm-ta-"+suffix, 4201)
		targetBID := createSnap("snap-cm-tb-"+suffix, 4202)
		aggID := "emu-cm-agg-" + suffix

		if _, err := aggStore.Create(ctx, domain.Aggregate{
			ID:           aggID,
			ActivityID:   "act-cm-" + suffix,
			CreatedAt:    now,
			SnapshotIDs:  []string{srcID},
			CharacterIDs: []string{charID},
			SnapshotLinks: map[string]domain.SnapshotLink{
				charID: {
					CharacterID:      charID,
					ConfidenceLevel:  domain.ConfidenceHigh,
					ConfidenceSource: domain.ConfidenceSourceSystem,
					CreatedAt:        now,
					SnapshotID:       srcID,
				},
			},
		}); err != nil {
			t.Fatalf("seed aggregate failed: %v", err)
		}
		t.Cleanup(func() {
			_ = aggStore.Delete(ctx, aggID)
		})

		if _, err := snapSvc.SetFocus(ctx, userID, srcID, true); err != nil {
			t.Fatalf("SetFocus(src) failed: %v", err)
		}

		start := make(chan struct{})
		var winners atomic.Int32
		var invalidMerges atomic.Int32
		var mu sync.Mutex
		var otherErrs []error
		var winningTargetID string

		var wg sync.WaitGroup
		for _, targetID := range []string{targetAID, targetBID} {
			wg.Go(func() {
				<-start
				_, err := snapSvc.Merge(ctx, userID, targetID, []string{srcID})
				switch {
				case err == nil:
					winners.Add(1)
					mu.Lock()
					winningTargetID = targetID
					mu.Unlock()
				case errors.Is(err, coresnapshot.ErrInvalidMerge):
					invalidMerges.Add(1)
				default:
					mu.Lock()
					otherErrs = append(otherErrs, err)
					mu.Unlock()
				}
			})
		}
		close(start)
		wg.Wait()

		if len(otherErrs) > 0 {
			t.Fatalf("unexpected concurrent Merge errors: %v", otherErrs)
		}
		if winners.Load() != 1 || invalidMerges.Load() != 1 {
			t.Fatalf("expected exactly 1 winner and 1 ErrInvalidMerge, got winners=%d invalid=%d", winners.Load(), invalidMerges.Load())
		}

		losingTargetID := targetBID
		if winningTargetID == targetBID {
			losingTargetID = targetAID
		}
		aggsSrc, err := aggStore.ListBySnapshotID(ctx, srcID, "")
		if err != nil {
			t.Fatalf("ListBySnapshotID(src) failed: %v", err)
		}
		aggsWin, err := aggStore.ListBySnapshotID(ctx, winningTargetID, "")
		if err != nil {
			t.Fatalf("ListBySnapshotID(winner) failed: %v", err)
		}
		aggsLose, err := aggStore.ListBySnapshotID(ctx, losingTargetID, "")
		if err != nil {
			t.Fatalf("ListBySnapshotID(loser) failed: %v", err)
		}
		if len(aggsSrc) != 0 || len(aggsLose) != 0 || len(aggsWin) != 1 {
			t.Fatalf("expected aggregate bound only to winner %s, got src=%d winner=%d loser=%d", winningTargetID, len(aggsSrc), len(aggsWin), len(aggsLose))
		}
		if link := aggsWin[0].SnapshotLinks[charID]; link.SnapshotID != winningTargetID || link.OriginalSnapshotID != srcID {
			t.Fatalf("unexpected winning aggregate link: %+v", link)
		}

		ta, err := snapSvc.Get(ctx, targetAID)
		if err != nil {
			t.Fatalf("Get(%s) failed: %v", targetAID, err)
		}
		tb, err := snapSvc.Get(ctx, targetBID)
		if err != nil {
			t.Fatalf("Get(%s) failed: %v", targetBID, err)
		}
		focusedTargets := 0
		if ta.IsActiveFocus() {
			focusedTargets++
		}
		if tb.IsActiveFocus() {
			focusedTargets++
		}
		if focusedTargets != 1 {
			t.Fatalf("expected focus transferred to exactly 1 winning target, got %d", focusedTargets)
		}
	})

	t.Run("concurrent merge focus transfer and SetFocus respect per-character focus cap", func(t *testing.T) {
		capCharID := "char-cap-merge-" + suffix
		createCapSnap := func(id string, powHash int64) string {
			t.Helper()
			created, err := snapStore.Create(ctx, domain.CharacterSnapshot{
				ID:          id,
				Name:        id,
				UserID:      userID,
				CharacterID: capCharID,
				Hash:        "hash-" + id,
				CreatedAt:   now,
				UpdatedAt:   now,
				Loadout:     makeStoreTestLoadout("kc-"+suffix, 1001, "ec-"+suffix, 2001, 3001, "pc-"+id, powHash),
			})
			if err != nil {
				t.Fatalf("Create %s failed: %v", id, err)
			}
			t.Cleanup(func() {
				_ = snapSvc.Delete(ctx, created.ID, userID)
			})
			return created.ID
		}

		p1 := createCapSnap("snap-cap-p1-"+suffix, 4301)
		p2 := createCapSnap("snap-cap-p2-"+suffix, 4302)
		src := createCapSnap("snap-cap-src-"+suffix, 4303)
		target := createCapSnap("snap-cap-tgt-"+suffix, 4304)
		contender := createCapSnap("snap-cap-cont-"+suffix, 4305)

		for _, id := range []string{p1, p2, src} {
			if _, err := snapSvc.SetFocus(ctx, userID, id, true); err != nil {
				t.Fatalf("SetFocus(%s) failed: %v", id, err)
			}
		}

		start := make(chan struct{})
		var (
			mergeErr error
			focusErr error
			wg       sync.WaitGroup
		)
		wg.Go(func() {
			<-start
			_, mergeErr = snapSvc.Merge(ctx, userID, target, []string{src})
		})
		wg.Go(func() {
			<-start
			_, focusErr = snapSvc.SetFocus(ctx, userID, contender, true)
		})
		close(start)
		wg.Wait()

		if mergeErr != nil {
			t.Fatalf("concurrent Merge failed unexpectedly: %v", mergeErr)
		}
		if focusErr != nil && !errors.Is(focusErr, coresnapshot.ErrFocusLimitReached) {
			t.Fatalf("concurrent SetFocus failed unexpectedly: %v", focusErr)
		}

		all, err := snapStore.ListByCharacter(ctx, userID, capCharID)
		if err != nil {
			t.Fatalf("ListByCharacter failed: %v", err)
		}
		focusedCount := 0
		for _, s := range all {
			if s.IsActiveFocus() {
				focusedCount++
			}
		}
		if focusedCount != coresnapshot.MaxFocusedSnapshotsPerCharacter {
			t.Fatalf("expected exactly %d active focused snapshots, got %d", coresnapshot.MaxFocusedSnapshotsPerCharacter, focusedCount)
		}
	})

	t.Run("SetFocus succeeds when character has a legacy snapshot with doc ref ID differing from stored id", func(t *testing.T) {
		legacyCharID := "char-legacy-id-" + suffix
		docRefID := "doc-ref-legacy-" + suffix
		storedID := "stored-id-legacy-" + suffix
		_, err := db.Collection(snapshotsCollection).Doc(docRefID).Set(ctx, toSnapshotDoc(domain.CharacterSnapshot{
			ID:          storedID,
			Name:        "Legacy Doc",
			UserID:      userID,
			CharacterID: legacyCharID,
			Hash:        "hash-legacy-" + suffix,
			CreatedAt:   now,
			UpdatedAt:   now,
			Loadout:     makeStoreTestLoadout("kl-"+suffix, 1001, "el-"+suffix, 2001, 3001, "pl-1", 4401),
		}))
		if err != nil {
			t.Fatalf("seed legacy doc failed: %v", err)
		}
		t.Cleanup(func() {
			_, _ = db.Collection(snapshotsCollection).Doc(docRefID).Delete(ctx)
		})

		normalID := "snap-legacy-peer-" + suffix
		_, err = snapStore.Create(ctx, domain.CharacterSnapshot{
			ID:          normalID,
			Name:        "Normal Peer",
			UserID:      userID,
			CharacterID: legacyCharID,
			Hash:        "hash-peer-" + suffix,
			CreatedAt:   now,
			UpdatedAt:   now,
			Loadout:     makeStoreTestLoadout("kl-"+suffix, 1001, "el-"+suffix, 2001, 3001, "pl-2", 4402),
		})
		if err != nil {
			t.Fatalf("create normal peer failed: %v", err)
		}
		t.Cleanup(func() {
			_ = snapSvc.Delete(ctx, normalID, userID)
		})

		focused, err := snapSvc.SetFocus(ctx, userID, normalID, true)
		if err != nil {
			t.Fatalf("expected SetFocus to succeed alongside legacy doc, got %v", err)
		}
		if !focused.IsFocused || focused.FocusedAt == nil {
			t.Fatalf("expected normal peer focused, got %+v", focused)
		}
	})
}

func TestHistoryDocItemStateMetaRoundTrip(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	entry := domain.HistoryEntry{
		ID:          "hist-1",
		UserID:      "u1",
		CharacterID: "c1",
		ParentID:    "snap-1",
		Timestamp:   now,
		Meta: domain.HistoryMeta{
			KineticID: "111",
			EnergyID:  "222",
			PowerID:   "333",
			Items: map[string]domain.ItemStateMeta{
				"111": {State: new(domain.ItemStateNone), GearTier: new(int32(3))},
				"222": {State: new(domain.ItemStateMasterwork | domain.ItemStateEnhanced), GearTier: new(int32(5))},
				"333": {},
			},
		},
	}

	doc := toHistoryDoc(entry)
	got := fromHistoryDoc(doc)
	if len(got.Meta.Items) != 3 {
		t.Fatalf("expected 3 items in round-tripped meta, got %+v", got.Meta.Items)
	}
	kin := got.Meta.Items["111"]
	if kin.State == nil || *kin.State != domain.ItemStateNone || kin.GearTier == nil || *kin.GearTier != 3 {
		t.Fatalf("unexpected kinetic meta: %+v", kin)
	}
	if kin.State == entry.Meta.Items["111"].State || kin.GearTier == entry.Meta.Items["111"].GearTier {
		t.Fatal("expected copied pointers on round-tripped kinetic meta")
	}
	en := got.Meta.Items["222"]
	if en.State == nil || *en.State != (domain.ItemStateMasterwork|domain.ItemStateEnhanced) || en.GearTier == nil || *en.GearTier != 5 {
		t.Fatalf("unexpected energy meta: %+v", en)
	}
	pow := got.Meta.Items["333"]
	if pow.State != nil || pow.GearTier != nil {
		t.Fatalf("expected nil state/gearTier on power meta, got %+v", pow)
	}

	legacy := fromHistoryDoc(historyDoc{
		ID:   "hist-legacy",
		Meta: historyMetaDoc{KineticID: "111", EnergyID: "222", PowerID: "333"},
	})
	if legacy.Meta.Items != nil {
		t.Fatalf("expected nil Items for legacy historyDoc, got %+v", legacy.Meta.Items)
	}
}
