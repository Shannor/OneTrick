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
	clog.Group(ctx, "request").Fields(clog.Fields{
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
	clog.Group(ctx, "actor").Set("userId", owner.ID)

	comparison, err := s.StatsService.GetLoadoutComparison(ctx, owner, params)
	if err != nil {
		return httpadapter.ToAPILoadoutComparisonError(ctx, err), nil
	}
	return httpadapter.ToAPILoadoutComparisonResponse(comparison), nil
}

func (s Server) GetMergedLoadouts(ctx context.Context, request api.GetMergedLoadoutsRequestObject) (api.GetMergedLoadoutsResponseObject, error) {
	params := httpadapter.ToMergedLoadoutsParams(request)
	clog.Group(ctx, "request").Fields(clog.Fields{
		"userId":      params.UserID,
		"characterId": params.CharacterID,
	})
	access, ok := validator.FromContext(ctx)
	if !ok {
		return httpadapter.ToAPIMergedLoadoutsError(ctx, domain.ErrInvalidCredentials), nil
	}
	owner, err := s.AuthWorkflow.VerifyPrincipal(ctx, access.AccessToken)
	if err != nil {
		return httpadapter.ToAPIMergedLoadoutsError(ctx, err), nil
	}
	clog.Group(ctx, "actor").Set("userId", owner.ID)

	result, err := s.StatsService.GetMergedLoadouts(ctx, owner, params)
	if err != nil {
		return httpadapter.ToAPIMergedLoadoutsError(ctx, err), nil
	}
	return httpadapter.ToAPIMergedLoadoutsResponse(result), nil
}

func (s Server) GetMergedSources(ctx context.Context, request api.GetMergedSourcesRequestObject) (api.GetMergedSourcesResponseObject, error) {
	clog.Group(ctx, "request").Set("snapshotId", request.SnapshotID)
	access, ok := validator.FromContext(ctx)
	if !ok {
		return httpadapter.ToAPIMergedSourcesError(ctx, domain.ErrInvalidCredentials), nil
	}
	owner, err := s.AuthWorkflow.VerifyPrincipal(ctx, access.AccessToken)
	if err != nil {
		return httpadapter.ToAPIMergedSourcesError(ctx, err), nil
	}
	clog.Group(ctx, "actor").Set("userId", owner.ID)

	group, err := s.StatsService.GetMergedSources(ctx, owner, request.SnapshotID)
	if err != nil {
		return httpadapter.ToAPIMergedSourcesError(ctx, err), nil
	}
	return httpadapter.ToAPIMergedSourcesResponse(group), nil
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
	clog.Group(ctx, "request").Fields(clog.Fields{
		"characterId":  characterID,
		"count":        count,
		"minimumGames": minimumGames,
	})
	if request.Params.GameMode != nil {
		clog.Group(ctx, "request").Set("gameMode", string(*request.Params.GameMode))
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
	clog.Group(ctx, "request").Set("count", count)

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
	clog.Group(ctx, "request").Fields(clog.Fields{
		"snapshotId":   params.SnapshotID,
		"includeStats": params.IncludeStats,
		"tier":         string(params.Tier),
	})
	if params.GameMode != "" {
		clog.Group(ctx, "request").Set("gameMode", params.GameMode)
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
