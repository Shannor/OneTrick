package ticker

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"oneTrick/core/domain"
	"oneTrick/generator"
	"oneTrick/set"
	"slices"
	"strings"
	"time"

	clog "github.com/Shannor/canonical-logger"
)

type profileLookupResult struct {
	profile domain.LiveProfile
	err     error
}

type cachedPGCR struct {
	performances map[string]domain.Performance
	requestedAll bool
	requested    *set.Set[string]
}

func (c cachedPGCR) covers(characterID string) bool {
	if c.requestedAll || characterID == "" {
		return true
	}
	return c.requested != nil && c.requested.Contains(characterID)
}

func (r *tickRunner) trackCharacterIDs(ids ...string) {
	r.charIDMu.Lock()
	for _, id := range ids {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			r.trackedCharIDs.Add(trimmed)
		}
	}
	r.charIDMu.Unlock()
}

func (r *tickRunner) snapshotTrackedCharacterIDs(extra ...string) []string {
	r.charIDMu.RLock()
	base := r.trackedCharIDs.ToSlice()
	r.charIDMu.RUnlock()

	if len(base) == 0 && len(extra) == 0 {
		return nil
	}
	merged := set.NewOrdered[string]()
	for _, id := range base {
		if id != "" {
			merged.Add(id)
		}
	}
	for _, id := range extra {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			merged.Add(trimmed)
		}
	}
	return merged.ToSlice()
}

func (r *tickRunner) registerActiveSession(sessionUserID, canonicalUserID, characterID, sessionID string) {
	if characterID == "" || sessionID == "" {
		return
	}
	r.activeMu.Lock()
	if sessionUserID != "" {
		r.activePairs[domain.SessionKey{UserID: sessionUserID, CharacterID: characterID}] = sessionID
	}
	if canonicalUserID != "" && canonicalUserID != sessionUserID {
		r.activePairs[domain.SessionKey{UserID: canonicalUserID, CharacterID: characterID}] = sessionID
	}
	r.activeMu.Unlock()
}

func (r *tickRunner) unregisterActiveSession(sessionUserID, canonicalUserID, characterID, sessionID string) {
	if characterID == "" {
		return
	}
	r.activeMu.Lock()
	for _, uid := range [...]string{sessionUserID, canonicalUserID} {
		if uid == "" {
			continue
		}
		key := domain.SessionKey{UserID: uid, CharacterID: characterID}
		if existingID, ok := r.activePairs[key]; ok && (sessionID == "" || existingID == sessionID) {
			delete(r.activePairs, key)
		}
	}
	r.activeMu.Unlock()
}

func (r *tickRunner) hasActiveSession(sessionUserID, canonicalUserID, characterID string) bool {
	if characterID == "" {
		return false
	}
	r.activeMu.RLock()
	defer r.activeMu.RUnlock()
	if sessionUserID != "" {
		if id := r.activePairs[domain.SessionKey{UserID: sessionUserID, CharacterID: characterID}]; id != "" {
			return true
		}
	}
	if canonicalUserID != "" && canonicalUserID != sessionUserID {
		if id := r.activePairs[domain.SessionKey{UserID: canonicalUserID, CharacterID: characterID}]; id != "" {
			return true
		}
	}
	return false
}

func (r *tickRunner) getLiveProfile(
	tickCtx, iterCtx context.Context,
	sessionUserID string,
	membership tickMembership,
) (domain.LiveProfile, domain.User, error) {
	userKey := cmp.Or(membership.user.ID, sessionUserID, membership.id)

	r.profileMu.RLock()
	cached, ok := r.profilesByUser[userKey]
	r.profileMu.RUnlock()
	if ok {
		return cached.profile, r.cachedUserOr(userKey, membership.user), cached.err
	}

	val, _, _ := r.profileFlight.Do(userKey, func() (any, error) {
		r.profileMu.RLock()
		cached, ok := r.profilesByUser[userKey]
		r.profileMu.RUnlock()
		if ok {
			return cached, nil
		}

		profile, err := r.workflow.liveProfiles.GetLiveProfile(clog.NewContext(tickCtx), membership.primaryID, membership.membershipType)
		if err == nil {
			charIDs := make([]string, 0, 1+len(profile.Characters))
			if profile.CurrentCharacterID != "" {
				charIDs = append(charIDs, profile.CurrentCharacterID)
			}
			for _, ch := range profile.Characters {
				if ch.ID != "" {
					charIDs = append(charIDs, ch.ID)
				}
			}
			r.trackCharacterIDs(charIDs...)
			r.syncUserRosterIfNeeded(tickCtx, iterCtx, membership.user, profile)
		}

		res := profileLookupResult{profile: profile, err: err}
		r.profileMu.Lock()
		r.profilesByUser[userKey] = res
		r.profileMu.Unlock()
		return res, nil
	})

	res := val.(profileLookupResult)
	return res.profile, r.cachedUserOr(userKey, membership.user), res.err
}

func (r *tickRunner) cachedUserOr(userKey string, fallback domain.User) domain.User {
	r.userMu.RLock()
	cached, ok := r.usersByID[userKey]
	r.userMu.RUnlock()
	if ok {
		return cached
	}
	return fallback
}

func (r *tickRunner) syncUserRosterIfNeeded(
	tickCtx, iterCtx context.Context,
	user domain.User,
	profile domain.LiveProfile,
) {
	if r.opts.DryRun || user.ID == "" || !user.CharacterRosterDiffers(profile.Characters) {
		return
	}
	observedAt := profile.ObservedAt
	if observedAt.IsZero() {
		observedAt = r.now.UTC()
	}
	charIDs := domain.CharacterIDsFrom(profile.Characters)
	updated, err := r.workflow.users.UpdateCharactersIfUnchanged(
		clog.NewContext(tickCtx),
		user.ID,
		user.LastUpdatedCharacters,
		profile.Characters,
		charIDs,
		observedAt,
	)
	if err != nil {
		clog.WithGroupField(iterCtx, "sessionService.syncRoster", "rosterSyncWarning", err.Error())
		return
	}
	if !updated {
		clog.WithGroupField(iterCtx, "sessionService.syncRoster", "rosterSyncSkipped", true)
		return
	}
	refreshed := user.WithCharacters(profile.Characters, observedAt)
	r.userMu.Lock()
	r.usersByID[user.ID] = refreshed
	if user.PrimaryMembershipID != "" {
		if _, exists := r.usersByID[user.PrimaryMembershipID]; exists {
			r.usersByID[user.PrimaryMembershipID] = refreshed
		}
	}
	if user.MemberID != "" {
		if _, exists := r.usersByID[user.MemberID]; exists {
			r.usersByID[user.MemberID] = refreshed
		}
	}
	r.userMu.Unlock()
}

func (r *tickRunner) prepareSessionAndLoadout(
	tickCtx, iterCtx context.Context,
	cand domain.SessionWithMeta,
	membership tickMembership,
) (domain.SessionWithMeta, tickMembership, *domain.StagedHandover, sessionTickOutcome, error) {
	if cand.Session.IsCompleted() {
		return cand, membership, nil, sessionTickOutcome{}, nil
	}
	if r.opts.DryRun {
		return cand, membership, nil, sessionTickOutcome{}, nil
	}
	if r.opts.SkipSave {
		if cand.StagedHandover != nil && cand.StagedHandover.CharacterID != "" {
			if r.hasActiveSession(cand.Session.UserID, membership.user.ID, cand.StagedHandover.CharacterID) {
				r.clearStagedHandover(iterCtx, cand.Session.ID)
				cand.StagedHandover = nil
				return cand, membership, nil, sessionTickOutcome{}, nil
			}
			r.trackCharacterIDs(cand.StagedHandover.CharacterID)
			staged := *cand.StagedHandover
			return cand, membership, &staged, sessionTickOutcome{}, nil
		}
		return cand, membership, nil, sessionTickOutcome{}, nil
	}

	if r.workflow.snapshots == nil {
		return cand, membership, nil, sessionTickOutcome{
			loadoutsFailed: 1,
			errorsTotal:    1,
		}, fmt.Errorf("snapshot service not configured for session %s", cand.Session.ID)
	}

	if r.workflow.liveProfiles == nil {
		updatedCand, loadoutOut, err := r.saveCharacterLoadout(iterCtx, cand, membership, nil)
		return updatedCand, membership, nil, loadoutOut, err
	}

	liveProfile, refreshedUser, err := r.getLiveProfile(tickCtx, iterCtx, cand.Session.UserID, membership)
	if err != nil {
		return cand, membership, nil, sessionTickOutcome{
			loadoutsFailed: 1,
			errorsTotal:    1,
		}, fmt.Errorf("failed to save loadout for session %s: %w", cand.Session.ID, err)
	}
	membership.user = refreshedUser
	membership.participant = buildTickParticipant(cand.Session.UserID, cand.Session.CharacterID, refreshedUser)

	currentCharID := strings.TrimSpace(liveProfile.CurrentCharacterID)
	switched := currentCharID != "" &&
		currentCharID != cand.Session.CharacterID &&
		liveProfile.CurrentCharacterLastPlayed.After(cand.Session.StartedAt)

	if !switched {
		if cand.StagedHandover != nil {
			r.clearStagedHandover(iterCtx, cand.Session.ID)
			cand.StagedHandover = nil
		}
		updatedCand, loadoutOut, checkInErr := r.saveCharacterLoadout(iterCtx, cand, membership, &liveProfile)
		return updatedCand, membership, nil, loadoutOut, checkInErr
	}

	if r.hasActiveSession(cand.Session.UserID, membership.user.ID, currentCharID) {
		if cand.StagedHandover != nil {
			r.clearStagedHandover(iterCtx, cand.Session.ID)
			cand.StagedHandover = nil
		}
		return cand, membership, nil, sessionTickOutcome{}, nil
	}

	var staged domain.StagedHandover
	stageChanged := false
	if cand.StagedHandover == nil || cand.StagedHandover.CharacterID != currentCharID {
		staged = domain.StagedHandover{
			CharacterID: currentCharID,
			DetectedAt:  r.now,
		}
		stageChanged = true
	} else {
		staged = *cand.StagedHandover
	}

	r.trackCharacterIDs(currentCharID)

	res, checkInErr := r.workflow.snapshots.SaveSessionCheckIn(
		iterCtx,
		cand.Session.UserID,
		membership.id,
		currentCharID,
		domain.SessionCheckInOptions{
			MembershipType:         membership.membershipType,
			LastSnapshotID:         staged.LastSnapshotID,
			LastSnapshotHash:       staged.LastSnapshotHash,
			LastSnapshotRecordedAt: staged.LastSnapshotRecordedAt,
			HeartbeatInterval:      snapshotHeartbeatPeriod,
			LiveProfile:            &liveProfile,
		},
	)
	if checkInErr != nil {
		if stageChanged {
			r.persistStagedHandover(iterCtx, cand.Session.ID, &staged)
			cand.StagedHandover = &staged
		}
		return cand, membership, cand.StagedHandover, sessionTickOutcome{
			loadoutsFailed: 1,
			errorsTotal:    1,
		}, fmt.Errorf("failed to save staged handover loadout for session %s: %w", cand.Session.ID, checkInErr)
	}

	var loadoutOut sessionTickOutcome
	if res.HistoryRecorded {
		loadoutOut.loadoutsSaved = 1
		staged.LastSnapshotID = res.SnapshotID
		staged.LastSnapshotHash = res.SnapshotHash
		staged.LastSnapshotRecordedAt = res.RecordedAt
		stageChanged = true
	} else {
		loadoutOut.loadoutsThrottled = 1
	}

	if stageChanged {
		r.persistStagedHandover(iterCtx, cand.Session.ID, &staged)
	}
	cand.StagedHandover = &staged
	return cand, membership, &staged, loadoutOut, nil
}

func (r *tickRunner) persistStagedHandover(ctx context.Context, sessionID string, staged *domain.StagedHandover) {
	if err := r.workflow.store.SetStagedHandover(ctx, sessionID, staged); err != nil {
		clog.WithGroupFields(ctx, "sessionService.stageHandover", clog.Fields{
			"warning":             "failed to persist staged handover metadata on session",
			"sessionId":           sessionID,
			"stagedHandoverError": err.Error(),
		})
	}
}

func (r *tickRunner) clearStagedHandover(ctx context.Context, sessionID string) {
	if err := r.workflow.store.SetStagedHandover(ctx, sessionID, nil); err != nil {
		clog.WithGroupFields(ctx, "sessionService.stageHandover", clog.Fields{
			"warning":             "failed to clear staged handover metadata on session",
			"sessionId":           sessionID,
			"stagedHandoverError": err.Error(),
		})
	}
}

func (r *tickRunner) saveCharacterLoadout(
	ctx context.Context,
	cand domain.SessionWithMeta,
	membership tickMembership,
	liveProfile *domain.LiveProfile,
) (domain.SessionWithMeta, sessionTickOutcome, error) {
	res, err := r.workflow.snapshots.SaveSessionCheckIn(ctx, cand.Session.UserID, membership.id, cand.Session.CharacterID, domain.SessionCheckInOptions{
		MembershipType:         membership.membershipType,
		LastSnapshotID:         cand.LastSnapshotID,
		LastSnapshotHash:       cand.LastSnapshotHash,
		LastSnapshotRecordedAt: cand.LastSnapshotRecordedAt,
		HeartbeatInterval:      snapshotHeartbeatPeriod,
		LiveProfile:            liveProfile,
	})
	if err != nil {
		return cand, sessionTickOutcome{
			loadoutsFailed: 1,
			errorsTotal:    1,
		}, fmt.Errorf("failed to save loadout for session %s: %w", cand.Session.ID, err)
	}
	if !res.HistoryRecorded {
		return cand, sessionTickOutcome{loadoutsThrottled: 1}, nil
	}
	if err := r.workflow.store.SetLastSnapshot(ctx, cand.Session.ID, res.SnapshotID, res.SnapshotHash, res.RecordedAt); err != nil {
		clog.WithGroupFields(ctx, "sessionService.saveLoadout", clog.Fields{
			"warning":           "failed to persist last snapshot metadata on session",
			"sessionId":         cand.Session.ID,
			"lastSnapshotError": err.Error(),
		})
	} else {
		cand.LastSnapshotID = res.SnapshotID
		cand.LastSnapshotHash = res.SnapshotHash
		cand.LastSnapshotRecordedAt = res.RecordedAt
	}
	return cand, sessionTickOutcome{loadoutsSaved: 1}, nil
}

func qualifiesForHandover(
	source domain.Session,
	staged domain.StagedHandover,
	lastSourceMatchPeriod time.Time,
	period time.Time,
) bool {
	if !period.After(activityGraceCutoff(source)) {
		return false
	}
	if !lastSourceMatchPeriod.IsZero() && !period.After(lastSourceMatchPeriod) {
		return false
	}
	if !period.After(source.StartedAt) {
		if len(source.AggregateIDs) > 0 {
			return false
		}
		if !staged.DetectedAt.IsZero() && !period.After(staged.DetectedAt.Add(-activityStartGracePeriod)) {
			return false
		}
	}
	return true
}

func (r *tickRunner) fetchHandoverActivities(
	ctx context.Context,
	source domain.Session,
	staged domain.StagedHandover,
	membership tickMembership,
	lastSourceMatchPeriod time.Time,
) (string, []domain.ActivityInfo, error) {
	rawActivities, err := r.workflow.activityHistory.GetActivityHistory(
		ctx,
		membership.id,
		membership.membershipType,
		staged.CharacterID,
		domain.ActivityQueryAllPvP,
		tickActivityPageSize,
		0,
	)
	if err != nil {
		return "", nil, fmt.Errorf("failed to get handover activities for session %s character %s: %w", source.ID, staged.CharacterID, err)
	}

	filtered := filterTickActivities(rawActivities)
	if len(filtered) == 0 {
		return "", nil, nil
	}

	candidates := make([]domain.ActivityInfo, 0, len(filtered))
	ids := make([]string, 0, len(filtered))
	for _, act := range filtered {
		if qualifiesForHandover(source, staged, lastSourceMatchPeriod, act.Period) {
			candidates = append(candidates, act)
			ids = append(ids, act.InstanceID)
		}
	}
	if len(candidates) == 0 {
		return "", nil, nil
	}

	var existingByActivity map[string]domain.Aggregate
	if r.workflow.aggregates != nil {
		existingAggs, aggErr := r.workflow.aggregates.GetByActivityIDs(ctx, ids)
		if aggErr != nil {
			return "", nil, fmt.Errorf("failed to fetch existing handover aggregates for session %s: %w", source.ID, aggErr)
		}
		existingByActivity = make(map[string]domain.Aggregate, len(existingAggs))
		for _, agg := range existingAggs {
			existingByActivity[agg.ActivityID] = agg
		}
	}

	qualifying := make([]domain.ActivityInfo, 0, len(candidates))
	for _, act := range candidates {
		if hasSessionLink(existingByActivity[act.InstanceID], staged.CharacterID) {
			continue
		}
		qualifying = append(qualifying, act)
	}
	if len(qualifying) == 0 {
		return "", nil, nil
	}

	latestID := qualifying[0].InstanceID
	slices.Reverse(qualifying)
	return latestID, qualifying, nil
}

func (r *tickRunner) tryCommitHandover(
	tickCtx, iterCtx context.Context,
	sourceCand domain.SessionWithMeta,
	staged domain.StagedHandover,
	membership tickMembership,
	lastSourceMatchPeriod time.Time,
	sourceProcessed bool,
) (handled bool, out sessionTickOutcome, err error) {
	destCharID := strings.TrimSpace(staged.CharacterID)
	if destCharID == "" || destCharID == sourceCand.Session.CharacterID {
		return false, out, nil
	}

	if r.hasActiveSession(sourceCand.Session.UserID, membership.user.ID, destCharID) {
		r.clearStagedHandover(iterCtx, sourceCand.Session.ID)
		return false, out, nil
	}

	destLock := lockStripe(&r.charLocks, destCharID)
	defer destLock.Unlock()

	if r.hasActiveSession(sourceCand.Session.UserID, membership.user.ID, destCharID) {
		r.clearStagedHandover(iterCtx, sourceCand.Session.ID)
		return false, out, nil
	}

	latestBID, bHistories, fetchErr := r.fetchHandoverActivities(iterCtx, sourceCand.Session, staged, membership, lastSourceMatchPeriod)
	if fetchErr != nil {
		out.sessionsErrored++
		out.errorsTotal++
		return true, out, fetchErr
	}
	if len(bHistories) == 0 {
		return false, out, nil
	}
	out.activitiesFound += len(bHistories)

	hasReadyPerf := false
	for _, h := range bHistories {
		perfs, perfErr := r.getPerformances(tickCtx, h.InstanceID, destCharID)
		if perfErr != nil {
			out.errorsTotal++
			return true, out, fmt.Errorf("failed to fetch performances for handover activity %s: %w", h.InstanceID, perfErr)
		}
		if _, ok := perfs[destCharID]; ok {
			hasReadyPerf = true
		}
	}
	if !hasReadyPerf {
		return false, out, nil
	}

	firstBPeriod := bHistories[0].Period
	s2StartedAt := minNonZeroTime(staged.DetectedAt, firstBPeriod)
	sourceHasMatches := len(sourceCand.Session.AggregateIDs) > 0
	var s1CompletedAt time.Time
	if sourceHasMatches {
		s1CompletedAt = minNonZeroTime(r.now, s2StartedAt)
		if s1CompletedAt.Before(sourceCand.Session.StartedAt) {
			s1CompletedAt = sourceCand.Session.StartedAt
		}
		if s2StartedAt.Before(s1CompletedAt) {
			s2StartedAt = s1CompletedAt
		}
	}

	s2Draft := domain.Session{
		UserID:       sourceCand.Session.UserID,
		CharacterID:  destCharID,
		Name:         generator.SessionName(),
		Status:       domain.SessionStatusPending,
		StartedAt:    s2StartedAt,
		StartedBy:    cloneAuditField(sourceCand.Session.StartedBy),
		AggregateIDs: make([]string, 0),
	}
	var initialSnap *domain.SessionCheckInResult
	if staged.LastSnapshotID != "" {
		initialSnap = &domain.SessionCheckInResult{
			SnapshotID:      staged.LastSnapshotID,
			SnapshotHash:    staged.LastSnapshotHash,
			HistoryRecorded: true,
			RecordedAt:      staged.LastSnapshotRecordedAt,
		}
	}

	userKey := cmp.Or(membership.user.ID, sourceCand.Session.UserID, membership.id)
	handoverMu := lockStripe(&r.handoverLocks, userKey)
	if r.hasActiveSession(sourceCand.Session.UserID, membership.user.ID, destCharID) {
		handoverMu.Unlock()
		r.clearStagedHandover(iterCtx, sourceCand.Session.ID)
		return false, out, nil
	}
	s2, created, createErr := r.workflow.store.CreateHandoverSession(iterCtx, s2Draft, initialSnap)
	if createErr != nil {
		handoverMu.Unlock()
		out.sessionsErrored++
		out.errorsTotal++
		return true, out, fmt.Errorf("failed to create handover session from %s to character %s: %w", sourceCand.Session.ID, destCharID, createErr)
	}
	if !created {
		if s2.ID != "" {
			r.registerActiveSession(s2.UserID, membership.user.ID, destCharID, s2.ID)
		}
		handoverMu.Unlock()
		r.clearStagedHandover(iterCtx, sourceCand.Session.ID)
		return false, out, nil
	}
	r.registerActiveSession(s2.UserID, membership.user.ID, destCharID, s2.ID)
	handoverMu.Unlock()

	destParticipant := buildTickParticipant(s2.UserID, destCharID, membership.user)
	destMembership := membership
	destMembership.participant = destParticipant

	bLinkRes, fatalBErr, linkBErr := r.linkActivities(tickCtx, iterCtx, s2, destParticipant, bHistories)
	out.errorsTotal += bLinkRes.activityErrors
	if linkBErr != nil {
		if fatalBErr {
			out.sessionsErrored++
			out.errorsTotal++
		}
		return true, out, linkBErr
	}

	s2Meta := domain.SessionWithMeta{
		Session:                s2,
		LastSnapshotID:         staged.LastSnapshotID,
		LastSnapshotHash:       staged.LastSnapshotHash,
		LastSnapshotRecordedAt: staged.LastSnapshotRecordedAt,
	}
	bProgressOut, persistBErr := r.persistSessionProgress(iterCtx, s2Meta, destMembership, latestBID, bLinkRes)
	if bProgressOut.compAutoTriggered {
		out.compAutoTriggered = true
	}
	if bProgressOut.persistSessionMap && bProgressOut.updatedSession != nil {
		out.extraSessions = append(out.extraSessions, *bProgressOut.updatedSession)
	}
	out.dirtySessionIDs = append(out.dirtySessionIDs, bProgressOut.dirtySessionIDs...)
	out.sessionsErrored += bProgressOut.sessionsErrored
	out.aggregatesAdded += bProgressOut.aggregatesAdded
	out.aggregatesRefreshed += bProgressOut.aggregatesRefreshed
	out.errorsTotal += bProgressOut.errorsTotal
	if persistBErr != nil {
		return true, out, persistBErr
	}

	if !r.opts.DryRun && r.workflow.goals != nil {
		if refreshErr := r.workflow.goals.RefreshProgress(iterCtx, s2.UserID, destCharID); refreshErr != nil {
			out.errorsTotal++
			clog.WithGroupField(iterCtx, "goals", "handoverProgressError", refreshErr.Error())
		}
	}

	r.unregisterActiveSession(sourceCand.Session.UserID, membership.user.ID, sourceCand.Session.CharacterID, sourceCand.Session.ID)
	if !sourceHasMatches {
		if delErr := r.workflow.maintenance.Delete(iterCtx, sourceCand.Session.ID); delErr != nil {
			out.sessionsErrored++
			out.errorsTotal++
			return true, out, fmt.Errorf("failed to delete 0-match source session %s on handover: %w", sourceCand.Session.ID, delErr)
		}
		out.deletedSessionID = sourceCand.Session.ID
	} else {
		completedSource, endErr := r.workflow.completeHandoverSession(iterCtx, sourceCand.Session, s1CompletedAt)
		if endErr != nil {
			out.sessionsErrored++
			out.errorsTotal++
			return true, out, fmt.Errorf("failed to complete source session %s on handover: %w", sourceCand.Session.ID, endErr)
		}
		out.updatedSession = &completedSource
		out.persistSessionMap = true
		if completedSource.ShouldFinalizeComp() {
			out.queueCompSessionID = completedSource.ID
		}
	}

	if !sourceProcessed {
		out.sessionsProcessed = 1
	}

	clog.WithGroupFields(iterCtx, "session.handover", clog.Fields{
		"fromSessionId":   sourceCand.Session.ID,
		"toSessionId":     s2.ID,
		"fromCharacterId": sourceCand.Session.CharacterID,
		"toCharacterId":   destCharID,
		"sourceDeleted":   !sourceHasMatches,
	})
	return true, out, nil
}

func (t *TickWorkflow) completeHandoverSession(
	ctx context.Context,
	ses domain.Session,
	completedAt time.Time,
) (domain.Session, error) {
	completedBy := domain.AuditField{
		ID:       "system",
		Username: "system",
	}
	completed, _ := ses.Complete(completedAt)
	completed.CompletedBy = &completedBy

	var summaryPtr *domain.SessionSummary
	if t.summaries != nil {
		summary, err := t.summaries.ComputeSessionSummary(ctx, completed)
		if err != nil {
			clog.WithGroupFields(ctx, "sessionService.endSession", clog.Fields{
				"warning":      "failed to compute session summary while completing handover session",
				"sessionId":    ses.ID,
				"summaryError": err.Error(),
			})
		} else {
			summaryPtr = &summary
			completed.Summary = &summary
		}
	}
	if err := t.maintenance.EndSession(ctx, ses.ID, completedBy, completedAt, summaryPtr); err != nil {
		return domain.Session{}, fmt.Errorf("failed to end session: %w", err)
	}
	return completed, nil
}

func cloneAuditField(a *domain.AuditField) *domain.AuditField {
	if a == nil {
		return nil
	}
	return new(*a)
}

func minNonZeroTime(a, b time.Time) time.Time {
	if a.IsZero() {
		return b
	}
	if b.IsZero() || a.Before(b) {
		return a
	}
	return b
}

func mergePGCRMaps(base, incoming map[string]domain.Performance) map[string]domain.Performance {
	if len(base) == 0 {
		return maps.Clone(incoming)
	}
	merged := make(map[string]domain.Performance, len(base)+len(incoming))
	maps.Copy(merged, base)
	maps.Copy(merged, incoming)
	return merged
}
