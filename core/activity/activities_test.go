package activity

import (
	"context"
	"errors"
	"oneTrick/core/domain"
	"slices"
	"testing"
	"time"

	clog "github.com/Shannor/canonical-logger"
)

func TestGetActivities_ResolvesMembershipDispatchesModeAndJoinsAggregates(t *testing.T) {
	now := time.Date(2026, 11, 28, 19, 0, 0, 0, time.UTC)

	t.Run("joins tracked and untracked activities with deduplicated batch aggregate lookup", func(t *testing.T) {
		users := &fakeUserLookup{
			user: User{
				ID: "user-1",
				Memberships: []Membership{
					{ID: "111111", Type: 1, DisplayName: "Xbox"},
					{ID: "222222", Type: 3, DisplayName: "Steam"},
				},
			},
		}
		history := &fakeHistoryReader{
			history: []ActivityInfo{
				{InstanceID: "act-1", Location: "Javelin-4", Mode: "Control", Period: now},
				{InstanceID: "act-2", Location: "Burnout", Mode: "Clash", Period: now.Add(-15 * time.Minute)},
				{InstanceID: "act-1", Location: "Javelin-4", Mode: "Control", Period: now},
			},
		}
		aggregates := &fakeAggregateReader{
			batchAggs: []Aggregate{
				{
					ID:          "agg-1",
					ActivityID:  "act-1",
					SessionIDs:  []string{"ses-1"},
					SnapshotIDs: []string{"snap-1"},
				},
			},
		}

		svc := NewService(nil, history, nil, aggregates, nil, users)
		ctx := clog.NewContext(context.Background())

		got, err := svc.GetActivities(ctx, ActivityHistoryQuery{
			UserID:       "user-1",
			MembershipID: "222222",
			CharacterID:  "333333",
			Count:        25,
			Page:         0,
		})
		if err != nil {
			t.Fatalf("GetActivities returned error: %v", err)
		}

		if users.userCalls != 1 || users.capturedLookupID != "user-1" {
			t.Fatalf("expected 1 GetUser(user-1) call, got calls=%d id=%q", users.userCalls, users.capturedLookupID)
		}
		if history.calls != 1 {
			t.Fatalf("expected 1 GetActivityHistory call, got %d", history.calls)
		}
		if history.capturedMemID != "222222" || history.capturedType != 3 || history.capturedCharID != "333333" ||
			history.capturedMode != domain.ActivityQueryAllPvP || history.capturedCount != 25 || history.capturedPage != 0 {
			t.Fatalf("unexpected GetActivityHistory args: mem=%q type=%d char=%q mode=%q count=%d page=%d",
				history.capturedMemID, history.capturedType, history.capturedCharID, history.capturedMode, history.capturedCount, history.capturedPage)
		}
		if aggregates.batchCalls != 1 || !slices.Equal(aggregates.capturedActIDs, []string{"act-1", "act-2"}) {
			t.Fatalf("expected 1 deduplicated GetByActivityIDs([act-1, act-2]) call, got calls=%d ids=%v", aggregates.batchCalls, aggregates.capturedActIDs)
		}

		if len(got) != 3 {
			t.Fatalf("expected 3 DetailedActivity items, got %d", len(got))
		}
		if got[0].Activity.InstanceID != "act-1" || got[0].Aggregate == nil || got[0].Aggregate.ID != "agg-1" {
			t.Fatalf("expected first activity joined with agg-1, got %+v", got[0])
		}
		if got[1].Activity.InstanceID != "act-2" || got[1].Aggregate != nil {
			t.Fatalf("expected second activity untracked (nil aggregate), got %+v", got[1])
		}
		if got[2].Aggregate == nil || got[2].Aggregate.ID != "agg-1" || got[2].Aggregate == got[0].Aggregate {
			t.Fatalf("expected independent aggregate copy for duplicate entry, got %+v", got[2])
		}

		if !clog.BagFromContext(ctx).HasGroup("activityService.getActivities") {
			t.Fatal("expected activityService.getActivities clog group to be enriched")
		}
	})

	t.Run("forwards explicit query modes across all supported values", func(t *testing.T) {
		modes := []ActivityQueryMode{
			domain.ActivityQueryAllPvP,
			domain.ActivityQueryCompetitive,
			domain.ActivityQueryQuickplay,
			domain.ActivityQueryIronBanner,
		}
		for _, mode := range modes {
			t.Run(string(mode), func(t *testing.T) {
				users := &fakeUserLookup{
					user: User{
						ID:          "user-1",
						Memberships: []Membership{{ID: "222222", Type: 3}},
					},
				}
				history := &fakeHistoryReader{
					history: []ActivityInfo{{InstanceID: "act-99"}},
				}
				aggregates := &fakeAggregateReader{}
				svc := NewService(nil, history, nil, aggregates, nil, users)

				_, err := svc.GetActivities(context.Background(), ActivityHistoryQuery{
					UserID:       "user-1",
					MembershipID: "222222",
					CharacterID:  "333333",
					Mode:         mode,
					Count:        10,
					Page:         2,
				})
				if err != nil {
					t.Fatalf("unexpected error for mode %q: %v", mode, err)
				}
				if history.capturedMode != mode || history.capturedCount != 10 || history.capturedPage != 2 {
					t.Fatalf("expected mode=%q count=10 page=2, got mode=%q count=%d page=%d",
						mode, history.capturedMode, history.capturedCount, history.capturedPage)
				}
			})
		}
	})

	t.Run("empty history returns empty slice and skips aggregate query", func(t *testing.T) {
		users := &fakeUserLookup{
			user: User{
				ID:          "user-1",
				Memberships: []Membership{{ID: "222222", Type: 3}},
			},
		}
		history := &fakeHistoryReader{history: []ActivityInfo{}}
		aggregates := &fakeAggregateReader{}

		svc := NewService(nil, history, nil, aggregates, nil, users)
		got, err := svc.GetActivities(context.Background(), ActivityHistoryQuery{
			UserID:       "user-1",
			MembershipID: "222222",
			CharacterID:  "333333",
			Count:        10,
			Page:         0,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got == nil || len(got) != 0 {
			t.Fatalf("expected empty non-nil slice, got %#v", got)
		}
		if aggregates.batchCalls != 0 {
			t.Fatalf("expected 0 aggregate batch queries for empty history, got %d", aggregates.batchCalls)
		}
	})

	t.Run("trims whitespace on user memberships, activity instance IDs, and aggregate activity IDs", func(t *testing.T) {
		users := &fakeUserLookup{
			user: User{
				ID:          "user-1",
				Memberships: []Membership{{ID: " 222222 ", Type: 3}},
			},
		}
		history := &fakeHistoryReader{
			history: []ActivityInfo{
				{InstanceID: " act-1 ", Location: "Javelin-4", Mode: "Control", Period: now},
			},
		}
		aggregates := &fakeAggregateReader{
			batchAggs: []Aggregate{
				{ID: "agg-1", ActivityID: " act-1 "},
			},
		}

		svc := NewService(nil, history, nil, aggregates, nil, users)
		got, err := svc.GetActivities(context.Background(), ActivityHistoryQuery{
			UserID:       " user-1 ",
			MembershipID: " 222222 ",
			CharacterID:  " 333333 ",
			Count:        10,
			Page:         0,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 1 || got[0].Aggregate == nil || got[0].Aggregate.ID != "agg-1" {
			t.Fatalf("expected padded IDs to join agg-1, got %+v", got)
		}
	})
}

func TestGetActivities_ValidationAndErrors(t *testing.T) {
	invalidCases := []struct {
		name  string
		query ActivityHistoryQuery
	}{
		{
			name:  "missing userId",
			query: ActivityHistoryQuery{MembershipID: "123", CharacterID: "456", Count: 10, Page: 0},
		},
		{
			name:  "missing membershipId",
			query: ActivityHistoryQuery{UserID: "u1", CharacterID: "456", Count: 10, Page: 0},
		},
		{
			name:  "non-numeric membershipId",
			query: ActivityHistoryQuery{UserID: "u1", MembershipID: "abc", CharacterID: "456", Count: 10, Page: 0},
		},
		{
			name:  "zero membershipId",
			query: ActivityHistoryQuery{UserID: "u1", MembershipID: "0", CharacterID: "456", Count: 10, Page: 0},
		},
		{
			name:  "negative membershipId",
			query: ActivityHistoryQuery{UserID: "u1", MembershipID: "-1", CharacterID: "456", Count: 10, Page: 0},
		},
		{
			name:  "missing characterId",
			query: ActivityHistoryQuery{UserID: "u1", MembershipID: "123", Count: 10, Page: 0},
		},
		{
			name:  "non-numeric characterId",
			query: ActivityHistoryQuery{UserID: "u1", MembershipID: "123", CharacterID: "xyz", Count: 10, Page: 0},
		},
		{
			name:  "zero characterId",
			query: ActivityHistoryQuery{UserID: "u1", MembershipID: "123", CharacterID: "0", Count: 10, Page: 0},
		},
		{
			name:  "negative characterId",
			query: ActivityHistoryQuery{UserID: "u1", MembershipID: "123", CharacterID: "-5", Count: 10, Page: 0},
		},
		{
			name:  "count below minimum",
			query: ActivityHistoryQuery{UserID: "u1", MembershipID: "123", CharacterID: "456", Count: 0, Page: 0},
		},
		{
			name:  "count above maximum",
			query: ActivityHistoryQuery{UserID: "u1", MembershipID: "123", CharacterID: "456", Count: 31, Page: 0},
		},
		{
			name:  "negative page",
			query: ActivityHistoryQuery{UserID: "u1", MembershipID: "123", CharacterID: "456", Count: 10, Page: -1},
		},
		{
			name:  "unsupported mode",
			query: ActivityHistoryQuery{UserID: "u1", MembershipID: "123", CharacterID: "456", Mode: "raid", Count: 10, Page: 0},
		},
	}

	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			users := &fakeUserLookup{}
			history := &fakeHistoryReader{}
			svc := NewService(nil, history, nil, nil, nil, users)

			_, err := svc.GetActivities(context.Background(), tc.query)
			if !errors.Is(err, ErrInvalidQuery) {
				t.Fatalf("expected ErrInvalidQuery, got %v", err)
			}
			if users.userCalls != 0 || history.calls != 0 {
				t.Fatalf("expected no port calls on invalid query, got userCalls=%d historyCalls=%d", users.userCalls, history.calls)
			}
		})
	}

	t.Run("user not found returns ErrUserNotFound", func(t *testing.T) {
		users := &fakeUserLookup{userErr: ErrUserNotFound}
		history := &fakeHistoryReader{}
		svc := NewService(nil, history, nil, nil, nil, users)

		_, err := svc.GetActivities(context.Background(), ActivityHistoryQuery{
			UserID:       "missing-user",
			MembershipID: "12345",
			CharacterID:  "67890",
			Count:        10,
			Page:         0,
		})
		if !errors.Is(err, ErrUserNotFound) {
			t.Fatalf("expected ErrUserNotFound, got %v", err)
		}
		if history.calls != 0 {
			t.Fatalf("expected 0 history calls when user not found, got %d", history.calls)
		}
	})

	t.Run("membership not owned by user returns ErrInvalidQuery", func(t *testing.T) {
		users := &fakeUserLookup{
			user: User{
				ID:          "user-1",
				Memberships: []Membership{{ID: "99999", Type: 3}},
			},
		}
		history := &fakeHistoryReader{}
		svc := NewService(nil, history, nil, nil, nil, users)

		_, err := svc.GetActivities(context.Background(), ActivityHistoryQuery{
			UserID:       "user-1",
			MembershipID: "12345",
			CharacterID:  "67890",
			Count:        10,
			Page:         0,
		})
		if !errors.Is(err, ErrInvalidQuery) {
			t.Fatalf("expected ErrInvalidQuery for unknown membership, got %v", err)
		}
		if history.calls != 0 {
			t.Fatalf("expected 0 history calls for unknown membership, got %d", history.calls)
		}
	})

	t.Run("destiny unavailable from history gateway is propagated", func(t *testing.T) {
		users := &fakeUserLookup{
			user: User{
				ID:          "user-1",
				Memberships: []Membership{{ID: "12345", Type: 3}},
			},
		}
		history := &fakeHistoryReader{err: ErrDestinyUnavailable}
		aggregates := &fakeAggregateReader{}
		svc := NewService(nil, history, nil, aggregates, nil, users)

		_, err := svc.GetActivities(context.Background(), ActivityHistoryQuery{
			UserID:       "user-1",
			MembershipID: "12345",
			CharacterID:  "67890",
			Count:        10,
			Page:         0,
		})
		if !errors.Is(err, ErrDestinyUnavailable) {
			t.Fatalf("expected ErrDestinyUnavailable, got %v", err)
		}
		if aggregates.batchCalls != 0 {
			t.Fatalf("expected 0 aggregate calls when Bungie unavailable, got %d", aggregates.batchCalls)
		}
	})

	t.Run("aggregate batch error is propagated", func(t *testing.T) {
		users := &fakeUserLookup{
			user: User{
				ID:          "user-1",
				Memberships: []Membership{{ID: "12345", Type: 3}},
			},
		}
		history := &fakeHistoryReader{history: []ActivityInfo{{InstanceID: "act-1"}}}
		boom := errors.New("firestore unavailable")
		aggregates := &fakeAggregateReader{batchErr: boom}
		svc := NewService(nil, history, nil, aggregates, nil, users)

		_, err := svc.GetActivities(context.Background(), ActivityHistoryQuery{
			UserID:       "user-1",
			MembershipID: "12345",
			CharacterID:  "67890",
			Count:        10,
			Page:         0,
		})
		if !errors.Is(err, boom) {
			t.Fatalf("expected wrapped firestore error, got %v", err)
		}
	})
}
