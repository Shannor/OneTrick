package stats

import (
	"context"
	"errors"
	"fmt"
	"oneTrick/core/domain"
	"oneTrick/core/gamemode"
	"oneTrick/core/inventory"
	"oneTrick/set"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

func TestSnapshotMetricsSorting(t *testing.T) {
	now := time.Now()
	snaps := []domain.CharacterSnapshot{
		{
			ID:        "snap-1",
			CreatedAt: now.Add(-1 * time.Hour),
		},
		{
			ID:        "snap-2",
			CreatedAt: now,
		},
	}

	counts := map[string]int{
		"snap-1": 10,
		"snap-2": 5,
	}

	// Test sort by matches_played desc
	slices.SortFunc(snaps, func(a, b domain.CharacterSnapshot) int {
		ca, cb := counts[a.ID], counts[b.ID]
		return cb - ca
	})

	if snaps[0].ID != "snap-1" {
		t.Errorf("expected snap-1 first by matches played, got %s", snaps[0].ID)
	}

	// Test sort by created_at desc
	slices.SortFunc(snaps, func(a, b domain.CharacterSnapshot) int {
		return b.CreatedAt.Compare(a.CreatedAt)
	})

	if snaps[0].ID != "snap-2" {
		t.Errorf("expected snap-2 first by created_at, got %s", snaps[0].ID)
	}
}

func TestBuildPlayerStats(t *testing.T) {
	stats := buildPlayerStats(aggStatSummary{Kills: 25, Deaths: 10}, 1)
	if stats.Kills != (domain.StatValuePair{Value: 25, DisplayValue: "25", Present: true}) ||
		stats.KD != (domain.StatValuePair{Value: 2.5, DisplayValue: "2.50", Present: true}) {
		t.Errorf("stats value mismatch: %+v", stats)
	}
}

func TestFilterSnapshotsByGameModeAndMinGames(t *testing.T) {
	allSnapshots := []domain.CharacterSnapshot{
		{ID: "snap-zero"},
		{ID: "snap-three"},
		{ID: "snap-six"},
	}
	counts := map[string]int{
		"snap-zero":  0,
		"snap-three": 3,
		"snap-six":   6,
	}

	t.Run("gameMode set with minimumGames=0 excludes snapshots with 0 games", func(t *testing.T) {
		filtered := filterSnapshotsByGameModeAndMinGames(allSnapshots, counts, gamemode.Competitive, 0)
		if len(filtered) != 2 || filtered[0].ID != "snap-three" || filtered[1].ID != "snap-six" {
			t.Errorf("expected [snap-three, snap-six], got %+v", filtered)
		}
	})

	t.Run("gameMode set with minimumGames=5 excludes snapshots with <5 games", func(t *testing.T) {
		filtered := filterSnapshotsByGameModeAndMinGames(allSnapshots, counts, gamemode.Competitive, 5)
		if len(filtered) != 1 || filtered[0].ID != "snap-six" {
			t.Errorf("expected [snap-six], got %+v", filtered)
		}
	})

	t.Run("gameMode nil with minimumGames=0 includes snapshots with 0 games", func(t *testing.T) {
		filtered := filterSnapshotsByGameModeAndMinGames(allSnapshots, counts, "", 0)
		if len(filtered) != 3 {
			t.Errorf("expected all 3 snapshots, got %+v", filtered)
		}
	})

	t.Run("gameMode allGameModes with minimumGames=0 includes snapshots with 0 games", func(t *testing.T) {
		filtered := filterSnapshotsByGameModeAndMinGames(allSnapshots, counts, gamemode.All, 0)
		if len(filtered) != 3 {
			t.Errorf("expected all 3 snapshots, got %+v", filtered)
		}
	})

	t.Run("archived snapshots are always excluded", func(t *testing.T) {
		withArchived := append(slices.Clone(allSnapshots), domain.CharacterSnapshot{
			ID:           "snap-archived",
			MergedIntoID: "snap-six",
		})
		countsWithArchived := map[string]int{
			"snap-zero":     0,
			"snap-three":    3,
			"snap-six":      6,
			"snap-archived": 20,
		}
		filtered := filterSnapshotsByGameModeAndMinGames(withArchived, countsWithArchived, "", 0)
		if len(filtered) != 3 {
			t.Errorf("expected archived snapshot excluded, got %+v", filtered)
		}
	})
}

type mockManifestService struct {
	items              map[int64]domain.ItemManifest
	callCount          map[int64]int
	getItemCalls       int
	getItemsByIDsCalls int
	requestedBatches   [][]int64
	getItemsByIDsErr   error
}

func (m *mockManifestService) GetItemsByIDs(_ context.Context, ids []int64) (map[int64]domain.ItemManifest, error) {
	m.getItemsByIDsCalls++
	copied := make([]int64, len(ids))
	copy(copied, ids)
	m.requestedBatches = append(m.requestedBatches, copied)
	if m.getItemsByIDsErr != nil {
		return nil, m.getItemsByIDsErr
	}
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

func makeBaseTestLoadout(kinID string, enID string, subclassHash int64, powerID string, powerHash int64) domain.Loadout {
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

func TestCompareSimilarLoadoutTiersAndDiffs(t *testing.T) {
	helmetKey := inventory.HelmetArmorKey
	chestKey := inventory.ChestArmorKey
	classKey := inventory.ClassArmorKey

	t.Run("matching Exotic Helmet marks high similarity and ignores Legendary armor swaps", func(t *testing.T) {
		targetLoadout := makeBaseTestLoadout("kin-1", "en-1", 3003, "pow-1", 4001)
		targetLoadout[helmetKey] = domain.ItemSnapshot{
			InstanceID: "helm-inst-a",
			ItemHash:   999111, // St0mp-EE5 / Knucklehead
			Details: domain.ItemProperties{
				BaseInfo: domain.BaseItemInfo{TierType: 6, TierTypeName: "Exotic"},
			},
		}
		targetLoadout[chestKey] = domain.ItemSnapshot{
			InstanceID: "chest-leg-a",
			ItemHash:   555001,
			Details: domain.ItemProperties{
				BaseInfo: domain.BaseItemInfo{TierType: 5, TierTypeName: "Legendary"},
			},
		}

		candLoadout := makeBaseTestLoadout("kin-1", "en-1", 3003, "pow-2", 4002)
		candLoadout[helmetKey] = domain.ItemSnapshot{
			InstanceID: "helm-inst-b", // Different copy of the same standard Exotic armor still matches by ItemHash!
			ItemHash:   999111,
			Details: domain.ItemProperties{
				BaseInfo: domain.BaseItemInfo{TierType: 6, TierTypeName: "Exotic"},
			},
		}
		candLoadout[chestKey] = domain.ItemSnapshot{
			InstanceID: "chest-leg-b", // Swapped Legendary chest piece ignored!
			ItemHash:   555999,
			Details: domain.ItemProperties{
				BaseInfo: domain.BaseItemInfo{TierType: 5, TierTypeName: "Legendary"},
			},
		}

		target := &domain.CharacterSnapshot{
			ID:      "target",
			Loadout: targetLoadout,
			Stats: map[string]domain.ClassStat{
				"1943323491": {Name: "Recovery", Value: 90},
				"392767087":  {Name: "Resilience", Value: 70},
				"2996146975": {Name: "Mobility", Value: 100},
				"1935470627": {Name: "Power", Value: 2000},
			},
		}
		cand := &domain.CharacterSnapshot{
			ID:      "cand",
			Loadout: candLoadout,
			Stats: map[string]domain.ClassStat{
				"1943323491": {Name: "Recovery", Value: 100},
				"392767087":  {Name: "Resilience", Value: 60},
				"2996146975": {Name: "Mobility", Value: 100},
				"1935470627": {Name: "Power", Value: 2010}, // Power level infusion delta must be ignored!
			},
		}

		res := CompareSimilarLoadout(target, cand, nil)
		if res.Tier != SimilarityHigh || !res.ExoticArmorMatch {
			t.Fatalf("expected high tier & exoticArmorMatch=true, got %+v", res)
		}
		if res.PowerWeaponMatch {
			t.Fatalf("expected powerWeaponMatch=false when Heavy swapped, got true")
		}
		if res.StatDiffs == nil {
			t.Fatal("expected non-nil statDiffs")
		}
		diffs := res.StatDiffs
		if len(diffs) != 2 || diffs["Recovery"] != 10 || diffs["Resilience"] != -10 {
			t.Fatalf("expected {Recovery: 10, Resilience: -10} (omitting 0-delta Mobility and Power level), got %+v", diffs)
		}
	})

	t.Run("swapped Exotic armor marks base similarity", func(t *testing.T) {
		targetLoadout := makeBaseTestLoadout("kin-1", "en-1", 3003, "pow-1", 4001)
		targetLoadout[helmetKey] = domain.ItemSnapshot{
			InstanceID: "helm-1",
			ItemHash:   999111,
			Details: domain.ItemProperties{
				BaseInfo: domain.BaseItemInfo{TierType: 6},
			},
		}
		candLoadout := makeBaseTestLoadout("kin-1", "en-1", 3003, "pow-1", 4001)
		candLoadout[helmetKey] = domain.ItemSnapshot{
			InstanceID: "helm-2",
			ItemHash:   999222,
			Details: domain.ItemProperties{
				BaseInfo: domain.BaseItemInfo{TierType: 6},
			},
		}

		res := CompareSimilarLoadout(&domain.CharacterSnapshot{Loadout: targetLoadout}, &domain.CharacterSnapshot{Loadout: candLoadout}, nil)
		if res.Tier != SimilarityBase || res.ExoticArmorMatch {
			t.Fatalf("expected base tier & exoticArmorMatch=false, got %+v", res)
		}
		if !res.PowerWeaponMatch {
			t.Fatalf("expected powerWeaponMatch=true, got false")
		}
		if res.StatDiffs != nil {
			t.Fatalf("expected nil statDiffs when identical, got %+v", res.StatDiffs)
		}
	})

	t.Run("neither loadout equipping Exotic armor marks high similarity", func(t *testing.T) {
		targetLoadout := makeBaseTestLoadout("kin-1", "en-1", 3003, "pow-1", 4001)
		candLoadout := makeBaseTestLoadout("kin-1", "en-1", 3003, "pow-1", 4001)

		res := CompareSimilarLoadout(&domain.CharacterSnapshot{Loadout: targetLoadout}, &domain.CharacterSnapshot{Loadout: candLoadout}, nil)
		if res.Tier != SimilarityHigh || !res.ExoticArmorMatch {
			t.Fatalf("expected high tier when neither loadout has Exotic armor, got %+v", res)
		}
	})

	t.Run("Prismatic Exotic Class Items compare real InstanceID (including server-tick format) and perk fallback", func(t *testing.T) {
		const relativismHash int64 = 2809120022

		targetLoadout := makeBaseTestLoadout("kin-1", "en-1", 3003, "pow-1", 4001)
		// server-tick style: top-level InstanceID == itemHash string, real ID on BaseInfo.InstanceId
		targetLoadout[classKey] = domain.ItemSnapshot{
			InstanceID: strconv.FormatInt(relativismHash, 10),
			ItemHash:   relativismHash,
			Details: domain.ItemProperties{
				BaseInfo: domain.BaseItemInfo{InstanceID: "6917530110359965980", TierType: 6},
				Perks:    []domain.Perk{{Hash: 101}, {Hash: 202}},
			},
		}

		diffRollLoadout := makeBaseTestLoadout("kin-1", "en-1", 3003, "pow-1", 4001)
		diffRollLoadout[classKey] = domain.ItemSnapshot{
			InstanceID: strconv.FormatInt(relativismHash, 10),
			ItemHash:   relativismHash,
			Details: domain.ItemProperties{
				BaseInfo: domain.BaseItemInfo{InstanceID: "6917530999999999999", TierType: 6},
				Perks:    []domain.Perk{{Hash: 101}, {Hash: 303}},
			},
		}

		sameRollBackendLoadout := makeBaseTestLoadout("kin-1", "en-1", 3003, "pow-1", 4001)
		sameRollBackendLoadout[classKey] = domain.ItemSnapshot{
			InstanceID: "6917530110359965980",
			ItemHash:   relativismHash,
			Details: domain.ItemProperties{
				BaseInfo: domain.BaseItemInfo{InstanceID: "6917530110359965980", TierType: 6},
				Perks:    []domain.Perk{{Hash: 202}, {Hash: 101}},
			},
		}

		resDiff := CompareSimilarLoadout(&domain.CharacterSnapshot{Loadout: targetLoadout}, &domain.CharacterSnapshot{Loadout: diffRollLoadout}, nil)
		if resDiff.Tier != SimilarityBase || resDiff.ExoticArmorMatch {
			t.Fatalf("expected different Relativism rolls to be base similarity, got %+v", resDiff)
		}

		resSame := CompareSimilarLoadout(&domain.CharacterSnapshot{Loadout: targetLoadout}, &domain.CharacterSnapshot{Loadout: sameRollBackendLoadout}, nil)
		if resSame.Tier != SimilarityHigh || !resSame.ExoticArmorMatch {
			t.Fatalf("expected identical Relativism roll across server-tick/backend to be high similarity, got %+v", resSame)
		}

		// Fallback to sorted perk hashes when InstanceID is missing
		noInstA := makeBaseTestLoadout("kin-1", "en-1", 3003, "pow-1", 4001)
		noInstA[classKey] = domain.ItemSnapshot{
			ItemHash: relativismHash,
			Details: domain.ItemProperties{
				BaseInfo: domain.BaseItemInfo{TierType: 6},
				Perks:    []domain.Perk{{Hash: 202}, {Hash: 101}},
			},
		}
		noInstB := makeBaseTestLoadout("kin-1", "en-1", 3003, "pow-1", 4001)
		noInstB[classKey] = domain.ItemSnapshot{
			ItemHash: relativismHash,
			Details: domain.ItemProperties{
				BaseInfo: domain.BaseItemInfo{TierType: 6},
				Perks:    []domain.Perk{{Hash: 101}, {Hash: 999}},
			},
		}
		if r := CompareSimilarLoadout(&domain.CharacterSnapshot{Loadout: noInstA}, &domain.CharacterSnapshot{Loadout: noInstB}, nil); r.Tier != SimilarityBase {
			t.Fatalf("expected perk-hash fallback to mark differing rolls as base, got %+v", r)
		}
	})

	t.Run("legacy tierType == 0 falls back to tierLookup", func(t *testing.T) {
		targetLoadout := makeBaseTestLoadout("kin-1", "en-1", 3003, "pow-1", 4001)
		targetLoadout[helmetKey] = domain.ItemSnapshot{
			InstanceID: "legacy-helm-1",
			ItemHash:   777001, // TierType omitted (0)
		}
		candLoadout := makeBaseTestLoadout("kin-1", "en-1", 3003, "pow-1", 4001)
		candLoadout[helmetKey] = domain.ItemSnapshot{
			InstanceID: "legacy-helm-2",
			ItemHash:   777002, // Different Exotic helmet, TierType omitted (0)
		}

		lookup := func(hash int64) int32 {
			if hash == 777001 || hash == 777002 {
				return 6
			}
			return 5
		}

		res := CompareSimilarLoadout(&domain.CharacterSnapshot{Loadout: targetLoadout}, &domain.CharacterSnapshot{Loadout: candLoadout}, lookup)
		if res.Tier != SimilarityBase || res.ExoticArmorMatch {
			t.Fatalf("expected legacy tierType==0 Exotic mismatch to resolve to base via tierLookup, got %+v", res)
		}
	})

	t.Run("legacy Exotic hash stored only in Details.BaseInfo.ItemHash matches as high similarity", func(t *testing.T) {
		targetLoadout := makeBaseTestLoadout("kin-1", "en-1", 3003, "pow-1", 4001)
		targetLoadout[helmetKey] = domain.ItemSnapshot{
			Details: domain.ItemProperties{
				BaseInfo: domain.BaseItemInfo{ItemHash: 777001},
			},
		}
		candLoadout := makeBaseTestLoadout("kin-1", "en-1", 3003, "pow-1", 4001)
		candLoadout[helmetKey] = domain.ItemSnapshot{
			Details: domain.ItemProperties{
				BaseInfo: domain.BaseItemInfo{ItemHash: 777001},
			},
		}

		lookup := func(hash int64) int32 {
			if hash == 777001 {
				return domain.ExoticTierType
			}
			return domain.LegendaryTierType
		}

		res := CompareSimilarLoadout(&domain.CharacterSnapshot{Loadout: targetLoadout}, &domain.CharacterSnapshot{Loadout: candLoadout}, lookup)
		if res.Tier != SimilarityHigh || !res.ExoticArmorMatch {
			t.Fatalf("expected matching legacy BaseInfo.ItemHash Exotic armor to resolve to high similarity, got %+v", res)
		}

		// Also verify Prismatic Exotic Class Item with hash stored only in Details.BaseInfo.ItemHash.
		const relativismHash int64 = 2809120022
		classTarget := makeBaseTestLoadout("kin-1", "en-1", 3003, "pow-1", 4001)
		classTarget[classKey] = domain.ItemSnapshot{
			Details: domain.ItemProperties{
				BaseInfo: domain.BaseItemInfo{ItemHash: relativismHash, TierType: domain.ExoticTierType},
				Perks:    []domain.Perk{{Hash: 101}, {Hash: 202}},
			},
		}
		classCand := makeBaseTestLoadout("kin-1", "en-1", 3003, "pow-1", 4001)
		classCand[classKey] = domain.ItemSnapshot{
			Details: domain.ItemProperties{
				BaseInfo: domain.BaseItemInfo{ItemHash: relativismHash, TierType: domain.ExoticTierType},
				Perks:    []domain.Perk{{Hash: 202}, {Hash: 101}},
			},
		}

		classRes := CompareSimilarLoadout(&domain.CharacterSnapshot{Loadout: classTarget}, &domain.CharacterSnapshot{Loadout: classCand}, nil)
		if classRes.Tier != SimilarityHigh || !classRes.ExoticArmorMatch {
			t.Fatalf("expected matching legacy BaseInfo.ItemHash Exotic class item to resolve to high similarity, got %+v", classRes)
		}
	})
}

func TestCompareSimilarLoadoutArmorSetBonuses(t *testing.T) {
	helmetKey := inventory.HelmetArmorKey
	makeSnap := func(exoticHelmHash int64, bonuses []domain.ArmorSetBonus) *domain.CharacterSnapshot {
		lo := makeBaseTestLoadout("kin-1", "en-1", 3003, "pow-1", 4001)
		if exoticHelmHash != 0 {
			lo[helmetKey] = domain.ItemSnapshot{
				InstanceID: "helm",
				ItemHash:   exoticHelmHash,
				Details: domain.ItemProperties{
					BaseInfo: domain.BaseItemInfo{TierType: 6},
				},
			}
		}
		return &domain.CharacterSnapshot{
			Loadout:         lo,
			ArmorSetBonuses: bonuses,
		}
	}

	setA2pc := domain.ArmorSetBonus{
		SetHash:     1000,
		SetName:     "Set A",
		ActiveCount: 2,
		ActivePerks: []domain.ArmorSetBonusPerk{{RequiredSetCount: 2, Hash: 1002, Name: "A 2pc"}},
	}
	setA3pc := domain.ArmorSetBonus{
		SetHash:     1000,
		SetName:     "Set A",
		ActiveCount: 3,
		ActivePerks: []domain.ArmorSetBonusPerk{{RequiredSetCount: 2, Hash: 1002, Name: "A 2pc"}},
	}
	setA4pc := domain.ArmorSetBonus{
		SetHash:     1000,
		SetName:     "Set A",
		ActiveCount: 4,
		ActivePerks: []domain.ArmorSetBonusPerk{
			{RequiredSetCount: 2, Hash: 1002, Name: "A 2pc"},
			{RequiredSetCount: 4, Hash: 1004, Name: "A 4pc"},
		},
	}
	setA5pc := domain.ArmorSetBonus{
		SetHash:     1000,
		SetName:     "Set A",
		ActiveCount: 5,
		ActivePerks: []domain.ArmorSetBonusPerk{
			{RequiredSetCount: 2, Hash: 1002, Name: "A 2pc"},
			{RequiredSetCount: 4, Hash: 1004, Name: "A 4pc"},
		},
	}
	setB2pc := domain.ArmorSetBonus{
		SetHash:     2000,
		SetName:     "Set B",
		ActiveCount: 2,
		ActivePerks: []domain.ArmorSetBonusPerk{{RequiredSetCount: 2, Hash: 2002, Name: "B 2pc"}},
	}
	setB3pc := domain.ArmorSetBonus{
		SetHash:     2000,
		SetName:     "Set B",
		ActiveCount: 3,
		ActivePerks: []domain.ArmorSetBonusPerk{{RequiredSetCount: 2, Hash: 2002, Name: "B 2pc"}},
	}
	setC2pc := domain.ArmorSetBonus{
		SetHash:     3000,
		SetName:     "Set C",
		ActiveCount: 2,
		ActivePerks: []domain.ArmorSetBonusPerk{{RequiredSetCount: 2, Hash: 3002, Name: "C 2pc"}},
	}

	tests := []struct {
		name      string
		target    *domain.CharacterSnapshot
		candidate *domain.CharacterSnapshot
		wantMatch bool
		wantTier  SimilarityTier
	}{
		{
			name:      "none vs none matches",
			target:    makeSnap(555, nil),
			candidate: makeSnap(555, nil),
			wantMatch: true,
			wantTier:  SimilarityHigh,
		},
		{
			name:      "none vs empty slice matches",
			target:    makeSnap(555, nil),
			candidate: makeSnap(555, []domain.ArmorSetBonus{}),
			wantMatch: true,
			wantTier:  SimilarityHigh,
		},
		{
			name:      "2pc vs 3pc same set matches",
			target:    makeSnap(555, []domain.ArmorSetBonus{setA2pc}),
			candidate: makeSnap(555, []domain.ArmorSetBonus{setA3pc}),
			wantMatch: true,
			wantTier:  SimilarityHigh,
		},
		{
			name:      "4pc vs 5pc same set matches",
			target:    makeSnap(555, []domain.ArmorSetBonus{setA4pc}),
			candidate: makeSnap(555, []domain.ArmorSetBonus{setA5pc}),
			wantMatch: true,
			wantTier:  SimilarityHigh,
		},
		{
			name:      "2pc vs 4pc same set differs without altering SimilarityTier",
			target:    makeSnap(555, []domain.ArmorSetBonus{setA2pc}),
			candidate: makeSnap(555, []domain.ArmorSetBonus{setA4pc}),
			wantMatch: false,
			wantTier:  SimilarityHigh,
		},
		{
			name:      "dual 2pc Set A + 2pc Set B matches 3pc Set B + 2pc Set A regardless of slice order",
			target:    makeSnap(555, []domain.ArmorSetBonus{setA2pc, setB2pc}),
			candidate: makeSnap(555, []domain.ArmorSetBonus{setB3pc, setA2pc}),
			wantMatch: true,
			wantTier:  SimilarityHigh,
		},
		{
			name:      "dual 2pc Set A + 2pc Set B differs from single 2pc Set A",
			target:    makeSnap(555, []domain.ArmorSetBonus{setA2pc, setB2pc}),
			candidate: makeSnap(555, []domain.ArmorSetBonus{setA2pc}),
			wantMatch: false,
			wantTier:  SimilarityHigh,
		},
		{
			name:      "dual 2pc Set A + 2pc Set B differs from 2pc Set A + 2pc Set C",
			target:    makeSnap(555, []domain.ArmorSetBonus{setA2pc, setB2pc}),
			candidate: makeSnap(555, []domain.ArmorSetBonus{setA2pc, setC2pc}),
			wantMatch: false,
			wantTier:  SimilarityHigh,
		},
		{
			name:      "dual 2pc Set A + 2pc Set B differs from 4pc Set A",
			target:    makeSnap(555, []domain.ArmorSetBonus{setA2pc, setB2pc}),
			candidate: makeSnap(555, []domain.ArmorSetBonus{setA4pc}),
			wantMatch: false,
			wantTier:  SimilarityHigh,
		},
		{
			name:      "matching set bonuses do not upgrade base tier when Exotic armor differs",
			target:    makeSnap(555, []domain.ArmorSetBonus{setA2pc, setB2pc}),
			candidate: makeSnap(666, []domain.ArmorSetBonus{setA2pc, setB2pc}),
			wantMatch: true,
			wantTier:  SimilarityBase,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := CompareSimilarLoadout(tt.target, tt.candidate, nil)
			if got.ArmorSetBonusMatch != tt.wantMatch {
				t.Fatalf("ArmorSetBonusMatch = %v, want %v", got.ArmorSetBonusMatch, tt.wantMatch)
			}
			if got.Tier != tt.wantTier {
				t.Fatalf("Tier = %q, want %q", got.Tier, tt.wantTier)
			}
		})
	}
}

func TestComputeSimilarCountsSkipsArchivedAndIncomplete(t *testing.T) {
	snaps := []domain.CharacterSnapshot{
		{ID: "a", Loadout: makeBaseTestLoadout("kin-1", "en-1", 3003, "pow-1", 4001)},
		{ID: "b", Loadout: makeBaseTestLoadout("kin-1", "en-1", 3003, "pow-2", 4002)},
		{ID: "archived", MergedIntoID: "a", Loadout: makeBaseTestLoadout("kin-1", "en-1", 3003, "pow-3", 4003)},
		{ID: "empty-kin", Loadout: makeBaseTestLoadout("", "en-1", 3003, "pow-1", 4001)},
		{ID: "empty-kin-2", Loadout: makeBaseTestLoadout("", "en-1", 3003, "pow-1", 4001)},
	}

	simCounts := ComputeDomainSimilarCounts(snaps)
	if simCounts["a"] != 1 || simCounts["b"] != 1 {
		t.Fatalf("expected simCounts[a]=1 and simCounts[b]=1 (excluding archived), got %+v", simCounts)
	}
	if _, ok := simCounts["archived"]; ok {
		t.Fatalf("expected archived snapshot excluded from similarCounts, got %+v", simCounts)
	}
	if _, ok := simCounts["empty-kin"]; ok {
		t.Fatalf("expected incomplete empty-instanceId loadouts not to match ''=='', got %+v", simCounts)
	}
}

type fakeStatsStore struct {
	comparisonMatches []ComparisonMatch
	matches           []CharacterMatchStat
	err               error
	fn                func(ctx context.Context, characterID string, gameMode string) ([]CharacterMatchStat, error)
	calls             atomic.Int32
	capturedCharID    string
	capturedGameMode  string
}

var _ Store = (*fakeStatsStore)(nil)

func (f *fakeStatsStore) ListCharacterMatchStats(ctx context.Context, characterID string, gameMode string) ([]CharacterMatchStat, error) {
	f.calls.Add(1)
	f.capturedCharID = characterID
	f.capturedGameMode = gameMode
	if f.fn != nil {
		return f.fn(ctx, characterID, gameMode)
	}
	if f.err != nil {
		return nil, f.err
	}
	return f.matches, nil
}

func (f *fakeStatsStore) StreamComparisonMatches(_ context.Context, _, _ string, _ []string, visit func(ComparisonMatch)) error {
	for _, match := range f.comparisonMatches {
		visit(match)
	}
	return f.err
}

func (f *fakeStatsStore) GetSnapshotMatchTotals(ctx context.Context, characterID, gameMode string) (map[string]SnapshotMatchTotals, error) {
	matches, err := f.ListCharacterMatchStats(ctx, characterID, gameMode)
	if err != nil {
		return nil, err
	}
	totals := make(map[string]SnapshotMatchTotals)
	sessionsBySnap := make(map[string]*set.Set[string])
	for _, match := range matches {
		if match.SnapshotID == "" {
			continue
		}
		totals[match.SnapshotID] = totals[match.SnapshotID].WithMatch(match)
		if match.SessionID != "" {
			ss, ok := sessionsBySnap[match.SnapshotID]
			if !ok {
				ss = set.New[string]()
				sessionsBySnap[match.SnapshotID] = ss
			}
			ss.Add(match.SessionID)
		}
	}
	for id, ss := range sessionsBySnap {
		t := totals[id]
		t.Sessions = ss.Size()
		totals[id] = t
	}
	return totals, nil
}

type fakeSnapshotService struct {
	byID         map[string]*domain.CharacterSnapshot
	all          []domain.CharacterSnapshot
	recent       []domain.CharacterSnapshot
	getErr       error
	getAllErr    error
	recentErr    error
	getByIDsFn   func(ctx context.Context, ids []string) ([]domain.CharacterSnapshot, error)
	getAllFn     func(ctx context.Context, userID, characterID string, count, offset int) ([]domain.CharacterSnapshot, error)
	getHits      atomic.Int32
	getByIDsHits atomic.Int32
	getAllHits   atomic.Int32
}

func (f *fakeSnapshotService) Get(_ context.Context, snapshotID string) (domain.CharacterSnapshot, error) {
	f.getHits.Add(1)
	if f.getErr != nil {
		return domain.CharacterSnapshot{}, f.getErr
	}
	if s, ok := f.byID[snapshotID]; ok && s != nil {
		return *s, nil
	}
	return domain.CharacterSnapshot{}, domain.ErrSnapshotNotFound
}

func (f *fakeSnapshotService) ListByCharacter(ctx context.Context, userID, characterID string) ([]domain.CharacterSnapshot, error) {
	f.getAllHits.Add(1)
	var snaps []domain.CharacterSnapshot
	if f.getAllFn != nil {
		var err error
		snaps, err = f.getAllFn(ctx, userID, characterID, 0, 0)
		if err != nil {
			return nil, err
		}
	} else {
		if f.getAllErr != nil {
			return nil, f.getAllErr
		}
		snaps = f.all
	}
	return slices.Clone(snaps), nil
}

func (f *fakeSnapshotService) GetByIDs(ctx context.Context, ids []string) ([]domain.CharacterSnapshot, error) {
	f.getByIDsHits.Add(1)
	if f.getByIDsFn != nil {
		return f.getByIDsFn(ctx, ids)
	}
	out := make([]domain.CharacterSnapshot, 0, len(ids))
	for _, id := range ids {
		if s, ok := f.byID[id]; ok && s != nil {
			out = append(out, *s)
		}
	}
	return out, nil
}

func (f *fakeSnapshotService) ListRecent(_ context.Context, limit int) ([]domain.CharacterSnapshot, error) {
	if f.recentErr != nil {
		return nil, f.recentErr
	}
	src := f.recent
	if limit > 0 && limit < len(src) {
		src = src[:limit]
	}
	return slices.Clone(src), nil
}

func TestGetBestPerformingLoadoutsEmpty(t *testing.T) {
	s := NewService(&fakeStatsStore{}, nil, nil, nil, nil)
	bestRes, err := s.GetBestPerformingLoadouts(context.Background(), "char-1", "", 3, 10)
	if err != nil {
		t.Fatalf("expected nil error when no loadouts found, got %v", err)
	}
	if len(bestRes.Items) != 0 || len(bestRes.Stats) != 0 || len(bestRes.Counts) != 0 || len(bestRes.SessionCounts) != 0 {
		t.Fatalf("expected empty loadouts/stats/counts/sessionCounts, got %+v", bestRes)
	}
}

func TestGetBestPerformingLoadoutsWithFakeStore(t *testing.T) {
	t.Run("filters min games, archived, deleted snapshots, and backfills to limit without orphaned map keys", func(t *testing.T) {
		mode := gamemode.Trials
		store := &fakeStatsStore{
			matches: []CharacterMatchStat{
				// snap-archived: 2 games, 100 KD -> ranked #1, archived
				{SnapshotID: "snap-archived", Kills: 50, Deaths: 1, Assists: 0, Won: true},
				{SnapshotID: "snap-archived", Kills: 50, Deaths: 0, Assists: 0, Won: true},
				// snap-deleted: 2 games, 20 KD -> ranked #2, missing from snapshot store (omitted by GetByIDs)
				{SnapshotID: "snap-deleted", Kills: 20, Deaths: 1, Assists: 0, Won: true},
				{SnapshotID: "snap-deleted", Kills: 20, Deaths: 1, Assists: 0, Won: true},
				// snap-top: 2 games, 30 kills, 10 deaths (3.0 KD), 1 win -> ranked #3 (1st active), 1 unique session
				{SnapshotID: "snap-top", SessionID: "ses-1", Kills: 20, Deaths: 5, Assists: 4, Won: true},
				{SnapshotID: "snap-top", SessionID: "ses-1", Kills: 10, Deaths: 5, Assists: 2, Won: false},
				// snap-zero-partial: 2 games, 4 kills, 2 deaths (2.0 KD) -> ranked #4 (2nd active), 2 unique sessions
				{SnapshotID: "snap-zero-partial", SessionID: "ses-1", Kills: 0, Deaths: 0, Assists: 0, Won: false},
				{SnapshotID: "snap-zero-partial", SessionID: "ses-2", Kills: 4, Deaths: 2, Assists: 0, Won: false},
				// snap-third-active: 2 games, 2 kills, 2 deaths (1.0 KD) -> ranked #5 (should not be returned when limit=2)
				{SnapshotID: "snap-third-active", Kills: 1, Deaths: 1, Assists: 0, Won: false},
				{SnapshotID: "snap-third-active", Kills: 1, Deaths: 1, Assists: 0, Won: false},
				// snap-below-min: 1 game -> filtered out by minimumGames=2
				{SnapshotID: "snap-below-min", Kills: 99, Deaths: 1, Assists: 0, Won: true},
				// blank snapshotID ignored
				{SnapshotID: "", Kills: 50, Deaths: 1, Assists: 0, Won: true},
			},
		}
		snaps := &fakeSnapshotService{
			byID: map[string]*domain.CharacterSnapshot{
				"snap-top":          {ID: "snap-top", Name: "Top"},
				"snap-zero-partial": {ID: "snap-zero-partial", Name: "Partial"},
				"snap-third-active": {ID: "snap-third-active", Name: "Third"},
				"snap-archived":     {ID: "snap-archived", Name: "Archived", MergedIntoID: "snap-top"},
				"snap-below-min":    {ID: "snap-below-min", Name: "BelowMin"},
			},
		}
		s := NewService(store, nil, snaps, nil, nil)

		bestRes, err := s.GetBestPerformingLoadouts(context.Background(), "char-1", mode, 2, 2)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		loadouts, perfStats, counts, sessionCounts := bestRes.Items, bestRes.Stats, bestRes.Counts, bestRes.SessionCounts
		if store.capturedCharID != "char-1" || store.capturedGameMode != string(gamemode.Trials) {
			t.Fatalf("expected store called with char-1 and trials mode, got char=%q mode=%q", store.capturedCharID, store.capturedGameMode)
		}
		if len(loadouts) != 2 || loadouts[0].ID != "snap-top" || loadouts[1].ID != "snap-zero-partial" {
			t.Fatalf("expected [snap-top, snap-zero-partial], got %+v", loadouts)
		}
		if len(perfStats) != 2 || len(counts) != 2 {
			t.Fatalf("expected stats/counts maps to contain only surviving loadouts, got len(stats)=%d len(counts)=%d", len(perfStats), len(counts))
		}
		for _, excluded := range []string{"snap-archived", "snap-deleted", "snap-third-active", "snap-below-min"} {
			if _, ok := perfStats[excluded]; ok {
				t.Fatalf("expected %s excluded from perfStats", excluded)
			}
			if _, ok := counts[excluded]; ok {
				t.Fatalf("expected %s excluded from counts", excluded)
			}
		}
		if counts["snap-top"] != 2 || perfStats["snap-top"].KD.Value != 3.0 || perfStats["snap-top"].Standing.Value != 0.5 {
			t.Fatalf("unexpected snap-top stats: count=%d stats=%+v", counts["snap-top"], perfStats["snap-top"])
		}
		if counts["snap-zero-partial"] != 2 || perfStats["snap-zero-partial"].KD.Value != 2.0 || perfStats["snap-zero-partial"].Standing.Value != 0.0 {
			t.Fatalf("unexpected snap-zero-partial stats: count=%d stats=%+v", counts["snap-zero-partial"], perfStats["snap-zero-partial"])
		}
		if sessionCounts["snap-top"] != 1 || sessionCounts["snap-zero-partial"] != 2 {
			t.Fatalf("expected deduplicated sessionCounts {snap-top:1, snap-zero-partial:2}, got %+v", sessionCounts)
		}
	})

	t.Run("walks multiple GetByIDs batches when more than 10 leading candidates are archived or deleted", func(t *testing.T) {
		matches := make([]CharacterMatchStat, 0, 14)
		byID := make(map[string]*domain.CharacterSnapshot, 14)

		for i := 0; i < 11; i++ {
			id := fmt.Sprintf("snap-skip-%02d", i)
			matches = append(matches, CharacterMatchStat{SnapshotID: id, Kills: 100 - i, Deaths: 1, Won: true})
			if i%2 == 0 {
				byID[id] = &domain.CharacterSnapshot{ID: id, MergedIntoID: "snap-active-1"}
			}
		}
		matches = append(matches,
			CharacterMatchStat{SnapshotID: "snap-active-1", Kills: 10, Deaths: 2, Won: true},
			CharacterMatchStat{SnapshotID: "snap-active-2", Kills: 8, Deaths: 2, Won: false},
			CharacterMatchStat{SnapshotID: "snap-active-3", Kills: 6, Deaths: 2, Won: false},
		)
		byID["snap-active-1"] = &domain.CharacterSnapshot{ID: "snap-active-1", Name: "Active 1"}
		byID["snap-active-2"] = &domain.CharacterSnapshot{ID: "snap-active-2", Name: "Active 2"}
		byID["snap-active-3"] = &domain.CharacterSnapshot{ID: "snap-active-3", Name: "Active 3"}

		var batchCalls int
		snaps := &fakeSnapshotService{
			byID: byID,
			getByIDsFn: func(_ context.Context, ids []string) ([]domain.CharacterSnapshot, error) {
				batchCalls++
				out := make([]domain.CharacterSnapshot, 0, len(ids))
				for i := len(ids) - 1; i >= 0; i-- {
					if s, ok := byID[ids[i]]; ok {
						out = append(out, *s)
					}
				}
				return out, nil
			},
		}
		store := &fakeStatsStore{matches: matches}
		s := NewService(store, nil, snaps, nil, nil)

		bestRes, err := s.GetBestPerformingLoadouts(context.Background(), "char-1", gamemode.All, 2, 1)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		loadouts, perfStats, counts := bestRes.Items, bestRes.Stats, bestRes.Counts
		if store.capturedGameMode != "" {
			t.Fatalf("expected allGameModes normalized to empty string, got %q", store.capturedGameMode)
		}
		if batchCalls != 2 {
			t.Fatalf("expected 2 GetByIDs batch calls, got %d", batchCalls)
		}
		if len(loadouts) != 2 || loadouts[0].ID != "snap-active-1" || loadouts[1].ID != "snap-active-2" {
			t.Fatalf("expected [snap-active-1, snap-active-2] in ranked order, got %+v", loadouts)
		}
		if len(perfStats) != 2 || len(counts) != 2 || counts["snap-active-1"] != 1 || counts["snap-active-2"] != 1 {
			t.Fatalf("unexpected stats/counts maps: stats=%+v counts=%+v", perfStats, counts)
		}
	})
}

func TestGetSnapshotsWithMetricsConcurrentFetchAndFastPath(t *testing.T) {
	now := time.Now().UTC()
	baseSnaps := []domain.CharacterSnapshot{
		{ID: "snap-1", CharacterID: "char-1", CreatedAt: now.Add(-time.Hour), Loadout: makeBaseTestLoadout("k1", "e1", 1, "p1", 10)},
		{ID: "snap-2", CharacterID: "char-1", CreatedAt: now, Loadout: makeBaseTestLoadout("k2", "e2", 1, "p2", 10)},
	}

	t.Run("runs snapshot and projected match stats queries concurrently when needsAggs is true", func(t *testing.T) {
		snapStarted := make(chan struct{})
		storeStarted := make(chan struct{})

		snaps := &fakeSnapshotService{
			getAllFn: func(ctx context.Context, _, _ string, _, _ int) ([]domain.CharacterSnapshot, error) {
				close(snapStarted)
				select {
				case <-storeStarted:
					return baseSnaps, nil
				case <-time.After(2 * time.Second):
					return nil, errors.New("timed out waiting for store query to run concurrently")
				}
			},
		}
		store := &fakeStatsStore{
			fn: func(ctx context.Context, _ string, _ string) ([]CharacterMatchStat, error) {
				close(storeStarted)
				select {
				case <-snapStarted:
					return []CharacterMatchStat{
						{SnapshotID: "snap-1", Kills: 20, Deaths: 5, Assists: 4, Won: true},
						{SnapshotID: "snap-2", Kills: 5, Deaths: 10, Assists: 1, Won: false},
					}, nil
				case <-time.After(2 * time.Second):
					return nil, errors.New("timed out waiting for snapshot query to run concurrently")
				}
			},
		}

		svc := NewService(store, nil, snaps, nil, nil)
		res, err := svc.GetSnapshotsWithMetrics(t.Context(), SnapshotsWithMetricsParams{
			UserID: "user-1", CharacterID: "char-1", SortBy: "kd_ratio", IncludeStats: true, Count: 10,
		})
		if err != nil {
			t.Fatalf("GetSnapshotsWithMetrics failed: %v", err)
		}
		items, statsMap, countsMap := res.Items, res.Stats, res.Counts
		if len(items) != 2 || items[0].ID != "snap-1" || items[1].ID != "snap-2" {
			t.Fatalf("expected [snap-1, snap-2] sorted by kd_ratio, got %+v", items)
		}
		if statsMap == nil || countsMap == nil || countsMap["snap-1"] != 1 || statsMap["snap-1"].KD.Value != 4.0 {
			t.Fatalf("unexpected stats/counts: stats=%+v counts=%+v", statsMap, countsMap)
		}
	})

	t.Run("fast path skips statsStore and excludes archived snapshots when needsAggs is false and sortBy is created_at", func(t *testing.T) {
		store := &fakeStatsStore{}
		withArchived := append(slices.Clone(baseSnaps), domain.CharacterSnapshot{
			ID:           "snap-archived",
			CharacterID:  "char-1",
			CreatedAt:    now.Add(time.Minute),
			MergedIntoID: "snap-1",
			Loadout:      makeBaseTestLoadout("k1", "e1", 1, "p3", 10),
		})
		snaps := &fakeSnapshotService{all: withArchived}
		svc := NewService(store, nil, snaps, nil, nil)

		res, err := svc.GetSnapshotsWithMetrics(t.Context(), SnapshotsWithMetricsParams{
			UserID: "user-1", CharacterID: "char-1", SortBy: "created_at", Count: 10,
		})
		if err != nil {
			t.Fatalf("fast-path GetSnapshotsWithMetrics failed: %v", err)
		}
		items, statsMap, countsMap, simCounts := res.Items, res.Stats, res.Counts, res.SimilarCounts
		if store.calls.Load() != 0 {
			t.Fatalf("expected statsStore not to be called on fast path, got %d calls", store.calls.Load())
		}
		if len(items) != 2 || items[0].ID != "snap-2" || items[1].ID != "snap-1" || statsMap != nil || countsMap != nil {
			t.Fatalf("unexpected fast-path response: items=%+v stats=%v counts=%v", items, statsMap, countsMap)
		}
		if simCounts == nil || len(simCounts) != 0 {
			t.Fatalf("expected empty similarCounts when only archived peer matches, got %+v", simCounts)
		}
	})

	t.Run("cancels peer goroutine and returns error when statsStore fails", func(t *testing.T) {
		wantErr := errors.New("projected query failed")
		snaps := &fakeSnapshotService{
			getAllFn: func(ctx context.Context, _, _ string, _, _ int) ([]domain.CharacterSnapshot, error) {
				<-ctx.Done()
				return nil, ctx.Err()
			},
		}
		store := &fakeStatsStore{err: wantErr}
		svc := NewService(store, nil, snaps, nil, nil)

		_, err := svc.GetSnapshotsWithMetrics(t.Context(), SnapshotsWithMetricsParams{
			UserID: "user-1", CharacterID: "char-1", SortBy: "kd_ratio", IncludeStats: true, Count: 10,
		})
		if !errors.Is(err, wantErr) {
			t.Fatalf("expected error %v, got %v", wantErr, err)
		}
	})
}

func TestGetSnapshotsWithMetricsPreservesPreFilterSimilarCounts(t *testing.T) {
	now := time.Now().UTC()
	mainSnap := domain.CharacterSnapshot{
		ID:          "snap-main",
		UserID:      "user-1",
		CharacterID: "char-1",
		CreatedAt:   now.Add(-5 * time.Minute),
		Loadout:     makeBaseTestLoadout("k1", "e1", 3003, "p1", 4001),
	}
	zeroOffshoot := domain.CharacterSnapshot{
		ID:          "snap-zero",
		UserID:      "user-1",
		CharacterID: "char-1",
		CreatedAt:   now,
		Loadout:     makeBaseTestLoadout("k1", "e1", 3003, "p2", 4002),
	}
	oneOffshoot := domain.CharacterSnapshot{
		ID:          "snap-one",
		UserID:      "user-1",
		CharacterID: "char-1",
		CreatedAt:   now.Add(-1 * time.Minute),
		Loadout:     makeBaseTestLoadout("k1", "e1", 3003, "p3", 4003),
	}
	twoOffshoot := domain.CharacterSnapshot{
		ID:          "snap-two",
		UserID:      "user-1",
		CharacterID: "char-1",
		CreatedAt:   now.Add(-2 * time.Minute),
		Loadout:     makeBaseTestLoadout("k1", "e1", 3003, "p4", 4004),
	}
	uniqueHigh := domain.CharacterSnapshot{
		ID:          "snap-unique",
		UserID:      "user-1",
		CharacterID: "char-1",
		CreatedAt:   now.Add(-6 * time.Minute),
		Loadout:     makeBaseTestLoadout("k3", "e3", 3003, "p1", 4001),
	}

	allSnaps := []domain.CharacterSnapshot{zeroOffshoot, oneOffshoot, twoOffshoot, mainSnap, uniqueHigh}
	snapsByID := make(map[string]*domain.CharacterSnapshot, len(allSnaps))
	for i := range allSnaps {
		snapsByID[allSnaps[i].ID] = &allSnaps[i]
	}

	repeatMatches := func(snapID string, n int) []CharacterMatchStat {
		out := make([]CharacterMatchStat, n)
		for i := range n {
			out[i] = CharacterMatchStat{SnapshotID: snapID, Kills: 10, Deaths: 5, Assists: 2, Won: true}
		}
		return out
	}

	t.Run("minimumGames=5 excludes low-game offshoots while preserving pre-filter similarCounts and merge candidates", func(t *testing.T) {
		var matches []CharacterMatchStat
		matches = append(matches, repeatMatches(mainSnap.ID, 6)...)
		matches = append(matches, repeatMatches(oneOffshoot.ID, 1)...)
		matches = append(matches, repeatMatches(twoOffshoot.ID, 2)...)
		matches = append(matches, repeatMatches(uniqueHigh.ID, 8)...)

		svc := NewService(&fakeStatsStore{matches: matches}, nil, &fakeSnapshotService{byID: snapsByID, all: allSnaps}, nil, nil)

		res, err := svc.GetSnapshotsWithMetrics(
			t.Context(), SnapshotsWithMetricsParams{
				UserID: "user-1", CharacterID: "char-1", MinimumGames: 5, SortBy: "created_at", IncludeStats: true, Count: 10,
			},
		)
		if err != nil {
			t.Fatalf("GetSnapshotsWithMetrics failed: %v", err)
		}
		items, countsMap, simCounts := res.Items, res.Counts, res.SimilarCounts
		if len(items) != 2 || items[0].ID != mainSnap.ID || items[1].ID != uniqueHigh.ID {
			t.Fatalf("expected [%s, %s], got %+v", mainSnap.ID, uniqueHigh.ID, items)
		}
		if countsMap == nil || countsMap[mainSnap.ID] != 6 || countsMap[uniqueHigh.ID] != 8 {
			t.Fatalf("unexpected countsMap: %+v", countsMap)
		}
		if simCounts == nil || simCounts[mainSnap.ID] != 3 {
			t.Fatalf("expected pre-filter similarCounts[%s]=3, got %+v", mainSnap.ID, simCounts)
		}
		if _, exists := simCounts[uniqueHigh.ID]; exists {
			t.Fatalf("expected %s omitted from similarCounts, got %+v", uniqueHigh.ID, simCounts)
		}

		_, similarItems, _, _, err := svc.GetSimilarSnapshots(context.Background(), SimilarSnapshotsParams{
			SnapshotID:   mainSnap.ID,
			IncludeStats: true,
			Tier:         SimilarTierAll,
		})
		if err != nil {
			t.Fatalf("GetSimilarSnapshots failed: %v", err)
		}
		if len(similarItems) != 3 {
			t.Fatalf("expected 3 mergeable offshoots surfaced by GetSimilarSnapshots, got %d", len(similarItems))
		}
	})

	t.Run("gameMode excludes peers with 0 matches in that mode while preserving pre-filter similarCounts", func(t *testing.T) {
		var trialsMatches []CharacterMatchStat
		trialsMatches = append(trialsMatches, repeatMatches(mainSnap.ID, 5)...)
		trialsMatches = append(trialsMatches, repeatMatches(twoOffshoot.ID, 2)...)
		trialsMatches = append(trialsMatches, repeatMatches(uniqueHigh.ID, 4)...)

		store := &fakeStatsStore{matches: trialsMatches}
		svc := NewService(store, nil, &fakeSnapshotService{byID: snapsByID, all: allSnaps}, nil, nil)

		mode := gamemode.Trials
		res, err := svc.GetSnapshotsWithMetrics(
			t.Context(), SnapshotsWithMetricsParams{
				UserID: "user-1", CharacterID: "char-1", GameMode: mode, SortBy: "created_at", IncludeStats: true, Count: 10,
			},
		)
		if err != nil {
			t.Fatalf("GetSnapshotsWithMetrics(gameMode=trials) failed: %v", err)
		}
		items, countsMap, simCounts := res.Items, res.Counts, res.SimilarCounts
		if store.capturedGameMode != string(gamemode.Trials) {
			t.Fatalf("expected store gameMode=%q, got %q", gamemode.Trials, store.capturedGameMode)
		}
		if len(items) != 3 || items[0].ID != twoOffshoot.ID || items[1].ID != mainSnap.ID || items[2].ID != uniqueHigh.ID {
			t.Fatalf("expected [%s, %s, %s], got %+v", twoOffshoot.ID, mainSnap.ID, uniqueHigh.ID, items)
		}
		if countsMap == nil || countsMap[mainSnap.ID] != 5 || countsMap[twoOffshoot.ID] != 2 || countsMap[uniqueHigh.ID] != 4 {
			t.Fatalf("unexpected Trials countsMap: %+v", countsMap)
		}
		if simCounts == nil || simCounts[mainSnap.ID] != 3 || simCounts[twoOffshoot.ID] != 3 {
			t.Fatalf("expected pre-filter similarCounts=3 for both surviving similar snapshots, got %+v", simCounts)
		}
	})

	t.Run("focusedOnly and focusedFirst filter and prioritize focus loadouts while preserving pre-filter similarCounts", func(t *testing.T) {
		focusedMain := mainSnap
		focusedMain.IsFocused = true
		focusedMain.FocusedAt = new(now.Add(-30 * time.Minute))

		snapsWithFocus := []domain.CharacterSnapshot{zeroOffshoot, oneOffshoot, twoOffshoot, focusedMain, uniqueHigh}
		matches := append(repeatMatches(focusedMain.ID, 4), repeatMatches(uniqueHigh.ID, 12)...)
		svc := NewService(&fakeStatsStore{matches: matches}, nil, &fakeSnapshotService{all: snapsWithFocus}, nil, nil)

		// Fast path: focusedOnly returns only focusedMain while preserving its pre-filter similarCounts=3.
		fastOnlyRes, err := svc.GetSnapshotsWithMetrics(t.Context(), SnapshotsWithMetricsParams{
			UserID:      "user-1",
			CharacterID: "char-1",
			SortBy:      SortCreatedAt,
			FocusedOnly: true,
			Count:       10,
		})
		if err != nil {
			t.Fatalf("fast-path focusedOnly failed: %v", err)
		}
		fastOnly, fastSimCounts := fastOnlyRes.Items, fastOnlyRes.SimilarCounts
		if len(fastOnly) != 1 || fastOnly[0].ID != focusedMain.ID {
			t.Fatalf("expected only focusedMain on fast path, got %+v", fastOnly)
		}
		if fastSimCounts[focusedMain.ID] != 3 {
			t.Fatalf("expected pre-filter similarCounts=3 under focusedOnly, got %+v", fastSimCounts)
		}

		// Fast path: focusedFirst places focusedMain ahead of newer zeroOffshoot.
		fastOrderedRes, err := svc.GetSnapshotsWithMetrics(t.Context(), SnapshotsWithMetricsParams{
			UserID:       "user-1",
			CharacterID:  "char-1",
			SortBy:       SortCreatedAt,
			FocusedFirst: true,
			Count:        10,
		})
		if err != nil {
			t.Fatalf("fast-path focusedFirst failed: %v", err)
		}
		fastOrdered := fastOrderedRes.Items
		if len(fastOrdered) != 5 || fastOrdered[0].ID != focusedMain.ID || fastOrdered[1].ID != zeroOffshoot.ID {
			t.Fatalf("expected focusedMain first then zeroOffshoot, got %+v", fastOrdered)
		}

		// Metrics path: focusedFirst places focusedMain (4 games) ahead of uniqueHigh (12 games) under matches_played.
		metricsOrderedRes, err := svc.GetSnapshotsWithMetrics(t.Context(), SnapshotsWithMetricsParams{
			UserID:       "user-1",
			CharacterID:  "char-1",
			SortBy:       sortMatchesPlayed,
			IncludeStats: true,
			FocusedFirst: true,
			Count:        10,
		})
		if err != nil {
			t.Fatalf("metrics-path focusedFirst failed: %v", err)
		}
		metricsOrdered, countsMap := metricsOrderedRes.Items, metricsOrderedRes.Counts
		if len(metricsOrdered) != 5 || metricsOrdered[0].ID != focusedMain.ID || metricsOrdered[1].ID != uniqueHigh.ID {
			t.Fatalf("expected focusedMain first then uniqueHigh, got %+v", metricsOrdered)
		}
		if countsMap[focusedMain.ID] != 4 || countsMap[uniqueHigh.ID] != 12 {
			t.Fatalf("unexpected countsMap: %+v", countsMap)
		}

		// Metrics path: focusedOnly returns only focusedMain with its metrics.
		metricsOnlyRes, err := svc.GetSnapshotsWithMetrics(t.Context(), SnapshotsWithMetricsParams{
			UserID:       "user-1",
			CharacterID:  "char-1",
			SortBy:       sortMatchesPlayed,
			IncludeStats: true,
			FocusedOnly:  true,
			Count:        10,
		})
		if err != nil {
			t.Fatalf("metrics-path focusedOnly failed: %v", err)
		}
		metricsOnly, onlyCounts, onlySim := metricsOnlyRes.Items, metricsOnlyRes.Counts, metricsOnlyRes.SimilarCounts
		if len(metricsOnly) != 1 || metricsOnly[0].ID != focusedMain.ID || onlyCounts[focusedMain.ID] != 4 || onlySim[focusedMain.ID] != 3 {
			t.Fatalf("unexpected metrics focusedOnly result: items=%+v counts=%+v sim=%+v", metricsOnly, onlyCounts, onlySim)
		}
	})
}

func TestGetSimilarSnapshotsUsesProjectedStoreAndConcurrentFetch(t *testing.T) {
	now := time.Now().UTC()
	target := &domain.CharacterSnapshot{
		ID:          "snap-target",
		UserID:      "user-1",
		CharacterID: "char-1",
		CreatedAt:   now,
		Loadout:     makeBaseTestLoadout("kin-1", "en-1", 3003, "pow-1", 4001),
	}
	cand := domain.CharacterSnapshot{
		ID:          "snap-cand",
		UserID:      "user-1",
		CharacterID: "char-1",
		CreatedAt:   now.Add(-time.Minute),
		Loadout:     makeBaseTestLoadout("kin-1", "en-1", 3003, "pow-2", 4002),
	}

	t.Run("active target fetches projected match stats and character snapshots concurrently", func(t *testing.T) {
		snapStarted := make(chan struct{})
		storeStarted := make(chan struct{})

		snaps := &fakeSnapshotService{
			byID: map[string]*domain.CharacterSnapshot{target.ID: target},
			getAllFn: func(ctx context.Context, _, _ string, _, _ int) ([]domain.CharacterSnapshot, error) {
				close(snapStarted)
				select {
				case <-storeStarted:
					return []domain.CharacterSnapshot{*target, cand}, nil
				case <-time.After(2 * time.Second):
					return nil, errors.New("timed out waiting for store query in GetSimilarSnapshots")
				}
			},
		}
		store := &fakeStatsStore{
			fn: func(ctx context.Context, _ string, _ string) ([]CharacterMatchStat, error) {
				close(storeStarted)
				select {
				case <-snapStarted:
					return []CharacterMatchStat{
						{SnapshotID: target.ID, Kills: 12, Deaths: 6, Assists: 3, Won: true},
						{SnapshotID: cand.ID, Kills: 10, Deaths: 5, Assists: 2, Won: false},
					}, nil
				case <-time.After(2 * time.Second):
					return nil, errors.New("timed out waiting for GetAllByCharacter in GetSimilarSnapshots")
				}
			},
		}

		svc := NewService(store, nil, snaps, nil, nil)
		gotTarget, items, statsMap, countsMap, err := svc.GetSimilarSnapshots(context.Background(), SimilarSnapshotsParams{
			SnapshotID:   target.ID,
			IncludeStats: true,
			Tier:         SimilarTierAll,
		})
		if err != nil {
			t.Fatalf("GetSimilarSnapshots failed: %v", err)
		}
		if gotTarget.ID != target.ID || len(items) != 1 || items[0].Snapshot.ID != cand.ID {
			t.Fatalf("unexpected GetSimilarSnapshots output: target=%v items=%+v", gotTarget, items)
		}
		if countsMap[target.ID] != 1 || countsMap[cand.ID] != 1 || statsMap[target.ID].KD.Value != 2.0 {
			t.Fatalf("unexpected stats/counts: stats=%+v counts=%+v", statsMap, countsMap)
		}
	})

	t.Run("archived target skips GetAllByCharacter and still returns projected stats", func(t *testing.T) {
		archived := &domain.CharacterSnapshot{
			ID:           "snap-arch",
			UserID:       "user-1",
			CharacterID:  "char-1",
			MergedIntoID: "snap-target",
		}
		snaps := &fakeSnapshotService{
			byID: map[string]*domain.CharacterSnapshot{archived.ID: archived},
		}
		store := &fakeStatsStore{
			matches: []CharacterMatchStat{
				{SnapshotID: archived.ID, Kills: 8, Deaths: 4, Assists: 2, Won: true},
			},
		}
		svc := NewService(store, nil, snaps, nil, nil)
		gotTarget, items, statsMap, countsMap, err := svc.GetSimilarSnapshots(context.Background(), SimilarSnapshotsParams{
			SnapshotID:   archived.ID,
			IncludeStats: true,
			GameMode:     string(gamemode.Trials),
		})
		if err != nil {
			t.Fatalf("GetSimilarSnapshots(archived) failed: %v", err)
		}
		if snaps.getAllHits.Load() != 0 {
			t.Fatalf("expected archived target not to call GetAllByCharacter, got %d", snaps.getAllHits.Load())
		}
		if store.capturedGameMode != string(gamemode.Trials) {
			t.Fatalf("expected archived target to pass gameMode=%q, got %q", gamemode.Trials, store.capturedGameMode)
		}
		if gotTarget.ID != archived.ID || len(items) != 0 || countsMap[archived.ID] != 1 || statsMap[archived.ID].KD.Value != 2.0 {
			t.Fatalf("unexpected archived target result: items=%+v stats=%+v counts=%+v", items, statsMap, countsMap)
		}
	})

	t.Run("archived target with includeStats=false skips store and GetAllByCharacter", func(t *testing.T) {
		archived := &domain.CharacterSnapshot{
			ID:           "snap-arch-fast",
			UserID:       "user-1",
			CharacterID:  "char-1",
			MergedIntoID: "snap-target",
		}
		snaps := &fakeSnapshotService{
			byID: map[string]*domain.CharacterSnapshot{archived.ID: archived},
		}
		store := &fakeStatsStore{}
		svc := NewService(store, nil, snaps, nil, nil)
		gotTarget, items, statsMap, countsMap, err := svc.GetSimilarSnapshots(context.Background(), SimilarSnapshotsParams{
			SnapshotID:   archived.ID,
			IncludeStats: false,
		})
		if err != nil {
			t.Fatalf("GetSimilarSnapshots(archived, includeStats=false) failed: %v", err)
		}
		if store.calls.Load() != 0 {
			t.Fatalf("expected 0 store calls for archived includeStats=false, got %d", store.calls.Load())
		}
		if snaps.getAllHits.Load() != 0 {
			t.Fatalf("expected 0 GetAllByCharacter calls for archived target, got %d", snaps.getAllHits.Load())
		}
		if gotTarget.ID != archived.ID || len(items) != 0 || statsMap != nil || countsMap != nil {
			t.Fatalf("expected nil stats/counts and empty items, got items=%+v stats=%v counts=%v", items, statsMap, countsMap)
		}
	})
}

func TestGetSimilarSnapshotsParamsAndBatchedManifestFallback(t *testing.T) {
	now := time.Now().UTC()
	helmetKey := inventory.HelmetArmorKey
	chestKey := inventory.ChestArmorKey

	makeSnapWithHelmet := func(id string, createdAt time.Time, kin, en string, helmetHash int64, tierType int32) domain.CharacterSnapshot {
		lo := makeBaseTestLoadout(kin, en, 3003, "pow-"+id, 4001)
		if helmetHash != 0 {
			lo[helmetKey] = domain.ItemSnapshot{
				InstanceID: "helm-" + id,
				ItemHash:   helmetHash,
				Details: domain.ItemProperties{
					BaseInfo: domain.BaseItemInfo{TierType: tierType},
				},
			}
		}
		return domain.CharacterSnapshot{
			ID:          id,
			UserID:      "user-1",
			CharacterID: "char-1",
			CreatedAt:   createdAt,
			Loadout:     lo,
		}
	}

	t.Run("includeStats=false executes 0 aggregate reads, omits stats/count, and sorts by tier -> createdAt desc -> ID asc", func(t *testing.T) {
		targetSnap := makeSnapWithHelmet("target", now, "kin-1", "en-1", 999001, 6)
		candHighOlder := makeSnapWithHelmet("cand-high-older", now.Add(-3*time.Minute), "kin-1", "en-1", 999001, 6)
		candHighNewerB := makeSnapWithHelmet("cand-high-b", now.Add(-1*time.Minute), "kin-1", "en-1", 999001, 6)
		candHighNewerA := makeSnapWithHelmet("cand-high-a", now.Add(-1*time.Minute), "kin-1", "en-1", 999001, 6)
		candBaseNewest := makeSnapWithHelmet("cand-base-newest", now.Add(5*time.Minute), "kin-1", "en-1", 999002, 6)

		store := &fakeStatsStore{
			matches: []CharacterMatchStat{
				{SnapshotID: candHighOlder.ID, Kills: 20, Deaths: 5, Won: true},
				{SnapshotID: candHighOlder.ID, Kills: 20, Deaths: 5, Won: true},
			},
		}
		snaps := &fakeSnapshotService{
			byID: map[string]*domain.CharacterSnapshot{targetSnap.ID: &targetSnap},
			all:  []domain.CharacterSnapshot{targetSnap, candBaseNewest, candHighOlder, candHighNewerB, candHighNewerA},
		}
		svc := NewService(store, nil, snaps, nil, nil)

		gotTarget, items, statsMap, countsMap, err := svc.GetSimilarSnapshots(context.Background(), SimilarSnapshotsParams{
			SnapshotID:   targetSnap.ID,
			IncludeStats: false,
			Tier:         SimilarTierAll,
			GameMode:     string(gamemode.Trials),
		})
		if err != nil {
			t.Fatalf("GetSimilarSnapshots(includeStats=false) failed: %v", err)
		}
		if store.calls.Load() != 0 {
			t.Fatalf("expected 0 store calls when includeStats=false, got %d", store.calls.Load())
		}
		if statsMap != nil || countsMap != nil {
			t.Fatalf("expected nil stats and count maps when includeStats=false, got stats=%v counts=%v", statsMap, countsMap)
		}
		if gotTarget.ID != targetSnap.ID {
			t.Fatalf("unexpected target: %+v", gotTarget)
		}
		wantOrder := []string{"cand-high-a", "cand-high-b", "cand-high-older", "cand-base-newest"}
		if len(items) != len(wantOrder) {
			t.Fatalf("got %d items, want %d: %+v", len(items), len(wantOrder), items)
		}
		for i, wantID := range wantOrder {
			if items[i].Snapshot.ID != wantID {
				t.Fatalf("items[%d].Snapshot.ID = %q, want %q (full order: %+v)", i, items[i].Snapshot.ID, wantID, items)
			}
		}
	})

	t.Run("tier=high filters out base-tier candidates and omits base keys from stats/counts", func(t *testing.T) {
		targetSnap := makeSnapWithHelmet("target", now, "kin-1", "en-1", 999001, 6)
		candHigh := makeSnapWithHelmet("cand-high", now.Add(-2*time.Minute), "kin-1", "en-1", 999001, 6)
		candBase := makeSnapWithHelmet("cand-base", now.Add(-1*time.Minute), "kin-1", "en-1", 999002, 6)

		store := &fakeStatsStore{
			matches: []CharacterMatchStat{
				{SnapshotID: targetSnap.ID, Kills: 10, Deaths: 5, Won: true},
				{SnapshotID: candHigh.ID, Kills: 12, Deaths: 6, Won: true},
				{SnapshotID: candBase.ID, Kills: 30, Deaths: 5, Won: true},
			},
		}
		snaps := &fakeSnapshotService{
			byID: map[string]*domain.CharacterSnapshot{targetSnap.ID: &targetSnap},
			all:  []domain.CharacterSnapshot{targetSnap, candHigh, candBase},
		}
		svc := NewService(store, nil, snaps, nil, nil)

		_, items, statsMap, countsMap, err := svc.GetSimilarSnapshots(context.Background(), SimilarSnapshotsParams{
			SnapshotID:   targetSnap.ID,
			IncludeStats: true,
			Tier:         SimilarTierHigh,
		})
		if err != nil {
			t.Fatalf("GetSimilarSnapshots(tier=high) failed: %v", err)
		}
		if len(items) != 1 || items[0].Snapshot.ID != candHigh.ID || items[0].Tier != SimilarityHigh {
			t.Fatalf("expected only [cand-high], got %+v", items)
		}
		if _, exists := countsMap[candBase.ID]; exists {
			t.Fatalf("expected filtered base candidate excluded from countsMap, got %+v", countsMap)
		}
		if _, exists := statsMap[candBase.ID]; exists {
			t.Fatalf("expected filtered base candidate excluded from statsMap, got %+v", statsMap)
		}
		if countsMap[targetSnap.ID] != 1 || countsMap[candHigh.ID] != 1 {
			t.Fatalf("expected target and cand-high counts=1, got %+v", countsMap)
		}
	})

	t.Run("gameMode forwards normalized mode to projected store and sorts by mode match count", func(t *testing.T) {
		targetSnap := makeSnapWithHelmet("target", now, "kin-1", "en-1", 999001, 6)
		candLowMatches := makeSnapWithHelmet("cand-newer-low-games", now.Add(-1*time.Minute), "kin-1", "en-1", 999001, 6)
		candHighMatches := makeSnapWithHelmet("cand-older-high-games", now.Add(-5*time.Minute), "kin-1", "en-1", 999001, 6)

		store := &fakeStatsStore{
			matches: []CharacterMatchStat{
				{SnapshotID: targetSnap.ID, Kills: 15, Deaths: 5, Won: true},
				{SnapshotID: candHighMatches.ID, Kills: 10, Deaths: 5, Won: true},
				{SnapshotID: candHighMatches.ID, Kills: 14, Deaths: 7, Won: false},
				{SnapshotID: candLowMatches.ID, Kills: 8, Deaths: 8, Won: false},
			},
		}
		snaps := &fakeSnapshotService{
			byID: map[string]*domain.CharacterSnapshot{targetSnap.ID: &targetSnap},
			all:  []domain.CharacterSnapshot{targetSnap, candLowMatches, candHighMatches},
		}
		svc := NewService(store, nil, snaps, nil, nil)

		_, items, statsMap, countsMap, err := svc.GetSimilarSnapshots(context.Background(), SimilarSnapshotsParams{
			SnapshotID:   targetSnap.ID,
			IncludeStats: true,
			Tier:         SimilarTierAll,
			GameMode:     string(gamemode.Trials),
		})
		if err != nil {
			t.Fatalf("GetSimilarSnapshots(gameMode=trials) failed: %v", err)
		}
		if store.capturedGameMode != string(gamemode.Trials) {
			t.Fatalf("expected store gameMode=%q, got %q", gamemode.Trials, store.capturedGameMode)
		}
		if len(items) != 2 || items[0].Snapshot.ID != candHighMatches.ID || items[1].Snapshot.ID != candLowMatches.ID {
			t.Fatalf("expected match-count desc ordering [cand-older-high-games, cand-newer-low-games], got %+v", items)
		}
		if countsMap[candHighMatches.ID] != 2 || countsMap[candLowMatches.ID] != 1 {
			t.Fatalf("unexpected countsMap: %+v", countsMap)
		}
		if statsMap[targetSnap.ID].KD.Value != 3.0 {
			t.Fatalf("expected target KD 3.0, got %+v", statsMap[targetSnap.ID])
		}

		// Verify allGameModes normalizes to empty string for the store query.
		_, _, _, _, err = svc.GetSimilarSnapshots(context.Background(), SimilarSnapshotsParams{
			SnapshotID:   targetSnap.ID,
			IncludeStats: true,
			GameMode:     string(gamemode.All),
		})
		if err != nil {
			t.Fatalf("GetSimilarSnapshots(gameMode=allGameModes) failed: %v", err)
		}
		if store.capturedGameMode != "" {
			t.Fatalf("expected allGameModes normalized to empty string, got %q", store.capturedGameMode)
		}
	})

	t.Run("legacy snapshots missing BaseInfo.TierType batch-fetch via a single GetItemsByIDs call with 0 GetItem calls", func(t *testing.T) {
		targetSnap := makeSnapWithHelmet("target", now, "kin-1", "en-1", 888001, 0)
		// Also give target a legacy Legendary chest piece (tierType=0) to prove multiple armor hashes batch together.
		targetSnap.Loadout[chestKey] = domain.ItemSnapshot{
			InstanceID: "chest-target",
			ItemHash:   777001,
		}
		candHigh := makeSnapWithHelmet("cand-high", now.Add(-1*time.Minute), "kin-1", "en-1", 888001, 0)
		candBase := makeSnapWithHelmet("cand-base", now.Add(-2*time.Minute), "kin-1", "en-1", 888002, 0)
		// Non-mergeable snapshot and archived snapshot should NOT trigger manifest lookups for their armor hashes.
		nonMergeable := makeSnapWithHelmet("non-mergeable", now.Add(-3*time.Minute), "kin-diff", "en-diff", 666001, 0)
		archived := makeSnapWithHelmet("archived", now.Add(-4*time.Minute), "kin-1", "en-1", 666002, 0)
		archived.MergedIntoID = "target"

		manifestMock := &mockManifestService{
			items: map[int64]domain.ItemManifest{
				888001: {Hash: 888001, TierType: 6, TierTypeName: "Exotic"},
				888002: {Hash: 888002, TierType: 6, TierTypeName: "Exotic"},
				777001: {Hash: 777001, TierType: 5, TierTypeName: "Legendary"},
			},
			callCount: make(map[int64]int),
		}
		snaps := &fakeSnapshotService{
			byID: map[string]*domain.CharacterSnapshot{targetSnap.ID: &targetSnap},
			all:  []domain.CharacterSnapshot{targetSnap, candHigh, candBase, nonMergeable, archived},
		}
		svc := NewService(nil, nil, snaps, nil, manifestMock)

		_, items, statsMap, countsMap, err := svc.GetSimilarSnapshots(context.Background(), SimilarSnapshotsParams{
			SnapshotID:   targetSnap.ID,
			IncludeStats: false,
		})
		if err != nil {
			t.Fatalf("GetSimilarSnapshots failed: %v", err)
		}
		if statsMap != nil || countsMap != nil {
			t.Fatalf("expected nil stats/counts when includeStats=false")
		}
		if manifestMock.getItemCalls != 0 {
			t.Fatalf("expected 0 N+1 GetItem calls, got %d", manifestMock.getItemCalls)
		}
		if manifestMock.getItemsByIDsCalls != 1 {
			t.Fatalf("expected exactly 1 batched GetItemsByIDs call, got %d", manifestMock.getItemsByIDsCalls)
		}
		wantBatch := []int64{888001, 777001, 888002}
		if !slices.Equal(manifestMock.requestedBatches[0], wantBatch) {
			t.Fatalf("requested GetItemsByIDs batch = %v, want %v", manifestMock.requestedBatches[0], wantBatch)
		}
		if len(items) != 2 {
			t.Fatalf("expected 2 items, got %d", len(items))
		}
		if items[0].Snapshot.ID != candHigh.ID || items[0].Tier != SimilarityHigh {
			t.Fatalf("expected items[0]=cand-high (high tier), got %+v", items[0])
		}
		if items[1].Snapshot.ID != candBase.ID || items[1].Tier != SimilarityBase {
			t.Fatalf("expected items[1]=cand-base (base tier), got %+v", items[1])
		}
	})

	t.Run("skips manifest GetItemsByIDs when inline tier types already identify armor including non-helmet Exotic slots", func(t *testing.T) {
		// Helmet has tierType==0, while ChestArmor carries inline TierType==6 (Exotic).
		// Because Destiny 2 equips at most 1 Exotic armor piece, no manifest lookup is needed for Helmet.
		targetSnap := makeSnapWithHelmet("target", now, "kin-1", "en-1", 777001, 0)
		targetSnap.Loadout[chestKey] = domain.ItemSnapshot{
			InstanceID: "exotic-chest-1",
			ItemHash:   999555,
			Details: domain.ItemProperties{
				BaseInfo: domain.BaseItemInfo{TierType: 6},
			},
		}
		cand := makeSnapWithHelmet("cand", now.Add(-1*time.Minute), "kin-1", "en-1", 777002, 0)
		cand.Loadout[chestKey] = domain.ItemSnapshot{
			InstanceID: "exotic-chest-2",
			ItemHash:   999555,
			Details: domain.ItemProperties{
				BaseInfo: domain.BaseItemInfo{TierType: 6},
			},
		}
		manifestMock := &mockManifestService{}
		snaps := &fakeSnapshotService{
			byID: map[string]*domain.CharacterSnapshot{targetSnap.ID: &targetSnap},
			all:  []domain.CharacterSnapshot{targetSnap, cand},
		}
		svc := NewService(nil, nil, snaps, nil, manifestMock)

		_, items, _, _, err := svc.GetSimilarSnapshots(context.Background(), SimilarSnapshotsParams{
			SnapshotID:   targetSnap.ID,
			IncludeStats: false,
		})
		if err != nil {
			t.Fatalf("GetSimilarSnapshots failed: %v", err)
		}
		if manifestMock.getItemsByIDsCalls != 0 || manifestMock.getItemCalls != 0 {
			t.Fatalf("expected 0 manifest calls when inline Exotic present in Chest slot, got batch=%d single=%d", manifestMock.getItemsByIDsCalls, manifestMock.getItemCalls)
		}
		if len(items) != 1 || items[0].Tier != SimilarityHigh {
			t.Fatalf("expected 1 high-tier item, got %+v", items)
		}
	})

	t.Run("degrades gracefully when GetItemsByIDs returns an error and skips manifest lookup when 0 mergeable candidates exist", func(t *testing.T) {
		targetSnap := makeSnapWithHelmet("target", now, "kin-1", "en-1", 888001, 0)
		cand := makeSnapWithHelmet("cand", now.Add(-1*time.Minute), "kin-1", "en-1", 888002, 0)
		manifestMock := &mockManifestService{getItemsByIDsErr: errors.New("manifest unavailable")}
		snaps := &fakeSnapshotService{
			byID: map[string]*domain.CharacterSnapshot{targetSnap.ID: &targetSnap},
			all:  []domain.CharacterSnapshot{targetSnap, cand},
		}
		svc := NewService(nil, nil, snaps, nil, manifestMock)

		_, items, _, _, err := svc.GetSimilarSnapshots(context.Background(), SimilarSnapshotsParams{
			SnapshotID:   targetSnap.ID,
			IncludeStats: false,
		})
		if err != nil {
			t.Fatalf("expected graceful degradation on manifest error, got %v", err)
		}
		if len(items) != 1 || manifestMock.getItemsByIDsCalls != 1 || manifestMock.getItemCalls != 0 {
			t.Fatalf("unexpected result on manifest error: items=%d batchCalls=%d singleCalls=%d", len(items), manifestMock.getItemsByIDsCalls, manifestMock.getItemCalls)
		}

		// When 0 mergeable candidates exist, GetItemsByIDs should not be called even if target has tierType==0.
		manifestMockNoCand := &mockManifestService{}
		snapsNoCand := &fakeSnapshotService{
			byID: map[string]*domain.CharacterSnapshot{targetSnap.ID: &targetSnap},
			all:  []domain.CharacterSnapshot{targetSnap},
		}
		svcNoCand := NewService(nil, nil, snapsNoCand, nil, manifestMockNoCand)
		_, noCandItems, _, _, err := svcNoCand.GetSimilarSnapshots(context.Background(), SimilarSnapshotsParams{
			SnapshotID:   targetSnap.ID,
			IncludeStats: false,
		})
		if err != nil {
			t.Fatalf("GetSimilarSnapshots(0 candidates) failed: %v", err)
		}
		if len(noCandItems) != 0 || manifestMockNoCand.getItemsByIDsCalls != 0 || manifestMockNoCand.getItemCalls != 0 {
			t.Fatalf("expected 0 items and 0 manifest calls, got items=%d batch=%d single=%d", len(noCandItems), manifestMockNoCand.getItemsByIDsCalls, manifestMockNoCand.getItemCalls)
		}
	})
}

func TestGetFeaturedLoadoutsRecentFallbackSkipsArchived(t *testing.T) {
	now := time.Now().UTC()
	snaps := &fakeSnapshotService{
		recent: []domain.CharacterSnapshot{
			{
				ID:           "snap-archived",
				UserID:       "user-1",
				CharacterID:  "char-1",
				CreatedAt:    now,
				MergedIntoID: "snap-active-1",
			},
			{
				ID:          "snap-active-1",
				UserID:      "user-1",
				CharacterID: "char-1",
				CreatedAt:   now.Add(-time.Minute),
			},
			{
				ID:          "snap-active-2",
				UserID:      "user-2",
				CharacterID: "char-2",
				CreatedAt:   now.Add(-2 * time.Minute),
			},
		},
	}
	svc := NewService(nil, nil, snaps, nil, nil)

	featured, err := svc.GetFeaturedLoadouts(context.Background(), 2, "")
	if err != nil {
		t.Fatalf("GetFeaturedLoadouts failed: %v", err)
	}
	if len(featured) != 2 {
		t.Fatalf("expected 2 featured loadouts from recent fallback, got %d", len(featured))
	}
	for _, f := range featured {
		if f.Snapshot.ID == "snap-archived" {
			t.Fatalf("expected archived snapshot excluded from featured recent fallback")
		}
	}
}

type fakeAggregateReader struct {
	aggs []domain.Aggregate
}

func (f *fakeAggregateReader) ListByGameMode(_ context.Context, _ string, _ int) ([]domain.Aggregate, error) {
	return f.aggs, nil
}

type fakeUserReader struct {
	users   map[string]domain.User
	batches [][]string
}

func (f *fakeUserReader) FindByLookupIDs(_ context.Context, ids []string) (map[string]domain.User, error) {
	f.batches = append(f.batches, slices.Clone(ids))
	users := make(map[string]domain.User, len(ids))
	for _, id := range ids {
		if user, ok := f.users[id]; ok {
			users[id] = user
		}
	}
	return users, nil
}

func TestGetFeaturedLoadoutsBatchesSnapshotsAndUsers(t *testing.T) {
	now := time.Now().UTC()
	var aggs []domain.Aggregate
	for i := 0; i < 6; i++ {
		aggs = append(aggs, domain.Aggregate{
			ID:         fmt.Sprintf("agg-primary-%d", i),
			ActivityID: fmt.Sprintf("act-primary-%d", i),
			SnapshotLinks: map[string]domain.SnapshotLink{
				"char-1": {CharacterID: "char-1", SnapshotID: "snap-p1"},
				"char-2": {CharacterID: "char-2", SnapshotID: "snap-p2"},
			},
			Performance: map[string]domain.Performance{
				"char-1": {PlayerStats: domain.PlayerStats{Kills: domain.StatValuePair{Value: 15, Present: true}, Deaths: domain.StatValuePair{Value: 5, Present: true}, Standing: domain.StatValuePair{Value: 0, Present: true}}},
				"char-2": {PlayerStats: domain.PlayerStats{Kills: domain.StatValuePair{Value: 12, Present: true}, Deaths: domain.StatValuePair{Value: 6, Present: true}, Standing: domain.StatValuePair{Value: 0, Present: true}}},
			},
		})
	}
	aggs = append(aggs, domain.Aggregate{
		ID:         "agg-fallback-1",
		ActivityID: "act-fallback-1",
		SnapshotLinks: map[string]domain.SnapshotLink{
			"char-3": {CharacterID: "char-3", SnapshotID: "snap-f1"},
		},
		Performance: map[string]domain.Performance{
			"char-3": {PlayerStats: domain.PlayerStats{Kills: domain.StatValuePair{Value: 20, Present: true}, Deaths: domain.StatValuePair{Value: 4, Present: true}, Standing: domain.StatValuePair{Value: 0, Present: true}}},
		},
	})

	snaps := &fakeSnapshotService{
		byID: map[string]*domain.CharacterSnapshot{
			"snap-p1": {ID: "snap-p1", UserID: "user-shared", CharacterID: "char-1", CreatedAt: now},
			"snap-p2": {ID: "snap-p2", UserID: "user-shared", CharacterID: "char-2", CreatedAt: now},
			"snap-f1": {ID: "snap-f1", UserID: "lookup-fallback", CharacterID: "char-3", CreatedAt: now},
		},
		recent: []domain.CharacterSnapshot{
			{ID: "snap-recent", UserID: "user-recent", CreatedAt: now},
		},
	}
	users := &fakeUserReader{
		users: map[string]domain.User{
			"user-shared": {
				ID:          "user-shared",
				DisplayName: "Guardian#1234",
				Characters: []domain.Character{
					{ID: "char-1", Class: "Hunter"},
					{ID: "char-2", Class: "Warlock"},
					{ID: "char-3", Class: "Titan"},
				},
			},
			"lookup-fallback": {ID: "user-fallback", Characters: []domain.Character{{ID: "char-3", Class: "Titan"}}},
			"user-recent":     {ID: "user-recent"},
		},
	}

	svc := NewService(nil, &fakeAggregateReader{aggs: aggs}, snaps, users, nil)
	featured, err := svc.GetFeaturedLoadouts(context.Background(), 3, "")
	if err != nil {
		t.Fatalf("GetFeaturedLoadouts failed: %v", err)
	}
	if len(featured) != 3 {
		t.Fatalf("expected two ranked loadouts and one recent fallback, got %d", len(featured))
	}
	if snaps.getHits.Load() != 0 {
		t.Fatalf("expected 0 single-doc Get calls, got %d", snaps.getHits.Load())
	}
	if snaps.getByIDsHits.Load() != 2 {
		t.Fatalf("expected 2 batched GetByIDs calls (primary + fallback), got %d", snaps.getByIDsHits.Load())
	}
	wantBatches := [][]string{{"user-shared", "lookup-fallback"}, {"user-recent"}}
	if !slices.EqualFunc(users.batches, wantBatches, slices.Equal[[]string]) {
		t.Fatalf("expected ranked and recent owner batches %v, got %v", wantBatches, users.batches)
	}
	if featured[0].User.ID != "user-fallback" || featured[1].User.DisplayName != "Guardian#1234" ||
		featured[2].User.ID != "user-recent" || featured[2].Stats.Kills.Present {
		t.Fatalf("unexpected featured loadouts: %+v", featured)
	}
}

func TestGetFeaturedLoadoutsHonorsCountDuringClassSelection(t *testing.T) {
	snaps := &fakeSnapshotService{byID: map[string]*domain.CharacterSnapshot{
		"titan":   {ID: "titan", CharacterID: "titan", UserID: "owner-titan"},
		"hunter":  {ID: "hunter", CharacterID: "hunter", UserID: "owner-hunter"},
		"warlock": {ID: "warlock", CharacterID: "warlock", UserID: "owner-warlock"},
	}}
	users := &fakeUserReader{users: map[string]domain.User{
		"owner-titan":   {ID: "owner-titan", Characters: []domain.Character{{ID: "titan", Class: "Titan"}}},
		"owner-hunter":  {ID: "owner-hunter", Characters: []domain.Character{{ID: "hunter", Class: "Hunter"}}},
		"owner-warlock": {ID: "owner-warlock", Characters: []domain.Character{{ID: "warlock", Class: "Warlock"}}},
	}}
	aggregates := &fakeAggregateReader{aggs: []domain.Aggregate{{
		SnapshotLinks: map[string]domain.SnapshotLink{
			"titan":   {SnapshotID: "titan"},
			"hunter":  {SnapshotID: "hunter"},
			"warlock": {SnapshotID: "warlock"},
		},
	}}}
	service := NewService(nil, aggregates, snaps, users, nil)

	for _, count := range []int{1, 2, 3} {
		items, err := service.GetFeaturedLoadouts(t.Context(), count, "")
		if err != nil || len(items) != count {
			t.Fatalf("count=%d: got %d featured loadouts, err=%v", count, len(items), err)
		}
	}
}

func TestFeaturedClassUsesSubclassFallback(t *testing.T) {
	tests := []struct {
		class    string
		subclass string
		want     string
	}{
		{subclass: "Arcstrider", want: featuredClassHunter},
		{subclass: "Sunbreaker", want: featuredClassTitan},
		{subclass: "Shadebinder", want: featuredClassWarlock},
		{class: "WARLOCK", subclass: "Prismatic", want: featuredClassWarlock},
		{subclass: "Prismatic", want: featuredClassOther},
	}
	for _, test := range tests {
		if got := determineClass(test.class, test.subclass); got != test.want {
			t.Errorf("determineClass(%q, %q) = %q, want %q", test.class, test.subclass, got, test.want)
		}
	}
}
