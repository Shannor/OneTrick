package stats

import (
	"testing"
	"time"

	"oneTrick/core/domain"
	"oneTrick/core/gamemode"
)

func TestContextualComparisonGroupsTrendByUTCDateAndContext(t *testing.T) {
	start := time.Date(2026, time.November, 9, 0, 0, 0, 0, time.UTC)
	slot := ComparisonMatch{
		CharacterMatchStat: CharacterMatchStat{SnapshotID: "rose", Kills: 4, Deaths: 2, Won: true},
		Map:                "Midtown", GameMode: gamemode.Competitive, FireteamContext: domain.FireteamSolo,
	}
	sample := func(period time.Time, queue domain.FireteamContext) ComparisonMatch {
		result := slot
		result.Period = period
		result.FireteamContext = queue
		return result
	}
	store := &fakeStatsStore{comparisonMatches: []ComparisonMatch{
		sample(start.Add(25*time.Hour), domain.FireteamSolo),
		sample(start.Add(20*time.Hour), domain.FireteamSolo),
		sample(start.Add(time.Hour), domain.FireteamSolo),
		sample(start.Add(10*time.Hour), domain.FireteamGrouped),
		slot,
	}}
	service := NewService(store, nil, nil, nil, nil)
	input := LoadoutComparison{Items: []ComparedLoadout{{Snapshot: domain.CharacterSnapshot{ID: "rose"}}}}
	result, err := service.contextualComparison(t.Context(), input, "hunter", "", true)
	if err != nil {
		t.Fatal(err)
	}
	if result.Items[0].MatchesPlayed != 5 || len(result.DailySplits) != 3 {
		t.Fatalf("unexpected totals: %+v", result)
	}
	first, second, third := result.DailySplits[0], result.DailySplits[1], result.DailySplits[2]
	if first.Day != start || first.FireteamContext != domain.FireteamGrouped || first.Games != 1 ||
		second.Day != start || second.FireteamContext != domain.FireteamSolo || second.Games != 2 ||
		second.Kills != 8 || third.Day != start.Add(24*time.Hour) || third.Games != 1 {
		t.Fatalf("unexpected dated splits: %+v", result.DailySplits)
	}
}
