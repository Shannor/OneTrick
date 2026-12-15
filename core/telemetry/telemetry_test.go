package telemetry

import (
	"context"
	"errors"
	"log/slog"
	"oneTrick/core/domain"
	"oneTrick/core/inventory"
	"slices"
	"testing"
	"time"

	clog "github.com/Shannor/canonical-logger"
)

type fakeUserReader struct {
	users map[string]User
	err   error
}

func (f *fakeUserReader) GetUser(_ context.Context, lookupID string) (User, error) {
	if f.err != nil {
		return User{}, f.err
	}
	u, ok := f.users[lookupID]
	if !ok {
		return User{}, ErrNotFound
	}
	return u, nil
}

type fakeSnapshotReader struct {
	snaps         map[string]Snapshot
	err           error
	failOnIDs     map[string]error
	getByIDsCalls [][]string
}

func (f *fakeSnapshotReader) Get(_ context.Context, snapshotID string) (Snapshot, error) {
	if f.err != nil {
		return Snapshot{}, f.err
	}
	s, ok := f.snaps[snapshotID]
	if !ok {
		return Snapshot{}, ErrNotFound
	}
	return s, nil
}

func (f *fakeSnapshotReader) GetByIDs(_ context.Context, snapshotIDs []string) ([]Snapshot, error) {
	f.getByIDsCalls = append(f.getByIDsCalls, slices.Clone(snapshotIDs))
	if f.err != nil {
		return nil, f.err
	}
	for _, id := range snapshotIDs {
		if err, ok := f.failOnIDs[id]; ok {
			return nil, err
		}
	}
	out := make([]Snapshot, 0, len(snapshotIDs))
	for _, id := range snapshotIDs {
		if s, ok := f.snaps[id]; ok {
			out = append(out, s)
		}
	}
	return out, nil
}

type fakeMatchStore struct {
	// Stored newest-first (period DESC), mirroring Firestore ordering.
	matches            []RawMatch
	snapshotMatches    map[string][]RawMatch
	err                error
	fastPathCalls      int
	streamCalls        int
	capturedSnapshotID string
	capturedFrom       time.Time
	capturedTo         time.Time
	capturedLimit      int
}

func (f *fakeMatchStore) filterByTime(src []RawMatch, from, to time.Time) []RawMatch {
	out := make([]RawMatch, 0, len(src))
	for _, m := range src {
		if !from.IsZero() && m.Period.Before(from) {
			continue
		}
		if !to.IsZero() && m.Period.After(to) {
			continue
		}
		out = append(out, m)
	}
	return out
}

func (f *fakeMatchStore) ListRecentUnfiltered(_ context.Context, _ string, from, to time.Time, limit int) ([]RawMatch, int, bool, error) {
	f.fastPathCalls++
	f.capturedFrom = from
	f.capturedTo = to
	f.capturedLimit = limit
	if f.err != nil {
		return nil, 0, false, f.err
	}
	filtered := f.filterByTime(f.matches, from, to)
	total := len(filtered)
	if total <= limit {
		return slices.Clone(filtered), total, false, nil
	}
	return slices.Clone(filtered[:limit]), total, true, nil
}

func (f *fakeMatchStore) StreamMatches(_ context.Context, _, snapshotID string, from, to time.Time, fn func(RawMatch) error) error {
	f.streamCalls++
	f.capturedSnapshotID = snapshotID
	f.capturedFrom = from
	f.capturedTo = to
	if f.err != nil {
		return f.err
	}
	src := f.matches
	if snapshotID != "" && f.snapshotMatches != nil {
		src = f.snapshotMatches[snapshotID]
	}
	for _, m := range f.filterByTime(src, from, to) {
		if err := fn(m); err != nil {
			return err
		}
	}
	return nil
}

type fakeItemManifestReader struct {
	items map[int64]domain.ItemManifest
	err   error
	calls [][]int64
}

func (f *fakeItemManifestReader) GetItemsByIDs(_ context.Context, ids []int64) (map[int64]domain.ItemManifest, error) {
	f.calls = append(f.calls, slices.Clone(ids))
	if f.err != nil {
		return nil, f.err
	}
	out := make(map[int64]domain.ItemManifest, len(ids))
	for _, id := range ids {
		if def, ok := f.items[id]; ok {
			out[id] = def
		}
	}
	return out, nil
}

func TestGetCharacterTelemetryValidationErrors(t *testing.T) {
	t0 := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	svc := NewService(&fakeUserReader{}, &fakeSnapshotReader{}, &fakeMatchStore{}, nil)

	cases := []struct {
		name  string
		query Query
	}{
		{
			name:  "empty userId",
			query: Query{CharacterID: "char-1"},
		},
		{
			name:  "empty characterId",
			query: Query{UserID: "user-1"},
		},
		{
			name:  "from after to",
			query: Query{UserID: "user-1", CharacterID: "char-1", From: t0.Add(time.Minute), To: t0},
		},
		{
			name:  "negative limit",
			query: Query{UserID: "user-1", CharacterID: "char-1", Limit: -1},
		},
		{
			name:  "limit above max",
			query: Query{UserID: "user-1", CharacterID: "char-1", Limit: MaxLimit + 1},
		},
		{
			name:  "invalid gameMode",
			query: Query{UserID: "user-1", CharacterID: "char-1", GameMode: GameMode("gambit")},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := svc.GetCharacterTelemetry(context.Background(), tc.query)
			if !errors.Is(err, ErrInvalidQuery) {
				t.Fatalf("expected ErrInvalidQuery, got %v", err)
			}
		})
	}
}

func TestGetCharacterTelemetryNotFoundCases(t *testing.T) {
	users := &fakeUserReader{
		users: map[string]User{
			"user-1":      {ID: "user-1", CharacterIDs: []string{"char-1"}},
			"legacy-user": {ID: "legacy-user"},
		},
	}
	snaps := &fakeSnapshotReader{
		snaps: map[string]Snapshot{
			"snap-other-char":       {ID: "snap-other-char", UserID: "user-1", CharacterID: "char-2", Name: "Titan Build"},
			"snap-other-user":       {ID: "snap-other-user", UserID: "user-other", CharacterID: "char-1", Name: "Other User Build"},
			"snap-archived-orphan":  {ID: "snap-archived-orphan", UserID: "user-1", CharacterID: "char-1", Name: "Orphaned", MergedIntoID: "snap-deleted"},
			"snap-archived-chain":   {ID: "snap-archived-chain", UserID: "user-1", CharacterID: "char-1", Name: "Chained", MergedIntoID: "snap-archived-mid"},
			"snap-archived-mid":     {ID: "snap-archived-mid", UserID: "user-1", CharacterID: "char-1", Name: "Mid", MergedIntoID: "snap-final"},
			"snap-archived-foreign": {ID: "snap-archived-foreign", UserID: "user-1", CharacterID: "char-1", Name: "Foreign", MergedIntoID: "snap-other-user"},
		},
	}
	svc := NewService(users, snaps, &fakeMatchStore{}, nil)

	t.Run("missing user returns ErrNotFound", func(t *testing.T) {
		_, err := svc.GetCharacterTelemetry(context.Background(), Query{
			UserID:      "unknown-user",
			CharacterID: "char-1",
		})
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("expected ErrNotFound, got %v", err)
		}
	})

	t.Run("character not owned by user returns ErrNotFound", func(t *testing.T) {
		_, err := svc.GetCharacterTelemetry(context.Background(), Query{
			UserID:      "user-1",
			CharacterID: "char-999",
		})
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("expected ErrNotFound, got %v", err)
		}
	})

	t.Run("missing snapshotId returns ErrNotFound", func(t *testing.T) {
		_, err := svc.GetCharacterTelemetry(context.Background(), Query{
			UserID:      "user-1",
			CharacterID: "char-1",
			SnapshotID:  "snap-missing",
		})
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("expected ErrNotFound, got %v", err)
		}
	})

	t.Run("snapshotId belonging to different character returns ErrNotFound", func(t *testing.T) {
		_, err := svc.GetCharacterTelemetry(context.Background(), Query{
			UserID:      "user-1",
			CharacterID: "char-1",
			SnapshotID:  "snap-other-char",
		})
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("expected ErrNotFound, got %v", err)
		}
	})

	t.Run("snapshotId belonging to different user for legacy user without CharacterIDs returns ErrNotFound", func(t *testing.T) {
		_, err := svc.GetCharacterTelemetry(context.Background(), Query{
			UserID:      "legacy-user",
			CharacterID: "char-1",
			SnapshotID:  "snap-other-user",
		})
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("expected ErrNotFound, got %v", err)
		}
	})

	t.Run("archived snapshotId with missing merge target returns ErrNotFound", func(t *testing.T) {
		_, err := svc.GetCharacterTelemetry(context.Background(), Query{
			UserID:      "user-1",
			CharacterID: "char-1",
			SnapshotID:  "snap-archived-orphan",
		})
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("expected ErrNotFound, got %v", err)
		}
	})

	t.Run("archived snapshotId whose merge target is still archived returns ErrNotFound", func(t *testing.T) {
		_, err := svc.GetCharacterTelemetry(context.Background(), Query{
			UserID:      "user-1",
			CharacterID: "char-1",
			SnapshotID:  "snap-archived-chain",
		})
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("expected ErrNotFound, got %v", err)
		}
	})

	t.Run("archived snapshotId whose merge target belongs to another user returns ErrNotFound", func(t *testing.T) {
		_, err := svc.GetCharacterTelemetry(context.Background(), Query{
			UserID:      "user-1",
			CharacterID: "char-1",
			SnapshotID:  "snap-archived-foreign",
		})
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("expected ErrNotFound, got %v", err)
		}
	})
}

func TestGetCharacterTelemetryEmptyHistoryAndLegacyUser(t *testing.T) {
	users := &fakeUserReader{
		users: map[string]User{
			"legacy-user": {ID: "legacy-user"},
		},
	}
	store := &fakeMatchStore{}
	svc := NewService(users, &fakeSnapshotReader{}, store, nil)

	res, err := svc.GetCharacterTelemetry(context.Background(), Query{
		UserID:      "legacy-user",
		CharacterID: "char-legacy",
	})
	if err != nil {
		t.Fatalf("expected empty history to succeed, got %v", err)
	}
	if res.Matches == nil || len(res.Matches) != 0 {
		t.Fatalf("expected non-nil empty Matches, got %#v", res.Matches)
	}
	if res.Snapshots == nil || len(res.Snapshots) != 0 {
		t.Fatalf("expected non-nil empty Snapshots, got %#v", res.Snapshots)
	}
	if res.Weapons == nil || len(res.Weapons) != 0 {
		t.Fatalf("expected non-nil empty Weapons, got %#v", res.Weapons)
	}
	if res.TotalCount != 0 || res.Truncated {
		t.Fatalf("expected totalCount=0 truncated=false, got total=%d truncated=%v", res.TotalCount, res.Truncated)
	}
	if store.fastPathCalls != 1 || store.capturedLimit != DefaultLimit {
		t.Fatalf("expected 1 fast-path call with default limit %d, got calls=%d limit=%d", DefaultLimit, store.fastPathCalls, store.capturedLimit)
	}
}

func TestGetCharacterTelemetryFastPathOrderingAndSnapshotHygiene(t *testing.T) {
	base := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)

	users := &fakeUserReader{
		users: map[string]User{
			"u1": {ID: "u1", CharacterIDs: []string{"c1"}},
		},
	}
	snaps := &fakeSnapshotReader{
		snaps: map[string]Snapshot{
			"snap-active":   {ID: "snap-active", CharacterID: "c1", Name: "Solar Hand Cannon"},
			"snap-archived": {ID: "snap-archived", CharacterID: "c1", Name: "Old Solar", MergedIntoID: "snap-target"},
			"snap-target":   {ID: "snap-target", CharacterID: "c1", Name: "Merged Solar Target"},
		},
	}
	store := &fakeMatchStore{
		matches: []RawMatch{
			{
				ActivityID:              "act-newest",
				Period:                  base.Add(30 * time.Minute),
				Location:                "Javelin-4",
				Activity:                "Trials of Osiris",
				StoredEstimatedGameMode: GameModeTrials,
				Kills:                   14,
				Deaths:                  5,
				Assists:                 6,
				Won:                     true,
				TimePlayedSeconds:       512,
				HasTimePlayedSeconds:    true,
				SessionID:               "sess-1",
				RawSnapshotID:           "snap-active",
				SnapshotConfidence:      ConfidenceHigh,
			},
			{
				ActivityID:         "act-tie-b",
				Period:             base.Add(20 * time.Minute),
				Location:           "Burnout",
				Activity:           "Control",
				Mode:               "Control Quickplay",
				Kills:              20,
				Deaths:             10,
				Assists:            4,
				Won:                true,
				RawSnapshotID:      "snap-archived",
				SnapshotConfidence: ConfidenceMedium,
			},
			{
				ActivityID:         "act-tie-a",
				Period:             base.Add(20 * time.Minute),
				Location:           "Endless Vale",
				Activity:           "Iron Banner: Tribute",
				Mode:               "Iron Banner Tribute",
				Kills:              12,
				Deaths:             8,
				Assists:            3,
				Won:                false,
				SessionID:          "sess-2",
				RawSnapshotID:      "snap-stale-nomatch",
				SnapshotConfidence: ConfidenceNoMatch,
			},
			{
				ActivityID:         "act-deleted-snap",
				Period:             base.Add(10 * time.Minute),
				Location:           "Dead Cliffs",
				Activity:           "Competitive: Matchmade",
				Kills:              9,
				Deaths:             9,
				Assists:            2,
				Won:                false,
				RawSnapshotID:      "snap-deleted",
				SnapshotConfidence: ConfidenceLow,
			},
			{
				ActivityID:         "act-notfound-link",
				Period:             base,
				Location:           "Unknown Map",
				Activity:           "Private Custom",
				Kills:              5,
				Deaths:             5,
				Assists:            1,
				Won:                false,
				SnapshotConfidence: ConfidenceNotFound,
			},
		},
	}

	svc := NewService(users, snaps, store, nil)
	res, err := svc.GetCharacterTelemetry(context.Background(), Query{
		UserID:      "u1",
		CharacterID: "c1",
		Limit:       10,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if store.fastPathCalls != 1 || store.streamCalls != 0 {
		t.Fatalf("expected fast path only, got fast=%d stream=%d", store.fastPathCalls, store.streamCalls)
	}
	if res.TotalCount != 5 || res.Truncated {
		t.Fatalf("expected totalCount=5 truncated=false, got total=%d truncated=%v", res.TotalCount, res.Truncated)
	}

	gotIDs := make([]string, len(res.Matches))
	for i, m := range res.Matches {
		gotIDs[i] = m.ActivityID
	}
	wantIDs := []string{"act-notfound-link", "act-deleted-snap", "act-tie-a", "act-tie-b", "act-newest"}
	if !slices.Equal(gotIDs, wantIDs) {
		t.Fatalf("unexpected match ordering: got %v, want %v", gotIDs, wantIDs)
	}

	if res.Matches[0].SnapshotID != "" || res.Matches[0].SnapshotConfidence != ConfidenceNotFound || res.Matches[0].EstimatedGameMode != "" {
		t.Fatalf("unexpected match[0]: %+v", res.Matches[0])
	}
	if res.Matches[1].SnapshotID != "" || res.Matches[1].SnapshotConfidence != ConfidenceLow || res.Matches[1].EstimatedGameMode != GameModeCompetitive {
		t.Fatalf("unexpected match[1]: %+v", res.Matches[1])
	}
	if res.Matches[2].SnapshotID != "" || res.Matches[2].SessionID != "sess-2" || res.Matches[2].SnapshotConfidence != ConfidenceNoMatch || res.Matches[2].EstimatedGameMode != GameModeIronBanner {
		t.Fatalf("unexpected match[2]: %+v", res.Matches[2])
	}
	if res.Matches[3].SnapshotID != "snap-target" || res.Matches[3].OriginalSnapshotID != "snap-archived" || res.Matches[3].EstimatedGameMode != GameModeQuickPlay {
		t.Fatalf("unexpected match[3]: %+v", res.Matches[3])
	}
	if res.Matches[4].SnapshotID != "snap-active" || res.Matches[4].OriginalSnapshotID != "" || res.Matches[4].TimePlayedSeconds != 512 || !res.Matches[4].HasTimePlayedSeconds {
		t.Fatalf("unexpected match[4]: %+v", res.Matches[4])
	}

	if len(res.Snapshots) != 3 {
		t.Fatalf("expected 3 resolved snapshots including archived pre-merge source, got %+v", res.Snapshots)
	}
	if res.Snapshots["snap-active"].Name != "Solar Hand Cannon" {
		t.Fatalf("unexpected snap-active summary: %+v", res.Snapshots["snap-active"])
	}
	if res.Snapshots["snap-target"].Name != "Merged Solar Target" {
		t.Fatalf("unexpected snap-target summary: %+v", res.Snapshots["snap-target"])
	}
	if res.Snapshots["snap-archived"].Name != "Old Solar" {
		t.Fatalf("expected archived pre-merge snapshot summary for originalSnapshotId, got %+v", res.Snapshots["snap-archived"])
	}
}

func TestGetCharacterTelemetryFilteredGameModeAndTruncation(t *testing.T) {
	base := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)

	users := &fakeUserReader{
		users: map[string]User{"u1": {ID: "u1", CharacterIDs: []string{"c1"}}},
	}
	snaps := &fakeSnapshotReader{
		snaps: map[string]Snapshot{
			"snap-1": {ID: "snap-1", CharacterID: "c1", Name: "Trials Loadout"},
		},
	}
	store := &fakeMatchStore{
		matches: []RawMatch{
			{
				ActivityID:              "trials-3",
				Period:                  base.Add(40 * time.Minute),
				Activity:                "Trials of Osiris",
				StoredEstimatedGameMode: GameModeTrials,
				RawSnapshotID:           "snap-1",
				SnapshotConfidence:      ConfidenceHigh,
			},
			{
				ActivityID:              "qp-1",
				Period:                  base.Add(30 * time.Minute),
				Activity:                "Control",
				StoredEstimatedGameMode: GameModeQuickPlay,
				RawSnapshotID:           "snap-1",
				SnapshotConfidence:      ConfidenceHigh,
			},
			{
				ActivityID:         "trials-2-legacy",
				Period:             base.Add(20 * time.Minute),
				Activity:           "Trials of Osiris",
				Mode:               "Trials of Osiris",
				RawSnapshotID:      "snap-1",
				SnapshotConfidence: ConfidenceHigh,
			},
			{
				ActivityID:              "trials-1-oldest",
				Period:                  base.Add(10 * time.Minute),
				Activity:                "Trials of Osiris",
				StoredEstimatedGameMode: GameModeTrials,
				RawSnapshotID:           "snap-1",
				SnapshotConfidence:      ConfidenceHigh,
			},
		},
	}

	svc := NewService(users, snaps, store, nil)
	res, err := svc.GetCharacterTelemetry(context.Background(), Query{
		UserID:      "u1",
		CharacterID: "c1",
		GameMode:    GameModeTrials,
		Limit:       2,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if store.streamCalls != 1 || store.fastPathCalls != 0 {
		t.Fatalf("expected filtered stream path, got stream=%d fast=%d", store.streamCalls, store.fastPathCalls)
	}
	if res.TotalCount != 3 || !res.Truncated {
		t.Fatalf("expected totalCount=3 truncated=true, got total=%d truncated=%v", res.TotalCount, res.Truncated)
	}
	if len(res.Matches) != 2 {
		t.Fatalf("expected 2 most recent trials matches, got %d", len(res.Matches))
	}
	if res.Matches[0].ActivityID != "trials-2-legacy" || res.Matches[0].EstimatedGameMode != GameModeTrials {
		t.Fatalf("expected trials-2-legacy first with fallback GameModeTrials, got %+v", res.Matches[0])
	}
	if res.Matches[1].ActivityID != "trials-3" {
		t.Fatalf("expected trials-3 second, got %+v", res.Matches[1])
	}
}

func TestGetCharacterTelemetrySingleSnapshotFilterAndAutoForward(t *testing.T) {
	base := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)

	users := &fakeUserReader{
		users: map[string]User{"u1": {ID: "u1", CharacterIDs: []string{"c1"}}},
	}
	snaps := &fakeSnapshotReader{
		snaps: map[string]Snapshot{
			"snap-old":    {ID: "snap-old", CharacterID: "c1", Name: "Old", MergedIntoID: "snap-target"},
			"snap-target": {ID: "snap-target", CharacterID: "c1", Name: "Canonical Build"},
		},
	}
	store := &fakeMatchStore{
		snapshotMatches: map[string][]RawMatch{
			"snap-target": {
				{
					ActivityID:              "valid-match",
					Period:                  base.Add(20 * time.Minute),
					Activity:                "Control",
					StoredEstimatedGameMode: GameModeQuickPlay,
					RawSnapshotID:           "snap-target",
					SnapshotConfidence:      ConfidenceHigh,
				},
				{
					ActivityID:              "invalid-confidence",
					Period:                  base.Add(15 * time.Minute),
					Activity:                "Control",
					StoredEstimatedGameMode: GameModeQuickPlay,
					RawSnapshotID:           "snap-target",
					SnapshotConfidence:      ConfidenceNoMatch,
				},
				{
					ActivityID:              "different-snap-link",
					Period:                  base.Add(10 * time.Minute),
					Activity:                "Control",
					StoredEstimatedGameMode: GameModeQuickPlay,
					RawSnapshotID:           "snap-other",
					SnapshotConfidence:      ConfidenceHigh,
				},
			},
		},
	}

	svc := NewService(users, snaps, store, nil)
	res, err := svc.GetCharacterTelemetry(context.Background(), Query{
		UserID:      "u1",
		CharacterID: "c1",
		SnapshotID:  "snap-old",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if store.capturedSnapshotID != "snap-target" {
		t.Fatalf("expected archived snapshot filter to auto-forward to snap-target, got %q", store.capturedSnapshotID)
	}
	if len(res.Matches) != 1 || res.Matches[0].ActivityID != "valid-match" {
		t.Fatalf("expected only valid-match, got %+v", res.Matches)
	}
	if res.TotalCount != 1 || res.Truncated {
		t.Fatalf("expected totalCount=1 truncated=false, got total=%d truncated=%v", res.TotalCount, res.Truncated)
	}
	if res.Snapshots["snap-target"].Name != "Canonical Build" {
		t.Fatalf("expected snap-target summary, got %+v", res.Snapshots)
	}
	if len(snaps.getByIDsCalls) != 0 {
		t.Fatalf("expected 0 GetSnapshotsByIDs calls when snapshot was preloaded, got %d", len(snaps.getByIDsCalls))
	}
}

func TestGetCharacterTelemetryEmptyConfidenceLevelPreservedAndLogsDateBounds(t *testing.T) {
	base := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)

	users := &fakeUserReader{
		users: map[string]User{"u1": {ID: "u1", CharacterIDs: []string{"c1"}}},
	}
	snaps := &fakeSnapshotReader{
		snaps: map[string]Snapshot{
			"snap-legacy": {ID: "snap-legacy", UserID: "u1", CharacterID: "c1", Name: "Legacy Reassigned Build"},
		},
	}
	legacyLinked := RawMatch{
		ActivityID:              "act-empty-confidence-linked",
		Period:                  base.Add(20 * time.Minute),
		Activity:                "Control",
		StoredEstimatedGameMode: GameModeQuickPlay,
		RawSnapshotID:           "snap-legacy",
		SnapshotConfidence:      "",
	}
	unlinked := RawMatch{
		ActivityID:              "act-empty-confidence-unlinked",
		Period:                  base.Add(10 * time.Minute),
		Activity:                "Control",
		StoredEstimatedGameMode: GameModeQuickPlay,
		RawSnapshotID:           "",
		SnapshotConfidence:      "",
	}
	store := &fakeMatchStore{
		matches: []RawMatch{legacyLinked, unlinked},
		snapshotMatches: map[string][]RawMatch{
			"snap-legacy": {legacyLinked, unlinked},
		},
	}

	svc := NewService(users, snaps, store, nil)

	t.Run("character-wide query preserves snapshotId when confidenceLevel is empty and logs from/to", func(t *testing.T) {
		from := base
		to := base.Add(time.Hour)
		ctx := clog.NewContext(context.Background())

		res, err := svc.GetCharacterTelemetry(ctx, Query{
			UserID:      "u1",
			CharacterID: "c1",
			From:        from,
			To:          to,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(res.Matches) != 2 {
			t.Fatalf("expected 2 matches, got %d", len(res.Matches))
		}
		if res.Matches[0].ActivityID != "act-empty-confidence-unlinked" || res.Matches[0].SnapshotID != "" {
			t.Fatalf("expected unlinked match to remain unlinked, got %+v", res.Matches[0])
		}
		if res.Matches[1].ActivityID != "act-empty-confidence-linked" || res.Matches[1].SnapshotID != "snap-legacy" {
			t.Fatalf("expected legacy empty-confidence link to preserve snapshotId, got %+v", res.Matches[1])
		}
		if res.Snapshots["snap-legacy"].Name != "Legacy Reassigned Build" {
			t.Fatalf("expected snap-legacy in snapshots map, got %+v", res.Snapshots)
		}

		svcAttrs := make(map[string]string)
		var collect func(prefix string, attrs []slog.Attr)
		collect = func(prefix string, attrs []slog.Attr) {
			for _, attr := range attrs {
				key := attr.Key
				if prefix != "" {
					key = prefix + "." + key
				}
				if attr.Value.Kind() == slog.KindGroup {
					collect(key, attr.Value.Group())
					continue
				}
				svcAttrs[key] = attr.Value.String()
			}
		}
		collect("", clog.BagFromContext(ctx).Attrs())
		if svcAttrs["telemetryService.getCharacterTelemetry.from"] != from.Format(time.RFC3339) ||
			svcAttrs["telemetryService.getCharacterTelemetry.to"] != to.Format(time.RFC3339) {
			t.Fatalf("expected service log from=%q to=%q, got %+v", from.Format(time.RFC3339), to.Format(time.RFC3339), svcAttrs)
		}
	})

	t.Run("snapshotId filter includes legacy empty-confidence match and excludes unlinked match", func(t *testing.T) {
		res, err := svc.GetCharacterTelemetry(context.Background(), Query{
			UserID:      "u1",
			CharacterID: "c1",
			SnapshotID:  "snap-legacy",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(res.Matches) != 1 || res.Matches[0].ActivityID != "act-empty-confidence-linked" || res.Matches[0].SnapshotID != "snap-legacy" {
			t.Fatalf("expected only act-empty-confidence-linked, got %+v", res.Matches)
		}
	})
}

func TestSnapshotOwnershipHelpers(t *testing.T) {
	cases := []struct {
		name           string
		snap           Snapshot
		wantBelongsTo  bool
		wantIsActiveTo bool
	}{
		{
			name:           "active matching user and character",
			snap:           Snapshot{ID: "s1", UserID: "u1", CharacterID: "c1"},
			wantBelongsTo:  true,
			wantIsActiveTo: true,
		},
		{
			name:           "active legacy snapshot with empty userId",
			snap:           Snapshot{ID: "s2", CharacterID: "c1"},
			wantBelongsTo:  true,
			wantIsActiveTo: true,
		},
		{
			name:           "archived matching user and character",
			snap:           Snapshot{ID: "s3", UserID: "u1", CharacterID: "c1", MergedIntoID: "s1"},
			wantBelongsTo:  true,
			wantIsActiveTo: false,
		},
		{
			name:           "different user",
			snap:           Snapshot{ID: "s4", UserID: "u2", CharacterID: "c1"},
			wantBelongsTo:  false,
			wantIsActiveTo: false,
		},
		{
			name:           "different character",
			snap:           Snapshot{ID: "s5", UserID: "u1", CharacterID: "c2"},
			wantBelongsTo:  false,
			wantIsActiveTo: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.snap.BelongsTo("u1", "c1"); got != tc.wantBelongsTo {
				t.Fatalf("BelongsTo() = %v, want %v", got, tc.wantBelongsTo)
			}
			if got := tc.snap.IsActiveFor("u1", "c1"); got != tc.wantIsActiveTo {
				t.Fatalf("IsActiveFor() = %v, want %v", got, tc.wantIsActiveTo)
			}
		})
	}
}

func TestGetCharacterTelemetryGearSlotsAndPrismaticClassItemPerks(t *testing.T) {
	base := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)

	users := &fakeUserReader{
		users: map[string]User{"u1": {ID: "u1", CharacterIDs: []string{"c1"}}},
	}
	snaps := &fakeSnapshotReader{
		snaps: map[string]Snapshot{
			"snap-prismatic": {
				ID:          "snap-prismatic",
				UserID:      "u1",
				CharacterID: "c1",
				Name:        "Prismatic Hunter",
				Loadout: domain.Loadout{
					inventory.KineticKey: {
						ItemHash: 1001,
						Name:     "Rose",
						Details: domain.ItemProperties{
							BaseInfo: domain.BaseItemInfo{
								ItemHash:            1001,
								Name:                "Rose",
								Icon:                "/icons/rose.png",
								BucketHash:          inventory.Kinetic,
								ItemTypeDisplayName: "Hand Cannon",
								TierType:            domain.LegendaryTierType,
								StyleBasicInfo:      &domain.BaseItemInfo{Icon: "/icons/rose-ornament.png"},
							},
							Sockets: []domain.Socket{
								{
									PlugHash:            3661387068,
									Name:                "Lightweight Frame",
									Icon:                "/icons/lightweight.png",
									ItemTypeDisplayName: "Intrinsic",
									IsEnabled:           new(true),
									IsVisible:           new(true),
								},
							},
						},
					},
					inventory.EnergyKey: {
						ItemHash: 1002,
						Details: domain.ItemProperties{
							BaseInfo: domain.BaseItemInfo{
								ItemHash:            1002,
								Name:                "Matador 64",
								Icon:                "https://www.bungie.net/icons/matador.png",
								BucketHash:          inventory.Energy,
								ItemTypeDisplayName: "Shotgun",
								TierType:            domain.LegendaryTierType,
							},
							Sockets: []domain.Socket{
								{
									PlugHash:            1322370662,
									Name:                "Precision Frame",
									Icon:                "/icons/precision.png",
									ItemTypeDisplayName: "Intrinsic",
									IsEnabled:           new(true),
									IsVisible:           new(true),
								},
							},
						},
					},
					inventory.PowerKey: {
						ItemHash: 1003,
						Details: domain.ItemProperties{
							BaseInfo: domain.BaseItemInfo{
								ItemHash:            1003,
								Name:                "Wardcliff Coil",
								Icon:                "/icons/wardcliff.png",
								BucketHash:          inventory.Power,
								ItemTypeDisplayName: "Rocket Launcher",
								TierType:            domain.ExoticTierType,
							},
							Sockets: []domain.Socket{
								{
									PlugHash:            2756455267,
									Name:                "Mad Scientist",
									Icon:                "/icons/mad-scientist.png",
									ItemTypeDisplayName: "Intrinsic",
									IsEnabled:           new(true),
									IsVisible:           new(true),
								},
							},
						},
					},
					inventory.HelmetArmorKey: {
						ItemHash: 2001,
						Details: domain.ItemProperties{
							BaseInfo: domain.BaseItemInfo{
								ItemHash:            2001,
								Name:                "Legendary Hood",
								BucketHash:          inventory.HelmetArmor,
								ItemTypeDisplayName: "Helmet",
								TierType:            domain.LegendaryTierType,
							},
						},
					},
					inventory.ClassArmorKey: {
						ItemHash: 2005,
						Details: domain.ItemProperties{
							BaseInfo: domain.BaseItemInfo{
								ItemHash:            2005,
								Name:                "Relativism",
								Icon:                "/icons/relativism.png",
								BucketHash:          inventory.ClassArmor,
								ItemTypeDisplayName: "Hunter Cloak",
								TierType:            domain.ExoticTierType,
							},
							Perks: []domain.Perk{
								{Hash: 9002, Name: "Spirit of the Coyote"},
								{Hash: 0, Name: "Zero"},
								{Hash: 9001, Name: "Spirit of the Ophidian"},
								{Hash: 9002, Name: "Spirit of the Coyote"},
							},
						},
					},
					inventory.SubClassKey: {
						ItemHash: 3001,
						Details: domain.ItemProperties{
							BaseInfo: domain.BaseItemInfo{
								ItemHash: 3001,
								Name:     "Prismatic",
								Icon:     "/icons/prismatic.png",
							},
						},
					},
				},
			},
			"snap-boots": {
				ID:          "snap-boots",
				UserID:      "u1",
				CharacterID: "c1",
				Name:        "Stompees Build",
				Loadout: domain.Loadout{
					inventory.LegArmorKey: {
						ItemHash: 2004,
						Details: domain.ItemProperties{
							BaseInfo: domain.BaseItemInfo{
								ItemHash:            2004,
								Name:                "St0mp-EE5",
								Icon:                "/icons/stompees.png",
								BucketHash:          inventory.LegArmor,
								ItemTypeDisplayName: "Leg Armor",
								TierType:            domain.ExoticTierType,
							},
							Perks: []domain.Perk{{Hash: 7777, Name: "Hydraulic Boosters"}},
						},
					},
				},
			},
		},
	}
	store := &fakeMatchStore{
		matches: []RawMatch{
			{
				ActivityID:         "act-1",
				Period:             base.Add(10 * time.Minute),
				RawSnapshotID:      "snap-prismatic",
				SnapshotConfidence: ConfidenceHigh,
			},
			{
				ActivityID:         "act-2",
				Period:             base,
				RawSnapshotID:      "snap-boots",
				SnapshotConfidence: ConfidenceHigh,
			},
		},
	}
	manifests := &fakeItemManifestReader{}

	svc := NewService(users, snaps, store, manifests)
	res, err := svc.GetCharacterTelemetry(t.Context(), Query{UserID: "u1", CharacterID: "c1"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(manifests.calls) != 0 {
		t.Fatalf("expected 0 manifest lookups when inline gear metadata is complete, got %v", manifests.calls)
	}

	pris := res.Snapshots["snap-prismatic"]
	if pris.Kinetic == nil || pris.Kinetic.ItemHash != 1001 || pris.Kinetic.Name != "Rose" ||
		pris.Kinetic.Icon != "https://www.bungie.net/icons/rose-ornament.png" ||
		pris.Kinetic.BucketHash != inventory.Kinetic || pris.Kinetic.ItemTypeDisplayName != "Hand Cannon" ||
		pris.Kinetic.TierType != domain.LegendaryTierType ||
		pris.Kinetic.IntrinsicFrame != (IntrinsicFrame{Hash: 3661387068, Name: "Lightweight Frame", Icon: "https://www.bungie.net/icons/lightweight.png"}) {
		t.Fatalf("unexpected kinetic slot: %+v", pris.Kinetic)
	}
	if pris.Energy == nil || pris.Energy.ItemHash != 1002 || pris.Energy.Icon != "https://www.bungie.net/icons/matador.png" ||
		pris.Energy.ItemTypeDisplayName != "Shotgun" ||
		pris.Energy.IntrinsicFrame != (IntrinsicFrame{Hash: 1322370662, Name: "Precision Frame", Icon: "https://www.bungie.net/icons/precision.png"}) {
		t.Fatalf("unexpected energy slot: %+v", pris.Energy)
	}
	if pris.Power == nil || pris.Power.ItemHash != 1003 || pris.Power.TierType != domain.ExoticTierType ||
		pris.Power.IntrinsicFrame != (IntrinsicFrame{Hash: 2756455267, Name: "Mad Scientist", Icon: "https://www.bungie.net/icons/mad-scientist.png"}) {
		t.Fatalf("unexpected power slot: %+v", pris.Power)
	}
	if pris.ExoticArmor == nil || pris.ExoticArmor.ItemHash != 2005 || pris.ExoticArmor.Name != "Relativism" ||
		pris.ExoticArmor.BucketHash != inventory.ClassArmor || pris.ExoticArmor.TierType != domain.ExoticTierType ||
		!slices.Equal(pris.ExoticArmor.PerkHashes, []int64{9001, 9002}) {
		t.Fatalf("unexpected exotic class item: %+v", pris.ExoticArmor)
	}
	if pris.Subclass == nil || pris.Subclass.ItemHash != 3001 || pris.Subclass.Name != "Prismatic" ||
		pris.Subclass.Icon != "https://www.bungie.net/icons/prismatic.png" {
		t.Fatalf("unexpected subclass: %+v", pris.Subclass)
	}

	boots := res.Snapshots["snap-boots"]
	if boots.ExoticArmor == nil || boots.ExoticArmor.ItemHash != 2004 || boots.ExoticArmor.Name != "St0mp-EE5" ||
		boots.ExoticArmor.BucketHash != inventory.LegArmor || len(boots.ExoticArmor.PerkHashes) != 0 {
		t.Fatalf("expected non-class-item exotic armor without perkHashes, got %+v", boots.ExoticArmor)
	}
	if boots.Kinetic != nil || boots.Energy != nil || boots.Power != nil || boots.Subclass != nil {
		t.Fatalf("expected empty slots omitted on sparse snapshot, got %+v", boots)
	}
}

func TestGetCharacterTelemetryMergedOriginalSnapshotExoticPreservation(t *testing.T) {
	base := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)

	users := &fakeUserReader{
		users: map[string]User{"u1": {ID: "u1", CharacterIDs: []string{"c1"}}},
	}
	snaps := &fakeSnapshotReader{
		snaps: map[string]Snapshot{
			"snap-target": {
				ID:          "snap-target",
				UserID:      "u1",
				CharacterID: "c1",
				Name:        "Solar Rose Target",
				Loadout: domain.Loadout{
					inventory.LegArmorKey: {
						ItemHash: 2004,
						Details: domain.ItemProperties{
							BaseInfo: domain.BaseItemInfo{
								ItemHash:            2004,
								Name:                "St0mp-EE5",
								Icon:                "/icons/stompees.png",
								BucketHash:          inventory.LegArmor,
								ItemTypeDisplayName: "Leg Armor",
								TierType:            domain.ExoticTierType,
							},
						},
					},
				},
			},
			"snap-orig-wormhusk": {
				ID:           "snap-orig-wormhusk",
				UserID:       "u1",
				CharacterID:  "c1",
				Name:         "Solar Rose Wormhusk",
				MergedIntoID: "snap-target",
				Loadout: domain.Loadout{
					inventory.HelmetArmorKey: {
						ItemHash: 2001,
						Details: domain.ItemProperties{
							BaseInfo: domain.BaseItemInfo{
								ItemHash:            2001,
								Name:                "Wormhusk Crown",
								Icon:                "/icons/wormhusk.png",
								BucketHash:          inventory.HelmetArmor,
								ItemTypeDisplayName: "Helmet",
								TierType:            domain.ExoticTierType,
							},
						},
					},
				},
			},
			"snap-other-char": {
				ID:          "snap-other-char",
				UserID:      "u1",
				CharacterID: "c2",
				Name:        "Foreign Char Build",
			},
		},
	}
	store := &fakeMatchStore{
		matches: []RawMatch{
			{
				ActivityID:            "act-rebound-merged",
				Period:                base.Add(40 * time.Minute),
				RawSnapshotID:         "snap-target",
				RawOriginalSnapshotID: "snap-orig-wormhusk",
				SnapshotConfidence:    ConfidenceHigh,
			},
			{
				ActivityID:            "act-same-orig",
				Period:                base.Add(30 * time.Minute),
				RawSnapshotID:         "snap-target",
				RawOriginalSnapshotID: "snap-target",
				SnapshotConfidence:    ConfidenceHigh,
			},
			{
				ActivityID:            "act-deleted-orig",
				Period:                base.Add(20 * time.Minute),
				RawSnapshotID:         "snap-target",
				RawOriginalSnapshotID: "snap-deleted-source",
				SnapshotConfidence:    ConfidenceHigh,
			},
			{
				ActivityID:            "act-foreign-orig",
				Period:                base.Add(10 * time.Minute),
				RawSnapshotID:         "snap-target",
				RawOriginalSnapshotID: "snap-other-char",
				SnapshotConfidence:    ConfidenceHigh,
			},
			{
				ActivityID:            "act-nomatch-orig",
				Period:                base,
				RawSnapshotID:         "snap-target",
				RawOriginalSnapshotID: "snap-orig-wormhusk",
				SnapshotConfidence:    ConfidenceNoMatch,
			},
		},
	}

	svc := NewService(users, snaps, store, nil)
	res, err := svc.GetCharacterTelemetry(t.Context(), Query{UserID: "u1", CharacterID: "c1"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	byID := make(map[string]Match, len(res.Matches))
	for _, m := range res.Matches {
		byID[m.ActivityID] = m
	}

	if m := byID["act-rebound-merged"]; m.SnapshotID != "snap-target" || m.OriginalSnapshotID != "snap-orig-wormhusk" {
		t.Fatalf("expected rebound match to preserve originalSnapshotId, got %+v", m)
	}
	if m := byID["act-same-orig"]; m.SnapshotID != "snap-target" || m.OriginalSnapshotID != "" {
		t.Fatalf("expected identical originalSnapshotId omitted, got %+v", m)
	}
	if m := byID["act-deleted-orig"]; m.SnapshotID != "snap-target" || m.OriginalSnapshotID != "" {
		t.Fatalf("expected deleted originalSnapshotId cleared, got %+v", m)
	}
	if m := byID["act-foreign-orig"]; m.SnapshotID != "snap-target" || m.OriginalSnapshotID != "" {
		t.Fatalf("expected foreign character originalSnapshotId cleared, got %+v", m)
	}
	if m := byID["act-nomatch-orig"]; m.SnapshotID != "" || m.OriginalSnapshotID != "" {
		t.Fatalf("expected invalid confidence link to clear both snapshot IDs, got %+v", m)
	}

	if len(res.Snapshots) != 2 {
		t.Fatalf("expected 2 snapshots (target + pre-merge wormhusk), got %+v", res.Snapshots)
	}
	if res.Snapshots["snap-target"].ExoticArmor == nil || res.Snapshots["snap-target"].ExoticArmor.Name != "St0mp-EE5" {
		t.Fatalf("unexpected target exotic armor: %+v", res.Snapshots["snap-target"].ExoticArmor)
	}
	if res.Snapshots["snap-orig-wormhusk"].ExoticArmor == nil || res.Snapshots["snap-orig-wormhusk"].ExoticArmor.Name != "Wormhusk Crown" {
		t.Fatalf("unexpected pre-merge exotic armor: %+v", res.Snapshots["snap-orig-wormhusk"].ExoticArmor)
	}
}

func TestGetCharacterTelemetryWeaponKillsAndManifestHydration(t *testing.T) {
	base := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)

	users := &fakeUserReader{
		users: map[string]User{"u1": {ID: "u1", CharacterIDs: []string{"c1"}}},
	}
	snaps := &fakeSnapshotReader{
		snaps: map[string]Snapshot{
			"snap-legacy": {
				ID:          "snap-legacy",
				UserID:      "u1",
				CharacterID: "c1",
				Name:        "Legacy Build",
				Loadout: domain.Loadout{
					inventory.KineticKey: {
						ItemHash: 1001,
						Name:     "Ace of Spades",
						Details: domain.ItemProperties{
							BaseInfo: domain.BaseItemInfo{ItemHash: 1001},
						},
					},
					inventory.HelmetArmorKey: {
						ItemHash: 2001,
						Name:     "Legendary Helm",
					},
					inventory.GauntletsArmorKey: {
						ItemHash: 2002,
						Name:     "Ophidian Aspect",
					},
					inventory.SubClassKey: {
						ItemHash: 3001,
					},
				},
			},
		},
	}
	store := &fakeMatchStore{
		matches: []RawMatch{
			{
				ActivityID:         "act-snapshotted",
				Period:             base.Add(20 * time.Minute),
				RawSnapshotID:      "snap-legacy",
				SnapshotConfidence: ConfidenceHigh,
				WeaponKills: []RawWeaponKill{
					{ItemHash: 1001, Kills: 7, Name: "Ace of Spades"},
					{ItemHash: 1001, Kills: 2},
					{ItemHash: 1002, Kills: 0, Name: "Zero Kill Shotgun"},
					{ItemHash: 0, Kills: 5, Name: "Unknown Hash"},
				},
			},
			{
				ActivityID:         "act-unsnapshotted",
				Period:             base.Add(10 * time.Minute),
				SnapshotConfidence: ConfidenceNoMatch,
				WeaponKills: []RawWeaponKill{
					{ItemHash: 4001, Kills: 6, Name: "Compact Defender", Icon: "/icons/defender-inline.png"},
				},
			},
			{
				ActivityID:         "act-no-weapons",
				Period:             base,
				SnapshotConfidence: ConfidenceNotFound,
			},
		},
	}
	manifests := &fakeItemManifestReader{
		items: map[int64]domain.ItemManifest{
			1001: {
				Hash:                1001,
				Name:                "Ace of Spades",
				IconURL:             "https://www.bungie.net/icons/ace.png",
				BucketHash:          inventory.Kinetic,
				ItemTypeDisplayName: "Hand Cannon",
				TierType:            domain.ExoticTierType,
			},
			2001: {
				Hash:                2001,
				Name:                "Legendary Helm",
				BucketHash:          inventory.HelmetArmor,
				ItemTypeDisplayName: "Helmet",
				TierType:            domain.LegendaryTierType,
			},
			2002: {
				Hash:                2002,
				Name:                "Ophidian Aspect",
				IconURL:             "https://www.bungie.net/icons/ophidian.png",
				BucketHash:          inventory.GauntletsArmor,
				ItemTypeDisplayName: "Gauntlets",
				TierType:            domain.ExoticTierType,
			},
			3001: {
				Hash:    3001,
				Name:    "Dawnblade",
				IconURL: "https://www.bungie.net/icons/dawnblade.png",
			},
			4001: {
				Hash:                4001,
				Name:                "Compact Defender",
				IconURL:             "https://www.bungie.net/icons/defender.png",
				BucketHash:          inventory.Energy,
				ItemTypeDisplayName: "Sidearm",
				TierType:            domain.LegendaryTierType,
			},
		},
	}

	svc := NewService(users, snaps, store, manifests)
	res, err := svc.GetCharacterTelemetry(t.Context(), Query{UserID: "u1", CharacterID: "c1"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(manifests.calls) != 1 {
		t.Fatalf("expected exactly 1 batched manifest call, got %d (%v)", len(manifests.calls), manifests.calls)
	}
	wantManifestIDs := []int64{1001, 2001, 2002, 3001, 4001}
	if !slices.Equal(manifests.calls[0], wantManifestIDs) {
		t.Fatalf("manifest lookup IDs = %v, want %v", manifests.calls[0], wantManifestIDs)
	}

	// Verify chronological matches and compact WeaponKills maps.
	if res.Matches[0].ActivityID != "act-no-weapons" || res.Matches[0].WeaponKills != nil {
		t.Fatalf("expected nil WeaponKills on act-no-weapons, got %+v", res.Matches[0])
	}
	if res.Matches[1].ActivityID != "act-unsnapshotted" || res.Matches[1].SnapshotID != "" || res.Matches[1].WeaponKills[4001] != 6 || len(res.Matches[1].WeaponKills) != 1 {
		t.Fatalf("unexpected act-unsnapshotted match: %+v", res.Matches[1])
	}
	if res.Matches[2].ActivityID != "act-snapshotted" || res.Matches[2].WeaponKills[1001] != 9 || len(res.Matches[2].WeaponKills) != 1 {
		t.Fatalf("expected summed positive weapon kills for 1001 and zero-kill 1002 omitted, got %+v", res.Matches[2].WeaponKills)
	}

	// Verify legacy snapshot hydration (kinetic weapon, exotic armor resolved via manifest, subclass).
	snapSummary := res.Snapshots["snap-legacy"]
	if snapSummary.Kinetic == nil || snapSummary.Kinetic.ItemTypeDisplayName != "Hand Cannon" ||
		snapSummary.Kinetic.TierType != domain.ExoticTierType || snapSummary.Kinetic.Icon != "https://www.bungie.net/icons/ace.png" {
		t.Fatalf("unexpected hydrated kinetic slot: %+v", snapSummary.Kinetic)
	}
	if snapSummary.ExoticArmor == nil || snapSummary.ExoticArmor.ItemHash != 2002 ||
		snapSummary.ExoticArmor.Name != "Ophidian Aspect" || snapSummary.ExoticArmor.BucketHash != inventory.GauntletsArmor ||
		snapSummary.ExoticArmor.TierType != domain.ExoticTierType || snapSummary.ExoticArmor.Icon != "https://www.bungie.net/icons/ophidian.png" {
		t.Fatalf("unexpected manifest-resolved exotic armor: %+v", snapSummary.ExoticArmor)
	}
	if snapSummary.Subclass == nil || snapSummary.Subclass.ItemHash != 3001 || snapSummary.Subclass.Name != "Dawnblade" ||
		snapSummary.Subclass.Icon != "https://www.bungie.net/icons/dawnblade.png" {
		t.Fatalf("unexpected hydrated subclass: %+v", snapSummary.Subclass)
	}

	// Verify top-level weapons dictionary includes both snapshotted and un-snapshotted weapon kills.
	if len(res.Weapons) != 2 {
		t.Fatalf("expected 2 weapons in top-level dictionary, got %+v", res.Weapons)
	}
	if w := res.Weapons[1001]; w.Name != "Ace of Spades" || w.BucketHash != inventory.Kinetic ||
		w.ItemTypeDisplayName != "Hand Cannon" || w.TierType != domain.ExoticTierType {
		t.Fatalf("unexpected weapon[1001]: %+v", w)
	}
	if w := res.Weapons[4001]; w.Name != "Compact Defender" || w.BucketHash != inventory.Energy ||
		w.ItemTypeDisplayName != "Sidearm" || w.TierType != domain.LegendaryTierType ||
		w.Icon != "https://www.bungie.net/icons/defender.png" {
		t.Fatalf("unexpected weapon[4001]: %+v", w)
	}
}

func TestGetCharacterTelemetryManifestErrorDegradesGracefully(t *testing.T) {
	base := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)

	users := &fakeUserReader{
		users: map[string]User{"u1": {ID: "u1", CharacterIDs: []string{"c1"}}},
	}
	store := &fakeMatchStore{
		matches: []RawMatch{
			{
				ActivityID: "act-1",
				Period:     base,
				WeaponKills: []RawWeaponKill{
					{ItemHash: 5001, Kills: 4, Icon: "/icons/partial.png"},
				},
			},
		},
	}
	manifests := &fakeItemManifestReader{err: errors.New("manifest firestore unavailable")}

	ctx := clog.NewContext(t.Context())
	svc := NewService(users, &fakeSnapshotReader{}, store, manifests)
	res, err := svc.GetCharacterTelemetry(ctx, Query{UserID: "u1", CharacterID: "c1"})
	if err != nil {
		t.Fatalf("expected manifest error to degrade gracefully, got %v", err)
	}
	w, ok := res.Weapons[5001]
	if !ok || w.Name != fallbackWeaponName || w.Icon != "https://www.bungie.net/icons/partial.png" {
		t.Fatalf("expected fallback weapon summary on manifest error, got ok=%v weapon=%+v", ok, w)
	}
}

func TestGetCharacterTelemetryRejectsForeignPrimaryAndMergeTargetSnapshots(t *testing.T) {
	base := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)

	users := &fakeUserReader{
		users: map[string]User{"u1": {ID: "u1", CharacterIDs: []string{"c1"}}},
	}
	snaps := &fakeSnapshotReader{
		snaps: map[string]Snapshot{
			"snap-owned": {
				ID:          "snap-owned",
				UserID:      "u1",
				CharacterID: "c1",
				Name:        "Owned Build",
			},
			"snap-other-user": {
				ID:          "snap-other-user",
				UserID:      "u2",
				CharacterID: "c1",
				Name:        "Other User Build",
			},
			"snap-other-char": {
				ID:          "snap-other-char",
				UserID:      "u1",
				CharacterID: "c2",
				Name:        "Other Character Build",
			},
			"snap-archived-foreign-target": {
				ID:           "snap-archived-foreign-target",
				UserID:       "u1",
				CharacterID:  "c1",
				Name:         "Archived Owned Source",
				MergedIntoID: "snap-foreign-target",
			},
			"snap-foreign-target": {
				ID:          "snap-foreign-target",
				UserID:      "u2",
				CharacterID: "c1",
				Name:        "Foreign Target Build",
			},
			"snap-foreign-archived": {
				ID:           "snap-foreign-archived",
				UserID:       "u2",
				CharacterID:  "c2",
				Name:         "Foreign Archived",
				MergedIntoID: "snap-unfetched-target",
			},
		},
	}
	store := &fakeMatchStore{
		matches: []RawMatch{
			{
				ActivityID:            "act-owned",
				Period:                base.Add(40 * time.Minute),
				RawSnapshotID:         "snap-owned",
				SnapshotConfidence:    ConfidenceHigh,
				RawOriginalSnapshotID: "",
			},
			{
				ActivityID:            "act-foreign-user-primary",
				Period:                base.Add(30 * time.Minute),
				RawSnapshotID:         "snap-other-user",
				RawOriginalSnapshotID: "snap-owned",
				SnapshotConfidence:    ConfidenceHigh,
			},
			{
				ActivityID:         "act-foreign-char-primary",
				Period:             base.Add(20 * time.Minute),
				RawSnapshotID:      "snap-other-char",
				SnapshotConfidence: ConfidenceHigh,
			},
			{
				ActivityID:         "act-archived-foreign-target",
				Period:             base.Add(10 * time.Minute),
				RawSnapshotID:      "snap-archived-foreign-target",
				SnapshotConfidence: ConfidenceHigh,
			},
			{
				ActivityID:         "act-foreign-archived",
				Period:             base,
				RawSnapshotID:      "snap-foreign-archived",
				SnapshotConfidence: ConfidenceHigh,
			},
		},
	}

	svc := NewService(users, snaps, store, nil)
	res, err := svc.GetCharacterTelemetry(t.Context(), Query{UserID: "u1", CharacterID: "c1"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(res.Matches) != 5 {
		t.Fatalf("expected all 5 matches retained, got %d", len(res.Matches))
	}

	byID := make(map[string]Match, len(res.Matches))
	for _, m := range res.Matches {
		byID[m.ActivityID] = m
	}

	if m := byID["act-owned"]; m.SnapshotID != "snap-owned" || m.OriginalSnapshotID != "" {
		t.Fatalf("expected owned match linked, got %+v", m)
	}
	for _, id := range []string{
		"act-foreign-user-primary",
		"act-foreign-char-primary",
		"act-archived-foreign-target",
		"act-foreign-archived",
	} {
		if m := byID[id]; m.SnapshotID != "" || m.OriginalSnapshotID != "" {
			t.Fatalf("expected foreign match %s to clear snapshot IDs, got %+v", id, m)
		}
	}

	if len(res.Snapshots) != 1 || res.Snapshots["snap-owned"].Name != "Owned Build" {
		t.Fatalf("expected only snap-owned in snapshots map, got %+v", res.Snapshots)
	}
	for _, call := range snaps.getByIDsCalls {
		if slices.Contains(call, "snap-unfetched-target") {
			t.Fatalf("expected foreign archived snapshot merge target not to be fetched, calls=%v", snaps.getByIDsCalls)
		}
	}
}

func TestGetCharacterTelemetryOriginalSnapshotBatchFallback(t *testing.T) {
	base := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)

	users := &fakeUserReader{
		users: map[string]User{"u1": {ID: "u1", CharacterIDs: []string{"c1"}}},
	}

	t.Run("retries primary-only batch when optional original snapshot decode fails", func(t *testing.T) {
		snaps := &fakeSnapshotReader{
			snaps: map[string]Snapshot{
				"snap-primary": {
					ID:          "snap-primary",
					UserID:      "u1",
					CharacterID: "c1",
					Name:        "Valid Primary Build",
				},
			},
			failOnIDs: map[string]error{
				"snap-corrupt-orig": errors.New("corrupt original snapshot document"),
			},
		}
		store := &fakeMatchStore{
			matches: []RawMatch{
				{
					ActivityID:            "act-1",
					Period:                base,
					RawSnapshotID:         "snap-primary",
					RawOriginalSnapshotID: "snap-corrupt-orig",
					SnapshotConfidence:    ConfidenceHigh,
				},
			},
		}

		ctx := clog.NewContext(t.Context())
		svc := NewService(users, snaps, store, nil)
		res, err := svc.GetCharacterTelemetry(ctx, Query{UserID: "u1", CharacterID: "c1"})
		if err != nil {
			t.Fatalf("expected fallback to succeed without failing request, got %v", err)
		}
		if len(res.Matches) != 1 || res.Matches[0].SnapshotID != "snap-primary" || res.Matches[0].OriginalSnapshotID != "" {
			t.Fatalf("expected primary preserved and corrupt original cleared, got %+v", res.Matches)
		}
		if len(res.Snapshots) != 1 || res.Snapshots["snap-primary"].Name != "Valid Primary Build" {
			t.Fatalf("expected primary snapshot summary retained, got %+v", res.Snapshots)
		}
		if len(snaps.getByIDsCalls) != 2 ||
			!slices.Equal(snaps.getByIDsCalls[0], []string{"snap-primary", "snap-corrupt-orig"}) ||
			!slices.Equal(snaps.getByIDsCalls[1], []string{"snap-primary"}) {
			t.Fatalf("expected combined batch then primary-only retry, got calls=%v", snaps.getByIDsCalls)
		}
	})

	t.Run("degrades without retry when primary was preloaded and only optional original fails", func(t *testing.T) {
		snaps := &fakeSnapshotReader{
			snaps: map[string]Snapshot{
				"snap-primary": {
					ID:          "snap-primary",
					UserID:      "u1",
					CharacterID: "c1",
					Name:        "Preloaded Primary Build",
				},
			},
			failOnIDs: map[string]error{
				"snap-corrupt-orig": errors.New("corrupt original snapshot document"),
			},
		}
		store := &fakeMatchStore{
			snapshotMatches: map[string][]RawMatch{
				"snap-primary": {
					{
						ActivityID:            "act-1",
						Period:                base,
						RawSnapshotID:         "snap-primary",
						RawOriginalSnapshotID: "snap-corrupt-orig",
						SnapshotConfidence:    ConfidenceHigh,
					},
				},
			},
		}

		ctx := clog.NewContext(t.Context())
		svc := NewService(users, snaps, store, nil)
		res, err := svc.GetCharacterTelemetry(ctx, Query{
			UserID:      "u1",
			CharacterID: "c1",
			SnapshotID:  "snap-primary",
		})
		if err != nil {
			t.Fatalf("expected preloaded primary query to degrade gracefully, got %v", err)
		}
		if len(res.Matches) != 1 || res.Matches[0].SnapshotID != "snap-primary" || res.Matches[0].OriginalSnapshotID != "" {
			t.Fatalf("expected primary preserved and corrupt original cleared, got %+v", res.Matches)
		}
		if len(snaps.getByIDsCalls) != 1 || !slices.Equal(snaps.getByIDsCalls[0], []string{"snap-corrupt-orig"}) {
			t.Fatalf("expected single failed optional lookup with no redundant retry, got calls=%v", snaps.getByIDsCalls)
		}
	})
}

func TestGetCharacterTelemetryWeaponRollsTraitsAndPrecisionKills(t *testing.T) {
	base := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)

	makeRoseItem := func(topInst, baseInst string, traitHash int, traitName, traitIcon string) domain.ItemSnapshot {
		return domain.ItemSnapshot{
			InstanceID: topInst,
			ItemHash:   1001,
			Name:       "Rose",
			Details: domain.ItemProperties{
				HasSockets: true,
				BaseInfo: domain.BaseItemInfo{
					ItemHash:            1001,
					InstanceID:          baseInst,
					Name:                "Rose",
					Icon:                "/icons/rose.png",
					BucketHash:          inventory.Kinetic,
					ItemTypeDisplayName: "Hand Cannon",
					TierType:            domain.LegendaryTierType,
				},
				Sockets: []domain.Socket{
					{PlugHash: 11, Name: "Smallbore", ItemTypeDisplayName: "Barrel", IsEnabled: new(true), IsVisible: new(true)},
					{PlugHash: 12, Name: "Accurized Rounds", ItemTypeDisplayName: "Magazine", IsEnabled: new(true), IsVisible: new(true)},
					{PlugHash: 201, Name: "Slideshot", Icon: "/icons/slideshot.png", ItemTypeDisplayName: "Trait", IsEnabled: new(true), IsVisible: new(true)},
					{PlugHash: traitHash, Name: traitName, Icon: traitIcon, ItemTypeDisplayName: "Enhanced Trait", IsEnabled: new(true), IsVisible: new(true)},
					{PlugHash: 301, Name: "Superblack", ItemTypeDisplayName: "Shader", IsEnabled: new(true), IsVisible: new(true)},
				},
			},
		}
	}

	sharedEnergy := domain.ItemSnapshot{
		InstanceID: "inst-matador-1",
		ItemHash:   1002,
		Name:       "Matador 64",
		Details: domain.ItemProperties{
			BaseInfo: domain.BaseItemInfo{
				ItemHash:            1002,
				InstanceID:          "inst-matador-1",
				Name:                "Matador 64",
				Icon:                "/icons/matador.png",
				BucketHash:          inventory.Energy,
				ItemTypeDisplayName: "Shotgun",
				TierType:            domain.LegendaryTierType,
			},
		},
	}
	sharedSubclass := domain.ItemSnapshot{
		ItemHash: 3001,
		Name:     "Nightstalker",
		Details: domain.ItemProperties{
			BaseInfo: domain.BaseItemInfo{ItemHash: 3001, Name: "Nightstalker", Icon: "/icons/nightstalker.png"},
		},
	}

	users := &fakeUserReader{
		users: map[string]User{"u1": {ID: "u1", CharacterIDs: []string{"c1"}}},
	}
	snaps := &fakeSnapshotReader{
		snaps: map[string]Snapshot{
			// Roll A (merged target): Rose instance A toggled to Precision Instrument
			"snap-roll-a-pi": {
				ID:          "snap-roll-a-pi",
				UserID:      "u1",
				CharacterID: "c1",
				Name:        "Rose Roll A (PI)",
				Loadout: domain.Loadout{
					inventory.KineticKey:  makeRoseItem("inst-rose-a", "inst-rose-a", 202, "Precision Instrument", "/icons/pi.png"),
					inventory.EnergyKey:   sharedEnergy,
					inventory.SubClassKey: sharedSubclass,
				},
			},
			// Roll A (pre-merge source): same instanceId A toggled to Kill Clip (legacy top-level itemHash string)
			"snap-roll-a-kc": {
				ID:           "snap-roll-a-kc",
				UserID:       "u1",
				CharacterID:  "c1",
				Name:         "Rose Roll A (Kill Clip)",
				MergedIntoID: "snap-roll-a-pi",
				Loadout: domain.Loadout{
					inventory.KineticKey:  makeRoseItem("1001", "inst-rose-a", 203, "Kill Clip", "/icons/kc.png"),
					inventory.EnergyKey:   sharedEnergy,
					inventory.SubClassKey: sharedSubclass,
				},
			},
			// Roll B: different Rose instanceId B with Eye of the Storm
			"snap-roll-b-eots": {
				ID:          "snap-roll-b-eots",
				UserID:      "u1",
				CharacterID: "c1",
				Name:        "Rose Roll B (EotS)",
				Loadout: domain.Loadout{
					inventory.KineticKey: makeRoseItem("inst-rose-b", "inst-rose-b", 204, "Eye of the Storm", "/icons/eots.png"),
				},
			},
		},
	}

	rawMatches := []RawMatch{
		{
			ActivityID:         "act-roll-b",
			Period:             base.Add(20 * time.Minute),
			RawSnapshotID:      "snap-roll-b-eots",
			SnapshotConfidence: ConfidenceHigh,
			WeaponKills: []RawWeaponKill{
				{ItemHash: 1001, Kills: 10, PrecisionKills: 7, Name: "Rose", Icon: "/icons/rose.png", BucketHash: inventory.Kinetic, ItemTypeDisplayName: "Hand Cannon", TierType: domain.LegendaryTierType},
				{ItemHash: 1002, Kills: 4, PrecisionKills: 0, Name: "Matador 64", Icon: "/icons/matador.png", BucketHash: inventory.Energy, ItemTypeDisplayName: "Shotgun", TierType: domain.LegendaryTierType},
			},
		},
		{
			ActivityID:            "act-roll-a-merged-kc",
			Period:                base.Add(10 * time.Minute),
			RawSnapshotID:         "snap-roll-a-pi",
			RawOriginalSnapshotID: "snap-roll-a-kc",
			SnapshotConfidence:    ConfidenceHigh,
			WeaponKills: []RawWeaponKill{
				{ItemHash: 1001, Kills: 6, PrecisionKills: 4, Name: "Rose", Icon: "/icons/rose.png", BucketHash: inventory.Kinetic, ItemTypeDisplayName: "Hand Cannon", TierType: domain.LegendaryTierType},
				{ItemHash: 1001, Kills: 2, PrecisionKills: 1},
			},
		},
		{
			ActivityID:         "act-roll-a-pi-no-crits",
			Period:             base,
			RawSnapshotID:      "snap-roll-a-pi",
			SnapshotConfidence: ConfidenceHigh,
			WeaponKills: []RawWeaponKill{
				{ItemHash: 1002, Kills: 5, PrecisionKills: 0, Name: "Matador 64", Icon: "/icons/matador.png", BucketHash: inventory.Energy, ItemTypeDisplayName: "Shotgun", TierType: domain.LegendaryTierType},
			},
		},
	}
	store := &fakeMatchStore{
		matches: rawMatches,
		snapshotMatches: map[string][]RawMatch{
			"snap-roll-a-pi": {rawMatches[1], rawMatches[2]},
		},
	}

	svc := NewService(users, snaps, store, nil)

	// Confirm the two toggled perk configurations on the same instanceId have distinct
	// canonical Loadout.Hash() identities while remaining merge-compatible via CanMerge.
	if !snaps.snaps["snap-roll-a-pi"].CanMerge(snaps.snaps["snap-roll-a-kc"]) {
		t.Fatal("expected same-instance toggled trait snapshots to be merge-compatible")
	}
	hashPI, err := snaps.snaps["snap-roll-a-pi"].Loadout.Hash()
	if err != nil {
		t.Fatalf("snap-roll-a-pi Hash() error = %v", err)
	}
	hashKC, err := snaps.snaps["snap-roll-a-kc"].Loadout.Hash()
	if err != nil {
		t.Fatalf("snap-roll-a-kc Hash() error = %v", err)
	}
	if hashPI == hashKC {
		t.Fatalf("expected distinct canonical hashes for toggled trait configurations (%q)", hashPI)
	}

	t.Run("character-wide telemetry distinguishes rolls, preserves merged perk toggle, and projects precisionKills", func(t *testing.T) {
		res, err := svc.GetCharacterTelemetry(t.Context(), Query{UserID: "u1", CharacterID: "c1"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		rollB := res.Snapshots["snap-roll-b-eots"].Kinetic
		rollAPI := res.Snapshots["snap-roll-a-pi"].Kinetic
		rollAKC := res.Snapshots["snap-roll-a-kc"].Kinetic
		if rollB == nil || rollAPI == nil || rollAKC == nil {
			t.Fatalf("expected kinetic summaries for all three snapshots, got %+v", res.Snapshots)
		}

		// Multi-roll distinction: same itemHash (1001), distinct canonical instanceIds.
		if rollB.InstanceID != "inst-rose-b" || rollAPI.InstanceID != "inst-rose-a" || rollAKC.InstanceID != "inst-rose-a" {
			t.Fatalf("unexpected instanceIds: rollB=%q rollAPI=%q rollAKC=%q", rollB.InstanceID, rollAPI.InstanceID, rollAKC.InstanceID)
		}

		// Trait perk filtering & multi-perk toggle preservation across merge.
		wantPI := []TraitPerk{
			{Hash: 201, Name: "Slideshot", Icon: "https://www.bungie.net/icons/slideshot.png"},
			{Hash: 202, Name: "Precision Instrument", Icon: "https://www.bungie.net/icons/pi.png"},
		}
		wantKC := []TraitPerk{
			{Hash: 201, Name: "Slideshot", Icon: "https://www.bungie.net/icons/slideshot.png"},
			{Hash: 203, Name: "Kill Clip", Icon: "https://www.bungie.net/icons/kc.png"},
		}
		wantEotS := []TraitPerk{
			{Hash: 201, Name: "Slideshot", Icon: "https://www.bungie.net/icons/slideshot.png"},
			{Hash: 204, Name: "Eye of the Storm", Icon: "https://www.bungie.net/icons/eots.png"},
		}
		if !slices.Equal(rollAPI.TraitPerks, wantPI) {
			t.Fatalf("rollAPI traitPerks = %+v, want %+v", rollAPI.TraitPerks, wantPI)
		}
		if !slices.Equal(rollAKC.TraitPerks, wantKC) {
			t.Fatalf("pre-merge rollAKC traitPerks = %+v, want %+v", rollAKC.TraitPerks, wantKC)
		}
		if !slices.Equal(rollB.TraitPerks, wantEotS) {
			t.Fatalf("rollB traitPerks = %+v, want %+v", rollB.TraitPerks, wantEotS)
		}

		// Top-level weapons dictionary must stay definition-level (no instanceId or traitPerks).
		if w := res.Weapons[1001]; w.InstanceID != "" || len(w.TraitPerks) != 0 {
			t.Fatalf("expected top-level weapons[1001] to omit instanceId and traitPerks, got %+v", w)
		}

		// Per-match weaponPrecisionKills assertions (chronological: act-roll-a-pi-no-crits, act-roll-a-merged-kc, act-roll-b).
		if m0 := res.Matches[0]; m0.ActivityID != "act-roll-a-pi-no-crits" || m0.WeaponPrecisionKills != nil || m0.WeaponKills[1002] != 5 {
			t.Fatalf("expected nil weaponPrecisionKills when all precision counts are 0, got %+v", m0)
		}
		if m1 := res.Matches[1]; m1.ActivityID != "act-roll-a-merged-kc" || m1.SnapshotID != "snap-roll-a-pi" ||
			m1.OriginalSnapshotID != "snap-roll-a-kc" || m1.WeaponKills[1001] != 8 || m1.WeaponPrecisionKills[1001] != 5 {
			t.Fatalf("expected summed precision kills and originalSnapshotId on merged match, got %+v", m1)
		}
		if m2 := res.Matches[2]; m2.ActivityID != "act-roll-b" || len(m2.WeaponPrecisionKills) != 1 || m2.WeaponPrecisionKills[1001] != 7 {
			t.Fatalf("expected only positive precisionKills on act-roll-b, got %+v", m2)
		}
	})

	t.Run("snapshotId filtered query preserves pre-merge originalSnapshotId trait perks", func(t *testing.T) {
		res, err := svc.GetCharacterTelemetry(t.Context(), Query{
			UserID:      "u1",
			CharacterID: "c1",
			SnapshotID:  "snap-roll-a-pi",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		orig := res.Snapshots["snap-roll-a-kc"]
		if orig.Kinetic == nil || len(orig.Kinetic.TraitPerks) != 2 || orig.Kinetic.TraitPerks[1].Name != "Kill Clip" {
			t.Fatalf("expected pre-merge Kill Clip trait perks on snapshot-filtered query, got %+v", orig.Kinetic)
		}
	})
}

func TestGetCharacterTelemetryProjectsSnapshotFocusState(t *testing.T) {
	base := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	focusedAt := base.Add(-2 * time.Hour)

	users := &fakeUserReader{users: map[string]User{"u1": {ID: "u1", CharacterIDs: []string{"c1"}}}}
	snaps := &fakeSnapshotReader{
		snaps: map[string]Snapshot{
			"snap-focused": {
				ID:          "snap-focused",
				Name:        "Focus Build",
				UserID:      "u1",
				CharacterID: "c1",
				IsFocused:   true,
				FocusedAt:   new(focusedAt),
			},
			"snap-archived": {
				ID:           "snap-archived",
				Name:         "Merged Build",
				UserID:       "u1",
				CharacterID:  "c1",
				MergedIntoID: "snap-focused",
				IsFocused:    true,
				FocusedAt:    new(focusedAt),
			},
			"snap-regular": {
				ID:          "snap-regular",
				Name:        "Regular Build",
				UserID:      "u1",
				CharacterID: "c1",
			},
		},
	}
	store := &fakeMatchStore{
		matches: []RawMatch{
			{
				ActivityID:            "act-1",
				Period:                base,
				RawSnapshotID:         "snap-focused",
				RawOriginalSnapshotID: "snap-archived",
				SnapshotConfidence:    ConfidenceHigh,
			},
			{
				ActivityID:         "act-2",
				Period:             base.Add(time.Minute),
				RawSnapshotID:      "snap-regular",
				SnapshotConfidence: ConfidenceHigh,
			},
		},
	}

	svc := NewService(users, snaps, store, nil)
	res, err := svc.GetCharacterTelemetry(t.Context(), Query{UserID: "u1", CharacterID: "c1"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	focused := res.Snapshots["snap-focused"]
	if !focused.IsFocused || focused.FocusedAt == nil || !focused.FocusedAt.Equal(focusedAt) {
		t.Fatalf("expected focused summary with focusedAt=%v, got %+v", focusedAt, focused)
	}
	archived := res.Snapshots["snap-archived"]
	if archived.IsFocused || archived.FocusedAt != nil {
		t.Fatalf("expected archived snapshot summary unfocused, got %+v", archived)
	}
	regular := res.Snapshots["snap-regular"]
	if regular.IsFocused || regular.FocusedAt != nil {
		t.Fatalf("expected regular snapshot summary unfocused, got %+v", regular)
	}
}

func TestGetCharacterTelemetryIntrinsicFrameExtractionAndFallback(t *testing.T) {
	base := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)

	users := &fakeUserReader{
		users: map[string]User{"u1": {ID: "u1", CharacterIDs: []string{"c1"}}},
	}

	t.Run("hydrates inline sockets, legacy untyped sockets, sparse snapshots, and match-only weapons", func(t *testing.T) {
		snaps := &fakeSnapshotReader{
			snaps: map[string]Snapshot{
				"snap-inline": {
					ID:          "snap-inline",
					UserID:      "u1",
					CharacterID: "c1",
					Name:        "Inline Build",
					Loadout: domain.Loadout{
						inventory.KineticKey: {
							ItemHash: 1001,
							Name:     "Rose",
							Details: domain.ItemProperties{
								BaseInfo: domain.BaseItemInfo{
									ItemHash:            1001,
									Name:                "Rose",
									Icon:                "/icons/rose.png",
									BucketHash:          inventory.Kinetic,
									ItemTypeDisplayName: "Hand Cannon",
									TierType:            domain.LegendaryTierType,
								},
								Sockets: []domain.Socket{
									{
										PlugHash:            3661387068,
										Name:                "Lightweight Frame",
										Icon:                "/icons/lightweight.png",
										ItemTypeDisplayName: "Enhanced Intrinsic",
										IsEnabled:           new(true),
										IsVisible:           new(true),
									},
								},
							},
						},
					},
				},
				"snap-untyped": {
					ID:          "snap-untyped",
					UserID:      "u1",
					CharacterID: "c1",
					Name:        "Legacy Untyped Sockets",
					Loadout: domain.Loadout{
						inventory.KineticKey: {
							ItemHash: 1002,
							Name:     "Traveler's Chosen",
							Details: domain.ItemProperties{
								BaseInfo: domain.BaseItemInfo{
									ItemHash:            1002,
									Name:                "Traveler's Chosen",
									Icon:                "/icons/travelers.png",
									BucketHash:          inventory.Kinetic,
									ItemTypeDisplayName: "Sidearm",
									TierType:            domain.ExoticTierType,
								},
								Sockets: []domain.Socket{
									{PlugHash: 445755707, Name: "QuickDot SAS", IsEnabled: new(true), IsVisible: new(true)},
									{PlugHash: 975429949, Name: "Gathering Light", IsEnabled: new(true), IsVisible: new(true)},
								},
							},
						},
					},
				},
				"snap-socketless": {
					ID:          "snap-socketless",
					UserID:      "u1",
					CharacterID: "c1",
					Name:        "Historical Socketless",
					Loadout: domain.Loadout{
						inventory.KineticKey: {
							ItemHash: 1003,
							Name:     "Ace of Spades",
							Details: domain.ItemProperties{
								BaseInfo: domain.BaseItemInfo{
									ItemHash:            1003,
									Name:                "Ace of Spades",
									Icon:                "/icons/ace.png",
									BucketHash:          inventory.Kinetic,
									ItemTypeDisplayName: "Hand Cannon",
									TierType:            domain.ExoticTierType,
								},
							},
						},
						inventory.EnergyKey: {
							ItemHash: 1004,
							Name:     "Igneous Hammer",
							Details: domain.ItemProperties{
								BaseInfo: domain.BaseItemInfo{
									ItemHash:            1004,
									Name:                "Igneous Hammer",
									Icon:                "/icons/igneous.png",
									BucketHash:          inventory.Energy,
									ItemTypeDisplayName: "Hand Cannon",
									TierType:            domain.LegendaryTierType,
								},
							},
						},
						inventory.PowerKey: {
							ItemHash: 1005,
							Name:     "Mystery Launcher",
							Details: domain.ItemProperties{
								BaseInfo: domain.BaseItemInfo{
									ItemHash:            1005,
									Name:                "Mystery Launcher",
									Icon:                "/icons/mystery.png",
									BucketHash:          inventory.Power,
									ItemTypeDisplayName: "Rocket Launcher",
									TierType:            domain.LegendaryTierType,
								},
							},
						},
					},
				},
			},
		}

		store := &fakeMatchStore{
			matches: []RawMatch{
				{
					ActivityID:         "act-1",
					Period:             base.Add(20 * time.Minute),
					RawSnapshotID:      "snap-inline",
					SnapshotConfidence: ConfidenceHigh,
					WeaponKills: []RawWeaponKill{
						{ItemHash: 1001, Kills: 8, Name: "Rose", Icon: "/icons/rose.png", BucketHash: inventory.Kinetic, ItemTypeDisplayName: "Hand Cannon", TierType: domain.LegendaryTierType},
					},
				},
				{
					ActivityID:         "act-2",
					Period:             base.Add(10 * time.Minute),
					RawSnapshotID:      "snap-untyped",
					SnapshotConfidence: ConfidenceHigh,
					WeaponKills: []RawWeaponKill{
						{ItemHash: 1002, Kills: 5, Name: "Traveler's Chosen", Icon: "/icons/travelers.png", BucketHash: inventory.Kinetic, ItemTypeDisplayName: "Sidearm", TierType: domain.ExoticTierType},
					},
				},
				{
					ActivityID:         "act-3",
					Period:             base,
					RawSnapshotID:      "snap-socketless",
					SnapshotConfidence: ConfidenceHigh,
					WeaponKills: []RawWeaponKill{
						{ItemHash: 1003, Kills: 6, Name: "Ace of Spades", Icon: "/icons/ace.png", BucketHash: inventory.Kinetic, ItemTypeDisplayName: "Hand Cannon", TierType: domain.ExoticTierType},
						{ItemHash: 4001, Kills: 4, Name: "Matador 64", Icon: "/icons/matador.png", BucketHash: inventory.Energy, ItemTypeDisplayName: "Shotgun", TierType: domain.LegendaryTierType},
					},
				},
			},
		}

		manifests := &fakeItemManifestReader{
			items: map[int64]domain.ItemManifest{
				445755707: {Hash: 445755707, Name: "QuickDot SAS", ItemTypeDisplayName: "Sight"},
				975429949: {Hash: 975429949, Name: "Gathering Light", IconURL: "/icons/gathering.png", ItemTypeDisplayName: "Intrinsic"},
				1003: {
					Hash:                      1003,
					Name:                      "Ace of Spades",
					IconURL:                   "https://www.bungie.net/icons/ace.png",
					BucketHash:                inventory.Kinetic,
					ItemTypeDisplayName:       "Hand Cannon",
					TierType:                  domain.ExoticTierType,
					IntrinsicSocketPlugHashes: []int64{647617635},
				},
				1004: {
					Hash:                      1004,
					Name:                      "Igneous Hammer",
					IconURL:                   "https://www.bungie.net/icons/igneous.png",
					BucketHash:                inventory.Energy,
					ItemTypeDisplayName:       "Hand Cannon",
					TierType:                  domain.LegendaryTierType,
					IntrinsicSocketPlugHashes: []int64{1831499663},
				},
				4001: {
					Hash:                      4001,
					Name:                      "Matador 64",
					IconURL:                   "https://www.bungie.net/icons/matador.png",
					BucketHash:                inventory.Energy,
					ItemTypeDisplayName:       "Shotgun",
					TierType:                  domain.LegendaryTierType,
					IntrinsicSocketPlugHashes: []int64{1322370662},
				},
				647617635:  {Hash: 647617635, Name: "Memento Mori", IconURL: "/icons/memento.png", ItemTypeDisplayName: "Intrinsic"},
				1831499663: {Hash: 1831499663, Name: "Aggressive Frame", IconURL: "/icons/aggressive.png", ItemTypeDisplayName: "Intrinsic"},
				1322370662: {Hash: 1322370662, Name: "Precision Frame", IconURL: "/icons/precision.png", ItemTypeDisplayName: "Intrinsic"},
			},
		}

		svc := NewService(users, snaps, store, manifests)
		res, err := svc.GetCharacterTelemetry(t.Context(), Query{UserID: "u1", CharacterID: "c1"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		// Inline weapon (1001) should not trigger a manifest lookup; only missing weapons/plugs are fetched.
		if len(manifests.calls) != 2 {
			t.Fatalf("expected 2 batched manifest calls (items + intrinsic plugs), got %d (%v)", len(manifests.calls), manifests.calls)
		}
		if slices.Contains(manifests.calls[0], 1001) {
			t.Fatalf("did not expect complete inline weapon 1001 in manifest batch, got %v", manifests.calls[0])
		}
		wantPlugBatch := []int64{647617635, 1322370662, 1831499663}
		if !slices.Equal(manifests.calls[1], wantPlugBatch) {
			t.Fatalf("intrinsic plug batch = %v, want %v", manifests.calls[1], wantPlugBatch)
		}

		wantRoseFrame := IntrinsicFrame{Hash: 3661387068, Name: "Lightweight Frame", Icon: "https://www.bungie.net/icons/lightweight.png"}
		wantTravelersFrame := IntrinsicFrame{Hash: 975429949, Name: "Gathering Light", Icon: "https://www.bungie.net/icons/gathering.png"}
		wantAceFrame := IntrinsicFrame{Hash: 647617635, Name: "Memento Mori", Icon: "https://www.bungie.net/icons/memento.png"}
		wantIgneousFrame := IntrinsicFrame{Hash: 1831499663, Name: "Aggressive Frame", Icon: "https://www.bungie.net/icons/aggressive.png"}
		wantMatadorFrame := IntrinsicFrame{Hash: 1322370662, Name: "Precision Frame", Icon: "https://www.bungie.net/icons/precision.png"}

		if got := res.Snapshots["snap-inline"].Kinetic.IntrinsicFrame; got != wantRoseFrame {
			t.Fatalf("snap-inline kinetic intrinsicFrame = %+v, want %+v", got, wantRoseFrame)
		}
		if got := res.Snapshots["snap-untyped"].Kinetic.IntrinsicFrame; got != wantTravelersFrame {
			t.Fatalf("snap-untyped kinetic intrinsicFrame = %+v, want %+v", got, wantTravelersFrame)
		}
		if got := res.Snapshots["snap-socketless"].Kinetic.IntrinsicFrame; got != wantAceFrame {
			t.Fatalf("snap-socketless kinetic intrinsicFrame = %+v, want %+v", got, wantAceFrame)
		}
		if got := res.Snapshots["snap-socketless"].Energy.IntrinsicFrame; got != wantIgneousFrame {
			t.Fatalf("snap-socketless energy intrinsicFrame = %+v, want %+v", got, wantIgneousFrame)
		}
		if got := res.Snapshots["snap-socketless"].Power.IntrinsicFrame; got.IsValid() {
			t.Fatalf("expected unknown power weapon to omit intrinsicFrame, got %+v", got)
		}

		if got := res.Weapons[1001].IntrinsicFrame; got != wantRoseFrame {
			t.Fatalf("weapons[1001] intrinsicFrame = %+v, want %+v", got, wantRoseFrame)
		}
		if got := res.Weapons[1002].IntrinsicFrame; got != wantTravelersFrame {
			t.Fatalf("weapons[1002] intrinsicFrame = %+v, want %+v", got, wantTravelersFrame)
		}
		if got := res.Weapons[1003].IntrinsicFrame; got != wantAceFrame {
			t.Fatalf("weapons[1003] intrinsicFrame = %+v, want %+v", got, wantAceFrame)
		}
		if got := res.Weapons[4001].IntrinsicFrame; got != wantMatadorFrame {
			t.Fatalf("weapons[4001] intrinsicFrame = %+v, want %+v", got, wantMatadorFrame)
		}
	})

	t.Run("degrades gracefully when intrinsic plug manifest lookup fails", func(t *testing.T) {
		store := &fakeMatchStore{
			matches: []RawMatch{
				{
					ActivityID:         "act-1",
					Period:             base,
					SnapshotConfidence: ConfidenceNoMatch,
					WeaponKills: []RawWeaponKill{
						{ItemHash: 4001, Kills: 3},
					},
				},
			},
		}
		manifests := &failingSecondManifestReader{
			firstItems: map[int64]domain.ItemManifest{
				4001: {
					Hash:                      4001,
					Name:                      "Matador 64",
					BucketHash:                inventory.Energy,
					ItemTypeDisplayName:       "Shotgun",
					TierType:                  domain.LegendaryTierType,
					IntrinsicSocketPlugHashes: []int64{1322370662},
				},
			},
			secondErr: errors.New("plug lookup failed"),
		}

		ctx := clog.NewContext(t.Context())
		svc := NewService(users, &fakeSnapshotReader{}, store, manifests)
		res, err := svc.GetCharacterTelemetry(ctx, Query{UserID: "u1", CharacterID: "c1"})
		if err != nil {
			t.Fatalf("expected graceful degradation on plug lookup error, got %v", err)
		}
		w := res.Weapons[4001]
		if w.Name != "Matador 64" || w.IntrinsicFrame.IsValid() {
			t.Fatalf("expected weapon metadata preserved and intrinsicFrame omitted, got %+v", w)
		}
	})

	t.Run("prefers observed snapshot frames over manifest defaults in mixed history", func(t *testing.T) {
		snaps := &fakeSnapshotReader{
			snaps: map[string]Snapshot{
				// Sorts alphabetically before snap-b-enhanced to ensure manifest defaults never shadow observed frames.
				"snap-a-socketless": {
					ID:          "snap-a-socketless",
					UserID:      "u1",
					CharacterID: "c1",
					Name:        "Socketless Palindrome",
					Loadout: domain.Loadout{
						inventory.EnergyKey: {
							ItemHash: 1001,
							Name:     "The Palindrome (Adept)",
							Details: domain.ItemProperties{
								BaseInfo: domain.BaseItemInfo{
									ItemHash:            1001,
									Name:                "The Palindrome (Adept)",
									Icon:                "/icons/palindrome.png",
									BucketHash:          inventory.Energy,
									ItemTypeDisplayName: "Hand Cannon",
									TierType:            domain.LegendaryTierType,
								},
							},
						},
					},
				},
				"snap-b-enhanced": {
					ID:          "snap-b-enhanced",
					UserID:      "u1",
					CharacterID: "c1",
					Name:        "Enhanced Palindrome",
					Loadout: domain.Loadout{
						inventory.EnergyKey: {
							ItemHash: 1001,
							Name:     "The Palindrome (Adept)",
							Details: domain.ItemProperties{
								BaseInfo: domain.BaseItemInfo{
									ItemHash:            1001,
									Name:                "The Palindrome (Adept)",
									Icon:                "/icons/palindrome.png",
									BucketHash:          inventory.Energy,
									ItemTypeDisplayName: "Hand Cannon",
									TierType:            domain.LegendaryTierType,
								},
								Sockets: []domain.Socket{
									{
										PlugHash:            489506521,
										Name:                "Adaptive Frame",
										Icon:                "/icons/adaptive-enhanced.png",
										ItemTypeDisplayName: "Enhanced Intrinsic",
										IsEnabled:           new(true),
										IsVisible:           new(true),
									},
								},
							},
						},
					},
				},
				// Sorts alphabetically before snap-d-untyped to verify observed legacy socket beats manifest default.
				"snap-c-socketless": {
					ID:          "snap-c-socketless",
					UserID:      "u1",
					CharacterID: "c1",
					Name:        "Socketless Sidearm",
					Loadout: domain.Loadout{
						inventory.KineticKey: {
							ItemHash: 1002,
							Name:     "Traveler's Chosen",
							Details: domain.ItemProperties{
								BaseInfo: domain.BaseItemInfo{
									ItemHash:            1002,
									Name:                "Traveler's Chosen",
									Icon:                "/icons/travelers.png",
									BucketHash:          inventory.Kinetic,
									ItemTypeDisplayName: "Sidearm",
									TierType:            domain.ExoticTierType,
								},
							},
						},
					},
				},
				"snap-d-untyped": {
					ID:          "snap-d-untyped",
					UserID:      "u1",
					CharacterID: "c1",
					Name:        "Legacy Untyped Sidearm",
					Loadout: domain.Loadout{
						inventory.KineticKey: {
							ItemHash: 1002,
							Name:     "Traveler's Chosen",
							Details: domain.ItemProperties{
								BaseInfo: domain.BaseItemInfo{
									ItemHash:            1002,
									Name:                "Traveler's Chosen",
									Icon:                "/icons/travelers.png",
									BucketHash:          inventory.Kinetic,
									ItemTypeDisplayName: "Sidearm",
									TierType:            domain.ExoticTierType,
								},
								Sockets: []domain.Socket{
									{PlugHash: 975429949, Name: "Gathering Light", IsEnabled: new(true), IsVisible: new(true)},
								},
							},
						},
					},
				},
			},
		}

		store := &fakeMatchStore{
			matches: []RawMatch{
				{
					ActivityID:         "act-1",
					Period:             base.Add(30 * time.Minute),
					RawSnapshotID:      "snap-b-enhanced",
					SnapshotConfidence: ConfidenceHigh,
					WeaponKills: []RawWeaponKill{
						{ItemHash: 1001, Kills: 9, Name: "The Palindrome (Adept)", Icon: "/icons/palindrome.png", BucketHash: inventory.Energy, ItemTypeDisplayName: "Hand Cannon", TierType: domain.LegendaryTierType},
					},
				},
				{
					ActivityID:         "act-2",
					Period:             base.Add(20 * time.Minute),
					RawSnapshotID:      "snap-a-socketless",
					SnapshotConfidence: ConfidenceHigh,
				},
				{
					ActivityID:         "act-3",
					Period:             base.Add(10 * time.Minute),
					RawSnapshotID:      "snap-d-untyped",
					SnapshotConfidence: ConfidenceHigh,
					WeaponKills: []RawWeaponKill{
						{ItemHash: 1002, Kills: 5, Name: "Traveler's Chosen", Icon: "/icons/travelers.png", BucketHash: inventory.Kinetic, ItemTypeDisplayName: "Sidearm", TierType: domain.ExoticTierType},
					},
				},
				{
					ActivityID:         "act-4",
					Period:             base,
					RawSnapshotID:      "snap-c-socketless",
					SnapshotConfidence: ConfidenceHigh,
				},
			},
		}

		manifests := &fakeItemManifestReader{
			items: map[int64]domain.ItemManifest{
				1001: {
					Hash:                      1001,
					Name:                      "The Palindrome (Adept)",
					IconURL:                   "https://www.bungie.net/icons/palindrome.png",
					BucketHash:                inventory.Energy,
					ItemTypeDisplayName:       "Hand Cannon",
					TierType:                  domain.LegendaryTierType,
					IntrinsicSocketPlugHashes: []int64{1294026524},
				},
				1294026524: {
					Hash:                1294026524,
					Name:                "Adaptive Frame",
					IconURL:             "/icons/adaptive-default.png",
					ItemTypeDisplayName: "Intrinsic",
				},
				1002: {
					Hash:                      1002,
					Name:                      "Traveler's Chosen",
					IconURL:                   "https://www.bungie.net/icons/travelers.png",
					BucketHash:                inventory.Kinetic,
					ItemTypeDisplayName:       "Sidearm",
					TierType:                  domain.ExoticTierType,
					IntrinsicSocketPlugHashes: []int64{111},
				},
				111: {
					Hash:                111,
					Name:                "Default Sidearm Frame",
					IconURL:             "/icons/default-sidearm.png",
					ItemTypeDisplayName: "Intrinsic",
				},
				975429949: {
					Hash:                975429949,
					Name:                "Gathering Light",
					IconURL:             "/icons/gathering.png",
					ItemTypeDisplayName: "Intrinsic",
				},
			},
		}

		svc := NewService(users, snaps, store, manifests)
		res, err := svc.GetCharacterTelemetry(t.Context(), Query{UserID: "u1", CharacterID: "c1"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		wantEnhanced := IntrinsicFrame{Hash: 489506521, Name: "Adaptive Frame", Icon: "https://www.bungie.net/icons/adaptive-enhanced.png"}
		wantDefault := IntrinsicFrame{Hash: 1294026524, Name: "Adaptive Frame", Icon: "https://www.bungie.net/icons/adaptive-default.png"}
		wantLegacy := IntrinsicFrame{Hash: 975429949, Name: "Gathering Light", Icon: "https://www.bungie.net/icons/gathering.png"}
		wantDefaultSidearm := IntrinsicFrame{Hash: 111, Name: "Default Sidearm Frame", Icon: "https://www.bungie.net/icons/default-sidearm.png"}

		if got := res.Snapshots["snap-b-enhanced"].Energy.IntrinsicFrame; got != wantEnhanced {
			t.Fatalf("snap-b-enhanced energy intrinsicFrame = %+v, want %+v", got, wantEnhanced)
		}
		if got := res.Snapshots["snap-a-socketless"].Energy.IntrinsicFrame; got != wantDefault {
			t.Fatalf("snap-a-socketless energy intrinsicFrame = %+v, want %+v", got, wantDefault)
		}
		if got := res.Weapons[1001].IntrinsicFrame; got != wantEnhanced {
			t.Fatalf("weapons[1001] intrinsicFrame = %+v, want observed enhanced frame %+v", got, wantEnhanced)
		}

		if got := res.Snapshots["snap-d-untyped"].Kinetic.IntrinsicFrame; got != wantLegacy {
			t.Fatalf("snap-d-untyped kinetic intrinsicFrame = %+v, want %+v", got, wantLegacy)
		}
		if got := res.Snapshots["snap-c-socketless"].Kinetic.IntrinsicFrame; got != wantDefaultSidearm {
			t.Fatalf("snap-c-socketless kinetic intrinsicFrame = %+v, want %+v", got, wantDefaultSidearm)
		}
		if got := res.Weapons[1002].IntrinsicFrame; got != wantLegacy {
			t.Fatalf("weapons[1002] intrinsicFrame = %+v, want observed legacy frame %+v", got, wantLegacy)
		}
	})

	t.Run("isolates optional frame lookup failures from core gear hydration", func(t *testing.T) {
		snaps := &fakeSnapshotReader{
			snaps: map[string]Snapshot{
				"snap-legacy-core": {
					ID:          "snap-legacy-core",
					UserID:      "u1",
					CharacterID: "c1",
					Name:        "Legacy Build",
					Loadout: domain.Loadout{
						inventory.KineticKey: {
							ItemHash: 1001,
							Name:     "Traveler's Chosen",
							Details: domain.ItemProperties{
								BaseInfo: domain.BaseItemInfo{ItemHash: 1001},
								Sockets: []domain.Socket{
									{PlugHash: 975429949, Name: "Gathering Light", IsEnabled: new(true), IsVisible: new(true)},
								},
							},
						},
						inventory.GauntletsArmorKey: {
							ItemHash: 2002,
							Name:     "Ophidian Aspect",
						},
						inventory.SubClassKey: {
							ItemHash: 3001,
						},
					},
				},
			},
		}
		store := &fakeMatchStore{
			matches: []RawMatch{
				{
					ActivityID:         "act-1",
					Period:             base,
					RawSnapshotID:      "snap-legacy-core",
					SnapshotConfidence: ConfidenceHigh,
					WeaponKills: []RawWeaponKill{
						{ItemHash: 1001, Kills: 4},
					},
				},
			},
		}
		manifests := &failingSecondManifestReader{
			firstItems: map[int64]domain.ItemManifest{
				1001: {
					Hash:                1001,
					Name:                "Traveler's Chosen",
					IconURL:             "https://www.bungie.net/icons/travelers.png",
					BucketHash:          inventory.Kinetic,
					ItemTypeDisplayName: "Sidearm",
					TierType:            domain.ExoticTierType,
				},
				2002: {
					Hash:                2002,
					Name:                "Ophidian Aspect",
					IconURL:             "https://www.bungie.net/icons/ophidian.png",
					BucketHash:          inventory.GauntletsArmor,
					ItemTypeDisplayName: "Gauntlets",
					TierType:            domain.ExoticTierType,
				},
				3001: {
					Hash:    3001,
					Name:    "Dawnblade",
					IconURL: "https://www.bungie.net/icons/dawnblade.png",
				},
			},
			secondErr: errors.New("corrupt plug doc"),
		}

		ctx := clog.NewContext(t.Context())
		svc := NewService(users, snaps, store, manifests)
		res, err := svc.GetCharacterTelemetry(ctx, Query{UserID: "u1", CharacterID: "c1"})
		if err != nil {
			t.Fatalf("expected isolated frame lookup error to degrade gracefully, got %v", err)
		}

		snap := res.Snapshots["snap-legacy-core"]
		if snap.Kinetic == nil || snap.Kinetic.Name != "Traveler's Chosen" || snap.Kinetic.TierType != domain.ExoticTierType ||
			snap.Kinetic.ItemTypeDisplayName != "Sidearm" || snap.Kinetic.Icon != "https://www.bungie.net/icons/travelers.png" {
			t.Fatalf("expected core kinetic metadata preserved despite frame lookup failure, got %+v", snap.Kinetic)
		}
		if snap.Kinetic.IntrinsicFrame.IsValid() {
			t.Fatalf("expected intrinsicFrame omitted on plug lookup failure, got %+v", snap.Kinetic.IntrinsicFrame)
		}
		if snap.ExoticArmor == nil || snap.ExoticArmor.Name != "Ophidian Aspect" {
			t.Fatalf("expected core exotic armor hydrated despite frame lookup failure, got %+v", snap.ExoticArmor)
		}
		if snap.Subclass == nil || snap.Subclass.Name != "Dawnblade" {
			t.Fatalf("expected core subclass hydrated despite frame lookup failure, got %+v", snap.Subclass)
		}
	})
}

type failingSecondManifestReader struct {
	firstItems map[int64]domain.ItemManifest
	secondErr  error
	calls      int
}

func (f *failingSecondManifestReader) GetItemsByIDs(_ context.Context, _ []int64) (map[int64]domain.ItemManifest, error) {
	f.calls++
	if f.calls == 1 {
		return f.firstItems, nil
	}
	return nil, f.secondErr
}
