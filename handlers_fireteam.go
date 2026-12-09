package main

import (
	"context"

	httpadapter "oneTrick/adapters/driving/http"
	"oneTrick/api"

	clog "github.com/Shannor/canonical-logger"
)

func (s Server) GetFireteam(ctx context.Context, request api.GetFireteamRequestObject) (api.GetFireteamResponseObject, error) {
	clog.WithGroupField(ctx, "actor", "userId", request.Params.XUserID)
	members, err := s.FireteamService.GetFireteam(ctx, request.Params.XUserID)
	if err != nil {
		return httpadapter.ToAPIGetFireteamError(ctx, err), nil
	}
	return api.GetFireteam200JSONResponse(httpadapter.ToAPIFireteamMembers(members)), nil
}

func (s Server) StartFireteamSessions(ctx context.Context, request api.StartFireteamSessionsRequestObject) (api.StartFireteamSessionsResponseObject, error) {
	clog.WithGroupField(ctx, "actor", "userId", request.Params.XUserID)
	if request.Body == nil || len(request.Body.Members) == 0 {
		return api.StartFireteamSessions400JSONResponse{
			Message: "members must contain at least one target",
			Status:  api.ErrUnknownError,
		}, nil
	}
	trackComp := request.Body.TrackComp != nil && *request.Body.TrackComp
	clog.WithGroupFields(ctx, "request", clog.Fields{
		"memberCount": len(request.Body.Members),
		"trackComp":   trackComp,
	})

	results, err := s.FireteamService.StartSessions(
		ctx,
		request.Params.XUserID,
		httpadapter.ToStartSessionTargets(request.Body.Members),
		trackComp,
	)
	if err != nil {
		return httpadapter.ToAPIStartFireteamSessionsError(err), nil
	}

	return httpadapter.ToAPIStartFireteamSessionsResponse(results), nil
}

func (s Server) EnableSessionCompTracking(ctx context.Context, request api.EnableSessionCompTrackingRequestObject) (api.EnableSessionCompTrackingResponseObject, error) {
	var actorID string
	if request.Params.XUserID != nil {
		actorID = *request.Params.XUserID
	}
	clog.WithGroupField(ctx, "actor", "userId", actorID)
	clog.WithGroupField(ctx, "request", "sessionId", request.SessionID)
	session, err := s.FireteamService.EnableCompTracking(ctx, actorID, request.SessionID)
	if err != nil {
		return httpadapter.ToAPIEnableCompTrackingError(ctx, err), nil
	}
	return api.EnableSessionCompTracking200JSONResponse(httpadapter.ToAPISession(session)), nil
}
