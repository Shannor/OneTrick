package main

import (
	"context"

	httpadapter "oneTrick/adapters/driving/http"
	"oneTrick/api"

	"crypto/subtle"
	clog "github.com/Shannor/canonical-logger"
)

func (s Server) GetPing(context.Context, api.GetPingRequestObject) (api.GetPingResponseObject, error) {
	return api.GetPing200JSONResponse{
		Ping: "pong",
	}, nil
}

func (s Server) RunSessionTick(ctx context.Context, request api.RunSessionTickRequestObject) (api.RunSessionTickResponseObject, error) {
	if !s.validInternalAPIKey(request.Params.XInternalAPIKey) {
		return api.RunSessionTick401JSONResponse{Message: "unauthorized", Status: api.ErrUnknownError}, nil
	}

	opts := httpadapter.ToSessionTickOptions(request.Body)

	clog.WithGroupFields(ctx, "request", clog.Fields{
		"dryRun":   opts.DryRun,
		"skipSave": opts.SkipSave,
	})

	result, err := s.SessionTicker.Run(ctx, opts)
	if err != nil {
		return api.RunSessionTick500JSONResponse{Message: err.Error(), Status: api.ErrInternalSystemDown}, nil
	}
	return httpadapter.ToAPISessionTickResponse(result), nil
}

func (s Server) FinalizeSessionsComp(ctx context.Context, request api.FinalizeSessionsCompRequestObject) (api.FinalizeSessionsCompResponseObject, error) {
	if !s.validInternalAPIKey(request.Params.XInternalAPIKey) {
		return api.FinalizeSessionsComp401JSONResponse{Message: "unauthorized", Status: api.ErrUnknownError}, nil
	}
	if request.Body == nil {
		return api.FinalizeSessionsComp400JSONResponse{Message: "body cannot be empty", Status: api.ErrUnknownError}, nil
	}

	if err := s.CompFinalizationWorkflow.FinalizeSessions(ctx, request.Body.SessionIDs); err != nil {
		return httpadapter.ToAPIFinalizeSessionsCompError(err), nil
	}

	return api.FinalizeSessionsComp204Response{}, nil
}

func (s Server) BackfillSessionSummaries(ctx context.Context, request api.BackfillSessionSummariesRequestObject) (api.BackfillSessionSummariesResponseObject, error) {
	if !s.validInternalAPIKey(request.Params.XInternalAPIKey) {
		return httpadapter.ToAPIBackfillSessionSummariesUnauthorized(), nil
	}

	dryRun := request.Params.DryRun != nil && *request.Params.DryRun
	clog.WithGroupField(ctx, "request", "dryRun", dryRun)

	res, err := s.SessionMaintenanceWorkflow.BackfillSessionSummaries(ctx, dryRun)
	if err != nil {
		return httpadapter.ToAPIBackfillSessionSummariesError(err), nil
	}
	return httpadapter.ToAPIBackfillSessionSummariesResponse(res), nil
}

func (s Server) validInternalAPIKey(key *string) bool {
	return key != nil && *key != "" && s.InternalAPIKey != "" &&
		subtle.ConstantTimeCompare([]byte(*key), []byte(s.InternalAPIKey)) == 1
}

func (s Server) BackfillSnapshotInfo(ctx context.Context, request api.BackfillSnapshotInfoRequestObject) (api.BackfillSnapshotInfoResponseObject, error) {
	res, err := s.SnapshotService.BackfillSnapshotInfo(ctx)
	if err != nil {
		return api.BackfillSnapshotInfo500JSONResponse{Message: err.Error(), Status: api.ErrInternalSystemDown}, nil
	}
	return httpadapter.ToAPIBackfillSnapshotInfoResponse(res), nil
}

func (s Server) BackfillAggregateData(ctx context.Context, request api.BackfillAggregateDataRequestObject) (api.BackfillAggregateDataResponseObject, error) {
	res, err := s.AggregateService.BackfillAggregateData(ctx)
	if err != nil {
		return api.BackfillAggregateData500JSONResponse{Message: err.Error(), Status: api.ErrInternalSystemDown}, nil
	}

	return httpadapter.ToAPIBackfillAggregateDataResponse(res), nil
}

func (s Server) BackfillAllUsersCharacterIds(ctx context.Context, request api.BackfillAllUsersCharacterIdsRequestObject) (api.BackfillAllUsersCharacterIdsResponseObject, error) {
	res, err := s.UserService.BackfillAllUsersCharacters(ctx)
	if err != nil {
		return httpadapter.ToAPIBackfillAllUsersCharacterIDsError(err), nil
	}
	return httpadapter.ToAPIBackfillAllUsersCharacterIDsResponse(res), nil
}
