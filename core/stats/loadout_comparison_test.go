package stats

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"oneTrick/core/domain"
	"oneTrick/core/gamemode"
	"oneTrick/core/inventory"
)

func TestLoadoutComparisonPreservesSelectionAndUsesPlaylistTotals(t *testing.T) {
	owner := domain.User{ID: "player", CharacterIDs: []string{"100"}}
	first := domain.CharacterSnapshot{ID: "first", UserID: owner.ID, CharacterID: "100"}
	second := domain.CharacterSnapshot{ID: "second", UserID: owner.ID, CharacterID: "100"}
	third := domain.CharacterSnapshot{ID: "third", UserID: owner.ID, CharacterID: "100"}
	reader := &fakeSnapshotService{
		getByIDsFn: func(_ context.Context, ids []string) ([]domain.CharacterSnapshot, error) {
			if !slices.Equal(ids, []string{"second", "third", "first"}) {
				t.Fatalf("unexpected snapshot IDs: %v", ids)
			}
			return []domain.CharacterSnapshot{first, second, third}, nil
		},
	}
	store := &fakeStatsStore{
		fn: func(_ context.Context, characterID, mode string) ([]CharacterMatchStat, error) {
			if characterID != "100" {
				t.Fatalf("unexpected character: %s", characterID)
			}
			matches := []CharacterMatchStat{
				{SnapshotID: "second", Won: true, Kills: 4, Deaths: 2},
				{SnapshotID: "second", Kills: 2, Deaths: 1},
				{SnapshotID: "first", Kills: 2},
			}
			if mode == "" {
				return append(matches, CharacterMatchStat{SnapshotID: "third", Kills: 1, Deaths: 1, Won: true}), nil
			}
			if mode != gamemode.Trials {
				t.Fatalf("unexpected game mode: %s", mode)
			}
			return matches, nil
		},
	}
	service := NewService(store, nil, reader, nil, nil)
	params := LoadoutComparisonParams{
		UserID: owner.ID, CharacterID: "100", SnapshotIDs: []string{"second", "third", "first"}, GameMode: gamemode.Trials,
	}
	comparison, err := service.GetLoadoutComparison(t.Context(), owner, params)
	if err != nil {
		t.Fatal(err)
	}
	items := comparison.Items
	if len(items) != 3 || len(comparison.UnavailableSnapshotIDs) != 0 ||
		items[0].Snapshot.ID != "second" || items[0].MatchesPlayed != 2 || items[0].KD != 2 || items[0].WinRate != 0.5 ||
		items[1].Snapshot.ID != "third" || items[1].MatchesPlayed != 0 ||
		items[2].Snapshot.ID != "first" || items[2].MatchesPlayed != 1 || items[2].KD != 2 || items[2].WinRate != 0 {
		t.Fatalf("unexpected Trials comparison: %+v", comparison)
	}
	if reader.getByIDsHits.Load() != 2 || store.calls.Load() != 1 {
		t.Fatal("comparison should read snapshots in a batch before and after reading totals once")
	}

	params.GameMode = gamemode.All
	comparison, err = service.GetLoadoutComparison(t.Context(), owner, params)
	if err != nil || comparison.Items[1].MatchesPlayed != 1 || comparison.Items[1].WinRate != 1 {
		t.Fatalf("unexpected all-history comparison: %+v, %v", comparison, err)
	}
}

func TestLoadoutComparisonUnavailableSnapshots(t *testing.T) {
	owner := domain.User{ID: "player", CharacterIDs: []string{"100"}}
	snapshots := &fakeSnapshotService{byID: map[string]*domain.CharacterSnapshot{
		"active":  {ID: "active", UserID: owner.ID, CharacterID: "100"},
		"merged":  {ID: "merged", UserID: owner.ID, CharacterID: "100", MergedIntoID: "active"},
		"other":   {ID: "other", UserID: "other-player", CharacterID: "100"},
		"wrong":   {ID: "wrong", UserID: owner.ID, CharacterID: "200"},
		"unowned": {ID: "unowned", CharacterID: "100"},
	}}
	store := &fakeStatsStore{}
	service := NewService(store, nil, snapshots, nil, nil)

	for _, ids := range [][]string{
		{"active", "merged", "deleted"},
		{"active", "other", "wrong"},
		{"active", "unowned"},
	} {
		comparison, err := service.GetLoadoutComparison(t.Context(), owner, LoadoutComparisonParams{
			UserID: owner.ID, CharacterID: "100", SnapshotIDs: ids,
		})
		if err != nil || len(comparison.Items) != 1 || comparison.Items[0].Snapshot.ID != "active" ||
			!slices.Equal(comparison.UnavailableSnapshotIDs, ids[1:]) {
			t.Fatalf("unexpected comparison for %v: %+v, %v", ids, comparison, err)
		}
	}

	comparison, err := service.GetLoadoutComparison(t.Context(), owner, LoadoutComparisonParams{
		UserID: owner.ID, CharacterID: "100", SnapshotIDs: []string{"merged", "deleted"},
	})
	if err != nil || len(comparison.Items) != 0 || len(comparison.UnavailableSnapshotIDs) != 2 || store.calls.Load() != 3 {
		t.Fatalf("unexpected result for a fully unavailable selection: %+v, %v", comparison, err)
	}
}

func TestLoadoutComparisonRechecksSnapshotsAfterReadingMatches(t *testing.T) {
	for _, tt := range []struct {
		name         string
		includeTrend bool
	}{
		{name: "cached totals"},
		{name: "context and trend", includeTrend: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			owner := domain.User{ID: "player", CharacterIDs: []string{"100"}}
			ids := []string{"merge-source", "zero-matches", "delete-source"}
			snapshots := &fakeSnapshotService{byID: map[string]*domain.CharacterSnapshot{
				"merge-source":  {ID: "merge-source", UserID: owner.ID, CharacterID: "100"},
				"delete-source": {ID: "delete-source", UserID: owner.ID, CharacterID: "100"},
				"zero-matches": {
					ID: "zero-matches", UserID: owner.ID, CharacterID: "100",
					Loadout: domain.Loadout{inventory.KineticKey: {Name: "Rose"}},
				},
			}}
			changeSnapshots := func() {
				if snapshots.getByIDsHits.Load() != 1 {
					t.Fatal("the first snapshot batch must precede the match read")
				}
				snapshots.byID["merge-source"].MergedIntoID = "zero-matches"
				delete(snapshots.byID, "delete-source")
			}
			staleMatch := CharacterMatchStat{SnapshotID: "delete-source", Kills: 2, Deaths: 1, Won: true}
			store := &fakeStatsStore{
				fn: func(context.Context, string, string) ([]CharacterMatchStat, error) {
					changeSnapshots()
					return []CharacterMatchStat{staleMatch}, nil
				},
				beforeMatchStream: changeSnapshots,
				comparisonMatches: []ComparisonMatch{{
					CharacterMatchStat: staleMatch,
					Period:             time.Unix(1, 0),
				}},
			}

			service := NewService(store, nil, snapshots, nil, nil)
			got, err := service.GetLoadoutComparison(t.Context(), owner, LoadoutComparisonParams{
				UserID: owner.ID, CharacterID: "100", SnapshotIDs: ids, IncludeTrend: tt.includeTrend,
			})
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got.UnavailableSnapshotIDs, []string{"merge-source", "delete-source"}) {
				t.Fatalf("unavailable IDs = %v, want merge-source followed by delete-source", got.UnavailableSnapshotIDs)
			}
			if len(got.Items) != 1 || got.Items[0].Snapshot.ID != "zero-matches" ||
				got.Items[0].Snapshot.Loadout[inventory.KineticKey].Name != "Rose" ||
				got.Items[0].MatchesPlayed != 0 || got.Items[0].KD != 0 || got.Items[0].WinRate != 0 {
				t.Fatalf("expected the active zero-match build with its gear: %+v", got.Items)
			}
			if tt.includeTrend && (got.Splits == nil || got.TrendMatches == nil ||
				len(got.Splits) != 0 || len(got.TrendMatches) != 0) {
				t.Fatalf("expected empty splits and trend matches: %+v", got)
			}
		})
	}
}

func TestLoadoutComparisonIgnoresUnrequestedLegacySnapshotID(t *testing.T) {
	owner := domain.User{ID: "player", CharacterIDs: []string{"100"}}
	active := domain.CharacterSnapshot{ID: "active", UserID: owner.ID, CharacterID: "100"}
	deleted := domain.CharacterSnapshot{ID: "deleted", UserID: owner.ID, CharacterID: "100"}
	legacy := domain.CharacterSnapshot{ID: "legacy", UserID: owner.ID, CharacterID: "100"}
	totalsRead := false
	snapshots := &fakeSnapshotService{
		getByIDsFn: func(context.Context, []string) ([]domain.CharacterSnapshot, error) {
			// The direct lookup by the "active" document key returns its stored
			// legacy ID, and the fallback lookup returns the actual "active" build.
			if totalsRead {
				return []domain.CharacterSnapshot{legacy, active}, nil
			}
			return []domain.CharacterSnapshot{legacy, deleted, active}, nil
		},
	}
	store := &fakeStatsStore{
		fn: func(context.Context, string, string) ([]CharacterMatchStat, error) {
			totalsRead = true
			return nil, nil
		},
	}

	service := NewService(store, nil, snapshots, nil, nil)
	got, err := service.GetLoadoutComparison(t.Context(), owner, LoadoutComparisonParams{
		UserID: owner.ID, CharacterID: "100", SnapshotIDs: []string{deleted.ID, active.ID},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.UnavailableSnapshotIDs, []string{deleted.ID}) {
		t.Fatalf("unavailable IDs = %v, want [%s]", got.UnavailableSnapshotIDs, deleted.ID)
	}
	if len(got.Items) != 1 || got.Items[0].Snapshot.ID != active.ID {
		t.Fatalf("expected only the selected active build: %+v", got.Items)
	}
}

func TestLoadoutComparisonRejectsInvalidRequestsBeforeReading(t *testing.T) {
	owner := domain.User{ID: "player", CharacterIDs: []string{"100"}}
	service := NewService(nil, nil, nil, nil, nil)
	tests := []struct {
		name   string
		params LoadoutComparisonParams
		want   error
	}{
		{"other profile", LoadoutComparisonParams{UserID: "other", CharacterID: "100"}, ErrComparisonForbidden},
		{"other character", LoadoutComparisonParams{UserID: owner.ID, CharacterID: "200"}, domain.ErrDestinyCharacterNotFound},
		{"invalid character", LoadoutComparisonParams{UserID: owner.ID, CharacterID: "not-a-character"}, ErrCharacterIDRequired},
		{"duplicates", LoadoutComparisonParams{UserID: owner.ID, CharacterID: "100", SnapshotIDs: []string{"a", "a"}}, ErrInvalidComparison},
		{"one build", LoadoutComparisonParams{UserID: owner.ID, CharacterID: "100", SnapshotIDs: []string{"a"}}, ErrInvalidComparison},
		{"four builds", LoadoutComparisonParams{UserID: owner.ID, CharacterID: "100", SnapshotIDs: []string{"a", "b", "c", "d"}}, ErrInvalidComparison},
		{"document path", LoadoutComparisonParams{UserID: owner.ID, CharacterID: "100", SnapshotIDs: []string{"a", "b/c"}}, ErrInvalidComparison},
		{"invalid UTF-8", LoadoutComparisonParams{UserID: owner.ID, CharacterID: "100", SnapshotIDs: []string{"a", "invalid-\xff"}}, ErrInvalidComparison},
		{"unknown mode", LoadoutComparisonParams{UserID: owner.ID, CharacterID: "100", SnapshotIDs: []string{"a", "b"}, GameMode: "unknown"}, ErrInvalidGameMode},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := service.GetLoadoutComparison(t.Context(), owner, test.params)
			if !errors.Is(err, test.want) {
				t.Fatalf("got %v, want %v", err, test.want)
			}
		})
	}
}
