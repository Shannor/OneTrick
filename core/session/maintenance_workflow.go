package session

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"oneTrick/core/domain"
	"oneTrick/set"
	"slices"
	"time"

	clog "github.com/Shannor/canonical-logger"
)

type MaintenanceWorkflow interface {
	BackfillSessionSummaries(ctx context.Context, dryRun bool) (BackfillSessionSummariesResult, error)
	CleanupEmptyCompleted(ctx context.Context, dryRun bool) (int, error)
}

type maintenanceWorkflow struct {
	store      MaintenanceStore
	aggregates MaintenanceAggregateStore
	users      MaintenanceUserReader
	manifests  ManifestReader
}

var _ MaintenanceWorkflow = (*maintenanceWorkflow)(nil)

func NewMaintenanceWorkflow(
	store MaintenanceStore,
	aggregates MaintenanceAggregateStore,
	users MaintenanceUserReader,
	manifests ManifestReader,
) MaintenanceWorkflow {
	return &maintenanceWorkflow{
		store:      store,
		aggregates: aggregates,
		users:      users,
		manifests:  manifests,
	}
}

func (w *maintenanceWorkflow) BackfillSessionSummaries(ctx context.Context, dryRun bool) (BackfillSessionSummariesResult, error) {
	res := BackfillSessionSummariesResult{DryRun: dryRun}
	clog.WithGroupField(ctx, "sessionService.backfillSessionSummaries", "dryRun", dryRun)

	if w.aggregates == nil {
		return res, fmt.Errorf("aggregate store is not configured")
	}

	scanStarted := time.Now()
	allAggs, err := w.aggregates.ListAll(ctx)
	if err != nil {
		return res, fmt.Errorf("failed to list aggregates: %w", err)
	}

	aggsByID := make(map[string]domain.Aggregate, len(allAggs))
	multiCharAggIDs := make([]string, 0)
	missingCharIDs := set.NewOrdered[string]()
	affectedSessionIDs := set.NewOrdered[string]()

	for _, agg := range allAggs {
		if agg.ID == "" {
			continue
		}
		aggsByID[agg.ID] = agg
		for _, sid := range agg.SessionIDs {
			if sid != "" {
				affectedSessionIDs.Add(sid)
			}
		}
		for mapCharID, link := range agg.SnapshotLinks {
			if link.SessionID != "" {
				affectedSessionIDs.Add(link.SessionID)
			}
			if len(agg.SnapshotLinks) <= 1 {
				continue
			}
			charID := cmp.Or(mapCharID, link.CharacterID)
			if charID != "" && domain.LinkNeedsParticipantBackfill(link) {
				missingCharIDs.Add(charID)
			}
		}
		if len(agg.SnapshotLinks) > 1 {
			multiCharAggIDs = append(multiCharAggIDs, agg.ID)
		}
	}

	slices.Sort(multiCharAggIDs)
	missingCharSlice := missingCharIDs.ToSlice()
	slices.Sort(missingCharSlice)
	sessionIDs := affectedSessionIDs.ToSlice()
	slices.Sort(sessionIDs)
	res.AggregatesScanned = len(multiCharAggIDs)

	var metaByChar map[string]domain.ParticipantMeta
	if len(missingCharSlice) > 0 && w.users != nil {
		resolved, err := w.users.FindByCharacterIDs(ctx, missingCharSlice)
		if err != nil {
			return res, fmt.Errorf("failed to resolve participant users: %w", err)
		}
		metaByChar = domain.IndexUserCharacterMeta(resolved)
	}

	if len(multiCharAggIDs) > 0 {
		_ = clog.LoopRollup(ctx, "sessionService.backfillAggregateParticipants", multiCharAggIDs, func(iterCtx context.Context, _ int, aggID string) error {
			clog.WithGroupField(iterCtx, "aggregate", "aggregateId", aggID)
			agg := aggsByID[aggID]
			patches := domain.BuildAggregateParticipantPatches(agg, metaByChar)
			if len(patches) == 0 {
				return nil
			}
			if !dryRun {
				if err := w.aggregates.StampSnapshotLinkParticipants(iterCtx, aggID, patches); err != nil {
					res.AggregatesFailed++
					return err
				}
			}
			aggsByID[aggID] = domain.ApplyParticipantPatches(agg, patches)
			res.AggregatesUpdated++
			return nil
		})
	}

	if len(sessionIDs) > 0 {
		_ = clog.LoopRollup(ctx, "sessionService.backfillSessionSummary", sessionIDs, func(iterCtx context.Context, _ int, sessionID string) error {
			clog.WithGroupField(iterCtx, "session", "sessionId", sessionID)
			snapshot, err := w.store.GetWithMeta(iterCtx, sessionID)
			if err != nil {
				if errors.Is(err, ErrNotFound) {
					return nil
				}
				res.SessionsScanned++
				res.SessionsFailed++
				return err
			}
			ses := snapshot.Session
			if ses.Status == domain.SessionStatusPending ||
				(ses.CompletedAt != nil && !ses.CompletedAt.Before(scanStarted.Add(-CompletedGracePeriod))) {
				return nil
			}
			if ses.ID == "" {
				ses.ID = sessionID
			}
			res.SessionsScanned++

			if snapshot.Revision.After(scanStarted) || slices.ContainsFunc(ses.AggregateIDs, func(id string) bool {
				_, present := aggsByID[id]
				return id != "" && !present
			}) {
				res.SessionsFailed++
				return ErrSessionSummaryStale
			}
			sessionAggs := domain.CollectSessionAggregates(ses.AggregateIDs, aggsByID)
			summary, err := computeSummaryFromAggregates(iterCtx, ses, sessionAggs, w.users, w.manifests, summaryResolveOptions{
				preResolvedMeta:     metaByChar,
				skipUserLookup:      true,
				requireWeaponLookup: true,
			})
			if err != nil {
				res.SessionsFailed++
				return err
			}
			if ses.Summary.Equal(&summary) {
				return nil
			}
			if !dryRun {
				if err := w.store.UpdateSummaryIfUnchanged(iterCtx, ses.ID, &summary, snapshot.Revision, time.Now()); err != nil {
					res.SessionsFailed++
					return err
				}
			}
			res.SessionsUpdated++
			return nil
		})
	}

	clog.WithGroupFields(ctx, "sessionService.backfillSessionSummaries", clog.Fields{
		"aggregatesScanned": res.AggregatesScanned,
		"aggregatesUpdated": res.AggregatesUpdated,
		"aggregatesFailed":  res.AggregatesFailed,
		"sessionsScanned":   res.SessionsScanned,
		"sessionsUpdated":   res.SessionsUpdated,
		"sessionsFailed":    res.SessionsFailed,
	})
	return res, nil
}

func (w *maintenanceWorkflow) CleanupEmptyCompleted(ctx context.Context, dryRun bool) (int, error) {
	now := time.Now()
	windowEnd := now.Add(-CompletedGracePeriod)
	windowStart := now.Add(-EmptyCleanupLookback)
	sessions, err := w.store.ListCompletedInWindow(ctx, windowStart, windowEnd)
	if err != nil {
		return 0, fmt.Errorf("failed to fetch completed sessions for cleanup: %w", err)
	}

	deletedCount := 0
	rollupErr := clog.LoopRollup(ctx, "sessionService.cleanupEmptyItem", sessions, func(iterCtx context.Context, _ int, ses domain.Session) error {
		clog.WithGroupField(iterCtx, "session", "sessionId", ses.ID)
		if len(ses.AggregateIDs) == 0 {
			if ses.CompletedAt == nil || ses.CompletedAt.Before(windowStart) || ses.CompletedAt.After(windowEnd) {
				return nil
			}
			if !dryRun {
				if err := w.store.Delete(iterCtx, ses.ID); err != nil {
					return fmt.Errorf("failed to delete empty completed session %s: %w", ses.ID, err)
				}
			}
			deletedCount++
		}
		return nil
	})

	clog.WithGroupFields(ctx, "sessionService.cleanupEmpty", clog.Fields{
		"rowsChecked":  len(sessions),
		"deletedCount": deletedCount,
		"dryRun":       dryRun,
	})
	return deletedCount, rollupErr
}
