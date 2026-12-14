package session

import (
	"context"
	"errors"
	"oneTrick/core/domain"
	"slices"
	"testing"
	"time"

	clog "github.com/Shannor/canonical-logger"
)

func TestMaintenanceWorkflow_BackfillSessionSummaries(t *testing.T) {
	now := time.Date(2026, 4, 20, 21, 0, 0, 0, time.UTC)

	seedHistoricalFireteam := func() (*fakeSessionStore, *fakeAggregateStore, *fakeUserReader) {
		store := newFakeSessionStore()
		store.docs["ses-A"] = domain.Session{
			ID:           "ses-A",
			UserID:       "user-A",
			CharacterID:  "char-A",
			AggregateIDs: []string{"agg-shared", "agg-solo-A"},
			Summary: &domain.SessionSummary{
				TotalMatches: 2,
				Wins:         2,
				Losses:       0,
			},
		}
		store.docs["ses-B"] = domain.Session{
			ID:           "ses-B",
			UserID:       "user-B",
			CharacterID:  "char-B",
			AggregateIDs: []string{"agg-shared"},
		}
		store.docs["ses-solo-only"] = domain.Session{
			ID:           "ses-solo-only",
			UserID:       "user-S",
			CharacterID:  "char-S",
			AggregateIDs: []string{"agg-solo-S"},
		}

		aggStore := newFakeAggregateStore()
		aggStore.seed(domain.Aggregate{
			ID:         "agg-shared",
			ActivityID: "act-shared",
			CreatedAt:  now.Add(-20 * time.Minute),
			ActivityDetails: domain.ActivityInfo{
				InstanceID: "act-shared",
				Mode:       "Control",
			},
			SessionIDs: []string{"ses-A", "ses-B"},
			SnapshotLinks: map[string]domain.SnapshotLink{
				"char-A": {CharacterID: "char-A", SessionID: "ses-A", SnapshotID: "snap-A"},
				"char-B": {CharacterID: "char-B", SessionID: "ses-B", SnapshotID: "snap-B"},
			},
			Performance: map[string]domain.Performance{
				"char-A": makeCompanionPerf(0, 17, 777001, "777001"),
				"char-B": makeCompanionPerf(0, 17, 777001, "777001"),
			},
		})
		aggStore.seed(domain.Aggregate{
			ID:         "agg-solo-A",
			ActivityID: "act-solo-A",
			CreatedAt:  now.Add(-10 * time.Minute),
			ActivityDetails: domain.ActivityInfo{
				InstanceID: "act-solo-A",
				Mode:       "Control",
			},
			SessionIDs: []string{"ses-A"},
			SnapshotLinks: map[string]domain.SnapshotLink{
				"char-A": {CharacterID: "char-A", SessionID: "ses-A", SnapshotID: "snap-A"},
			},
			Performance: map[string]domain.Performance{
				"char-A": makeCompanionPerf(0, 17, 777002, "777002"),
			},
		})
		aggStore.seed(domain.Aggregate{
			ID:         "agg-solo-S",
			ActivityID: "act-solo-S",
			CreatedAt:  now.Add(-5 * time.Minute),
			ActivityDetails: domain.ActivityInfo{
				InstanceID: "act-solo-S",
				Mode:       "Control",
			},
			SessionIDs: []string{"ses-solo-only"},
			SnapshotLinks: map[string]domain.SnapshotLink{
				"char-S": {CharacterID: "char-S", SessionID: "ses-solo-only"},
			},
			Performance: map[string]domain.Performance{
				"char-S": makeCompanionPerf(0, 17, 777003, "777003"),
			},
		})

		users := &fakeUserReader{
			users: map[string]domain.User{
				"user-A": {
					ID:           "user-A",
					DisplayName:  "Alpha#1111",
					CharacterIDs: []string{"char-A"},
					Characters:   []domain.Character{{ID: "char-A", Class: "Hunter", EmblemURL: "https://www.bungie.net/a.jpg"}},
				},
				"user-B": {
					ID:           "user-B",
					DisplayName:  "Bravo#2222",
					CharacterIDs: []string{"char-B"},
					Characters:   []domain.Character{{ID: "char-B", Class: "Titan", EmblemURL: ""}},
				},
			},
		}
		return store, aggStore, users
	}

	t.Run("backfills companion metadata and solo weapon rarity idempotently", func(t *testing.T) {
		store, aggStore, users := seedHistoricalFireteam()
		ctx := clog.NewContext(t.Context())
		solo := store.docs["ses-solo-only"]
		legacy, err := computeSummaryFromAggregates(ctx, solo, []domain.Aggregate{aggStore.byID["agg-solo-S"]}, users, nil, summaryResolveOptions{})
		if err != nil {
			t.Fatal(err)
		}
		solo.Summary = &legacy
		store.docs[solo.ID] = solo
		manifests := &fakeManifestReader{items: map[int64]domain.ItemManifest{
			1001: {TierType: 6, TierTypeName: "Exotic"},
		}}
		wf := NewMaintenanceWorkflow(store, aggStore, users, manifests)

		res1, err := wf.BackfillSessionSummaries(ctx, false)
		if err != nil {
			t.Fatalf("BackfillSessionSummaries run 1 failed: %v", err)
		}
		if res1.DryRun || res1.AggregatesScanned != 1 || res1.AggregatesUpdated != 1 || res1.AggregatesFailed != 0 ||
			res1.SessionsScanned != 3 || res1.SessionsUpdated != 3 || res1.SessionsFailed != 0 {
			t.Fatalf("unexpected run 1 result: %+v", res1)
		}
		if aggStore.listByIDCalls.Load() != 0 {
			t.Fatalf("expected 0 extra ListByIDs re-reads during backfill, got %d", aggStore.listByIDCalls.Load())
		}

		shared := aggStore.byID["agg-shared"]
		linkA := shared.SnapshotLinks["char-A"]
		linkB := shared.SnapshotLinks["char-B"]
		if linkA.UserID != "user-A" || linkA.DisplayName != "Alpha#1111" || linkA.CharacterClass != "Hunter" || linkA.EmblemURL != "https://www.bungie.net/a.jpg" {
			t.Fatalf("unexpected stamped linkA: %+v", linkA)
		}
		if linkB.UserID != "user-B" || linkB.DisplayName != "Bravo#2222" || linkB.CharacterClass != "Titan" {
			t.Fatalf("unexpected stamped linkB: %+v", linkB)
		}

		sesA := store.docs["ses-A"]
		if sesA.Summary == nil || len(sesA.Summary.Companions) != 1 || sesA.Summary.Companions[0].UserID != "user-B" || sesA.Summary.TotalMatches != 2 {
			t.Fatalf("unexpected ses-A summary: %+v", sesA.Summary)
		}
		sesB := store.docs["ses-B"]
		if sesB.Summary == nil || len(sesB.Summary.Companions) != 1 || sesB.Summary.Companions[0].UserID != "user-A" {
			t.Fatalf("unexpected ses-B summary: %+v", sesB.Summary)
		}
		soloSummary := store.docs["ses-solo-only"].Summary
		if soloSummary == nil || len(soloSummary.TopWeapons) != 1 || len(soloSummary.Companions) != 0 {
			t.Fatalf("unexpected solo summary: %+v", soloSummary)
		}
		if weapon := soloSummary.TopWeapons[0]; weapon.TierType != 6 || weapon.TierTypeName != "Exotic" {
			t.Fatalf("expected backfilled Exotic rarity, got %+v", weapon)
		}

		writesBefore := store.writes.Load()
		aggWritesBefore := aggStore.writes.Load()
		res2, err := wf.BackfillSessionSummaries(ctx, false)
		if err != nil {
			t.Fatalf("BackfillSessionSummaries run 2 failed: %v", err)
		}
		if res2.AggregatesScanned != 1 || res2.AggregatesUpdated != 0 || res2.SessionsScanned != 3 || res2.SessionsUpdated != 0 {
			t.Fatalf("expected 0 updates on idempotent run 2, got %+v", res2)
		}
		if store.writes.Load() != writesBefore || aggStore.writes.Load() != aggWritesBefore {
			t.Fatal("expected 0 writes on idempotent run 2")
		}
	})

	t.Run("backfills weapon-only summary differences", func(t *testing.T) {
		store, aggStore, users := seedHistoricalFireteam()
		agg := aggStore.byID["agg-solo-S"]
		owner := agg.Performance["char-S"]
		for _, weapon := range owner.Weapons {
			weapon.Stats["uniqueWeaponPrecisionKills"] = domain.UniqueStatValue{Basic: statVal(4)}
		}
		agg.Performance["char-S"] = owner

		ctx := clog.NewContext(t.Context())
		wf := NewMaintenanceWorkflow(store, aggStore, users, nil)
		if _, err := wf.BackfillSessionSummaries(ctx, false); err != nil {
			t.Fatal(err)
		}
		solo := store.docs["ses-solo-only"]
		expected := solo.Summary
		if !expected.HasWeaponKills || expected.WeaponKills == 0 || expected.TopWeapons[0].PrecisionKills != 4 {
			t.Fatalf("expected computed weapon totals: %+v", expected)
		}

		for _, field := range []string{"weaponKills", "precisionKills", "missingZero"} {
			t.Run(field, func(t *testing.T) {
				staleSession := solo
				want := expected
				if field == "missingZero" {
					for _, weapon := range owner.Weapons {
						delete(weapon.Stats, "uniqueWeaponKills")
						delete(weapon.Stats, "uniqueWeaponPrecisionKills")
					}
					zero := *expected
					zero.TopWeapons = slices.Clone(expected.TopWeapons)
					zero.TopWeapons[0].Kills = 0
					zero.TopWeapons[0].PrecisionKills = 0
					zero.WeaponKills = 0
					want = &zero
				}
				stale := *want
				stale.TopWeapons = slices.Clone(want.TopWeapons)
				switch field {
				case "weaponKills":
					stale.WeaponKills--
				case "precisionKills":
					stale.TopWeapons[0].PrecisionKills = 0
				case "missingZero":
					stale.HasWeaponKills = false
				}
				staleSession.Summary = &stale
				store.docs[solo.ID] = staleSession

				dryRun, err := wf.BackfillSessionSummaries(ctx, true)
				if err != nil || dryRun.SessionsUpdated != 1 || !store.docs[solo.ID].Summary.Equal(&stale) {
					t.Fatalf("expected a dry-run diff without writes, got %+v, err=%v", dryRun, err)
				}
				applied, err := wf.BackfillSessionSummaries(ctx, false)
				if err != nil || applied.SessionsUpdated != 1 || !store.docs[solo.ID].Summary.Equal(want) {
					t.Fatalf("expected one summary updated, got %+v, err=%v, summary=%+v", applied, err, store.docs[solo.ID].Summary)
				}
				rerun, err := wf.BackfillSessionSummaries(ctx, false)
				if err != nil || rerun.SessionsUpdated != 0 {
					t.Fatalf("expected an idempotent rerun, got %+v, err=%v", rerun, err)
				}
			})
		}
	})

	t.Run("preserves saved rarity when weapon lookup fails", func(t *testing.T) {
		store, aggStore, users := seedHistoricalFireteam()
		solo := store.docs["ses-solo-only"]
		solo.Summary = &domain.SessionSummary{
			TopWeapons: []domain.SessionWeaponSummary{{Name: "Rose", TierType: 5, TierTypeName: "Legendary"}},
		}
		store.docs[solo.ID] = solo
		wf := NewMaintenanceWorkflow(store, aggStore, users, &fakeManifestReader{getItemsErr: errors.New("manifest unavailable")})

		res, err := wf.BackfillSessionSummaries(clog.NewContext(t.Context()), false)
		if err != nil || res.SessionsFailed != 3 || res.SessionsUpdated != 0 || store.writes.Load() != 0 {
			t.Fatalf("expected lookup failures without summary writes, got %+v, err=%v", res, err)
		}
		if !solo.Summary.Equal(store.docs[solo.ID].Summary) {
			t.Fatalf("saved rarity was lost: %+v", store.docs[solo.ID].Summary)
		}
	})

	t.Run("defers sessions within the completed grace period", func(t *testing.T) {
		store, aggStore, users := seedHistoricalFireteam()
		solo := store.docs["ses-solo-only"]
		solo.Status = domain.SessionStatusComplete
		solo.CompletedAt = new(time.Now().Add(-time.Minute))
		store.docs[solo.ID] = solo
		wf := NewMaintenanceWorkflow(store, aggStore, users, nil)

		res, err := wf.BackfillSessionSummaries(clog.NewContext(t.Context()), false)
		if err != nil || res.SessionsScanned != 2 || res.SessionsUpdated != 2 || store.docs[solo.ID].Summary != nil {
			t.Fatalf("expected recent session to be left alone, got %+v, err=%v", res, err)
		}
	})

	t.Run("preserves summaries when a linked aggregate is missing from the scan", func(t *testing.T) {
		store, aggStore, users := seedHistoricalFireteam()
		solo := store.docs["ses-solo-only"]
		solo.AggregateIDs = append(solo.AggregateIDs, "late-match")
		solo.Summary = &domain.SessionSummary{TotalMatches: 2}
		store.docs[solo.ID] = solo
		wf := NewMaintenanceWorkflow(store, aggStore, users, nil)

		res, err := wf.BackfillSessionSummaries(clog.NewContext(t.Context()), false)
		if err != nil || res.SessionsFailed != 1 || res.SessionsUpdated != 2 || !solo.Summary.Equal(store.docs[solo.ID].Summary) {
			t.Fatalf("expected the stale scan to leave the saved summary intact, got %+v, err=%v", res, err)
		}
	})

	t.Run("preserves a summary written between backfill read and write", func(t *testing.T) {
		store, aggStore, users := seedHistoricalFireteam()
		concurrent := &concurrentSummaryStore{fakeSessionStore: store}
		wf := NewMaintenanceWorkflow(concurrent, aggStore, users, nil)

		res, err := wf.BackfillSessionSummaries(clog.NewContext(t.Context()), false)
		saved := store.docs["ses-solo-only"].Summary
		if err != nil || res.SessionsFailed != 1 || res.SessionsUpdated != 2 || saved == nil || saved.TotalMatches != 2 {
			t.Fatalf("expected the concurrent summary to win, got %+v, summary=%+v, err=%v", res, saved, err)
		}
	})

	t.Run("dryRun computes accurate update counts with zero writes", func(t *testing.T) {
		store, aggStore, users := seedHistoricalFireteam()
		wf := NewMaintenanceWorkflow(store, aggStore, users, nil)

		res, err := wf.BackfillSessionSummaries(clog.NewContext(context.Background()), true)
		if err != nil {
			t.Fatalf("dryRun failed: %v", err)
		}
		if !res.DryRun || res.AggregatesScanned != 1 || res.AggregatesUpdated != 1 || res.SessionsScanned != 3 || res.SessionsUpdated != 3 {
			t.Fatalf("unexpected dryRun counts: %+v", res)
		}
		if aggStore.writes.Load() != 0 || aggStore.stampCalls.Load() != 0 || store.writes.Load() != 0 {
			t.Fatalf("expected 0 writes in dryRun mode")
		}
		if aggStore.byID["agg-shared"].SnapshotLinks["char-A"].UserID != "" {
			t.Fatal("dryRun must not mutate stored aggregate SnapshotLinks")
		}
	})

	t.Run("skips missing sessions and records aggregate write errors without aborting", func(t *testing.T) {
		store, aggStore, users := seedHistoricalFireteam()
		delete(store.docs, "ses-B")
		aggStore.stampErrByAgg = map[string]error{"agg-shared": errors.New("firestore unavailable")}

		wf := NewMaintenanceWorkflow(store, aggStore, users, nil)
		res, err := wf.BackfillSessionSummaries(clog.NewContext(context.Background()), false)
		if err != nil {
			t.Fatalf("expected backfill to continue past per-item errors, got %v", err)
		}
		if res.AggregatesFailed != 1 || res.AggregatesUpdated != 0 || res.SessionsScanned != 2 || res.SessionsUpdated != 2 || res.SessionsFailed != 0 {
			t.Fatalf("unexpected result: %+v", res)
		}
		if users.findByCharCalls.Load() != 1 {
			t.Fatalf("expected 1 batched FindByCharacterIDs call, got %d", users.findByCharCalls.Load())
		}
		if store.docs["ses-A"].Summary == nil || len(store.docs["ses-A"].Summary.Companions) != 1 {
			t.Fatalf("expected ses-A companion resolved from pre-resolved metadata, got %+v", store.docs["ses-A"].Summary)
		}
	})

	t.Run("does not re-query users in phase 2 when historical character is unresolvable", func(t *testing.T) {
		store, aggStore, users := seedHistoricalFireteam()
		shared := aggStore.byID["agg-shared"]
		shared.SnapshotLinks["char-deleted"] = domain.SnapshotLink{CharacterID: "char-deleted", SessionID: "ses-deleted"}
		shared.Performance["char-deleted"] = makeCompanionPerf(0, 17, 777001, "777001")
		aggStore.byID["agg-shared"] = shared

		wf := NewMaintenanceWorkflow(store, aggStore, users, nil)
		res, err := wf.BackfillSessionSummaries(clog.NewContext(context.Background()), false)
		if err != nil {
			t.Fatalf("BackfillSessionSummaries failed: %v", err)
		}
		if res.SessionsScanned != 3 || res.SessionsUpdated != 3 || users.findByCharCalls.Load() != 1 {
			t.Fatalf("unexpected result=%+v userCalls=%d", res, users.findByCharCalls.Load())
		}
	})

	t.Run("handles legacy session docs missing embedded id field", func(t *testing.T) {
		store, aggStore, users := seedHistoricalFireteam()
		sesA := store.docs["ses-A"]
		sesA.ID = ""
		store.docs["ses-A"] = sesA
		sesB := store.docs["ses-B"]
		sesB.ID = ""
		store.docs["ses-B"] = sesB

		wf := NewMaintenanceWorkflow(store, aggStore, users, nil)
		res, err := wf.BackfillSessionSummaries(clog.NewContext(context.Background()), false)
		if err != nil {
			t.Fatalf("BackfillSessionSummaries failed: %v", err)
		}
		if res.SessionsScanned != 3 || res.SessionsUpdated != 3 || res.SessionsFailed != 0 {
			t.Fatalf("unexpected result: %+v", res)
		}
		if store.docs["ses-A"].Summary == nil || len(store.docs["ses-A"].Summary.Companions) != 1 {
			t.Fatalf("expected ses-A summary persisted under ses-A, got %+v", store.docs["ses-A"].Summary)
		}
		if _, leakedEmpty := store.docs[""]; leakedEmpty {
			t.Fatal("expected no write to empty session ID")
		}
	})

	t.Run("fails fast when user lookup errors instead of persisting partial state", func(t *testing.T) {
		store, aggStore, users := seedHistoricalFireteam()
		users.findByCharErr = errors.New("firestore users unavailable")
		wf := NewMaintenanceWorkflow(store, aggStore, users, nil)

		if _, err := wf.BackfillSessionSummaries(clog.NewContext(context.Background()), false); err == nil {
			t.Fatal("expected error when FindByCharacterIDs fails")
		}
		if aggStore.writes.Load() != 0 || store.writes.Load() != 0 {
			t.Fatal("expected 0 writes on user lookup failure")
		}
	})
}

type concurrentSummaryStore struct {
	*fakeSessionStore
}

func (s *concurrentSummaryStore) UpdateSummaryIfUnchanged(ctx context.Context, id string, summary *domain.SessionSummary, revision, updatedAt time.Time) error {
	if id == "ses-solo-only" {
		if err := s.UpdateSummary(ctx, id, &domain.SessionSummary{TotalMatches: 2}, updatedAt); err != nil {
			return err
		}
	}
	return s.fakeSessionStore.UpdateSummaryIfUnchanged(ctx, id, summary, revision, updatedAt)
}

func TestMaintenanceWorkflow_CleanupEmptyCompleted(t *testing.T) {
	now := time.Now()
	recentComplete := now.Add(-5 * time.Minute)
	inWindowComplete := now.Add(-20 * time.Minute)
	historicalComplete := now.Add(-90 * time.Minute)

	t.Run("deletes only empty completed sessions inside bounded window and respects dryRun", func(t *testing.T) {
		store := newFakeSessionStore()
		store.docs["pending-empty"] = domain.Session{ID: "pending-empty", Status: domain.SessionStatusPending}
		store.docs["complete-empty-recent"] = domain.Session{ID: "complete-empty-recent", Status: domain.SessionStatusComplete, CompletedAt: &recentComplete}
		store.docs["complete-empty-in-window"] = domain.Session{ID: "complete-empty-in-window", Status: domain.SessionStatusComplete, CompletedAt: &inWindowComplete}
		store.docs["complete-empty-historical"] = domain.Session{ID: "complete-empty-historical", Status: domain.SessionStatusComplete, CompletedAt: &historicalComplete}
		store.docs["complete-empty-nil-ts"] = domain.Session{ID: "complete-empty-nil-ts", Status: domain.SessionStatusComplete}
		store.docs["complete-nonempty-in-window"] = domain.Session{ID: "complete-nonempty-in-window", Status: domain.SessionStatusComplete, CompletedAt: &inWindowComplete, AggregateIDs: []string{"agg-1"}}
		store.docs["complete-nonempty-historical"] = domain.Session{ID: "complete-nonempty-historical", Status: domain.SessionStatusComplete, CompletedAt: &historicalComplete, AggregateIDs: []string{"agg-2"}}

		wf := NewMaintenanceWorkflow(store, nil, nil, nil)

		cleanedDry, err := wf.CleanupEmptyCompleted(clog.NewContext(context.Background()), true)
		if err != nil {
			t.Fatalf("dryRun failed: %v", err)
		}
		if cleanedDry != 1 || store.lastCompletedWindowCount.Load() != 2 || store.writes.Load() != 0 {
			t.Fatalf("unexpected dryRun state: cleaned=%d window=%d writes=%d", cleanedDry, store.lastCompletedWindowCount.Load(), store.writes.Load())
		}

		cleaned, err := wf.CleanupEmptyCompleted(clog.NewContext(context.Background()), false)
		if err != nil {
			t.Fatalf("CleanupEmptyCompleted failed: %v", err)
		}
		if cleaned != 1 {
			t.Fatalf("expected 1 deleted session, got %d", cleaned)
		}
		if _, exists := store.docs["complete-empty-in-window"]; exists {
			t.Fatal("expected complete-empty-in-window deleted")
		}
		for _, kept := range []string{"complete-empty-recent", "complete-nonempty-in-window", "complete-nonempty-historical", "complete-empty-historical", "complete-empty-nil-ts", "pending-empty"} {
			if _, exists := store.docs[kept]; !exists {
				t.Fatalf("expected %s preserved", kept)
			}
		}
	})

	t.Run("symmetric service guard protects out-of-window rows even if store returns unfiltered rows", func(t *testing.T) {
		store := newFakeSessionStore()
		store.unfilteredCompletedWindow = true
		store.docs["empty-nil"] = domain.Session{ID: "empty-nil", Status: domain.SessionStatusComplete}
		store.docs["empty-too-new"] = domain.Session{ID: "empty-too-new", Status: domain.SessionStatusComplete, CompletedAt: &recentComplete}
		store.docs["empty-too-old"] = domain.Session{ID: "empty-too-old", Status: domain.SessionStatusComplete, CompletedAt: &historicalComplete}
		store.docs["empty-in-window"] = domain.Session{ID: "empty-in-window", Status: domain.SessionStatusComplete, CompletedAt: &inWindowComplete}

		wf := NewMaintenanceWorkflow(store, nil, nil, nil)

		cleaned, err := wf.CleanupEmptyCompleted(clog.NewContext(context.Background()), false)
		if err != nil {
			t.Fatalf("CleanupEmptyCompleted failed: %v", err)
		}
		if cleaned != 1 {
			t.Fatalf("expected 1 deleted session, got %d", cleaned)
		}
		if _, exists := store.docs["empty-in-window"]; exists {
			t.Fatal("expected empty-in-window deleted")
		}
		for _, kept := range []string{"empty-nil", "empty-too-new", "empty-too-old"} {
			if _, exists := store.docs[kept]; !exists {
				t.Fatalf("expected %s preserved by symmetric guard", kept)
			}
		}
	})
}
