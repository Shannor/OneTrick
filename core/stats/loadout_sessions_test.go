package stats

import (
	"context"
	"errors"
	"oneTrick/core/domain"
	"oneTrick/core/gamemode"
	"testing"
	"time"
)

type fakeSnapshotSessionMatchReader struct {
	matches     []SnapshotSessionMatch
	err         error
	charID      string
	snapshotID  string
	gameMode    string
	callCounter int
}

func (f *fakeSnapshotSessionMatchReader) ListSnapshotSessionMatches(_ context.Context, characterID, snapshotID, gameMode string) ([]SnapshotSessionMatch, error) {
	f.callCounter++
	f.charID = characterID
	f.snapshotID = snapshotID
	f.gameMode = gameMode
	if f.err != nil {
		return nil, f.err
	}
	return f.matches, nil
}

type fakeSessionBatchReader struct {
	byID       map[string]domain.Session
	err        error
	capturedID []string
}

func (f *fakeSessionBatchReader) GetByIDs(_ context.Context, sessionIDs []string) ([]domain.Session, error) {
	f.capturedID = append([]string(nil), sessionIDs...)
	if f.err != nil {
		return nil, f.err
	}
	out := make([]domain.Session, 0, len(sessionIDs))
	for _, id := range sessionIDs {
		if ses, ok := f.byID[id]; ok {
			out = append(out, ses)
		}
	}
	return out, nil
}

func TestGetSnapshotSessionsValidationAndNotFound(t *testing.T) {
	svc := NewService(nil, nil, &fakeSnapshotService{byID: map[string]*domain.CharacterSnapshot{}}, nil, nil).
		WithSnapshotSessions(&fakeSnapshotSessionMatchReader{}, &fakeSessionBatchReader{})

	if _, err := svc.GetSnapshotSessions(t.Context(), LoadoutSessionsParams{SnapshotID: "  "}); !errors.Is(err, domain.ErrSnapshotNotFound) {
		t.Fatalf("expected ErrSnapshotNotFound for empty id, got %v", err)
	}
	if _, err := svc.GetSnapshotSessions(t.Context(), LoadoutSessionsParams{SnapshotID: "snap-1", GameMode: "bogus"}); !errors.Is(err, ErrInvalidGameMode) {
		t.Fatalf("expected ErrInvalidGameMode, got %v", err)
	}
	if _, err := svc.GetSnapshotSessions(t.Context(), LoadoutSessionsParams{SnapshotID: "missing"}); !errors.Is(err, domain.ErrSnapshotNotFound) {
		t.Fatalf("expected ErrSnapshotNotFound for missing snapshot, got %v", err)
	}
}

func TestGetSnapshotSessionsForwardsOneHopAndComputesStats(t *testing.T) {
	now := time.Date(2026, 12, 18, 20, 0, 0, 0, time.UTC)
	snaps := &fakeSnapshotService{
		byID: map[string]*domain.CharacterSnapshot{
			"snap-merged": {ID: "snap-merged", CharacterID: "char-1", MergedIntoID: "snap-active"},
			"snap-active": {ID: "snap-active", CharacterID: "char-1", MergedIntoID: "snap-hop-2"},
			"snap-hop-2":  {ID: "snap-hop-2", CharacterID: "char-1"},
		},
	}
	matchReader := &fakeSnapshotSessionMatchReader{
		matches: []SnapshotSessionMatch{
			{SessionID: "ses-older", GameMode: gamemode.Trials, Kills: 10, Deaths: 5, Assists: 2, Won: true},
			{SessionID: "ses-older", GameMode: gamemode.Trials, Kills: 6, Deaths: 3, Assists: 4, Lost: true},
			{SessionID: "ses-older", GameMode: gamemode.QuickPlay, Kills: 99, Deaths: 1, Won: true},
			{SessionID: "ses-newer", GameMode: gamemode.Trials, Kills: 8, Deaths: 0, Assists: 1, Won: true},
			{SessionID: "ses-active", GameMode: gamemode.Trials, Kills: 4, Deaths: 2, Assists: 0, Won: false, Lost: false},
			{SessionID: "ses-deleted", GameMode: gamemode.Trials, Kills: 1, Deaths: 1, Lost: true},
			{SessionID: "", GameMode: gamemode.Trials, Kills: 12, Deaths: 4, Won: true},
		},
	}
	sessions := &fakeSessionBatchReader{
		byID: map[string]domain.Session{
			"ses-older":  {ID: "ses-older", Status: domain.SessionStatusComplete, StartedAt: now.Add(-2 * time.Hour)},
			"ses-newer":  {ID: "ses-newer", Status: domain.SessionStatusComplete, StartedAt: now.Add(-1 * time.Hour)},
			"ses-active": {ID: "ses-active", Status: domain.SessionStatusPending, StartedAt: now.Add(-3 * time.Hour)},
		},
	}

	svc := NewService(nil, nil, snaps, nil, nil).WithSnapshotSessions(matchReader, sessions)
	res, err := svc.GetSnapshotSessions(t.Context(), LoadoutSessionsParams{
		SnapshotID: "snap-merged",
		GameMode:   gamemode.Trials,
	})
	if err != nil {
		t.Fatalf("GetSnapshotSessions failed: %v", err)
	}
	if matchReader.snapshotID != "snap-active" || matchReader.charID != "char-1" || matchReader.gameMode != gamemode.Trials {
		t.Fatalf("expected 1-hop target snap-active/char-1/trials, got %s/%s/%s", matchReader.snapshotID, matchReader.charID, matchReader.gameMode)
	}

	if len(res.Items) != 3 || res.Items[0].ID != "ses-active" || res.Items[1].ID != "ses-newer" || res.Items[2].ID != "ses-older" {
		t.Fatalf("expected order [ses-active, ses-newer, ses-older], got %+v", res.Items)
	}
	if _, exists := res.LoadoutStats["ses-deleted"]; exists {
		t.Fatalf("expected deleted session omitted from loadoutStats, got %+v", res.LoadoutStats)
	}

	older := res.LoadoutStats["ses-older"]
	if older.MatchesPlayed != 2 || older.Wins != 1 || older.Losses != 1 || older.Kills != 16 || older.Deaths != 8 || older.Assists != 6 || older.KDRatio != 2.0 || older.WinRate != 0.5 {
		t.Fatalf("unexpected ses-older stats: %+v", older)
	}
	newer := res.LoadoutStats["ses-newer"]
	if newer.MatchesPlayed != 1 || newer.Wins != 1 || newer.Losses != 0 || newer.KDRatio != 8.0 || newer.WinRate != 1.0 {
		t.Fatalf("unexpected ses-newer stats: %+v", newer)
	}
	active := res.LoadoutStats["ses-active"]
	if active.MatchesPlayed != 1 || active.Wins != 0 || active.Losses != 0 || active.KDRatio != 2.0 || active.WinRate != 0.0 {
		t.Fatalf("unexpected ses-active stats (missing standing must not count as win/loss): %+v", active)
	}
}

func TestGetSnapshotSessionsZeroSessionsReturnsEmptyNonNil(t *testing.T) {
	snaps := &fakeSnapshotService{
		byID: map[string]*domain.CharacterSnapshot{
			"snap-1": {ID: "snap-1", CharacterID: "char-1"},
		},
	}
	matchReader := &fakeSnapshotSessionMatchReader{
		matches: []SnapshotSessionMatch{{SessionID: "", Kills: 10, Deaths: 5, Won: true}},
	}
	svc := NewService(nil, nil, snaps, nil, nil).WithSnapshotSessions(matchReader, &fakeSessionBatchReader{})
	res, err := svc.GetSnapshotSessions(t.Context(), LoadoutSessionsParams{SnapshotID: "snap-1"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Items == nil || len(res.Items) != 0 {
		t.Fatalf("expected non-nil empty items slice, got %#v", res.Items)
	}
	if res.LoadoutStats == nil || len(res.LoadoutStats) != 0 {
		t.Fatalf("expected non-nil empty loadoutStats map, got %#v", res.LoadoutStats)
	}
}

func TestGetSnapshotsWithMetricsIncludesSessionCounts(t *testing.T) {
	now := time.Now().UTC()
	snaps := &fakeSnapshotService{
		all: []domain.CharacterSnapshot{
			{ID: "snap-1", CharacterID: "char-1", CreatedAt: now},
			{ID: "snap-2", CharacterID: "char-1", CreatedAt: now.Add(-time.Minute)},
		},
	}
	store := &fakeStatsStore{
		matches: []CharacterMatchStat{
			{SnapshotID: "snap-1", SessionID: "ses-1", Kills: 5, Deaths: 1, Won: true},
			{SnapshotID: "snap-1", SessionID: "ses-1", Kills: 3, Deaths: 1, Won: true},
			{SnapshotID: "snap-1", SessionID: "ses-2", Kills: 2, Deaths: 2, Won: false},
			{SnapshotID: "snap-2", SessionID: "", Kills: 4, Deaths: 2, Won: true},
		},
	}
	svc := NewService(store, nil, snaps, nil, nil)
	res, err := svc.GetSnapshotsWithMetrics(t.Context(), SnapshotsWithMetricsParams{
		UserID: "user-1", CharacterID: "char-1", IncludeStats: true, SortBy: SortCreatedAt, Count: 10,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.SessionCounts["snap-1"] != 2 || res.SessionCounts["snap-2"] != 0 {
		t.Fatalf("expected sessionCounts {snap-1:2, snap-2:0}, got %+v", res.SessionCounts)
	}
}
