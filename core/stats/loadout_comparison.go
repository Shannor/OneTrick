package stats

import (
	"context"
	"errors"
	"fmt"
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

	snapshots, err := s.snapshots.GetByIDs(ctx, params.SnapshotIDs)
	if err != nil {
		return LoadoutComparison{}, fmt.Errorf("read comparison snapshots: %w", err)
	}
	byID := make(map[string]domain.CharacterSnapshot, len(snapshots))
	for _, snapshot := range snapshots {
		if snapshot.UserID == owner.ID && snapshot.IsActiveFor(owner.ID, params.CharacterID) {
			byID[snapshot.ID] = snapshot
		}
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
		return s.contextualComparison(ctx, result, params.CharacterID, mode, params.IncludeTrend)
	}
	if len(result.Items) == 0 {
		return result, nil
	}
	if s.store == nil {
		return LoadoutComparison{}, errStatsStoreMissing
	}
	totals, err := s.store.GetSnapshotMatchTotals(ctx, params.CharacterID, mode)
	if err != nil {
		return LoadoutComparison{}, fmt.Errorf("read comparison match totals: %w", err)
	}
	result.Items = withComparisonTotals(result.Items, totals)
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
