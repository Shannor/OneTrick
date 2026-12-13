package aggregate

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"maps"
	"oneTrick/core/domain"
	"oneTrick/core/gamemode"
	"oneTrick/utils"
	"sync"
	"time"

	clog "github.com/Shannor/canonical-logger"
)

type Service interface {
	GetByActivityID(ctx context.Context, activityID string) (domain.Aggregate, error)
	GetByActivityIDs(ctx context.Context, activityIDs []string) ([]domain.Aggregate, error)
	ListBySnapshotID(ctx context.Context, snapshotID string, gameMode string) ([]domain.Aggregate, error)
	UpsertSessionActivity(
		ctx context.Context,
		characterID string,
		history domain.ActivityInfo,
		link domain.SnapshotLink,
		perf domain.Performance,
	) (domain.Aggregate, error)
	BackfillAggregateData(ctx context.Context) (BackfillResult, error)
}

type service struct {
	reader        Reader
	writer        ActivityWriter
	backfill      BackfillStore
	activityLocks [64]sync.Mutex
}

var _ Service = (*service)(nil)

func NewService(
	reader Reader,
	writer ActivityWriter,
	backfill BackfillStore,
) Service {
	return &service{
		reader:   reader,
		writer:   writer,
		backfill: backfill,
	}
}

func (s *service) lockActivity(activityID string) *sync.Mutex {
	h := fnv.New32a()
	_, _ = h.Write([]byte(activityID))
	mu := &s.activityLocks[h.Sum32()%uint32(len(s.activityLocks))]
	mu.Lock()
	return mu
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
		if !perf.FireteamContext.Known() {
			previous, _ := existing.PerformanceFor(characterID)
			perf.FireteamContext = previous.FireteamContext
		}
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
		CreatedAt:    time.Now(),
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
