package session

import (
	"context"
	"errors"
	"fmt"
	"oneTrick/core/domain"
	"strings"

	clog "github.com/Shannor/canonical-logger"
)

type Service interface {
	Get(ctx context.Context, sessionID string) (domain.Session, error)
	GetAll(ctx context.Context, filter ListFilter) ([]domain.Session, error)
	Update(ctx context.Context, sessionID string, input UpdateInput) (domain.Session, error)
	Delete(ctx context.Context, sessionID string, userID string) error
	GetSessionDetail(ctx context.Context, sessionID string) (SessionDetailResult, error)
	GetSessionAggregates(ctx context.Context, sessionID string) (SessionAggregatesResult, error)
	ComputeSessionSummary(ctx context.Context, ses domain.Session) (domain.SessionSummary, error)
	UpdateSessionSummary(ctx context.Context, sessionID string, summary *domain.SessionSummary) error
}

type service struct {
	store      Store
	aggregates AggregateStore
	snapshots  SnapshotReader
	users      UserReader
	manifests  ManifestReader
}

var _ Service = (*service)(nil)

func NewService(
	store Store,
	aggregates AggregateStore,
	snapshots SnapshotReader,
	users UserReader,
	manifests ManifestReader,
) Service {
	return &service{
		store:      store,
		aggregates: aggregates,
		snapshots:  snapshots,
		users:      users,
		manifests:  manifests,
	}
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
	if input.Name == "" && !input.HasDescription {
		clog.WithGroupField(ctx, "sessionService.update", "warning", "no updates to session")
	} else {
		if err := s.store.UpdateMetadata(ctx, sessionID, input); err != nil {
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

func (s *service) Delete(ctx context.Context, sessionID string, userID string) error {
	clog.WithGroupFields(ctx, "sessionService.delete", clog.Fields{
		"sessionId": sessionID,
		"userId":    userID,
	})
	if strings.TrimSpace(userID) == "" {
		clog.WithGroupField(ctx, "sessionService.delete", "warning", "missing userId for session deletion")
		return ErrUnauthorized
	}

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
