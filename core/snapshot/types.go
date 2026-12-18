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
	ErrInvalidFocus          = domain.ErrInvalidSnapshotFocus
	ErrSnapshotArchived      = errors.New("cannot focus an archived or merged snapshot")
	ErrFocusLimitReached     = errors.New("maximum number of focus loadouts reached for this character")
	ErrInvalidMembershipID   = errors.New("invalid membership id")
	ErrInvalidCharacterID    = errors.New("invalid character id")
	ErrEquippedBuildNotFound = errors.New("equipped build not found")
)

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

type MergeCommit struct {
	UserID            string
	TargetSnapshotID  string
	SourceSnapshotIDs []string
	MergedAt          time.Time
	MaxFocused        int
}

type MergeCommitPlan struct {
	Target            domain.CharacterSnapshot
	SourceIDs         []string
	RepointChildIDs   []string
	MergedFromIDs     []string
	TransferFocus     bool
	TransferFocusedAt *time.Time
}

type Store interface {
	Create(ctx context.Context, snap domain.CharacterSnapshot) (domain.CharacterSnapshot, error)
	GetByHashes(ctx context.Context, hashes []string) (*domain.CharacterSnapshot, error)
	GetByCharacterHashes(ctx context.Context, userID, characterID string, hashes []string) (*domain.CharacterSnapshot, error)
	Get(ctx context.Context, snapshotID string) (domain.CharacterSnapshot, error)
	ListByCharacter(ctx context.Context, userID, characterID string) ([]domain.CharacterSnapshot, error)
	ListAll(ctx context.Context) ([]domain.CharacterSnapshot, error)
	ListRecent(ctx context.Context, limit int) ([]domain.CharacterSnapshot, error)
	GetByIDs(ctx context.Context, snapshotIDs []string) ([]domain.CharacterSnapshot, error)
	CreateHistory(ctx context.Context, history domain.HistoryEntry, updatedAt time.Time) (string, error)
	ListHistoriesInWindow(ctx context.Context, userID, characterID string, minTime, maxTime time.Time) ([]domain.HistoryEntry, error)
	UpdateMetadata(ctx context.Context, snapshotID, name, description string, updatedAt time.Time) error
	SetFocus(ctx context.Context, userID, snapshotID string, isFocused bool, maxFocused int, now time.Time) (domain.CharacterSnapshot, error)
	UpdateLoadout(ctx context.Context, snapshotID string, loadout domain.Loadout, updatedAt time.Time) error
	UpdateArmorSetBonuses(ctx context.Context, snapshotID string, bonuses []domain.ArmorSetBonus, updatedAt time.Time) error
	CommitMerge(ctx context.Context, commit MergeCommit) (domain.CharacterSnapshot, bool, error)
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
	RebindSnapshotLinks(ctx context.Context, characterID, sourceSnapshotID, targetSnapshotID string) (int, error)
	RemoveSnapshotLinks(ctx context.Context, snapshotID string) error
}

type ItemDefinitionReader interface {
	GetItemsByIDs(ctx context.Context, ids []int64) (map[int64]domain.ItemManifest, error)
}
