package baseline

import (
	"oneTrick/core/domain"
	"oneTrick/set"
	"time"
)

type Outcome uint8

const (
	Unknown Outcome = iota
	Win
	Loss
)

type Match struct {
	ID       string
	PlayedAt time.Time
	Kills    int
	Deaths   int
	Outcome  Outcome
}

type Report struct {
	WindowStart        time.Time
	OldestMatchAt      time.Time
	NewestMatchAt      time.Time
	ComputedAt         time.Time
	RefreshAvailableAt time.Time
	Overall            Stats
}

type Stats struct {
	MatchesPlayed int
	KD            float64
	WinRate       float64
}

func summarize(matches []Match, start, now time.Time) Report {
	report := Report{WindowStart: start, ComputedAt: now, RefreshAvailableAt: now.Add(refreshCooldown)}
	seen := set.New[string]()
	var kills, deaths, wins, decided int
	for _, match := range matches[:min(len(matches), MatchLimit)] {
		if match.PlayedAt.Before(start) || match.PlayedAt.After(now) || match.ID == "" || seen.Contains(match.ID) {
			continue
		}
		seen.Add(match.ID)
		if report.OldestMatchAt.IsZero() || match.PlayedAt.Before(report.OldestMatchAt) {
			report.OldestMatchAt = match.PlayedAt
		}
		if match.PlayedAt.After(report.NewestMatchAt) {
			report.NewestMatchAt = match.PlayedAt
		}
		kills += match.Kills
		deaths += match.Deaths
		switch match.Outcome {
		case Win:
			wins++
			decided++
		case Loss:
			decided++
		}
	}
	report.Overall = Stats{
		MatchesPlayed: seen.Size(),
		KD:            domain.KillDeathRatio(kills, deaths),
		WinRate:       float64(wins) / float64(max(1, decided)),
	}
	return report
}
