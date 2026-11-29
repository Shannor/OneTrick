package activity

import (
	"context"
	"oneTrick/api"
	"oneTrick/services/aggregate"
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
