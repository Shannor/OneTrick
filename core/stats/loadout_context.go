package stats

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"oneTrick/core/domain"
	"oneTrick/core/gamemode"
)

type ComparisonMatch struct {
	CharacterMatchStat
	Period          time.Time
	Map             string
	ModeName        string
	ActivityName    string
	GameMode        string
	FireteamContext domain.FireteamContext
}

type ComparisonContext struct {
	SnapshotID      string
	Map             string
	GameMode        string
	FireteamContext domain.FireteamContext
}

type ComparisonSplit struct {
	ComparisonContext
	SnapshotMatchTotals
}

type ComparisonDay struct {
	ComparisonSplit
	Day time.Time
}

type comparisonDayKey struct {
	ComparisonContext
	Day time.Time
}

func (s *Service) contextualComparison(ctx context.Context, result LoadoutComparison, characterID, gameMode string, includeTrend bool) (LoadoutComparison, error) {
	result.Splits = make([]ComparisonSplit, 0)
	var byDay map[comparisonDayKey]SnapshotMatchTotals
	if includeTrend {
		result.DailySplits = make([]ComparisonDay, 0)
		byDay = make(map[comparisonDayKey]SnapshotMatchTotals)
	}
	if len(result.Items) == 0 {
		return result, nil
	}
	if s.store == nil {
		return LoadoutComparison{}, errStatsStoreMissing
	}
	activeIDs := make([]string, 0, len(result.Items))
	totals := make(map[string]SnapshotMatchTotals, len(result.Items))
	for _, item := range result.Items {
		id := item.Snapshot.ID
		activeIDs = append(activeIDs, id)
		totals[id] = SnapshotMatchTotals{}
	}

	byContext := make(map[ComparisonContext]SnapshotMatchTotals)
	err := s.store.StreamComparisonMatches(ctx, characterID, activeIDs, func(match ComparisonMatch) {
		total, selected := totals[match.SnapshotID]
		mode := gamemode.ResolveName(match.GameMode, match.ModeName, match.ActivityName)
		if !selected || gameMode != "" && mode != gameMode {
			return
		}
		fireteam := match.FireteamContext
		if !fireteam.Known() {
			fireteam = domain.FireteamUnknown
		}
		key := ComparisonContext{
			SnapshotID:      match.SnapshotID,
			Map:             strings.TrimSpace(match.Map),
			GameMode:        mode,
			FireteamContext: fireteam,
		}
		byContext[key] = byContext[key].WithMatch(match.CharacterMatchStat)
		if includeTrend && !match.Period.IsZero() {
			day := comparisonDayKey{ComparisonContext: key, Day: match.Period.UTC().Truncate(24 * time.Hour)}
			byDay[day] = byDay[day].WithMatch(match.CharacterMatchStat)
		}
		totals[match.SnapshotID] = total.WithMatch(match.CharacterMatchStat)
	})
	if err != nil {
		return LoadoutComparison{}, fmt.Errorf("read comparison match context: %w", err)
	}
	for _, key := range slices.SortedFunc(maps.Keys(byContext), compareComparisonContexts) {
		result.Splits = append(result.Splits, ComparisonSplit{key, byContext[key]})
	}
	for _, key := range slices.SortedFunc(maps.Keys(byDay), compareComparisonDays) {
		result.DailySplits = append(result.DailySplits, ComparisonDay{
			ComparisonSplit: ComparisonSplit{key.ComparisonContext, byDay[key]},
			Day:             key.Day,
		})
	}
	result.Items = withComparisonTotals(result.Items, totals)
	return result, nil
}

func compareComparisonDays(a, b comparisonDayKey) int {
	if order := a.Day.Compare(b.Day); order != 0 {
		return order
	}
	return compareComparisonContexts(a.ComparisonContext, b.ComparisonContext)
}

func compareComparisonContexts(a, b ComparisonContext) int {
	return cmp.Or(
		cmp.Compare(a.GameMode, b.GameMode),
		cmp.Compare(a.Map, b.Map),
		cmp.Compare(a.FireteamContext, b.FireteamContext),
		cmp.Compare(a.SnapshotID, b.SnapshotID),
	)
}

func withComparisonTotals(items []ComparedLoadout, totals map[string]SnapshotMatchTotals) []ComparedLoadout {
	results := slices.Clone(items)
	for i, item := range results {
		total := totals[item.Snapshot.ID]
		results[i].MatchesPlayed = total.Games
		results[i].KD = getKD(total.Kills, total.Deaths)
		results[i].WinRate = getKD(total.Wins, total.Games)
	}
	return results
}
