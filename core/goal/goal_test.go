package goal

import (
	"errors"
	"math"
	"slices"
	"testing"
	"time"
)

func TestRollingStatsUseNewestWindow(t *testing.T) {
	matches := []Match{
		{Kills: 12, Deaths: 3, Outcome: Win},
		{Kills: 0, Deaths: 7, Outcome: Unknown},
		{Kills: 100, Deaths: 1, Outcome: Loss},
	}
	if got := evaluate(matches, RollingKD, 2); got != (Progress{MatchesPlayed: 2, DecidedMatches: 1, Value: 1.2, HasValue: true}) {
		t.Fatalf("K/D progress = %+v", got)
	}
	if got := evaluate(matches, RollingWinRate, 2); got != (Progress{MatchesPlayed: 2, DecidedMatches: 1, Value: 1, HasValue: true}) {
		t.Fatalf("win rate progress = %+v", got)
	}
	if got := evaluate(matches[1:2], RollingWinRate, 1); got.HasValue {
		t.Fatalf("undecided match returned a win rate: %+v", got)
	}
	if got := evaluate([]Match{{Kills: 7}}, RollingKD, 1); got.Value != 7 || !got.HasValue {
		t.Fatalf("zero-death K/D = %+v", got)
	}
}

func TestStarterSuggestionsUseTheNewestFullTrackedWindow(t *testing.T) {
	cached := Baseline{KD: 1.95, WinRate: .8, MatchesPlayed: 50}
	matches := make([]Match, DefaultWindow+1)
	for i := range DefaultWindow {
		matches[i] = Match{Kills: 3, Deaths: 4, Outcome: Loss}
		if i < 12 {
			matches[i].Outcome = Win
		}
	}
	matches[DefaultWindow] = Match{Kills: 100, Deaths: 1, Outcome: Win}
	want := []Suggestion{
		{Type: RollingKD, Target: .85, Window: DefaultWindow, BaselineValue: .75},
		{Type: RollingWinRate, Target: .65, Window: DefaultWindow, BaselineValue: .6},
	}
	if got := suggestions(cached, matches); !slices.Equal(got, want) {
		t.Fatalf("full tracked window = %+v, want %+v", got, want)
	}

	for i := range DefaultWindow {
		matches[i].Outcome = Unknown
	}
	want[1] = Suggestion{Type: RollingWinRate, Target: .85, Window: DefaultWindow, BaselineValue: .8}
	if got := suggestions(cached, matches); !slices.Equal(got, want) {
		t.Fatalf("tracked window without decided matches = %+v, want %+v", got, want)
	}
}

func TestStarterSuggestionsFallBackWhenTheTrackedWindowIsIncomplete(t *testing.T) {
	matches := []Match{{Kills: 2, Deaths: 8, Outcome: Loss}}
	got := suggestions(Baseline{KD: 1.75, WinRate: 0.74, MatchesPlayed: 50}, matches)
	if len(got) != 2 || got[0] != (Suggestion{RollingKD, 1.85, DefaultWindow, 1.75}) ||
		got[1] != (Suggestion{RollingWinRate, .79, DefaultWindow, .74}) {
		t.Fatalf("baseline suggestions = %+v", got)
	}
	got = suggestions(Baseline{}, matches)
	if len(got) != 2 || got[0].BaselineValue != 0.25 || got[1].BaselineValue != 0 {
		t.Fatalf("tracked-match suggestions = %+v", got)
	}
	got = suggestions(Baseline{WinRate: 1, MatchesPlayed: 1}, nil)
	if len(got) != 1 || got[0].Type != RollingKD {
		t.Fatalf("perfect win rate generated another target: %+v", got)
	}
	if got = suggestions(Baseline{}, nil); len(got) != 0 {
		t.Fatalf("empty sample generated targets: %+v", got)
	}
}

func TestGoalUpdatesValidateMetricAndPreserveClosedGoals(t *testing.T) {
	now := time.Now()
	active := Goal{Type: RollingWinRate, Status: Active, Target: .75, Revision: 1}
	for _, target := range []float64{0, 1.1, math.NaN(), math.Inf(1)} {
		if _, err := active.WithUpdate(UpdateInput{Target: target, SetTarget: true}, now); !errors.Is(err, ErrInvalid) {
			t.Errorf("target %v gave %v", target, err)
		}
	}
	replay, err := active.WithUpdate(UpdateInput{Target: .75, SetTarget: true}, now)
	if err != nil || replay != active {
		t.Fatalf("unchanged target modified the active goal: %+v, %v", replay, err)
	}
	abandoned, err := active.WithUpdate(UpdateInput{Abandon: true}, now)
	if err != nil || abandoned.Status != Abandoned || abandoned.Revision != 2 {
		t.Fatalf("abandon = %+v, %v", abandoned, err)
	}
	if _, err := abandoned.WithUpdate(UpdateInput{Target: .8, SetTarget: true}, now); !errors.Is(err, ErrClosed) {
		t.Fatalf("update of abandoned goal = %v", err)
	}
}

func TestCompletionUsesUnroundedKD(t *testing.T) {
	now := time.Now()
	item := Goal{ID: "kd", Type: RollingKD, Target: 1, Window: 1, UpdatedAt: now.Add(-time.Minute)}
	match := Match{PlayedAt: now, Kills: 249, Deaths: 250}
	if got := evaluate([]Match{match}, RollingKD, 1); got.Value != .996 {
		t.Fatalf("progress lost its precision: %+v", got)
	}
	if completion, ok := firstCompletion(item, []Match{match}, now, now); ok {
		t.Fatalf("below-target K/D completed the goal: %+v", completion)
	}
	match.Kills = 250
	if completion, ok := firstCompletion(item, []Match{match}, now, now); !ok || completion.Progress.Value != 1 {
		t.Fatalf("exact target failed to complete the goal: %+v, %v", completion, ok)
	}
}
