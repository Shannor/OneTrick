package main

import (
	"context"

	httpadapter "oneTrick/adapters/driving/http"
	"oneTrick/api"
	"oneTrick/core/fireteam"
	"oneTrick/ptr"
	"oneTrick/validator"
	"strings"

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

	targets, err := httpadapter.ToStartSessionTargets(request.Body.Members)
	if err != nil {
		return httpadapter.ToAPIStartFireteamSessionsError(err), nil
	}
	results, err := s.FireteamService.StartSessions(
		ctx,
		request.Params.XUserID,
		targets,
		trackComp,
	)
	if err != nil {
		return httpadapter.ToAPIStartFireteamSessionsError(err), nil
	}

	return httpadapter.ToAPIStartFireteamSessionsResponse(results), nil
}

func (s Server) EnableSessionCompTracking(ctx context.Context, request api.EnableSessionCompTrackingRequestObject) (api.EnableSessionCompTrackingResponseObject, error) {
	clog.WithGroupField(ctx, "request", "sessionId", request.SessionID)
	actorHeader := strings.TrimSpace(ptr.Deref(request.Params.XUserID))
	access, ok := validator.FromContext(ctx)
	if actorHeader == "" || !ok {
		return httpadapter.ToAPIEnableCompTrackingError(ctx, fireteam.ErrUnauthorized), nil
	}
	principal, err := s.AuthWorkflow.VerifyPrincipal(ctx, access.AccessToken)
	if err != nil {
		return httpadapter.ToAPIEnableCompTrackingError(ctx, err), nil
	}
	if actorHeader != principal.ID || (request.Params.XMembershipID != nil && *request.Params.XMembershipID != principal.PrimaryMembershipID) {
		return api.EnableSessionCompTracking403JSONResponse{
			Message: "identity headers do not match the authenticated user",
			Status:  api.ErrUnknownError,
		}, nil
	}
	clog.WithGroupField(ctx, "actor", "userId", principal.ID)
	session, err := s.FireteamService.EnableCompTracking(ctx, principal.ID, request.SessionID)
	if err != nil {
		return httpadapter.ToAPIEnableCompTrackingError(ctx, err), nil
	}
	return api.EnableSessionCompTracking200JSONResponse(httpadapter.ToAPISession(session)), nil
}
