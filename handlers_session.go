package main

import (
	"context"
	"strings"
	"time"

	bungiedriven "oneTrick/adapters/driven/bungie"
	httpadapter "oneTrick/adapters/driving/http"
	"oneTrick/api"
	"oneTrick/core/domain"
	"oneTrick/core/fireteam"
	coresession "oneTrick/core/session"
	"oneTrick/validator"

	clog "github.com/Shannor/canonical-logger"
	"github.com/gin-gonic/gin"
)

func (s Server) GetSessions(ctx context.Context, request api.GetSessionsRequestObject) (api.GetSessionsResponseObject, error) {
	offset := 0
	if request.Params.Page > 0 {
		offset = int(request.Params.Page) * int(request.Params.Count)
	}
	clog.WithGroupFields(ctx, "request", clog.Fields{
		"count":  request.Params.Count,
		"page":   request.Params.Page,
		"offset": offset,
	})

	filter := coresession.ListFilter{
		Limit:  int(request.Params.Count),
		Offset: offset,
	}
	if request.Params.UserID != nil {
		filter.UserID = *request.Params.UserID
	}
	if request.Params.CharacterID != nil {
		filter.CharacterID = *request.Params.CharacterID
	}
	if request.Params.Status != nil {
		filter.Status = domain.SessionStatus(*request.Params.Status)
	}

	result, err := s.SessionService.GetAll(ctx, filter)
	if err != nil {
		return api.GetSessions500JSONResponse(httpadapter.ToAPIInternalError(ctx, err)), nil
	}
	return api.GetSessions200JSONResponse(httpadapter.ToAPISessions(result)), nil
}

func (s Server) GetUserSessions(ctx context.Context, request api.GetUserSessionsRequestObject) (api.GetUserSessionsResponseObject, error) {
	offset := 0
	if request.Params.Page > 0 {
		offset = int(request.Params.Page) * int(request.Params.Count)
	}
	clog.WithGroupFields(ctx, "request", clog.Fields{
		"userId":      request.UserID,
		"characterId": request.Params.CharacterID,
		"count":       request.Params.Count,
		"page":        request.Params.Page,
		"offset":      offset,
	})
	filter := coresession.ListFilter{
		UserID:      request.UserID,
		CharacterID: request.Params.CharacterID,
		Limit:       int(request.Params.Count),
		Offset:      offset,
	}
	if request.Params.Status != nil {
		filter.Status = domain.SessionStatus(*request.Params.Status)
	}
	result, err := s.SessionService.GetAll(ctx, filter)
	if err != nil {
		return api.GetUserSessions500JSONResponse(httpadapter.ToAPIInternalError(ctx, err)), nil
	}
	return api.GetUserSessions200JSONResponse(httpadapter.ToAPISessions(result)), nil
}

func (s Server) GetSession(ctx context.Context, request api.GetSessionRequestObject) (api.GetSessionResponseObject, error) {
	sessionID := request.SessionId
	clog.WithGroupField(ctx, "request", "sessionId", sessionID)
	ses, err := s.SessionService.Get(ctx, sessionID)
	if err != nil {
		return httpadapter.ToAPIGetSessionError(err), nil
	}
	return api.GetSession200JSONResponse(httpadapter.ToAPISession(ses)), nil
}

func (s Server) StartSession(ctx context.Context, request api.StartSessionRequestObject) (api.StartSessionResponseObject, error) {
	clog.WithGroupField(ctx, "actor", "userId", request.Params.XUserID)
	if request.Body == nil {
		return api.StartSession400JSONResponse{Message: "body cannot be empty"}, nil
	}
	trackComp := request.Body.TrackComp != nil && *request.Body.TrackComp
	clog.WithGroupFields(ctx, "request", clog.Fields{
		"userId":      request.Body.UserID,
		"characterId": request.Body.CharacterID,
		"trackComp":   trackComp,
	})

	ctx, owner := s.sessionStartOwner(ctx, request.Params.XUserID, request.Body.UserID)
	result, err := s.SessionStartWorkflow.Start(
		ctx,
		request.Params.XUserID,
		fireteam.StartSessionTarget{
			UserID:      request.Body.UserID,
			CharacterID: request.Body.CharacterID,
		},
		trackComp, owner,
	)
	if err != nil {
		return httpadapter.ToAPIStartSessionError(err), nil
	}
	return api.StartSession201JSONResponse(httpadapter.ToAPISession(result)), nil
}

func (s Server) StartUserSession(ctx context.Context, request api.StartUserSessionRequestObject) (api.StartUserSessionResponseObject, error) {
	clog.WithGroupField(ctx, "actor", "userId", request.Params.XUserID)
	if request.Body == nil {
		return api.StartUserSession400JSONResponse{Message: "body cannot be empty"}, nil
	}
	targetUserID := strings.TrimSpace(request.UserID)
	bodyUserID := strings.TrimSpace(request.Body.UserID)
	if bodyUserID != "" && bodyUserID != targetUserID {
		return api.StartUserSession400JSONResponse{Message: "body userId must match path userId"}, nil
	}
	trackComp := request.Body.TrackComp != nil && *request.Body.TrackComp
	clog.WithGroupFields(ctx, "request", clog.Fields{
		"userId":      targetUserID,
		"characterId": request.Body.CharacterID,
		"trackComp":   trackComp,
	})

	ctx, owner := s.sessionStartOwner(ctx, request.Params.XUserID, targetUserID)
	result, err := s.SessionStartWorkflow.Start(
		ctx,
		request.Params.XUserID,
		fireteam.StartSessionTarget{
			UserID:      targetUserID,
			CharacterID: request.Body.CharacterID,
		},
		trackComp, owner,
	)
	if err != nil {
		return httpadapter.ToAPIStartUserSessionError(err), nil
	}
	return api.StartUserSession201JSONResponse(httpadapter.ToAPISession(result)), nil
}

func (s Server) sessionStartOwner(ctx context.Context, actorID, targetID string) (context.Context, domain.User) {
	requestContext, ok := ctx.(*gin.Context)
	reqCtx := httpadapter.RequestContext(ctx)
	if !ok || s.AuthWorkflow == nil || strings.TrimSpace(actorID) != strings.TrimSpace(targetID) {
		return reqCtx, domain.User{}
	}
	token, err := validator.GetJWSFromRequest(requestContext.Request)
	if err != nil || token == "" {
		return reqCtx, domain.User{}
	}

	const verifyStartingOwnerTimeout = 2 * time.Second
	authCtx, cancel := context.WithTimeout(reqCtx, verifyStartingOwnerTimeout)
	defer cancel()
	owner, err := s.AuthWorkflow.VerifyPrincipal(authCtx, token)
	if err != nil || owner.ID != strings.TrimSpace(actorID) {
		return reqCtx, domain.User{}
	}
	return bungiedriven.WithAuthCredentials(reqCtx, bungiedriven.AuthCredentials{AccessToken: token}), owner
}

func (s Server) CompleteSession(ctx context.Context, request api.CompleteSessionRequestObject) (api.CompleteSessionResponseObject, error) {
	ctx = httpadapter.RequestContext(ctx)
	if request.Params.XUserID != "" {
		clog.WithGroupField(ctx, "actor", "userId", request.Params.XUserID)
	}
	clog.WithGroupField(ctx, "request", "sessionId", request.SessionId)
	var ses domain.Session
	var err error
	if request.Body != nil && request.Body.CompletedAt != nil {
		ses, err = s.SessionCompletionWorkflow.Complete(ctx, request.SessionId)
	} else {
		ses, err = s.SessionService.Get(ctx, request.SessionId)
	}
	if err != nil {
		return httpadapter.ToAPICompleteSessionError(ctx, err), nil
	}
	return api.CompleteSession200JSONResponse(httpadapter.ToAPISession(ses)), nil
}

func (s Server) UpdateSession(ctx context.Context, request api.UpdateSessionRequestObject) (api.UpdateSessionResponseObject, error) {
	clog.WithGroupField(ctx, "request", "sessionId", request.SessionID)
	if request.Body == nil {
		return api.UpdateSession400JSONResponse{Message: "body cannot be empty", Status: api.ErrUnknownError}, nil
	}

	ses, err := s.SessionService.Update(ctx, request.SessionID, httpadapter.ToUpdateSessionInput(*request.Body))
	if err != nil {
		return httpadapter.ToAPIUpdateSessionError(ctx, err), nil
	}
	return api.UpdateSession200JSONResponse(httpadapter.ToAPISession(ses)), nil
}

func (s Server) DeleteSession(ctx context.Context, request api.DeleteSessionRequestObject) (api.DeleteSessionResponseObject, error) {
	clog.WithGroupField(ctx, "actor", "userId", request.Params.XUserID)
	clog.WithGroupField(ctx, "request", "sessionId", request.SessionID)

	if err := s.SessionService.Delete(ctx, request.SessionID, request.Params.XUserID); err != nil {
		return httpadapter.ToAPIDeleteSessionError(err), nil
	}
	return api.DeleteSession204Response{}, nil
}

func (s Server) GetSessionDetail(ctx context.Context, request api.GetSessionDetailRequestObject) (api.GetSessionDetailResponseObject, error) {
	clog.WithGroupField(ctx, "request", "sessionId", request.SessionID)
	result, err := s.SessionService.GetSessionDetail(ctx, request.SessionID)
	if err != nil {
		return httpadapter.ToAPISessionDetailError(err), nil
	}
	return httpadapter.ToAPISessionDetailResponse(result), nil
}
