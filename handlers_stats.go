package main

import (
	"context"

	httpadapter "oneTrick/adapters/driving/http"
	"oneTrick/api"
	"oneTrick/core/domain"
	"oneTrick/core/stats"
	"oneTrick/validator"

	clog "github.com/Shannor/canonical-logger"
)

const (
	DefaultMinimumGames = 5
	DefaultLoadoutCount = 10
)

func (s Server) GetLoadoutComparison(ctx context.Context, request api.GetLoadoutComparisonRequestObject) (api.GetLoadoutComparisonResponseObject, error) {
	params := httpadapter.ToLoadoutComparisonParams(request)
	clog.WithGroupFields(ctx, "request", clog.Fields{
		"userId": params.UserID, "characterId": params.CharacterID,
		"snapshotCount": len(params.SnapshotIDs), "gameMode": params.GameMode,
	})
	access, ok := validator.FromContext(ctx)
	if !ok {
		return httpadapter.ToAPILoadoutComparisonError(ctx, domain.ErrInvalidCredentials), nil
	}
	owner, err := s.AuthWorkflow.VerifyPrincipal(ctx, access.AccessToken)
	if err != nil {
		return httpadapter.ToAPILoadoutComparisonError(ctx, err), nil
	}
	clog.WithGroupField(ctx, "actor", "userId", owner.ID)

	comparison, err := s.StatsService.GetLoadoutComparison(ctx, owner, params)
	if err != nil {
		return httpadapter.ToAPILoadoutComparisonError(ctx, err), nil
	}
	return httpadapter.ToAPILoadoutComparisonResponse(comparison), nil
}

func (s Server) GetBestPerformingLoadouts(ctx context.Context, request api.GetBestPerformingLoadoutsRequestObject) (api.GetBestPerformingLoadoutsResponseObject, error) {
	characterID := request.Params.CharacterID
	count := DefaultLoadoutCount
	if request.Params.Count != nil {
		count = *request.Params.Count
	}
	minimumGames := DefaultMinimumGames
	if request.Params.MinimumGames != nil {
		minimumGames = *request.Params.MinimumGames
	}
	clog.WithGroupFields(ctx, "request", clog.Fields{
		"characterId":  characterID,
		"count":        count,
		"minimumGames": minimumGames,
	})
	if request.Params.GameMode != nil {
		clog.WithGroupField(ctx, "request", "gameMode", string(*request.Params.GameMode))
	}
	result, performanceStats, counts, err := s.StatsService.GetBestPerformingLoadouts(ctx, characterID, httpadapter.ToStatsGameMode(request.Params.GameMode), count, minimumGames)
	if err != nil {
		return httpadapter.ToAPIBestPerformingLoadoutsError(ctx, err), nil
	}
	return httpadapter.ToAPIBestPerformingLoadoutsResponse(result, performanceStats, counts), nil
}

func (s Server) GetFeaturedLoadouts(ctx context.Context, request api.GetFeaturedLoadoutsRequestObject) (api.GetFeaturedLoadoutsResponseObject, error) {
	count := stats.DefaultFeaturedCount
	if request.Params.Count != nil && *request.Params.Count > 0 {
		count = *request.Params.Count
	}
	clog.WithGroupField(ctx, "request", "count", count)

	featured, err := s.StatsService.GetFeaturedLoadouts(ctx, count, httpadapter.ToStatsGameMode(request.Params.GameMode))
	if err != nil {
		return api.GetFeaturedLoadouts500JSONResponse(api.OneTrickError{
			Message: err.Error(),
			Status:  api.ErrInternalSystemDown,
		}), nil
	}

	return httpadapter.ToAPIFeaturedLoadoutsResponse(featured), nil
}

func (s Server) GetSimilarSnapshots(ctx context.Context, request api.GetSimilarSnapshotsRequestObject) (api.GetSimilarSnapshotsResponseObject, error) {
	params := httpadapter.ToSimilarSnapshotsParams(request)
	clog.WithGroupFields(ctx, "request", clog.Fields{
		"snapshotId":   params.SnapshotID,
		"includeStats": params.IncludeStats,
		"tier":         string(params.Tier),
	})
	if params.GameMode != "" {
		clog.WithGroupField(ctx, "request", "gameMode", params.GameMode)
	}
	if params.SnapshotID == "" {
		return api.GetSimilarSnapshots404JSONResponse{Message: "snapshot not found", Status: api.ErrUnknownError}, nil
	}

	target, items, stats, counts, err := s.StatsService.GetSimilarSnapshots(ctx, params)
	if err != nil {
		return httpadapter.ToAPIGetSimilarSnapshotsError(err), nil
	}
	if target.ID == "" {
		return api.GetSimilarSnapshots404JSONResponse{Message: "snapshot not found", Status: api.ErrUnknownError}, nil
	}

	return httpadapter.ToAPISimilarSnapshotsResponse(target, items, stats, counts), nil
}
