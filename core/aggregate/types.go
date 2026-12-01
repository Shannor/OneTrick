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

type Store interface {
	GetByActivityID(ctx context.Context, activityID string) (domain.Aggregate, bool, error)
	GetByActivityIDs(ctx context.Context, activityIDs []string) ([]domain.Aggregate, error)
	ListByIDs(ctx context.Context, ids []string) ([]domain.Aggregate, error)
	ListAll(ctx context.Context) ([]domain.Aggregate, error)
	ListBySessionID(ctx context.Context, sessionID string) ([]domain.Aggregate, error)
	ListBySnapshotID(ctx context.Context, snapshotID string, gameMode string) ([]domain.Aggregate, error)
	Create(ctx context.Context, agg domain.Aggregate) (domain.Aggregate, error)
	MergeSessionActivity(
		ctx context.Context,
		aggregateID string,
		characterID string,
		link domain.SnapshotLink,
		perf domain.Performance,
		sessionIDs, snapshotIDs, characterIDs []string,
		estimatedGameMode string,
	) error
	RebindSnapshotLink(
		ctx context.Context,
		aggregateID string,
		characterID string,
		snapshotIDs []string,
		updatedLink domain.SnapshotLink,
	) error
	DetachSnapshot(
		ctx context.Context,
		aggregateID string,
		snapshotID string,
		clearSnapshotCharIDs, clearOriginalSnapshotCharIDs []string,
	) error
	DetachSession(
		ctx context.Context,
		aggregateID string,
		sessionID string,
		clearSessionCharIDs, removeCharIDs []string,
	) error
	StampSnapshotLinkParticipants(ctx context.Context, aggregateID string, participants map[string]domain.SnapshotLinkParticipant) error
	BackfillMembershipIDs(ctx context.Context, aggregateID string, sessionIDs, snapshotIDs, characterIDs []string) error
	Delete(ctx context.Context, aggregateID string) error
}
