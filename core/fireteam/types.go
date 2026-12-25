package fireteam

import (
	"context"
	"errors"
	"fmt"
	"oneTrick/core/domain"
	"oneTrick/generator"
	"strings"
	"time"
)

var (
	ErrUserNotFound       = domain.ErrUserNotFound
	ErrDestinyUnavailable = domain.ErrDestinyUnavailable
	ErrNotInFireteam      = errors.New("target user is not in caller's fireteam")
	ErrInvalidRequest     = errors.New("invalid request")
	ErrSessionNotFound    = domain.ErrSessionNotFound
	ErrSessionNotActive   = errors.New("session is not active")
	ErrAlreadyActive      = errors.New("session already active")
	ErrUnauthorized       = errors.New("unauthorized")
)

type Color = domain.Color
type ClassStat = domain.ClassStat
type Character = domain.Character
type Membership = domain.Membership
type Player = domain.User

func playerAuditField(p Player, fallbackID string) AuditField {
	id := p.ID
	if id == "" {
		id = fallbackID
	}
	return AuditField{
		ID:       id,
		Username: p.DisplayName,
	}
}

type ActiveSession = domain.ActiveSession
type SessionStatus = domain.SessionStatus

const (
	SessionStatusPending  = domain.SessionStatusPending
	SessionStatusComplete = domain.SessionStatusComplete
)

type AuditField = domain.AuditField
type CompRankSnapshot = domain.CompRankSnapshot
type CompTracking = domain.CompTracking
type SessionWeaponSummary = domain.SessionWeaponSummary
type CompanionInstance = domain.CompanionInstance
type SessionCompanion = domain.SessionCompanion
type SessionSummary = domain.SessionSummary
type SessionKey = domain.SessionKey
type Session = domain.Session

func newPendingSession(userID, characterID string, startedBy AuditField, startedAt time.Time) Session {
	return Session{
		UserID:       userID,
		CharacterID:  characterID,
		Name:         generator.SessionName(),
		Status:       SessionStatusPending,
		StartedAt:    startedAt,
		StartedBy:    new(startedBy),
		AggregateIDs: make([]string, 0),
	}
}

type StartSessionTarget struct {
	UserID            string
	CharacterID       string
	ExpectedSessionID string
}

func (t StartSessionTarget) Normalized() (StartSessionTarget, error) {
	return t.normalize(false)
}

func (t StartSessionTarget) NormalizedForBulk() (StartSessionTarget, error) {
	return t.normalize(true)
}

func (t StartSessionTarget) normalize(allowAutoCharacter bool) (StartSessionTarget, error) {
	uID := strings.TrimSpace(t.UserID)
	cID := strings.TrimSpace(t.CharacterID)
	sessionID := strings.TrimSpace(t.ExpectedSessionID)
	if uID == "" {
		if allowAutoCharacter {
			return StartSessionTarget{}, fmt.Errorf("%w: each member must include userId", ErrInvalidRequest)
		}
		return StartSessionTarget{}, fmt.Errorf("%w: each member must include userId and characterId", ErrInvalidRequest)
	}
	if t.CharacterID != "" && cID == "" {
		return StartSessionTarget{}, fmt.Errorf("%w: characterId cannot be blank", ErrInvalidRequest)
	}
	if t.ExpectedSessionID != "" && (sessionID == "" || strings.Contains(sessionID, "/") || sessionID == "." || sessionID == "..") {
		return StartSessionTarget{}, fmt.Errorf("%w: invalid expectedSessionId", ErrInvalidRequest)
	}
	if sessionID != "" && cID == "" {
		return StartSessionTarget{}, fmt.Errorf("%w: expectedSessionId requires characterId", ErrInvalidRequest)
	}
	if !allowAutoCharacter && cID == "" {
		return StartSessionTarget{}, fmt.Errorf("%w: each member must include userId and characterId", ErrInvalidRequest)
	}
	return StartSessionTarget{UserID: uID, CharacterID: cID, ExpectedSessionID: sessionID}, nil
}

func (t StartSessionTarget) Key() SessionKey {
	return SessionKey{UserID: t.UserID, CharacterID: t.CharacterID}
}

type StartSessionOutcome string

const (
	StartSessionOutcomeStarted                    StartSessionOutcome = "started"
	StartSessionOutcomeSkippedActive              StartSessionOutcome = "skipped_active"
	StartSessionOutcomeCompTrackingEnabled        StartSessionOutcome = "comp_tracking_enabled"
	StartSessionOutcomeCompTrackingAlreadyEnabled StartSessionOutcome = "comp_tracking_already_enabled"
	StartSessionOutcomeStaleSession               StartSessionOutcome = "stale_session"
)

type StartSessionResult struct {
	UserID      string
	CharacterID string
	Outcome     StartSessionOutcome
	Session     Session
}

type Member struct {
	ID                 string
	MembershipID       string
	DisplayName        string
	Characters         []Character
	CurrentCharacterID string
	ActiveSessions     []ActiveSession
	Registered         bool
}

type PartyMember struct {
	MembershipID string
	DisplayName  string
}

type PartySnapshot struct {
	MembershipIDs      []string
	PartyMembers       []PartyMember
	CurrentCharacterID string
	Characters         []Character
	ObservedAt         time.Time
}

func (s PartySnapshot) Entries() []PartyMember {
	if len(s.PartyMembers) > 0 {
		return s.PartyMembers
	}
	if len(s.MembershipIDs) == 0 {
		return nil
	}
	entries := make([]PartyMember, len(s.MembershipIDs))
	for i, id := range s.MembershipIDs {
		entries[i] = PartyMember{MembershipID: id}
	}
	return entries
}

func (s PartySnapshot) AllMembershipIDs() []string {
	if len(s.PartyMembers) == 0 {
		return s.MembershipIDs
	}
	ids := make([]string, len(s.PartyMembers))
	for i, member := range s.PartyMembers {
		ids[i] = member.MembershipID
	}
	return ids
}

type LiveCharacterProfile struct {
	CurrentCharacterID string
	Characters         []Character
	ObservedAt         time.Time
	CompRank           CompRankSnapshot
	HasCompRank        bool
}

type UserStore interface {
	GetUser(ctx context.Context, lookupID string) (Player, error)
	FindByPartyMembershipIDs(ctx context.Context, membershipIDs []string) ([]Player, error)
	UpdateCharactersIfUnchanged(ctx context.Context, userID string, expectedUpdatedAt time.Time, characters []Character, characterIDs []string, observedAt time.Time) (bool, error)
}

type PartyReader interface {
	GetParty(ctx context.Context, primaryMembershipID int64, membershipType int64) (PartySnapshot, error)
}

type CurrentCharacterReader interface {
	ResolveCurrentCharacter(ctx context.Context, primaryMembershipID int64, membershipType int64, includeCompRank bool) (LiveCharacterProfile, error)
}

type CreateSessionResult struct {
	Session Session
	Created bool
}

type SessionStore interface {
	GetSessionByID(ctx context.Context, sessionID string) (Session, error)
	EnableCompTrackingIfInactive(ctx context.Context, sessionID string, tracking CompTracking) (Session, bool, error)
	EnableCompTrackingForActiveSession(ctx context.Context, sessionID string, key SessionKey, tracking CompTracking) (Session, bool, error)
	GetActiveByUserIDs(ctx context.Context, userIDs []string) ([]ActiveSession, error)
	GetActiveSessionsByUserIDs(ctx context.Context, userIDs []string) ([]Session, error)
	CreateSessionsIfInactive(ctx context.Context, sessions []Session) ([]CreateSessionResult, error)
}

type CompRankReader interface {
	GetCompetitiveRank(ctx context.Context, primaryMembershipID int64, membershipType int64, characterID string) (CompRankSnapshot, bool, error)
}
