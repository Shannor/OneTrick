package telemetry

import (
	"context"
	"errors"
	"fmt"
	"oneTrick/core/domain"
	"oneTrick/core/gamemode"
	"strings"
	"time"
)

const (
	DefaultLimit = 500
	MaxLimit     = 2000
)

var (
	ErrNotFound     = errors.New("not found")
	ErrInvalidQuery = errors.New("invalid query")
)

type GameMode string

const (
	GameModeAll         GameMode = gamemode.All
	GameModeQuickPlay   GameMode = gamemode.QuickPlay
	GameModeCompetitive GameMode = gamemode.Competitive
	GameModeTrials      GameMode = gamemode.Trials
	GameModeIronBanner  GameMode = gamemode.IronBanner
)

func (g GameMode) IsValid() bool {
	switch g {
	case GameModeAll, GameModeQuickPlay, GameModeCompetitive, GameModeTrials, GameModeIronBanner:
		return true
	default:
		return false
	}
}

type ConfidenceLevel string

const (
	ConfidenceNotFound ConfidenceLevel = "notFound"
	ConfidenceNoMatch  ConfidenceLevel = "noMatch"
	ConfidenceLow      ConfidenceLevel = "low"
	ConfidenceMedium   ConfidenceLevel = "medium"
	ConfidenceHigh     ConfidenceLevel = "high"
)

// IsValidSnapshotLink reports whether a link's confidence represents an actual loadout match.
// Empty confidenceLevel is allowed because legacy aggregates and merge-reassigned links can
// store a valid snapshotId without populating confidenceLevel.
func (c ConfidenceLevel) IsValidSnapshotLink() bool {
	switch c {
	case "", ConfidenceLow, ConfidenceMedium, ConfidenceHigh:
		return true
	default:
		return false
	}
}

type Query struct {
	UserID      string
	CharacterID string
	From        time.Time
	To          time.Time
	GameMode    GameMode
	SnapshotID  string
	Limit       int
}

func (q Query) NormalizeAndValidate() (Query, error) {
	q.UserID = strings.TrimSpace(q.UserID)
	q.CharacterID = strings.TrimSpace(q.CharacterID)
	q.SnapshotID = strings.TrimSpace(q.SnapshotID)

	if q.UserID == "" {
		return Query{}, fmt.Errorf("%w: userId is required", ErrInvalidQuery)
	}
	if q.CharacterID == "" {
		return Query{}, fmt.Errorf("%w: characterId is required", ErrInvalidQuery)
	}
	if !q.From.IsZero() && !q.To.IsZero() && q.From.After(q.To) {
		return Query{}, fmt.Errorf("%w: from must not be after to", ErrInvalidQuery)
	}
	if q.GameMode == "" {
		q.GameMode = GameModeAll
	}
	if !q.GameMode.IsValid() {
		return Query{}, fmt.Errorf("%w: unsupported gameMode %q", ErrInvalidQuery, q.GameMode)
	}
	if q.Limit == 0 {
		q.Limit = DefaultLimit
	}
	if q.Limit < 1 || q.Limit > MaxLimit {
		return Query{}, fmt.Errorf("%w: limit must be between 1 and %d", ErrInvalidQuery, MaxLimit)
	}
	return q, nil
}

type User = domain.User
type Snapshot = domain.CharacterSnapshot

type TraitPerk = domain.WeaponTraitPerk
type IntrinsicFrame = domain.WeaponIntrinsicFrame

type WeaponSummary struct {
	ItemHash            int64
	Name                string
	Icon                string
	BucketHash          int64
	ItemTypeDisplayName string
	TierType            int32
	InstanceID          string
	TraitPerks          []TraitPerk
	IntrinsicFrame      IntrinsicFrame
	WeaponFrame         IntrinsicFrame
}

type ExoticArmorSummary struct {
	ItemHash            int64
	Name                string
	Icon                string
	BucketHash          int64
	ItemTypeDisplayName string
	TierType            int32
	PerkHashes          []int64
}

type SubclassSummary struct {
	ItemHash int64
	Name     string
	Icon     string
}

type SnapshotSummary struct {
	ID          string
	Name        string
	IsFocused   bool
	FocusedAt   *time.Time
	Kinetic     *WeaponSummary
	Energy      *WeaponSummary
	Power       *WeaponSummary
	ExoticArmor *ExoticArmorSummary
	Subclass    *SubclassSummary
}

type RawWeaponKill struct {
	ItemHash            int64
	Kills               int
	PrecisionKills      int
	Name                string
	Icon                string
	BucketHash          int64
	ItemTypeDisplayName string
	TierType            int32
	TierTypeName        string
}

type RawMatch struct {
	ActivityID              string
	Period                  time.Time
	Location                string
	Activity                string
	Mode                    string
	StoredEstimatedGameMode GameMode
	Kills                   int
	Deaths                  int
	Assists                 int
	Won                     bool
	TimePlayedSeconds       int
	HasTimePlayedSeconds    bool
	SessionID               string
	RawSnapshotID           string
	RawOriginalSnapshotID   string
	SnapshotConfidence      ConfidenceLevel
	WeaponKills             []RawWeaponKill
}

type Match struct {
	ActivityID           string
	Period               time.Time
	Location             string
	Activity             string
	EstimatedGameMode    GameMode
	Kills                int
	Deaths               int
	Assists              int
	Won                  bool
	TimePlayedSeconds    int
	HasTimePlayedSeconds bool
	SessionID            string
	SnapshotID           string
	OriginalSnapshotID   string
	SnapshotConfidence   ConfidenceLevel
	WeaponKills          map[int64]int
	WeaponPrecisionKills map[int64]int
}

type Result struct {
	Matches    []Match
	Snapshots  map[string]SnapshotSummary
	Weapons    map[int64]WeaponSummary
	TotalCount int
	Truncated  bool
}

type UserReader interface {
	GetUser(ctx context.Context, lookupID string) (User, error)
}

type SnapshotReader interface {
	Get(ctx context.Context, snapshotID string) (Snapshot, error)
	GetByIDs(ctx context.Context, snapshotIDs []string) ([]Snapshot, error)
}

type MatchStore interface {
	ListRecentUnfiltered(ctx context.Context, characterID string, from, to time.Time, limit int) (matches []RawMatch, totalCount int, truncated bool, err error)
	StreamMatches(ctx context.Context, characterID, snapshotID string, from, to time.Time, fn func(RawMatch) error) error
}

type ItemManifestReader interface {
	GetItemsByIDs(ctx context.Context, ids []int64) (map[int64]domain.ItemManifest, error)
}
