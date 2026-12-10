package session

import (
	"errors"
	"fmt"
	"oneTrick/core/domain"
	"testing"
	"time"

	clog "github.com/Shannor/canonical-logger"
)

func TestSessionHydration(t *testing.T) {
	now := time.Date(2026, 4, 20, 20, 0, 0, 0, time.UTC)

	t.Run("hydrates companion snapshots and participants with zero user calls when SnapshotLink metadata is stamped", func(t *testing.T) {
		store := newFakeSessionStore()
		store.docs["ses-A"] = domain.Session{
			ID:           "ses-A",
			UserID:       "user-A",
			CharacterID:  "char-A",
			AggregateIDs: []string{"agg-1", "agg-2", "agg-3", "agg-4"},
		}

		aggStore := newFakeAggregateStore()
		aggStore.seed(domain.Aggregate{
			ID:         "agg-1",
			ActivityID: "act-1",
			CreatedAt:  now.Add(-40 * time.Minute),
			ActivityDetails: domain.ActivityInfo{
				InstanceID: "act-1",
			},
			SnapshotLinks: map[string]domain.SnapshotLink{
				"char-A":          {CharacterID: "char-A", SessionID: "ses-A", SnapshotID: "snap-A1", UserID: "user-A", DisplayName: "Alpha#1111"},
				"char-B-hunter":   {CharacterID: "char-B-hunter", SessionID: "ses-B1", SnapshotID: "snap-B1", UserID: "user-B", DisplayName: "Bravo#2222", CharacterClass: "Hunter", EmblemURL: "https://www.bungie.net/emblem-b1.jpg"},
				"char-D-opp":      {CharacterID: "char-D-opp", SessionID: "ses-D", SnapshotID: "snap-D", UserID: "user-D", DisplayName: "Delta#4444"},
				"char-E-rand":     {CharacterID: "char-E-rand", SessionID: "ses-E", SnapshotID: "snap-E", UserID: "user-E", DisplayName: "Echo#5555"},
				"char-G-detached": {CharacterID: "char-G-detached", SnapshotID: "snap-G", UserID: "user-G", DisplayName: "Golf#7777"},
			},
			Performance: map[string]domain.Performance{
				"char-A":          makeCompanionPerf(0, 17, 99001, "99001"),
				"char-B-hunter":   makeCompanionPerf(0, 17, 99001, "99001"),
				"char-D-opp":      makeCompanionPerf(1, 18, 99001, "99001"),
				"char-E-rand":     makeCompanionPerf(0, 17, 88888, "88888"),
				"char-G-detached": makeCompanionPerf(0, 17, 99001, "99001"),
			},
		})
		aggStore.seed(domain.Aggregate{
			ID:         "agg-2",
			ActivityID: "act-2",
			CreatedAt:  now.Add(-30 * time.Minute),
			ActivityDetails: domain.ActivityInfo{
				InstanceID: "act-2",
			},
			SnapshotLinks: map[string]domain.SnapshotLink{
				"char-A": {CharacterID: "char-A", SessionID: "ses-A", SnapshotID: "snap-A2", UserID: "user-A", DisplayName: "Alpha#1111"},
			},
			Performance: map[string]domain.Performance{
				"char-A": makeCompanionPerf(0, 17, 99002, "99002"),
			},
		})
		aggStore.seed(domain.Aggregate{
			ID:         "agg-3",
			ActivityID: "act-3",
			CreatedAt:  now.Add(-20 * time.Minute),
			ActivityDetails: domain.ActivityInfo{
				InstanceID: "act-3",
			},
			SnapshotLinks: map[string]domain.SnapshotLink{
				"char-A":         {CharacterID: "char-A", SessionID: "ses-A", SnapshotID: "snap-A1", UserID: "user-A", DisplayName: "Alpha#1111"},
				"char-B-warlock": {CharacterID: "char-B-warlock", SessionID: "ses-B2", SnapshotID: "snap-B2", UserID: "user-B", DisplayName: "Bravo#2222", CharacterClass: "Warlock", EmblemURL: "https://www.bungie.net/emblem-b2.jpg"},
			},
			Performance: map[string]domain.Performance{
				"char-A":         makeCompanionPerf(1, 17, 99003, "99003"),
				"char-B-warlock": makeCompanionPerf(1, 17, 99003, "99003"),
			},
		})
		aggStore.seed(domain.Aggregate{
			ID:         "agg-4",
			ActivityID: "act-4",
			CreatedAt:  now.Add(-10 * time.Minute),
			ActivityDetails: domain.ActivityInfo{
				InstanceID:   "act-4",
				IsPrivate:    true,
				HasIsPrivate: true,
			},
			SnapshotLinks: map[string]domain.SnapshotLink{
				"char-A":         {CharacterID: "char-A", SessionID: "ses-A", SnapshotID: "snap-A1", UserID: "user-A"},
				"char-C-private": {CharacterID: "char-C-private", SessionID: "ses-C", SnapshotID: "snap-C", UserID: "user-C", DisplayName: "Charlie#3333"},
			},
			Performance: map[string]domain.Performance{
				"char-A":         makeCompanionPerf(0, 17, 99004, "99004"),
				"char-C-private": makeCompanionPerf(0, 17, 99004, "99004"),
			},
		})

		users := &fakeUserReader{}
		snaps := &fakeSnapshotReader{}
		svc := NewService(store, aggStore, snaps, users, nil)

		res, err := svc.(*service).loadSessionHydration(clog.NewContext(t.Context()), "ses-A", "sessionService.getSessionDetail")
		if err != nil {
			t.Fatalf("loadSessionHydration failed: %v", err)
		}

		if store.getCalls.Load() != 1 || aggStore.listByIDCalls.Load() != 1 || snaps.getByIDsCalls.Load() != 1 {
			t.Fatalf("expected 1 read per store, got ses=%d agg=%d snap=%d", store.getCalls.Load(), aggStore.listByIDCalls.Load(), snaps.getByIDsCalls.Load())
		}
		if users.findByCharCalls.Load() != 0 || users.getUserCalls.Load() != 0 {
			t.Fatalf("expected 0 user calls for stamped links, got find=%d get=%d", users.findByCharCalls.Load(), users.getUserCalls.Load())
		}
		if len(res.aggregates) != 4 {
			t.Fatalf("expected 4 aggregates, got %d", len(res.aggregates))
		}

		wantSnaps := []string{"snap-A1", "snap-A2", "snap-B1", "snap-B2"}
		if len(res.snapshots) != len(wantSnaps) {
			t.Fatalf("expected %d snapshots, got %d (%v)", len(wantSnaps), len(res.snapshots), res.snapshots)
		}
		for _, id := range wantSnaps {
			if _, ok := res.snapshots[id]; !ok {
				t.Fatalf("expected snapshot %s hydrated", id)
			}
		}
		for _, excluded := range []string{"snap-D", "snap-E", "snap-G", "snap-C"} {
			if _, ok := res.snapshots[excluded]; ok {
				t.Fatalf("did not expect non-companion snapshot %s", excluded)
			}
		}
		if len(res.participants) != 2 {
			t.Fatalf("expected 2 participants, got %+v", res.participants)
		}
		hunter := res.participants["char-B-hunter"]
		if hunter.UserID != "user-B" || hunter.DisplayName != "Bravo#2222" || hunter.CharacterClass != "Hunter" || hunter.EmblemURL != "https://www.bungie.net/emblem-b1.jpg" {
			t.Fatalf("unexpected char-B-hunter: %+v", hunter)
		}
		warlock := res.participants["char-B-warlock"]
		if warlock.UserID != "user-B" || warlock.CharacterClass != "Warlock" || warlock.EmblemURL != "https://www.bungie.net/emblem-b2.jpg" {
			t.Fatalf("unexpected char-B-warlock: %+v", warlock)
		}
	})

	t.Run("falls back to batched user lookup for legacy links missing participant metadata", func(t *testing.T) {
		store := newFakeSessionStore()
		store.docs["ses-A"] = domain.Session{
			ID:           "ses-A",
			UserID:       "user-A",
			CharacterID:  "char-A",
			AggregateIDs: []string{"agg-legacy"},
		}
		aggStore := newFakeAggregateStore()
		aggStore.seed(domain.Aggregate{
			ID:         "agg-legacy",
			ActivityID: "act-legacy",
			ActivityDetails: domain.ActivityInfo{
				InstanceID: "act-legacy",
			},
			SnapshotLinks: map[string]domain.SnapshotLink{
				"char-A": {CharacterID: "char-A", SessionID: "ses-A", SnapshotID: "snap-A"},
				"char-B": {CharacterID: "char-B", SessionID: "ses-B", SnapshotID: "snap-B"},
			},
			Performance: map[string]domain.Performance{
				"char-A": makeCompanionPerf(0, 17, 55555, "55555"),
				"char-B": makeCompanionPerf(0, 17, 55555, "55555"),
			},
		})
		users := &fakeUserReader{
			users: map[string]domain.User{
				"user-B": {
					ID:           "user-B",
					DisplayName:  "LegacyBravo#2222",
					CharacterIDs: []string{"char-B"},
					Characters:   []domain.Character{{ID: "char-B", Class: "Titan", EmblemURL: "https://www.bungie.net/titan.jpg"}},
				},
			},
		}
		snaps := &fakeSnapshotReader{}
		svc := NewService(store, aggStore, snaps, users, nil)

		res, err := svc.(*service).loadSessionHydration(clog.NewContext(t.Context()), "ses-A", "sessionService.getSessionDetail")
		if err != nil {
			t.Fatalf("loadSessionHydration failed: %v", err)
		}
		if users.findByCharCalls.Load() != 1 {
			t.Fatalf("expected 1 fallback FindByCharacterIDs call, got %d", users.findByCharCalls.Load())
		}
		p, ok := res.participants["char-B"]
		if !ok || p.UserID != "user-B" || p.DisplayName != "LegacyBravo#2222" || p.CharacterClass != "Titan" {
			t.Fatalf("unexpected fallback participant: %+v", p)
		}
		if _, ok := res.snapshots["snap-B"]; !ok {
			t.Fatalf("expected companion snapshot snap-B hydrated")
		}
	})

	t.Run("deduplicates snapshot IDs across 35 solo matches into one batch call", func(t *testing.T) {
		const charID = "char-1"
		aggIDs := make([]string, 35)
		aggStore := newFakeAggregateStore()
		for i := range 35 {
			aggIDs[i] = fmt.Sprintf("agg-%d", i)
			snapID := "snap-a"
			if i%2 == 1 {
				snapID = "snap-b"
			}
			aggStore.seed(domain.Aggregate{
				ID:         aggIDs[i],
				ActivityID: fmt.Sprintf("act-%d", i),
				SnapshotLinks: map[string]domain.SnapshotLink{
					charID: {CharacterID: charID, SnapshotID: snapID},
				},
			})
		}

		store := newFakeSessionStore()
		store.docs["ses-1"] = domain.Session{
			ID:           "ses-1",
			UserID:       "user-1",
			CharacterID:  charID,
			AggregateIDs: aggIDs,
		}
		snaps := &fakeSnapshotReader{}
		users := &fakeUserReader{}
		svc := NewService(store, aggStore, snaps, users, nil)

		res, err := svc.(*service).loadSessionHydration(clog.NewContext(t.Context()), "ses-1", "sessionService.getSessionDetail")
		if err != nil {
			t.Fatalf("loadSessionHydration failed: %v", err)
		}
		if snaps.getByIDsCalls.Load() != 1 || len(snaps.capturedIDs) != 2 {
			t.Fatalf("expected 1 GetByIDs call with 2 deduped IDs, got calls=%d ids=%v", snaps.getByIDsCalls.Load(), snaps.capturedIDs)
		}
		if len(res.snapshots) != 2 || len(res.participants) != 0 || users.findByCharCalls.Load() != 0 {
			t.Fatalf("unexpected result: snaps=%d participants=%d userCalls=%d", len(res.snapshots), len(res.participants), users.findByCharCalls.Load())
		}
	})

	t.Run("sorts returned aggregates ascending by CreatedAt with ID tie-breaker", func(t *testing.T) {
		store := newFakeSessionStore()
		store.docs["ses-order"] = domain.Session{
			ID:           "ses-order",
			UserID:       "user-1",
			CharacterID:  "char-1",
			AggregateIDs: []string{"agg-3", "agg-1b", "agg-1a", "agg-2"},
		}
		aggStore := newFakeAggregateStore()
		aggStore.seed(domain.Aggregate{ID: "agg-3", CreatedAt: now.Add(-10 * time.Minute)})
		aggStore.seed(domain.Aggregate{ID: "agg-1b", CreatedAt: now.Add(-30 * time.Minute)})
		aggStore.seed(domain.Aggregate{ID: "agg-1a", CreatedAt: now.Add(-30 * time.Minute)})
		aggStore.seed(domain.Aggregate{ID: "agg-2", CreatedAt: now.Add(-20 * time.Minute)})

		svc := NewService(store, aggStore, &fakeSnapshotReader{}, &fakeUserReader{}, nil)
		res, err := svc.(*service).loadSessionHydration(clog.NewContext(t.Context()), "ses-order", "sessionService.getSessionDetail")
		if err != nil {
			t.Fatalf("loadSessionHydration failed: %v", err)
		}
		wantOrder := []string{"agg-1a", "agg-1b", "agg-2", "agg-3"}
		if len(res.aggregates) != len(wantOrder) {
			t.Fatalf("expected %d aggregates, got %d", len(wantOrder), len(res.aggregates))
		}
		for i, wantID := range wantOrder {
			if res.aggregates[i].ID != wantID {
				t.Fatalf("position %d: expected %s, got %s", i, wantID, res.aggregates[i].ID)
			}
		}
	})

	t.Run("empty session returns non-nil empty collections with zero downstream reads", func(t *testing.T) {
		store := newFakeSessionStore()
		store.docs["ses-empty"] = domain.Session{ID: "ses-empty", UserID: "user-1", CharacterID: "char-1"}
		aggStore := newFakeAggregateStore()
		snaps := &fakeSnapshotReader{}
		svc := NewService(store, aggStore, snaps, &fakeUserReader{}, nil)

		res, err := svc.GetSessionDetail(clog.NewContext(t.Context()), "ses-empty")
		if err != nil {
			t.Fatalf("expected nil error, got %v", err)
		}
		if res.Matches == nil || res.Loadouts == nil || res.CompanionLoadouts == nil || res.Participants == nil {
			t.Fatalf("expected non-nil empty collections, got %+v", res)
		}
		if aggStore.listByIDCalls.Load() != 0 || snaps.getByIDsCalls.Load() != 0 {
			t.Fatalf("expected 0 downstream reads for empty session")
		}
	})

	t.Run("handles legacy session doc missing embedded id field", func(t *testing.T) {
		store := newFakeSessionStore()
		store.docs["ses-legacy"] = domain.Session{
			ID:           "",
			UserID:       "user-A",
			CharacterID:  "char-A",
			AggregateIDs: []string{"agg-1"},
		}
		aggStore := newFakeAggregateStore()
		aggStore.seed(domain.Aggregate{
			ID:         "agg-1",
			ActivityID: "act-1",
			ActivityDetails: domain.ActivityInfo{
				InstanceID: "act-1",
			},
			SnapshotLinks: map[string]domain.SnapshotLink{
				"char-A":            {CharacterID: "char-A", SessionID: "ses-legacy", SnapshotID: "snap-A", UserID: "user-A"},
				"char-same-session": {CharacterID: "char-same-session", SessionID: "ses-legacy", SnapshotID: "snap-same", UserID: "user-X", DisplayName: "SameSession#0000"},
				"char-B":            {CharacterID: "char-B", SessionID: "ses-B", SnapshotID: "snap-B", UserID: "user-B", DisplayName: "Bravo#2222"},
			},
			Performance: map[string]domain.Performance{
				"char-A":            makeCompanionPerf(0, 17, 12345, "12345"),
				"char-same-session": makeCompanionPerf(0, 17, 12345, "12345"),
				"char-B":            makeCompanionPerf(0, 17, 12345, "12345"),
			},
		})
		svc := NewService(store, aggStore, &fakeSnapshotReader{}, &fakeUserReader{}, nil)

		res, err := svc.(*service).loadSessionHydration(clog.NewContext(t.Context()), "ses-legacy", "sessionService.getSessionDetail")
		if err != nil {
			t.Fatalf("loadSessionHydration failed: %v", err)
		}
		if len(res.participants) != 1 {
			t.Fatalf("expected only char-B participant, got %+v", res.participants)
		}
		if _, ok := res.participants["char-B"]; !ok {
			t.Fatalf("expected char-B in participants, got %+v", res.participants)
		}
	})

	t.Run("missing session returns ErrNotFound", func(t *testing.T) {
		svc := NewService(newFakeSessionStore(), newFakeAggregateStore(), &fakeSnapshotReader{}, &fakeUserReader{}, nil)
		_, err := svc.(*service).loadSessionHydration(clog.NewContext(t.Context()), "missing-id", "sessionService.getSessionDetail")
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("expected ErrNotFound, got %v", err)
		}
	})
}
