package snapshot

import (
	"context"
	"errors"
	"oneTrick/core/domain"
	"time"
)

const MaxFocusedSnapshotsPerCharacter = 3

var (
	ErrNotFound              = domain.ErrSnapshotNotFound
	ErrUnauthorized          = domain.ErrSnapshotUnauthorized
	ErrInvalidMerge          = domain.ErrInvalidSnapshotMerge
	ErrInvalidRestore        = domain.ErrInvalidSnapshotRestore
	ErrInvalidFocus          = domain.ErrInvalidSnapshotFocus
	ErrRevisionConflict      = domain.ErrSnapshotRevisionConflict
	ErrSnapshotArchived      = errors.New("cannot focus an archived or merged snapshot")
	ErrFocusLimitReached     = errors.New("maximum number of focus loadouts reached for this character")
	ErrInvalidMembershipID   = errors.New("invalid membership id")
	ErrInvalidCharacterID    = errors.New("invalid character id")
	ErrEquippedBuildNotFound = errors.New("equipped build not found")
)

// ErrMakePrimaryRebindFailed indicates that promotion committed before aggregate rebinding failed.
var ErrMakePrimaryRebindFailed = errors.New("snapshot promoted but aggregate rebinding failed")

type SessionCheckInOptions = domain.SessionCheckInOptions
type SessionCheckInResult = domain.SessionCheckInResult

type EquippedBuild struct {
	Loadout           domain.Loadout
	CheckedAt         time.Time
	MatchedSnapshotID string
}

type UpdateInput struct {
	Name           string
	Description    string
	HasDescription bool
}

type BackfillResult struct {
	TotalSnapshots int
	Updated        int
	Failed         int
}

type SnapshotRevision struct {
	ID       string
	Revision time.Time
}

type CharacterSnapshotSetGuard struct {
	UserID            string
	CharacterID       string
	ExpectedRevisions map[string]time.Time
}

type FocusWrite struct {
	SnapshotID string
	Revision   time.Time
	IsFocused  bool
	FocusedAt  *time.Time
	UpdatedAt  time.Time
}

type MergeBatchWrite struct {
	TargetID            string
	TargetRevision      time.Time
	TargetMergedFromIDs []string
	TargetSetFocus      bool
	TargetFocusedAt     *time.Time
	Sources             []SnapshotRevision
	RepointChildren     []SnapshotRevision
	MergedAt            time.Time

	PendingRebindSourceIDs []string
}

type RestoreTargetWrite struct {
	ID            string
	Revision      time.Time
	MergedFromIDs []string
}

type RestoreBatchWrite struct {
	SourceID       string
	SourceRevision time.Time
	Targets        []RestoreTargetWrite
	UpdatedAt      time.Time
}

type RestoreLinkStepResult uint8

const (
	RestoreLinkUnchanged RestoreLinkStepResult = iota
	RestoreLinkUpdated
	RestoreLinkGuardRejected
	RestoreLinkAggregateMissing
)

type Store interface {
	Create(ctx context.Context, snap domain.CharacterSnapshot) (domain.CharacterSnapshot, error)
	GetByHashes(ctx context.Context, hashes []string) (*domain.CharacterSnapshot, error)
	GetByCharacterHashes(ctx context.Context, userID, characterID string, hashes []string) (*domain.CharacterSnapshot, error)
	Get(ctx context.Context, snapshotID string) (domain.CharacterSnapshot, error)
	GetWithMeta(ctx context.Context, snapshotID string) (domain.SnapshotWithMeta, error)
	ListByCharacter(ctx context.Context, userID, characterID string) ([]domain.CharacterSnapshot, error)
	ListByCharacterWithMeta(ctx context.Context, userID, characterID string) ([]domain.SnapshotWithMeta, error)
	ListAll(ctx context.Context) ([]domain.CharacterSnapshot, error)
	ListRecent(ctx context.Context, limit int) ([]domain.CharacterSnapshot, error)
	GetByIDs(ctx context.Context, snapshotIDs []string) ([]domain.CharacterSnapshot, error)
	GetByIDsWithMeta(ctx context.Context, snapshotIDs []string) ([]domain.SnapshotWithMeta, error)
	CreateHistory(ctx context.Context, history domain.HistoryEntry, updatedAt time.Time) (string, error)
	CreateHistoryForArchived(ctx context.Context, history domain.HistoryEntry, expectedTargetID string, updatedAt time.Time) (string, error)
	CopyHistoryToTarget(ctx context.Context, sourceID, targetID string, since time.Time) (int, error)
	ListHistoriesInWindow(ctx context.Context, userID, characterID string, minTime, maxTime time.Time) ([]domain.HistoryEntry, error)
	UpdateMetadata(ctx context.Context, snapshotID, name, description string, updatedAt time.Time) error
	UpdateFocusIfUnchanged(ctx context.Context, write FocusWrite, guard *CharacterSnapshotSetGuard) error
	UpdateLoadout(ctx context.Context, snapshotID string, loadout domain.Loadout, updatedAt time.Time) error
	UpdateArmorSetBonuses(ctx context.Context, snapshotID string, bonuses []domain.ArmorSetBonus, updatedAt time.Time) error
	ApplyMergeBatch(ctx context.Context, batch MergeBatchWrite, guard *CharacterSnapshotSetGuard) error
	ClearPendingRebindsIfUnchanged(ctx context.Context, targetSnapshotID string, revision time.Time) error
	ApplyRestoreBatch(ctx context.Context, batch RestoreBatchWrite) error
	ApplyMakePrimaryBatch(ctx context.Context, batch MakePrimaryBatchWrite) error
	ClearMergeArchiveFields(ctx context.Context, snapshotID string, updatedAt time.Time) error
	RemoveMergedFromID(ctx context.Context, targetID, sourceID string) error
	DeleteSnapshotAndHistory(ctx context.Context, snapshotID string) error
}

type UserReader interface {
	GetUser(ctx context.Context, lookupID string) (domain.User, error)
}

type LiveLoadoutReader interface {
	GetEquippedLoadout(ctx context.Context, membershipID, membershipType, characterID int64) (loadout domain.Loadout, matchReady bool, err error)
	GetLiveLoadout(ctx context.Context, membershipID int64, membershipType int64, characterID string) (domain.LiveLoadout, error)
	HydrateLiveLoadout(ctx context.Context, membershipID int64, membershipType int64, characterID string, profile domain.LiveProfile) (domain.LiveLoadout, error)
}

type AggregateLinkUpdater interface {
	RebindSnapshotLinks(ctx context.Context, characterID string, sourceSnapshotIDs []string, targetSnapshotID string) (int, error)
	RestoreSnapshotLinks(ctx context.Context, characterID, restoredSnapshotID string) (int, error)
	RebindSnapshotLinksForMakePrimary(ctx context.Context, characterID, oldPrimaryID, newPrimaryID string) (int, error)
	RemoveSnapshotLinks(ctx context.Context, snapshotID string) error
}

type ItemDefinitionReader interface {
	GetItemsByIDs(ctx context.Context, ids []int64) (map[int64]domain.ItemManifest, error)
}
