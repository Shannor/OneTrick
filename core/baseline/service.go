package baseline

import (
	"context"
	"errors"
	"fmt"
	"oneTrick/core/domain"
	"strconv"
	"time"

	clog "github.com/Shannor/canonical-logger"
	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/singleflight"
)

const (
	lookback        = 180 * 24 * time.Hour
	refreshCooldown = 24 * time.Hour
	pageSize        = 250
)

var (
	ErrInvalidCharacter = errors.New("invalid character ID")
	ErrForbidden        = errors.New("only the profile owner can view the baseline")
	ErrNotFound         = errors.New("character or baseline not found")
)

type Queries interface {
	Get(ctx context.Context, owner domain.User, userID, characterID string, refresh bool) (Report, error)
}

type Store interface {
	Get(ctx context.Context, key Key) (Report, error)
	// Save prefers a report another request saved during the same cooldown.
	Save(ctx context.Context, key Key, report Report) (Report, error)
}

type HistoryReader interface {
	CrucibleHistory(ctx context.Context, target Character, count, page int) (HistoryPage, error)
}

type WeaponHistoryReader interface {
	WeaponHistory(ctx context.Context, target Character) ([]WeaponHistory, error)
}

type ProfileReader interface {
	BaselineProfile(ctx context.Context, target Character) (Profile, error)
}

type Key struct {
	UserID       string
	MembershipID string
	CharacterID  string
}

type Character struct {
	MembershipID   int64
	MembershipType int64
	ID             int64
}

type Service struct {
	store     Store
	history   HistoryReader
	weapons   WeaponHistoryReader
	profiles  ProfileReader
	now       func() time.Time
	refreshes singleflight.Group
}

func NewService(store Store, history HistoryReader, weapons WeaponHistoryReader, profiles ProfileReader) *Service {
	return &Service{store: store, history: history, weapons: weapons, profiles: profiles, now: time.Now}
}

func (s *Service) Get(ctx context.Context, owner domain.User, userID, characterID string, refresh bool) (Report, error) {
	if owner.ID == "" || userID != owner.ID {
		return Report{}, ErrForbidden
	}
	id, err := strconv.ParseInt(characterID, 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != characterID {
		return Report{}, ErrInvalidCharacter
	}
	if !owner.OwnsCharacter(characterID) {
		return Report{}, ErrNotFound
	}
	membershipID, membershipType, err := owner.PrimaryMembership()
	if err != nil {
		return Report{}, fmt.Errorf("resolve baseline membership: %w", err)
	}
	key := Key{UserID: owner.ID, MembershipID: strconv.FormatInt(membershipID, 10), CharacterID: characterID}
	cached, usable, err := s.readCached(ctx, key, refresh)
	if err != nil || usable {
		return cached, err
	}

	target := Character{MembershipID: membershipID, MembershipType: membershipType, ID: id}
	result := s.refreshes.DoChan(key.UserID+"/"+key.MembershipID+"/"+key.CharacterID, func() (any, error) {
		// Another request can finish between the first read and joining the refresh.
		cached, usable, err := s.readCached(ctx, key, refresh)
		if err != nil || usable {
			return cached, err
		}
		return s.compute(ctx, key, target, s.now().UTC())
	})
	select {
	case <-ctx.Done():
		return Report{}, ctx.Err()
	case completed := <-result:
		if completed.Err != nil {
			return Report{}, completed.Err
		}
		return completed.Val.(Report), nil
	}
}

func (s *Service) readCached(ctx context.Context, key Key, refresh bool) (Report, bool, error) {
	cached, err := s.store.Get(ctx, key)
	switch {
	case err == nil && (!refresh || s.now().Before(cached.RefreshAvailableAt)):
		clog.WithGroupField(ctx, "baseline.get", "cacheHit", true)
		return cached, true, nil
	case err != nil && !errors.Is(err, ErrNotFound):
		return Report{}, false, fmt.Errorf("read baseline: %w", err)
	default:
		return Report{}, false, nil
	}
}

func (s *Service) compute(ctx context.Context, key Key, target Character, now time.Time) (Report, error) {
	start := now.Add(-lookback)
	group, fetchCtx := errgroup.WithContext(ctx)
	var matches []Match
	var weapons []WeaponHistory
	var profile Profile
	group.Go(func() error {
		var err error
		matches, err = s.readMatches(fetchCtx, target, start)
		return err
	})
	group.Go(func() error {
		var err error
		weapons, err = s.weapons.WeaponHistory(fetchCtx, target)
		if err != nil {
			return fmt.Errorf("read weapon history: %w", err)
		}
		return nil
	})
	group.Go(func() error {
		var err error
		profile, err = s.profiles.BaselineProfile(fetchCtx, target)
		if err != nil {
			return fmt.Errorf("read baseline profile: %w", err)
		}
		return nil
	})
	if err := group.Wait(); err != nil {
		return Report{}, err
	}

	report := summarize(matches, weapons, profile, start, now)
	saved, err := s.store.Save(ctx, key, report)
	if err != nil {
		return Report{}, fmt.Errorf("save baseline: %w", err)
	}
	clog.WithGroupField(ctx, "baseline.get", "matchesPlayed", saved.Overall.MatchesPlayed)
	return saved, nil
}

func (s *Service) readMatches(ctx context.Context, target Character, start time.Time) ([]Match, error) {
	first, err := s.history.CrucibleHistory(ctx, target, pageSize, 0)
	if err != nil {
		return nil, fmt.Errorf("read first Crucible history page: %w", err)
	}
	matches := first.Matches[:min(len(first.Matches), pageSize)]
	if first.Count < pageSize || first.Oldest.IsZero() || first.Oldest.Before(start) {
		return matches, nil
	}
	second, err := s.history.CrucibleHistory(ctx, target, pageSize, 1)
	if err != nil {
		return nil, fmt.Errorf("read second Crucible history page: %w", err)
	}
	combined := make([]Match, 0, 2*pageSize)
	combined = append(combined, matches...)
	return append(combined, second.Matches[:min(len(second.Matches), pageSize)]...), nil
}
