package baseline

import (
	"cmp"
	"maps"
	"math"
	"oneTrick/core/domain"
	"oneTrick/set"
	"slices"
	"time"
)

const (
	ThreePlayerTeam = 3
	SixPlayerTeam   = 6

	minMapDecisions      = 3
	maxRankedMaps        = 3
	maxRankedWeapons     = 5
	goalMatchWindow      = 20
	kdGoalIncrement      = 0.1
	winRateGoalIncrement = 0.05

	GoalRollingKD      = "rolling_kd"
	GoalRollingWinRate = "rolling_win_rate"
	GoalCompRank       = "comp_rank"
	GoalTrackedMatches = "tracked_matches"
)

type Outcome uint8

const (
	Unknown Outcome = iota
	Win
	Loss
)

type Match struct {
	ID            string
	PlayedAt      time.Time
	MapHash       int64
	MapName       string
	TeamSize      int
	Kills         int
	Deaths        int
	Assists       int
	SecondsPlayed int
	Outcome       Outcome
}

type HistoryPage struct {
	Matches []Match
	Oldest  time.Time
	Count   int
}

type Item struct {
	Hash            int64
	Name            string
	IconURL         string
	WeaponType      string
	TierType        int
	RoundsPerMinute int
}

type WeaponHistory struct {
	Item           Item
	Kills          int
	PrecisionKills int
}

type Profile struct {
	CompRank         domain.CompRankSnapshot
	HasCompRank      bool
	NextRankPoints   int
	NextRankDivision string
	EquippedWeapons  []Item
	Subclass         Item
}

type Report struct {
	WindowStart        time.Time
	ComputedAt         time.Time
	RefreshAvailableAt time.Time
	Overall            Stats
	ThreeVsThree       Stats
	SixVsSix           Stats
	OtherMatches       int
	StrongestMaps      []MapStats
	ProblemMaps        []MapStats
	TopWeapons         []WeaponStats
	TopWeaponTypes     []WeaponTypeStats
	Profile            Profile
	StarterGoals       []Goal
}

type Stats struct {
	MatchesPlayed int
	Wins          int
	Losses        int
	Kills         int
	Deaths        int
	Assists       int
	SecondsPlayed int
	KD            float64
	KDA           float64
	WinRate       float64
}

type MapStats struct {
	Hash  int64
	Name  string
	Stats Stats
}

type WeaponStats struct {
	Item           Item
	Kills          int
	KillShare      float64
	PrecisionKills int
	PrecisionRate  float64
}

type WeaponTypeStats struct {
	RoundsPerMinute int
	Name            string
	Kills           int
	KillShare       float64
	PrecisionKills  int
	PrecisionRate   float64
}

type Goal struct {
	Type        string
	Target      float64
	MatchWindow int
	MapHash     int64
	Division    string
}

func summarize(matches []Match, weapons []WeaponHistory, profile Profile, start, now time.Time) Report {
	report := Report{WindowStart: start, ComputedAt: now, RefreshAvailableAt: now.Add(refreshCooldown), Profile: profile}
	seen := set.New[string]()
	byMap := make(map[int64]MapStats)
	for _, match := range matches {
		if match.PlayedAt.Before(start) || match.PlayedAt.After(now) || match.ID == "" || seen.Contains(match.ID) {
			continue
		}
		seen.Add(match.ID)
		report.Overall = report.Overall.withMatch(match)
		switch match.TeamSize {
		case ThreePlayerTeam:
			report.ThreeVsThree = report.ThreeVsThree.withMatch(match)
		case SixPlayerTeam:
			report.SixVsSix = report.SixVsSix.withMatch(match)
		default:
			report.OtherMatches++
		}
		if match.MapHash != 0 {
			m := byMap[match.MapHash]
			m.Hash = match.MapHash
			m.Name = cmp.Or(m.Name, match.MapName)
			m.Stats = m.Stats.withMatch(match)
			byMap[match.MapHash] = m
		}
	}
	report.Overall = report.Overall.withRates()
	report.ThreeVsThree = report.ThreeVsThree.withRates()
	report.SixVsSix = report.SixVsSix.withRates()
	report.StrongestMaps, report.ProblemMaps = rankMaps(byMap)
	report.TopWeapons, report.TopWeaponTypes = rankWeapons(weapons)
	report.StarterGoals = report.suggestGoals()
	return report
}

func (s Stats) withMatch(m Match) Stats {
	s.MatchesPlayed++
	s.Kills += m.Kills
	s.Deaths += m.Deaths
	s.Assists += m.Assists
	s.SecondsPlayed += m.SecondsPlayed
	switch m.Outcome {
	case Win:
		s.Wins++
	case Loss:
		s.Losses++
	}
	return s
}

func (s Stats) withRates() Stats {
	s.KD, s.KDA = domain.KillDeathRatios(s.Kills, s.Deaths, s.Assists)
	s.WinRate = rate(s.Wins, s.Wins+s.Losses)
	return s
}

func rate(numerator, denominator int) float64 {
	return float64(numerator) / float64(max(1, denominator))
}

func compareMapPerformance(a, b MapStats) int {
	return cmp.Or(cmp.Compare(a.Stats.WinRate, b.Stats.WinRate), cmp.Compare(a.Stats.KD, b.Stats.KD))
}

func rankMaps(byMap map[int64]MapStats) ([]MapStats, []MapStats) {
	var strongest, problems []MapStats
	for m := range maps.Values(byMap) {
		if m.Stats.Wins+m.Stats.Losses < minMapDecisions {
			continue
		}
		m.Stats = m.Stats.withRates()
		if m.Stats.Wins >= m.Stats.Losses {
			strongest = append(strongest, m)
		} else {
			problems = append(problems, m)
		}
	}
	slices.SortFunc(strongest, func(a, b MapStats) int {
		return cmp.Or(compareMapPerformance(b, a), cmp.Compare(b.Stats.MatchesPlayed, a.Stats.MatchesPlayed), cmp.Compare(a.Hash, b.Hash))
	})
	slices.SortFunc(problems, func(a, b MapStats) int {
		return cmp.Or(compareMapPerformance(a, b), cmp.Compare(b.Stats.MatchesPlayed, a.Stats.MatchesPlayed), cmp.Compare(a.Hash, b.Hash))
	})
	return slices.Clone(strongest[:min(len(strongest), maxRankedMaps)]), slices.Clone(problems[:min(len(problems), maxRankedMaps)])
}

func rankWeapons(history []WeaponHistory) ([]WeaponStats, []WeaponTypeStats) {
	totalKills := 0
	items := make([]WeaponStats, 0, len(history))
	type archetype struct {
		name string
		rpm  int
	}
	types := make(map[archetype]WeaponTypeStats)
	for _, w := range history {
		if w.Kills <= 0 {
			continue
		}
		totalKills += w.Kills
		items = append(items, WeaponStats{Item: w.Item, Kills: w.Kills, PrecisionKills: w.PrecisionKills, PrecisionRate: rate(w.PrecisionKills, w.Kills)})
		if w.Item.WeaponType != "" {
			key := archetype{name: w.Item.WeaponType, rpm: w.Item.RoundsPerMinute}
			family := types[key]
			family.Name = key.name
			family.RoundsPerMinute = key.rpm
			family.Kills += w.Kills
			family.PrecisionKills += w.PrecisionKills
			types[key] = family
		}
	}
	slices.SortFunc(items, func(a, b WeaponStats) int {
		return cmp.Or(cmp.Compare(b.Kills, a.Kills), cmp.Compare(a.Item.Hash, b.Item.Hash))
	})
	items = slices.Clone(items[:min(len(items), maxRankedWeapons)])
	for i := range items {
		items[i].KillShare = rate(items[i].Kills, totalKills)
	}
	families := slices.SortedFunc(maps.Values(types), func(a, b WeaponTypeStats) int {
		return cmp.Or(cmp.Compare(b.Kills, a.Kills), cmp.Compare(a.Name, b.Name), cmp.Compare(a.RoundsPerMinute, b.RoundsPerMinute))
	})
	families = slices.Clone(families[:min(len(families), maxRankedWeapons)])
	for i := range families {
		families[i].KillShare = rate(families[i].Kills, totalKills)
		families[i].PrecisionRate = rate(families[i].PrecisionKills, families[i].Kills)
	}
	return items, families
}

func (r Report) suggestGoals() []Goal {
	goals := make([]Goal, 0, 4)
	if r.Overall.MatchesPlayed == 0 {
		goals = append(goals, Goal{Type: GoalTrackedMatches, Target: goalMatchWindow})
	} else {
		target := max(1, math.Round((r.Overall.KD+kdGoalIncrement)*100)/100)
		goals = append(goals, Goal{Type: GoalRollingKD, Target: target, MatchWindow: goalMatchWindow})
	}
	if r.Overall.Wins+r.Overall.Losses == 0 {
		goals = append(goals, Goal{Type: GoalRollingWinRate, Target: 0.5, MatchWindow: goalMatchWindow})
	} else if r.Overall.WinRate < 1 {
		target := min(1, max(0.5, math.Round((r.Overall.WinRate+winRateGoalIncrement)*100)/100))
		goals = append(goals, Goal{Type: GoalRollingWinRate, Target: target, MatchWindow: goalMatchWindow})
	} else {
		goals = append(goals, Goal{Type: GoalTrackedMatches, Target: goalMatchWindow})
	}
	if r.Profile.HasCompRank && r.Profile.NextRankPoints > r.Profile.CompRank.Points {
		goals = append(goals, Goal{Type: GoalCompRank, Target: float64(r.Profile.NextRankPoints), Division: r.Profile.NextRankDivision})
	}
	if len(r.ProblemMaps) > 0 {
		goals = append(goals, Goal{Type: GoalRollingWinRate, Target: 0.5, MatchWindow: goalMatchWindow, MapHash: r.ProblemMaps[0].Hash})
	}
	return goals
}
