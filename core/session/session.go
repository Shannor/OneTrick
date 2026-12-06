package session

import (
	"context"
	"errors"
	"fmt"
	"oneTrick/core/domain"
	"strconv"
	"strings"
	"sync"
	"time"

	clog "github.com/Shannor/canonical-logger"
)

type Service interface {
	Get(ctx context.Context, sessionID string) (domain.Session, error)
	GetAll(ctx context.Context, filter ListFilter) ([]domain.Session, error)
	Update(ctx context.Context, sessionID string, input UpdateInput) (domain.Session, error)
	Complete(ctx context.Context, sessionID string) (domain.Session, error)
	Delete(ctx context.Context, sessionID string, userID string) error
	GetSessionAggregates(ctx context.Context, sessionID string) (SessionAggregatesResult, error)
	ComputeSessionSummary(ctx context.Context, ses domain.Session) (domain.SessionSummary, error)
	UpdateSessionSummary(ctx context.Context, sessionID string, summary *domain.SessionSummary) error
}

type service struct {
	store                 Store
	aggregates            AggregateStore
	snapshots             SnapshotReader
	users                 UserReader
	compRanks             CompRankReader
	manifests             ManifestReader
	loadoutCheckIn        LoadoutCheckInRecorder
	inFlightFinalizations *sync.Map
	finalCheckInTimeout   time.Duration
	finalCompTimeout      time.Duration
	finalWriteTimeout     time.Duration
	onFinalizeDone        func(ctx context.Context, err error)
}

var _ Service = (*service)(nil)

func NewService(
	store Store,
	aggregates AggregateStore,
	snapshots SnapshotReader,
	users UserReader,
	compRanks CompRankReader,
	manifests ManifestReader,
	loadoutCheckIn LoadoutCheckInRecorder,
) Service {
	return &service{
		store:                 store,
		aggregates:            aggregates,
		snapshots:             snapshots,
		users:                 users,
		compRanks:             compRanks,
		manifests:             manifests,
		loadoutCheckIn:        loadoutCheckIn,
		inFlightFinalizations: &sync.Map{},
	}
}

func (s *service) checkInTimeout() time.Duration {
	if s.finalCheckInTimeout > 0 {
		return s.finalCheckInTimeout
	}
	return finalLoadoutCheckInTimeout
}

func (s *service) compFinalizeTimeout() time.Duration {
	if s.finalCompTimeout > 0 {
		return s.finalCompTimeout
	}
	return finalCompRankTimeout
}

func (s *service) storeWriteTimeout() time.Duration {
	if s.finalWriteTimeout > 0 {
		return s.finalWriteTimeout
	}
	return finalStoreWriteTimeout
}

func (s *service) membershipLookupTimeout(task completeFinalizeTask) time.Duration {
	switch {
	case task.runLoadoutCheckIn && task.runCompFinalize:
		return max(s.checkInTimeout(), s.compFinalizeTimeout())
	case task.runCompFinalize:
		return s.compFinalizeTimeout()
	default:
		return s.checkInTimeout()
	}
}

func (s *service) tryAcquireFinalize(sessionID string) (release func(), acquired bool) {
	if s.inFlightFinalizations == nil {
		return func() {}, true
	}
	if _, loaded := s.inFlightFinalizations.LoadOrStore(sessionID, struct{}{}); loaded {
		return nil, false
	}
	return func() { s.inFlightFinalizations.Delete(sessionID) }, true
}

func (s *service) Get(ctx context.Context, sessionID string) (domain.Session, error) {
	clog.WithGroupField(ctx, "sessionService.get", "sessionId", sessionID)
	ses, err := s.store.Get(ctx, sessionID)
	if err != nil {
		return domain.Session{}, err
	}
	ses.AggregateIDs = ses.NormalizedAggregateIDs()
	return ses, nil
}

func (s *service) GetAll(ctx context.Context, filter ListFilter) ([]domain.Session, error) {
	fields := clog.Fields{
		"count":  filter.Limit,
		"offset": filter.Offset,
	}
	if filter.UserID != "" {
		fields["userId"] = filter.UserID
	}
	if filter.CharacterID != "" {
		fields["characterId"] = filter.CharacterID
	}
	if filter.Status != "" {
		fields["status"] = string(filter.Status)
	}
	clog.WithGroupFields(ctx, "sessionService.getAll", fields)

	limit := defaultSessionListLimit
	if filter.Limit > 0 {
		limit = min(filter.Limit, maxSessionListLimit)
	}
	offset := max(filter.Offset, 0)
	if offset > maxSessionListOffset {
		clog.WithGroupField(ctx, "sessionService.getAll", "returnedCount", 0)
		return []domain.Session{}, nil
	}

	normalized := ListFilter{
		UserID:      filter.UserID,
		CharacterID: filter.CharacterID,
		Status:      filter.Status,
		Limit:       limit,
		Offset:      offset,
	}
	result, err := s.store.List(ctx, normalized)
	if err != nil {
		return nil, err
	}

	for i := range result {
		result[i].AggregateIDs = result[i].NormalizedAggregateIDs()
	}

	clog.WithGroupField(ctx, "sessionService.getAll", "returnedCount", len(result))
	return result, nil
}

func (s *service) Update(ctx context.Context, sessionID string, input UpdateInput) (domain.Session, error) {
	clog.WithGroupField(ctx, "sessionService.update", "sessionId", sessionID)
	if input.Name == "" && input.Description == "" {
		clog.WithGroupField(ctx, "sessionService.update", "warning", "no updates to session")
	} else {
		if err := s.store.UpdateMetadata(ctx, sessionID, input.Name, input.Description); err != nil {
			return domain.Session{}, fmt.Errorf("failed to update session: %w", err)
		}
	}

	ses, err := s.store.Get(ctx, sessionID)
	if err != nil {
		return domain.Session{}, err
	}
	ses.AggregateIDs = ses.NormalizedAggregateIDs()
	return ses, nil
}

type completeFinalizeTask struct {
	sessionID              string
	userID                 string
	characterID            string
	lastSnapshotID         string
	lastSnapshotHash       string
	lastSnapshotRecordedAt time.Time
	runLoadoutCheckIn      bool
	runCompFinalize        bool
	hasCompStart           bool
	compStartPoints        int
}

type loadoutCheckInOutcome struct {
	status     string
	snapshotID string
	err        error
	metaErr    error
}

type compFinalizeOutcome struct {
	status     string
	endPoints  int
	pointDelta *int
	err        error
}

func buildCompleteFinalizeTask(sessionID string, cand domain.SessionWithMeta, runLoadoutCheckIn, runCompFinalize bool) completeFinalizeTask {
	resolvedID := cand.Session.ID
	if resolvedID == "" {
		resolvedID = sessionID
	}
	task := completeFinalizeTask{
		sessionID:              resolvedID,
		userID:                 cand.Session.UserID,
		characterID:            cand.Session.CharacterID,
		lastSnapshotID:         cand.LastSnapshotID,
		lastSnapshotHash:       cand.LastSnapshotHash,
		lastSnapshotRecordedAt: cand.LastSnapshotRecordedAt,
		runLoadoutCheckIn:      runLoadoutCheckIn,
		runCompFinalize:        runCompFinalize,
	}
	if cand.Session.CompTracking != nil && cand.Session.CompTracking.Start != nil {
		task.hasCompStart = true
		task.compStartPoints = cand.Session.CompTracking.Start.Points
	}
	return task
}

func (s *service) Complete(ctx context.Context, sessionID string) (domain.Session, error) {
	clog.WithGroupField(ctx, "sessionService.complete", "sessionId", sessionID)
	cand, err := s.store.GetWithMeta(ctx, sessionID)
	if err != nil {
		return domain.Session{}, fmt.Errorf("failed to get session: %w", err)
	}

	completed, justCompleted := cand.Session.Complete(time.Now())
	if justCompleted {
		if err := s.store.Complete(ctx, sessionID, *completed.CompletedAt); err != nil {
			return domain.Session{}, fmt.Errorf("failed to complete session: %w", err)
		}
	} else {
		clog.WithGroupFields(ctx, "sessionService.complete", clog.Fields{
			"alreadyCompleted": true,
			"warning":          "session already completed",
		})
	}

	needsLoadout := justCompleted && s.loadoutCheckIn != nil && s.users != nil
	wantsCompFinalize := completed.WantsCompFinalization()
	needsCompFinalize := wantsCompFinalize && s.users != nil && s.compRanks != nil
	if wantsCompFinalize && !needsCompFinalize {
		clog.WithGroupFields(ctx, "sessionService.complete", clog.Fields{
			"warning":            "competitive rank services not configured",
			"compFinalizeStatus": "fallback_run_tick",
		})
	}

	if needsLoadout || needsCompFinalize {
		// Detach live Bungie workflows after marking the session complete so End Session returns
		// immediately while UI real-time listeners and RunTick's 15m grace window handle updates/retries.
		task := buildCompleteFinalizeTask(sessionID, cand, needsLoadout, needsCompFinalize)
		release, acquired := s.tryAcquireFinalize(task.sessionID)
		if !acquired {
			clog.WithGroupFields(ctx, "sessionService.complete", clog.Fields{
				"finalizationAsync":        false,
				"finalizationDeduplicated": true,
			})
		} else {
			clog.WithGroupFields(ctx, "sessionService.complete", clog.Fields{
				"finalizationAsync":     true,
				"finalLoadoutScheduled": needsLoadout,
				"compFinalizeScheduled": needsCompFinalize,
			})
			clog.Go(ctx, "complete-session-finalize-bg", func(bgCtx context.Context) error {
				err := func() error {
					defer release()
					return s.runCompleteFinalization(bgCtx, task)
				}()
				if s.onFinalizeDone != nil {
					s.onFinalizeDone(bgCtx, err)
				}
				return err
			})
		}
	} else {
		clog.WithGroupField(ctx, "sessionService.complete", "finalizationAsync", false)
	}

	return completed, nil
}

func (s *service) runCompleteFinalization(ctx context.Context, task completeFinalizeTask) error {
	fields := clog.Fields{
		"sessionId":   task.sessionID,
		"userId":      task.userID,
		"characterId": task.characterID,
	}

	memberCtx, memberCancel := context.WithTimeout(ctx, s.membershipLookupTimeout(task))
	pmID, membershipType, err := resolvePrimaryMembership(memberCtx, s.users, task.userID)
	memberCancel()
	if err != nil {
		fields["warning"] = "failed to resolve primary membership for session finalization"
		if task.runLoadoutCheckIn {
			fields["finalLoadoutStatus"] = "failed"
			fields["loadoutError"] = err.Error()
		}
		if task.runCompFinalize {
			fields["compFinalizeStatus"] = "fallback_run_tick"
			fields["compRankError"] = err.Error()
		}
		clog.WithGroupFields(ctx, "sessionService.completeFinalize", fields)
		return nil
	}

	var (
		loadoutOutcome loadoutCheckInOutcome
		compOutcome    compFinalizeOutcome
	)
	if task.runLoadoutCheckIn && task.runCompFinalize {
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			loadoutOutcome = s.recordFinalLoadoutCheckIn(ctx, task, pmID, membershipType)
		}()
		go func() {
			defer wg.Done()
			compOutcome = s.finalizeCompForTask(ctx, task, pmID, membershipType)
		}()
		wg.Wait()
	} else if task.runLoadoutCheckIn {
		loadoutOutcome = s.recordFinalLoadoutCheckIn(ctx, task, pmID, membershipType)
	} else if task.runCompFinalize {
		compOutcome = s.finalizeCompForTask(ctx, task, pmID, membershipType)
	}

	var warnings []string
	if task.runLoadoutCheckIn {
		fields["finalLoadoutStatus"] = loadoutOutcome.status
		switch loadoutOutcome.status {
		case "saved":
			fields["finalLoadoutSaved"] = true
			fields["snapshotId"] = loadoutOutcome.snapshotID
			if loadoutOutcome.metaErr != nil {
				fields["lastSnapshotError"] = loadoutOutcome.metaErr.Error()
				warnings = append(warnings, "failed to persist final snapshot metadata on session")
			}
		case "throttled":
			fields["finalLoadoutThrottled"] = true
		case "failed":
			fields["loadoutError"] = loadoutOutcome.err.Error()
			warnings = append(warnings, "failed to save final loadout check-in")
		}
	}

	if task.runCompFinalize {
		fields["compFinalizeStatus"] = compOutcome.status
		switch compOutcome.status {
		case "succeeded":
			fields["compEndPoints"] = compOutcome.endPoints
			if compOutcome.pointDelta != nil {
				fields["compPointDelta"] = *compOutcome.pointDelta
			}
		case "fallback_run_tick":
			fields["compRankError"] = compOutcome.err.Error()
			warnings = append(warnings, "failed to finalize competitive rank; will fall back to runTick")
		}
	}

	if len(warnings) > 0 {
		fields["warning"] = strings.Join(warnings, "; ")
	}
	clog.WithGroupFields(ctx, "sessionService.completeFinalize", fields)
	return nil
}

func (s *service) recordFinalLoadoutCheckIn(ctx context.Context, task completeFinalizeTask, pmID, membershipType int64) loadoutCheckInOutcome {
	checkInCtx, cancel := context.WithTimeout(ctx, s.checkInTimeout())
	defer cancel()

	res, err := s.loadoutCheckIn.SaveSessionCheckIn(checkInCtx, task.userID, strconv.FormatInt(pmID, 10), task.characterID, domain.SessionCheckInOptions{
		MembershipType:         membershipType,
		LastSnapshotID:         task.lastSnapshotID,
		LastSnapshotHash:       task.lastSnapshotHash,
		LastSnapshotRecordedAt: task.lastSnapshotRecordedAt,
		HeartbeatInterval:      SnapshotHeartbeatPeriod,
	})
	if err != nil {
		return loadoutCheckInOutcome{
			status: "failed",
			err:    err,
		}
	}
	if !res.HistoryRecorded {
		return loadoutCheckInOutcome{
			status: "throttled",
		}
	}
	writeCtx, writeCancel := context.WithTimeout(ctx, s.storeWriteTimeout())
	metaErr := s.store.SetLastSnapshot(writeCtx, task.sessionID, res.SnapshotID, res.SnapshotHash, res.RecordedAt)
	writeCancel()
	return loadoutCheckInOutcome{
		status:     "saved",
		snapshotID: res.SnapshotID,
		metaErr:    metaErr,
	}
}

func (s *service) finalizeCompForTask(ctx context.Context, task completeFinalizeTask, pmID, membershipType int64) compFinalizeOutcome {
	compCtx, cancel := context.WithTimeout(ctx, s.compFinalizeTimeout())
	defer cancel()

	endSnap, pointDelta, err := fetchAndPersistCompEnd(
		compCtx,
		ctx,
		s.storeWriteTimeout(),
		s.compRanks,
		s.store,
		task.sessionID,
		task.characterID,
		pmID,
		membershipType,
		task.hasCompStart,
		task.compStartPoints,
	)
	if err != nil {
		return compFinalizeOutcome{
			status: "fallback_run_tick",
			err:    err,
		}
	}
	return compFinalizeOutcome{
		status:     "succeeded",
		endPoints:  endSnap.Points,
		pointDelta: pointDelta,
	}
}

func (s *service) Delete(ctx context.Context, sessionID string, userID string) error {
	clog.WithGroupFields(ctx, "sessionService.delete", clog.Fields{
		"sessionId": sessionID,
		"userId":    userID,
	})
	ses, err := s.store.Get(ctx, sessionID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			clog.WithGroupField(ctx, "sessionService.delete", "warning", "session not found for deletion")
			return ErrNotFound
		}
		return fmt.Errorf("failed to get session: %w", err)
	}

	if ses.UserID != userID {
		clog.WithGroupFields(ctx, "sessionService.delete", clog.Fields{
			"sessionUserId": ses.UserID,
			"warning":       "unauthorized attempt to delete session",
		})
		return ErrUnauthorized
	}

	var siblingSessionIDs []string
	if s.aggregates != nil {
		siblingSessionIDs, err = s.aggregates.RemoveSessionLinks(ctx, sessionID)
		if err != nil {
			return fmt.Errorf("failed to clean up session aggregates: %w", err)
		}
	}

	if err := s.store.Delete(ctx, sessionID); err != nil {
		return fmt.Errorf("failed to delete session: %w", err)
	}

	refreshedSiblings := 0
	if len(siblingSessionIDs) > 0 {
		if rollupErr := clog.LoopRollup(ctx, "sessionService.refreshSiblingSummary", siblingSessionIDs, func(iterCtx context.Context, _ int, siblingID string) error {
			clog.WithGroupField(iterCtx, "session", "sessionId", siblingID)
			if siblingID == "" || siblingID == sessionID {
				return nil
			}
			updated, err := s.recomputeSessionSummaryByID(iterCtx, siblingID)
			if err != nil {
				return err
			}
			if updated {
				refreshedSiblings++
			}
			return nil
		}); rollupErr != nil {
			clog.WithGroupFields(ctx, "sessionService.delete", clog.Fields{
				"warning":             "failed to refresh one or more sibling session summaries",
				"siblingRefreshError": rollupErr.Error(),
			})
		}
	}

	clog.WithGroupFields(ctx, "sessionService.delete", clog.Fields{
		"deleted":                  true,
		"siblingSessionsFound":     len(siblingSessionIDs),
		"siblingSessionsRefreshed": refreshedSiblings,
	})
	return nil
}

func (s *service) recomputeSessionSummaryByID(ctx context.Context, sessionID string) (bool, error) {
	ses, err := s.store.Get(ctx, sessionID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return false, nil
		}
		return false, fmt.Errorf("failed to fetch sibling session %s: %w", sessionID, err)
	}
	summary, err := s.ComputeSessionSummary(ctx, ses)
	if err != nil {
		return false, fmt.Errorf("failed to compute summary for sibling session %s: %w", ses.ID, err)
	}
	if err := s.UpdateSessionSummary(ctx, ses.ID, &summary); err != nil {
		return false, fmt.Errorf("failed to update summary for sibling session %s: %w", ses.ID, err)
	}
	return true, nil
}
