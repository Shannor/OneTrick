package ticker

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"oneTrick/core/domain"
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

const (
	defaultTickConcurrency = 8
	tickActivityPageSize   = 5
	autoCompRankTimeout    = 4 * time.Second
)

type Options struct {
	DryRun         bool
	SkipSave       bool
	MaxConcurrency int
}

func (o Options) concurrency() int {
	if o.MaxConcurrency > 0 {
		return o.MaxConcurrency
	}
	return defaultTickConcurrency
}

func isCandidateStale(c domain.SessionWithMeta, now time.Time) bool {
	return !c.Session.IsCompleted() && c.Session.IsStale(c.UpdatedAt, now, cutOffDuration)
}

func isCandidateInactive(c domain.SessionWithMeta, now time.Time) bool {
	return !c.Session.IsCompleted() && c.Session.LastSeenTimestamp == nil && c.Session.IsInactive(now, cutOffDuration)
}

func hasSeenActivity(ses domain.Session, activityID string) bool {
	return ses.LastSeenActivityID != "" && ses.LastSeenActivityID == activityID
}

func activityGraceCutoff(ses domain.Session) time.Time {
	return ses.StartedAt.Add(-activityStartGracePeriod)
}

type tickMembership struct {
	primaryID      int64
	id             string
	membershipType int64
	user           domain.User
	participant    domain.SnapshotLinkParticipant
}

type sessionTickOutcome struct {
	queueCompSessionID  string
	compAutoTriggered   bool
	deletedSessionID    string
	updatedSession      *domain.Session
	extraSessions       []domain.Session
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
	workflow          *TickWorkflow
	opts              Options
	now               time.Time
	resp              Result
	compQueue         *set.OrderedSet[string]
	dirtySessionIDs   *set.OrderedSet[string]
	deletedSessionIDs *set.Set[string]
	sessionsByID      map[string]domain.Session
	activeMu          sync.RWMutex
	activePairs       map[domain.SessionKey]string
	userMu            sync.RWMutex
	userFlight        singleflight.Group
	usersByID         map[string]domain.User
	profileMu         sync.RWMutex
	profileFlight     singleflight.Group
	profilesByUser    map[string]profileLookupResult
	pgcrMu            sync.RWMutex
	pgcrFlight        singleflight.Group
	pgcrCache         map[string]cachedPGCR
	charIDMu          sync.RWMutex
	trackedCharIDs    *set.OrderedSet[string]
	charLocks         [64]sync.Mutex
	handoverLocks     [64]sync.Mutex
	loadoutsThrottled int
	aggregatesRefreshed int
	pgcrCacheHits     atomic.Int64
	summariesUpdated  int
}

func newTickRunner(t *TickWorkflow, opts Options) *tickRunner {
	return &tickRunner{
		workflow:          t,
		opts:              opts,
		now:               time.Now(),
		resp:              Result{DryRun: opts.DryRun},
		compQueue:         set.NewOrdered[string](),
		dirtySessionIDs:   set.NewOrdered[string](),
		deletedSessionIDs: set.New[string](),
		sessionsByID:      make(map[string]domain.Session),
		activePairs:       make(map[domain.SessionKey]string),
		usersByID:         make(map[string]domain.User),
		profilesByUser:    make(map[string]profileLookupResult),
		pgcrCache:         make(map[string]cachedPGCR),
		trackedCharIDs:    set.NewOrdered[string](),
	}
}

func lockStripe(locks *[64]sync.Mutex, key string) *sync.Mutex {
	h := fnv.New32a()
	_, _ = h.Write([]byte(key))
	mu := &locks[h.Sum32()%uint32(len(locks))]
	mu.Lock()
	return mu
}

func (t *TickWorkflow) Run(ctx context.Context, opts Options) (Result, error) {
	tickStart := time.Now()
	runner := newTickRunner(t, opts)

	clog.Group(ctx, "sessionService.runTick").Fields(clog.Fields{
		"dryRun":      opts.DryRun,
		"skipSave":    opts.SkipSave,
		"concurrency": opts.concurrency(),
	})
	err := runner.run(ctx)
	runner.recordSummary(ctx, tickStart)
	return runner.resp, err
}

func (r *tickRunner) recordSummary(ctx context.Context, tickStart time.Time) {
	r.resp.DurationMs = time.Since(tickStart).Milliseconds()
	clog.Group(ctx, "sessionService.runTick").Fields(clog.Fields{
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
		"compAutoTriggeredCount":  r.resp.CompAutoTriggeredCount,
		"compFinalizedCount":      r.resp.CompFinalizedCount,
		"emptySessionsCleaned":    r.resp.EmptySessionsCleaned,
		"errorsTotal":             r.resp.ErrorsTotal,
	})
}

func (r *tickRunner) run(ctx context.Context) error {
	candidates, err := r.workflow.store.GetTickCandidates(ctx, r.now.Add(-completedGracePeriod))
	if err != nil {
		r.resp.ErrorsTotal++
		return fmt.Errorf("failed to get sessions: %w", err)
	}
	r.resp.TotalSessions = len(candidates)
	r.trackCharacterIDs(collectCandidateCharacterIDs(candidates, r.now)...)
	for _, cand := range candidates {
		if cand.Session.ID != "" {
			ses := cand.Session
			ses.AggregateIDs = slices.Clone(ses.AggregateIDs)
			r.sessionsByID[ses.ID] = ses
			if !ses.IsCompleted() && !isCandidateStale(cand, r.now) && !isCandidateInactive(cand, r.now) {
				r.registerActiveSession(ses.UserID, "", ses.CharacterID, ses.ID)
			}
		}
	}

	r.processCandidates(ctx, candidates)
	r.recomputeDirtySummaries(ctx)
	r.finalizeCompSessions(ctx)
	r.cleanupEmptyCompleted(ctx)

	return nil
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
		if out.compAutoTriggered {
			r.resp.CompAutoTriggeredCount++
		}

		if out.deletedSessionID != "" {
			delete(r.sessionsByID, out.deletedSessionID)
			r.deletedSessionIDs.Add(out.deletedSessionID)
		}
		if out.persistSessionMap && out.updatedSession != nil && out.updatedSession.ID != "" {
			r.sessionsByID[out.updatedSession.ID] = *out.updatedSession
		}
		for _, extra := range out.extraSessions {
			if extra.ID != "" {
				r.sessionsByID[extra.ID] = extra
			}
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
	var charLock *sync.Mutex
	if cand.Session.CharacterID != "" {
		charLock = lockStripe(&r.charLocks, cand.Session.CharacterID)
	}
	unlockSourceChar := func() {
		if charLock != nil {
			charLock.Unlock()
			charLock = nil
		}
	}
	defer unlockSourceChar()

	clog.Group(iterCtx, "session").Fields(clog.Fields{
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
			if !out.compAutoTriggered && ses.ShouldFinalizeComp() {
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

	updatedCand, membership, plan, loadoutOut, err := r.prepareSessionAndLoadout(tickCtx, iterCtx, cand, membership)
	out.loadoutsSaved += loadoutOut.loadoutsSaved
	out.loadoutsThrottled += loadoutOut.loadoutsThrottled
	out.loadoutsFailed += loadoutOut.loadoutsFailed
	out.errorsTotal += loadoutOut.errorsTotal
	if err != nil {
		return out, err
	}

	if !r.opts.DryRun && r.workflow.goals != nil {
		defer func() {
			if refreshErr := r.workflow.goals.RefreshProgress(iterCtx, cand.Session.UserID, cand.Session.CharacterID); refreshErr != nil {
				out.errorsTotal++
				clog.Group(iterCtx, "goals").Set("progressError", refreshErr.Error())
			}
		}()
	}

	latestID, histories, lastMatchPeriod, err := r.fetchNewActivities(iterCtx, updatedCand, membership)
	if err != nil {
		out.sessionsErrored++
		out.errorsTotal++
		return out, err
	}
	out.activitiesFound += len(histories)

	linkRes, fatalLinkErr, err := r.linkActivities(iterCtx, updatedCand.Session, membership.participant, histories)
	out.errorsTotal += linkRes.activityErrors
	if err != nil {
		if fatalLinkErr {
			out.sessionsErrored++
			out.errorsTotal++
		}
		return out, err
	}

	sourceProcessed := false
	var postSourceErr error
	if len(linkRes.aggregateIDs) > 0 {
		progressOut, persistErr := r.persistSessionProgress(iterCtx, updatedCand, membership, latestID, linkRes)
		out.updatedSession = progressOut.updatedSession
		out.compAutoTriggered = progressOut.compAutoTriggered
		out.persistSessionMap = progressOut.persistSessionMap
		out.dirtySessionIDs = progressOut.dirtySessionIDs
		out.sessionsProcessed += progressOut.sessionsProcessed
		out.sessionsErrored += progressOut.sessionsErrored
		out.aggregatesAdded += progressOut.aggregatesAdded
		out.aggregatesRefreshed += progressOut.aggregatesRefreshed
		out.errorsTotal += progressOut.errorsTotal
		if persistErr != nil {
			return out, persistErr
		}
		if progressOut.updatedSession != nil {
			updatedCand.Session = *progressOut.updatedSession
		}
		sourceProcessed = true
	}

	if plan.primary != nil && !linkRes.hasUnlinkedPending && !r.opts.DryRun {
		unlockSourceChar()
		handedOver, handoverOut, handoverErr := r.executeHandoverPlan(
			iterCtx,
			updatedCand,
			membership,
			plan,
			lastMatchPeriod,
			sourceProcessed,
		)
		out.loadoutsSaved += handoverOut.loadoutsSaved
		out.loadoutsThrottled += handoverOut.loadoutsThrottled
		out.loadoutsFailed += handoverOut.loadoutsFailed
		out.activitiesFound += handoverOut.activitiesFound
		if handedOver {
			if handoverOut.queueCompSessionID != "" {
				out.queueCompSessionID = handoverOut.queueCompSessionID
			}
			if handoverOut.compAutoTriggered {
				out.compAutoTriggered = true
			}
			if handoverOut.deletedSessionID != "" {
				out.deletedSessionID = handoverOut.deletedSessionID
				out.updatedSession = nil
				out.persistSessionMap = false
			}
			if handoverOut.updatedSession != nil {
				out.updatedSession = handoverOut.updatedSession
				out.persistSessionMap = handoverOut.persistSessionMap
			}
			out.extraSessions = append(out.extraSessions, handoverOut.extraSessions...)
			out.dirtySessionIDs = append(out.dirtySessionIDs, handoverOut.dirtySessionIDs...)
			out.sessionsProcessed += handoverOut.sessionsProcessed
			out.sessionsErrored += handoverOut.sessionsErrored
			out.aggregatesAdded += handoverOut.aggregatesAdded
			out.aggregatesRefreshed += handoverOut.aggregatesRefreshed
			out.errorsTotal += handoverOut.errorsTotal
			return out, handoverErr
		}
	}

	if !sourceProcessed {
		if !linkRes.hasPendingRetry && !updatedCand.Session.IsCompleted() && !r.opts.DryRun && latestID != "" && !hasSeenActivity(updatedCand.Session, latestID) {
			if err := r.workflow.store.SetLastActivity(iterCtx, updatedCand.Session.ID, latestID, time.Now()); err != nil {
				out.errorsTotal++
				postSourceErr = fmt.Errorf("failed to save last activity for session %s: %w", updatedCand.Session.ID, err)
				return out, postSourceErr
			}
		}
		out.sessionsSkipped++
	}
	return out, nil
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
		if err := r.workflow.endOrDeleteSession(ctx, cand.Session); err != nil {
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
		return domain.User{}, domain.ErrUserNotFound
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

		u, err := r.workflow.users.GetUser(clog.NewContext(tickCtx), userID)
		if err != nil {
			return domain.User{}, err
		}

		r.userMu.Lock()
		r.usersByID[userID] = u
		if u.ID != "" {
			r.usersByID[u.ID] = u
		}
		r.userMu.Unlock()
		r.trackCharacterIDs(u.CharacterIDs...)
		return u, nil
	})
	if err != nil {
		return domain.User{}, err
	}
	return val.(domain.User), nil
}

func (r *tickRunner) resolveMembership(tickCtx context.Context, ses domain.Session) (tickMembership, error) {
	if r.workflow.users == nil || r.workflow.activityHistory == nil || r.workflow.performances == nil {
		return tickMembership{}, fmt.Errorf("session tick dependencies not configured")
	}

	u, err := r.getUser(tickCtx, ses.UserID)
	if err != nil {
		return tickMembership{}, fmt.Errorf("failed to fetch user for session %s: %w", ses.ID, err)
	}
	if u.ID != "" && u.ID != ses.UserID && !ses.IsCompleted() {
		r.registerActiveSession(ses.UserID, u.ID, ses.CharacterID, ses.ID)
	}
	pmID, membershipType, err := u.PrimaryMembership()
	if err != nil {
		return tickMembership{}, fmt.Errorf("failed to fetch membership type for session %s: %w", ses.ID, err)
	}
	return tickMembership{
		primaryID:      pmID,
		id:             strconv.FormatInt(pmID, 10),
		membershipType: membershipType,
		user:           u,
		participant:    buildTickParticipant(ses.UserID, ses.CharacterID, u),
	}, nil
}

func (r *tickRunner) fetchNewActivities(ctx context.Context, cand domain.SessionWithMeta, membership tickMembership) (string, []domain.ActivityInfo, time.Time, error) {
	rawActivities, err := r.workflow.activityHistory.GetActivityHistory(ctx, membership.id, membership.membershipType, cand.Session.CharacterID, domain.ActivityQueryAllPvP, tickActivityPageSize, 0)
	if err != nil {
		return "", nil, time.Time{}, fmt.Errorf("failed to get activities for session %s: %w", cand.Session.ID, err)
	}

	activityHistories := filterTickActivities(rawActivities)
	if len(activityHistories) == 0 {
		return "", nil, time.Time{}, nil
	}

	graceCutoff := activityGraceCutoff(cand.Session)
	var lastMatchPeriod time.Time
	for _, activity := range activityHistories {
		if activity.Period.After(graceCutoff) && cand.Session.IncludesActivityAt(activity.Period) && activity.Period.After(lastMatchPeriod) {
			lastMatchPeriod = activity.Period
		}
	}

	latestID := activityHistories[0].InstanceID
	if hasSeenActivity(cand.Session, latestID) {
		return "", nil, lastMatchPeriod, nil
	}

	histories := make([]domain.ActivityInfo, 0, len(activityHistories))
	for _, activity := range activityHistories {
		if activity.Period.After(graceCutoff) && cand.Session.IncludesActivityAt(activity.Period) {
			histories = append(histories, activity)
		}
	}
	// Link the oldest match first so any reader sees windows in play order while a tick is writing.
	slices.Reverse(histories)
	return latestID, histories, lastMatchPeriod, nil
}

type linkActivitiesResult struct {
	firstCompetitive   time.Time
	aggregateIDs       []string
	dirtySessionIDs    []string
	refreshedCount     int
	activityErrors     int
	hasPendingRetry    bool
	hasUnlinkedPending bool
}

type activityLinkOutcome struct {
	aggregateID     string
	dirtySessionIDs []string
	linked          bool
	refreshed       bool
	pendingRetry    bool
}

func (r *tickRunner) linkActivities(iterCtx context.Context, ses domain.Session, participant domain.SnapshotLinkParticipant, histories []domain.ActivityInfo) (linkActivitiesResult, bool, error) {
	if r.workflow.aggregates == nil || r.workflow.activityLinker == nil {
		return linkActivitiesResult{}, true, fmt.Errorf("aggregate service not configured for session %s", ses.ID)
	}

	ids := make([]string, len(histories))
	for i, h := range histories {
		ids[i] = h.InstanceID
	}

	unrecorded, err := r.workflow.aggregates.ListBySessionID(iterCtx, ses.ID)
	if err != nil {
		return linkActivitiesResult{}, true, fmt.Errorf("failed to reconcile aggregates for session %s: %w", ses.ID, err)
	}

	var existingAggs []domain.Aggregate
	if len(ids) > 0 {
		existingAggs, err = r.workflow.aggregates.GetByActivityIDs(iterCtx, ids)
		if err != nil {
			return linkActivitiesResult{}, true, fmt.Errorf("failed to fetch aggregates for session %s: %w", ses.ID, err)
		}
	}

	existingByActivity := make(map[string]domain.Aggregate, len(existingAggs))
	for _, agg := range existingAggs {
		existingByActivity[agg.ActivityID] = agg
	}

	res := linkActivitiesResult{
		aggregateIDs: make([]string, 0, len(histories)),
	}
	dirty := set.NewOrdered[string]()
	tracksComp := ses.TracksComp()
	recorded := set.FromSlice(ses.AggregateIDs)
	recoverable := slices.DeleteFunc(unrecorded, func(agg domain.Aggregate) bool {
		return agg.ID == "" || recorded.Contains(agg.ID) || agg.SnapshotLinks[ses.CharacterID].SessionID != ses.ID ||
			!agg.ActivityDetails.Period.After(activityGraceCutoff(ses)) || !ses.IncludesActivityAt(agg.ActivityDetails.Period)
	})
	var recoveredCompetitive time.Time
	for _, agg := range recoverable {
		recoveredCompetitive = earliestCompetitive(recoveredCompetitive, agg.ActivityDetails)
	}
	if !recoveredCompetitive.IsZero() {
		// Recover the full failed batch independently of Bungie's latest history page.
		for _, agg := range recoverable {
			res.aggregateIDs = append(res.aggregateIDs, agg.ID)
			for _, dirtyID := range collectAggregateSessionIDs(agg) {
				dirty.Add(dirtyID)
			}
		}
		res.firstCompetitive = recoveredCompetitive
	}

	_ = clog.LoopRollup(iterCtx, "aggregateService.processActivity", histories, func(actCtx context.Context, _ int, history domain.ActivityInfo) error {
		existing := existingByActivity[history.InstanceID]
		alreadyLinked := hasSessionLink(existing, ses.CharacterID)
		outcome, err := r.linkSingleActivity(actCtx, ses, participant, history, existing)
		if err != nil {
			res.activityErrors++
			res.hasPendingRetry = true
			if !alreadyLinked {
				res.hasUnlinkedPending = true
			}
			return err
		}
		if outcome.pendingRetry {
			res.hasPendingRetry = true
			if !outcome.linked && !alreadyLinked {
				res.hasUnlinkedPending = true
			}
		}
		if outcome.linked {
			res.aggregateIDs = append(res.aggregateIDs, outcome.aggregateID)
			for _, dirtyID := range outcome.dirtySessionIDs {
				dirty.Add(dirtyID)
			}
			if outcome.refreshed {
				res.refreshedCount++
			} else if !tracksComp {
				res.firstCompetitive = earliestCompetitive(res.firstCompetitive, history)
			}
		}
		return nil
	})
	res.dirtySessionIDs = dirty.ToSlice()

	return res, false, nil
}

func earliestCompetitive(first time.Time, history domain.ActivityInfo) time.Time {
	if !history.Period.IsZero() && (first.IsZero() || history.Period.Before(first)) && history.IsCompetitive() {
		return history.Period
	}
	return first
}

func (r *tickRunner) getPerformances(ctx context.Context, activityID, requiredCharacterID string) (map[string]domain.Performance, error) {
	requiredCharacterID = strings.TrimSpace(requiredCharacterID)
	r.pgcrMu.RLock()
	cached, ok := r.pgcrCache[activityID]
	r.pgcrMu.RUnlock()
	if ok && cached.covers(requiredCharacterID) {
		r.pgcrCacheHits.Add(1)
		return cached.performances, nil
	}

	const maxFlightAttempts = 8
	for range maxFlightAttempts {
		fetchedByCaller := false
		val, err, _ := r.pgcrFlight.Do(activityID, func() (any, error) {
			r.pgcrMu.RLock()
			cached, ok := r.pgcrCache[activityID]
			r.pgcrMu.RUnlock()
			if ok && cached.covers(requiredCharacterID) {
				return cached, nil
			}

			var prevRequested []string
			if ok && cached.requested != nil {
				prevRequested = cached.requested.ToSlice()
			}
			extra := make([]string, 0, 1+len(prevRequested))
			if requiredCharacterID != "" {
				extra = append(extra, requiredCharacterID)
			}
			extra = append(extra, prevRequested...)
			requestIDs := r.snapshotTrackedCharacterIDs(extra...)

			performances, err := r.workflow.performances.GetPerformances(ctx, activityID, requestIDs)
			if err != nil {
				return cachedPGCR{}, err
			}
			fetchedByCaller = true

			merged := mergePGCRMaps(cached.performances, performances)
			entry := cachedPGCR{
				performances: merged,
				requestedAll: len(requestIDs) == 0,
				requested:    set.FromSlice(requestIDs),
			}

			r.pgcrMu.Lock()
			r.pgcrCache[activityID] = entry
			r.pgcrMu.Unlock()
			return entry, nil
		})
		if err != nil {
			return nil, err
		}
		entry := val.(cachedPGCR)
		if entry.covers(requiredCharacterID) {
			if !fetchedByCaller {
				r.pgcrCacheHits.Add(1)
			}
			return entry.performances, nil
		}
	}
	return nil, fmt.Errorf("pgcr cache failed to cover character %s for activity %s", requiredCharacterID, activityID)
}

func (r *tickRunner) linkSingleActivity(actCtx context.Context, ses domain.Session, participant domain.SnapshotLinkParticipant, history domain.ActivityInfo, existing domain.Aggregate) (activityLinkOutcome, error) {
	log := clog.Group(actCtx, "activity").Set("activityId", history.InstanceID)

	refreshing := false
	if hasSessionLink(existing, ses.CharacterID) {
		if !needsPerformanceRefresh(existing, ses.CharacterID, r.now) {
			return activityLinkOutcome{}, nil
		}
		refreshing = true
	}

	performances, err := r.getPerformances(actCtx, history.InstanceID, ses.CharacterID)
	if err != nil {
		return activityLinkOutcome{}, fmt.Errorf("failed to fetch performances for activity %s: %w", history.InstanceID, err)
	}

	performance, ok := performances[ses.CharacterID]
	if !ok {
		log.Warning("missingPerformance", clog.Fields{"userId": ses.UserID})
		return activityLinkOutcome{pendingRetry: true}, nil
	}

	// Bungie occasionally serves PGCRs with entry.Values populated before entry.Extended
	// (weapons/medals) is ready. Persist on first sight so matches are not dropped, then
	// retry on subsequent ticks until extended data arrives or the retry window expires.
	incomplete := isIncompletePerformance(performance)
	if incomplete {
		log.Warning("incompletePgcrExtendedStats", clog.Fields{
			"userId":     ses.UserID,
			"refreshing": refreshing,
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

	if r.workflow.snapshots == nil {
		return activityLinkOutcome{}, fmt.Errorf("snapshot service not configured for activity %s", history.InstanceID)
	}

	snap, link, err := r.workflow.snapshots.FindBestFit(actCtx, ses.UserID, ses.CharacterID, history.Period, performance.Weapons)
	if err != nil {
		return activityLinkOutcome{}, fmt.Errorf("failed to find best-fit snapshot for activity %s: %w", history.InstanceID, err)
	}
	if snap != nil {
		performance = snap.EnrichPerformance(performance)
	}

	link.SessionID = cmp.Or(ses.ID, link.SessionID)
	stampedLink := link.WithParticipant(participant)

	domainAgg, err := r.workflow.activityLinker.UpsertSessionActivity(
		actCtx,
		ses.CharacterID,
		history,
		stampedLink,
		performance,
	)
	if err != nil {
		return activityLinkOutcome{}, fmt.Errorf("failed to add data to aggregate for activity %s: %w", history.InstanceID, err)
	}
	affectedChars := set.NewOrdered[string]()
	if ses.CharacterID != "" {
		affectedChars.Add(ses.CharacterID)
	}
	for charID := range domainAgg.SnapshotLinks {
		if charID != "" {
			affectedChars.Add(charID)
		}
	}
	for _, charID := range domainAgg.CharacterIDs {
		if charID != "" {
			affectedChars.Add(charID)
		}
	}
	for _, charID := range affectedChars.ToSlice() {
		r.workflow.invalidateCharacter(charID)
	}
	if refreshing {
		log.Fields(clog.Fields{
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
		if cand.StagedHandover != nil && cand.StagedHandover.CharacterID != "" {
			charIDs.Add(cand.StagedHandover.CharacterID)
		}
	}
	return charIDs.ToSlice()
}

func buildTickParticipant(sessionUserID, characterID string, u domain.User) domain.SnapshotLinkParticipant {
	p := domain.SnapshotLinkParticipant{
		UserID:      cmp.Or(u.ID, sessionUserID),
		DisplayName: u.DisplayName,
	}
	for _, ch := range u.Characters {
		if ch.ID == characterID {
			p.CharacterClass = ch.Class
			p.EmblemURL = ch.EmblemURL
			break
		}
	}
	return p
}

func (r *tickRunner) persistSessionProgress(iterCtx context.Context, cand domain.SessionWithMeta, membership tickMembership, latestID string, linkRes linkActivitiesResult) (sessionTickOutcome, error) {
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

	shouldAutoTrigger := !linkRes.firstCompetitive.IsZero() && !ses.TracksComp()
	var out sessionTickOutcome
	if r.opts.DryRun {
		out.compAutoTriggered = shouldAutoTrigger
		if shouldAutoTrigger {
			clog.Group(iterCtx, "session").Set("compAutoTriggered", true)
		}
		updatedSes := ses
		updatedSes.AggregateIDs = utils.UnionNonZero(ses.AggregateIDs, newAggIDs)
		out.updatedSession = &updatedSes
		out.sessionsProcessed = 1
		out.aggregatesAdded = len(newAggIDs)
		out.aggregatesRefreshed = linkRes.refreshedCount
		return out, nil
	}

	if shouldAutoTrigger {
		start, err := r.fetchAutoCompStart(iterCtx, ses, membership)
		if err != nil {
			out.errorsTotal++
			return out, fmt.Errorf("retry competitive baseline for session %s: %w", ses.ID, err)
		}
		persisted, enabled, err := r.workflow.store.EnableCompTrackingAuto(iterCtx, ses.ID, start, linkRes.firstCompetitive, r.now.Add(-completedGracePeriod), newAggIDs)
		if err != nil {
			out.sessionsErrored++
			out.errorsTotal++
			return out, fmt.Errorf("failed to save comp tracking and linked matches for session %s: %w", ses.ID, err)
		}
		ses = persisted
		out.compAutoTriggered = enabled
		clog.Group(iterCtx, "session").Set("compAutoTriggered", enabled)
	}

	var postErrs []error
	if !ses.IsCompleted() {
		if !linkRes.hasPendingRetry && latestID != "" {
			if err := r.workflow.store.SetLastActivity(iterCtx, ses.ID, latestID, time.Now()); err != nil {
				out.errorsTotal++
				postErrs = append(postErrs, fmt.Errorf("failed to save last activity for session %s: %w", ses.ID, err))
			}
		} else if len(newAggIDs) > 0 {
			if err := r.workflow.store.TouchLastSeen(iterCtx, ses.ID, time.Now()); err != nil {
				out.errorsTotal++
				postErrs = append(postErrs, fmt.Errorf("failed to update last seen timestamp for session %s: %w", ses.ID, err))
			}
		}
	}

	if !shouldAutoTrigger && len(newAggIDs) > 0 {
		if err := r.workflow.store.AddAggregateIDs(iterCtx, ses.ID, newAggIDs); err != nil {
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
	if len(newAggIDs) > 0 || linkRes.refreshedCount > 0 || shouldAutoTrigger {
		r.workflow.invalidateCharacter(ses.CharacterID)
	}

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

func (r *tickRunner) fetchAutoCompStart(ctx context.Context, ses domain.Session, membership tickMembership) (*domain.CompRankSnapshot, error) {
	if r.workflow.compRanks == nil {
		return nil, errors.New("competitive rank reader not configured")
	}
	return r.fetchCompRank(ctx, ses.CharacterID, membership)
}

func (r *tickRunner) fetchCompRank(ctx context.Context, characterID string, membership tickMembership) (*domain.CompRankSnapshot, error) {
	rankCtx, cancel := context.WithTimeout(ctx, autoCompRankTimeout)
	defer cancel()
	snap, ok, err := r.workflow.compRanks.GetCompetitiveRank(rankCtx, membership.primaryID, membership.membershipType, characterID)
	if err != nil || !ok {
		return nil, err
	}
	return new(snap), nil
}

func (r *tickRunner) recomputeDirtySummaries(ctx context.Context) {
	sessionIDs := r.dirtySessionIDs.ToSlice()
	if len(sessionIDs) == 0 || r.opts.DryRun || r.workflow.summaries == nil {
		return
	}

	_ = clog.LoopRollup(ctx, "sessionService.recomputeSummary", sessionIDs, func(iterCtx context.Context, _ int, sessionID string) error {
		clog.Group(iterCtx, "session").Set("sessionId", sessionID)
		if sessionID == "" || r.deletedSessionIDs.Contains(sessionID) {
			return nil
		}

		ses, ok := r.sessionsByID[sessionID]
		if !ok {
			fetched, err := r.workflow.store.Get(iterCtx, sessionID)
			if err != nil {
				if errors.Is(err, domain.ErrSessionNotFound) {
					return nil
				}
				r.resp.ErrorsTotal++
				return fmt.Errorf("failed to fetch dirty session %s: %w", sessionID, err)
			}
			ses = fetched
		}

		summary, err := r.workflow.summaries.ComputeSessionSummary(iterCtx, ses)
		if err != nil {
			r.resp.ErrorsTotal++
			return fmt.Errorf("failed to compute session summary for session %s: %w", ses.ID, err)
		}
		clog.Group(iterCtx, "sessionService.updateSummary").Set("sessionId", ses.ID)
		if err := r.workflow.maintenance.UpdateSummary(iterCtx, ses.ID, &summary, time.Now()); err != nil {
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
		clog.Group(ctx, "sessionService.finalizeCompBatch").Fields(clog.Fields{
			"sessionCount": len(sessionIDs),
			"dryRun":       true,
		})
		return
	}
	if r.workflow.compFinalizer == nil {
		return
	}

	_ = clog.LoopRollup(ctx, "sessionService.finalizeCompItem", sessionIDs, func(iterCtx context.Context, _ int, sessionID string) error {
		if err := r.workflow.compFinalizer.FinalizeSession(iterCtx, sessionID); err != nil {
			r.resp.ErrorsTotal++
			return err
		}
		r.resp.CompFinalizedCount++
		return nil
	})
}

func (r *tickRunner) cleanupEmptyCompleted(ctx context.Context) {
	if r.workflow.cleaner == nil {
		return
	}
	cleaned, err := r.workflow.cleaner.CleanupEmptyCompleted(ctx, r.opts.DryRun)
	r.resp.EmptySessionsCleaned = cleaned
	if err != nil {
		r.resp.ErrorsTotal++
	}
}

func hasSessionLink(agg domain.Aggregate, characterID string) bool {
	link, ok := agg.SnapshotLinks[characterID]
	return ok && link.SessionID != ""
}

func isIncompletePerformance(perf domain.Performance) bool {
	return perf.Extra == nil && !perf.HasWeaponStats && len(perf.Weapons) == 0
}

func needsPerformanceRefresh(agg domain.Aggregate, characterID string, now time.Time) bool {
	link, ok := agg.SnapshotLinks[characterID]
	if !ok || link.SessionID == "" || link.SnapshotID != "" {
		return false
	}
	if link.ConfidenceSource != domain.ConfidenceSourceSystem {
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

func filterTickActivities(activities []domain.ActivityInfo) []domain.ActivityInfo {
	filtered := make([]domain.ActivityInfo, 0, len(activities))
	for _, a := range activities {
		if a.IsPrivateCrucibleMatch() {
			continue
		}
		filtered = append(filtered, a)
	}
	return filtered
}

func (t *TickWorkflow) endOrDeleteSession(ctx context.Context, ses domain.Session) error {
	if len(ses.AggregateIDs) == 0 {
		return t.maintenance.Delete(ctx, ses.ID)
	}
	return t.endSession(ctx, ses)
}

func (t *TickWorkflow) endSession(ctx context.Context, ses domain.Session) error {
	completedBy := domain.AuditField{
		ID:       "system",
		Username: "system",
	}
	var summaryPtr *domain.SessionSummary
	if t.summaries != nil {
		summary, err := t.summaries.ComputeSessionSummary(ctx, ses)
		if err != nil {
			clog.Group(ctx, "sessionService.endSession").Warning("sessionSummaryFailed", clog.Fields{
				"sessionId": ses.ID,
				"err":       err.Error(),
			})
		} else {
			summaryPtr = &summary
		}
	}
	if err := t.maintenance.EndSession(ctx, ses.ID, completedBy, time.Now(), summaryPtr); err != nil {
		return fmt.Errorf("failed to end session: %w", err)
	}
	return nil
}
