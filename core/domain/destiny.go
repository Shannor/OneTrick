package domain

import (
	"oneTrick/core/gamemode"
	"strings"
	"time"
)

type Color struct {
	Red   int
	Green int
	Blue  int
	Alpha int
}

type ClassStat struct {
	Name            string
	Description     string
	Icon            string
	HasIcon         bool
	StatCategory    int
	AggregationType int
	Value           int32
}

type Character struct {
	ID                  string
	Class               string
	Race                string
	CurrentTitle        string
	Light               int64
	EmblemURL           string
	EmblemBackgroundURL string
	EmblemColor         Color
	Stats               map[string]ClassStat
}

type Membership struct {
	ID          string
	Type        int64
	DisplayName string
}

type OAuthToken struct {
	AccessToken      string
	TokenType        string
	ExpiresIn        int
	RefreshToken     string
	RefreshExpiresIn int
	MembershipID     string
}

type BungieAccount struct {
	BungieNetMembershipID string
	DisplayName           string
	UniqueName            string
	PrimaryMembershipID   string
	DestinyMemberships    []Membership
}

func (a BungieAccount) IsEmpty() bool {
	return a.BungieNetMembershipID == "" && len(a.DestinyMemberships) == 0
}

// ResolveUser builds a new User from a BungieAccount, resolving the primary Destiny
// membership ID and type with cross-save matching and single-platform fallback rules.
func (a BungieAccount) ResolveUser(fallbackMemberID string) (User, int64) {
	memberships := make([]Membership, 0, len(a.DestinyMemberships))
	u := User{
		MemberID:            a.BungieNetMembershipID,
		DisplayName:         a.DisplayName,
		UniqueName:          a.UniqueName,
		PrimaryMembershipID: a.PrimaryMembershipID,
	}
	if u.MemberID == "" {
		u.MemberID = fallbackMemberID
	}

	var (
		membershipType     int64
		primaryDisplayName string
	)
	for _, mem := range a.DestinyMemberships {
		if mem.ID == "" || mem.Type <= 0 {
			continue
		}
		memberships = append(memberships, Membership{
			ID:          mem.ID,
			Type:        mem.Type,
			DisplayName: mem.DisplayName,
		})
		if u.PrimaryMembershipID != "" && mem.ID == u.PrimaryMembershipID {
			membershipType = mem.Type
			primaryDisplayName = mem.DisplayName
		}
		if u.PrimaryMembershipID == "" {
			u.PrimaryMembershipID = mem.ID
			membershipType = mem.Type
			primaryDisplayName = mem.DisplayName
		}
	}

	if membershipType == 0 && len(memberships) > 0 {
		u.PrimaryMembershipID = memberships[0].ID
		membershipType = memberships[0].Type
		primaryDisplayName = memberships[0].DisplayName
	}
	if u.DisplayName == "" && len(memberships) > 0 {
		if primaryDisplayName != "" {
			u.DisplayName = primaryDisplayName
		} else {
			u.DisplayName = memberships[0].DisplayName
		}
	}

	u.Memberships = memberships
	return u, membershipType
}

type BungieUserSearchResult struct {
	BungieNetMembershipID string
	PrimaryMembershipID   string
	PrimaryMembershipType int64
	DisplayName           string
	UniqueName            string
	IconPath              string
	AlternateNames        []string
}

type CompRankSnapshot struct {
	Points       int
	StepIndex    *int
	DivisionName string
	Icon         string
	RecordedAt   *time.Time
}

func (s *CompRankSnapshot) Clone() *CompRankSnapshot {
	if s == nil {
		return nil
	}
	cp := *s
	if s.StepIndex != nil {
		cp.StepIndex = new(*s.StepIndex)
	}
	if s.RecordedAt != nil {
		cp.RecordedAt = new(*s.RecordedAt)
	}
	return &cp
}

type DamageInfo struct {
	DamageType      string
	DamageIcon      string
	TransparentIcon string
	Color           Color
}

const (
	ItemStateNone                 int32 = 0
	ItemStateLocked               int32 = 1
	ItemStateTracked              int32 = 2
	ItemStateMasterwork           int32 = 4
	ItemStateCrafted              int32 = 8
	ItemStateHighlightedObjective int32 = 16
	ItemStateEnhanced             int32 = 32
)

type BaseItemInfo struct {
	Name                       string
	Icon                       string
	ItemHash                   int64
	InstanceID                 string
	BucketHash                 int64
	ItemTypeAndTierDisplayName string
	ItemTypeDisplayName        string
	TierTypeName               string
	TierType                   int32
	StyleBasicInfo             *BaseItemInfo
	Damage                     *DamageInfo
	EquipableItemSetHash       *int64
	State                      *int32
	GearTier                   *int32
}

func (info BaseItemInfo) hasStateBit(bit int32) bool {
	return info.State != nil && (*info.State&bit) != 0
}

func (info BaseItemInfo) IsMasterwork() bool {
	return info.hasStateBit(ItemStateMasterwork)
}

func (info BaseItemInfo) IsCrafted() bool {
	return info.hasStateBit(ItemStateCrafted)
}

func (info BaseItemInfo) IsHighlightedObjective() bool {
	return info.hasStateBit(ItemStateHighlightedObjective)
}

func (info BaseItemInfo) IsEnhanced() bool {
	return info.hasStateBit(ItemStateEnhanced)
}

type Perk struct {
	Name        string
	Description string
	Hash        int64
	IconPath    string
}

type GunStat struct {
	Hash        int64
	Value       int64
	Name        string
	Description string
}

type Socket struct {
	PlugHash                  int
	IsEnabled                 *bool
	IsVisible                 *bool
	Name                      string
	Description               string
	Icon                      string
	ItemTypeDisplayName       string
	ItemTypeTieredDisplayName string
}

type ItemProperties struct {
	CharacterID string
	BaseInfo    BaseItemInfo
	Perks       []Perk
	Stats       map[string]GunStat
	Sockets     []Socket
	HasSockets  bool
}

type ItemSnapshot struct {
	InstanceID string
	Name       string
	ItemHash   int64
	BucketHash *int64
	Details    ItemProperties
}

type Loadout map[string]ItemSnapshot

type ArmorSetBonusPerk struct {
	RequiredSetCount int
	Hash             int64
	Name             string
	Description      string
	IconPath         string
}

type ArmorSetBonus struct {
	SetHash     int64
	SetName     string
	ActiveCount int
	ActivePerks []ArmorSetBonusPerk
}

type LiveLoadout struct {
	Loadout         Loadout
	Stats           map[string]ClassStat
	ArmorSetBonuses []ArmorSetBonus
	MintedAt        *time.Time
}

type EquippedItemRef struct {
	InstanceID            string
	ItemHash              int64
	BucketHash            int64
	OverrideStyleItemHash int64
}

type LiveCharacterEquipment struct {
	Items []EquippedItemRef
	Stats map[string]ClassStat
}

type LiveProfile struct {
	CurrentCharacterID         string
	CurrentCharacterLastPlayed time.Time
	Characters                 []Character
	EquipmentByCharacter       map[string]LiveCharacterEquipment
	MintedAt                   *time.Time
	ObservedAt                 time.Time
}

type StatValuePair struct {
	Value        float64
	DisplayValue string
	Present      bool
}

func (s StatValuePair) IntValue() int {
	if !s.Present {
		return 0
	}
	return int(s.Value)
}

func (s StatValuePair) SameNonZeroFireteamID(other StatValuePair) bool {
	if !s.Present || !other.Present || s.Value == 0 || s.Value != other.Value {
		return false
	}
	if s.DisplayValue != "" && other.DisplayValue != "" && s.DisplayValue != other.DisplayValue {
		return false
	}
	return true
}

type UniqueStatValue struct {
	Name       string
	Basic      StatValuePair
	PGA        StatValuePair
	Weighted   StatValuePair
	ActivityID *int64
}

type PlayerStats struct {
	Kills      StatValuePair
	Assists    StatValuePair
	Deaths     StatValuePair
	KD         StatValuePair
	KDA        StatValuePair
	Standing   StatValuePair
	Team       StatValuePair
	FireteamID StatValuePair
	TimePlayed StatValuePair
}

func (p PlayerStats) IsWin() bool {
	return p.Standing.Present && p.Standing.Value == 0
}

func (p PlayerStats) HasInvalidTeam() bool {
	return p.Team.Present && p.Team.Value < 0
}

func (p PlayerStats) SameTeamOrStanding(other PlayerStats) bool {
	if p.Team.Present && other.Team.Present {
		if p.HasInvalidTeam() || other.HasInvalidTeam() {
			return false
		}
		return p.Team.Value == other.Team.Value
	}
	if p.HasInvalidTeam() || other.HasInvalidTeam() {
		return false
	}
	return p.Standing.Present && other.Standing.Present && p.Standing.Value == other.Standing.Value
}

func (p PlayerStats) IsFireteamCompanion(other PlayerStats) bool {
	return p.FireteamID.SameNonZeroFireteamID(other.FireteamID) && p.SameTeamOrStanding(other)
}

type WeaponDisplay struct {
	Name        string
	Description string
	Icon        string
	HasIcon     bool
}

type WeaponMetrics struct {
	ReferenceID         int64
	Display             WeaponDisplay
	HasDisplay          bool
	BucketHash          int64
	ItemTypeDisplayName string
	Properties          *ItemProperties
	Stats               map[string]UniqueStatValue
}

type Performance struct {
	FireteamContext FireteamContext
	PlayerStats     PlayerStats
	Weapons         map[string]WeaponMetrics
	Extra           map[string]UniqueStatValue
	HasWeaponStats  bool // The source explicitly supplied its weapon list, possibly empty.
}

type ActivityQueryMode string

const (
	ActivityQueryAllPvP      ActivityQueryMode = "allPvP"
	ActivityQueryCompetitive ActivityQueryMode = "competitive"
	ActivityQueryQuickplay   ActivityQueryMode = "quickplay"
	ActivityQueryIronBanner  ActivityQueryMode = "ironBanner"
)

type ActivityInfo struct {
	ReferenceID       int64
	ActivityHash      int64
	InstanceID        string
	Location          string
	Description       string
	Activity          string
	ImageURL          string
	ActivityIcon      string
	Period            time.Time
	IsPrivate         bool
	HasIsPrivate      bool
	Mode              string
	EstimatedGameMode string
}

// IsPrivateCrucibleMatch recognizes explicit private modes and preserves the exception for flagged Iron Banner activities.
func (a ActivityInfo) IsPrivateCrucibleMatch() bool {
	mode := strings.ToLower(strings.TrimSpace(a.Mode))
	if mode == "private matches" || strings.HasPrefix(mode, "private matches ") {
		return true
	}
	if !a.HasIsPrivate || !a.IsPrivate {
		return false
	}
	for _, name := range [...]string{a.Activity, a.Location} {
		lower := strings.ToLower(name)
		if strings.Contains(lower, "tribute") || strings.Contains(lower, "iron banner") {
			return false
		}
	}
	return true
}

func (a ActivityInfo) IsCompetitive() bool {
	if a.EstimatedGameMode != "" {
		return a.EstimatedGameMode == gamemode.Competitive
	}
	return gamemode.EstimateName(a.Mode, a.Activity) == gamemode.Competitive
}

type Team struct {
	ID       string
	Standing string
	Score    string
	TeamName string
}

func (t Team) StandingRank() int {
	switch strings.ToLower(strings.TrimSpace(t.Standing)) {
	case "victory":
		return 0
	case "defeat":
		return 2
	default:
		return 1
	}
}
