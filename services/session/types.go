package session

import (
	"oneTrick/api"
	"slices"
	"strings"
	"time"
)

type ActiveSession struct {
	SessionID   string
	UserID      string
	CharacterID string
	StartedAt   time.Time
	TrackComp   bool
}

type TickCandidate struct {
	Session                api.Session
	UpdatedAt              *time.Time
	LastSnapshotID         string
	LastSnapshotHash       string
	LastSnapshotRecordedAt time.Time
}

type SessionParticipant struct {
	UserID         string
	DisplayName    string
	CharacterID    string
	CharacterClass string
	EmblemURL      string
}

type SessionAggregatesResult struct {
	Aggregates   []api.Aggregate
	Snapshots    map[string]api.CharacterSnapshot
	Participants map[string]SessionParticipant
	Cacheable    bool
}

type CatalystState string

const (
	CatalystStateNone   CatalystState = "none"
	CatalystStateEmpty  CatalystState = "empty"
	CatalystStateActive CatalystState = "active"
)

type SessionSocket struct {
	PlugHash                  int
	IsEnabled                 bool
	IsVisible                 bool
	Name                      string
	Description               string
	Icon                      string
	ItemTypeDisplayName       string
	ItemTypeTieredDisplayName string
}

type SessionSubclass struct {
	ItemHash int64
	Name     string
	Icon     string
	Super    *SessionSocket
}

type SessionLoadoutWeapon struct {
	BucketHash          int64
	ItemHash            int64
	InstanceID          string
	Name                string
	Icon                string
	ItemTypeDisplayName string
	TierType            int32
	TierTypeName        string
	IsEnhanced          bool
	CatalystState       CatalystState
	Sockets             []SessionSocket
}

type SessionClassStat struct {
	Name  string
	Value int
}

type SessionLoadout struct {
	ID          string
	Name        string
	CharacterID string
	Subclass    *SessionSubclass
	Weapons     []SessionLoadoutWeapon
	Stats       []SessionClassStat
}

type SessionSubclassPreview struct {
	Name string
	Icon string
}

type SessionWeaponPreview struct {
	ItemHash          int64
	Name              string
	Icon              string
	IsEnhanced        bool
	HasActiveCatalyst bool
}

type SessionCompanionLoadout struct {
	Subclass *SessionSubclassPreview
	Weapons  []SessionWeaponPreview
}

type SessionMatchCompanion struct {
	CharacterID    string
	SessionID      string
	SnapshotID     string
	HasPerformance bool
	Kills          int
	Deaths         int
	Assists        int
}

type SessionMatch struct {
	ID                string
	ActivityID        string
	Period            time.Time
	Location          string
	Activity          string
	Mode              string
	EstimatedGameMode string
	ImageURL          string
	ActivityIcon      string
	IsPrivate         bool
	HasPerformance    bool
	Kills             int
	Deaths            int
	Assists           int
	Won               bool
	SnapshotID        string
	ConfidenceLevel   string
	Companions        []SessionMatchCompanion
}

type SessionDetailResult struct {
	Session           api.Session
	Matches           []SessionMatch
	Loadouts          map[string]SessionLoadout
	CompanionLoadouts map[string]SessionCompanionLoadout
	Participants      map[string]SessionParticipant
	Cacheable         bool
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

func sortActiveSessions(sessions []ActiveSession) {
	slices.SortFunc(sessions, func(a, b ActiveSession) int {
		if cmp := b.StartedAt.Compare(a.StartedAt); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.SessionID, b.SessionID)
	})
}
