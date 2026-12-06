package session

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"oneTrick/api"
	"oneTrick/core/domain"
	"oneTrick/core/snapshot"
	"oneTrick/core/user"
	"oneTrick/set"
	"oneTrick/utils"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	clog "github.com/Shannor/canonical-logger"
	"golang.org/x/sync/singleflight"
)

const defaultTickConcurrency = 8

type TickOptions struct {
	DryRun         bool
	SkipSave       bool
	MaxConcurrency int
}

func (o TickOptions) concurrency() int {
	if o.MaxConcurrency > 0 {
		return o.MaxConcurrency
	}
	return defaultTickConcurrency
}

func isCandidateStale(c domain.SessionWithMeta, now time.Time) bool {
	return !c.Session.IsCompleted() && c.Session.IsStale(c.UpdatedAt, now, CutOffDuration)
}

func isCandidateInactive(c domain.SessionWithMeta, now time.Time) bool {
	return !c.Session.IsCompleted() && c.Session.LastSeenTimestamp == nil && c.Session.IsInactive(now, CutOffDuration)
}

func hasSeenActivity(ses domain.Session, activityID string) bool {
	return ses.LastSeenActivityID != "" && ses.LastSeenActivityID == activityID
}

func activityGraceCutoff(ses domain.Session) time.Time {
	return ses.StartedAt.Add(-activityStartGracePeriod)
}

type tickParticipant struct {
	userID         string
	displayName    string
	characterClass string
	emblemURL      string
}

type tickMembership struct {
	id             string
	membershipType int64
	participant    tickParticipant
}

type sessionTickOutcome struct {
	queueCompSessionID  string
	deletedSessionID    string
	updatedSession      *domain.Session
	persistSessionMap   bool
	dirtySessionIDs     []string
	sessionsProcessed   int
	sessionsSkipped     int
	staleEnded          int
	staleDeleted        int
	inactiveDeleted     int
	sessionsErrored     int
	loadoutsSaved       int
	loadoutsThrottled   int
	loadoutsFailed      int
	activitiesFound     int
	aggregatesAdded     int
	aggregatesRefreshed int
	errorsTotal         int
}

type tickRunner struct {
	ticker                *ticker
	opts                  TickOptions
	now                   time.Time
	resp                  *api.SessionTickResponse
	compQueue             *set.OrderedSet[string]
	dirtySessionIDs       *set.OrderedSet[string]
	deletedSessionIDs     *set.Set[string]
	sessionsByID          map[string]domain.Session
	userMu                sync.RWMutex
	userFlight            singleflight.Group
	usersByID             map[string]domain.User
	pgcrMu                sync.RWMutex
	pgcrFlight            singleflight.Group
	pgcrCache             map[string]map[string]api.InstancePerformance
	charLocks             [64]sync.Mutex
	candidateCharacterIDs []string
	loadoutsThrottled     int
	aggregatesRefreshed   int
	pgcrCacheHits         atomic.Int64
	summariesUpdated      int
}

func newTickRunner(t *ticker, opts TickOptions) *tickRunner {
	return &tickRunner{
		ticker:            t,
		opts:              opts,
		now:               t.now(),
		resp:              &api.SessionTickResponse{DryRun: opts.DryRun},
		compQueue:         set.NewOrdered[string](),
		dirtySessionIDs:   set.NewOrdered[string](),
		deletedSessionIDs: set.New[string](),
		sessionsByID:      make(map[string]domain.Session),
		usersByID:         make(map[string]domain.User),
		pgcrCache:         make(map[string]map[string]api.InstancePerformance),
	}
}

func lockStripe(locks *[64]sync.Mutex, key string) *sync.Mutex {
	h := fnv.New32a()
	_, _ = h.Write([]byte(key))
	mu := &locks[h.Sum32()%uint32(len(locks))]
	mu.Lock()
	return mu
}

func (t *ticker) RunTick(ctx context.Context, opts TickOptions) (*api.SessionTickResponse, error) {
	tickStart := time.Now()
	runner := newTickRunner(t, opts)

	clog.WithGroupFields(ctx, "sessionService.runTick", clog.Fields{
		"dryRun":      opts.DryRun,
		"skipSave":    opts.SkipSave,
		"concurrency": opts.concurrency(),
	})
	defer runner.recordSummary(ctx, tickStart)

	return runner.run(ctx)
}

func (r *tickRunner) recordSummary(ctx context.Context, tickStart time.Time) {
	r.resp.DurationMs = time.Since(tickStart).Milliseconds()
	clog.WithGroupFields(ctx, "sessionService.runTick", clog.Fields{
		"totalSessions":           r.resp.TotalSessions,
		"sessionsProcessed":       r.resp.SessionsProcessed,
		"sessionsSkipped":         r.resp.SessionsSkipped,
		"sessionsStaleEnded":      r.resp.SessionsStaleEnded,
		"sessionsStaleDeleted":    r.resp.SessionsStaleDeleted,
		"sessionsInactiveDeleted": r.resp.SessionsInactiveDeleted,
		"sessionsErrored":         r.resp.SessionsErrored,
		"loadoutsSaved":           r.resp.LoadoutsSaved,
		"loadoutsThrottled":       r.loadoutsThrottled,
		"loadoutsFailed":          r.resp.LoadoutsFailed,
		"activitiesFoundTotal":    r.resp.ActivitiesFoundTotal,
		"aggregatesAddedTotal":    r.resp.AggregatesAddedTotal,
		"aggregatesRefreshed":     r.aggregatesRefreshed,
		"pgcrCacheHits":           int(r.pgcrCacheHits.Load()),
		"summariesUpdated":        r.summariesUpdated,
		"compFinalizedCount":      r.resp.CompFinalizedCount,
		"emptySessionsCleaned":    r.resp.EmptySessionsCleaned,
		"errorsTotal":             r.resp.ErrorsTotal,
	})
}

func (r *tickRunner) run(ctx context.Context) (*api.SessionTickResponse, error) {
	candidates, err := r.ticker.store.GetTickCandidates(ctx, r.now.Add(-completedGracePeriod))
	if err != nil {
		r.resp.ErrorsTotal++
		return nil, fmt.Errorf("failed to get sessions: %w", err)
	}
	r.resp.TotalSessions = len(candidates)
	r.candidateCharacterIDs = collectCandidateCharacterIDs(candidates, r.now)
	for _, cand := range candidates {
		if cand.Session.ID != "" {
			ses := cand.Session
			ses.AggregateIDs = slices.Clone(ses.AggregateIDs)
			r.sessionsByID[ses.ID] = ses
		}
	}

	r.processCandidates(ctx, candidates)
	r.recomputeDirtySummaries(ctx)
	r.finalizeCompSessions(ctx)
	r.cleanupEmptyCompleted(ctx)

	return r.resp, nil
}

func (r *tickRunner) processCandidates(tickCtx context.Context, candidates []domain.SessionWithMeta) {
	if len(candidates) == 0 {
		return
	}
	outcomes := make([]sessionTickOutcome, len(candidates))

	_ = clog.LoopRollupWithOptions(tickCtx, "sessionService.processSession", candidates, clog.LoopOptions{
		Concurrency: r.opts.concurrency(),
	}, func(iterCtx context.Context, idx int, cand domain.SessionWithMeta) error {
		out, err := r.processSession(tickCtx, iterCtx, cand)
		outcomes[idx] = out
		return err
	})

	r.applyCandidateOutcomes(outcomes)
}

func (r *tickRunner) applyCandidateOutcomes(outcomes []sessionTickOutcome) {
	for _, out := range outcomes {
		r.resp.SessionsProcessed += out.sessionsProcessed
		r.resp.SessionsSkipped += out.sessionsSkipped
		r.resp.SessionsStaleEnded += out.staleEnded
		r.resp.SessionsStaleDeleted += out.staleDeleted
		r.resp.SessionsInactiveDeleted += out.inactiveDeleted
		r.resp.SessionsErrored += out.sessionsErrored
		r.resp.LoadoutsSaved += out.loadoutsSaved
		r.loadoutsThrottled += out.loadoutsThrottled
		r.resp.LoadoutsFailed += out.loadoutsFailed
		r.resp.ActivitiesFoundTotal += out.activitiesFound
		r.resp.AggregatesAddedTotal += out.aggregatesAdded
		r.aggregatesRefreshed += out.aggregatesRefreshed
		r.resp.ErrorsTotal += out.errorsTotal

		if out.deletedSessionID != "" {
			delete(r.sessionsByID, out.deletedSessionID)
			r.deletedSessionIDs.Add(out.deletedSessionID)
		}
		if out.persistSessionMap && out.updatedSession != nil && out.updatedSession.ID != "" {
			r.sessionsByID[out.updatedSession.ID] = *out.updatedSession
		}
		for _, dirtyID := range out.dirtySessionIDs {
			if dirtyID != "" {
				r.dirtySessionIDs.Add(dirtyID)
			}
		}
		if out.queueCompSessionID != "" {
			r.compQueue.Add(out.queueCompSessionID)
		}
	}
}

func (r *tickRunner) processSession(tickCtx, iterCtx context.Context, cand domain.SessionWithMeta) (out sessionTickOutcome, err error) {
	if cand.Session.CharacterID != "" {
		mu := lockStripe(&r.charLocks, cand.Session.CharacterID)
		defer mu.Unlock()
	}

	clog.WithGroupFields(iterCtx, "session", clog.Fields{
		"sessionId":   cand.Session.ID,
		"userId":      cand.Session.UserID,
		"characterId": cand.Session.CharacterID,
	})

	if cand.Session.IsCompleted() {
		defer func() {
			ses := cand.Session
			if out.updatedSession != nil {
				ses = *out.updatedSession
			}
			if ses.ShouldFinalizeComp() {
				out.queueCompSessionID = ses.ID
			}
		}()
	}

	if handled, expOut, expErr := r.expireIfNeeded(iterCtx, cand); handled || expErr != nil {
		return expOut, expErr
	}

	membership, err := r.resolveMembership(tickCtx, cand.Session)
	if err != nil {
		out.sessionsErrored++
		out.errorsTotal++
		return out, err
	}

	updatedCand, loadoutOut, err := r.saveLoadoutIfNeeded(iterCtx, cand, membership)
	out.loadoutsSaved += loadoutOut.loadoutsSaved
	out.loadoutsThrottled += loadoutOut.loadoutsThrottled
	out.loadoutsFailed += loadoutOut.loadoutsFailed
	out.errorsTotal += loadoutOut.errorsTotal
	if err != nil {
		return out, err
	}

	latestID, histories, err := r.fetchNewActivities(iterCtx, updatedCand, membership)
	if err != nil {
		out.sessionsErrored++
		out.errorsTotal++
		return out, err
	}
	if len(histories) == 0 {
		out.sessionsSkipped++
		return out, nil
	}

	out.activitiesFound += len(histories)

	linkRes, fatalLinkErr, err := r.linkActivities(tickCtx, iterCtx, updatedCand.Session, membership.participant, histories)
	out.errorsTotal += linkRes.activityErrors
	if err != nil {
		if fatalLinkErr {
			out.sessionsErrored++
			out.errorsTotal++
		}
		return out, err
	}
	if len(linkRes.aggregateIDs) == 0 {
		if !linkRes.hasPendingRetry && !updatedCand.Session.IsCompleted() && !r.opts.DryRun && latestID != "" && !hasSeenActivity(updatedCand.Session, latestID) {
			if err := r.ticker.store.SetLastActivity(iterCtx, updatedCand.Session.ID, latestID, r.ticker.now()); err != nil {
				out.errorsTotal++
				return out, fmt.Errorf("failed to save last activity for session %s: %w", updatedCand.Session.ID, err)
			}
		}
		out.sessionsSkipped++
		return out, nil
	}

	progressOut, err := r.persistSessionProgress(iterCtx, updatedCand, latestID, linkRes)
	out.updatedSession = progressOut.updatedSession
	out.persistSessionMap = progressOut.persistSessionMap
	out.dirtySessionIDs = progressOut.dirtySessionIDs
	out.sessionsProcessed += progressOut.sessionsProcessed
	out.sessionsErrored += progressOut.sessionsErrored
	out.aggregatesAdded += progressOut.aggregatesAdded
	out.aggregatesRefreshed += progressOut.aggregatesRefreshed
	out.errorsTotal += progressOut.errorsTotal
	return out, err
}

func (r *tickRunner) expireIfNeeded(ctx context.Context, cand domain.SessionWithMeta) (bool, sessionTickOutcome, error) {
	var (
		reason  string
		isStale bool
	)
	switch {
	case isCandidateStale(cand, r.now):
		reason = "stale"
		isStale = true
	case isCandidateInactive(cand, r.now):
		reason = "inactive"
	default:
		return false, sessionTickOutcome{}, nil
	}

	if !r.opts.DryRun {
		if err := r.ticker.endOrDeleteSession(ctx, cand.Session); err != nil {
			return true, sessionTickOutcome{
				sessionsErrored: 1,
				errorsTotal:     1,
			}, fmt.Errorf("failed to process %s session %s: %w", reason, cand.Session.ID, err)
		}
	}

	var out sessionTickOutcome
	if len(cand.Session.AggregateIDs) == 0 {
		if isStale {
			out.staleDeleted = 1
		} else {
			out.inactiveDeleted = 1
		}
		if !r.opts.DryRun && cand.Session.ID != "" {
			out.deletedSessionID = cand.Session.ID
		}
	} else {
		out.staleEnded = 1
		if cand.Session.ShouldFinalizeComp() {
			out.queueCompSessionID = cand.Session.ID
		}
	}
	return true, out, nil
}

func (r *tickRunner) getUser(tickCtx context.Context, userID string) (domain.User, error) {
	if userID == "" {
		return domain.User{}, user.ErrNotFound
	}
	r.userMu.RLock()
	cached, ok := r.usersByID[userID]
	r.userMu.RUnlock()
	if ok {
		return cached, nil
	}

	val, err, _ := r.userFlight.Do(userID, func() (any, error) {
		r.userMu.RLock()
		cached, ok := r.usersByID[userID]
		r.userMu.RUnlock()
		if ok {
			return cached, nil
		}

		u, err := r.ticker.userService.GetUser(clog.NewContext(tickCtx), userID)
		if err != nil {
			return domain.User{}, err
		}

		r.userMu.Lock()
		r.usersByID[userID] = u
		if u.ID != "" {
			r.usersByID[u.ID] = u
		}
		r.userMu.Unlock()
		return u, nil
	})
	if err != nil {
		return domain.User{}, err
	}
	return val.(domain.User), nil
}

func (r *tickRunner) resolveMembership(tickCtx context.Context, ses domain.Session) (tickMembership, error) {
	if r.ticker.userService == nil || r.ticker.activityHistory == nil || r.ticker.performances == nil {
		return tickMembership{}, fmt.Errorf("session tick dependencies not configured")
	}

	u, err := r.getUser(tickCtx, ses.UserID)
	if err != nil {
		return tickMembership{}, fmt.Errorf("failed to fetch user for session %s: %w", ses.ID, err)
	}
	pmID, membershipType, err := u.PrimaryMembership()
	if err != nil {
		return tickMembership{}, fmt.Errorf("failed to fetch membership type for session %s: %w", ses.ID, err)
	}
	return tickMembership{
		id:             strconv.FormatInt(pmID, 10),
		membershipType: membershipType,
		participant:    buildTickParticipant(ses.UserID, ses.CharacterID, u),
	}, nil
}

func (r *tickRunner) saveLoadoutIfNeeded(ctx context.Context, cand domain.SessionWithMeta, membership tickMembership) (domain.SessionWithMeta, sessionTickOutcome, error) {
	if cand.Session.IsCompleted() || r.opts.SkipSave || r.opts.DryRun {
		return cand, sessionTickOutcome{}, nil
	}
	if r.ticker.snapshotService == nil {
		return cand, sessionTickOutcome{
			loadoutsFailed: 1,
			errorsTotal:    1,
		}, fmt.Errorf("snapshot service not configured for session %s", cand.Session.ID)
	}
	res, err := r.ticker.snapshotService.SaveSessionCheckIn(ctx, cand.Session.UserID, membership.id, cand.Session.CharacterID, snapshot.SessionCheckInOptions{
		MembershipType:         membership.membershipType,
		LastSnapshotID:         cand.LastSnapshotID,
		LastSnapshotHash:       cand.LastSnapshotHash,
		LastSnapshotRecordedAt: cand.LastSnapshotRecordedAt,
		HeartbeatInterval:      snapshotHeartbeatPeriod,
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
	if err := r.ticker.store.SetLastSnapshot(ctx, cand.Session.ID, res.SnapshotID, res.SnapshotHash, res.RecordedAt); err != nil {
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

func (r *tickRunner) fetchNewActivities(ctx context.Context, cand domain.SessionWithMeta, membership tickMembership) (string, []api.ActivityHistory, error) {
	rawInfos, err := r.ticker.activityHistory.GetActivityHistory(ctx, membership.id, membership.membershipType, cand.Session.CharacterID, domain.ActivityQueryAllPvP, 5, 0)
	if err != nil {
		return "", nil, fmt.Errorf("failed to get activities for session %s: %w", cand.Session.ID, err)
	}
	rawActivities := toAPIActivityHistories(rawInfos)

	activityHistories := filterTickActivities(rawActivities)
	if len(activityHistories) == 0 {
		return "", nil, nil
	}

	latestID := activityHistories[0].InstanceID
	if hasSeenActivity(cand.Session, latestID) {
		return "", nil, nil
	}

	graceCutoff := activityGraceCutoff(cand.Session)
	histories := make([]api.ActivityHistory, 0, len(activityHistories))
	for _, activity := range activityHistories {
		if activity.Period.After(graceCutoff) {
			histories = append(histories, activity)
		}
	}
	return latestID, histories, nil
}

type linkActivitiesResult struct {
	aggregateIDs    []string
	dirtySessionIDs []string
	refreshedCount  int
	activityErrors  int
	hasPendingRetry bool
}

type activityLinkOutcome struct {
	aggregateID     string
	dirtySessionIDs []string
	linked          bool
	refreshed       bool
	pendingRetry    bool
}

func (r *tickRunner) linkActivities(tickCtx, iterCtx context.Context, ses domain.Session, participant tickParticipant, histories []api.ActivityHistory) (linkActivitiesResult, bool, error) {
	if r.ticker.aggregateService == nil {
		return linkActivitiesResult{}, true, fmt.Errorf("aggregate service not configured for session %s", ses.ID)
	}

	ids := make([]string, len(histories))
	for i, h := range histories {
		ids[i] = h.InstanceID
	}

	domainAggs, err := r.ticker.aggregateService.GetByActivityIDs(iterCtx, ids)
	if err != nil {
		return linkActivitiesResult{}, true, fmt.Errorf("failed to fetch aggregates for session %s: %w", ses.ID, err)
	}
	existingAggs := toAPIAggregates(domainAggs)

	existingByActivity := make(map[string]*api.Aggregate, len(existingAggs))
	for i := range existingAggs {
		existingByActivity[existingAggs[i].ActivityID] = &existingAggs[i]
	}

	res := linkActivitiesResult{
		aggregateIDs: make([]string, 0, len(histories)),
	}
	dirty := set.NewOrdered[string]()
	_ = clog.LoopRollup(iterCtx, "aggregateService.processActivity", histories, func(actCtx context.Context, _ int, history api.ActivityHistory) error {
		outcome, err := r.linkSingleActivity(tickCtx, actCtx, ses, participant, history, existingByActivity[history.InstanceID])
		if err != nil {
			res.activityErrors++
			res.hasPendingRetry = true
			return err
		}
		if outcome.pendingRetry {
			res.hasPendingRetry = true
		}
		if outcome.linked {
			res.aggregateIDs = append(res.aggregateIDs, outcome.aggregateID)
			for _, dirtyID := range outcome.dirtySessionIDs {
				dirty.Add(dirtyID)
			}
			if outcome.refreshed {
				res.refreshedCount++
			}
		}
		return nil
	})
	res.dirtySessionIDs = dirty.ToSlice()

	return res, false, nil
}

func (r *tickRunner) getPerformances(tickCtx context.Context, activityID string) (map[string]api.InstancePerformance, error) {
	r.pgcrMu.RLock()
	cached, ok := r.pgcrCache[activityID]
	r.pgcrMu.RUnlock()
	if ok {
		r.pgcrCacheHits.Add(1)
		return cached, nil
	}
	fetchedByCaller := false
	val, err, _ := r.pgcrFlight.Do(activityID, func() (any, error) {
		r.pgcrMu.RLock()
		cached, ok := r.pgcrCache[activityID]
		r.pgcrMu.RUnlock()
		if ok {
			return cached, nil
		}

		domainPerfs, err := r.ticker.performances.GetPerformances(clog.NewContext(tickCtx), activityID, r.candidateCharacterIDs)
		if err != nil {
			return nil, err
		}
		performances := toAPIInstancePerformances(domainPerfs)
		fetchedByCaller = true

		r.pgcrMu.Lock()
		r.pgcrCache[activityID] = performances
		r.pgcrMu.Unlock()
		return performances, nil
	})
	if err != nil {
		return nil, err
	}
	if !fetchedByCaller {
		r.pgcrCacheHits.Add(1)
	}
	return val.(map[string]api.InstancePerformance), nil
}

func (r *tickRunner) linkSingleActivity(tickCtx, actCtx context.Context, ses domain.Session, participant tickParticipant, history api.ActivityHistory, existing *api.Aggregate) (activityLinkOutcome, error) {
	clog.WithGroupField(actCtx, "activity", "activityId", history.InstanceID)

	refreshing := false
	if hasSessionLink(existing, ses.CharacterID) {
		if !needsPerformanceRefresh(existing, ses.CharacterID, r.now) {
			return activityLinkOutcome{}, nil
		}
		refreshing = true
	}

	performances, err := r.getPerformances(tickCtx, history.InstanceID)
	if err != nil {
		return activityLinkOutcome{}, fmt.Errorf("failed to fetch performances for activity %s: %w", history.InstanceID, err)
	}

	performance, ok := performances[ses.CharacterID]
	if !ok {
		clog.WithGroupFields(actCtx, "activity", clog.Fields{
			"warning":     "missing performance entry for character",
			"warningType": "missing_performance",
			"userId":      ses.UserID,
			"activityId":  history.InstanceID,
		})
		return activityLinkOutcome{pendingRetry: true}, nil
	}

	// Bungie occasionally serves PGCRs with entry.Values populated before entry.Extended
	// (weapons/medals) is ready. Persist on first sight so matches are not dropped, then
	// retry on subsequent ticks until extended data arrives or the retry window expires.
	incomplete := isIncompletePerformance(performance)
	if incomplete {
		clog.WithGroupFields(actCtx, "activity", clog.Fields{
			"warning":     "activity performance missing extended stats, will retry on next tick",
			"warningType": "incomplete_pgcr_extended",
			"userId":      ses.UserID,
			"activityId":  history.InstanceID,
			"refreshing":  refreshing,
		})
		if refreshing {
			return activityLinkOutcome{pendingRetry: true}, nil
		}
	}

	if r.opts.DryRun {
		if refreshing {
			return activityLinkOutcome{aggregateID: existing.ID, linked: true, refreshed: true}, nil
		}
		return activityLinkOutcome{aggregateID: history.InstanceID, linked: true, pendingRetry: incomplete}, nil
	}

	if r.ticker.snapshotService == nil {
		return activityLinkOutcome{}, fmt.Errorf("snapshot service not configured for activity %s", history.InstanceID)
	}

	domainPerf := fromAPIInstancePerformance(performance)
	snap, link, err := r.ticker.snapshotService.FindBestFit(actCtx, ses.UserID, ses.CharacterID, history.Period, domainPerf.Weapons)
	if err != nil {
		return activityLinkOutcome{}, fmt.Errorf("failed to find best-fit snapshot for activity %s: %w", history.InstanceID, err)
	}
	if snap != nil {
		domainPerf = snap.EnrichPerformance(domainPerf)
	}

	stampedLink := stampParticipantMetadata(link, ses.ID, participant)

	domainAgg, err := r.ticker.aggregateService.UpsertSessionActivity(
		actCtx,
		ses.CharacterID,
		fromAPIActivityHistory(history),
		stampedLink,
		domainPerf,
	)
	if err != nil {
		return activityLinkOutcome{}, fmt.Errorf("failed to add data to aggregate for activity %s: %w", history.InstanceID, err)
	}
	if refreshing {
		clog.WithGroupFields(actCtx, "activity", clog.Fields{
			"refreshed":       true,
			"aggregateId":     domainAgg.ID,
			"confidenceLevel": string(stampedLink.ConfidenceLevel),
		})
	}
	return activityLinkOutcome{
		aggregateID:     domainAgg.ID,
		dirtySessionIDs: collectAggregateSessionIDs(domainAgg),
		linked:          true,
		refreshed:       refreshing,
		pendingRetry:    incomplete,
	}, nil
}

func collectAggregateSessionIDs(agg domain.Aggregate) []string {
	ids := set.NewOrdered[string]()
	for _, sid := range agg.SessionIDs {
		if sid != "" {
			ids.Add(sid)
		}
	}
	if len(agg.SnapshotLinks) > 0 {
		extra := make([]string, 0, len(agg.SnapshotLinks))
		for _, link := range agg.SnapshotLinks {
			if link.SessionID != "" {
				extra = append(extra, link.SessionID)
			}
		}
		slices.Sort(extra)
		for _, sid := range extra {
			ids.Add(sid)
		}
	}
	return ids.ToSlice()
}

func collectCandidateCharacterIDs(candidates []domain.SessionWithMeta, now time.Time) []string {
	charIDs := set.NewOrdered[string]()
	for _, cand := range candidates {
		if isCandidateStale(cand, now) || isCandidateInactive(cand, now) {
			continue
		}
		if cand.Session.CharacterID != "" {
			charIDs.Add(cand.Session.CharacterID)
		}
	}
	return charIDs.ToSlice()
}

func buildTickParticipant(sessionUserID, characterID string, u domain.User) tickParticipant {
	p := tickParticipant{
		userID: sessionUserID,
	}
	if u.ID != "" {
		p.userID = u.ID
	}
	p.displayName = u.DisplayName
	for _, ch := range u.Characters {
		if ch.ID == characterID {
			p.characterClass = ch.Class
			p.emblemURL = ch.EmblemURL
			break
		}
	}
	return p
}

func stampParticipantMetadata(link domain.SnapshotLink, sessionID string, p tickParticipant) domain.SnapshotLink {
	if sessionID != "" {
		link.SessionID = sessionID
	}
	if p.userID != "" {
		link.UserID = p.userID
	}
	if p.displayName != "" {
		link.DisplayName = p.displayName
	}
	if p.characterClass != "" {
		link.CharacterClass = p.characterClass
	}
	if p.emblemURL != "" {
		link.EmblemURL = p.emblemURL
	}
	return link
}

func (r *tickRunner) persistSessionProgress(iterCtx context.Context, cand domain.SessionWithMeta, latestID string, linkRes linkActivitiesResult) (sessionTickOutcome, error) {
	ses := cand.Session
	seen := set.FromSlice(ses.AggregateIDs)
	newAggIDs := make([]string, 0, len(linkRes.aggregateIDs))
	for _, id := range linkRes.aggregateIDs {
		if id == "" || seen.Contains(id) {
			continue
		}
		seen.Add(id)
		newAggIDs = append(newAggIDs, id)
	}

	var out sessionTickOutcome
	if r.opts.DryRun {
		updatedSes := ses
		updatedSes.AggregateIDs = utils.UnionNonZero(ses.AggregateIDs, newAggIDs)
		out.updatedSession = &updatedSes
		out.sessionsProcessed = 1
		out.aggregatesAdded = len(newAggIDs)
		out.aggregatesRefreshed = linkRes.refreshedCount
		return out, nil
	}

	var postErrs []error
	if !ses.IsCompleted() {
		if !linkRes.hasPendingRetry {
			if err := r.ticker.store.SetLastActivity(iterCtx, ses.ID, latestID, r.ticker.now()); err != nil {
				out.errorsTotal++
				postErrs = append(postErrs, fmt.Errorf("failed to save last activity for session %s: %w", ses.ID, err))
			}
		} else if len(newAggIDs) > 0 {
			if err := r.ticker.store.TouchLastSeen(iterCtx, ses.ID, r.ticker.now()); err != nil {
				out.errorsTotal++
				postErrs = append(postErrs, fmt.Errorf("failed to update last seen timestamp for session %s: %w", ses.ID, err))
			}
		}
	}

	if len(newAggIDs) > 0 {
		if err := r.ticker.store.AddAggregateIDs(iterCtx, ses.ID, newAggIDs); err != nil {
			dirty := make([]string, 0, len(linkRes.dirtySessionIDs))
			for _, dirtyID := range linkRes.dirtySessionIDs {
				if dirtyID != "" && dirtyID != ses.ID {
					dirty = append(dirty, dirtyID)
				}
			}
			out.dirtySessionIDs = dirty
			out.sessionsErrored++
			out.errorsTotal++
			return out, errors.Join(append(postErrs, fmt.Errorf("failed to add aggregate IDs to session %s: %w", ses.ID, err))...)
		}
	}

	updatedSes := ses
	updatedSes.AggregateIDs = slices.Clone(utils.UnionNonZero(ses.AggregateIDs, newAggIDs))
	out.updatedSession = &updatedSes
	out.persistSessionMap = true

	dirty := make([]string, 0, 1+len(linkRes.dirtySessionIDs))
	if ses.ID != "" {
		dirty = append(dirty, ses.ID)
	}
	for _, dirtyID := range linkRes.dirtySessionIDs {
		if dirtyID != "" {
			dirty = append(dirty, dirtyID)
		}
	}
	out.dirtySessionIDs = dirty
	out.sessionsProcessed = 1
	out.aggregatesAdded = len(newAggIDs)
	out.aggregatesRefreshed = linkRes.refreshedCount
	return out, errors.Join(postErrs...)
}

func (r *tickRunner) recomputeDirtySummaries(ctx context.Context) {
	sessionIDs := r.dirtySessionIDs.ToSlice()
	if len(sessionIDs) == 0 || r.opts.DryRun || r.ticker.summaries == nil {
		return
	}

	_ = clog.LoopRollup(ctx, "sessionService.recomputeSummary", sessionIDs, func(iterCtx context.Context, _ int, sessionID string) error {
		clog.WithGroupField(iterCtx, "session", "sessionId", sessionID)
		if sessionID == "" || r.deletedSessionIDs.Contains(sessionID) {
			return nil
		}

		ses, ok := r.sessionsByID[sessionID]
		if !ok {
			fetched, err := r.ticker.store.Get(iterCtx, sessionID)
			if err != nil {
				if errors.Is(err, domain.ErrSessionNotFound) {
					return nil
				}
				r.resp.ErrorsTotal++
				return fmt.Errorf("failed to fetch dirty session %s: %w", sessionID, err)
			}
			ses = fetched
		}

		summary, err := r.ticker.summaries.ComputeSessionSummary(iterCtx, ses)
		if err != nil {
			r.resp.ErrorsTotal++
			return fmt.Errorf("failed to compute session summary for session %s: %w", ses.ID, err)
		}
		if err := r.ticker.summaries.UpdateSessionSummary(iterCtx, ses.ID, &summary); err != nil {
			r.resp.ErrorsTotal++
			return fmt.Errorf("failed to update session summary for session %s: %w", ses.ID, err)
		}
		r.summariesUpdated++
		return nil
	})
}

func (r *tickRunner) finalizeCompSessions(ctx context.Context) {
	sessionIDs := r.compQueue.ToSlice()
	if len(sessionIDs) == 0 {
		return
	}
	if r.opts.DryRun {
		clog.WithGroupFields(ctx, "sessionService.finalizeCompBatch", clog.Fields{
			"sessionCount": len(sessionIDs),
			"dryRun":       true,
		})
		return
	}
	if r.ticker.compFinalizer == nil {
		return
	}

	_ = clog.LoopRollup(ctx, "sessionService.finalizeCompItem", sessionIDs, func(iterCtx context.Context, _ int, sessionID string) error {
		if err := r.ticker.compFinalizer.FinalizeSession(iterCtx, sessionID); err != nil {
			r.resp.ErrorsTotal++
			return err
		}
		r.resp.CompFinalizedCount++
		return nil
	})
}

func (r *tickRunner) cleanupEmptyCompleted(ctx context.Context) {
	if r.ticker.cleaner == nil {
		return
	}
	cleaned, err := r.ticker.cleaner.CleanupEmptyCompleted(ctx, r.opts.DryRun)
	r.resp.EmptySessionsCleaned = cleaned
	if err != nil {
		r.resp.ErrorsTotal++
	}
}

func hasSessionLink(agg *api.Aggregate, characterID string) bool {
	if agg == nil {
		return false
	}
	link, ok := agg.SnapshotLinks[characterID]
	return ok && link.SessionID != nil
}

func isIncompletePerformance(perf api.InstancePerformance) bool {
	return perf.Extra == nil && len(perf.Weapons) == 0
}

func needsPerformanceRefresh(agg *api.Aggregate, characterID string, now time.Time) bool {
	if agg == nil {
		return false
	}
	link, ok := agg.SnapshotLinks[characterID]
	if !ok || link.SessionID == nil || link.SnapshotID != nil {
		return false
	}
	if link.ConfidenceSource != api.SystemConfidenceSource {
		return false
	}
	refTime := link.CreatedAt
	if refTime.IsZero() {
		refTime = agg.CreatedAt
	}
	if refTime.IsZero() || now.Sub(refTime) >= incompletePerformanceRetryWindow {
		return false
	}
	perf, ok := agg.Performance[characterID]
	return !ok || isIncompletePerformance(perf)
}

func filterTickActivities(activities []api.ActivityHistory) []api.ActivityHistory {
	filtered := make([]api.ActivityHistory, 0, len(activities))
	for _, a := range activities {
		if a.IsPrivate != nil && *a.IsPrivate {
			actLower := strings.ToLower(a.Activity)
			locLower := strings.ToLower(a.Location)
			isTributeOrIB := strings.Contains(actLower, "tribute") ||
				strings.Contains(actLower, "iron banner") ||
				strings.Contains(locLower, "tribute") ||
				strings.Contains(locLower, "iron banner")
			if !isTributeOrIB {
				continue
			}
		}
		filtered = append(filtered, a)
	}
	return filtered
}

func (t *ticker) endOrDeleteSession(ctx context.Context, ses domain.Session) error {
	if len(ses.AggregateIDs) == 0 {
		return t.store.Delete(ctx, ses.ID)
	}
	return t.endSession(ctx, ses)
}

func (t *ticker) endSession(ctx context.Context, ses domain.Session) error {
	completedBy := domain.AuditField{
		ID:       "system",
		Username: "system",
	}
	var summaryPtr *domain.SessionSummary
	if t.summaries != nil {
		summary, err := t.summaries.ComputeSessionSummary(ctx, ses)
		if err != nil {
			clog.WithGroupFields(ctx, "sessionService.endSession", clog.Fields{
				"warning":      "failed to compute session summary while ending session",
				"sessionId":    ses.ID,
				"summaryError": err.Error(),
			})
		} else {
			summaryPtr = &summary
		}
	}
	if err := t.store.EndSession(ctx, ses.ID, completedBy, t.now(), summaryPtr); err != nil {
		return fmt.Errorf("failed to end session: %w", err)
	}
	return nil
}
