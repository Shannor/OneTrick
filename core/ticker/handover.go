package ticker

import (
	"cmp"
	"context"
	"errors"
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

type handoverPlan struct {
	primary           *domain.StagedHandover
	clearIfNoHandover bool
	nextCharacterID   string
	liveProfile       *domain.LiveProfile
}

type handoverAttemptStatus int

const (
	handoverNoMatch handoverAttemptStatus = iota
	handoverClearedExternal
	handoverPendingRetry
	handoverCommitted
	handoverFailed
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

func (r *tickRunner) hasExternalActiveSession(sessionUserID, canonicalUserID, characterID, allowedTargetSessionID string) bool {
	if characterID == "" {
		return false
	}
	r.activeMu.RLock()
	defer r.activeMu.RUnlock()
	if sessionUserID != "" {
		if id := r.activePairs[domain.SessionKey{UserID: sessionUserID, CharacterID: characterID}]; id != "" && id != allowedTargetSessionID {
			return true
		}
	}
	if canonicalUserID != "" && canonicalUserID != sessionUserID {
		if id := r.activePairs[domain.SessionKey{UserID: canonicalUserID, CharacterID: characterID}]; id != "" && id != allowedTargetSessionID {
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
) (domain.SessionWithMeta, tickMembership, handoverPlan, sessionTickOutcome, error) {
	if cand.Session.IsCompleted() || r.opts.DryRun {
		return cand, membership, handoverPlan{}, sessionTickOutcome{}, nil
	}
	if r.opts.SkipSave {
		if cand.StagedHandover != nil && cand.StagedHandover.CharacterID != "" {
			if r.hasExternalActiveSession(cand.Session.UserID, membership.user.ID, cand.StagedHandover.CharacterID, cand.StagedHandover.TargetSessionID) {
				r.clearStagedHandover(iterCtx, cand.Session.ID)
				cand.StagedHandover = nil
				return cand, membership, handoverPlan{}, sessionTickOutcome{}, nil
			}
			r.trackCharacterIDs(cand.StagedHandover.CharacterID)
			staged := *cand.StagedHandover
			return cand, membership, handoverPlan{primary: &staged}, sessionTickOutcome{}, nil
		}
		return cand, membership, handoverPlan{}, sessionTickOutcome{}, nil
	}

	if r.workflow.snapshots == nil {
		return cand, membership, handoverPlan{}, sessionTickOutcome{
			loadoutsFailed: 1,
			errorsTotal:    1,
		}, fmt.Errorf("snapshot service not configured for session %s", cand.Session.ID)
	}

	if r.workflow.liveProfiles == nil {
		updatedCand, loadoutOut, err := r.saveCharacterLoadout(iterCtx, cand, membership, nil)
		return updatedCand, membership, handoverPlan{}, loadoutOut, err
	}

	liveProfile, refreshedUser, err := r.getLiveProfile(tickCtx, iterCtx, cand.Session.UserID, membership)
	if err != nil {
		return cand, membership, handoverPlan{}, sessionTickOutcome{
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

	var prevStaged *domain.StagedHandover
	if cand.StagedHandover != nil {
		prevCharID := strings.TrimSpace(cand.StagedHandover.CharacterID)
		if prevCharID != "" && prevCharID != cand.Session.CharacterID {
			copyStaged := *cand.StagedHandover
			copyStaged.CharacterID = prevCharID
			prevStaged = &copyStaged
		}
	}

	if !switched {
		if prevStaged != nil {
			r.trackCharacterIDs(prevStaged.CharacterID)
			updatedCand, loadoutOut, checkInErr := r.saveCharacterLoadout(iterCtx, cand, membership, &liveProfile)
			return updatedCand, membership, handoverPlan{
				primary:           prevStaged,
				clearIfNoHandover: true,
			}, loadoutOut, checkInErr
		}
		if cand.StagedHandover != nil {
			r.clearStagedHandover(iterCtx, cand.Session.ID)
			cand.StagedHandover = nil
		}
		updatedCand, loadoutOut, checkInErr := r.saveCharacterLoadout(iterCtx, cand, membership, &liveProfile)
		return updatedCand, membership, handoverPlan{}, loadoutOut, checkInErr
	}

	if prevStaged != nil && prevStaged.CharacterID != currentCharID {
		r.trackCharacterIDs(prevStaged.CharacterID, currentCharID)
		return cand, membership, handoverPlan{
			primary:         prevStaged,
			nextCharacterID: currentCharID,
			liveProfile:     new(liveProfile),
		}, sessionTickOutcome{}, nil
	}

	var allowedTargetID string
	if prevStaged != nil {
		allowedTargetID = prevStaged.TargetSessionID
	}
	if r.hasExternalActiveSession(cand.Session.UserID, membership.user.ID, currentCharID, allowedTargetID) {
		if cand.StagedHandover != nil {
			r.clearStagedHandover(iterCtx, cand.Session.ID)
			cand.StagedHandover = nil
		}
		return cand, membership, handoverPlan{}, sessionTickOutcome{}, nil
	}

	updatedCand, staged, loadoutOut, checkInErr := r.stageAndCheckInCharacter(
		iterCtx,
		cand,
		membership,
		currentCharID,
		&liveProfile,
		prevStaged,
	)
	return updatedCand, membership, handoverPlan{primary: staged}, loadoutOut, checkInErr
}

func (r *tickRunner) stageAndCheckInCharacter(
	iterCtx context.Context,
	cand domain.SessionWithMeta,
	membership tickMembership,
	targetCharID string,
	liveProfile *domain.LiveProfile,
	existingStage *domain.StagedHandover,
) (domain.SessionWithMeta, *domain.StagedHandover, sessionTickOutcome, error) {
	var staged domain.StagedHandover
	stageChanged := false
	if existingStage == nil || existingStage.CharacterID != targetCharID {
		staged = domain.StagedHandover{
			CharacterID: targetCharID,
			DetectedAt:  r.now,
		}
		stageChanged = true
	} else {
		staged = *existingStage
	}

	r.trackCharacterIDs(targetCharID)

	res, checkInErr := r.workflow.snapshots.SaveSessionCheckIn(
		iterCtx,
		cand.Session.UserID,
		membership.id,
		targetCharID,
		domain.SessionCheckInOptions{
			MembershipType:         membership.membershipType,
			LastSnapshotID:         staged.LastSnapshotID,
			LastSnapshotHash:       staged.LastSnapshotHash,
			LastSnapshotRecordedAt: staged.LastSnapshotRecordedAt,
			HeartbeatInterval:      snapshotHeartbeatPeriod,
			LiveProfile:            liveProfile,
		},
	)
	if checkInErr != nil {
		if stageChanged {
			r.persistStagedHandover(iterCtx, cand.Session.ID, &staged)
			cand.StagedHandover = &staged
		}
		return cand, cand.StagedHandover, sessionTickOutcome{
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
	return cand, &staged, loadoutOut, nil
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
	resumedTarget *domain.Session,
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

	var recordedOnTarget *set.Set[string]
	if resumedTarget != nil {
		recordedOnTarget = set.FromSlice(resumedTarget.AggregateIDs)
	}
	qualifying := make([]domain.ActivityInfo, 0, len(candidates))
	for _, act := range candidates {
		existingAgg := existingByActivity[act.InstanceID]
		if hasSessionLink(existingAgg, staged.CharacterID) {
			if resumedTarget == nil ||
				existingAgg.SnapshotLinks[staged.CharacterID].SessionID != resumedTarget.ID ||
				recordedOnTarget.Contains(existingAgg.ID) {
				continue
			}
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

func (r *tickRunner) executeHandoverPlan(
	tickCtx, iterCtx context.Context,
	sourceCand domain.SessionWithMeta,
	membership tickMembership,
	plan handoverPlan,
	lastSourceMatchPeriod time.Time,
	sourceProcessed bool,
) (handedOver bool, out sessionTickOutcome, err error) {
	if plan.primary == nil {
		return false, out, nil
	}

	status, primaryOut, primaryErr := r.tryCommitHandover(
		tickCtx,
		iterCtx,
		sourceCand,
		*plan.primary,
		membership,
		lastSourceMatchPeriod,
		sourceProcessed,
	)
	out = primaryOut
	switch status {
	case handoverCommitted, handoverFailed:
		return true, out, primaryErr
	case handoverPendingRetry:
		return false, out, nil
	case handoverNoMatch, handoverClearedExternal:
	}

	if plan.clearIfNoHandover {
		if status != handoverClearedExternal {
			r.clearStagedHandover(iterCtx, sourceCand.Session.ID)
		}
		return false, out, nil
	}

	nextCharID := strings.TrimSpace(plan.nextCharacterID)
	if nextCharID == "" {
		return false, out, nil
	}
	if r.hasExternalActiveSession(sourceCand.Session.UserID, membership.user.ID, nextCharID, "") {
		if status != handoverClearedExternal {
			r.clearStagedHandover(iterCtx, sourceCand.Session.ID)
		}
		return false, out, nil
	}

	updatedCand, nextStaged, loadoutOut, checkInErr := r.stageAndCheckInCharacter(
		iterCtx,
		sourceCand,
		membership,
		nextCharID,
		plan.liveProfile,
		nil,
	)
	out.loadoutsSaved += loadoutOut.loadoutsSaved
	out.loadoutsThrottled += loadoutOut.loadoutsThrottled
	out.loadoutsFailed += loadoutOut.loadoutsFailed
	out.errorsTotal += loadoutOut.errorsTotal
	if checkInErr != nil {
		return true, out, checkInErr
	}
	if nextStaged == nil {
		return false, out, nil
	}

	nextStatus, nextOut, nextErr := r.tryCommitHandover(
		tickCtx,
		iterCtx,
		updatedCand,
		*nextStaged,
		membership,
		lastSourceMatchPeriod,
		sourceProcessed,
	)
	out.queueCompSessionID = cmp.Or(nextOut.queueCompSessionID, out.queueCompSessionID)
	if nextOut.compAutoTriggered {
		out.compAutoTriggered = true
	}
	out.deletedSessionID = cmp.Or(nextOut.deletedSessionID, out.deletedSessionID)
	if nextOut.updatedSession != nil {
		out.updatedSession = nextOut.updatedSession
		out.persistSessionMap = nextOut.persistSessionMap
	}
	out.extraSessions = append(out.extraSessions, nextOut.extraSessions...)
	out.dirtySessionIDs = append(out.dirtySessionIDs, nextOut.dirtySessionIDs...)
	out.sessionsProcessed += nextOut.sessionsProcessed
	out.sessionsErrored += nextOut.sessionsErrored
	out.activitiesFound += nextOut.activitiesFound
	out.aggregatesAdded += nextOut.aggregatesAdded
	out.aggregatesRefreshed += nextOut.aggregatesRefreshed
	out.errorsTotal += nextOut.errorsTotal
	if nextStatus == handoverCommitted || nextStatus == handoverFailed {
		return true, out, nextErr
	}
	return false, out, nil
}

func (r *tickRunner) tryCommitHandover(
	tickCtx, iterCtx context.Context,
	sourceCand domain.SessionWithMeta,
	staged domain.StagedHandover,
	membership tickMembership,
	lastSourceMatchPeriod time.Time,
	sourceProcessed bool,
) (status handoverAttemptStatus, out sessionTickOutcome, err error) {
	destCharID := strings.TrimSpace(staged.CharacterID)
	if destCharID == "" || destCharID == sourceCand.Session.CharacterID {
		return handoverNoMatch, out, nil
	}

	if r.hasExternalActiveSession(sourceCand.Session.UserID, membership.user.ID, destCharID, staged.TargetSessionID) {
		r.clearStagedHandover(iterCtx, sourceCand.Session.ID)
		return handoverClearedExternal, out, nil
	}

	destLock := lockStripe(&r.charLocks, destCharID)
	defer destLock.Unlock()

	if r.hasExternalActiveSession(sourceCand.Session.UserID, membership.user.ID, destCharID, staged.TargetSessionID) {
		r.clearStagedHandover(iterCtx, sourceCand.Session.ID)
		return handoverClearedExternal, out, nil
	}

	var resumedTarget *domain.Session
	if staged.TargetSessionID != "" {
		targetSes, getErr := r.workflow.store.Get(iterCtx, staged.TargetSessionID)
		if getErr != nil {
			if !errors.Is(getErr, domain.ErrSessionNotFound) {
				out.sessionsErrored++
				out.errorsTotal++
				return handoverFailed, out, fmt.Errorf("failed to load staged handover target %s: %w", staged.TargetSessionID, getErr)
			}
		} else if targetSes.UserID == sourceCand.Session.UserID &&
			targetSes.CharacterID == destCharID &&
			(targetSes.IsPending() || len(targetSes.AggregateIDs) > 0) {
			resumedTarget = &targetSes
		}
	}

	latestBID, bHistories, fetchErr := r.fetchHandoverActivities(iterCtx, sourceCand.Session, staged, membership, lastSourceMatchPeriod, resumedTarget)
	if fetchErr != nil {
		out.sessionsErrored++
		out.errorsTotal++
		return handoverFailed, out, fetchErr
	}
	targetAlreadyHasMatches := resumedTarget != nil && len(resumedTarget.AggregateIDs) > 0
	if len(bHistories) == 0 && !targetAlreadyHasMatches {
		if resumedTarget != nil && resumedTarget.IsPending() {
			return handoverPendingRetry, out, nil
		}
		return handoverNoMatch, out, nil
	}
	out.activitiesFound += len(bHistories)

	if len(bHistories) > 0 {
		hasReadyPerf := false
		for _, h := range bHistories {
			perfs, perfErr := r.getPerformances(tickCtx, h.InstanceID, destCharID)
			if perfErr != nil {
				out.errorsTotal++
				return handoverFailed, out, fmt.Errorf("failed to fetch performances for handover activity %s: %w", h.InstanceID, perfErr)
			}
			if _, ok := perfs[destCharID]; ok {
				hasReadyPerf = true
			}
		}
		if !hasReadyPerf && !targetAlreadyHasMatches {
			return handoverPendingRetry, out, nil
		}
	}

	var firstBPeriod time.Time
	if len(bHistories) > 0 {
		firstBPeriod = bHistories[0].Period
	} else if resumedTarget != nil {
		firstBPeriod = resumedTarget.StartedAt
	}
	s2StartedAt := minNonZeroTime(staged.DetectedAt, firstBPeriod)
	if resumedTarget != nil && !resumedTarget.StartedAt.IsZero() {
		s2StartedAt = resumedTarget.StartedAt
	}

	s1CompletedAt := minNonZeroTime(r.now, s2StartedAt)
	if s1CompletedAt.Before(sourceCand.Session.StartedAt) {
		s1CompletedAt = sourceCand.Session.StartedAt
	}
	if !lastSourceMatchPeriod.IsZero() && s1CompletedAt.Before(lastSourceMatchPeriod) {
		s1CompletedAt = lastSourceMatchPeriod
	}
	if resumedTarget == nil && len(sourceCand.Session.AggregateIDs) > 0 && s2StartedAt.Before(s1CompletedAt) {
		s2StartedAt = s1CompletedAt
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
	if r.hasExternalActiveSession(sourceCand.Session.UserID, membership.user.ID, destCharID, staged.TargetSessionID) {
		handoverMu.Unlock()
		r.clearStagedHandover(iterCtx, sourceCand.Session.ID)
		return handoverClearedExternal, out, nil
	}
	prepRes, prepErr := r.workflow.store.PrepareHandoverTarget(iterCtx, PrepareHandoverTargetInput{
		SourceSessionID:         sourceCand.Session.ID,
		ExpectedStagedCharacter: destCharID,
		TargetDraft:             s2Draft,
		InitialSnapshot:         initialSnap,
	})
	if prepErr != nil {
		handoverMu.Unlock()
		out.sessionsErrored++
		out.errorsTotal++
		return handoverFailed, out, fmt.Errorf("failed to prepare handover session from %s to character %s: %w", sourceCand.Session.ID, destCharID, prepErr)
	}
	switch prepRes.Status {
	case HandoverTargetSourceInactive:
		handoverMu.Unlock()
		r.unregisterActiveSession(sourceCand.Session.UserID, membership.user.ID, sourceCand.Session.CharacterID, sourceCand.Session.ID)
		return handoverNoMatch, out, nil
	case HandoverTargetAlreadyActive:
		if prepRes.Target.ID != "" {
			r.registerActiveSession(prepRes.Target.UserID, membership.user.ID, destCharID, prepRes.Target.ID)
		}
		handoverMu.Unlock()
		return handoverClearedExternal, out, nil
	case HandoverTargetCreated, HandoverTargetResumed:
	}

	s2 := prepRes.Target
	if s2.IsPending() {
		r.registerActiveSession(s2.UserID, membership.user.ID, destCharID, s2.ID)
	}
	handoverMu.Unlock()

	if s2.IsPending() && (len(bHistories) > 0 || len(s2.AggregateIDs) == 0) {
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
			return handoverFailed, out, linkBErr
		}
		if prepRes.Status == HandoverTargetResumed && len(s2.AggregateIDs) == 0 && len(bLinkRes.aggregateIDs) == 0 {
			recoveredIDs, recoveredDirty, recErr := r.recoverTargetAggregateIDs(iterCtx, s2, destCharID, bLinkRes.aggregateIDs)
			if recErr != nil {
				out.sessionsErrored++
				out.errorsTotal++
				return handoverFailed, out, recErr
			}
			bLinkRes.aggregateIDs = recoveredIDs
			bLinkRes.dirtySessionIDs = append(bLinkRes.dirtySessionIDs, recoveredDirty...)
		}

		if len(bLinkRes.aggregateIDs) > 0 {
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
				s2 = *bProgressOut.updatedSession
				out.extraSessions = append(out.extraSessions, s2)
			}
			out.dirtySessionIDs = append(out.dirtySessionIDs, bProgressOut.dirtySessionIDs...)
			out.sessionsErrored += bProgressOut.sessionsErrored
			out.aggregatesAdded += bProgressOut.aggregatesAdded
			out.aggregatesRefreshed += bProgressOut.aggregatesRefreshed
			out.errorsTotal += bProgressOut.errorsTotal
			if persistBErr != nil {
				return handoverFailed, out, persistBErr
			}
		} else if prepRes.Status == HandoverTargetCreated {
			out.extraSessions = append(out.extraSessions, s2)
		}

		if len(s2.AggregateIDs) == 0 {
			if bLinkRes.activityErrors > 0 {
				out.sessionsErrored++
				return handoverFailed, out, fmt.Errorf("handover target session %s linked 0 matches for source %s", s2.ID, sourceCand.Session.ID)
			}
			return handoverPendingRetry, out, nil
		}
	}

	if len(s2.AggregateIDs) == 0 {
		return handoverPendingRetry, out, nil
	}

	if !r.opts.DryRun && r.workflow.goals != nil {
		if refreshErr := r.workflow.goals.RefreshProgress(iterCtx, s2.UserID, destCharID); refreshErr != nil {
			out.errorsTotal++
			clog.WithGroupField(iterCtx, "goals", "handoverProgressError", refreshErr.Error())
		}
	}

	completedBy := domain.AuditField{
		ID:       "system",
		Username: "system",
	}
	expectedMatches := len(sourceCand.Session.AggregateIDs)
	var summaryPtr *domain.SessionSummary
	if expectedMatches > 0 && r.workflow.summaries != nil {
		completedDraft, _ := sourceCand.Session.Complete(s1CompletedAt)
		completedDraft.CompletedBy = &completedBy
		summary, sumErr := r.workflow.summaries.ComputeSessionSummary(iterCtx, completedDraft)
		if sumErr != nil {
			clog.WithGroupFields(iterCtx, "sessionService.endSession", clog.Fields{
				"warning":      "failed to compute session summary while completing handover session",
				"sessionId":    sourceCand.Session.ID,
				"summaryError": sumErr.Error(),
			})
		} else {
			summaryPtr = &summary
		}
	}

	finRes, finErr := r.workflow.store.FinalizeHandoverSource(iterCtx, FinalizeHandoverSourceInput{
		SourceSessionID:        sourceCand.Session.ID,
		TargetSessionID:        s2.ID,
		ExpectedCharacterID:    destCharID,
		CompletedBy:            completedBy,
		CompletedAt:            s1CompletedAt,
		Summary:                summaryPtr,
		ExpectedSummaryMatches: expectedMatches,
	})
	if finErr != nil {
		out.sessionsErrored++
		out.errorsTotal++
		return handoverFailed, out, fmt.Errorf("failed to finalize source session %s on handover: %w", sourceCand.Session.ID, finErr)
	}

	r.unregisterActiveSession(sourceCand.Session.UserID, membership.user.ID, sourceCand.Session.CharacterID, sourceCand.Session.ID)
	sourceDeleted := false
	switch finRes.Outcome {
	case HandoverSourceDeleted:
		out.deletedSessionID = sourceCand.Session.ID
		sourceDeleted = true
	case HandoverSourceMissing:
		out.deletedSessionID = sourceCand.Session.ID
		sourceDeleted = true
	case HandoverSourceCompleted:
		completedSource := finRes.Session
		out.updatedSession = &completedSource
		out.persistSessionMap = true
		if finRes.SummaryNeedsUpdate || summaryPtr == nil {
			out.dirtySessionIDs = append(out.dirtySessionIDs, completedSource.ID)
		}
		if completedSource.ShouldFinalizeComp() {
			out.queueCompSessionID = completedSource.ID
		}
	case HandoverSourceAlreadyComplete:
		out.updatedSession = new(finRes.Session)
		out.persistSessionMap = true
	}

	if !sourceProcessed {
		out.sessionsProcessed = 1
	}

	clog.WithGroupFields(iterCtx, "session.handover", clog.Fields{
		"fromSessionId":   sourceCand.Session.ID,
		"toSessionId":     s2.ID,
		"fromCharacterId": sourceCand.Session.CharacterID,
		"toCharacterId":   destCharID,
		"sourceDeleted":   sourceDeleted,
	})
	return handoverCommitted, out, nil
}

func (r *tickRunner) recoverTargetAggregateIDs(
	ctx context.Context,
	target domain.Session,
	destCharID string,
	existing []string,
) ([]string, []string, error) {
	if r.workflow.aggregates == nil || target.ID == "" {
		return existing, nil, nil
	}
	aggs, err := r.workflow.aggregates.ListBySessionID(ctx, target.ID)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to reconcile handover target aggregates for session %s: %w", target.ID, err)
	}
	recorded := set.FromSlice(target.AggregateIDs)
	merged := set.OrderedFromSlice(existing)
	dirty := set.NewOrdered[string]()
	for _, agg := range aggs {
		if agg.ID == "" || recorded.Contains(agg.ID) || agg.SnapshotLinks[destCharID].SessionID != target.ID {
			continue
		}
		merged.Add(agg.ID)
		for _, sid := range collectAggregateSessionIDs(agg) {
			dirty.Add(sid)
		}
	}
	return merged.ToSlice(), dirty.ToSlice(), nil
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
