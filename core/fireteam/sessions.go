package fireteam

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"oneTrick/core/domain"
	"oneTrick/set"
	"oneTrick/utils"
	"strings"
	"time"

	clog "github.com/Shannor/canonical-logger"
	"golang.org/x/sync/errgroup"
)

const (
	bulkCompRankConcurrency = 6
	maxStartSessionTargets  = 12
)

type observedRoster struct {
	characters []Character
	observedAt time.Time
}

type authorizedParty struct {
	caller                   Player
	members                  map[string]Player
	callerCurrentCharacterID string
	callerRoster             observedRoster
}

type compRankLookup struct {
	snapshot CompRankSnapshot
	ok       bool
}

func (r compRankLookup) start() *CompRankSnapshot {
	if !r.ok {
		return nil
	}
	return new(r.snapshot)
}

func (s *service) StartSession(
	ctx context.Context,
	actorUserID string,
	rawTarget StartSessionTarget,
	trackComp bool,
) (Session, error) {
	actorID := strings.TrimSpace(actorUserID)
	if actorID == "" {
		return Session{}, ErrUnauthorized
	}
	target, err := rawTarget.Normalized()
	if err != nil {
		return Session{}, err
	}
	if s.sessions == nil {
		return Session{}, errors.New("session store not configured")
	}

	clog.Group(ctx, "fireteamService.startSession").Fields(clog.Fields{
		"actorUserId": actorID,
		"userId":      target.UserID,
		"characterId": target.CharacterID,
		"trackComp":   trackComp,
	})

	party, err := s.authorizeMembers(ctx, actorID, []string{target.UserID})
	if err != nil {
		return Session{}, err
	}
	target = party.canonicalizeTarget(target)

	activeSessions, err := s.sessions.GetActiveSessionsByUserIDs(ctx, []string{target.UserID})
	if err != nil {
		return Session{}, fmt.Errorf("failed to check active sessions: %w", err)
	}
	if _, active := indexLatestActiveSessions(activeSessions, false)[target.Key()]; active {
		return Session{}, ErrAlreadyActive
	}

	ses := newPendingSession(target.UserID, target.CharacterID, playerAuditField(party.caller, actorID), time.Now())
	if trackComp {
		var startSnap *CompRankSnapshot
		if member, ok := party.members[target.UserID]; ok {
			if snap, hasSnap, fetchErr := s.fetchStartingCompRank(ctx, member, target.CharacterID); fetchErr != nil {
				clog.Group(ctx, "fireteamService.startSession").Warning("startingCompetitiveRankUnavailable", clog.Fields{"err": fetchErr.Error()})
			} else if hasSnap {
				startSnap = &snap
			}
		} else {
			clog.Group(ctx, "fireteamService.startSession").Warning("competitiveRankMemberUnavailable", nil)
		}
		ses = ses.WithCompTracking(startSnap)
	}

	writeResults, err := s.sessions.CreateSessionsIfInactive(ctx, []Session{ses})
	if err != nil {
		return Session{}, fmt.Errorf("failed to create session: %w", err)
	}
	if len(writeResults) == 0 {
		return Session{}, errors.New("session store returned empty result")
	}
	if !writeResults[0].Created {
		return Session{}, ErrAlreadyActive
	}

	clog.Group(ctx, "fireteamService.startSession").Set("sessionId", writeResults[0].Session.ID)
	return writeResults[0].Session, nil
}

func (s *service) EnableCompTracking(ctx context.Context, actorUserID, sessionID string) (Session, error) {
	actorID := strings.TrimSpace(actorUserID)
	if actorID == "" {
		return Session{}, ErrUnauthorized
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" || strings.Contains(sessionID, "/") {
		return Session{}, fmt.Errorf("%w: invalid session ID", ErrInvalidRequest)
	}
	if s.sessions == nil {
		return Session{}, errors.New("session store not configured")
	}

	ses, err := s.sessions.GetSessionByID(ctx, sessionID)
	if err != nil {
		return Session{}, fmt.Errorf("failed to load session: %w", err)
	}
	if !ses.IsPending() {
		return Session{}, ErrSessionNotActive
	}

	party, err := s.authorizeMembers(ctx, actorID, []string{ses.UserID})
	if err != nil {
		if errors.Is(err, ErrNotInFireteam) {
			// The party lookup only includes party members. Distinguish a missing owner.
			if _, ownerErr := s.users.GetUser(ctx, ses.UserID); ownerErr != nil {
				return Session{}, fmt.Errorf("failed to fetch session owner: %w", ownerErr)
			}
		}
		return Session{}, err
	}
	if ses.TracksComp() {
		return ses, nil
	}

	tracking := CompTracking{Enabled: true}
	snap, ok, err := s.fetchStartingCompRank(ctx, party.members[ses.UserID], ses.CharacterID)
	if err != nil {
		clog.Group(ctx, "fireteamService.enableCompTracking").Warning("startingCompetitiveRankUnavailable", clog.Fields{"err": err.Error()})
	} else if ok {
		tracking.Start = new(snap)
	}

	updated, _, err := s.sessions.EnableCompTrackingIfInactive(ctx, sessionID, tracking)
	return updated, err
}

func (s *service) StartSessions(
	ctx context.Context,
	actorUserID string,
	targets []StartSessionTarget,
	trackComp bool,
) ([]StartSessionResult, error) {
	const logGroup = "fireteamService.startSessions"
	actorID := strings.TrimSpace(actorUserID)
	if actorID == "" {
		return nil, ErrUnauthorized
	}
	if len(targets) == 0 {
		return nil, fmt.Errorf("%w: members must contain at least one target", ErrInvalidRequest)
	}
	if len(targets) > maxStartSessionTargets {
		return nil, fmt.Errorf("%w: members cannot exceed %d targets", ErrInvalidRequest, maxStartSessionTargets)
	}
	if s.sessions == nil {
		return nil, errors.New("session store not configured")
	}

	normalized, uniqueUserIDs, nonSelfCount, err := normalizeStartTargets(actorID, targets)
	if err != nil {
		return nil, err
	}

	clog.Group(ctx, logGroup).Fields(clog.Fields{
		"actorUserId":      actorID,
		"requestedCount":   len(targets),
		"uniquePairCount":  len(normalized),
		"nonSelfUserCount": nonSelfCount,
		"trackComp":        trackComp,
	})

	hasAutoTarget := false
	for _, target := range normalized {
		if target.CharacterID == "" {
			hasAutoTarget = true
			break
		}
	}

	party, err := s.authorizeMembersWithTimeout(ctx, actorID, uniqueUserIDs, s.timeouts.StartResolveTimeout, hasAutoTarget)
	if err != nil {
		return nil, withFireteamRetryAfter(err)
	}

	resolvedTargets, preloadedCompRanks, liveRosters, err := s.resolveAutoStartTargets(ctx, party, normalized, trackComp)
	if err != nil {
		return nil, err
	}

	canonicalTargets, canonicalUserIDs, err := party.canonicalizeTargets(resolvedTargets)
	if err != nil {
		return nil, err
	}

	s.syncResolvedRosters(ctx, logGroup, party, liveRosters)

	activeDocs, err := s.sessions.GetActiveSessionsByUserIDs(ctx, canonicalUserIDs)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch active sessions: %w", err)
	}

	activeByPair := indexLatestActiveSessions(activeDocs, false)
	pendingTargets := filterPendingTargets(canonicalTargets, activeByPair)
	rankTargets := make([]StartSessionTarget, 0, len(canonicalTargets))
	var pendingByPair map[SessionKey]Session
	for _, target := range canonicalTargets {
		if _, preloaded := preloadedCompRanks[target.Key()]; preloaded {
			continue
		}
		if target.ExpectedSessionID != "" {
			if pendingByPair == nil {
				pendingByPair = indexLatestActiveSessions(activeDocs, true)
			}
			active := pendingByPair[target.Key()]
			if active.ID == target.ExpectedSessionID && !active.TracksComp() {
				rankTargets = append(rankTargets, target)
			}
			continue
		}
		active, found := activeByPair[target.Key()]
		if trackComp && (!found || (active.IsPending() && !active.TracksComp())) {
			rankTargets = append(rankTargets, target)
		}
	}

	compRanks := maps.Clone(preloadedCompRanks)
	var compRankFailedCount int
	if len(rankTargets) > 0 {
		fetchedCompRanks, failedCount := s.fetchBulkStartingCompRanks(ctx, rankTargets, party)
		compRankFailedCount = failedCount
		if len(fetchedCompRanks) > 0 {
			if compRanks == nil {
				compRanks = fetchedCompRanks
			} else {
				maps.Copy(compRanks, fetchedCompRanks)
			}
		}
	}

	var writeResults []CreateSessionResult
	if len(pendingTargets) > 0 {
		newSessions := buildPendingSessions(pendingTargets, playerAuditField(party.caller, actorID), time.Now(), trackComp, compRanks)
		writeResults, err = s.sessions.CreateSessionsIfInactive(ctx, newSessions)
		if err != nil {
			return nil, fmt.Errorf("failed to create fireteam sessions: %w", err)
		}
		if len(writeResults) != len(pendingTargets) {
			return nil, fmt.Errorf("session store returned %d session results, expected %d", len(writeResults), len(pendingTargets))
		}
	}

	results, startedCount, skippedCount := buildStartSessionResults(canonicalTargets, activeByPair, writeResults)
	for i, target := range canonicalTargets {
		result := results[i]
		if target.ExpectedSessionID != "" {
			tracking := CompTracking{Enabled: true, Start: compRanks[target.Key()].start()}
			updated, enabled, err := s.sessions.EnableCompTrackingForActiveSession(ctx, target.ExpectedSessionID, target.Key(), tracking)
			if errors.Is(err, ErrSessionNotActive) || errors.Is(err, ErrSessionNotFound) {
				continue
			}
			if err != nil {
				return nil, fmt.Errorf("failed to upgrade fireteam session %s: %w", target.ExpectedSessionID, err)
			}
			result.Outcome = StartSessionOutcomeCompTrackingAlreadyEnabled
			if enabled {
				result.Outcome = StartSessionOutcomeCompTrackingEnabled
			}
			result.Session = updated
			results[i] = result
			continue
		}

		ses := result.Session
		if !trackComp || result.Outcome != StartSessionOutcomeSkippedActive || !ses.IsPending() || ses.TracksComp() {
			continue
		}
		tracking := CompTracking{Enabled: true, Start: compRanks[target.Key()].start()}
		updated, _, err := s.sessions.EnableCompTrackingIfInactive(ctx, ses.ID, tracking)
		if errors.Is(err, ErrSessionNotActive) || errors.Is(err, ErrSessionNotFound) {
			// The session ended or was deleted between the active read and the upgrade.
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("failed to upgrade fireteam session %s: %w", ses.ID, err)
		}
		results[i].Session = updated
	}

	clog.Group(ctx, logGroup).Fields(clog.Fields{
		"startedCount":        startedCount,
		"skippedCount":        skippedCount,
		"compRankFailedCount": compRankFailedCount,
	})
	return results, nil
}

func (s *service) resolveAutoStartTargets(
	ctx context.Context,
	party authorizedParty,
	targets []StartSessionTarget,
	trackComp bool,
) ([]StartSessionTarget, map[SessionKey]compRankLookup, map[string]observedRoster, error) {
	resolvedCharByUser := make(map[string]string)
	autoUserIDs := set.NewOrdered[string]()
	canonicalUserTargets := make([]StartSessionTarget, len(targets))

	for i, target := range targets {
		resolved := party.canonicalizeTarget(target)
		canonicalUserTargets[i] = resolved
		if resolved.CharacterID != "" {
			continue
		}
		if resolved.UserID == party.caller.ID && !trackComp && party.callerCurrentCharacterID != "" {
			resolvedCharByUser[resolved.UserID] = party.callerCurrentCharacterID
			continue
		}
		autoUserIDs.Add(resolved.UserID)
	}

	if autoUserIDs.Size() == 0 {
		out := make([]StartSessionTarget, len(canonicalUserTargets))
		for i, target := range canonicalUserTargets {
			if target.CharacterID == "" {
				target.CharacterID = resolvedCharByUser[target.UserID]
			}
			out[i] = target
		}
		return out, nil, nil, nil
	}

	if s.profiles == nil {
		return nil, nil, nil, errors.New("current character resolver not configured")
	}

	userIDs := autoUserIDs.ToSlice()
	profiles := make([]LiveCharacterProfile, len(userIDs))
	resolveErrs := make([]error, len(userIDs))

	resolveCtx, cancel := context.WithTimeout(ctx, s.timeouts.StartResolveTimeout)
	defer cancel()

	g, gCtx := errgroup.WithContext(resolveCtx)
	g.SetLimit(bulkCompRankConcurrency)

	for idx, uid := range userIDs {
		member, hasMember := party.members[uid]
		g.Go(func() error {
			if !hasMember {
				err := fmt.Errorf("%w: user %s", ErrNotInFireteam, uid)
				resolveErrs[idx] = err
				return err
			}
			pmID, membershipType, err := member.PrimaryMembership()
			if err != nil {
				resolveErrs[idx] = err
				return err
			}
			profile, fetchErr := s.profiles.ResolveCurrentCharacter(gCtx, pmID, membershipType, trackComp)
			if fetchErr != nil {
				resolveErrs[idx] = fetchErr
				return fetchErr
			}
			if strings.TrimSpace(profile.CurrentCharacterID) == "" {
				resolveErrs[idx] = ErrDestinyUnavailable
				return ErrDestinyUnavailable
			}
			profiles[idx] = profile
			return nil
		})
	}

	if waitErr := g.Wait(); waitErr != nil {
		return nil, nil, nil, classifyAutoResolveError(ctx, waitErr, resolveErrs)
	}

	var preloadedCompRanks map[SessionKey]compRankLookup
	if trackComp {
		preloadedCompRanks = make(map[SessionKey]compRankLookup, len(userIDs))
	}
	liveRosters := make(map[string]observedRoster, len(userIDs))
	for i, uid := range userIDs {
		profile := profiles[i]
		charID := strings.TrimSpace(profile.CurrentCharacterID)
		resolvedCharByUser[uid] = charID
		if len(profile.Characters) > 0 {
			liveRosters[uid] = observedRoster{
				characters: profile.Characters,
				observedAt: profile.ObservedAt,
			}
		}
		if trackComp {
			preloadedCompRanks[SessionKey{UserID: uid, CharacterID: charID}] = compRankLookup{
				snapshot: profile.CompRank,
				ok:       profile.HasCompRank,
			}
		}
	}

	out := make([]StartSessionTarget, len(canonicalUserTargets))
	for i, target := range canonicalUserTargets {
		if target.CharacterID == "" {
			target.CharacterID = resolvedCharByUser[target.UserID]
		}
		out[i] = target
	}
	return out, preloadedCompRanks, liveRosters, nil
}

func (s *service) syncResolvedRosters(
	ctx context.Context,
	logGroup string,
	party authorizedParty,
	liveRosters map[string]observedRoster,
) {
	syncedCaller := false
	for uid, roster := range liveRosters {
		member, ok := party.members[uid]
		if !ok {
			continue
		}
		if uid == party.caller.ID {
			syncedCaller = true
		}
		s.syncRosterIfNeeded(ctx, logGroup, member, roster.characters, roster.observedAt)
	}
	if !syncedCaller && len(party.callerRoster.characters) > 0 {
		s.syncRosterIfNeeded(ctx, logGroup, party.caller, party.callerRoster.characters, party.callerRoster.observedAt)
	}
}

func classifyAutoResolveError(parentCtx context.Context, waitErr error, errs []error) error {
	if parentCtx.Err() != nil {
		return parentCtx.Err()
	}

	maxRetryAfter := 0
	primaryErr := waitErr
	if secs, ok := domain.RetryAfterSeconds(waitErr); ok {
		maxRetryAfter = max(maxRetryAfter, secs)
	}
	for _, e := range errs {
		if e == nil || errors.Is(e, context.Canceled) {
			continue
		}
		if secs, ok := domain.RetryAfterSeconds(e); ok {
			maxRetryAfter = max(maxRetryAfter, secs)
		}
		if errors.Is(primaryErr, context.Canceled) {
			primaryErr = e
		}
	}

	if errors.Is(primaryErr, context.DeadlineExceeded) && !errors.Is(primaryErr, ErrDestinyUnavailable) {
		primaryErr = fmt.Errorf("%w: %w", ErrDestinyUnavailable, primaryErr)
	}
	if errors.Is(primaryErr, ErrDestinyUnavailable) || errors.Is(primaryErr, domain.ErrBungieThrottled) {
		return domain.WithRetryAfter(primaryErr, max(defaultFireteamRetryAfterSeconds, maxRetryAfter))
	}
	return primaryErr
}

func withFireteamRetryAfter(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrDestinyUnavailable) || errors.Is(err, domain.ErrBungieThrottled) {
		upstream, _ := domain.RetryAfterSeconds(err)
		return domain.WithRetryAfter(err, max(defaultFireteamRetryAfterSeconds, upstream))
	}
	return err
}

func normalizeStartTargets(actorID string, targets []StartSessionTarget) ([]StartSessionTarget, []string, int, error) {
	seenTargets := set.New[StartSessionTarget]()
	normalized := make([]StartSessionTarget, 0, len(targets))
	uniqueUserIDs := set.NewOrdered[string]()
	nonSelfUserIDs := set.New[string]()

	for _, raw := range targets {
		target, err := raw.NormalizedForBulk()
		if err != nil {
			return nil, nil, 0, err
		}
		if seenTargets.Contains(target) {
			continue
		}
		seenTargets.Add(target)
		normalized = append(normalized, target)
		uniqueUserIDs.Add(target.UserID)
		if target.UserID != actorID {
			nonSelfUserIDs.Add(target.UserID)
		}
	}
	return normalized, uniqueUserIDs.ToSlice(), nonSelfUserIDs.Size(), nil
}

func (p authorizedParty) canonicalizeTarget(target StartSessionTarget) StartSessionTarget {
	if member, ok := p.members[target.UserID]; ok && member.ID != "" {
		target.UserID = member.ID
	}
	return target
}

func (p authorizedParty) canonicalizeTargets(targets []StartSessionTarget) ([]StartSessionTarget, []string, error) {
	expectedByPair := make(map[SessionKey]string, len(targets))
	canonical := make([]StartSessionTarget, 0, len(targets))
	uniqueUserIDs := set.NewOrdered[string]()

	for _, target := range targets {
		resolved := p.canonicalizeTarget(target)
		key := resolved.Key()
		if expected, seen := expectedByPair[key]; seen {
			if expected != resolved.ExpectedSessionID {
				return nil, nil, fmt.Errorf("%w: conflicting targets for the same user and character", ErrInvalidRequest)
			}
			continue
		}
		expectedByPair[key] = resolved.ExpectedSessionID
		canonical = append(canonical, resolved)
		uniqueUserIDs.Add(resolved.UserID)
	}
	return canonical, uniqueUserIDs.ToSlice(), nil
}

func indexLatestActiveSessions(docs []Session, pendingOnly bool) map[SessionKey]Session {
	activeByPair := make(map[SessionKey]Session, len(docs))
	for _, doc := range docs {
		if pendingOnly && !doc.IsPending() {
			continue
		}
		if doc.AggregateIDs == nil {
			doc.AggregateIDs = make([]string, 0)
		}
		key := doc.Key()
		if prev, exists := activeByPair[key]; exists && !doc.IsNewerThan(prev) {
			continue
		}
		activeByPair[key] = doc
	}
	return activeByPair
}

func filterPendingTargets(
	targets []StartSessionTarget,
	activeByPair map[SessionKey]Session,
) []StartSessionTarget {
	pending := make([]StartSessionTarget, 0, len(targets))
	for _, target := range targets {
		if target.ExpectedSessionID != "" {
			continue
		}
		if _, active := activeByPair[target.Key()]; active {
			continue
		}
		pending = append(pending, target)
	}
	return pending
}

func (s *service) fetchBulkStartingCompRanks(
	ctx context.Context,
	targets []StartSessionTarget,
	party authorizedParty,
) (map[SessionKey]compRankLookup, int) {
	if s.compRanks == nil {
		clog.Group(ctx, "fireteamService.startSessions").Warning("competitiveRankReaderNotConfigured", nil)
		return nil, 0
	}

	lookups := make([]compRankLookup, len(targets))
	compErrors := make([]error, len(targets))
	g, gCtx := errgroup.WithContext(ctx)
	g.SetLimit(bulkCompRankConcurrency)

	for idx, target := range targets {
		member, hasMember := party.members[target.UserID]
		g.Go(func() error {
			if !hasMember {
				compErrors[idx] = errors.New("authorized member missing")
				return nil
			}
			snap, ok, fetchErr := s.fetchStartingCompRank(gCtx, member, target.CharacterID)
			if fetchErr != nil {
				compErrors[idx] = fetchErr
				return nil
			}
			lookups[idx] = compRankLookup{snapshot: snap, ok: ok}
			return nil
		})
	}
	_ = g.Wait()

	failedCount := 0
	for _, fetchErr := range compErrors {
		if fetchErr != nil {
			failedCount++
		}
	}
	if failedCount > 0 {
		clog.Group(ctx, "fireteamService.startSessions").Warning("startingCompetitiveRankUnavailable", clog.Fields{
			"compRankFailedCount": failedCount,
		})
	}
	byTarget := make(map[SessionKey]compRankLookup, len(targets))
	for i, target := range targets {
		byTarget[target.Key()] = lookups[i]
	}
	return byTarget, failedCount
}

func buildPendingSessions(
	targets []StartSessionTarget,
	startedBy AuditField,
	now time.Time,
	trackComp bool,
	compRanks map[SessionKey]compRankLookup,
) []Session {
	newSessions := make([]Session, 0, len(targets))
	for _, target := range targets {
		ses := newPendingSession(target.UserID, target.CharacterID, startedBy, now)
		if trackComp {
			ses = ses.WithCompTracking(compRanks[target.Key()].start())
		}
		newSessions = append(newSessions, ses)
	}
	return newSessions
}

func buildStartSessionResults(
	targets []StartSessionTarget,
	activeByPair map[SessionKey]Session,
	writeResults []CreateSessionResult,
) ([]StartSessionResult, int, int) {
	results := make([]StartSessionResult, 0, len(targets))
	writeIdx := 0
	startedCount := 0
	skippedCount := 0
	for _, target := range targets {
		if target.ExpectedSessionID != "" {
			results = append(results, StartSessionResult{
				UserID:      target.UserID,
				CharacterID: target.CharacterID,
				Outcome:     StartSessionOutcomeStaleSession,
			})
			continue
		}
		if existing, active := activeByPair[target.Key()]; active {
			results = append(results, StartSessionResult{
				UserID:      target.UserID,
				CharacterID: target.CharacterID,
				Outcome:     StartSessionOutcomeSkippedActive,
				Session:     existing,
			})
			skippedCount++
			continue
		}
		wr := writeResults[writeIdx]
		writeIdx++
		outcome := StartSessionOutcomeSkippedActive
		if wr.Created {
			outcome = StartSessionOutcomeStarted
			startedCount++
		} else {
			skippedCount++
		}
		results = append(results, StartSessionResult{
			UserID:      target.UserID,
			CharacterID: target.CharacterID,
			Outcome:     outcome,
			Session:     wr.Session,
		})
	}
	return results, startedCount, skippedCount
}

func (s *service) authorizeMembers(ctx context.Context, actorUserID string, targetUserIDs []string) (authorizedParty, error) {
	return s.authorizeMembersWithTimeout(ctx, actorUserID, targetUserIDs, s.timeouts.PartyTimeout, false)
}

// authorizeMembersWithTimeout verifies that every non-self target user is present in the
// caller's current Bungie party using at most 1 Bungie party call and 1 batched
// user lookup. When all targets are the caller themselves and requireOnlineParty is false,
// 0 Bungie calls are made.
func (s *service) authorizeMembersWithTimeout(
	ctx context.Context,
	actorUserID string,
	targetUserIDs []string,
	timeout time.Duration,
	requireOnlineParty bool,
) (authorizedParty, error) {
	actorID := strings.TrimSpace(actorUserID)
	clog.Group(ctx, "fireteamService.authorizeMembers").Fields(clog.Fields{
		"actorUserId": actorID,
		"targetCount": len(targetUserIDs),
	})
	if actorID == "" {
		return authorizedParty{}, ErrUserNotFound
	}

	caller, err := s.users.GetUser(ctx, actorID)
	if err != nil {
		return authorizedParty{}, fmt.Errorf("failed to fetch caller: %w", err)
	}

	nonSelfTargets := collectNonSelfTargetIDs(actorID, caller.ID, targetUserIDs)
	members := make(map[string]Player, 1+len(nonSelfTargets))
	members[caller.ID] = caller
	if actorID != caller.ID {
		members[actorID] = caller
	}

	if len(nonSelfTargets) == 0 && !requireOnlineParty {
		clog.Group(ctx, "fireteamService.authorizeMembers").Fields(clog.Fields{
			"nonSelfCount":      0,
			"partyCheckSkipped": true,
		})
		return authorizedParty{caller: caller, members: members}, nil
	}

	pmID, membershipType, err := caller.PrimaryMembership()
	if err != nil {
		return authorizedParty{}, err
	}

	partySnap, _, err := fetchPartySnapshot(ctx, s.party, timeout, pmID, membershipType)
	if err != nil {
		return authorizedParty{}, err
	}

	partyIDSet, lookupIDs := parsePartyMembershipIDs(partySnap.AllMembershipIDs(), caller)
	if partyIDSet.Size() == 0 || (requireOnlineParty && !caller.MatchesAnyMembership(partyIDSet)) {
		clog.Group(ctx, "fireteamService.authorizeMembers").Fields(clog.Fields{
			"nonSelfCount":      len(nonSelfTargets),
			"partySize":         partyIDSet.Size(),
			"partyCheckSkipped": false,
		})
		return authorizedParty{}, ErrNotInFireteam
	}

	if len(lookupIDs) > 0 {
		matchedPlayers, err := s.users.FindByPartyMembershipIDs(ctx, lookupIDs)
		if err != nil {
			return authorizedParty{}, fmt.Errorf("failed to fetch fireteam users: %w", err)
		}
		for _, p := range matchedPlayers {
			if p.ID != "" && p.MatchesAnyMembership(partyIDSet) {
				members[p.ID] = p
			}
		}
	}

	for _, targetID := range nonSelfTargets {
		if _, ok := members[targetID]; !ok {
			clog.Group(ctx, "fireteamService.authorizeMembers").Fields(clog.Fields{
				"nonSelfCount":             len(nonSelfTargets),
				"partySize":                partyIDSet.Size(),
				"partyCheckSkipped":        false,
				"unauthorizedTargetUserId": targetID,
			})
			return authorizedParty{}, fmt.Errorf("%w: user %s", ErrNotInFireteam, targetID)
		}
	}

	clog.Group(ctx, "fireteamService.authorizeMembers").Fields(clog.Fields{
		"nonSelfCount":      len(nonSelfTargets),
		"partySize":         partyIDSet.Size(),
		"partyCheckSkipped": false,
	})
	return authorizedParty{
		caller:                   caller,
		members:                  members,
		callerCurrentCharacterID: partySnap.CurrentCharacterID,
		callerRoster: observedRoster{
			characters: partySnap.Characters,
			observedAt: partySnap.ObservedAt,
		},
	}, nil
}

func collectNonSelfTargetIDs(actorID, callerID string, targetUserIDs []string) []string {
	nonSelf := set.NewOrdered[string]()
	for _, rawTarget := range targetUserIDs {
		targetID := strings.TrimSpace(rawTarget)
		if targetID == "" || targetID == actorID || targetID == callerID {
			continue
		}
		nonSelf.Add(targetID)
	}
	return nonSelf.ToSlice()
}

func parsePartyMembershipIDs(rawPartyIDs []string, caller Player) (*set.Set[string], []string) {
	callerIndex := indexPlayersByMembership(nil, caller)
	partyIDSet := set.New[string]()
	lookupIDs := make([]string, 0, len(rawPartyIDs))
	for _, rawID := range rawPartyIDs {
		mID := strings.TrimSpace(rawID)
		if mID == "" {
			continue
		}
		partyIDSet.Add(mID)
		if _, isCaller := callerIndex[mID]; !isCaller {
			lookupIDs = append(lookupIDs, mID)
		}
	}
	return partyIDSet, utils.UniqueTrimmedStrings(lookupIDs)
}

func (s *service) fetchStartingCompRank(ctx context.Context, member Player, characterID string) (CompRankSnapshot, bool, error) {
	if s.compRanks == nil {
		return CompRankSnapshot{}, false, errors.New("competitive rank reader not configured")
	}
	pmID, membershipType, err := member.PrimaryMembership()
	if err != nil {
		return CompRankSnapshot{}, false, fmt.Errorf("failed to resolve primary membership: %w", err)
	}
	rankCtx, cancel := context.WithTimeout(ctx, s.timeouts.PartyTimeout)
	defer cancel()
	snap, ok, err := s.compRanks.GetCompetitiveRank(rankCtx, pmID, membershipType, characterID)
	if err != nil {
		return CompRankSnapshot{}, false, fmt.Errorf("failed to fetch starting competitive rank: %w", err)
	}
	return snap, ok, nil
}

var errPartyLookupDeadline = fmt.Errorf("fireteam party lookup: %w", context.DeadlineExceeded)

func fetchPartySnapshot(
	ctx context.Context,
	party PartyReader,
	timeout time.Duration,
	primaryMembershipID int64,
	membershipType int64,
) (PartySnapshot, bool, error) {
	partyCtx, cancel := context.WithTimeoutCause(ctx, timeout, errPartyLookupDeadline)
	snap, err := party.GetParty(partyCtx, primaryMembershipID, membershipType)
	timedOut := context.Cause(partyCtx) == errPartyLookupDeadline
	cancel()
	if err != nil {
		if errors.Is(err, ErrDestinyUnavailable) || (ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded)) {
			return PartySnapshot{}, timedOut, fmt.Errorf("%w: %w", ErrDestinyUnavailable, err)
		}
		if errors.Is(err, domain.ErrBungieThrottled) {
			return PartySnapshot{}, timedOut, err
		}
		return PartySnapshot{}, timedOut, fmt.Errorf("failed to fetch party members: %w", err)
	}
	return snap, false, nil
}
