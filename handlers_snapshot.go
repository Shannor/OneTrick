package main

import (
	"context"
	"errors"
	"slices"

	httpadapter "oneTrick/adapters/driving/http"
	"oneTrick/api"
	"oneTrick/core/domain"
	"oneTrick/core/stats"
	"oneTrick/ptr"
	"oneTrick/validator"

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
	focusedOnly := ptr.Deref(request.Params.FocusedOnly)
	focusedFirst := ptr.Deref(request.Params.FocusedFirst)

	clog.Group(ctx, "request").Fields(clog.Fields{
		"userId":       userID,
		"characterId":  characterID,
		"count":        count,
		"offset":       offset,
		"minimumGames": minimumGames,
		"includeStats": includeStats,
		"sortBy":       sortBy,
		"focusedOnly":  focusedOnly,
		"focusedFirst": focusedFirst,
	})
	if request.Params.GameMode != nil {
		clog.Group(ctx, "request").Set("gameMode", string(*request.Params.GameMode))
	}

	items, statsMap, counts, similarCounts, err := s.StatsService.GetSnapshotsWithMetrics(
		ctx,
		stats.SnapshotsWithMetricsParams{
			UserID:       userID,
			CharacterID:  characterID,
			GameMode:     httpadapter.ToStatsGameMode(request.Params.GameMode),
			MinimumGames: minimumGames,
			SortBy:       sortBy,
			IncludeStats: includeStats,
			FocusedOnly:  focusedOnly,
			FocusedFirst: focusedFirst,
			Count:        count,
			Offset:       offset,
		},
	)
	if err != nil {
		return httpadapter.ToAPIGetSnapshotsError(ctx, err), nil
	}

	return httpadapter.ToAPISnapshotsResponse(items, statsMap, counts, similarCounts), nil
}

func (s Server) GetSnapshotSessions(ctx context.Context, request api.GetSnapshotSessionsRequestObject) (api.GetSnapshotSessionsResponseObject, error) {
	params := httpadapter.ToLoadoutSessionsParams(request)
	clog.Group(ctx, "request").Set("snapshotId", params.SnapshotID)
	if params.GameMode != "" {
		clog.Group(ctx, "request").Set("gameMode", params.GameMode)
	}

	result, err := s.StatsService.GetSnapshotSessions(ctx, params)
	if err != nil {
		return httpadapter.ToAPIGetSnapshotSessionsError(ctx, err), nil
	}
	return httpadapter.ToAPIGetSnapshotSessionsResponse(result), nil
}

func (s Server) GetSnapshot(ctx context.Context, request api.GetSnapshotRequestObject) (api.GetSnapshotResponseObject, error) {
	clog.Group(ctx, "request").Set("snapshotId", request.SnapshotID)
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

	clog.Group(ctx, "actor").Fields(clog.Fields{
		"userId":       userID,
		"membershipId": membershipID,
	})
	clog.Group(ctx, "request").Set("characterId", characterID)

	data, err := s.SnapshotService.Save(ctx, userID, membershipID, characterID)
	if err != nil {
		return httpadapter.ToAPICreateSnapshotError(ctx, err), nil
	}
	return api.CreateSnapshot201JSONResponse(httpadapter.ToAPICharacterSnapshot(data)), nil
}

func (s Server) UpdateSnapshot(ctx context.Context, request api.UpdateSnapshotRequestObject) (api.UpdateSnapshotResponseObject, error) {
	snapshotID := request.SnapshotID
	clog.Group(ctx, "actor").Set("userId", request.Params.XUserID)
	clog.Group(ctx, "request").Set("snapshotId", snapshotID)
	if request.Body == nil {
		return api.UpdateSnapshot400JSONResponse{Message: "body cannot be empty", Status: api.ErrUnknownError}, nil
	}

	updated, err := s.SnapshotService.Update(ctx, request.Params.XUserID, snapshotID, httpadapter.ToUpdateSnapshotInput(*request.Body))
	if err != nil {
		return httpadapter.ToAPIUpdateSnapshotError(err), nil
	}
	return api.UpdateSnapshot200JSONResponse(httpadapter.ToAPICharacterSnapshot(updated)), nil
}

func (s Server) SetSnapshotFocus(ctx context.Context, request api.SetSnapshotFocusRequestObject) (api.SetSnapshotFocusResponseObject, error) {
	clog.Group(ctx, "request").Set("snapshotId", request.SnapshotID)
	access, ok := validator.FromContext(ctx)
	if !ok {
		return httpadapter.ToAPISetSnapshotFocusError(ctx, domain.ErrInvalidCredentials), nil
	}
	if s.AuthWorkflow == nil {
		return httpadapter.ToAPISetSnapshotFocusError(ctx, errors.New("auth workflow not configured")), nil
	}
	owner, err := s.AuthWorkflow.VerifyPrincipal(ctx, access.AccessToken)
	if err != nil {
		return httpadapter.ToAPISetSnapshotFocusError(ctx, err), nil
	}
	clog.Group(ctx, "actor").Set("userId", owner.ID)
	if request.Body == nil || request.Body.IsFocused == nil {
		return api.SetSnapshotFocus400JSONResponse{Message: "isFocused is required", Status: api.ErrUnknownError}, nil
	}
	isFocused := *request.Body.IsFocused
	clog.Group(ctx, "request").Set("isFocused", isFocused)

	updated, err := s.SnapshotService.SetFocus(ctx, owner.ID, request.SnapshotID, isFocused)
	if err != nil {
		return httpadapter.ToAPISetSnapshotFocusError(ctx, err), nil
	}
	return api.SetSnapshotFocus200JSONResponse(httpadapter.ToAPICharacterSnapshot(updated)), nil
}

func (s Server) DeleteSnapshot(ctx context.Context, request api.DeleteSnapshotRequestObject) (api.DeleteSnapshotResponseObject, error) {
	clog.Group(ctx, "actor").Set("userId", request.Params.XUserID)
	clog.Group(ctx, "request").Set("snapshotId", request.SnapshotID)

	if err := s.SnapshotService.Delete(ctx, request.SnapshotID, request.Params.XUserID); err != nil {
		return httpadapter.ToAPIDeleteSnapshotError(err), nil
	}
	return api.DeleteSnapshot204Response{}, nil
}

func (s Server) MergeSnapshots(ctx context.Context, request api.MergeSnapshotsRequestObject) (api.MergeSnapshotsResponseObject, error) {
	clog.Group(ctx, "actor").Set("userId", request.Params.XUserID)
	clog.Group(ctx, "request").Set("snapshotId", request.SnapshotID)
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
	clog.Group(ctx, "request").Set("sourceSnapshotIds", sourceIDs)

	if _, err := s.SnapshotService.Merge(ctx, request.Params.XUserID, request.SnapshotID, sourceIDs); err != nil {
		return httpadapter.ToAPIMergeSnapshotsError(err), nil
	}
	return api.MergeSnapshots200JSONResponse(true), nil
}
