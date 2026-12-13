package goal

import (
	"errors"
	"math"
	"oneTrick/core/domain"
	"time"
)

const (
	DefaultWindow  = 20
	MaxWindow      = 50
	MaxActiveGoals = 3

	suggestedKDIncrease      = 0.1
	suggestedWinRateIncrease = 0.05
)

var (
	ErrInvalid     = errors.New("invalid goal or character")
	ErrForbidden   = errors.New("only the profile owner can manage goals")
	ErrNotFound    = errors.New("character or goal not found")
	ErrActiveLimit = errors.New("active goal limit reached")
	ErrClosed      = errors.New("goal is already closed")
)

type Type string

const (
	RollingKD      Type = "rolling_kd"
	RollingWinRate Type = "rolling_win_rate"
)

type Status string

const (
	Active    Status = "active"
	Completed Status = "completed"
	Abandoned Status = "abandoned"
)

type Source string

const (
	System Source = "system"
	User   Source = "user"
)

type Key struct {
	UserID      string
	CharacterID string
}

type Baseline struct {
	KD            float64
	WinRate       float64
	MatchesPlayed int
}

type Outcome uint8

const (
	Unknown Outcome = iota
	Win
	Loss
)

type Match struct {
	PlayedAt time.Time
	Kills    int
	Deaths   int
	Outcome  Outcome
}

type Progress struct {
	MatchesPlayed  int
	DecidedMatches int
	Value          float64
	HasValue       bool
}

func (p Progress) hasStarterWindow() bool {
	return p.MatchesPlayed == DefaultWindow && p.HasValue
}

type Goal struct {
	ID            string
	Type          Type
	Target        float64
	Window        int
	Source        Source
	Status        Status
	BaselineValue float64
	HasBaseline   bool
	CreatedAt     time.Time
	UpdatedAt     time.Time
	CompletedAt   time.Time
	Revision      int
	Progress      Progress
}

type Suggestion struct {
	Type          Type
	Target        float64
	Window        int
	BaselineValue float64
}

type Overview struct {
	Goals               []Goal
	Suggestions         []Suggestion
	NeedsTrackedMatches bool
}

type CreateInput struct {
	Type      Type
	Target    float64
	SetTarget bool
	Window    int
	Source    Source
}

type UpdateInput struct {
	Target    float64
	SetTarget bool
	Abandon   bool
}

// MatchCheckpoint identifies the earliest tracked match requiring reevaluation.
type MatchCheckpoint struct {
	From    time.Time
	Version time.Time
}

type Completion struct {
	ID          string
	Revision    int
	CompletedAt time.Time
	Progress    Progress
}

func (t Type) valid() bool {
	return t == RollingKD || t == RollingWinRate
}

func (t Type) validTarget(target float64) bool {
	return t.valid() && target > 0 && !math.IsInf(target, 0) &&
		(t != RollingWinRate || target <= 1)
}

func (g Goal) WithUpdate(input UpdateInput, at time.Time) (Goal, error) {
	if g.Status != Active {
		return Goal{}, ErrClosed
	}
	if input.Abandon {
		g.Status = Abandoned
	} else {
		if !g.Type.validTarget(input.Target) {
			return Goal{}, ErrInvalid
		}
		if g.Target == input.Target {
			return g, nil
		}
		g.Target = input.Target
	}
	g.UpdatedAt = at
	g.Revision++
	return g, nil
}

func (g Goal) WithCompletion(completion Completion) Goal {
	g.Status = Completed
	g.CompletedAt = completion.CompletedAt
	g.UpdatedAt = completion.CompletedAt
	g.Progress = completion.Progress
	g.Revision++
	return g
}

func evaluate(matches []Match, kind Type, window int) Progress {
	matches = matches[:min(len(matches), window)]
	result := Progress{MatchesPlayed: len(matches)}
	var kills, deaths, wins int
	for _, match := range matches {
		kills += match.Kills
		deaths += match.Deaths
		switch match.Outcome {
		case Win:
			wins++
			result.DecidedMatches++
		case Loss:
			result.DecidedMatches++
		}
	}
	switch kind {
	case RollingKD:
		result.Value = domain.RawKillDeathRatio(kills, deaths)
		result.HasValue = result.MatchesPlayed > 0
	case RollingWinRate:
		result.Value = float64(wins) / float64(max(1, result.DecidedMatches))
		result.HasValue = result.DecidedMatches > 0
	}
	return result
}

func suggestions(baseline Baseline, matches []Match) []Suggestion {
	result := make([]Suggestion, 0, 2)
	for _, kind := range [...]Type{RollingKD, RollingWinRate} {
		if option, ok := starterSuggestion(kind, baseline, evaluate(matches, kind, DefaultWindow)); ok {
			result = append(result, option)
		}
	}
	return result
}

func starterSuggestion(kind Type, cached Baseline, progress Progress) (Suggestion, bool) {
	value, ok := progress.Value, progress.HasValue
	if !progress.hasStarterWindow() {
		value, ok = baselineValue(kind, cached, progress)
	}
	if !ok {
		return Suggestion{}, false
	}
	target := math.Round((value+suggestedKDIncrease)*100) / 100
	if kind == RollingWinRate {
		target = min(1, math.Round((value+suggestedWinRateIncrease)*100)/100)
	}
	if target <= value || !kind.validTarget(target) {
		return Suggestion{}, false
	}
	return Suggestion{Type: kind, Target: target, Window: DefaultWindow, BaselineValue: value}, true
}

func baselineValue(kind Type, cached Baseline, progress Progress) (float64, bool) {
	if cached.MatchesPlayed > 0 {
		if kind == RollingKD {
			return cached.KD, true
		}
		return cached.WinRate, true
	}
	return progress.Value, progress.HasValue
}
