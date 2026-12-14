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
	ActivityID      string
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

type ComparisonTrendMatch struct {
	ComparisonContext
	Period     time.Time
	ActivityID string
	Kills      int
	Deaths     int
	Won        bool
}

func (s *Service) contextualComparison(ctx context.Context, result LoadoutComparison, characterID, gameMode string, includeTrend bool) (LoadoutComparison, error) {
	result.Splits = make([]ComparisonSplit, 0)
	if includeTrend {
		result.TrendMatches = make([]ComparisonTrendMatch, 0)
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
			result.TrendMatches = append(result.TrendMatches, ComparisonTrendMatch{
				ComparisonContext: key,
				Period:            match.Period,
				ActivityID:        match.ActivityID,
				Kills:             match.Kills,
				Deaths:            match.Deaths,
				Won:               match.Won,
			})
		}
		totals[match.SnapshotID] = total.WithMatch(match.CharacterMatchStat)
	})
	if err != nil {
		return LoadoutComparison{}, fmt.Errorf("read comparison match context: %w", err)
	}
	for _, key := range slices.SortedFunc(maps.Keys(byContext), compareComparisonContexts) {
		result.Splits = append(result.Splits, ComparisonSplit{key, byContext[key]})
	}
	slices.SortFunc(result.TrendMatches, func(a, b ComparisonTrendMatch) int {
		return cmp.Or(a.Period.Compare(b.Period), cmp.Compare(a.ActivityID, b.ActivityID))
	})
	result.Items = withComparisonTotals(result.Items, totals)
	return result, nil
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
