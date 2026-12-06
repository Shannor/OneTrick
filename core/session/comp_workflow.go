package session

import (
	"context"
	"fmt"
	"oneTrick/core/domain"
	"oneTrick/utils"
	"time"

	clog "github.com/Shannor/canonical-logger"
)

type CompFinalizationWorkflow interface {
	FinalizeSession(ctx context.Context, sessionID string) error
	FinalizeSessions(ctx context.Context, sessionIDs []string) error
}

type compFinalizationWorkflow struct {
	store     CompFinalizationStore
	users     CompUserReader
	compRanks CompRankReader
}

var _ CompFinalizationWorkflow = (*compFinalizationWorkflow)(nil)

func NewCompFinalizationWorkflow(
	store CompFinalizationStore,
	users CompUserReader,
	compRanks CompRankReader,
) CompFinalizationWorkflow {
	return &compFinalizationWorkflow{
		store:     store,
		users:     users,
		compRanks: compRanks,
	}
}

func (w *compFinalizationWorkflow) FinalizeSessions(ctx context.Context, sessionIDs []string) error {
	uniqueIDs := utils.UniqueTrimmedStrings(sessionIDs)
	if len(uniqueIDs) == 0 {
		return fmt.Errorf("%w: sessionIds cannot be empty", ErrInvalidRequest)
	}
	return clog.LoopRollup(ctx, "sessionService.finalizeCompBatch", uniqueIDs, func(iterCtx context.Context, _ int, sessionID string) error {
		return w.FinalizeSession(iterCtx, sessionID)
	})
}

func (w *compFinalizationWorkflow) FinalizeSession(ctx context.Context, sessionID string) error {
	clog.WithGroupField(ctx, "sessionService.finalizeCompTracking", "sessionId", sessionID)
	ses, err := w.store.Get(ctx, sessionID)
	if err != nil {
		return fmt.Errorf("failed to get session: %w", err)
	}
	return w.finalizeForSession(ctx, ses)
}

func (w *compFinalizationWorkflow) finalizeForSession(ctx context.Context, ses domain.Session) error {
	clog.WithGroupFields(ctx, "sessionService.finalizeCompTracking", clog.Fields{
		"sessionId": ses.ID,
		"userId":    ses.UserID,
	})

	if !ses.WantsCompFinalization() {
		clog.WithGroupField(ctx, "sessionService.finalizeCompTracking", "skipped", true)
		return nil
	}

	if !ses.IsCompleted() {
		return fmt.Errorf("%w: session %s is not completed", ErrSessionNotCompleted, ses.ID)
	}

	if w.users == nil || w.compRanks == nil {
		return fmt.Errorf("competitive rank services not configured")
	}

	pmID, membershipType, err := resolvePrimaryMembership(ctx, w.users, ses.UserID)
	if err != nil {
		return err
	}

	hasStart := ses.CompTracking.Start != nil
	startPoints := 0
	if hasStart {
		startPoints = ses.CompTracking.Start.Points
	}

	endSnap, pointDelta, err := fetchAndPersistCompEnd(
		ctx,
		ctx,
		0,
		w.compRanks,
		w.store,
		ses.ID,
		ses.CharacterID,
		pmID,
		membershipType,
		hasStart,
		startPoints,
	)
	if err != nil {
		return err
	}

	fields := clog.Fields{
		"updated":   true,
		"endPoints": endSnap.Points,
	}
	if pointDelta != nil {
		fields["pointDelta"] = *pointDelta
	}
	clog.WithGroupFields(ctx, "sessionService.finalizeCompTracking", fields)
	return nil
}

type compEndWriter interface {
	UpdateCompTrackingEnd(ctx context.Context, sessionID string, end domain.CompRankSnapshot, pointDelta *int) error
}

func resolvePrimaryMembership(ctx context.Context, users CompUserReader, userID string) (int64, int64, error) {
	u, err := users.GetUser(ctx, userID)
	if err != nil {
		return 0, 0, fmt.Errorf("failed to fetch user %s: %w", userID, err)
	}
	return u.PrimaryMembership()
}

func fetchAndPersistCompEnd(
	fetchCtx context.Context,
	storeCtx context.Context,
	writeTimeout time.Duration,
	compRanks CompRankReader,
	writer compEndWriter,
	sessionID string,
	characterID string,
	pmID int64,
	membershipType int64,
	hasStart bool,
	startPoints int,
) (domain.CompRankSnapshot, *int, error) {
	endSnap, found, err := compRanks.GetCompetitiveRank(fetchCtx, pmID, membershipType, characterID)
	if err != nil {
		return domain.CompRankSnapshot{}, nil, fmt.Errorf("failed to fetch ending competitive rank: %w", err)
	}
	if !found {
		return domain.CompRankSnapshot{}, nil, fmt.Errorf("empty ending competitive rank snapshot")
	}

	var pointDelta *int
	if hasStart {
		delta := endSnap.Points - startPoints
		pointDelta = &delta
	}

	if writeTimeout > 0 {
		var cancel context.CancelFunc
		storeCtx, cancel = context.WithTimeout(storeCtx, writeTimeout)
		defer cancel()
	}

	if err := writer.UpdateCompTrackingEnd(storeCtx, sessionID, endSnap, pointDelta); err != nil {
		return domain.CompRankSnapshot{}, nil, fmt.Errorf("failed to persist competitive rank end: %w", err)
	}

	return endSnap, pointDelta, nil
}
