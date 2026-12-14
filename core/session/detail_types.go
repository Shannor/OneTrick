package session

import (
	"oneTrick/core/domain"
	"time"
)

type SessionSubclass struct {
	ItemHash int64
	Name     string
	Icon     string
	Super    *domain.Socket
}

func (s SessionSubclass) preview() SessionSubclassPreview {
	return SessionSubclassPreview{Name: s.Name, Icon: s.Icon}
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
	CatalystState       domain.CatalystState
	Sockets             []domain.Socket
}

func (w SessionLoadoutWeapon) preview() SessionWeaponPreview {
	return SessionWeaponPreview{
		ItemHash:          w.ItemHash,
		Name:              w.Name,
		Icon:              w.Icon,
		IsEnhanced:        w.IsEnhanced,
		HasActiveCatalyst: w.CatalystState == domain.CatalystStateActive,
	}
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

type SessionWeaponMetadata struct {
	Name                string
	Icon                string
	ItemTypeDisplayName string
	TierType            int32
}

type SessionMatch struct {
	ID                      string
	ActivityID              string
	Period                  time.Time
	Location                string
	Activity                string
	Mode                    string
	EstimatedGameMode       string
	ImageURL                string
	ActivityIcon            string
	IsPrivate               bool
	HasPerformance          bool
	Kills                   int
	WeaponKills             map[int64]domain.WeaponKillTally
	UnattributedWeaponKills int
	Deaths                  int
	Assists                 int
	Won                     bool
	SnapshotID              string
	ConfidenceLevel         domain.ConfidenceLevel
	Companions              []SessionMatchCompanion
}

type SessionDetailResult struct {
	Session           domain.Session
	Matches           []SessionMatch
	Loadouts          map[string]SessionLoadout
	CompanionLoadouts map[string]SessionCompanionLoadout
	Participants      map[string]SessionParticipant
	WeaponMetadata    map[int64]SessionWeaponMetadata
}
