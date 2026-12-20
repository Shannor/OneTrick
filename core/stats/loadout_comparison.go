package stats

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"oneTrick/core/domain"
	"oneTrick/core/gamemode"
	"oneTrick/set"
)

var (
	ErrComparisonForbidden = errors.New("only the profile owner can compare loadouts")
	ErrInvalidComparison   = errors.New("select two or three distinct snapshot IDs")
	ErrInvalidGameMode     = errors.New("invalid game mode")
)

const (
	minComparisonSnapshots = 2
	maxComparisonSnapshots = 3
	maxSnapshotIDBytes     = 1500
)

type LoadoutComparisonParams struct {
	UserID         string
	CharacterID    string
	SnapshotIDs    []string
	GameMode       string
	IncludeContext bool
	IncludeTrend   bool
}

type ComparedLoadout struct {
	Snapshot      domain.CharacterSnapshot
	MatchesPlayed int
	KD            float64
	WinRate       float64
}

type LoadoutComparison struct {
	Items                  []ComparedLoadout
	UnavailableSnapshotIDs []string
	Splits                 []ComparisonSplit
	TrendMatches           []ComparisonTrendMatch
}

func (s *Service) GetLoadoutComparison(ctx context.Context, owner domain.User, params LoadoutComparisonParams) (LoadoutComparison, error) {
	if owner.ID == "" || owner.ID != params.UserID {
		return LoadoutComparison{}, ErrComparisonForbidden
	}
	characterID, err := strconv.ParseUint(params.CharacterID, 10, 64)
	if err != nil || characterID == 0 {
		return LoadoutComparison{}, ErrCharacterIDRequired
	}
	if !owner.OwnsCharacter(params.CharacterID) {
		return LoadoutComparison{}, domain.ErrDestinyCharacterNotFound
	}
	if err := validateComparisonSelection(params.SnapshotIDs); err != nil {
		return LoadoutComparison{}, err
	}
	mode := normalizeGameMode(params.GameMode)
	switch mode {
	case "", gamemode.QuickPlay, gamemode.Competitive, gamemode.Trials, gamemode.IronBanner:
	default:
		return LoadoutComparison{}, ErrInvalidGameMode
	}

	byID, err := s.readActiveComparisonSnapshots(ctx, owner.ID, params.CharacterID, params.SnapshotIDs)
	if err != nil {
		return LoadoutComparison{}, fmt.Errorf("read comparison snapshots: %w", err)
	}

	result := LoadoutComparison{
		Items:                  make([]ComparedLoadout, 0, len(params.SnapshotIDs)),
		UnavailableSnapshotIDs: make([]string, 0, len(params.SnapshotIDs)),
	}
	for _, id := range params.SnapshotIDs {
		if snapshot, ok := byID[id]; ok {
			result.Items = append(result.Items, ComparedLoadout{Snapshot: snapshot})
		} else {
			result.UnavailableSnapshotIDs = append(result.UnavailableSnapshotIDs, id)
		}
	}
	if params.IncludeContext || params.IncludeTrend {
		result, err = s.contextualComparison(ctx, result, params.CharacterID, mode, params.IncludeTrend)
		if err != nil {
			return LoadoutComparison{}, err
		}
	} else if len(result.Items) > 0 {
		if s.store == nil {
			return LoadoutComparison{}, errStatsStoreMissing
		}
		totals, err := s.store.GetSnapshotMatchTotals(ctx, params.CharacterID, mode)
		if err != nil {
			return LoadoutComparison{}, fmt.Errorf("read comparison match totals: %w", err)
		}
		result.Items = withComparisonTotals(result.Items, totals)
	}
	if len(result.Items) == 0 {
		return result, nil
	}

	return s.recheckComparisonSnapshots(ctx, params, result)
}

func (s *Service) readActiveComparisonSnapshots(ctx context.Context, userID, characterID string, ids []string) (map[string]domain.CharacterSnapshot, error) {
	snapshots, err := s.snapshots.GetByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	active := make(map[string]domain.CharacterSnapshot, len(snapshots))
	for _, snapshot := range snapshots {
		// A legacy document can have a stored ID different from its requested key.
		if slices.Contains(ids, snapshot.ID) && snapshot.UserID == userID && snapshot.IsActiveFor(userID, characterID) {
			active[snapshot.ID] = snapshot
		}
	}
	return active, nil
}

func (s *Service) recheckComparisonSnapshots(ctx context.Context, params LoadoutComparisonParams, result LoadoutComparison) (LoadoutComparison, error) {
	// A merge or deletion can commit during the match read, even if stale totals still exist for that ID.
	ids := make([]string, 0, len(result.Items))
	for _, item := range result.Items {
		ids = append(ids, item.Snapshot.ID)
	}
	active, err := s.readActiveComparisonSnapshots(ctx, params.UserID, params.CharacterID, ids)
	if err != nil {
		return LoadoutComparison{}, fmt.Errorf("recheck comparison snapshots: %w", err)
	}
	if len(active) == len(ids) {
		return result, nil
	}

	unavailable := func(id string) bool {
		_, ok := active[id]
		return !ok
	}
	result.Items = slices.DeleteFunc(result.Items, func(item ComparedLoadout) bool {
		return unavailable(item.Snapshot.ID)
	})
	result.Splits = slices.DeleteFunc(result.Splits, func(split ComparisonSplit) bool {
		return unavailable(split.SnapshotID)
	})
	result.TrendMatches = slices.DeleteFunc(result.TrendMatches, func(match ComparisonTrendMatch) bool {
		return unavailable(match.SnapshotID)
	})
	result.UnavailableSnapshotIDs = result.UnavailableSnapshotIDs[:0]
	for _, id := range params.SnapshotIDs {
		if unavailable(id) {
			result.UnavailableSnapshotIDs = append(result.UnavailableSnapshotIDs, id)
		}
	}
	return result, nil
}

func validateComparisonSelection(ids []string) error {
	if len(ids) < minComparisonSnapshots || len(ids) > maxComparisonSnapshots || set.FromSlice(ids).Size() != len(ids) {
		return ErrInvalidComparison
	}
	for _, id := range ids {
		if id == "" || id == "." || id == ".." || len(id) > maxSnapshotIDBytes ||
			!utf8.ValidString(id) || strings.TrimSpace(id) != id || strings.ContainsRune(id, '/') {
			return ErrInvalidComparison
		}
	}
	return nil
}
