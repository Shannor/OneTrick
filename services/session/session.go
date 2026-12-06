package session

// TEMPORARY MIGRATION BRIDGE (Phase 4a / OT-30):
// Session CRUD, aggregates, summaries, comp finalization, and maintenance workflows
// have migrated to core/session. Only the transitional RunTick orchestration remains
// here and will move to core/ticker in Phase 4b (OT-15).
//
// Removal checklist (OT-15):
//   - Move RunTick orchestration and tests into core/ticker
//   - Delete services/session package and destiny_converter.go

import (
	"context"
	"oneTrick/api"
	"oneTrick/core/domain"
	coresession "oneTrick/core/session"
	"oneTrick/core/snapshot"
	"time"
)

type Ticker interface {
	RunTick(ctx context.Context, opts TickOptions) (*api.SessionTickResponse, error)
}

type TickStore interface {
	Get(ctx context.Context, sessionID string) (domain.Session, error)
	GetTickCandidates(ctx context.Context, completedSince time.Time) ([]domain.SessionWithMeta, error)
	EndSession(ctx context.Context, sessionID string, completedBy domain.AuditField, completedAt time.Time, summary *domain.SessionSummary) error
	SetLastActivity(ctx context.Context, sessionID, activityID string, seenAt time.Time) error
	TouchLastSeen(ctx context.Context, sessionID string, seenAt time.Time) error
	SetLastSnapshot(ctx context.Context, sessionID, snapshotID, snapshotHash string, recordedAt time.Time) error
	Delete(ctx context.Context, sessionID string) error
	AddAggregateIDs(ctx context.Context, sessionID string, aggregateIDs []string) error
}

type SummaryUpdater interface {
	ComputeSessionSummary(ctx context.Context, ses domain.Session) (domain.SessionSummary, error)
	UpdateSessionSummary(ctx context.Context, sessionID string, summary *domain.SessionSummary) error
}

type CompFinalizer interface {
	FinalizeSession(ctx context.Context, sessionID string) error
}

type EmptySessionCleaner interface {
	CleanupEmptyCompleted(ctx context.Context, dryRun bool) (int, error)
}

type TickUserReader interface {
	GetUser(ctx context.Context, lookupID string) (domain.User, error)
}

type sessionAggregateService interface {
	GetByActivityIDs(ctx context.Context, activityIDs []string) ([]domain.Aggregate, error)
	UpsertSessionActivity(
		ctx context.Context,
		characterID string,
		history domain.ActivityInfo,
		link domain.SnapshotLink,
		perf domain.Performance,
	) (domain.Aggregate, error)
}

type sessionSnapshotService interface {
	FindBestFit(
		ctx context.Context,
		userID, characterID string,
		activityPeriod time.Time,
		weapons map[string]domain.WeaponMetrics,
	) (*domain.CharacterSnapshot, domain.SnapshotLink, error)
	SaveSessionCheckIn(
		ctx context.Context,
		userID, membershipID, characterID string,
		opts snapshot.SessionCheckInOptions,
	) (snapshot.SessionCheckInResult, error)
}

type ActivityHistoryReader interface {
	GetActivityHistory(
		ctx context.Context,
		membershipID string,
		membershipType int64,
		characterID string,
		mode domain.ActivityQueryMode,
		count, page int64,
	) ([]domain.ActivityInfo, error)
}

type ActivityPerformanceReader interface {
	GetPerformances(ctx context.Context, activityID string, characterIDs []string) (map[string]domain.Performance, error)
}

const (
	CutOffDuration                   = coresession.CutOffDuration
	completedGracePeriod             = coresession.CompletedGracePeriod
	activityStartGracePeriod         = 15 * time.Minute
	snapshotHeartbeatPeriod          = coresession.SnapshotHeartbeatPeriod
	incompletePerformanceRetryWindow = 30 * time.Minute
)

type ticker struct {
	store            TickStore
	aggregateService sessionAggregateService
	userService      TickUserReader
	activityHistory  ActivityHistoryReader
	performances     ActivityPerformanceReader
	snapshotService  sessionSnapshotService
	summaries        SummaryUpdater
	compFinalizer    CompFinalizer
	cleaner          EmptySessionCleaner
	nowFn            func() time.Time
}

var _ Ticker = (*ticker)(nil)

func NewTicker(
	store TickStore,
	aggService sessionAggregateService,
	userService TickUserReader,
	activityHistory ActivityHistoryReader,
	performances ActivityPerformanceReader,
	snapshotService sessionSnapshotService,
	summaries SummaryUpdater,
	compFinalizer CompFinalizer,
	cleaner EmptySessionCleaner,
) Ticker {
	return &ticker{
		store:            store,
		aggregateService: aggService,
		userService:      userService,
		activityHistory:  activityHistory,
		performances:     performances,
		snapshotService:  snapshotService,
		summaries:        summaries,
		compFinalizer:    compFinalizer,
		cleaner:          cleaner,
	}
}

func (t *ticker) now() time.Time {
	if t.nowFn != nil {
		return t.nowFn()
	}
	return time.Now()
}
