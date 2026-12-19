package ticker

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"oneTrick/core/domain"
	"oneTrick/generator"
	"time"

	clog "github.com/Shannor/canonical-logger"
)

const maxHandoverCASAttempts = 4

type handoverTargetStatus int

const (
	handoverTargetCreated handoverTargetStatus = iota
	handoverTargetResumed
	handoverTargetAlreadyActive
	handoverTargetSourceInactive
)

type handoverTargetPrep struct {
	status handoverTargetStatus
	target domain.Session
	source domain.Session
}

type handoverSourceOutcome int

const (
	handoverSourceDeleted handoverSourceOutcome = iota
	handoverSourceCompleted
	handoverSourceAlreadyComplete
	handoverSourceMissing
)

type handoverSourceFinalization struct {
	outcome            handoverSourceOutcome
	session            domain.Session
	summaryNeedsUpdate bool
}

func (r *tickRunner) persistStagedHandover(
	ctx context.Context,
	cand domain.SessionWithMeta,
	staged *domain.StagedHandover,
) (domain.SessionWithMeta, *domain.StagedHandover) {
	current := cand
	for attempt := range maxHandoverCASAttempts {
		if attempt > 0 || current.Revision.IsZero() {
			fresh, err := r.workflow.store.GetWithMeta(ctx, cand.Session.ID)
			if errors.Is(err, domain.ErrSessionNotFound) {
				current.StagedHandover = nil
				return current, nil
			}
			if err != nil {
				clog.WithGroupFields(ctx, "sessionService.stageHandover", clog.Fields{
					"warning":             "failed to reload session before persisting staged handover",
					"sessionId":           cand.Session.ID,
					"stagedHandoverError": err.Error(),
				})
				return current, staged
			}
			current = fresh
		}

		next, changed := resolveStagedHandover(current, staged)
		if !current.Session.IsPending() {
			if changed {
				r.clearStagedHandover(ctx, current.Session.ID)
			}
			current.StagedHandover = nil
			return current, nil
		}
		if !changed {
			current.StagedHandover = next
			return current, next
		}

		err := r.workflow.store.SetStagedHandoverIfUnchanged(ctx, current.Session.ID, next, current.Revision)
		if err == nil {
			current.StagedHandover = next
			current.Revision = time.Time{}
			return current, next
		}
		if errors.Is(err, domain.ErrSessionRevisionConflict) {
			continue
		}
		if errors.Is(err, domain.ErrSessionNotFound) {
			current.StagedHandover = nil
			return current, nil
		}
		clog.WithGroupFields(ctx, "sessionService.stageHandover", clog.Fields{
			"warning":             "failed to persist staged handover metadata on session",
			"sessionId":           current.Session.ID,
			"stagedHandoverError": err.Error(),
		})
		current.StagedHandover = next
		return current, next
	}
	return current, current.StagedHandover
}

func (r *tickRunner) prepareHandoverTarget(
	ctx context.Context,
	sourceSessionID string,
	expectedStagedChar string,
	targetDraft domain.Session,
	initialSnapshot *domain.SessionCheckInResult,
	candidateSwapRank *domain.CompRankSnapshot,
) (handoverTargetPrep, error) {
	for range maxHandoverCASAttempts {
		sourceMeta, err := r.workflow.store.GetWithMeta(ctx, sourceSessionID)
		if errors.Is(err, domain.ErrSessionNotFound) {
			return handoverTargetPrep{status: handoverTargetSourceInactive}, nil
		}
		if err != nil {
			return handoverTargetPrep{}, err
		}
		if !sourceMeta.Session.IsPending() {
			if sourceMeta.StagedHandover != nil {
				r.clearStagedHandover(ctx, sourceSessionID)
			}
			return handoverTargetPrep{
				status: handoverTargetSourceInactive,
				source: sourceMeta.Session,
			}, nil
		}
		if !canPrepareHandoverTarget(&sourceMeta, expectedStagedChar) {
			return handoverTargetPrep{
				status: handoverTargetSourceInactive,
				source: sourceMeta.Session,
			}, nil
		}

		if savedID := sourceMeta.StagedTargetSessionID(); savedID != "" {
			savedTarget, getErr := r.workflow.store.Get(ctx, savedID)
			if getErr != nil && !errors.Is(getErr, domain.ErrSessionNotFound) {
				return handoverTargetPrep{}, getErr
			}
			if getErr == nil && canResumeHandoverTarget(&savedTarget, targetDraft.Key()) {
				return handoverTargetPrep{
					status: handoverTargetResumed,
					target: savedTarget,
					source: sourceMeta.Session,
				}, nil
			}
		}

		var persistedSwapRank *domain.CompRankSnapshot
		if sourceMeta.StagedHandover != nil {
			persistedSwapRank = sourceMeta.StagedHandover.CompRankAtSwap
		}
		swapRank := cmp.Or(persistedSwapRank, candidateSwapRank).Clone()
		draft := applyHandoverCompTracking(targetDraft, sourceMeta.Session, swapRank)
		sourceStaged := buildTargetStagedHandover(sourceMeta.StagedHandover, expectedStagedChar, draft, initialSnapshot, swapRank)
		persisted, created, createErr := r.workflow.store.CreateHandoverSession(
			ctx,
			sourceSessionID,
			sourceMeta.Revision,
			draft,
			initialSnapshot,
			sourceStaged,
		)
		if errors.Is(createErr, domain.ErrSessionRevisionConflict) {
			continue
		}
		if errors.Is(createErr, domain.ErrSessionNotFound) {
			return handoverTargetPrep{status: handoverTargetSourceInactive}, nil
		}
		if createErr != nil {
			return handoverTargetPrep{}, createErr
		}
		if !created {
			if persisted.ID != "" && persisted.ID == sourceMeta.StagedTargetSessionID() {
				return handoverTargetPrep{
					status: handoverTargetResumed,
					target: persisted,
					source: sourceMeta.Session,
				}, nil
			}
			r.clearStagedHandover(ctx, sourceSessionID)
			return handoverTargetPrep{
				status: handoverTargetAlreadyActive,
				target: persisted,
				source: sourceMeta.Session,
			}, nil
		}
		return handoverTargetPrep{
			status: handoverTargetCreated,
			target: persisted,
			source: sourceMeta.Session,
		}, nil
	}
	return handoverTargetPrep{}, fmt.Errorf("exceeded revision retries preparing handover target for session %s", sourceSessionID)
}

func (r *tickRunner) finalizeHandoverSource(
	ctx context.Context,
	sourceSessionID string,
	targetSessionID string,
	destCharID string,
	s1CompletedAt time.Time,
) (handoverSourceFinalization, error) {
	completedBy := domain.AuditField{
		ID:       "system",
		Username: "system",
	}
	for range maxHandoverCASAttempts {
		sourceMeta, err := r.workflow.store.GetWithMeta(ctx, sourceSessionID)
		if errors.Is(err, domain.ErrSessionNotFound) {
			return handoverSourceFinalization{outcome: handoverSourceMissing}, nil
		}
		if err != nil {
			return handoverSourceFinalization{}, err
		}

		live := sourceMeta.Session
		if !live.IsPending() {
			if sourceMeta.StagedHandover != nil {
				r.clearStagedHandover(ctx, sourceSessionID)
			}
			return handoverSourceFinalization{
				outcome: handoverSourceAlreadyComplete,
				session: live,
			}, nil
		}
		if err := validateSourceStagedHandover(sourceSessionID, destCharID, targetSessionID, sourceMeta.StagedHandover); err != nil {
			return handoverSourceFinalization{}, err
		}

		if len(live.AggregateIDs) == 0 {
			delErr := r.workflow.store.DeleteIfUnchanged(ctx, sourceSessionID, sourceMeta.Revision)
			if errors.Is(delErr, domain.ErrSessionRevisionConflict) {
				continue
			}
			if errors.Is(delErr, domain.ErrSessionNotFound) {
				return handoverSourceFinalization{outcome: handoverSourceMissing}, nil
			}
			if delErr != nil {
				return handoverSourceFinalization{}, delErr
			}
			return handoverSourceFinalization{
				outcome: handoverSourceDeleted,
				session: live,
			}, nil
		}

		completedAt := s1CompletedAt
		if completedAt.IsZero() || completedAt.Before(live.StartedAt) {
			completedAt = live.StartedAt
		}
		completed, _ := live.Complete(completedAt)
		completed.CompletedBy = &completedBy

		var (
			compEnd        *domain.CompRankSnapshot
			compPointDelta *int
			endSnap        *domain.CompRankSnapshot
		)
		if sourceMeta.StagedHandover != nil {
			endSnap = sourceMeta.StagedHandover.CompRankAtSwap
		}
		if endSnap != nil && completed.WantsCompFinalization() {
			ct := *completed.CompTracking
			ct.End = endSnap.Clone()
			ct.PointDelta = completed.ComputeCompPointDelta(*endSnap)
			completed.CompTracking = &ct
			compEnd = ct.End
			compPointDelta = ct.PointDelta
		}

		var summaryPtr *domain.SessionSummary
		summaryNeedsUpdate := false
		if r.workflow.summaries != nil {
			summary, sumErr := r.workflow.summaries.ComputeSessionSummary(ctx, completed)
			if sumErr != nil {
				clog.WithGroupFields(ctx, "sessionService.endSession", clog.Fields{
					"warning":      "failed to compute session summary while completing handover session",
					"sessionId":    sourceSessionID,
					"summaryError": sumErr.Error(),
				})
				summaryNeedsUpdate = true
			} else {
				summaryPtr = &summary
				completed.Summary = &summary
			}
		}

		endErr := r.workflow.store.EndSessionIfUnchanged(ctx, sourceSessionID, sourceMeta.Revision, completedBy, completedAt, summaryPtr, compEnd, compPointDelta)
		if errors.Is(endErr, domain.ErrSessionRevisionConflict) {
			continue
		}
		if errors.Is(endErr, domain.ErrSessionNotFound) {
			return handoverSourceFinalization{outcome: handoverSourceMissing}, nil
		}
		if endErr != nil {
			return handoverSourceFinalization{}, endErr
		}
		return handoverSourceFinalization{
			outcome:            handoverSourceCompleted,
			session:            completed,
			summaryNeedsUpdate: summaryNeedsUpdate,
		}, nil
	}
	return handoverSourceFinalization{}, fmt.Errorf("exceeded revision retries finalizing handover source session %s", sourceSessionID)
}

func resolveStagedHandover(meta domain.SessionWithMeta, staged *domain.StagedHandover) (*domain.StagedHandover, bool) {
	if staged == nil || !meta.Session.IsPending() {
		return nil, meta.StagedHandover != nil
	}
	next := *staged.Clone()
	if meta.StagedHandover != nil && meta.StagedHandover.CharacterID == next.CharacterID {
		if next.TargetSessionID == "" {
			next.TargetSessionID = meta.StagedHandover.TargetSessionID
		}
		if next.CompRankAtSwap == nil {
			next.CompRankAtSwap = meta.StagedHandover.CompRankAtSwap.Clone()
		}
	}
	return &next, true
}

func buildHandoverTargetDraft(
	source domain.Session,
	destCharID string,
	startedAt time.Time,
	compRankAtSwap *domain.CompRankSnapshot,
) domain.Session {
	draft := domain.Session{
		UserID:       source.UserID,
		CharacterID:  destCharID,
		Name:         generator.SessionName(),
		Status:       domain.SessionStatusPending,
		StartedAt:    startedAt,
		StartedBy:    cloneAuditField(source.StartedBy),
		AggregateIDs: make([]string, 0),
	}
	return applyHandoverCompTracking(draft, source, compRankAtSwap)
}

func applyHandoverCompTracking(
	draft domain.Session,
	source domain.Session,
	compRankAtSwap *domain.CompRankSnapshot,
) domain.Session {
	if !source.TracksComp() {
		draft.CompTracking = nil
		return draft
	}
	start := compRankAtSwap
	if len(source.AggregateIDs) == 0 {
		start = cmp.Or(compRankAtSwap, source.CompTracking.Start)
	}
	return draft.WithCompTracking(start.Clone())
}

func canPrepareHandoverTarget(source *domain.SessionWithMeta, expectedCharacterID string) bool {
	if source == nil || !source.Session.IsPending() {
		return false
	}
	if source.StagedHandover != nil &&
		expectedCharacterID != "" &&
		source.StagedHandover.CharacterID != "" &&
		source.StagedHandover.CharacterID != expectedCharacterID {
		return false
	}
	return true
}

func canResumeHandoverTarget(target *domain.Session, expectedKey domain.SessionKey) bool {
	return target != nil &&
		target.Key() == expectedKey &&
		(target.IsPending() || len(target.AggregateIDs) > 0)
}

func buildTargetStagedHandover(
	existing *domain.StagedHandover,
	expectedCharacterID string,
	targetDraft domain.Session,
	initialSnapshot *domain.SessionCheckInResult,
	swapRank *domain.CompRankSnapshot,
) domain.StagedHandover {
	var staged domain.StagedHandover
	if existing != nil {
		staged = *existing.Clone()
	}
	staged.CharacterID = cmp.Or(staged.CharacterID, expectedCharacterID, targetDraft.CharacterID)
	if staged.DetectedAt.IsZero() {
		staged.DetectedAt = targetDraft.StartedAt
	}
	if staged.LastSnapshotID == "" && initialSnapshot != nil && initialSnapshot.SnapshotID != "" {
		staged.LastSnapshotID = initialSnapshot.SnapshotID
		staged.LastSnapshotHash = initialSnapshot.SnapshotHash
		staged.LastSnapshotRecordedAt = initialSnapshot.RecordedAt
	}
	if swapRank != nil {
		staged.CompRankAtSwap = swapRank.Clone()
	}
	return staged
}

func validateSourceStagedHandover(
	sourceSessionID string,
	expectedCharacterID string,
	expectedTargetID string,
	staged *domain.StagedHandover,
) error {
	if staged == nil {
		return nil
	}
	if expectedCharacterID != "" && staged.CharacterID != "" && staged.CharacterID != expectedCharacterID {
		return fmt.Errorf("source session %s staged handover character changed concurrently", sourceSessionID)
	}
	if expectedTargetID != "" && staged.TargetSessionID != "" && staged.TargetSessionID != expectedTargetID {
		return fmt.Errorf("source session %s staged handover target changed concurrently", sourceSessionID)
	}
	return nil
}
