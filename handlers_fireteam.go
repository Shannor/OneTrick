package main

import (
	"context"
	"errors"
	"strings"

	httpadapter "oneTrick/adapters/driving/http"
	"oneTrick/api"
	"oneTrick/core/domain"
	"oneTrick/core/fireteam"
	"oneTrick/ptr"
	"oneTrick/validator"

	clog "github.com/Shannor/canonical-logger"
)

var errIdentityHeaderMismatch = errors.New("identity headers do not match the authenticated user")

func (s Server) verifyFireteamPrincipal(
	ctx context.Context,
	userIDHeader string,
	membershipIDHeader string,
) (domain.User, error) {
	actorHeader := strings.TrimSpace(userIDHeader)
	access, ok := validator.FromContext(ctx)
	if actorHeader == "" || !ok || s.AuthWorkflow == nil {
		return domain.User{}, fireteam.ErrUnauthorized
	}
	principal, err := s.AuthWorkflow.VerifyPrincipal(ctx, access.AccessToken)
	if err != nil {
		return domain.User{}, err
	}
	membershipHeader := strings.TrimSpace(membershipIDHeader)
	if actorHeader != principal.ID || (membershipHeader != "" && membershipHeader != principal.PrimaryMembershipID) {
		return domain.User{}, errIdentityHeaderMismatch
	}
	return principal, nil
}

func (s Server) GetFireteam(ctx context.Context, request api.GetFireteamRequestObject) (api.GetFireteamResponseObject, error) {
	principal, err := s.verifyFireteamPrincipal(ctx, request.Params.XUserID, request.Params.XMembershipID)
	if err != nil {
		if errors.Is(err, errIdentityHeaderMismatch) {
			return api.GetFireteam403JSONResponse{
				Message: errIdentityHeaderMismatch.Error(),
				Status:  api.ErrUnknownError,
			}, nil
		}
		return httpadapter.ToAPIGetFireteamError(ctx, err), nil
	}
	clog.Group(ctx, "actor").Set("userId", principal.ID)
	includeUnregistered := request.Params.IncludeUnregistered != nil && *request.Params.IncludeUnregistered
	clog.Group(ctx, "request").Set("includeUnregistered", includeUnregistered)
	members, err := s.FireteamService.GetFireteam(ctx, principal.ID, includeUnregistered)
	if err != nil {
		return httpadapter.ToAPIGetFireteamError(ctx, err), nil
	}
	return api.GetFireteam200JSONResponse(httpadapter.ToAPIFireteamMembers(members)), nil
}

func (s Server) StartFireteamSessions(ctx context.Context, request api.StartFireteamSessionsRequestObject) (api.StartFireteamSessionsResponseObject, error) {
	if request.Body == nil || len(request.Body.Members) == 0 {
		return api.StartFireteamSessions400JSONResponse{
			Message: "members must contain at least one target",
			Status:  api.ErrUnknownError,
		}, nil
	}
	principal, err := s.verifyFireteamPrincipal(ctx, request.Params.XUserID, request.Params.XMembershipID)
	if err != nil {
		if errors.Is(err, errIdentityHeaderMismatch) {
			return api.StartFireteamSessions403JSONResponse{
				Message: errIdentityHeaderMismatch.Error(),
				Status:  api.ErrUnknownError,
			}, nil
		}
		return httpadapter.ToAPIStartFireteamSessionsError(err), nil
	}
	clog.Group(ctx, "actor").Set("userId", principal.ID)
	trackComp := request.Body.TrackComp != nil && *request.Body.TrackComp
	clog.Group(ctx, "request").Fields(clog.Fields{
		"memberCount": len(request.Body.Members),
		"trackComp":   trackComp,
	})

	targets, err := httpadapter.ToStartSessionTargets(request.Body.Members)
	if err != nil {
		return httpadapter.ToAPIStartFireteamSessionsError(err), nil
	}
	results, err := s.FireteamService.StartSessions(
		ctx,
		principal.ID,
		targets,
		trackComp,
	)
	if err != nil {
		return httpadapter.ToAPIStartFireteamSessionsError(err), nil
	}

	return httpadapter.ToAPIStartFireteamSessionsResponse(results), nil
}

func (s Server) EnableSessionCompTracking(ctx context.Context, request api.EnableSessionCompTrackingRequestObject) (api.EnableSessionCompTrackingResponseObject, error) {
	clog.Group(ctx, "request").Set("sessionId", request.SessionID)
	principal, err := s.verifyFireteamPrincipal(ctx, ptr.Deref(request.Params.XUserID), ptr.Deref(request.Params.XMembershipID))
	if err != nil {
		if errors.Is(err, errIdentityHeaderMismatch) {
			return api.EnableSessionCompTracking403JSONResponse{
				Message: errIdentityHeaderMismatch.Error(),
				Status:  api.ErrUnknownError,
			}, nil
		}
		return httpadapter.ToAPIEnableCompTrackingError(ctx, err), nil
	}
	clog.Group(ctx, "actor").Set("userId", principal.ID)
	session, err := s.FireteamService.EnableCompTracking(ctx, principal.ID, request.SessionID)
	if err != nil {
		return httpadapter.ToAPIEnableCompTrackingError(ctx, err), nil
	}
	return api.EnableSessionCompTracking200JSONResponse(httpadapter.ToAPISession(session)), nil
}
