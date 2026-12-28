package aggregate

import (
	"context"
	"oneTrick/core/domain"
)

var ErrNotFound = domain.ErrAggregateNotFound

type BackfillResult struct {
	Total   int
	Updated int
	Failed  int
}

type Reader interface {
	GetByActivityID(ctx context.Context, activityID string) (domain.Aggregate, bool, error)
	GetByActivityIDs(ctx context.Context, activityIDs []string) ([]domain.Aggregate, error)
	ListAll(ctx context.Context) ([]domain.Aggregate, error)
	ListBySnapshotID(ctx context.Context, snapshotID string, gameMode string) ([]domain.Aggregate, error)
}

type ActivityWriter interface {
	Create(ctx context.Context, agg domain.Aggregate) (domain.Aggregate, error)
	MergeSessionActivity(
		ctx context.Context,
		aggregateID string,
		characterID string,
		link domain.SnapshotLink,
		perf domain.Performance,
		sessionIDs, snapshotIDs, characterIDs []string,
		estimatedGameMode string,
	) (domain.SnapshotLink, []string, error)
}

type BackfillStore interface {
	BackfillMembershipIDs(ctx context.Context, aggregateID string, sessionIDs, snapshotIDs, characterIDs []string) error
}
