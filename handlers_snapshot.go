package main

import (
	"context"
	"slices"

	httpadapter "oneTrick/adapters/driving/http"
	"oneTrick/api"
	"oneTrick/core/stats"

	clog "github.com/Shannor/canonical-logger"
)

func (s Server) GetSnapshots(ctx context.Context, request api.GetSnapshotsRequestObject) (api.GetSnapshotsResponseObject, error) {
	userID := request.Params.UserID
	characterID := request.Params.CharacterID

	count := stats.DefaultSnapshotPageSize
	if request.Params.Count != nil && *request.Params.Count > 0 {
		count = *request.Params.Count
	}
	offset := 0
	if request.Params.Page != nil && *request.Params.Page > 0 {
		offset = *request.Params.Page * count
	}

	minimumGames := 0
	if request.Params.MinimumGames != nil {
		minimumGames = *request.Params.MinimumGames
	}
	includeStats := false
	if request.Params.IncludeStats != nil {
		includeStats = *request.Params.IncludeStats
	}
	sortBy := stats.SortCreatedAt
	if request.Params.SortBy != nil {
		sortBy = string(*request.Params.SortBy)
	}

	clog.WithGroupFields(ctx, "request", clog.Fields{
		"userId":       userID,
		"characterId":  characterID,
		"count":        count,
		"offset":       offset,
		"minimumGames": minimumGames,
		"includeStats": includeStats,
		"sortBy":       sortBy,
	})
	if request.Params.GameMode != nil {
		clog.WithGroupField(ctx, "request", "gameMode", string(*request.Params.GameMode))
	}

	items, stats, counts, similarCounts, err := s.StatsService.GetSnapshotsWithMetrics(
		ctx,
		userID,
		characterID,
		httpadapter.ToStatsGameMode(request.Params.GameMode),
		minimumGames,
		sortBy,
		includeStats,
		count,
		offset,
	)
	if err != nil {
		return httpadapter.ToAPIGetSnapshotsError(ctx, err), nil
	}

	return httpadapter.ToAPISnapshotsResponse(items, stats, counts, similarCounts), nil
}

func (s Server) GetSnapshot(ctx context.Context, request api.GetSnapshotRequestObject) (api.GetSnapshotResponseObject, error) {
	clog.WithGroupField(ctx, "request", "snapshotId", request.SnapshotID)
	result, err := s.SnapshotService.Get(ctx, request.SnapshotID)
	if err != nil {
		return httpadapter.ToAPIGetSnapshotError(ctx, err), nil
	}

	return api.GetSnapshot200JSONResponse(httpadapter.ToAPICharacterSnapshot(result)), nil
}

func (s Server) CreateSnapshot(ctx context.Context, request api.CreateSnapshotRequestObject) (api.CreateSnapshotResponseObject, error) {
	if request.Body == nil {
		return api.CreateSnapshot400JSONResponse{Message: "body cannot be empty", Status: api.ErrUnknownError}, nil
	}
	userID := request.Params.XUserID
	membershipID := request.Params.XMembershipID
	characterID := request.Body.CharacterID

	clog.WithGroupFields(ctx, "actor", clog.Fields{
		"userId":       userID,
		"membershipId": membershipID,
	})
	clog.WithGroupField(ctx, "request", "characterId", characterID)

	data, err := s.SnapshotService.Save(ctx, userID, membershipID, characterID)
	if err != nil {
		return httpadapter.ToAPICreateSnapshotError(ctx, err), nil
	}
	return api.CreateSnapshot201JSONResponse(httpadapter.ToAPICharacterSnapshot(data)), nil
}

func (s Server) UpdateSnapshot(ctx context.Context, request api.UpdateSnapshotRequestObject) (api.UpdateSnapshotResponseObject, error) {
	snapshotID := request.SnapshotID
	clog.WithGroupField(ctx, "actor", "userId", request.Params.XUserID)
	clog.WithGroupField(ctx, "request", "snapshotId", snapshotID)
	if request.Body == nil {
		return api.UpdateSnapshot400JSONResponse{Message: "body cannot be empty", Status: api.ErrUnknownError}, nil
	}

	updated, err := s.SnapshotService.Update(ctx, request.Params.XUserID, snapshotID, httpadapter.ToUpdateSnapshotInput(*request.Body))
	if err != nil {
		return httpadapter.ToAPIUpdateSnapshotError(err), nil
	}
	return api.UpdateSnapshot200JSONResponse(httpadapter.ToAPICharacterSnapshot(updated)), nil
}

func (s Server) DeleteSnapshot(ctx context.Context, request api.DeleteSnapshotRequestObject) (api.DeleteSnapshotResponseObject, error) {
	clog.WithGroupField(ctx, "actor", "userId", request.Params.XUserID)
	clog.WithGroupField(ctx, "request", "snapshotId", request.SnapshotID)

	if err := s.SnapshotService.Delete(ctx, request.SnapshotID, request.Params.XUserID); err != nil {
		return httpadapter.ToAPIDeleteSnapshotError(err), nil
	}
	return api.DeleteSnapshot204Response{}, nil
}

func (s Server) MergeSnapshots(ctx context.Context, request api.MergeSnapshotsRequestObject) (api.MergeSnapshotsResponseObject, error) {
	clog.WithGroupField(ctx, "actor", "userId", request.Params.XUserID)
	clog.WithGroupField(ctx, "request", "snapshotId", request.SnapshotID)
	if request.Body == nil {
		return api.MergeSnapshots400JSONResponse{Message: "body cannot be empty", Status: api.ErrUnknownError}, nil
	}
	if request.SnapshotID == "" {
		return api.MergeSnapshots400JSONResponse{Message: "snapshotID cannot be empty", Status: api.ErrUnknownError}, nil
	}

	sourceIDs := httpadapter.ExtractMergeSourceIDs(request.Body)
	if len(sourceIDs) == 0 {
		return api.MergeSnapshots400JSONResponse{Message: "at least one source snapshot ID is required", Status: api.ErrUnknownError}, nil
	}
	if slices.Contains(sourceIDs, request.SnapshotID) {
		return api.MergeSnapshots400JSONResponse{Message: "cannot merge snapshot with itself", Status: api.ErrUnknownError}, nil
	}
	clog.WithGroupField(ctx, "request", "sourceSnapshotIds", sourceIDs)

	if _, err := s.SnapshotService.Merge(ctx, request.Params.XUserID, request.SnapshotID, sourceIDs); err != nil {
		return httpadapter.ToAPIMergeSnapshotsError(err), nil
	}
	return api.MergeSnapshots200JSONResponse(true), nil
}
