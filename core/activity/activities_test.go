package activity

import (
	"errors"
	"oneTrick/core/domain"
	"slices"
	"testing"
	"time"

	clog "github.com/Shannor/canonical-logger"
)

func TestGetActivities_ResolvesMembershipAndDispatchesMode(t *testing.T) {
	now := time.Date(2026, 11, 28, 19, 0, 0, 0, time.UTC)

	t.Run("preserves activity order and duplicates without reading aggregates", func(t *testing.T) {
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
		aggregates := &fakeAggregateReader{err: errors.New("aggregate store unavailable")}

		svc := NewService(nil, history, nil, aggregates, nil, users)
		ctx := clog.NewContext(t.Context())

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
		if aggregates.calls != 0 {
			t.Fatalf("expected no aggregate reads, got %d", aggregates.calls)
		}
		if !slices.EqualFunc(got, history.history, func(a, b ActivityInfo) bool {
			return a.InstanceID == b.InstanceID && a.Location == b.Location && a.Period.Equal(b.Period)
		}) {
			t.Fatalf("unexpected activity history: %+v", got)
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
				svc := NewService(nil, history, nil, nil, nil, users)

				_, err := svc.GetActivities(t.Context(), ActivityHistoryQuery{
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

	t.Run("nil history returns a non-nil empty slice", func(t *testing.T) {
		users := &fakeUserLookup{
			user: User{
				ID:          "user-1",
				Memberships: []Membership{{ID: "222222", Type: 3}},
			},
		}
		history := &fakeHistoryReader{}
		svc := NewService(nil, history, nil, nil, nil, users)
		got, err := svc.GetActivities(t.Context(), ActivityHistoryQuery{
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
	})

	t.Run("trims query identifiers and preserves the activity instance ID", func(t *testing.T) {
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

		svc := NewService(nil, history, nil, nil, nil, users)
		got, err := svc.GetActivities(t.Context(), ActivityHistoryQuery{
			UserID:       " user-1 ",
			MembershipID: " 222222 ",
			CharacterID:  " 333333 ",
			Count:        10,
			Page:         0,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 1 || got[0].InstanceID != " act-1 " || history.capturedCharID != "333333" {
			t.Fatalf("unexpected normalized query or history: char=%q history=%+v", history.capturedCharID, got)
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

			_, err := svc.GetActivities(t.Context(), tc.query)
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

		_, err := svc.GetActivities(t.Context(), ActivityHistoryQuery{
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

		_, err := svc.GetActivities(t.Context(), ActivityHistoryQuery{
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
		svc := NewService(nil, history, nil, nil, nil, users)

		_, err := svc.GetActivities(t.Context(), ActivityHistoryQuery{
			UserID:       "user-1",
			MembershipID: "12345",
			CharacterID:  "67890",
			Count:        10,
			Page:         0,
		})
		if !errors.Is(err, ErrDestinyUnavailable) {
			t.Fatalf("expected ErrDestinyUnavailable, got %v", err)
		}
	})

}
