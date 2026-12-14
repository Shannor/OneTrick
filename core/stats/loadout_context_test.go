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
