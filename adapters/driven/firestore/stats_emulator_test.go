package firestore_test

import (
	"context"
	"fmt"
	firestoredriven "oneTrick/adapters/driven/firestore"
	"oneTrick/core/domain"
	"oneTrick/core/gamemode"
	"oneTrick/core/inventory"
	"oneTrick/core/stats"
	"oneTrick/ptr"
	"os"
	"slices"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
)

type emulatorMockManifestService struct {
	items              map[int64]domain.ItemManifest
	callCount          map[int64]int
	getItemCalls       int
	getItemsByIDsCalls int
	requestedBatches   [][]int64
}

func (m *emulatorMockManifestService) GetItemsByIDs(_ context.Context, ids []int64) (map[int64]domain.ItemManifest, error) {
	m.getItemsByIDsCalls++
	copied := make([]int64, len(ids))
	copy(copied, ids)
	m.requestedBatches = append(m.requestedBatches, copied)
	out := make(map[int64]domain.ItemManifest, len(ids))
	for _, id := range ids {
		if m.items != nil {
			if def, ok := m.items[id]; ok {
				out[id] = def
			}
		}
	}
	return out, nil
}

func makeEmulatorBaseLoadout(kinID string, enID string, subclassHash int64, powerID string, powerHash int64) domain.Loadout {
	return domain.Loadout{
		inventory.KineticKey: {
			InstanceID: kinID,
			ItemHash:   1001,
			Details: domain.ItemProperties{
				BaseInfo: domain.BaseItemInfo{InstanceID: kinID, TierType: 6},
			},
		},
		inventory.EnergyKey: {
			InstanceID: enID,
			ItemHash:   2002,
			Details: domain.ItemProperties{
				BaseInfo: domain.BaseItemInfo{InstanceID: enID, TierType: 5},
			},
		},
		inventory.SubClassKey: {
			InstanceID: "sub-inst",
			ItemHash:   subclassHash,
			Details: domain.ItemProperties{
				BaseInfo: domain.BaseItemInfo{Name: "Gunslinger"},
			},
		},
		inventory.PowerKey: {
			InstanceID: powerID,
			ItemHash:   powerHash,
			Details: domain.ItemProperties{
				BaseInfo: domain.BaseItemInfo{InstanceID: powerID, TierType: 5},
			},
		},
	}
}

func TestFirestoreEmulatorSimilarLoadoutsAndFilterSafety(t *testing.T) {
	if os.Getenv("FIRESTORE_EMULATOR_HOST") == "" {
		t.Skip("FIRESTORE_EMULATOR_HOST not set; skipping Firestore emulator integration test")
	}

	ctx := context.Background()
	db, err := firestore.NewClient(ctx, "gruntt-destiny-test")
	if err != nil {
		t.Fatalf("failed to create emulator firestore client: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	aggStore := firestoredriven.NewAggregateStore(db)
	snapStore := firestoredriven.NewSnapshotStore(db)

	runID := fmt.Sprintf("sim-%d", time.Now().UnixNano())
	userID := "user-" + runID
	charID := "char-" + runID
	now := time.Now().UTC().Truncate(time.Millisecond)
	helmetKey := inventory.HelmetArmorKey

	var snapDocIDs []string
	var aggDocIDs []string
	t.Cleanup(func() {
		for _, id := range snapDocIDs {
			_ = snapStore.DeleteSnapshotAndHistory(context.Background(), id)
		}
		for _, id := range aggDocIDs {
			_ = aggStore.Delete(context.Background(), id)
		}
	})

	seedSnap := func(id string, createdOffset time.Duration, kin, en string, sub int64, exoticHelmHash int64, tierInDoc int32, mergedInto *string) {
		lo := makeEmulatorBaseLoadout(kin, en, sub, "pow-"+id, 4001)
		if exoticHelmHash != 0 {
			lo[helmetKey] = domain.ItemSnapshot{
				InstanceID: "helm-" + id,
				ItemHash:   exoticHelmHash,
				Details: domain.ItemProperties{
					BaseInfo: domain.BaseItemInfo{TierType: tierInDoc},
				},
			}
		}
		s := domain.CharacterSnapshot{
			ID:           id,
			UserID:       userID,
			CharacterID:  charID,
			Name:         "Loadout " + id,
			Hash:         "hash-" + id,
			CreatedAt:    now.Add(createdOffset),
			UpdatedAt:    now.Add(createdOffset),
			Loadout:      lo,
			MergedIntoID: ptr.Deref(mergedInto),
		}
		if _, err := snapStore.Create(ctx, s); err != nil {
			t.Fatalf("failed seeding snapshot %s: %v", id, err)
		}
		snapDocIDs = append(snapDocIDs, id)
	}

	aggCounter := 0
	seedGames := func(snapID string, n int, mode string, killsPerGame, deathsPerGame float64) {
		for i := 0; i < n; i++ {
			aggCounter++
			aggID := fmt.Sprintf("%s-agg-%d", runID, aggCounter)
			agg := domain.Aggregate{
				ID:           aggID,
				ActivityID:   aggID,
				CharacterIDs: []string{charID},
				SnapshotIDs:  []string{snapID},
				ActivityDetails: domain.ActivityInfo{
					Activity:          string(mode),
					EstimatedGameMode: string(mode),
					InstanceID:        aggID,
				},
				SnapshotLinks: map[string]domain.SnapshotLink{
					charID: {
						CharacterID:      charID,
						SnapshotID:       snapID,
						ConfidenceLevel:  domain.ConfidenceHigh,
						ConfidenceSource: domain.ConfidenceSourceSystem,
						CreatedAt:        now,
					},
				},
				Performance: map[string]domain.Performance{
					charID: {
						PlayerStats: domain.PlayerStats{
							Kills:    domain.StatValuePair{Value: killsPerGame, Present: true},
							Deaths:   domain.StatValuePair{Value: deathsPerGame, Present: true},
							Assists:  domain.StatValuePair{Value: 2.0, Present: true},
							Standing: domain.StatValuePair{Value: 0.0, Present: true},
						},
					},
				},
			}
			if _, err := aggStore.Create(ctx, agg); err != nil {
				t.Fatalf("failed seeding aggregate %s: %v", aggID, err)
			}
			aggDocIDs = append(aggDocIDs, aggID)
		}
	}

	snapA := runID + "-A" // 20 games, legacy tierType=0 on Exotic Helm 888001
	snapB := runID + "-B" // 1 game, legacy tierType=0 on SAME Exotic Helm 888001 -> HIGH
	snapC := runID + "-C" // 2 games, legacy tierType=0 on DIFF Exotic Helm 888002 -> BASE
	snapD := runID + "-D" // 3 games, twin group 2
	snapE := runID + "-E" // 3 games, twin group 2 (3 + 3 = 6 combined games!)
	snapU := runID + "-U" // 8 games, unique weapons (no similar loadouts)
	snapZ := runID + "-Z" // 10 games, soft-archived into A!

	seedSnap(snapA, -1*time.Minute, "kin-grp1", "en-grp1", 3003, 888001, 0, nil)
	seedSnap(snapB, -2*time.Minute, "kin-grp1", "en-grp1", 3003, 888001, 0, nil)
	seedSnap(snapC, -3*time.Minute, "kin-grp1", "en-grp1", 3003, 888002, 0, nil)
	seedSnap(snapD, -4*time.Minute, "kin-grp2", "en-grp2", 3003, 888001, 6, nil)
	seedSnap(snapE, -5*time.Minute, "kin-grp2", "en-grp2", 3003, 888001, 6, nil)
	seedSnap(snapU, -6*time.Minute, "kin-uniq", "en-uniq", 3003, 888001, 6, nil)

	seedGames(snapA, 15, gamemode.QuickPlay, 20, 10)
	seedGames(snapA, 5, gamemode.Trials, 10, 5) // 20 total games across modes
	seedGames(snapB, 1, gamemode.QuickPlay, 12, 6)
	seedGames(snapC, 2, gamemode.Trials, 14, 7)
	seedGames(snapD, 3, gamemode.QuickPlay, 15, 10)
	seedGames(snapE, 3, gamemode.QuickPlay, 18, 9)
	seedGames(snapU, 8, gamemode.QuickPlay, 16, 8)
	// Seed snapZ's historical games before archiving it so Create does not auto-forward them to snapA.
	seedGames(snapZ, 10, gamemode.QuickPlay, 30, 5)
	seedSnap(snapZ, 0, "kin-grp1", "en-grp1", 3003, 888001, 6, new(snapA))

	manifestMock := &emulatorMockManifestService{
		items: map[int64]domain.ItemManifest{
			888001: {Hash: 888001, TierType: 6, TierTypeName: "Exotic"},
			888002: {Hash: 888002, TierType: 6, TierTypeName: "Exotic"},
		},
		callCount: make(map[int64]int),
	}

	statsSvc := stats.NewService(firestoredriven.NewStatsStore(db), aggStore, snapStore, nil, manifestMock)

	// 1. Critical Regression Test: minimumGames = 5
	// Loadout B (1 game) and C (2 games) are filtered out by minimumGames=5, yet Loadout A MUST still report similarCounts[A] == 2!
	itemsResult, err := statsSvc.GetSnapshotsWithMetrics(ctx, stats.SnapshotsWithMetricsParams{
		UserID: userID, CharacterID: charID, MinimumGames: 5, SortBy: "matches_played", IncludeStats: true, Count: 10,
	})
	items := itemsResult.Items
	counts := itemsResult.Counts
	simCounts := itemsResult.SimilarCounts
	if err != nil {
		t.Fatalf("GetSnapshotsWithMetrics(minGames=5) failed: %v", err)
	}
	if len(items) != 2 || items[0].ID != snapA || items[1].ID != snapU {
		t.Fatalf("expected [snapA, snapU] under minGames=5, got %+v", items)
	}
	if counts == nil || counts[snapA] != 20 {
		t.Fatalf("expected counts[snapA]=20, got %+v", counts)
	}
	if simCounts == nil || simCounts[snapA] != 2 {
		t.Fatalf("expected filter-safe similarCounts[snapA]=2 despite B & C having <5 games, got %+v", simCounts)
	}
	if _, exists := simCounts[snapU]; exists {
		t.Fatalf("expected snapU omitted from similarCounts, got %+v", simCounts)
	}

	// 2. gameMode = trials filters out peers with 0 Trials matches (snapB, snapD, snapE, snapU)
	//    while preserving pre-filter similarCounts == 2 for surviving snapA and snapC.
	trialsMode := gamemode.Trials
	trialsItemsResult, err := statsSvc.GetSnapshotsWithMetrics(ctx, stats.SnapshotsWithMetricsParams{
		UserID: userID, CharacterID: charID, GameMode: trialsMode, SortBy: "created_at", IncludeStats: true, Count: 10,
	})
	trialsItems := trialsItemsResult.Items
	trialsCountsMap := trialsItemsResult.Counts
	trialsSimilarCounts := trialsItemsResult.SimilarCounts
	if err != nil {
		t.Fatalf("GetSnapshotsWithMetrics(gameMode=trials) failed: %v", err)
	}
	gotTrialsIDs := make([]string, 0, len(trialsItems))
	for _, it := range trialsItems {
		gotTrialsIDs = append(gotTrialsIDs, it.ID)
	}
	if !slices.Equal(gotTrialsIDs, []string{snapA, snapC}) {
		t.Fatalf("expected [snapA, snapC] under gameMode=trials, got %v", gotTrialsIDs)
	}
	if trialsCountsMap == nil || trialsCountsMap[snapA] != 5 || trialsCountsMap[snapC] != 2 {
		t.Fatalf("expected Trials counts {A:5, C:2}, got %+v", trialsCountsMap)
	}
	if trialsSimilarCounts == nil || trialsSimilarCounts[snapA] != 2 || trialsSimilarCounts[snapC] != 2 {
		t.Fatalf("expected pre-filter similarCounts {A:2, C:2}, got %+v", trialsSimilarCounts)
	}

	// 3. Fast-path (minimumGames=0, sortBy="created_at", includeStats=false) still computes similarCounts and excludes archived Z!
	fastItemsResult, err := statsSvc.GetSnapshotsWithMetrics(ctx, stats.SnapshotsWithMetricsParams{
		UserID: userID, CharacterID: charID, SortBy: "created_at", Count: 10,
	})
	fastItems := fastItemsResult.Items
	fastSimCounts := fastItemsResult.SimilarCounts
	if err != nil {
		t.Fatalf("fast-path GetSnapshotsWithMetrics failed: %v", err)
	}
	if len(fastItems) != 6 || fastSimCounts[snapA] != 2 || fastSimCounts[snapD] != 1 || fastSimCounts[snapE] != 1 {
		t.Fatalf("unexpected fast-path response: len=%d simCounts=%+v", len(fastItems), fastSimCounts)
	}

	// 4. GetSimilarSnapshots(snapA):
	//    - Never hides 1-game/2-game candidates
	//    - Ranks B (high, 1 game) ahead of C (base, 2 games) via batched GetItemsByIDs fallback for tierType==0!
	//    - Excludes archived Z
	//    - Returns all-mode global match counts (A=20 across Quickplay+Trials, B=1, C=2)
	manifestMock.getItemsByIDsCalls = 0
	manifestMock.requestedBatches = nil
	target, simItems, simStats, simAllCounts, err := statsSvc.GetSimilarSnapshots(ctx, stats.SimilarSnapshotsParams{
		SnapshotID:   snapA,
		IncludeStats: true,
		Tier:         stats.SimilarTierAll,
	})
	if err != nil {
		t.Fatalf("GetSimilarSnapshots(snapA) failed: %v", err)
	}
	if target.ID != snapA || len(simItems) != 2 {
		t.Fatalf("expected 2 similar items [B, C] for snapA, got %d: %+v", len(simItems), simItems)
	}
	if simItems[0].Snapshot.ID != snapB || simItems[0].Tier != stats.SimilarityHigh {
		t.Fatalf("expected first candidate to be snapB (high tier), got %+v", simItems[0])
	}
	if simItems[1].Snapshot.ID != snapC || simItems[1].Tier != stats.SimilarityBase {
		t.Fatalf("expected second candidate to be snapC (base tier), got %+v", simItems[1])
	}
	if simAllCounts[snapA] != 20 || simAllCounts[snapB] != 1 || simAllCounts[snapC] != 2 {
		t.Fatalf("expected global counts {A:20, B:1, C:2}, got %+v", simAllCounts)
	}
	if simStats == nil || simStats[snapA].KD.Value != 2.0 {
		t.Fatalf("expected target KD 2.0 in GetSimilarSnapshots stats, got %+v", simStats)
	}
	if manifestMock.getItemCalls != 0 {
		t.Fatalf("expected 0 per-item GetItem calls, got %d", manifestMock.getItemCalls)
	}
	if manifestMock.getItemsByIDsCalls != 1 || !slices.Equal(manifestMock.requestedBatches[0], []int64{888001, 888002}) {
		t.Fatalf("expected 1 batched GetItemsByIDs call for [888001, 888002], got calls=%d batches=%v", manifestMock.getItemsByIDsCalls, manifestMock.requestedBatches)
	}

	// 4b. GetSimilarSnapshots with tier=high and includeStats=false omits stats/counts and returns only snapB.
	_, highOnlyItems, nilStats, nilCounts, err := statsSvc.GetSimilarSnapshots(ctx, stats.SimilarSnapshotsParams{
		SnapshotID:   snapA,
		IncludeStats: false,
		Tier:         stats.SimilarTierHigh,
	})
	if err != nil {
		t.Fatalf("GetSimilarSnapshots(tier=high, includeStats=false) failed: %v", err)
	}
	if nilStats != nil || nilCounts != nil {
		t.Fatalf("expected nil stats/counts when includeStats=false, got stats=%v counts=%v", nilStats, nilCounts)
	}
	if len(highOnlyItems) != 1 || highOnlyItems[0].Snapshot.ID != snapB {
		t.Fatalf("expected only [snapB] for tier=high, got %+v", highOnlyItems)
	}

	// 4c. GetSimilarSnapshots with gameMode=trials filters stats/counts to Trials matches only (A=5, B=0, C=2).
	_, _, trialsStats, trialsCounts, err := statsSvc.GetSimilarSnapshots(ctx, stats.SimilarSnapshotsParams{
		SnapshotID:   snapA,
		IncludeStats: true,
		GameMode:     gamemode.Trials,
	})
	if err != nil {
		t.Fatalf("GetSimilarSnapshots(gameMode=trials) failed: %v", err)
	}
	if trialsStats == nil || trialsCounts == nil || trialsCounts[snapA] != 5 || trialsCounts[snapB] != 0 || trialsCounts[snapC] != 2 {
		t.Fatalf("expected Trials counts {A:5, B:0, C:2}, got %+v", trialsCounts)
	}

	// 5. GetFeaturedLoadouts excludes soft-archived snapshot Z even though Z has 10 games and newest createdAt!
	featured, err := statsSvc.GetFeaturedLoadouts(ctx, 5, "")
	if err != nil {
		t.Fatalf("GetFeaturedLoadouts failed: %v", err)
	}
	for _, f := range featured {
		if f.Snapshot.ID == snapZ {
			t.Fatalf("expected soft-archived snapshot %s excluded from GetFeaturedLoadouts, but it was returned!", snapZ)
		}
	}
}
