package activity

import (
	"context"
	"errors"
	"oneTrick/api"
	coreactivity "oneTrick/core/activity"
	"oneTrick/services/aggregate"
	"oneTrick/services/user"
	"testing"
)

type stubAggregateService struct {
	aggregate.Service
	agg        *api.Aggregate
	aggs       []api.Aggregate
	err        error
	batchCalls int
}

func (s *stubAggregateService) GetAggregate(_ context.Context, _ string) (*api.Aggregate, error) {
	return s.agg, s.err
}

func (s *stubAggregateService) GetAggregatesByActivity(_ context.Context, _ []string) ([]api.Aggregate, error) {
	s.batchCalls++
	return s.aggs, s.err
}

type stubUserService struct {
	user.Service
	foundUser  *user.User
	userErr    error
	partyUsers []user.User
	byIDUsers  []user.User
}

func (s stubUserService) GetUser(_ context.Context, _ string) (*user.User, error) {
	return s.foundUser, s.userErr
}

func (s stubUserService) FindByPartyMembershipIDs(_ context.Context, _ []string) ([]user.User, error) {
	return s.partyUsers, nil
}

func (s stubUserService) GetByIDs(_ context.Context, _ []string) ([]user.User, error) {
	return s.byIDUsers, nil
}

func TestAggregateReader_NotFoundTranslatesToFalse(t *testing.T) {
	reader := NewAggregateReader(&stubAggregateService{err: aggregate.NotFound})
	_, found, err := reader.GetByActivityID(context.Background(), "123")
	if err != nil || found {
		t.Fatalf("expected (zero, false, nil) for aggregate.NotFound, got found=%v err=%v", found, err)
	}
}

func TestAggregateReader_GetByActivityIDs(t *testing.T) {
	stub := &stubAggregateService{
		aggs: []api.Aggregate{
			{ID: "agg-1", ActivityID: "act-1"},
			{ID: "agg-2", ActivityID: "act-2"},
		},
	}
	reader := NewAggregateReader(stub)

	empty, err := reader.GetByActivityIDs(context.Background(), nil)
	if err != nil || len(empty) != 0 || stub.batchCalls != 0 {
		t.Fatalf("expected empty short-circuit without service call, got len=%d calls=%d err=%v", len(empty), stub.batchCalls, err)
	}

	got, err := reader.GetByActivityIDs(context.Background(), []string{"act-1", "act-2"})
	if err != nil || len(got) != 2 || got[0].ID != "agg-1" || got[1].ActivityID != "act-2" {
		t.Fatalf("unexpected batch aggregates: %+v, err=%v", got, err)
	}
}

func TestUserLookup_ConvertsUsersAndNotFound(t *testing.T) {
	lookup := NewUserLookup(stubUserService{
		foundUser:  &user.User{ID: "u0", DisplayName: "Zero", Memberships: []user.Membership{{ID: "m0", Type: 3}}},
		partyUsers: []user.User{{ID: "u1", DisplayName: "Alpha", Memberships: []user.Membership{{ID: "m1", Type: 3}}}},
		byIDUsers:  []user.User{{ID: "u2", DisplayName: "Bravo"}},
	})
	single, err := lookup.GetUser(context.Background(), "u0")
	if err != nil || single.ID != "u0" || len(single.Memberships) != 1 || single.Memberships[0].Type != 3 {
		t.Fatalf("unexpected single user: %+v, err=%v", single, err)
	}
	party, err := lookup.FindByPartyMembershipIDs(context.Background(), []string{"m1"})
	if err != nil || len(party) != 1 || party[0].ID != "u1" {
		t.Fatalf("unexpected party users: %+v, err=%v", party, err)
	}
	byID, err := lookup.GetByIDs(context.Background(), []string{"u2"})
	if err != nil || len(byID) != 1 || byID[0].ID != "u2" {
		t.Fatalf("unexpected byID users: %+v, err=%v", byID, err)
	}

	notFoundLookup := NewUserLookup(stubUserService{userErr: user.NotFound})
	if _, err := notFoundLookup.GetUser(context.Background(), "missing"); !errors.Is(err, coreactivity.ErrUserNotFound) {
		t.Fatalf("expected ErrUserNotFound for user.NotFound, got %v", err)
	}
}
