package httpadapter

import (
	"errors"
	"oneTrick/api"
	"oneTrick/core/domain"
	"oneTrick/core/stats"
	"testing"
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
			},
		}, statsMap, countsMap)
		if got.Stats == nil || *(*got.Stats)["snap-1"].Kd.Value != 1.75 {
			t.Fatalf("unexpected Stats pointer: %+v", got.Stats)
		}
		if got.Count == nil || (*got.Count)["snap-1"] != 4 {
			t.Fatalf("unexpected Count pointer: %+v", got.Count)
		}
		if len(got.Items) != 1 || got.Items[0].WeaponTraits == nil || got.Items[0].ArmorSets == nil || got.Items[0].Subclass == nil {
			t.Fatalf("expected structured v2 comparisons on item, got %+v", got.Items)
		}
		if got.Items[0].WeaponTraits.Kinetic.Added == nil || (*got.Items[0].WeaponTraits.Kinetic.Added)[0].Hash != 99 {
			t.Fatalf("unexpected kinetic added trait: %+v", got.Items[0].WeaponTraits.Kinetic.Added)
		}
		if !got.Items[0].ArmorSets.BonusMatch || got.Items[0].ArmorSets.PieceMatch {
			t.Fatalf("unexpected armor set comparison: %+v", got.Items[0].ArmorSets)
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
