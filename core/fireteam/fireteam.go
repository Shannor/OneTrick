package fireteam

import (
	"context"
	"fmt"
	"maps"
	"oneTrick/core/domain"
	"oneTrick/set"
	"oneTrick/utils"
	"strings"
	"time"

	clog "github.com/Shannor/canonical-logger"
)

const (
	defaultBungieFireteamReadTimeout = 6 * time.Second
	defaultBungiePartyTimeout        = 4 * time.Second
	defaultBungieStartResolveTimeout = 8 * time.Second
	defaultFireteamRetryAfter        = 10 * time.Second
	defaultFireteamRetryAfterSeconds = int(defaultFireteamRetryAfter / time.Second)
)

type Service interface {
	EnableCompTracking(ctx context.Context, actorUserID, sessionID string) (Session, error)
	GetFireteam(ctx context.Context, userID string, includeUnregistered bool) ([]Member, error)
	StartSession(ctx context.Context, actorUserID string, target StartSessionTarget, trackComp bool) (Session, error)
	StartSessions(ctx context.Context, actorUserID string, targets []StartSessionTarget, trackComp bool) ([]StartSessionResult, error)
}

type service struct {
	users               UserStore
	party               PartyReader
	profiles            CurrentCharacterReader
	sessions            SessionStore
	compRanks           CompRankReader
	partyTimeout        time.Duration
	startResolveTimeout time.Duration
}

var _ Service = (*service)(nil)

func NewService(
	users UserStore,
	party PartyReader,
	profiles CurrentCharacterReader,
	sessions SessionStore,
	compRanks CompRankReader,
) Service {
	return &service{
		users:     users,
		party:     party,
		profiles:  profiles,
		sessions:  sessions,
		compRanks: compRanks,
	}
}

func (s *service) bungiePartyTimeout() time.Duration {
	if s.partyTimeout > 0 {
		return s.partyTimeout
	}
	return defaultBungiePartyTimeout
}

func (s *service) bungieStartResolveTimeout() time.Duration {
	if s.startResolveTimeout > 0 {
		return s.startResolveTimeout
	}
	if s.partyTimeout > 0 {
		return s.partyTimeout
	}
	return defaultBungieStartResolveTimeout
}

func (s *service) GetFireteam(ctx context.Context, userID string, includeUnregistered bool) ([]Member, error) {
	const logGroup = "fireteamService.getFireteam"
	log := clog.Group(ctx, logGroup).Fields(clog.Fields{
		"userId":              userID,
		"includeUnregistered": includeUnregistered,
	})

	caller, err := s.users.GetUser(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch user: %w", err)
	}

	pmID, membershipType, err := caller.PrimaryMembership()
	if err != nil {
		return nil, err
	}

	start := time.Now()
	partySnap, timedOut, err := fetchPartySnapshot(ctx, s.party, defaultBungieFireteamReadTimeout, pmID, membershipType)
	log.Fields(clog.Fields{
		"partyLookupMs":       time.Since(start).Milliseconds(),
		"partyLookupTimedOut": timedOut,
	})
	if err != nil {
		return nil, err
	}

	caller = s.syncRosterIfNeeded(ctx, logGroup, caller, partySnap.Characters, partySnap.ObservedAt)
	partyEntries := partyEntriesFromSnapshot(partySnap)

	if len(partyEntries) == 0 {
		log.Fields(clog.Fields{
			"partySize":           0,
			"matchedMembers":      0,
			"unregisteredMembers": 0,
			"activeSessions":      0,
		})
		return []Member{}, nil
	}

	playersByMembership := indexPlayersByMembership(nil, caller)

	validEntries := make([]PartyMember, 0, len(partyEntries))
	lookupIDs := make([]string, 0, len(partyEntries))
	missingMembershipIDs := 0
	for _, entry := range partyEntries {
		mID := strings.TrimSpace(entry.MembershipID)
		if mID == "" {
			missingMembershipIDs++
			continue
		}
		validEntries = append(validEntries, PartyMember{
			MembershipID: mID,
			DisplayName:  strings.TrimSpace(entry.DisplayName),
		})
		if _, ok := playersByMembership[mID]; !ok {
			lookupIDs = append(lookupIDs, mID)
		}
	}

	lookupIDs = utils.UniqueTrimmedStrings(lookupIDs)
	if len(lookupIDs) > 0 {
		matchedPlayers, err := s.users.FindByPartyMembershipIDs(ctx, lookupIDs)
		if err != nil {
			return nil, fmt.Errorf("failed to fetch fireteam users: %w", err)
		}
		playersByMembership = indexPlayersByMembership(playersByMembership, matchedPlayers...)
	}

	matchedUserIDs := set.NewOrdered[string]()
	for _, entry := range validEntries {
		if p, ok := playersByMembership[entry.MembershipID]; ok {
			matchedUserIDs.Add(p.ID)
		}
	}

	sessionsByUser := make(map[string][]ActiveSession, matchedUserIDs.Size())
	totalActiveSessions := 0
	if matchedUserIDs.Size() > 0 && s.sessions != nil {
		activeSessions, err := s.sessions.GetActiveByUserIDs(ctx, matchedUserIDs.ToSlice())
		if err != nil {
			return nil, fmt.Errorf("failed to fetch active sessions for fireteam: %w", err)
		}
		totalActiveSessions = len(activeSessions)
		for _, ses := range activeSessions {
			sessionsByUser[ses.UserID] = append(sessionsByUser[ses.UserID], ses)
		}
	}

	seenMatched := set.New[string]()
	seenUnregistered := set.New[string]()
	members := make([]Member, 0, len(validEntries))
	matchedCount := 0
	unregisteredCount := 0
	for _, entry := range validEntries {
		if p, ok := playersByMembership[entry.MembershipID]; ok {
			if seenMatched.Contains(p.ID) {
				continue
			}
			seenMatched.Add(p.ID)
			chars := p.Characters
			if chars == nil {
				chars = []Character{}
			}
			var currentCharacterID string
			if p.ID == caller.ID {
				currentCharacterID = partySnap.CurrentCharacterID
			}
			members = append(members, Member{
				ID:                 p.ID,
				MembershipID:       p.PrimaryMembershipID,
				DisplayName:        p.DisplayName,
				Characters:         chars,
				CurrentCharacterID: currentCharacterID,
				ActiveSessions:     domain.SortActiveSessions(sessionsByUser[p.ID]),
				Registered:         true,
			})
			matchedCount++
			continue
		}
		if !includeUnregistered || seenUnregistered.Contains(entry.MembershipID) {
			continue
		}
		seenUnregistered.Add(entry.MembershipID)
		members = append(members, Member{
			ID:             "",
			MembershipID:   entry.MembershipID,
			DisplayName:    entry.DisplayName,
			Characters:     []Character{},
			ActiveSessions: []ActiveSession{},
			Registered:     false,
		})
		unregisteredCount++
	}

	log.Fields(clog.Fields{
		"partySize":            len(partyEntries),
		"missingMembershipIds": missingMembershipIDs,
		"matchedMembers":       matchedCount,
		"unregisteredMembers":  unregisteredCount,
		"activeSessions":       totalActiveSessions,
	})
	return members, nil
}

func partyEntriesFromSnapshot(snap PartySnapshot) []PartyMember {
	if len(snap.PartyMembers) > 0 {
		return snap.PartyMembers
	}
	if len(snap.MembershipIDs) == 0 {
		return nil
	}
	entries := make([]PartyMember, len(snap.MembershipIDs))
	for i, id := range snap.MembershipIDs {
		entries[i] = PartyMember{MembershipID: id}
	}
	return entries
}

func (s *service) syncRosterIfNeeded(ctx context.Context, logGroup string, player Player, liveCharacters []Character, observedAt time.Time) Player {
	if player.ID == "" || !player.CharacterRosterDiffers(liveCharacters) {
		return player
	}
	if observedAt.IsZero() {
		observedAt = time.Now().UTC()
	}
	characterIDs := domain.CharacterIDsFrom(liveCharacters)
	updated, err := s.users.UpdateCharactersIfUnchanged(ctx, player.ID, player.LastUpdatedCharacters, liveCharacters, characterIDs, observedAt)
	if err != nil {
		clog.Group(ctx, logGroup).Warning("rosterSyncFailed", clog.Fields{"err": err.Error()})
		return player
	}
	if !updated {
		clog.Group(ctx, logGroup).Set("rosterSyncSkipped", true)
		return player
	}
	return player.WithCharacters(liveCharacters, observedAt)
}

func indexPlayersByMembership(base map[string]Player, players ...Player) map[string]Player {
	indexed := maps.Clone(base)
	if indexed == nil {
		indexed = make(map[string]Player, len(players)*2)
	}
	for _, p := range players {
		if id := strings.TrimSpace(p.PrimaryMembershipID); id != "" {
			indexed[id] = p
		}
		if id := strings.TrimSpace(p.MemberID); id != "" {
			indexed[id] = p
		}
		for _, m := range p.Memberships {
			if id := strings.TrimSpace(m.ID); id != "" {
				indexed[id] = p
			}
		}
	}
	return indexed
}
