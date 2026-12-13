package goal

import (
	"context"
	"errors"
	"fmt"
	"oneTrick/core/domain"
	"slices"
	"strconv"
	"strings"
	"time"

	clog "github.com/Shannor/canonical-logger"
)

type Commands interface {
	List(ctx context.Context, owner domain.User, key Key) (Overview, error)
	Create(ctx context.Context, owner domain.User, key Key, input CreateInput) (Goal, error)
	Update(ctx context.Context, owner domain.User, key Key, id string, input UpdateInput) error
	Delete(ctx context.Context, owner domain.User, key Key, id string) error
}

type Store interface {
	List(ctx context.Context, key Key) ([]Goal, error)
	ListActive(ctx context.Context, key Key) ([]Goal, error)
	Create(ctx context.Context, key Key, draft Goal) (Goal, error)
	Update(ctx context.Context, key Key, id string, input UpdateInput, at time.Time) error
	Delete(ctx context.Context, key Key, id string) error
	PendingMatches(ctx context.Context, key Key) (MatchCheckpoint, error)
	ApplyMatchCheckpoint(ctx context.Context, key Key, checkpoint MatchCheckpoint, candidates []Completion) ([]Goal, error)
}

type BaselineReader interface {
	ReadGoalBaseline(ctx context.Context, key Key, membershipID string) (Baseline, error)
}

type MatchReader interface {
	// RecentGoalMatches returns tracked matches in reverse chronological order.
	// With a nonzero from, it includes every match from that point and up to limit earlier matches.
	RecentGoalMatches(ctx context.Context, key Key, limit int, from time.Time) ([]Match, error)
}

type Service struct {
	store    Store
	baseline BaselineReader
	matches  MatchReader
}

func NewService(store Store, baseline BaselineReader, matches MatchReader) *Service {
	return &Service{store: store, baseline: baseline, matches: matches}
}

func (s *Service) List(ctx context.Context, owner domain.User, key Key) (Overview, error) {
	if err := authorize(owner, key); err != nil {
		return Overview{}, err
	}
	checkpoint, err := s.store.PendingMatches(ctx, key)
	if err != nil {
		return Overview{}, err
	}
	goals, err := s.store.List(ctx, key)
	if err != nil {
		return Overview{}, err
	}
	limit := max(activeWindow(goals), DefaultWindow)
	matches, err := s.recentMatches(ctx, key, limit, checkpoint.From)
	if err != nil {
		if slices.ContainsFunc(goals, func(item Goal) bool { return item.Status == Active }) {
			return Overview{}, err
		}
		cached, baselineErr := s.readBaseline(ctx, owner, key)
		if baselineErr != nil {
			return Overview{}, errors.Join(err, baselineErr)
		}
		if cached.MatchesPlayed <= 0 {
			return Overview{}, err
		}
		clog.WithGroupField(ctx, "goalService.list", "trackedMatchReadError", err.Error())
		// Leave the checkpoint pending so the failed match read can be retried.
		return Overview{Goals: goals, Suggestions: suggestions(cached, nil)}, nil
	}
	var cached Baseline
	// Every eligible match contributes to K/D. A win-rate sample also needs a decided match.
	if !evaluate(matches, RollingWinRate, DefaultWindow).hasStarterWindow() {
		cached, err = s.readBaseline(ctx, owner, key)
		if err != nil {
			return Overview{}, err
		}
	}
	goals, err = s.withProgress(ctx, key, goals, matches, checkpoint)
	if err != nil {
		return Overview{}, err
	}
	return Overview{
		Goals:               goals,
		Suggestions:         suggestions(cached, matches),
		NeedsTrackedMatches: cached.MatchesPlayed == 0 && len(matches) == 0,
	}, nil
}

func (s *Service) Create(ctx context.Context, owner domain.User, key Key, input CreateInput) (Goal, error) {
	if err := authorize(owner, key); err != nil {
		return Goal{}, err
	}
	window := input.Window
	if window == 0 {
		window = DefaultWindow
	}
	if !input.Type.valid() || window < 1 || window > MaxWindow {
		return Goal{}, ErrInvalid
	}
	source, target := input.Source, input.Target
	switch source {
	case System:
		if input.SetTarget || target != 0 || window != DefaultWindow {
			return Goal{}, ErrInvalid
		}
	case "", User:
		source = User
		if !input.Type.validTarget(target) {
			return Goal{}, ErrInvalid
		}
	default:
		return Goal{}, ErrInvalid
	}

	matches, err := s.recentMatches(ctx, key, window, time.Time{})
	if err != nil {
		return Goal{}, err
	}
	progress := evaluate(matches, input.Type, window)
	var cached Baseline
	if source == User || !progress.hasStarterWindow() {
		cached, err = s.readBaseline(ctx, owner, key)
		if err != nil {
			return Goal{}, err
		}
	}

	value, hasValue := baselineValue(input.Type, cached, progress)
	if source == System {
		option, ok := starterSuggestion(input.Type, cached, progress)
		if !ok {
			return Goal{}, fmt.Errorf("%w: no starter target for this metric", ErrInvalid)
		}
		target, value, hasValue = option.Target, option.BaselineValue, true
	}

	now := time.Now().UTC()
	created, err := s.store.Create(ctx, key, Goal{
		Type: input.Type, Target: target, Window: window, Source: source, Status: Active,
		BaselineValue: value, HasBaseline: hasValue, CreatedAt: now, UpdatedAt: now, Revision: 1,
	})
	if err != nil {
		return Goal{}, err
	}
	created.Progress = progress
	return created, nil
}

func (s *Service) Update(ctx context.Context, owner domain.User, key Key, id string, input UpdateInput) error {
	if err := authorize(owner, key); err != nil {
		return err
	}
	if !validID(id) || input.SetTarget == input.Abandon {
		return ErrInvalid
	}
	return s.store.Update(ctx, key, id, input, time.Now().UTC())
}

func (s *Service) Delete(ctx context.Context, owner domain.User, key Key, id string) error {
	if err := authorize(owner, key); err != nil {
		return err
	}
	if !validID(id) {
		return ErrInvalid
	}
	return s.store.Delete(ctx, key, id)
}

// RefreshProgress is driven by the ticker, including ticks with no new tracked activity.
func (s *Service) RefreshProgress(ctx context.Context, userID, characterID string) error {
	key := Key{UserID: userID, CharacterID: characterID}
	checkpoint, err := s.store.PendingMatches(ctx, key)
	if err != nil || checkpoint.From.IsZero() {
		return err
	}
	goals, err := s.store.ListActive(ctx, key)
	if err != nil {
		return err
	}
	matches, err := s.recentMatches(ctx, key, activeWindow(goals), checkpoint.From)
	if err != nil {
		return err
	}
	_, err = s.withProgress(ctx, key, goals, matches, checkpoint)
	return err
}

func (s *Service) withProgress(ctx context.Context, key Key, goals []Goal, matches []Match, checkpoint MatchCheckpoint) ([]Goal, error) {
	result := slices.Clone(goals)
	var completions []Completion
	now := time.Now().UTC()
	for i, item := range result {
		if item.Status != Active {
			continue
		}
		result[i].Progress = evaluate(matches, item.Type, item.Window)
		if checkpoint.From.IsZero() {
			continue
		}
		if completion, ok := firstCompletion(item, matches, checkpoint.From, now); ok {
			completions = append(completions, completion)
		}
	}
	if checkpoint.From.IsZero() {
		return result, nil
	}
	completed, err := s.store.ApplyMatchCheckpoint(ctx, key, checkpoint, completions)
	if err != nil {
		return nil, err
	}
	for _, item := range completed {
		i := slices.IndexFunc(result, func(current Goal) bool { return current.ID == item.ID })
		if i >= 0 {
			if item.Status == Active {
				item.Progress = evaluate(matches, item.Type, item.Window)
			}
			result[i] = item
		}
	}
	return result, nil
}

func firstCompletion(item Goal, matches []Match, from, now time.Time) (Completion, bool) {
	if item.Window < 1 {
		return Completion{}, false
	}
	// Matches are newest first. Visit full windows from oldest to newest.
	for i := len(matches) - item.Window; i >= 0; i-- {
		if matches[i].PlayedAt.Before(from) || !matches[i].PlayedAt.After(item.UpdatedAt) {
			continue
		}
		progress := evaluate(matches[i:], item.Type, item.Window)
		if progress.HasValue && progress.Value >= item.Target {
			return Completion{ID: item.ID, Revision: item.Revision, CompletedAt: now, Progress: progress}, true
		}
	}
	return Completion{}, false
}

func (s *Service) readBaseline(ctx context.Context, owner domain.User, key Key) (Baseline, error) {
	membership, _, err := owner.PrimaryMembership()
	if err != nil {
		return Baseline{}, nil
	}
	return s.baseline.ReadGoalBaseline(ctx, key, strconv.FormatInt(membership, 10))
}

func (s *Service) recentMatches(ctx context.Context, key Key, limit int, from time.Time) ([]Match, error) {
	if limit == 0 {
		return nil, nil
	}
	return s.matches.RecentGoalMatches(ctx, key, limit, from)
}

func activeWindow(goals []Goal) int {
	window := 0
	for _, item := range goals {
		if item.Status == Active {
			window = max(window, item.Window)
		}
	}
	return window
}

func authorize(owner domain.User, key Key) error {
	if owner.ID == "" || owner.ID != key.UserID {
		return ErrForbidden
	}
	id, err := strconv.ParseInt(key.CharacterID, 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != key.CharacterID {
		return ErrInvalid
	}
	if !owner.OwnsCharacter(key.CharacterID) {
		return ErrNotFound
	}
	return nil
}

func validID(id string) bool {
	return len(id) > 0 && len(id) <= 128 && id != "." && id != ".." &&
		strings.TrimSpace(id) == id && !strings.Contains(id, "/")
}
