package domain

import (
	"cmp"
	"slices"
	"time"
)

type SessionStatus string

const (
	SessionStatusPending  SessionStatus = "pending"
	SessionStatusComplete SessionStatus = "complete"
)

type AuditField struct {
	ID       string
	Username string
}

type CompTracking struct {
	AutoTriggered bool
	Enabled       bool
	Start         *CompRankSnapshot
	End           *CompRankSnapshot
	PointDelta    *int
}

type SessionWeaponSummary struct {
	Name           string
	Icon           string
	Kills          int
	PrecisionKills int
	TierType       int32
	TierTypeName   string
}

type CompanionInstance struct {
	SessionID     string
	CharacterID   string
	Class         string
	EmblemURL     string
	SharedMatches int
}

type SessionCompanion struct {
	UserID        string
	DisplayName   string
	SharedMatches int
	Wins          int
	Losses        int
	Sessions      []CompanionInstance
}

func (c SessionCompanion) Equal(other SessionCompanion) bool {
	return c.UserID == other.UserID &&
		c.DisplayName == other.DisplayName &&
		c.SharedMatches == other.SharedMatches &&
		c.Wins == other.Wins &&
		c.Losses == other.Losses &&
		slices.Equal(c.Sessions, other.Sessions)
}

type SessionSummary struct {
	TotalMatches int
	Wins         int
	Losses       int
	Kills        int
	WeaponKills  int
	// HasWeaponKills indicates that all matches have weapon tallies.
	HasWeaponKills bool
	Deaths         int
	Assists        int
	WinRate        float64
	KDRatio        float64
	KDARatio       float64
	ModesPlayed    []string
	TopWeapons     []SessionWeaponSummary
	Companions     []SessionCompanion
}

func (s SessionSummary) statsEqual(other SessionSummary) bool {
	return s.TotalMatches == other.TotalMatches &&
		s.Wins == other.Wins &&
		s.Losses == other.Losses &&
		s.WinRate == other.WinRate &&
		s.Kills == other.Kills &&
		s.WeaponKills == other.WeaponKills &&
		s.HasWeaponKills == other.HasWeaponKills &&
		s.Deaths == other.Deaths &&
		s.Assists == other.Assists &&
		s.KDRatio == other.KDRatio &&
		s.KDARatio == other.KDARatio
}

func (s *SessionSummary) Equal(other *SessionSummary) bool {
	if s == nil && other == nil {
		return true
	}
	if s == nil || other == nil {
		return false
	}
	return s.statsEqual(*other) &&
		slices.Equal(s.ModesPlayed, other.ModesPlayed) &&
		slices.Equal(s.TopWeapons, other.TopWeapons) &&
		slices.EqualFunc(s.Companions, other.Companions, SessionCompanion.Equal)
}

type SessionKey struct {
	UserID      string
	CharacterID string
}

type ActiveSession struct {
	SessionID   string
	UserID      string
	CharacterID string
	StartedAt   time.Time
	TrackComp   bool
}

type Session struct {
	ID                 string
	UserID             string
	CharacterID        string
	Name               string
	Description        string
	Status             SessionStatus
	StartedAt          time.Time
	CompletedAt        *time.Time
	StartedBy          *AuditField
	CompletedBy        *AuditField
	AggregateIDs       []string
	LastSeenActivityID string
	LastSeenTimestamp  *time.Time
	CompTracking       *CompTracking
	Summary            *SessionSummary
}

type StagedHandover struct {
	CharacterID            string
	DetectedAt             time.Time
	LastSnapshotID         string
	LastSnapshotHash       string
	LastSnapshotMetaHash   string
	LastSnapshotRecordedAt time.Time
	TargetSessionID        string
	CompRankAtSwap         *CompRankSnapshot
}

func (s *StagedHandover) Clone() *StagedHandover {
	if s == nil {
		return nil
	}
	cp := *s
	cp.CompRankAtSwap = s.CompRankAtSwap.Clone()
	return &cp
}

// SessionWithMeta pairs a Session with internal persistence/tick metadata that
// is stored on the session document but not exposed on the public Session DTO.
type SessionWithMeta struct {
	Revision               time.Time
	Session                Session
	UpdatedAt              *time.Time
	LastSnapshotID         string
	LastSnapshotHash       string
	LastSnapshotMetaHash   string
	LastSnapshotRecordedAt time.Time
	StagedHandover         *StagedHandover
}

func (m SessionWithMeta) StagedTargetSessionID() string {
	if m.StagedHandover == nil {
		return ""
	}
	return m.StagedHandover.TargetSessionID
}

type SessionCheckInOptions struct {
	RequireEquippedGear    bool
	MembershipType         int64
	LastSnapshotID         string
	LastSnapshotHash       string
	LastSnapshotMetaHash   string
	LastSnapshotRecordedAt time.Time
	HeartbeatInterval      time.Duration
	LiveProfile            *LiveProfile
}

type SessionCheckInResult struct {
	SnapshotID       string
	SnapshotHash     string
	SnapshotMetaHash string
	HistoryRecorded  bool
	RecordedAt       time.Time
}

func (s Session) Key() SessionKey {
	return SessionKey{UserID: s.UserID, CharacterID: s.CharacterID}
}

func (s Session) IsNewerThan(other Session) bool {
	if s.StartedAt.After(other.StartedAt) {
		return true
	}
	return s.StartedAt.Equal(other.StartedAt) && s.ID < other.ID
}

func (s Session) WithCompTracking(start *CompRankSnapshot) Session {
	s.CompTracking = &CompTracking{
		Enabled: true,
		Start:   start,
	}
	return s
}

func (s Session) NormalizedAggregateIDs() []string {
	if s.AggregateIDs == nil {
		return make([]string, 0)
	}
	return slices.Clone(s.AggregateIDs)
}

func (s Session) TracksComp() bool {
	return s.CompTracking != nil && s.CompTracking.Enabled
}

func (s Session) IsPending() bool {
	return s.Status == SessionStatusPending && s.CompletedAt == nil
}

func (s Session) WasCompletedSince(cutoff time.Time) bool {
	return !cutoff.IsZero() && s.CompletedAt != nil && !s.CompletedAt.Before(cutoff)
}

// AllowsCompActivation accepts pending sessions and eligible late Competitive matches.
// A zero cutoff restricts activation to pending sessions.
func (s Session) AllowsCompActivation(matchPeriod, completedSince time.Time) bool {
	return s.IsPending() || (s.WasCompletedSince(completedSince) && s.IncludesActivityAt(matchPeriod))
}

func (s Session) IncludesActivityAt(period time.Time) bool {
	if !s.IsCompleted() {
		return true
	}
	return s.CompletedAt != nil && !period.After(*s.CompletedAt)
}

func (s Session) IsCompleted() bool {
	return s.Status == SessionStatusComplete || s.CompletedAt != nil
}

// Complete transitions a pending session to complete at completedAt, returning
// the updated session and whether it transitioned on this call.
func (s Session) Complete(completedAt time.Time) (Session, bool) {
	out := s
	out.AggregateIDs = s.NormalizedAggregateIDs()
	if s.IsCompleted() {
		out.Status = SessionStatusComplete
		return out, false
	}
	ts := completedAt
	out.CompletedAt = &ts
	out.Status = SessionStatusComplete
	return out, true
}

func (s Session) WantsCompFinalization() bool {
	return s.TracksComp() && s.CompTracking.End == nil
}

func (s Session) ShouldFinalizeComp() bool {
	return len(s.AggregateIDs) > 0 && s.WantsCompFinalization() && s.ID != ""
}

func (s Session) ComputeCompPointDelta(end CompRankSnapshot) *int {
	if s.CompTracking == nil || s.CompTracking.Start == nil {
		return nil
	}
	return new(end.Points - s.CompTracking.Start.Points)
}

func (s Session) IsStale(updatedAt *time.Time, now time.Time, cutoff time.Duration) bool {
	if s.LastSeenTimestamp != nil {
		return now.Sub(*s.LastSeenTimestamp) >= cutoff
	}
	if updatedAt != nil {
		return now.Sub(*updatedAt) >= cutoff
	}
	return false
}

func (s Session) IsInactive(now time.Time, cutoff time.Duration) bool {
	return now.Sub(s.StartedAt) >= cutoff
}

func SortActiveSessions(sessions []ActiveSession) []ActiveSession {
	if len(sessions) == 0 {
		return []ActiveSession{}
	}
	sorted := slices.Clone(sessions)
	slices.SortFunc(sorted, func(a, b ActiveSession) int {
		if a.StartedAt.After(b.StartedAt) {
			return -1
		}
		if a.StartedAt.Before(b.StartedAt) {
			return 1
		}
		return cmp.Compare(a.SessionID, b.SessionID)
	})
	return sorted
}
