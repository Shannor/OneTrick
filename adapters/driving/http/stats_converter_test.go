package httpadapter

import (
	"errors"
	"oneTrick/api"
	"oneTrick/core/domain"
	"oneTrick/core/stats"
	"testing"
	"time"
)

func TestToAPIGetSnapshotsManifestFailure(t *testing.T) {
	response := ToAPIGetSnapshotsError(t.Context(), errors.Join(stats.ErrLibraryManifestUnavailable, errors.New("private store details")))
	if body, ok := response.(api.GetSnapshots503JSONResponse); !ok || body.Message != "Loadout gear metadata is temporarily unavailable. Retry the request." {
		t.Fatalf("expected a public retryable response, got %#v", response)
	}
}

func TestToSimilarSnapshotsParams(t *testing.T) {
	t.Run("defaults includeStats to true and tier to all when omitted", func(t *testing.T) {
		got := ToSimilarSnapshotsParams(api.GetSimilarSnapshotsRequestObject{
			SnapshotID: "snap-1",
		})

		if got.SnapshotID != "snap-1" {
			t.Fatalf("SnapshotID = %q, want snap-1", got.SnapshotID)
		}
		if !got.IncludeStats {
			t.Fatalf("IncludeStats = false, want true")
		}
		if got.Tier != stats.SimilarTierAll {
			t.Fatalf("Tier = %q, want %q", got.Tier, stats.SimilarTierAll)
		}
		if got.GameMode != "" {
			t.Fatalf("GameMode = %q, want empty", got.GameMode)
		}
	})

	t.Run("maps explicit includeStats=false, tier=high, and gameMode", func(t *testing.T) {
		includeStats := false
		tier := api.SimilarTierFilterHigh
		gameMode := api.GameModeTrials

		got := ToSimilarSnapshotsParams(api.GetSimilarSnapshotsRequestObject{
			SnapshotID: "snap-2",
			Params: api.GetSimilarSnapshotsParams{
				IncludeStats: &includeStats,
				Tier:         &tier,
				GameMode:     &gameMode,
			},
		})

		if got.SnapshotID != "snap-2" {
			t.Fatalf("SnapshotID = %q, want snap-2", got.SnapshotID)
		}
		if got.IncludeStats {
			t.Fatalf("IncludeStats = true, want false")
		}
		if got.Tier != stats.SimilarTierHigh {
			t.Fatalf("Tier = %q, want %q", got.Tier, stats.SimilarTierHigh)
		}
		if got.GameMode != string(api.GameModeTrials) {
			t.Fatalf("GameMode = %q, want %q", got.GameMode, api.GameModeTrials)
		}
	})
}

func TestToAPISimilarSnapshotsResponse(t *testing.T) {
	target := domain.CharacterSnapshot{ID: "snap-1", Name: "Trials Hawkmoon"}

	t.Run("normalizes nil items to empty slice and leaves nil stats/counts as nil pointers", func(t *testing.T) {
		got := ToAPISimilarSnapshotsResponse(target, nil, nil, nil)
		if got.Target.ID != "snap-1" {
			t.Fatalf("Target.ID = %q, want snap-1", got.Target.ID)
		}
		if got.Items == nil || len(got.Items) != 0 {
			t.Fatalf("expected non-nil empty Items slice, got %v", got.Items)
		}
		if got.Stats != nil || got.Count != nil {
			t.Fatalf("expected nil Stats and Count pointers, got stats=%v count=%v", got.Stats, got.Count)
		}
	})

	t.Run("wraps non-nil stats and counts maps for OpenAPI response", func(t *testing.T) {
		statsMap := map[string]domain.PlayerStats{
			"snap-1": {KD: domain.StatValuePair{Value: 1.75, Present: true}},
		}
		countsMap := map[string]int{"snap-1": 4}

		got := ToAPISimilarSnapshotsResponse(target, []stats.SimilarSnapshot{
			{
				Snapshot: domain.CharacterSnapshot{ID: "snap-2"},
				Tier:     stats.SimilarityBase,
				WeaponTraits: stats.WeaponTraitComparison{
					Kinetic: stats.SlotComparison{
						Available: true,
						Match:     false,
						Added:     []stats.PerkDiff{{Hash: 99, Name: "Keep Away", Icon: "https://www.bungie.net/k.png"}},
					},
				},
				ArmorSets: stats.ArmorSetComparison{
					Available:  true,
					BonusMatch: true,
					PieceMatch: false,
					TargetSets: []stats.ArmorSetBonusSummary{{SetHash: 1000, SetName: "Set A", PieceCount: 2}},
				},
				Subclass: stats.SubclassComparison{
					Super: stats.SlotComparison{Available: true, Match: true},
				},
				ArmorMods: stats.ArmorModComparison{
					Helmet:    stats.SlotComparison{Available: true, Match: true},
					Gauntlets: stats.SlotComparison{Available: true, Match: true},
					Chest:     stats.SlotComparison{Available: true, Match: true},
					Legs: stats.SlotComparison{
						Available: true,
						Match:     false,
						Removed:   []stats.PerkDiff{{Hash: 3775916472, Name: "Solar Holster", Icon: "https://www.bungie.net/solar.png"}},
						Added:     []stats.PerkDiff{{Hash: 4294909663, Name: "Arc Holster", Icon: "https://www.bungie.net/arc.png"}},
					},
					ClassItem: stats.SlotComparison{Available: false},
				},
			},
		}, statsMap, countsMap)
		if got.Stats == nil || *(*got.Stats)["snap-1"].Kd.Value != 1.75 {
			t.Fatalf("unexpected Stats pointer: %+v", got.Stats)
		}
		if got.Count == nil || (*got.Count)["snap-1"] != 4 {
			t.Fatalf("unexpected Count pointer: %+v", got.Count)
		}
		if len(got.Items) != 1 || got.Items[0].WeaponTraits == nil || got.Items[0].ArmorSets == nil || got.Items[0].Subclass == nil || got.Items[0].ArmorMods == nil {
			t.Fatalf("expected structured v2 comparisons on item, got %+v", got.Items)
		}
		if got.Items[0].WeaponTraits.Kinetic.Added == nil || (*got.Items[0].WeaponTraits.Kinetic.Added)[0].Hash != 99 {
			t.Fatalf("unexpected kinetic added trait: %+v", got.Items[0].WeaponTraits.Kinetic.Added)
		}
		if !got.Items[0].ArmorSets.BonusMatch || got.Items[0].ArmorSets.PieceMatch {
			t.Fatalf("unexpected armor set comparison: %+v", got.Items[0].ArmorSets)
		}
		if got.Items[0].ArmorMods.Legs.Removed == nil || (*got.Items[0].ArmorMods.Legs.Removed)[0].Name != "Solar Holster" {
			t.Fatalf("unexpected legs removed armor mod: %+v", got.Items[0].ArmorMods.Legs.Removed)
		}
		if got.Items[0].ArmorMods.Legs.Added == nil || (*got.Items[0].ArmorMods.Legs.Added)[0].Name != "Arc Holster" {
			t.Fatalf("unexpected legs added armor mod: %+v", got.Items[0].ArmorMods.Legs.Added)
		}
		if got.Items[0].ArmorMods.ClassItem.Available {
			t.Fatalf("expected class item armor mods unavailable, got %+v", got.Items[0].ArmorMods.ClassItem)
		}
	})
}

func TestToAPIGetSnapshotSessionsResponseAndErrors(t *testing.T) {
	resp := ToAPIGetSnapshotSessionsResponse(stats.LoadoutSessionsResult{
		Items: []domain.Session{{ID: "ses-1", Status: domain.SessionStatusPending}},
		LoadoutStats: map[string]stats.LoadoutSessionStats{
			"ses-1": {MatchesPlayed: 3, Wins: 2, Losses: 1, Kills: 20, Deaths: 10, Assists: 5, KDRatio: 2.0, WinRate: 0.67},
		},
	})
	if len(resp.Items) != 1 || resp.Items[0].ID != "ses-1" {
		t.Fatalf("unexpected items: %+v", resp.Items)
	}
	st := resp.LoadoutStats["ses-1"]
	if st.MatchesPlayed != 3 || st.Wins != 2 || st.Losses != 1 || st.KdRatio != 2.0 || st.WinRate != 0.67 {
		t.Fatalf("unexpected loadoutStats: %+v", st)
	}

	empty := ToAPIGetSnapshotSessionsResponse(stats.LoadoutSessionsResult{})
	if empty.Items == nil || len(empty.Items) != 0 || empty.LoadoutStats == nil || len(empty.LoadoutStats) != 0 {
		t.Fatalf("expected non-nil empty items and loadoutStats, got %+v", empty)
	}

	if _, ok := ToAPIGetSnapshotSessionsError(t.Context(), stats.ErrInvalidGameMode).(api.GetSnapshotSessions400JSONResponse); !ok {
		t.Fatalf("expected 400 response for ErrInvalidGameMode")
	}
	if _, ok := ToAPIGetSnapshotSessionsError(t.Context(), domain.ErrSnapshotNotFound).(api.GetSnapshotSessions404JSONResponse); !ok {
		t.Fatalf("expected 404 response for ErrSnapshotNotFound")
	}
	if _, ok := ToAPIGetSnapshotSessionsError(t.Context(), errors.New("boom")).(api.GetSnapshotSessions500JSONResponse); !ok {
		t.Fatalf("expected 500 response for unexpected error")
	}
}

func TestToAPISnapshotsResponseIncludesMergedGroupCount(t *testing.T) {
	got := ToAPISnapshotsResponse(stats.SnapshotsWithMetricsResult{
		Items:                []domain.CharacterSnapshot{},
		TotalCount:           2,
		UnfilteredTotalCount: 2,
		MergedGroupCount:     1,
	})
	if got.MergedGroupCount == nil || *got.MergedGroupCount != 1 {
		t.Fatalf("MergedGroupCount = %v, want 1", got.MergedGroupCount)
	}

	zero := ToAPISnapshotsResponse(stats.SnapshotsWithMetricsResult{Items: []domain.CharacterSnapshot{}})
	if zero.MergedGroupCount == nil || *zero.MergedGroupCount != 0 {
		t.Fatalf("MergedGroupCount = %v, want 0", zero.MergedGroupCount)
	}
}

func TestToAPIMergedLoadoutsResponseAndErrors(t *testing.T) {
	params := ToMergedLoadoutsParams(api.GetMergedLoadoutsRequestObject{
		UserID:      "user-1",
		CharacterID: "12345",
	})
	if params.UserID != "user-1" || params.CharacterID != "12345" {
		t.Fatalf("unexpected params: %+v", params)
	}

	mergedAt := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	lastPlayed := mergedAt.Add(time.Hour)
	resp := ToAPIMergedLoadoutsResponse(stats.MergedLoadoutsResult{
		Groups: []stats.MergedLoadoutGroup{
			{
				Primary:                domain.CharacterSnapshot{ID: "snap-b"},
				PrimaryLifetimeMatches: 3,
				TotalBoundMatches:      7,
				HasPostMergeActivity:   true,
				HasOutpacingSource:     true,
				Sources: []stats.MergedLoadoutSource{
					{
						Snapshot:                     domain.CharacterSnapshot{ID: "snap-a"},
						MergedAt:                     new(mergedAt),
						SourcePostMergeMatches:       4,
						SourcePostMergeLastPlayedAt:  new(lastPlayed),
						PrimaryPostMergeMatches:      1,
						PrimaryPostMergeLastPlayedAt: new(lastPlayed),
						OutpacingPrimary:             true,
						SourceLifetimeMatches:        4,
						PrimaryLifetimeMatches:       3,
						ExoticArmorMatch:             false,
						PowerWeaponMatch:             true,
						ArmorSetBonusMatch:           true,
						StatDiffs:                    map[string]int{"Recovery": 10},
						WeaponTraits: stats.WeaponTraitComparison{
							Kinetic: stats.SlotComparison{Available: true, Match: false},
						},
						ArmorSets: stats.ArmorSetComparison{Available: true, BonusMatch: true, PieceMatch: true},
						Subclass:  stats.SubclassComparison{Super: stats.SlotComparison{Available: true, Match: true}},
					},
				},
			},
		},
	})
	if resp.Headers.CacheControl != "private, no-store" {
		t.Fatalf("Cache-Control = %q, want private, no-store", resp.Headers.CacheControl)
	}
	if len(resp.Body.Groups) != 1 || resp.Body.Groups[0].Primary.ID != "snap-b" || len(resp.Body.Groups[0].Sources) != 1 {
		t.Fatalf("unexpected groups payload: %+v", resp.Body)
	}
	src := resp.Body.Groups[0].Sources[0]
	if !src.OutpacingPrimary || src.SourcePostMergeMatches != 4 || src.PrimaryPostMergeMatches != 1 || src.WeaponTraits == nil || src.ArmorSets == nil || src.Subclass == nil {
		t.Fatalf("unexpected source payload: %+v", src)
	}

	empty := ToAPIMergedLoadoutsResponse(stats.MergedLoadoutsResult{})
	if empty.Body.Groups == nil || len(empty.Body.Groups) != 0 {
		t.Fatalf("expected non-nil empty groups slice, got %+v", empty.Body.Groups)
	}

	if _, ok := ToAPIMergedLoadoutsError(t.Context(), domain.ErrInvalidCredentials).(api.GetMergedLoadouts401JSONResponse); !ok {
		t.Fatalf("expected 401 for ErrInvalidCredentials")
	}
	if _, ok := ToAPIMergedLoadoutsError(t.Context(), stats.ErrMergedLoadoutsForbidden).(api.GetMergedLoadouts403JSONResponse); !ok {
		t.Fatalf("expected 403 for ErrMergedLoadoutsForbidden")
	}
	if _, ok := ToAPIMergedLoadoutsError(t.Context(), domain.ErrDestinyCharacterNotFound).(api.GetMergedLoadouts404JSONResponse); !ok {
		t.Fatalf("expected 404 for ErrDestinyCharacterNotFound")
	}
	if _, ok := ToAPIMergedLoadoutsError(t.Context(), stats.ErrCharacterIDRequired).(api.GetMergedLoadouts400JSONResponse); !ok {
		t.Fatalf("expected 400 for ErrCharacterIDRequired")
	}
	if _, ok := ToAPIMergedLoadoutsError(t.Context(), errors.New("boom")).(api.GetMergedLoadouts500JSONResponse); !ok {
		t.Fatalf("expected 500 for unexpected error")
	}
}
