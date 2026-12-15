package stats

import (
	"slices"
	"testing"
	"time"

	"oneTrick/core/domain"
	"oneTrick/core/gamemode"
)

func TestContextualComparisonReturnsOrderedIndividualMatches(t *testing.T) {
	start := time.Date(2026, time.November, 9, 0, 0, 0, 0, time.UTC)
	sample := func(id string, period time.Time, kills int, queue domain.FireteamContext) ComparisonMatch {
		return ComparisonMatch{
			CharacterMatchStat: CharacterMatchStat{SnapshotID: "rose", Kills: kills, Deaths: 2, Won: true},
			ActivityID:         id, Period: period, Map: "Midtown", GameMode: gamemode.Competitive, FireteamContext: queue,
		}
	}
	store := &fakeStatsStore{comparisonMatches: []ComparisonMatch{
		sample("401", start.AddDate(0, 1, 0), 9, domain.FireteamSolo),
		sample("302", start, 5, domain.FireteamSolo),
		sample("301", start, 3, domain.FireteamGrouped),
		sample("200", start.Add(-time.Hour), 2, domain.FireteamSolo),
		sample("100", time.Time{}, 8, domain.FireteamSolo),
	}}
	service := NewService(store, nil, nil, nil, nil)
	input := LoadoutComparison{Items: []ComparedLoadout{{Snapshot: domain.CharacterSnapshot{ID: "rose"}}}}
	result, err := service.contextualComparison(t.Context(), input, "hunter", "", true)
	if err != nil {
		t.Fatal(err)
	}
	if result.Items[0].MatchesPlayed != 5 || len(result.TrendMatches) != 4 {
		t.Fatalf("unexpected totals: %+v", result)
	}
	var kills []int
	for _, match := range result.TrendMatches {
		kills = append(kills, match.Kills)
	}
	first := result.TrendMatches[1]
	if !slices.Equal(kills, []int{2, 3, 5, 9}) ||
		first.FireteamContext != domain.FireteamGrouped || first.Map != "Midtown" ||
		first.GameMode != gamemode.Competitive || !first.Won || first.Deaths != 2 {
		t.Fatalf("unexpected match sequence: %+v", result.TrendMatches)
	}
}

func TestContextualComparisonUsesStoredGameModeOnly(t *testing.T) {
	store := &fakeStatsStore{comparisonMatches: []ComparisonMatch{
		{
			CharacterMatchStat: CharacterMatchStat{SnapshotID: "rose", Kills: 12, Deaths: 6, Won: true},
			ActivityID:         "act-trials",
			Map:                "Eventide Labs",
			GameMode:           gamemode.Trials,
			FireteamContext:    domain.FireteamSolo,
		},
		{
			CharacterMatchStat: CharacterMatchStat{SnapshotID: "heavy-swap", Kills: 10, Deaths: 5, Won: true},
			ActivityID:         "act-unclassified",
			Map:                "Eventide Labs",
			GameMode:           "",
		},
		{
			CharacterMatchStat: CharacterMatchStat{SnapshotID: "heavy-swap", Kills: 6, Deaths: 6, Won: false},
			ActivityID:         "act-non-canonical",
			Map:                "Eventide Labs",
			GameMode:           "control",
		},
	}}
	service := NewService(store, nil, nil, nil, nil)
	input := LoadoutComparison{Items: []ComparedLoadout{
		{Snapshot: domain.CharacterSnapshot{ID: "rose"}},
		{Snapshot: domain.CharacterSnapshot{ID: "heavy-swap"}},
	}}

	quickplay, err := service.contextualComparison(t.Context(), input, "hunter", gamemode.QuickPlay, false)
	if err != nil {
		t.Fatal(err)
	}
	if quickplay.Items[0].MatchesPlayed != 0 || quickplay.Items[1].MatchesPlayed != 0 || len(quickplay.Splits) != 0 {
		t.Fatalf("expected unclassified matches excluded from quickplay, got %+v", quickplay)
	}

	allModes, err := service.contextualComparison(t.Context(), input, "hunter", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if allModes.Items[0].MatchesPlayed != 1 || allModes.Items[1].MatchesPlayed != 2 {
		t.Fatalf("unexpected all-mode totals: %+v", allModes.Items)
	}
	if len(allModes.Splits) != 2 ||
		allModes.Splits[0].SnapshotID != "heavy-swap" || allModes.Splits[0].GameMode != "" || allModes.Splits[0].Games != 2 ||
		allModes.Splits[1].SnapshotID != "rose" || allModes.Splits[1].GameMode != gamemode.Trials || allModes.Splits[1].Games != 1 {
		t.Fatalf("unexpected splits: %+v", allModes.Splits)
	}
}
