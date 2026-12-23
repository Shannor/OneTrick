package session

import (
	"context"
	"errors"
	"fmt"
	"oneTrick/core/domain"
	"slices"
	"sync"
	"testing"
	"time"

	clog "github.com/Shannor/canonical-logger"
)

func TestService_GetUpdateDelete(t *testing.T) {
	now := time.Date(2026, 6, 1, 18, 0, 0, 0, time.UTC)

	t.Run("Get normalizes nil AggregateIDs and propagates ErrNotFound", func(t *testing.T) {
		store := newFakeSessionStore()
		store.docs["ses-1"] = domain.Session{
			ID:          "ses-1",
			UserID:      "user-1",
			CharacterID: "char-1",
			Status:      domain.SessionStatusPending,
			StartedAt:   now,
		}
		svc := NewService(store, nil, nil, nil, nil)

		got, err := svc.Get(clog.NewContext(context.Background()), "ses-1")
		if err != nil {
			t.Fatalf("Get failed: %v", err)
		}
		if got.ID != "ses-1" || got.AggregateIDs == nil {
			t.Fatalf("expected non-nil AggregateIDs, got %+v", got)
		}

		_, err = svc.Get(clog.NewContext(context.Background()), "missing")
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("expected ErrNotFound, got %v", err)
		}
	})

	t.Run("Update persists metadata, supports clearing description, and skips empty updates", func(t *testing.T) {
		store := newFakeSessionStore()
		store.docs["ses-1"] = domain.Session{
			ID:          "ses-1",
			UserID:      "user-1",
			CharacterID: "char-1",
			Name:        "Old Name",
			Description: "Old Desc",
			Status:      domain.SessionStatusPending,
			StartedAt:   now,
		}
		svc := NewService(store, nil, nil, nil, nil)

		updated, err := svc.Update(clog.NewContext(context.Background()), "ses-1", UpdateInput{
			Name:           "New Name",
			Description:    "New Desc",
			HasDescription: true,
		})
		if err != nil {
			t.Fatalf("Update failed: %v", err)
		}
		if updated.Name != "New Name" || updated.Description != "New Desc" {
			t.Fatalf("expected updated metadata, got %+v", updated)
		}
		if store.writes.Load() != 1 {
			t.Fatalf("expected 1 write, got %d", store.writes.Load())
		}

		// Updating only name without HasDescription preserves existing description.
		renamed, err := svc.Update(clog.NewContext(context.Background()), "ses-1", UpdateInput{
			Name: "Renamed",
		})
		if err != nil {
			t.Fatalf("name-only Update failed: %v", err)
		}
		if renamed.Name != "Renamed" || renamed.Description != "New Desc" {
			t.Fatalf("expected description preserved when HasDescription=false, got %+v", renamed)
		}
		if store.writes.Load() != 2 {
			t.Fatalf("expected 2 writes, got %d", store.writes.Load())
		}

		// Explicitly passing empty description clears it.
		cleared, err := svc.Update(clog.NewContext(context.Background()), "ses-1", UpdateInput{
			Description:    "",
			HasDescription: true,
		})
		if err != nil {
			t.Fatalf("clear-description Update failed: %v", err)
		}
		if cleared.Name != "Renamed" || cleared.Description != "" {
			t.Fatalf("expected description cleared, got %+v", cleared)
		}
		if store.writes.Load() != 3 {
			t.Fatalf("expected 3 writes, got %d", store.writes.Load())
		}

		// Empty update skips write and still returns current session.
		same, err := svc.Update(clog.NewContext(context.Background()), "ses-1", UpdateInput{})
		if err != nil {
			t.Fatalf("empty Update failed: %v", err)
		}
		if same.Name != "Renamed" || store.writes.Load() != 3 {
			t.Fatalf("expected no write on empty Update, writes=%d got=%+v", store.writes.Load(), same)
		}
	})

	t.Run("Delete enforces ownership, fails closed on blank userID, detaches aggregates, and refreshes surviving sibling summaries", func(t *testing.T) {
		store := newFakeSessionStore()
		store.docs["ses-orphan"] = domain.Session{
			ID:     "ses-orphan",
			UserID: "",
			Status: domain.SessionStatusPending,
		}
		store.docs["ses-A"] = domain.Session{
			ID:           "ses-A",
			UserID:       "user-A",
			CharacterID:  "char-A",
			Status:       domain.SessionStatusComplete,
			StartedAt:    now,
			AggregateIDs: []string{"agg-shared"},
		}
		store.docs["ses-B"] = domain.Session{
			ID:           "ses-B",
			UserID:       "user-B",
			CharacterID:  "char-B",
			Status:       domain.SessionStatusComplete,
			StartedAt:    now,
			AggregateIDs: []string{"agg-shared"},
			Summary: &domain.SessionSummary{
				TotalMatches: 1,
				Companions: []domain.SessionCompanion{
					{UserID: "user-A", DisplayName: "Alpha#1111", SharedMatches: 1},
				},
			},
		}

		aggStore := newFakeAggregateStore()
		aggStore.seed(domain.Aggregate{
			ID:           "agg-shared",
			ActivityID:   "act-shared",
			SessionIDs:   []string{"ses-A", "ses-B"},
			CharacterIDs: []string{"char-A", "char-B"},
			ActivityDetails: domain.ActivityInfo{
				InstanceID: "act-shared",
				Mode:       "Control",
			},
			SnapshotLinks: map[string]domain.SnapshotLink{
				"char-A": {CharacterID: "char-A", SessionID: "ses-A", UserID: "user-A", DisplayName: "Alpha#1111"},
				"char-B": {CharacterID: "char-B", SessionID: "ses-B", UserID: "user-B", DisplayName: "Bravo#2222"},
			},
			Performance: map[string]domain.Performance{
				"char-A": makeCompanionPerf(0, 17, 5001, "5001"),
				"char-B": makeCompanionPerf(0, 17, 5001, "5001"),
			},
		})

		svc := NewService(store, aggStore, nil, nil, nil)

		for _, blankUser := range []string{"", "   "} {
			if err := svc.Delete(clog.NewContext(context.Background()), "ses-orphan", blankUser); !errors.Is(err, ErrUnauthorized) {
				t.Fatalf("expected ErrUnauthorized for blank userID %q, got %v", blankUser, err)
			}
		}
		if store.getCalls.Load() != 0 {
			t.Fatalf("expected 0 store Get calls when userID is blank, got %d", store.getCalls.Load())
		}
		if _, exists := store.docs["ses-orphan"]; !exists {
			t.Fatal("expected malformed ses-orphan not to be deleted by blank userID")
		}

		if err := svc.Delete(clog.NewContext(context.Background()), "ses-A", "user-other"); !errors.Is(err, ErrUnauthorized) {
			t.Fatalf("expected ErrUnauthorized for non-owner, got %v", err)
		}
		if err := svc.Delete(clog.NewContext(context.Background()), "missing", "user-A"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("expected ErrNotFound for missing session, got %v", err)
		}

		if err := svc.Delete(clog.NewContext(context.Background()), "ses-A", "user-A"); err != nil {
			t.Fatalf("Delete failed: %v", err)
		}
		if _, exists := store.docs["ses-A"]; exists {
			t.Fatal("expected ses-A to be deleted")
		}
		if aggStore.removeCalls.Load() != 1 {
			t.Fatalf("expected 1 RemoveSessionLinks call, got %d", aggStore.removeCalls.Load())
		}

		// Sibling ses-B summary must be refreshed without user-A as companion.
		sesB := store.docs["ses-B"]
		if sesB.Summary == nil {
			t.Fatal("expected sibling ses-B summary to be refreshed")
		}
		if len(sesB.Summary.Companions) != 0 {
			t.Fatalf("expected deleted user-A removed from ses-B companions, got %+v", sesB.Summary.Companions)
		}
	})
}

func TestService_GetAllPaginationAndSorting(t *testing.T) {
	base := time.Date(2026, 6, 1, 18, 0, 0, 0, time.UTC)
	store := newFakeSessionStore()
	for i := 1; i <= 15; i++ {
		id := fmt.Sprintf("ses-%02d", i)
		st := domain.SessionStatusComplete
		if i == 15 {
			st = domain.SessionStatusPending
		}
		var aggIDs []string
		if i%2 == 0 {
			aggIDs = []string{fmt.Sprintf("agg-%02d", i)}
		}
		store.docs[id] = domain.Session{
			ID:           id,
			UserID:       "user-1",
			CharacterID:  "char-1",
			StartedAt:    base.Add(time.Duration(i) * time.Minute),
			Status:       st,
			AggregateIDs: aggIDs,
		}
	}
	store.docs["ses-other-user"] = domain.Session{
		ID:          "ses-other-user",
		UserID:      "user-2",
		CharacterID: "char-2",
		StartedAt:   base.Add(20 * time.Minute),
		Status:      domain.SessionStatusComplete,
	}

	svc := NewService(store, nil, nil, nil, nil)

	t.Run("pushes default limit=10 and clamped offset=0 when limit<=0 and offset<0", func(t *testing.T) {
		got, err := svc.GetAll(clog.NewContext(context.Background()), ListFilter{
			UserID: "user-1",
			Status: domain.SessionStatusComplete,
			Limit:  0,
			Offset: -5,
		})
		if err != nil {
			t.Fatalf("GetAll failed: %v", err)
		}
		if store.lastListLimit.Load() != 10 || store.lastListOffset.Load() != 0 {
			t.Fatalf("expected pushed limit=10 offset=0, got limit=%d offset=%d", store.lastListLimit.Load(), store.lastListOffset.Load())
		}
		if len(got) != 10 || got[0].ID != "ses-14" || got[9].ID != "ses-05" {
			t.Fatalf("expected newest-first ses-14..ses-05, got len=%d first=%s", len(got), got[0].ID)
		}
		for _, ses := range got {
			if ses.AggregateIDs == nil {
				t.Fatalf("expected non-nil AggregateIDs on %s", ses.ID)
			}
		}
	})

	t.Run("pushes explicit limit and offset across pages", func(t *testing.T) {
		got, err := svc.GetAll(clog.NewContext(context.Background()), ListFilter{
			UserID:      "user-1",
			CharacterID: "char-1",
			Status:      domain.SessionStatusComplete,
			Limit:       4,
			Offset:      12,
		})
		if err != nil {
			t.Fatalf("GetAll failed: %v", err)
		}
		if store.lastListLimit.Load() != 4 || store.lastListOffset.Load() != 12 {
			t.Fatalf("expected limit=4 offset=12, got limit=%d offset=%d", store.lastListLimit.Load(), store.lastListOffset.Load())
		}
		if len(got) != 2 || got[0].ID != "ses-02" || got[1].ID != "ses-01" {
			t.Fatalf("expected [ses-02, ses-01], got %+v", got)
		}
	})

	t.Run("returns empty non-nil slice when offset exceeds total", func(t *testing.T) {
		ctx := clog.NewContext(context.Background())
		got, err := svc.GetAll(ctx, ListFilter{UserID: "user-1", Limit: 5, Offset: 100})
		if err != nil {
			t.Fatalf("GetAll failed: %v", err)
		}
		if got == nil || len(got) != 0 {
			t.Fatalf("expected empty non-nil slice, got %#v", got)
		}
		if v, ok := findIntAttr(clog.BagFromContext(ctx).Attrs(), "returnedCount"); !ok || v != 0 {
			t.Fatalf("expected returnedCount=0, got %d (ok=%v)", v, ok)
		}
	})

	t.Run("clamps excessive limit and short-circuits offset beyond maxSessionListOffset", func(t *testing.T) {
		if _, err := svc.GetAll(clog.NewContext(context.Background()), ListFilter{UserID: "user-1", Limit: 500}); err != nil {
			t.Fatalf("GetAll failed: %v", err)
		}
		if store.lastListLimit.Load() != maxSessionListLimit {
			t.Fatalf("expected limit clamped to %d, got %d", maxSessionListLimit, store.lastListLimit.Load())
		}

		store.lastListOffset.Store(-1)
		got, err := svc.GetAll(clog.NewContext(context.Background()), ListFilter{UserID: "user-1", Limit: 20, Offset: maxSessionListOffset + 1})
		if err != nil {
			t.Fatalf("GetAll failed: %v", err)
		}
		if got == nil || len(got) != 0 {
			t.Fatalf("expected empty non-nil slice, got %#v", got)
		}
		if store.lastListOffset.Load() != -1 {
			t.Fatalf("expected List not called when offset exceeds maxSessionListOffset, got offset=%d", store.lastListOffset.Load())
		}
	})
}

func TestCompletionWorkflow_CompleteAsyncFinalization(t *testing.T) {
	t0 := time.Date(2026, 11, 23, 7, 0, 0, 0, time.UTC)

	t.Run("completes immediately, runs check-in and comp concurrently with one user read, and skips on idempotent retry", func(t *testing.T) {
		store := newFakeSessionStore()
		store.docs["ses-1"] = domain.Session{
			ID:          "ses-1",
			UserID:      "user-1",
			CharacterID: "char-1",
			StartedAt:   t0.Add(-10 * time.Minute),
			Status:      domain.SessionStatusPending,
			CompTracking: &domain.CompTracking{
				Enabled: true,
				Start:   &domain.CompRankSnapshot{Points: 5000},
			},
		}
		store.lastSnapshots["ses-1"] = lastSnapshotRecord{
			snapshotID: "snap-old",
			hash:       "hash-old",
			recordedAt: t0.Add(-6 * time.Minute),
		}

		releaseBungie := make(chan struct{})
		checkInEntered := make(chan struct{}, 1)
		compEntered := make(chan struct{}, 1)
		finalizeDone := make(chan context.Context, 2)

		var (
			mu         sync.Mutex
			gotOpts    domain.SessionCheckInOptions
			sawCompSet bool
		)
		checkIns := &fakeLoadoutCheckInRecorder{
			fn: func(ctx context.Context, _, _, _ string, opts domain.SessionCheckInOptions) (domain.SessionCheckInResult, error) {
				mu.Lock()
				gotOpts = opts
				mu.Unlock()
				store.mu.Lock()
				sawComp := store.docs["ses-1"].CompletedAt != nil
				store.mu.Unlock()
				mu.Lock()
				sawCompSet = sawComp
				mu.Unlock()

				checkInEntered <- struct{}{}
				select {
				case <-releaseBungie:
				case <-ctx.Done():
					return domain.SessionCheckInResult{}, ctx.Err()
				}
				return domain.SessionCheckInResult{
					SnapshotID:      "snap-final",
					SnapshotHash:    "hash-final",
					HistoryRecorded: true,
					RecordedAt:      t0,
				}, nil
			},
		}
		compRanks := &fakeCompRankReader{
			fn: func(ctx context.Context, _, _ int64, _ string) (domain.CompRankSnapshot, bool, error) {
				compEntered <- struct{}{}
				select {
				case <-releaseBungie:
				case <-ctx.Done():
					return domain.CompRankSnapshot{}, false, ctx.Err()
				}
				return domain.CompRankSnapshot{Points: 5150}, true, nil
			},
		}
		users := &fakeUserReader{
			users: map[string]domain.User{
				"user-1": {
					ID:                  "user-1",
					PrimaryMembershipID: "12345",
					Memberships:         []domain.Membership{{ID: "12345", Type: 3}},
				},
			},
		}

		wf := NewCompletionWorkflow(store, users, compRanks, checkIns).(*completionWorkflow)
		wf.onFinalizeDone = func(bgCtx context.Context, _ error) {
			finalizeDone <- bgCtx
		}

		beforeComplete := time.Now()
		parentCtx, cancelParent := context.WithCancel(clog.NewContext(context.Background()))
		completed, err := wf.Complete(parentCtx, "ses-1")
		if err != nil {
			t.Fatalf("Complete failed: %v", err)
		}
		cancelParent()

		if completed.CompletedAt == nil || completed.CompletedAt.Before(beforeComplete) || completed.Status != domain.SessionStatusComplete {
			t.Fatalf("expected completed session immediately, got %+v", completed)
		}
		if completed.AggregateIDs == nil {
			t.Fatal("expected non-nil AggregateIDs slice")
		}
		if store.getCalls.Load() != 1 {
			t.Fatalf("expected 1 session read in Complete, got %d", store.getCalls.Load())
		}
		if async, ok := findBoolAttr(clog.BagFromContext(parentCtx).Attrs(), "finalizationAsync"); !ok || !async {
			t.Fatalf("expected finalizationAsync=true, got %v (found=%v)", async, ok)
		}

		for _, ch := range []chan struct{}{checkInEntered, compEntered} {
			select {
			case <-ch:
			case <-time.After(2 * time.Second):
				t.Fatal("expected check-in and comp finalization to execute concurrently")
			}
		}
		close(releaseBungie)

		bgCtx := waitFinalizeDone(t, finalizeDone)

		if users.getUserCalls.Load() != 1 {
			t.Fatalf("expected 1 shared GetUser call, got %d", users.getUserCalls.Load())
		}
		if checkIns.calls.Load() != 1 || compRanks.calls.Load() != 1 {
			t.Fatalf("expected 1 check-in and 1 comp call, got checkIn=%d comp=%d", checkIns.calls.Load(), compRanks.calls.Load())
		}
		mu.Lock()
		optsCopy := gotOpts
		completedBeforeCheckIn := sawCompSet
		mu.Unlock()
		if !completedBeforeCheckIn {
			t.Fatal("expected session marked completed before check-in ran")
		}
		if optsCopy.LastSnapshotID != "snap-old" || optsCopy.LastSnapshotHash != "hash-old" || optsCopy.HeartbeatInterval != SnapshotHeartbeatPeriod || optsCopy.MembershipType != 3 {
			t.Fatalf("unexpected check-in opts: %+v", optsCopy)
		}
		if !store.lastSnapshotWriteHasDeadline.Load() || !store.compEndWriteHasDeadline.Load() {
			t.Fatal("expected bounded deadlines on detached store writes")
		}

		store.mu.Lock()
		rec := store.lastSnapshots["ses-1"]
		persisted := cloneDomainSession(store.docs["ses-1"])
		store.mu.Unlock()
		if rec.snapshotID != "snap-final" || rec.hash != "hash-final" {
			t.Fatalf("expected lastSnapshot updated, got %+v", rec)
		}
		if persisted.CompTracking == nil || persisted.CompTracking.End == nil || persisted.CompTracking.End.Points != 5150 {
			t.Fatalf("expected CompTracking.End=5150, got %+v", persisted.CompTracking)
		}
		if persisted.CompTracking.PointDelta == nil || *persisted.CompTracking.PointDelta != 150 {
			t.Fatalf("expected PointDelta=150, got %+v", persisted.CompTracking)
		}

		bgAttrs := clog.BagFromContext(bgCtx).Attrs()
		if status, ok := findStringAttr(bgAttrs, "finalLoadoutStatus"); !ok || status != "saved" {
			t.Fatalf("expected finalLoadoutStatus=saved, got %q (found=%v)", status, ok)
		}
		if status, ok := findStringAttr(bgAttrs, "compFinalizeStatus"); !ok || status != "succeeded" {
			t.Fatalf("expected compFinalizeStatus=succeeded, got %q (found=%v)", status, ok)
		}

		secondCtx := clog.NewContext(context.Background())
		secondSes, err := wf.Complete(secondCtx, "ses-1")
		if err != nil {
			t.Fatalf("second Complete failed: %v", err)
		}
		if secondSes.Status != domain.SessionStatusComplete {
			t.Fatalf("expected completed status on retry, got %+v", secondSes)
		}
		if async, ok := findBoolAttr(clog.BagFromContext(secondCtx).Attrs(), "finalizationAsync"); !ok || async {
			t.Fatalf("expected finalizationAsync=false on retry, got %v (found=%v)", async, ok)
		}
		if checkIns.calls.Load() != 1 || compRanks.calls.Load() != 1 || users.getUserCalls.Load() != 1 {
			t.Fatalf("expected no additional external calls on idempotent retry")
		}
	})

	t.Run("legacy completed session without completedAt does not re-complete or schedule loadout check-in", func(t *testing.T) {
		store := newFakeSessionStore()
		store.docs["ses-legacy-done"] = domain.Session{
			ID:          "ses-legacy-done",
			UserID:      "user-1",
			CharacterID: "char-1",
			StartedAt:   t0.Add(-20 * time.Minute),
			Status:      domain.SessionStatusComplete,
		}
		checkIns := &fakeLoadoutCheckInRecorder{}
		users := &fakeUserReader{}
		wf := NewCompletionWorkflow(store, users, nil, checkIns)

		ctx := clog.NewContext(context.Background())
		got, err := wf.Complete(ctx, "ses-legacy-done")
		if err != nil {
			t.Fatalf("Complete failed: %v", err)
		}
		if got.Status != domain.SessionStatusComplete || got.CompletedAt != nil {
			t.Fatalf("expected legacy completed session unchanged, got %+v", got)
		}
		if store.writes.Load() != 0 || checkIns.calls.Load() != 0 {
			t.Fatalf("expected 0 writes and 0 check-in calls, got writes=%d checkIns=%d", store.writes.Load(), checkIns.calls.Load())
		}
		if async, ok := findBoolAttr(clog.BagFromContext(ctx).Attrs(), "finalizationAsync"); !ok || async {
			t.Fatalf("expected finalizationAsync=false, got %v (found=%v)", async, ok)
		}
	})
}

func TestCompletionWorkflow_InvalidatesCharacterOnComplete(t *testing.T) {
	store := newFakeSessionStore()
	store.docs["ses-1"] = domain.Session{
		ID:          "ses-1",
		UserID:      "user-1",
		CharacterID: "char-1",
		StartedAt:   time.Now().Add(-10 * time.Minute),
		Status:      domain.SessionStatusPending,
	}

	var invalidated []string
	wf := NewCompletionWorkflow(
		store,
		nil,
		nil,
		nil,
		WithCompletionCharacterInvalidator(func(characterID string) {
			invalidated = append(invalidated, characterID)
		}),
	)

	if _, err := wf.Complete(t.Context(), "ses-1"); err != nil {
		t.Fatalf("first Complete failed: %v", err)
	}
	if _, err := wf.Complete(t.Context(), "ses-1"); err != nil {
		t.Fatalf("second Complete failed: %v", err)
	}
	if len(invalidated) != 1 || invalidated[0] != "char-1" {
		t.Fatalf("expected exactly one invalidation for char-1, got %v", invalidated)
	}
}

func TestService_ComputeSessionSummary(t *testing.T) {
	aggStore := newFakeAggregateStore()
	manifests := &fakeManifestReader{
		items: map[int64]domain.ItemManifest{
			1001: {Hash: 1001, Name: "Rose", IconURL: "/img/rose.png"},
			1002: {Hash: 1002, Name: "Matador 64", IconURL: "/img/matador.png"},
			1003: {Hash: 1003, Name: "Igneous Hammer", IconURL: "https://cdn.example.com/igneous.png"},
			1004: {Hash: 1004, Name: "Cataphract GL3", IconURL: "/img/cataphract.png"},
			1005: {Hash: 1005, Name: "Conditional Finality", IconURL: "/img/cf.png"},
		},
		activities: map[int64]domain.ActivityManifest{
			9001: {Hash: 9001, DirectActivityModeHash: 5001},
		},
		modes: map[int64]domain.ActivityModeManifest{
			5001: {Hash: 5001, Name: "Trials of Osiris"},
		},
	}

	svc := NewService(nil, aggStore, nil, nil, manifests)

	t.Run("empty session returns zeroed summary", func(t *testing.T) {
		sum, err := svc.ComputeSessionSummary(context.Background(), domain.Session{ID: "ses-empty"})
		if err != nil {
			t.Fatalf("ComputeSessionSummary failed: %v", err)
		}
		if sum.TotalMatches != 0 || sum.WinRate != 0 || sum.KDRatio != 0 || sum.KDARatio != 0 {
			t.Fatalf("unexpected zeroed stats: %+v", sum)
		}
		if sum.ModesPlayed == nil || len(sum.ModesPlayed) != 0 || sum.TopWeapons == nil || len(sum.TopWeapons) != 0 {
			t.Fatalf("expected non-nil empty slices, got %+v", sum)
		}
	})

	t.Run("multi-match aggregation with mode fallback and top-5 weapons", func(t *testing.T) {
		aggStore.seed(domain.Aggregate{
			ID:         "agg-1",
			ActivityID: "act-1",
			ActivityDetails: domain.ActivityInfo{
				InstanceID: "act-1",
				Mode:       "Control",
			},
			Performance: map[string]domain.Performance{
				"char-1": {
					PlayerStats: domain.PlayerStats{
						Standing: statVal(0),
						Kills:    statVal(10),
						Deaths:   statVal(4),
						Assists:  statVal(6),
					},
					Weapons: map[string]domain.WeaponMetrics{
						"1001": weaponMetrics(1001, 8, "Fallback Rose", "/fallback.png"),
						"1002": weaponMetrics(1002, 5, "", ""),
						"1006": weaponMetrics(1006, 12, "Fallback Hand Cannon", "/img/fb.png"),
						"1007": weaponMetrics(1007, 1, "", ""),
					},
				},
			},
		})
		aggStore.seed(domain.Aggregate{
			ID:         "agg-2",
			ActivityID: "act-2",
			ActivityDetails: domain.ActivityInfo{
				InstanceID:   "act-2",
				ActivityHash: 9001,
			},
			Performance: map[string]domain.Performance{
				"char-1": {
					PlayerStats: domain.PlayerStats{
						Standing: statVal(1),
						Kills:    statVal(5),
						Deaths:   statVal(6),
						Assists:  statVal(4),
					},
					Weapons: map[string]domain.WeaponMetrics{
						"1001": weaponMetrics(1001, 4, "", ""),
						"1003": weaponMetrics(1003, 9, "", ""),
						"1004": weaponMetrics(1004, 6, "", ""),
						"1005": weaponMetrics(1005, 3, "", ""),
					},
				},
			},
		})

		sum, err := svc.ComputeSessionSummary(context.Background(), domain.Session{
			ID:           "ses-1",
			CharacterID:  "char-1",
			AggregateIDs: []string{"agg-1", "agg-2"},
		})
		if err != nil {
			t.Fatalf("ComputeSessionSummary failed: %v", err)
		}

		if sum.TotalMatches != 2 || sum.Wins != 1 || sum.Losses != 1 || sum.WinRate != 0.5 {
			t.Fatalf("unexpected match record: %+v", sum)
		}
		if sum.Kills != 15 || sum.Deaths != 10 || sum.Assists != 10 || sum.KDRatio != 1.5 || sum.KDARatio != 2.0 {
			t.Fatalf("unexpected combat stats: %+v", sum)
		}
		if !slices.Equal(sum.ModesPlayed, []string{"Control", "Trials of Osiris"}) {
			t.Fatalf("unexpected modesPlayed: %v", sum.ModesPlayed)
		}
		if len(sum.TopWeapons) != 5 {
			t.Fatalf("expected topWeapons capped at 5, got %d: %+v", len(sum.TopWeapons), sum.TopWeapons)
		}
		if sum.TopWeapons[0].Name != "Fallback Hand Cannon" || sum.TopWeapons[0].Kills != 12 || sum.TopWeapons[0].Icon != "https://www.bungie.net/img/fb.png" {
			t.Fatalf("unexpected top[0]: %+v", sum.TopWeapons[0])
		}
		if sum.TopWeapons[1].Name != "Rose" || sum.TopWeapons[1].Kills != 12 || sum.TopWeapons[1].Icon != "https://www.bungie.net/img/rose.png" {
			t.Fatalf("unexpected top[1]: %+v", sum.TopWeapons[1])
		}
		if sum.TopWeapons[2].Name != "Igneous Hammer" || sum.TopWeapons[2].Kills != 9 || sum.TopWeapons[2].Icon != "https://cdn.example.com/igneous.png" {
			t.Fatalf("unexpected top[2]: %+v", sum.TopWeapons[2])
		}
	})

	t.Run("out-of-order AggregateIDs still yield chronological ModesPlayed matching backfill order", func(t *testing.T) {
		base := time.Date(2026, 6, 1, 20, 0, 0, 0, time.UTC)
		localStore := newFakeAggregateStore()
		a1 := domain.Aggregate{
			ID:              "agg-first",
			CreatedAt:       base,
			SessionIDs:      []string{"ses-chrono"},
			ActivityDetails: domain.ActivityInfo{InstanceID: "act-1", Mode: "Control"},
			Performance:     map[string]domain.Performance{"char-1": makeCompanionPerf(0, 17, 0, "")},
		}
		a2 := domain.Aggregate{
			ID:              "agg-second",
			CreatedAt:       base.Add(10 * time.Minute),
			SessionIDs:      []string{"ses-chrono"},
			ActivityDetails: domain.ActivityInfo{InstanceID: "act-2", Mode: "Rumble"},
			Performance:     map[string]domain.Performance{"char-1": makeCompanionPerf(1, 17, 0, "")},
		}
		a3 := domain.Aggregate{
			ID:              "agg-third",
			CreatedAt:       base.Add(20 * time.Minute),
			SessionIDs:      []string{"ses-chrono"},
			ActivityDetails: domain.ActivityInfo{InstanceID: "act-3", Mode: "Clash"},
			Performance:     map[string]domain.Performance{"char-1": makeCompanionPerf(0, 17, 0, "")},
		}
		localStore.seed(a3)
		localStore.seed(a1)
		localStore.seed(a2)

		ses := domain.Session{
			ID:           "ses-chrono",
			CharacterID:  "char-1",
			AggregateIDs: []string{"agg-third", "agg-first", "agg-second"},
		}
		localSvc := NewService(nil, localStore, nil, nil, manifests)
		liveSum, err := localSvc.ComputeSessionSummary(context.Background(), ses)
		if err != nil {
			t.Fatalf("ComputeSessionSummary failed: %v", err)
		}
		if !slices.Equal(liveSum.ModesPlayed, []string{"Control", "Rumble", "Clash"}) {
			t.Fatalf("expected chronological ModesPlayed [Control Rumble Clash], got %v", liveSum.ModesPlayed)
		}

		collected := domain.CollectSessionAggregates(ses.AggregateIDs, map[string]domain.Aggregate{
			a3.ID: a3,
			a1.ID: a1,
			a2.ID: a2,
		})
		backfillSum := domain.PrepareSessionSummary(ses, collected).Build(domain.SessionSummaryLookups{
			ItemDefs: manifests.items,
		})
		if !liveSum.Equal(&backfillSum) {
			t.Fatalf("expected live summary to match backfill summary:\nlive=%+v\nbackfill=%+v", liveSum, backfillSum)
		}
	})

	t.Run("zero deaths guards division by zero and unknown weapon fallback", func(t *testing.T) {
		aggStore.seed(domain.Aggregate{
			ID:         "agg-zero-d",
			ActivityID: "act-zero-d",
			ActivityDetails: domain.ActivityInfo{
				InstanceID: "act-zero-d",
				Mode:       "Rumble",
			},
			Performance: map[string]domain.Performance{
				"char-1": {
					PlayerStats: domain.PlayerStats{
						Standing: statVal(0),
						Kills:    statVal(7),
						Deaths:   statVal(0),
						Assists:  statVal(2),
					},
					Weapons: map[string]domain.WeaponMetrics{
						"9999": weaponMetrics(9999, 7, "", ""),
					},
				},
			},
		})
		sum, err := svc.ComputeSessionSummary(context.Background(), domain.Session{
			ID:           "ses-zero-d",
			CharacterID:  "char-1",
			AggregateIDs: []string{"agg-zero-d"},
		})
		if err != nil {
			t.Fatalf("ComputeSessionSummary failed: %v", err)
		}
		if sum.KDRatio != 7.0 || sum.KDARatio != 8.0 {
			t.Fatalf("expected KD=7.0 KDA=8.0 with 0 deaths, got KD=%f KDA=%f", sum.KDRatio, sum.KDARatio)
		}
		if len(sum.TopWeapons) != 1 || sum.TopWeapons[0].Name != "Unknown Weapon" {
			t.Fatalf("expected Unknown Weapon fallback, got %+v", sum.TopWeapons)
		}
	})
}

func TestService_ComputeSessionSummary_Companions(t *testing.T) {
	now := time.Date(2026, 4, 15, 21, 0, 0, 0, time.UTC)

	t.Run("aggregates friend swapping characters and excludes opponents randoms privates and detached links", func(t *testing.T) {
		aggStore := newFakeAggregateStore()
		users := &fakeUserReader{}

		aggStore.seed(domain.Aggregate{
			ID:         "agg-1",
			ActivityID: "act-1",
			ActivityDetails: domain.ActivityInfo{
				InstanceID: "act-1",
				Mode:       "Control",
				Period:     now.Add(-30 * time.Minute),
			},
			SessionIDs: []string{"ses-A", "ses-B1", "ses-D", "ses-E", "ses-F"},
			SnapshotLinks: map[string]domain.SnapshotLink{
				"char-A":        {CharacterID: "char-A", SessionID: "ses-A", UserID: "user-A", DisplayName: "Alpha#1111"},
				"char-B-hunter": {CharacterID: "char-B-hunter", SessionID: "ses-B1", UserID: "user-B", DisplayName: "Bravo#2222", CharacterClass: "Hunter", EmblemURL: "/emblem/b-hunter.jpg"},
				"char-D":        {CharacterID: "char-D", SessionID: "ses-D", UserID: "user-D", DisplayName: "Delta#4444"},
				"char-E":        {CharacterID: "char-E", SessionID: "ses-E", UserID: "user-E", DisplayName: "Echo#5555"},
				"char-F":        {CharacterID: "char-F", SessionID: "ses-F", UserID: "user-F", DisplayName: "Foxtrot#6666"},
				"char-G":        {CharacterID: "char-G", SnapshotID: "snap-G", UserID: "user-G", DisplayName: "Ghost#7777"},
			},
			Performance: map[string]domain.Performance{
				"char-A":        makeCompanionPerf(0, 17, 5001, "5001"),
				"char-B-hunter": makeCompanionPerf(0, 17, 5001, "5001"),
				"char-D":        makeCompanionPerf(1, 18, 5001, "5001"),
				"char-E":        makeCompanionPerf(0, 17, 5002, "5002"),
				"char-F":        makeCompanionPerf(0, 17, 0, "0"),
				"char-G":        makeCompanionPerf(0, 17, 5001, "5001"),
			},
		})
		aggStore.seed(domain.Aggregate{
			ID:         "agg-2",
			ActivityID: "act-2",
			ActivityDetails: domain.ActivityInfo{
				InstanceID: "act-2",
				Mode:       "Control",
				Period:     now.Add(-20 * time.Minute),
			},
			SessionIDs: []string{"ses-A", "ses-B1"},
			SnapshotLinks: map[string]domain.SnapshotLink{
				"char-A":        {CharacterID: "char-A", SessionID: "ses-A", UserID: "user-A", DisplayName: "Alpha#1111"},
				"char-B-hunter": {CharacterID: "char-B-hunter", SessionID: "ses-B1", UserID: "user-B", DisplayName: "Bravo#2222", CharacterClass: "Hunter", EmblemURL: "/emblem/b-hunter.jpg"},
			},
			Performance: map[string]domain.Performance{
				"char-A":        makeCompanionPerf(1, 17, 5001, "5001"),
				"char-B-hunter": makeCompanionPerf(1, 17, 5001, "5001"),
			},
		})
		aggStore.seed(domain.Aggregate{
			ID:         "agg-3",
			ActivityID: "act-3",
			ActivityDetails: domain.ActivityInfo{
				InstanceID: "act-3",
				Mode:       "Control",
				Period:     now.Add(-10 * time.Minute),
			},
			SessionIDs: []string{"ses-A", "ses-B2"},
			SnapshotLinks: map[string]domain.SnapshotLink{
				"char-A":         {CharacterID: "char-A", SessionID: "ses-A", UserID: "user-A", DisplayName: "Alpha#1111"},
				"char-B-warlock": {CharacterID: "char-B-warlock", SessionID: "ses-B2", UserID: "user-B", DisplayName: "Bravo#2222", CharacterClass: "Warlock", EmblemURL: "/emblem/b-warlock.jpg"},
			},
			Performance: map[string]domain.Performance{
				"char-A":         makeCompanionPerf(0, 17, 5001, "5001"),
				"char-B-warlock": makeCompanionPerf(0, 17, 5001, "5001"),
			},
		})
		aggStore.seed(domain.Aggregate{
			ID:         "agg-4",
			ActivityID: "act-4",
			ActivityDetails: domain.ActivityInfo{
				InstanceID:   "act-4",
				Mode:         "Clash",
				IsPrivate:    true,
				HasIsPrivate: true,
				Period:       now.Add(-5 * time.Minute),
			},
			SessionIDs: []string{"ses-A", "ses-C"},
			SnapshotLinks: map[string]domain.SnapshotLink{
				"char-A": {CharacterID: "char-A", SessionID: "ses-A", UserID: "user-A", DisplayName: "Alpha#1111"},
				"char-C": {CharacterID: "char-C", SessionID: "ses-C", UserID: "user-C", DisplayName: "Charlie#3333", CharacterClass: "Titan", EmblemURL: "/emblem/c.jpg"},
			},
			Performance: map[string]domain.Performance{
				"char-A": makeCompanionPerf(0, 17, 6001, "6001"),
				"char-C": makeCompanionPerf(0, 17, 6001, "6001"),
			},
		})

		svc := NewService(nil, aggStore, nil, users, &fakeManifestReader{})
		summary, err := svc.ComputeSessionSummary(clog.NewContext(context.Background()), domain.Session{
			ID:           "ses-A",
			UserID:       "user-A",
			CharacterID:  "char-A",
			AggregateIDs: []string{"agg-1", "agg-2", "agg-3", "agg-4"},
		})
		if err != nil {
			t.Fatalf("ComputeSessionSummary failed: %v", err)
		}
		if users.findByCharCalls.Load() != 0 {
			t.Fatalf("expected 0 FindByCharacterIDs calls for stamped links, got %d", users.findByCharCalls.Load())
		}
		if summary.TotalMatches != 4 || len(summary.Companions) != 1 {
			t.Fatalf("expected 4 matches and 1 companion, got %+v", summary)
		}
		comp := summary.Companions[0]
		if comp.UserID != "user-B" || comp.DisplayName != "Bravo#2222" || comp.SharedMatches != 3 || comp.Wins != 2 || comp.Losses != 1 {
			t.Fatalf("unexpected companion: %+v", comp)
		}
		if len(comp.Sessions) != 2 || comp.Sessions[0].SessionID != "ses-B1" || comp.Sessions[0].SharedMatches != 2 || comp.Sessions[1].SessionID != "ses-B2" || comp.Sessions[1].SharedMatches != 1 {
			t.Fatalf("unexpected companion sessions: %+v", comp.Sessions)
		}
	})

	t.Run("legacy unstamped links resolve via single batched FindByCharacterIDs lookup", func(t *testing.T) {
		aggStore := newFakeAggregateStore()
		users := &fakeUserReader{
			users: map[string]domain.User{
				"user-B": {
					ID:           "user-B",
					DisplayName:  "LegacyBravo#2222",
					CharacterIDs: []string{"char-B"},
					Characters:   []domain.Character{{ID: "char-B", Class: "Titan", EmblemURL: "/emblem/legacy-b.jpg"}},
				},
				"user-C": {
					ID:           "user-C",
					DisplayName:  "LegacyCharlie#3333",
					CharacterIDs: []string{"char-C"},
					Characters:   []domain.Character{{ID: "char-C", Class: "Warlock", EmblemURL: "/emblem/legacy-c.jpg"}},
				},
			},
		}
		aggStore.seed(domain.Aggregate{
			ID:         "agg-legacy",
			ActivityID: "act-legacy",
			ActivityDetails: domain.ActivityInfo{
				InstanceID: "act-legacy",
				Mode:       "Trials of Osiris",
				Period:     now.Add(-15 * time.Minute),
			},
			SessionIDs: []string{"ses-A", "ses-B", "ses-C"},
			SnapshotLinks: map[string]domain.SnapshotLink{
				"char-A": {CharacterID: "char-A", SessionID: "ses-A"},
				"char-B": {CharacterID: "char-B", SessionID: "ses-B"},
				"char-C": {CharacterID: "char-C", SessionID: "ses-C"},
			},
			Performance: map[string]domain.Performance{
				"char-A": makeCompanionPerf(0, -1, 8888, ""),
				"char-B": makeCompanionPerf(0, -1, 8888, ""),
				"char-C": makeCompanionPerf(0, -1, 8888, ""),
			},
		})

		svc := NewService(nil, aggStore, nil, users, &fakeManifestReader{})
		summary, err := svc.ComputeSessionSummary(clog.NewContext(context.Background()), domain.Session{
			ID:           "ses-A",
			UserID:       "user-A",
			CharacterID:  "char-A",
			AggregateIDs: []string{"agg-legacy"},
		})
		if err != nil {
			t.Fatalf("ComputeSessionSummary failed: %v", err)
		}
		if users.findByCharCalls.Load() != 1 {
			t.Fatalf("expected 1 batched FindByCharacterIDs call, got %d", users.findByCharCalls.Load())
		}
		if len(summary.Companions) != 2 || summary.Companions[0].UserID != "user-B" || summary.Companions[1].UserID != "user-C" {
			t.Fatalf("unexpected legacy companions: %+v", summary.Companions)
		}
	})
}
