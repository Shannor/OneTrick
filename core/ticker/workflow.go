package ticker

import (
	"context"
	"oneTrick/core/domain"
	coresession "oneTrick/core/session"
	"time"
)

// Runner is the entry point for running a session tick.
type Runner interface {
	Run(ctx context.Context, opts Options) (Result, error)
}

type SessionTickStore interface {
	Get(ctx context.Context, sessionID string) (domain.Session, error)
	GetWithMeta(ctx context.Context, sessionID string) (domain.SessionWithMeta, error)
	GetTickCandidates(ctx context.Context, completedSince time.Time) ([]domain.SessionWithMeta, error)
	SetLastActivity(ctx context.Context, sessionID, activityID string, seenAt time.Time) error
	TouchLastSeen(ctx context.Context, sessionID string, seenAt time.Time) error
	SetLastSnapshot(ctx context.Context, sessionID, snapshotID, snapshotHash string, recordedAt time.Time) error
	SetStagedHandover(ctx context.Context, sessionID string, staged *domain.StagedHandover) error
	SetStagedHandoverIfUnchanged(ctx context.Context, sessionID string, staged *domain.StagedHandover, revision time.Time) error
	CreateHandoverSession(
		ctx context.Context,
		sourceSessionID string,
		sourceRevision time.Time,
		target domain.Session,
		initialSnapshot *domain.SessionCheckInResult,
		sourceStaged domain.StagedHandover,
	) (domain.Session, bool, error)
	EndSessionIfUnchanged(
		ctx context.Context,
		sessionID string,
		revision time.Time,
		completedBy domain.AuditField,
		completedAt time.Time,
		summary *domain.SessionSummary,
		compEnd *domain.CompRankSnapshot,
		compPointDelta *int,
	) error
	DeleteIfUnchanged(ctx context.Context, sessionID string, revision time.Time) error
	AddAggregateIDs(ctx context.Context, sessionID string, aggregateIDs []string) error
	EnableCompTrackingAuto(ctx context.Context, sessionID string, start *domain.CompRankSnapshot, matchPeriod, completedSince time.Time, aggregateIDs []string) (domain.Session, bool, error)
}

type SessionMaintenanceStore interface {
	EndSession(ctx context.Context, sessionID string, completedBy domain.AuditField, completedAt time.Time, summary *domain.SessionSummary) error
	Delete(ctx context.Context, sessionID string) error
	UpdateSummary(ctx context.Context, sessionID string, summary *domain.SessionSummary, updatedAt time.Time) error
}

type SummaryComputer interface {
	ComputeSessionSummary(ctx context.Context, ses domain.Session) (domain.SessionSummary, error)
}

type CompRankReader interface {
	GetCompetitiveRank(ctx context.Context, membershipID, membershipType int64, characterID string) (domain.CompRankSnapshot, bool, error)
}

type CompFinalizer interface {
	FinalizeSession(ctx context.Context, sessionID string) error
}

type GoalProgressRefresher interface {
	RefreshProgress(ctx context.Context, userID, characterID string) error
}

type EmptySessionCleaner interface {
	CleanupEmptyCompleted(ctx context.Context, dryRun bool) (int, error)
}

type UserReader interface {
	GetUser(ctx context.Context, lookupID string) (domain.User, error)
	UpdateCharactersIfUnchanged(
		ctx context.Context,
		userID string,
		expectedUpdatedAt time.Time,
		characters []domain.Character,
		characterIDs []string,
		observedAt time.Time,
	) (bool, error)
}

type LiveProfileReader interface {
	GetLiveProfile(ctx context.Context, membershipID, membershipType int64) (domain.LiveProfile, error)
}

type AggregateTickStore interface {
	ListBySessionID(ctx context.Context, sessionID string) ([]domain.Aggregate, error)
	GetByActivityIDs(ctx context.Context, activityIDs []string) ([]domain.Aggregate, error)
}

// ActivityLinker owns the aggregate upsert and its membership invariants.
type ActivityLinker interface {
	UpsertSessionActivity(
		ctx context.Context,
		characterID string,
		history domain.ActivityInfo,
		link domain.SnapshotLink,
		perf domain.Performance,
	) (domain.Aggregate, error)
}

type SnapshotTracker interface {
	FindBestFit(
		ctx context.Context,
		userID, characterID string,
		activityPeriod time.Time,
		weapons map[string]domain.WeaponMetrics,
	) (*domain.CharacterSnapshot, domain.SnapshotLink, error)
	SaveSessionCheckIn(
		ctx context.Context,
		userID, membershipID, characterID string,
		opts domain.SessionCheckInOptions,
	) (domain.SessionCheckInResult, error)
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

type CarnageReportGateway interface {
	GetPerformances(ctx context.Context, activityID string, characterIDs []string) (map[string]domain.Performance, error)
}

const (
	cutOffDuration                   = coresession.CutOffDuration
	completedGracePeriod             = coresession.CompletedGracePeriod
	activityStartGracePeriod         = 15 * time.Minute
	snapshotHeartbeatPeriod          = coresession.SnapshotHeartbeatPeriod
	incompletePerformanceRetryWindow = 30 * time.Minute
)

type Option func(*TickWorkflow)

func WithAutoCompRankTimeout(timeout time.Duration) Option {
	return func(t *TickWorkflow) {
		if timeout > 0 {
			t.autoCompRankTimeout = timeout
		}
	}
}

// TickWorkflow checks active and recently completed sessions for new activity.
type TickWorkflow struct {
	store               SessionTickStore
	maintenance         SessionMaintenanceStore
	aggregates          AggregateTickStore
	activityLinker      ActivityLinker
	users               UserReader
	activityHistory     ActivityHistoryReader
	performances        CarnageReportGateway
	snapshots           SnapshotTracker
	summaries           SummaryComputer
	compRanks           CompRankReader
	compFinalizer       CompFinalizer
	cleaner             EmptySessionCleaner
	goals               GoalProgressRefresher
	liveProfiles        LiveProfileReader
	autoCompRankTimeout time.Duration
}

func NewTickWorkflow(
	store SessionTickStore,
	maintenance SessionMaintenanceStore,
	aggregates AggregateTickStore,
	activityLinker ActivityLinker,
	users UserReader,
	activityHistory ActivityHistoryReader,
	performances CarnageReportGateway,
	snapshots SnapshotTracker,
	summaries SummaryComputer,
	compRanks CompRankReader,
	compFinalizer CompFinalizer,
	cleaner EmptySessionCleaner,
	goals GoalProgressRefresher,
	liveProfiles LiveProfileReader,
	opts ...Option,
) *TickWorkflow {
	wf := &TickWorkflow{
		store:               store,
		maintenance:         maintenance,
		aggregates:          aggregates,
		activityLinker:      activityLinker,
		users:               users,
		activityHistory:     activityHistory,
		performances:        performances,
		snapshots:           snapshots,
		summaries:           summaries,
		compRanks:           compRanks,
		compFinalizer:       compFinalizer,
		cleaner:             cleaner,
		goals:               goals,
		liveProfiles:        liveProfiles,
		autoCompRankTimeout: defaultAutoCompRankTimeout,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(wf)
		}
	}
	return wf
}
