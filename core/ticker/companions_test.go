package ticker

import (
	"oneTrick/core/domain"
	"testing"
	"testing/synctest"
	"time"

	clog "github.com/Shannor/canonical-logger"
)

func statPair(val float64, display string) domain.StatValuePair {
	return domain.StatValuePair{Value: val, DisplayValue: display, Present: true}
}

func makeCompanionPerf(standing, team, fireteamID float64, fireteamDisplay string) domain.Performance {
	ps := domain.PlayerStats{
		Standing: statVal(standing),
		Kills:    statVal(10),
		Deaths:   statVal(5),
		Assists:  statVal(3),
	}
	if team >= 0 {
		ps.Team = statVal(team)
	}
	if fireteamID >= 0 {
		ps.FireteamID = statPair(fireteamID, fireteamDisplay)
	}
	return domain.Performance{
		PlayerStats: ps,
		Weapons: map[string]domain.WeaponMetrics{
			"1001": weaponMetrics(1001, 5, "Rose", "/img/rose.png"),
		},
	}
}

func TestRunTick_TwoPhaseCompanionSync(t *testing.T) {
	newTwoStackFixture := func(order []string) (*service, *memorySessionStore, *fakeSessionUserService, *fakeSessionD2Service, *fakeSessionAggregateService) {
		now := time.Now()
		store := newMemorySessionStore()
		store.candidateOrder = order
		store.docs["ses-A"] = &domain.Session{
			ID:          "ses-A",
			UserID:      "user-A",
			CharacterID: "char-A",
			StartedAt:   now.Add(-30 * time.Minute),
			Status:      domain.SessionStatusPending,
		}
		store.docs["ses-B"] = &domain.Session{
			ID:          "ses-B",
			UserID:      "user-B",
			CharacterID: "char-B",
			StartedAt:   now.Add(-30 * time.Minute),
			Status:      domain.SessionStatusPending,
		}

		uSvc := &fakeSessionUserService{
			users: map[string]*domain.User{
				"user-A": {
					ID:                  "user-A",
					DisplayName:         "Alpha#1111",
					PrimaryMembershipID: "1001",
					Memberships:         []domain.Membership{{ID: "1001", Type: 3}},
					CharacterIDs:        []string{"char-A"},
					Characters:          []domain.Character{{ID: "char-A", Class: "Hunter", EmblemURL: "/emblem/a.jpg"}},
				},
				"user-B": {
					ID:                  "user-B",
					DisplayName:         "Bravo#2222",
					PrimaryMembershipID: "1002",
					Memberships:         []domain.Membership{{ID: "1002", Type: 3}},
					CharacterIDs:        []string{"char-B"},
					Characters:          []domain.Character{{ID: "char-B", Class: "Titan", EmblemURL: "/emblem/b.jpg"}},
				},
			},
		}

		sharedMatch := domain.ActivityInfo{
			InstanceID: "act-shared-1",
			Activity:   "Control",
			Mode:       "Control",
			IsPrivate:  false, HasIsPrivate: true,
			Period: now.Add(-5 * time.Minute),
		}
		d2Svc := &fakeSessionD2Service{
			activitiesByChr: map[string][]domain.ActivityInfo{
				"char-A": {sharedMatch},
				"char-B": {sharedMatch},
			},
			perfsByAct: map[string]map[string]domain.Performance{
				"act-shared-1": {
					"char-A": makeCompanionPerf(0, 17, 4242, "4242"),
					"char-B": makeCompanionPerf(0, 17, 4242, "4242"),
				},
			},
		}

		aggSvc := newFakeSessionAggregateService()
		svc := &service{
			store:            store,
			aggregateService: aggSvc,
			userService:      uSvc,
			compRanks:        d2Svc,
			activityHistory:  d2Svc,
			performances:     d2Svc,
			snapshotService:  &fakeSessionSnapshotService{},
			manifestService:  &fakeSessionManifestService{},
		}
		return svc, store, uSvc, d2Svc, aggSvc
	}

	assertSingleCompanion := func(t *testing.T, ses *domain.Session, wantUserID, wantDisplay, wantSessionID, wantCharID, wantClass, wantEmblem string) {
		t.Helper()
		if ses.Summary == nil || ses.Summary.Companions == nil {
			t.Fatalf("session %s missing Summary.Companions: %+v", ses.ID, ses.Summary)
		}
		comps := ses.Summary.Companions
		if len(comps) != 1 {
			t.Fatalf("session %s expected 1 companion, got %+v", ses.ID, comps)
		}
		c := comps[0]
		if c.UserID != wantUserID || c.DisplayName != wantDisplay || c.SharedMatches != 1 || c.Wins != 1 || c.Losses != 0 {
			t.Fatalf("session %s unexpected companion: %+v", ses.ID, c)
		}
		if len(c.Sessions) != 1 {
			t.Fatalf("session %s expected 1 companion session entry, got %+v", ses.ID, c.Sessions)
		}
		cs := c.Sessions[0]
		if cs.SessionID != wantSessionID || cs.CharacterID != wantCharID || cs.SharedMatches != 1 ||
			cs.Class != wantClass || cs.EmblemURL != wantEmblem {
			t.Fatalf("session %s unexpected companion session entry: %+v", ses.ID, cs)
		}
	}

	for _, tc := range []struct {
		name  string
		order []string
	}{
		{name: "order [A, B]", order: []string{"ses-A", "ses-B"}},
		{name: "order [B, A]", order: []string{"ses-B", "ses-A"}},
	} {
		t.Run("symmetric companions in single tick "+tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				svc, store, uSvc, _, _ := newTwoStackFixture(tc.order)

				if _, err := svc.Run(clog.NewContext(t.Context()), Options{SkipSave: true}); err != nil {
					t.Fatalf("RunTick failed: %v", err)
				}

				if uSvc.findByCharCalls.Load() != 0 {
					t.Fatalf("expected 0 FindByCharacterIDs calls when links are stamped, got %d", uSvc.findByCharCalls.Load())
				}

				assertSingleCompanion(t, store.docs["ses-A"], "user-B", "Bravo#2222", "ses-B", "char-B", "Titan", "/emblem/b.jpg")
				assertSingleCompanion(t, store.docs["ses-B"], "user-A", "Alpha#1111", "ses-A", "char-A", "Hunter", "/emblem/a.jpg")

			})
		})
	}

	t.Run("staggered ticks recompute already-synced teammate session in phase 2", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			svc, store, _, d2Svc, _ := newTwoStackFixture([]string{"ses-A", "ses-B"})

			// Tick 1: Only Player A has the activity visible from Bungie yet.
			sharedMatch := d2Svc.activitiesByChr["char-A"][0]
			d2Svc.activitiesByChr["char-B"] = nil

			if _, err := svc.Run(clog.NewContext(t.Context()), Options{SkipSave: true}); err != nil {
				t.Fatalf("Tick 1 failed: %v", err)
			}
			if store.docs["ses-A"].Summary == nil || store.docs["ses-A"].Summary.Companions == nil || len(store.docs["ses-A"].Summary.Companions) != 0 {
				t.Fatalf("expected 0 companions on ses-A after tick 1, got %+v", store.docs["ses-A"].Summary)
			}

			// Tick 2: Player A already saw act-shared-1 (skipped in Phase 1), Player B links it -> Phase 2 refreshes BOTH.
			d2Svc.activitiesByChr["char-B"] = []domain.ActivityInfo{sharedMatch}
			if _, err := svc.Run(clog.NewContext(t.Context()), Options{SkipSave: true}); err != nil {
				t.Fatalf("Tick 2 failed: %v", err)
			}

			assertSingleCompanion(t, store.docs["ses-A"], "user-B", "Bravo#2222", "ses-B", "char-B", "Titan", "/emblem/b.jpg")
			assertSingleCompanion(t, store.docs["ses-B"], "user-A", "Alpha#1111", "ses-A", "char-A", "Hunter", "/emblem/a.jpg")

		})
	})

	t.Run("non-candidate completed sibling session is fetched via GetDoc and updated in phase 2", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			now := time.Now()
			svc, store, _, d2Svc, aggSvc := newTwoStackFixture([]string{"ses-B"})

			// Player A completed their session outside completedGracePeriod so it is NOT in GetTickCandidates.
			completedAt := now.Add(-completedGracePeriod - 30*time.Minute)
			store.docs["ses-A"].Status = domain.SessionStatusComplete
			store.docs["ses-A"].CompletedAt = &completedAt
			store.docs["ses-A"].AggregateIDs = []string{"agg-existing"}
			store.candidateOrder = nil

			aggSvc.seed(domain.Aggregate{
				ID:         "agg-existing",
				ActivityID: "act-shared-1",
				ActivityDetails: domain.ActivityInfo{
					InstanceID: "act-shared-1",
					Activity:   "Control",
					Mode:       "Control",
					IsPrivate:  false, HasIsPrivate: true,
					Period: now.Add(-5 * time.Minute),
				},
				CharacterIDs: []string{"char-A"},
				SessionIDs:   []string{"ses-A"},
				SnapshotLinks: map[string]domain.SnapshotLink{
					"char-A": {
						CharacterID:    "char-A",
						SessionID:      "ses-A",
						UserID:         "user-A",
						DisplayName:    "Alpha#1111",
						CharacterClass: "Hunter",
						EmblemURL:      "/emblem/a.jpg",
					},
				},
				Performance: map[string]domain.Performance{
					"char-A": makeCompanionPerf(0, 17, 4242, "4242"),
				},
			})
			d2Svc.activitiesByChr["char-A"] = nil

			resp, err := svc.Run(clog.NewContext(t.Context()), Options{SkipSave: true})
			if err != nil {
				t.Fatalf("RunTick failed: %v", err)
			}
			if resp.TotalSessions != 1 {
				t.Fatalf("expected only 1 candidate (ses-B), got %d", resp.TotalSessions)
			}
			if store.getDocCalls.Load() == 0 {
				t.Fatalf("expected Phase 2 to fetch non-candidate sibling ses-A via GetDoc")
			}

			assertSingleCompanion(t, store.docs["ses-A"], "user-B", "Bravo#2222", "ses-B", "char-B", "Titan", "/emblem/b.jpg")
			assertSingleCompanion(t, store.docs["ses-B"], "user-A", "Alpha#1111", "ses-A", "char-A", "Hunter", "/emblem/a.jpg")

		})
	})
}
