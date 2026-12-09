package session

import (
	"context"
	"errors"
	"oneTrick/core/domain"
	"time"
)

var (
	ErrNotFound            = domain.ErrSessionNotFound
	ErrUnauthorized        = domain.ErrSessionUnauthorized
	ErrInvalidRequest      = errors.New("invalid request")
	ErrSessionSummaryStale = errors.New("session changed during summary backfill")
	ErrSessionNotCompleted = errors.New("session is not completed")
)

const (
	// CutOffDuration is when an inactive or stale pending session is automatically ended or deleted.
	CutOffDuration             = 2 * time.Hour
	CompletedGracePeriod       = 15 * time.Minute
	EmptyCleanupLookback       = 60 * time.Minute
	SnapshotHeartbeatPeriod    = 28 * time.Minute
	finalLoadoutCheckInTimeout = 5 * time.Second
	finalCompRankTimeout       = 5 * time.Second
	finalStoreWriteTimeout     = 5 * time.Second
	defaultSessionListLimit    = 10
	maxSessionListLimit        = 100
	maxSessionListOffset       = 3000
)

type ListFilter struct {
	UserID      string
	CharacterID string
	Status      domain.SessionStatus
	Limit       int
	Offset      int
}

type UpdateInput struct {
	Name           string
	Description    string
	HasDescription bool
}

type SessionParticipant struct {
	UserID         string
	DisplayName    string
	CharacterID    string
	CharacterClass string
	EmblemURL      string
}

type SessionAggregatesResult struct {
	Aggregates   []domain.Aggregate
	Snapshots    map[string]domain.CharacterSnapshot
	Participants map[string]SessionParticipant
}

type BackfillSessionSummariesResult struct {
	DryRun            bool
	AggregatesScanned int
	AggregatesUpdated int
	AggregatesFailed  int
	SessionsScanned   int
	SessionsUpdated   int
	SessionsFailed    int
}

type Store interface {
	Get(ctx context.Context, sessionID string) (domain.Session, error)
	List(ctx context.Context, filter ListFilter) ([]domain.Session, error)
	UpdateMetadata(ctx context.Context, sessionID string, input UpdateInput) error
	UpdateSummary(ctx context.Context, sessionID string, summary *domain.SessionSummary, updatedAt time.Time) error
	Delete(ctx context.Context, sessionID string) error
}

type AggregateStore interface {
	ListByIDs(ctx context.Context, ids []string) ([]domain.Aggregate, error)
	RemoveSessionLinks(ctx context.Context, sessionID string) ([]string, error)
}

type SnapshotReader interface {
	GetByIDs(ctx context.Context, snapshotIDs []string) ([]domain.CharacterSnapshot, error)
}

type UserReader interface {
	FindByCharacterIDs(ctx context.Context, characterIDs []string) ([]domain.User, error)
}

type CompRankReader interface {
	GetCompetitiveRank(ctx context.Context, primaryMembershipID int64, membershipType int64, characterID string) (domain.CompRankSnapshot, bool, error)
}

type ManifestReader interface {
	GetItemsByIDs(ctx context.Context, ids []int64) (map[int64]domain.ItemManifest, error)
	GetActivitiesByIDs(ctx context.Context, ids []int64) (map[int64]domain.ActivityManifest, error)
	GetActivityModesByIDs(ctx context.Context, ids []int64) (map[int64]domain.ActivityModeManifest, error)
}

type LoadoutCheckInRecorder interface {
	SaveSessionCheckIn(ctx context.Context, userID, membershipID, characterID string, opts domain.SessionCheckInOptions) (domain.SessionCheckInResult, error)
}

type CompletionStore interface {
	GetWithMeta(ctx context.Context, sessionID string) (domain.SessionWithMeta, error)
	Complete(ctx context.Context, sessionID string, completedAt time.Time) error
	UpdateCompTrackingEnd(ctx context.Context, sessionID string, end domain.CompRankSnapshot, pointDelta *int) error
	SetLastSnapshot(ctx context.Context, sessionID, snapshotID, snapshotHash string, recordedAt time.Time) error
}

type CompFinalizationStore interface {
	Get(ctx context.Context, sessionID string) (domain.Session, error)
	UpdateCompTrackingEnd(ctx context.Context, sessionID string, end domain.CompRankSnapshot, pointDelta *int) error
}

type CompUserReader interface {
	GetUser(ctx context.Context, lookupID string) (domain.User, error)
}

type MaintenanceStore interface {
	GetWithMeta(ctx context.Context, sessionID string) (domain.SessionWithMeta, error)
	ListCompletedInWindow(ctx context.Context, since, until time.Time) ([]domain.Session, error)
	UpdateSummaryIfUnchanged(ctx context.Context, sessionID string, summary *domain.SessionSummary, revision, updatedAt time.Time) error
	Delete(ctx context.Context, sessionID string) error
}

type MaintenanceAggregateStore interface {
	ListAll(ctx context.Context) ([]domain.Aggregate, error)
	StampSnapshotLinkParticipants(ctx context.Context, aggregateID string, participants map[string]domain.SnapshotLinkParticipant) error
}

type MaintenanceUserReader interface {
	FindByCharacterIDs(ctx context.Context, characterIDs []string) ([]domain.User, error)
}
