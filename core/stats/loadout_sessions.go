package stats

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"oneTrick/core/domain"
	"oneTrick/core/gamemode"
	"oneTrick/set"
	"slices"
	"strings"

	clog "github.com/Shannor/canonical-logger"
)

const percentageRoundFactor = 100

var errSnapshotSessionsNotReady = errors.New("snapshot sessions readers are not configured")

type SnapshotSessionMatch struct {
	SessionID string
	GameMode  string
	Kills     int
	Deaths    int
	Assists   int
	Won       bool
	Lost      bool
}

type LoadoutSessionStats struct {
	MatchesPlayed int
	Wins          int
	Losses        int
	Kills         int
	Deaths        int
	Assists       int
	KDRatio       float64
	WinRate       float64
}

type LoadoutSessionsParams struct {
	SnapshotID string
	GameMode   string
}

type LoadoutSessionsResult struct {
	Items        []domain.Session
	LoadoutStats map[string]LoadoutSessionStats
}

type SnapshotSessionMatchReader interface {
	ListSnapshotSessionMatches(ctx context.Context, characterID, snapshotID, gameMode string) ([]SnapshotSessionMatch, error)
}

type SessionBatchReader interface {
	GetByIDs(ctx context.Context, sessionIDs []string) ([]domain.Session, error)
}

func (s *Service) WithSnapshotSessions(matches SnapshotSessionMatchReader, sessions SessionBatchReader) *Service {
	s.sessionMatches = matches
	s.sessions = sessions
	return s
}

func (s *Service) GetSnapshotSessions(ctx context.Context, params LoadoutSessionsParams) (LoadoutSessionsResult, error) {
	snapshotID := strings.TrimSpace(params.SnapshotID)
	if snapshotID == "" {
		return LoadoutSessionsResult{}, domain.ErrSnapshotNotFound
	}
	if s.sessionMatches == nil || s.sessions == nil || s.snapshots == nil {
		return LoadoutSessionsResult{}, errSnapshotSessionsNotReady
	}

	gameMode := normalizeGameMode(strings.TrimSpace(params.GameMode))
	if gameMode != "" && gamemode.Canonical(gameMode) == "" {
		return LoadoutSessionsResult{}, ErrInvalidGameMode
	}

	clog.WithGroupFields(ctx, "statsService.getSnapshotSessions", clog.Fields{
		"snapshotId": snapshotID,
	})
	if gameMode != "" {
		clog.WithGroupField(ctx, "statsService.getSnapshotSessions", "gameMode", gameMode)
	}

	snap, err := s.snapshots.Get(ctx, snapshotID)
	if err != nil {
		return LoadoutSessionsResult{}, err
	}
	effectiveSnap := snap
	if snap.IsArchived() {
		target, err := s.snapshots.Get(ctx, snap.MergedIntoID)
		if err != nil {
			return LoadoutSessionsResult{}, fmt.Errorf("fetch merged target snapshot %s: %w", snap.MergedIntoID, err)
		}
		effectiveSnap = target
		clog.WithGroupField(ctx, "statsService.getSnapshotSessions", "effectiveSnapshotId", effectiveSnap.ID)
	}

	matches, err := s.sessionMatches.ListSnapshotSessionMatches(ctx, effectiveSnap.CharacterID, effectiveSnap.ID, gameMode)
	if err != nil {
		return LoadoutSessionsResult{}, fmt.Errorf("list snapshot session matches: %w", err)
	}

	statsBySession, sessionIDs := aggregateLoadoutSessionStats(matches, gameMode)
	if len(sessionIDs) == 0 {
		clog.WithGroupFields(ctx, "statsService.getSnapshotSessions", clog.Fields{
			"characterId":   effectiveSnap.CharacterID,
			"matchCount":    len(matches),
			"sessionCount":  0,
			"returnedCount": 0,
		})
		return LoadoutSessionsResult{
			Items:        []domain.Session{},
			LoadoutStats: map[string]LoadoutSessionStats{},
		}, nil
	}

	sessions, err := s.sessions.GetByIDs(ctx, sessionIDs)
	if err != nil {
		return LoadoutSessionsResult{}, fmt.Errorf("batch fetch sessions: %w", err)
	}

	items := make([]domain.Session, 0, len(sessions))
	loadoutStats := make(map[string]LoadoutSessionStats, len(sessions))
	for _, ses := range sessions {
		if ses.ID == "" {
			continue
		}
		st, ok := statsBySession[ses.ID]
		if !ok {
			continue
		}
		items = append(items, ses)
		loadoutStats[ses.ID] = st
	}

	slices.SortFunc(items, compareLoadoutSessions)

	clog.WithGroupFields(ctx, "statsService.getSnapshotSessions", clog.Fields{
		"characterId":   effectiveSnap.CharacterID,
		"matchCount":    len(matches),
		"sessionCount":  len(sessionIDs),
		"returnedCount": len(items),
	})

	return LoadoutSessionsResult{
		Items:        items,
		LoadoutStats: loadoutStats,
	}, nil
}

func aggregateLoadoutSessionStats(matches []SnapshotSessionMatch, gameMode string) (map[string]LoadoutSessionStats, []string) {
	bySession := make(map[string]LoadoutSessionStats)
	orderedIDs := set.NewOrdered[string]()
	for _, match := range matches {
		sessionID := strings.TrimSpace(match.SessionID)
		if sessionID == "" {
			continue
		}
		if gameMode != "" && match.GameMode != gameMode {
			continue
		}
		orderedIDs.Add(sessionID)
		st := bySession[sessionID]
		st.MatchesPlayed++
		st.Kills += match.Kills
		st.Deaths += match.Deaths
		st.Assists += match.Assists
		if match.Won {
			st.Wins++
		} else if match.Lost {
			st.Losses++
		}
		bySession[sessionID] = st
	}
	for id, st := range bySession {
		st.KDRatio = domain.KillDeathRatio(st.Kills, st.Deaths)
		if st.MatchesPlayed > 0 {
			st.WinRate = roundToTwoDecimals(float64(st.Wins) / float64(st.MatchesPlayed))
		}
		bySession[id] = st
	}
	return bySession, orderedIDs.ToSlice()
}

func compareLoadoutSessions(a, b domain.Session) int {
	aPending := a.Status == domain.SessionStatusPending
	bPending := b.Status == domain.SessionStatusPending
	if aPending != bPending {
		if aPending {
			return -1
		}
		return 1
	}
	return cmp.Or(b.StartedAt.Compare(a.StartedAt), cmp.Compare(a.ID, b.ID))
}

func roundToTwoDecimals(v float64) float64 {
	return math.Round(v*percentageRoundFactor) / percentageRoundFactor
}
