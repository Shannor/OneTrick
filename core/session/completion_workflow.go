package session

import (
	"context"
	"fmt"
	"oneTrick/core/domain"
	"strconv"
	"strings"
	"sync"
	"time"

	clog "github.com/Shannor/canonical-logger"
)

type CompletionWorkflow interface {
	Complete(ctx context.Context, sessionID string) (domain.Session, error)
}

type completionWorkflow struct {
	store                 CompletionStore
	users                 CompUserReader
	compRanks             CompRankReader
	loadoutCheckIn        LoadoutCheckInRecorder
	inFlightFinalizations *sync.Map
	finalCheckInTimeout   time.Duration
	finalCompTimeout      time.Duration
	finalWriteTimeout     time.Duration
	onFinalizeDone        func(ctx context.Context, err error)
}

var _ CompletionWorkflow = (*completionWorkflow)(nil)

func NewCompletionWorkflow(
	store CompletionStore,
	users CompUserReader,
	compRanks CompRankReader,
	loadoutCheckIn LoadoutCheckInRecorder,
) CompletionWorkflow {
	return &completionWorkflow{
		store:                 store,
		users:                 users,
		compRanks:             compRanks,
		loadoutCheckIn:        loadoutCheckIn,
		inFlightFinalizations: &sync.Map{},
	}
}

func (w *completionWorkflow) checkInTimeout() time.Duration {
	if w.finalCheckInTimeout > 0 {
		return w.finalCheckInTimeout
	}
	return finalLoadoutCheckInTimeout
}

func (w *completionWorkflow) compFinalizeTimeout() time.Duration {
	if w.finalCompTimeout > 0 {
		return w.finalCompTimeout
	}
	return finalCompRankTimeout
}

func (w *completionWorkflow) storeWriteTimeout() time.Duration {
	if w.finalWriteTimeout > 0 {
		return w.finalWriteTimeout
	}
	return finalStoreWriteTimeout
}

func (w *completionWorkflow) membershipLookupTimeout(task completeFinalizeTask) time.Duration {
	switch {
	case task.runLoadoutCheckIn && task.runCompFinalize:
		return max(w.checkInTimeout(), w.compFinalizeTimeout())
	case task.runCompFinalize:
		return w.compFinalizeTimeout()
	default:
		return w.checkInTimeout()
	}
}

func (w *completionWorkflow) tryAcquireFinalize(sessionID string) (release func(), acquired bool) {
	if w.inFlightFinalizations == nil {
		return func() {}, true
	}
	if _, loaded := w.inFlightFinalizations.LoadOrStore(sessionID, struct{}{}); loaded {
		return nil, false
	}
	return func() { w.inFlightFinalizations.Delete(sessionID) }, true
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

func (w *completionWorkflow) Complete(ctx context.Context, sessionID string) (domain.Session, error) {
	clog.WithGroupField(ctx, "sessionService.complete", "sessionId", sessionID)
	cand, err := w.store.GetWithMeta(ctx, sessionID)
	if err != nil {
		return domain.Session{}, fmt.Errorf("failed to get session: %w", err)
	}

	completed, justCompleted := cand.Session.Complete(time.Now())
	if justCompleted {
		if err := w.store.Complete(ctx, sessionID, *completed.CompletedAt); err != nil {
			return domain.Session{}, fmt.Errorf("failed to complete session: %w", err)
		}
	} else {
		clog.WithGroupFields(ctx, "sessionService.complete", clog.Fields{
			"alreadyCompleted": true,
			"warning":          "session already completed",
		})
	}

	needsLoadout := justCompleted && w.loadoutCheckIn != nil && w.users != nil
	wantsCompFinalize := completed.WantsCompFinalization()
	needsCompFinalize := wantsCompFinalize && w.users != nil && w.compRanks != nil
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
		release, acquired := w.tryAcquireFinalize(task.sessionID)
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
					return w.runCompleteFinalization(bgCtx, task)
				}()
				if w.onFinalizeDone != nil {
					w.onFinalizeDone(bgCtx, err)
				}
				return err
			})
		}
	} else {
		clog.WithGroupField(ctx, "sessionService.complete", "finalizationAsync", false)
	}

	return completed, nil
}

func (w *completionWorkflow) runCompleteFinalization(ctx context.Context, task completeFinalizeTask) error {
	fields := clog.Fields{
		"sessionId":   task.sessionID,
		"userId":      task.userID,
		"characterId": task.characterID,
	}

	memberCtx, memberCancel := context.WithTimeout(ctx, w.membershipLookupTimeout(task))
	pmID, membershipType, err := resolvePrimaryMembership(memberCtx, w.users, task.userID)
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
			loadoutOutcome = w.recordFinalLoadoutCheckIn(ctx, task, pmID, membershipType)
		}()
		go func() {
			defer wg.Done()
			compOutcome = w.finalizeCompForTask(ctx, task, pmID, membershipType)
		}()
		wg.Wait()
	} else if task.runLoadoutCheckIn {
		loadoutOutcome = w.recordFinalLoadoutCheckIn(ctx, task, pmID, membershipType)
	} else if task.runCompFinalize {
		compOutcome = w.finalizeCompForTask(ctx, task, pmID, membershipType)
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

func (w *completionWorkflow) recordFinalLoadoutCheckIn(ctx context.Context, task completeFinalizeTask, pmID, membershipType int64) loadoutCheckInOutcome {
	checkInCtx, cancel := context.WithTimeout(ctx, w.checkInTimeout())
	defer cancel()

	res, err := w.loadoutCheckIn.SaveSessionCheckIn(checkInCtx, task.userID, strconv.FormatInt(pmID, 10), task.characterID, domain.SessionCheckInOptions{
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
	writeCtx, writeCancel := context.WithTimeout(ctx, w.storeWriteTimeout())
	metaErr := w.store.SetLastSnapshot(writeCtx, task.sessionID, res.SnapshotID, res.SnapshotHash, res.RecordedAt)
	writeCancel()
	return loadoutCheckInOutcome{
		status:     "saved",
		snapshotID: res.SnapshotID,
		metaErr:    metaErr,
	}
}

func (w *completionWorkflow) finalizeCompForTask(ctx context.Context, task completeFinalizeTask, pmID, membershipType int64) compFinalizeOutcome {
	compCtx, cancel := context.WithTimeout(ctx, w.compFinalizeTimeout())
	defer cancel()

	endSnap, pointDelta, err := fetchAndPersistCompEnd(
		compCtx,
		ctx,
		w.storeWriteTimeout(),
		w.compRanks,
		w.store,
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
