package aggregate

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"maps"
	"oneTrick/core/domain"
	"oneTrick/core/gamemode"
	"oneTrick/set"
	"oneTrick/utils"
	"slices"
	"sync"
	"time"

	clog "github.com/Shannor/canonical-logger"
)

type Service interface {
	GetByActivityID(ctx context.Context, activityID string) (domain.Aggregate, error)
	GetByIDs(ctx context.Context, ids []string) ([]domain.Aggregate, error)
	GetByActivityIDs(ctx context.Context, activityIDs []string) ([]domain.Aggregate, error)
	ListBySnapshotID(ctx context.Context, snapshotID string, gameMode string) ([]domain.Aggregate, error)
	GetAll(ctx context.Context) ([]domain.Aggregate, error)
	UpsertSessionActivity(
		ctx context.Context,
		characterID string,
		history domain.ActivityInfo,
		link domain.SnapshotLink,
		perf domain.Performance,
	) (domain.Aggregate, error)
	RebindSnapshotLinks(ctx context.Context, characterID, sourceSnapshotID, targetSnapshotID string) (int, error)
	RemoveSnapshotLinks(ctx context.Context, snapshotID string) error
	RemoveSession(ctx context.Context, sessionID string) ([]string, error)
	StampSnapshotLinkParticipants(ctx context.Context, aggregateID string, participants map[string]domain.SnapshotLinkParticipant) error
	BackfillAggregateData(ctx context.Context) (BackfillResult, error)
}

type service struct {
	reader        Reader
	writer        ActivityWriter
	links         LinkMutator
	backfill      BackfillStore
	nowFn         func() time.Time
	activityLocks [64]sync.Mutex
}

var _ Service = (*service)(nil)

func NewService(
	reader Reader,
	writer ActivityWriter,
	links LinkMutator,
	backfill BackfillStore,
) Service {
	return &service{
		reader:   reader,
		writer:   writer,
		links:    links,
		backfill: backfill,
		nowFn:    time.Now,
	}
}

func (s *service) lockActivity(activityID string) *sync.Mutex {
	h := fnv.New32a()
	_, _ = h.Write([]byte(activityID))
	mu := &s.activityLocks[h.Sum32()%uint32(len(s.activityLocks))]
	mu.Lock()
	return mu
}

func (s *service) withActivityLock(activityID string, fn func() error) error {
	if activityID != "" {
		mu := s.lockActivity(activityID)
		defer mu.Unlock()
	}
	return fn()
}

func (s *service) GetByActivityID(ctx context.Context, activityID string) (domain.Aggregate, error) {
	clog.WithGroupField(ctx, "aggregateService.getByActivityId", "activityId", activityID)
	agg, found, err := s.reader.GetByActivityID(ctx, activityID)
	if err != nil {
		return domain.Aggregate{}, err
	}
	if !found {
		return domain.Aggregate{}, ErrNotFound
	}
	clog.WithGroupField(ctx, "aggregateService.getByActivityId", "aggregateId", agg.ID)
	return agg, nil
}

func (s *service) GetByIDs(ctx context.Context, ids []string) ([]domain.Aggregate, error) {
	clog.WithGroupField(ctx, "aggregateService.getByIds", "requestedCount", len(ids))
	if len(ids) == 0 {
		clog.WithGroupField(ctx, "aggregateService.getByIds", "returnedCount", 0)
		return []domain.Aggregate{}, nil
	}
	aggs, err := s.reader.ListByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(aggs, func(a, b domain.Aggregate) int {
		return a.CreatedAt.Compare(b.CreatedAt)
	})
	clog.WithGroupField(ctx, "aggregateService.getByIds", "returnedCount", len(aggs))
	return aggs, nil
}

func (s *service) GetByActivityIDs(ctx context.Context, activityIDs []string) ([]domain.Aggregate, error) {
	clog.WithGroupField(ctx, "aggregateService.getByActivityIds", "requestedCount", len(activityIDs))
	if len(activityIDs) == 0 {
		clog.WithGroupField(ctx, "aggregateService.getByActivityIds", "returnedCount", 0)
		return []domain.Aggregate{}, nil
	}
	aggs, err := s.reader.GetByActivityIDs(ctx, activityIDs)
	if err != nil {
		return nil, err
	}
	clog.WithGroupField(ctx, "aggregateService.getByActivityIds", "returnedCount", len(aggs))
	return aggs, nil
}

func (s *service) ListBySnapshotID(ctx context.Context, snapshotID string, gameMode string) ([]domain.Aggregate, error) {
	if snapshotID == "" {
		return nil, fmt.Errorf("snapshotID is required")
	}
	clog.WithGroupField(ctx, "aggregateService.listBySnapshotId", "snapshotId", snapshotID)
	if gameMode != "" && gameMode != gamemode.All {
		clog.WithGroupField(ctx, "aggregateService.listBySnapshotId", "gameMode", gameMode)
	}
	aggs, err := s.reader.ListBySnapshotID(ctx, snapshotID, gameMode)
	if err != nil {
		return nil, err
	}
	clog.WithGroupField(ctx, "aggregateService.listBySnapshotId", "returnedCount", len(aggs))
	return aggs, nil
}

func (s *service) GetAll(ctx context.Context) ([]domain.Aggregate, error) {
	aggs, err := s.reader.ListAll(ctx)
	if err != nil {
		return nil, err
	}
	clog.WithGroupField(ctx, "aggregateService.getAll", "returnedCount", len(aggs))
	return aggs, nil
}

func (s *service) UpsertSessionActivity(
	ctx context.Context,
	characterID string,
	history domain.ActivityInfo,
	link domain.SnapshotLink,
	perf domain.Performance,
) (domain.Aggregate, error) {
	if history.InstanceID != "" {
		mu := s.lockActivity(history.InstanceID)
		defer mu.Unlock()
	}

	sessionIDs := make([]string, 0, 1)
	snapshotIDs := make([]string, 0, 1)
	characterIDs := make([]string, 0, 1)
	if link.SessionID != "" {
		sessionIDs = append(sessionIDs, link.SessionID)
	}
	if link.SnapshotID != "" {
		snapshotIDs = append(snapshotIDs, link.SnapshotID)
	}
	if characterID != "" {
		characterIDs = append(characterIDs, characterID)
	}

	existing, found, err := s.reader.GetByActivityID(ctx, history.InstanceID)
	if err != nil {
		return domain.Aggregate{}, err
	}

	if found {
		backfillMode := ""
		if history.EstimatedGameMode != "" && existing.ActivityDetails.EstimatedGameMode == "" {
			backfillMode = history.EstimatedGameMode
		}

		if err := s.writer.MergeSessionActivity(
			ctx,
			existing.ID,
			characterID,
			link,
			perf,
			sessionIDs,
			snapshotIDs,
			characterIDs,
			backfillMode,
		); err != nil {
			return domain.Aggregate{}, err
		}

		updated := existing
		updated.SnapshotLinks = maps.Clone(existing.SnapshotLinks)
		if updated.SnapshotLinks == nil {
			updated.SnapshotLinks = make(map[string]domain.SnapshotLink, 1)
		}
		updated.SnapshotLinks[characterID] = link

		updated.Performance = maps.Clone(existing.Performance)
		if updated.Performance == nil {
			updated.Performance = make(map[string]domain.Performance, 1)
		}
		updated.Performance[characterID] = perf

		updated.SessionIDs = utils.UnionNonZero(existing.SessionIDs, sessionIDs)
		updated.SnapshotIDs = utils.UnionNonZero(existing.SnapshotIDs, snapshotIDs)
		updated.CharacterIDs = utils.UnionNonZero(existing.CharacterIDs, characterIDs)
		if backfillMode != "" {
			updated.ActivityDetails.EstimatedGameMode = backfillMode
		}

		clog.WithGroupFields(ctx, "aggregateService.upsertSessionActivity", clog.Fields{
			"aggregateId":     updated.ID,
			"activityId":      history.InstanceID,
			"updatedExisting": true,
		})
		return updated, nil
	}

	agg := domain.Aggregate{
		ActivityID:      history.InstanceID,
		ActivityDetails: history,
		SnapshotLinks: map[string]domain.SnapshotLink{
			characterID: link,
		},
		Performance: map[string]domain.Performance{
			characterID: perf,
		},
		SessionIDs:   sessionIDs,
		SnapshotIDs:  snapshotIDs,
		CharacterIDs: characterIDs,
		CreatedAt:    s.nowFn(),
	}

	created, err := s.writer.Create(ctx, agg)
	if err != nil {
		return domain.Aggregate{}, err
	}

	clog.WithGroupFields(ctx, "aggregateService.upsertSessionActivity", clog.Fields{
		"aggregateId":     created.ID,
		"activityId":      history.InstanceID,
		"updatedExisting": false,
	})
	return created, nil
}

func (s *service) RebindSnapshotLinks(ctx context.Context, characterID, sourceSnapshotID, targetSnapshotID string) (int, error) {
	if characterID == "" || sourceSnapshotID == "" || targetSnapshotID == "" || sourceSnapshotID == targetSnapshotID {
		return 0, nil
	}
	aggs, err := s.reader.ListBySnapshotID(ctx, sourceSnapshotID, "")
	if err != nil {
		return 0, err
	}
	updated := 0
	for _, agg := range aggs {
		if !agg.RebindSnapshot(characterID, sourceSnapshotID, targetSnapshotID).Changed {
			continue
		}
		var changed bool
		err := s.withActivityLock(agg.ActivityID, func() error {
			var rebindErr error
			changed, rebindErr = s.links.RebindSnapshotLink(ctx, agg.ID, characterID, sourceSnapshotID, targetSnapshotID)
			return rebindErr
		})
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				continue
			}
			return updated, fmt.Errorf("failed to rebind snapshot link on aggregate %s: %w", agg.ID, err)
		}
		if changed {
			updated++
		}
	}
	clog.WithGroupFields(ctx, "aggregateService.rebindSnapshotLinks", clog.Fields{
		"characterId":       characterID,
		"sourceSnapshotId":  sourceSnapshotID,
		"targetSnapshotId":  targetSnapshotID,
		"updatedAggregates": updated,
	})
	return updated, nil
}

func (s *service) RemoveSnapshotLinks(ctx context.Context, snapshotID string) error {
	if snapshotID == "" {
		return nil
	}
	clog.WithGroupField(ctx, "aggregateService.removeSnapshotLinks", "snapshotId", snapshotID)
	aggs, err := s.reader.ListBySnapshotID(ctx, snapshotID, "")
	if err != nil {
		return fmt.Errorf("failed to query aggregates for snapshot %s: %w", snapshotID, err)
	}

	deletedOrphans := 0
	updatedCount := 0
	for _, agg := range aggs {
		err := s.withActivityLock(agg.ActivityID, func() error {
			plan := agg.RemoveSnapshot(snapshotID)
			if plan.Cleaned.IsOrphaned() {
				if err := s.links.Delete(ctx, agg.ID); err != nil {
					return fmt.Errorf("failed to delete orphaned aggregate %s: %w", agg.ID, err)
				}
				deletedOrphans++
				return nil
			}
			if err := s.links.DetachSnapshot(ctx, agg.ID, snapshotID, plan.ClearSnapshotCharIDs, plan.ClearOriginalSnapshotCharIDs); err != nil {
				if errors.Is(err, ErrNotFound) {
					return nil
				}
				return fmt.Errorf("failed to update aggregate %s: %w", agg.ID, err)
			}
			updatedCount++
			return nil
		})
		if err != nil {
			return err
		}
	}
	clog.WithGroupFields(ctx, "aggregateService.removeSnapshotLinks", clog.Fields{
		"affectedAggregates": len(aggs),
		"deletedOrphans":     deletedOrphans,
		"updatedAggregates":  updatedCount,
	})
	return nil
}

func (s *service) RemoveSession(ctx context.Context, sessionID string) ([]string, error) {
	if sessionID == "" {
		return nil, nil
	}
	clog.WithGroupField(ctx, "aggregateService.removeSession", "sessionId", sessionID)
	aggs, err := s.reader.ListBySessionID(ctx, sessionID)
	if err != nil {
		return nil, fmt.Errorf("failed to query aggregates for session %s: %w", sessionID, err)
	}

	deletedOrphans := 0
	updatedCount := 0
	survivingSiblings := set.NewOrdered[string]()
	for _, agg := range aggs {
		err := s.withActivityLock(agg.ActivityID, func() error {
			plan := agg.DetachSession(sessionID)
			if plan.Cleaned.IsOrphaned() {
				if err := s.links.Delete(ctx, agg.ID); err != nil {
					return fmt.Errorf("failed to delete orphaned aggregate %s: %w", agg.ID, err)
				}
				deletedOrphans++
				return nil
			}
			if err := s.links.DetachSession(ctx, agg.ID, sessionID, plan.ClearSessionCharIDs, plan.RemoveCharIDs); err != nil {
				if errors.Is(err, ErrNotFound) {
					return nil
				}
				return fmt.Errorf("failed to update aggregate %s: %w", agg.ID, err)
			}
			updatedCount++
			for _, siblingID := range plan.SurvivingSessionIDs {
				survivingSiblings.Add(siblingID)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}

	siblings := survivingSiblings.ToSlice()
	clog.WithGroupFields(ctx, "aggregateService.removeSession", clog.Fields{
		"affectedAggregates":       len(aggs),
		"deletedOrphans":           deletedOrphans,
		"updatedAggregates":        updatedCount,
		"survivingSiblingSessions": len(siblings),
	})
	return siblings, nil
}

func (s *service) StampSnapshotLinkParticipants(ctx context.Context, aggregateID string, participants map[string]domain.SnapshotLinkParticipant) error {
	if aggregateID == "" || len(participants) == 0 {
		return nil
	}
	if err := s.links.StampSnapshotLinkParticipants(ctx, aggregateID, participants); err != nil {
		return fmt.Errorf("failed to stamp snapshot link participants on aggregate %s: %w", aggregateID, err)
	}
	clog.WithGroupFields(ctx, "aggregateService.stampSnapshotLinkParticipants", clog.Fields{
		"aggregateId":      aggregateID,
		"participantCount": len(participants),
	})
	return nil
}

func (s *service) BackfillAggregateData(ctx context.Context) (BackfillResult, error) {
	aggs, err := s.reader.ListAll(ctx)
	if err != nil {
		return BackfillResult{}, err
	}
	res := BackfillResult{Total: len(aggs)}
	_ = clog.LoopRollup(ctx, "aggregateService.backfillAggregateItem", aggs, func(iterCtx context.Context, _ int, agg domain.Aggregate) error {
		clog.WithGroupField(iterCtx, "aggregate", "aggregateId", agg.ID)
		if len(agg.SnapshotLinks) == 0 {
			return nil
		}
		sessionIDs, snapshotIDs, characterIDs := agg.MembershipIDsFromLinks()
		if err := s.backfill.BackfillMembershipIDs(iterCtx, agg.ID, sessionIDs, snapshotIDs, characterIDs); err != nil {
			if errors.Is(err, ErrNotFound) {
				clog.WithGroupField(iterCtx, "aggregate", "skippedDeleted", true)
				return nil
			}
			res.Failed++
			return err
		}
		res.Updated++
		return nil
	})
	clog.WithGroupFields(ctx, "aggregateService.backfillAggregateData", clog.Fields{
		"totalAggregates":   res.Total,
		"updatedAggregates": res.Updated,
		"failedAggregates":  res.Failed,
	})
	if res.Failed > 0 {
		clog.WithGroupField(ctx, "aggregateService.backfillAggregateData", "warning", "some aggregates failed to update")
	}
	return res, nil
}
