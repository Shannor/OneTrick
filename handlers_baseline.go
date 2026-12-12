package main

import (
	"context"

	bungiedriven "oneTrick/adapters/driven/bungie"
	httpadapter "oneTrick/adapters/driving/http"
	"oneTrick/api"
	"oneTrick/core/domain"
	"oneTrick/ptr"
	"oneTrick/validator"

	clog "github.com/Shannor/canonical-logger"
	"github.com/gin-gonic/gin"
)

func (s Server) GetCharacterBaseline(ctx context.Context, request api.GetCharacterBaselineRequestObject) (api.GetCharacterBaselineResponseObject, error) {
	refresh := ptr.Deref(request.Params.Refresh)
	clog.WithGroupFields(ctx, "request", clog.Fields{
		"userId": request.UserID, "characterId": request.CharacterID, "refresh": refresh,
	})
	access, ok := validator.FromContext(ctx)
	if !ok {
		return httpadapter.ToAPIBaselineError(ctx, domain.ErrInvalidCredentials), nil
	}
	owner, err := s.AuthWorkflow.VerifyPrincipal(ctx, access.AccessToken)
	if err != nil {
		return httpadapter.ToAPIBaselineError(ctx, err), nil
	}

	clog.WithGroupField(ctx, "actor", "userId", owner.ID)
	// The shared baseline load can outlive the handler's pooled Gin context.
	if requestContext, ok := ctx.(*gin.Context); ok {
		ctx = requestContext.Request.Context()
	}
	ctx = bungiedriven.WithAuthCredentials(ctx, bungiedriven.AuthCredentials{AccessToken: access.AccessToken})
	report, err := s.BaselineService.Get(ctx, owner, request.UserID, request.CharacterID, refresh)
	if err != nil {
		return httpadapter.ToAPIBaselineError(ctx, err), nil
	}
	return api.GetCharacterBaseline200JSONResponse{
		Body:    httpadapter.ToAPIBaseline(report),
		Headers: api.GetCharacterBaseline200ResponseHeaders{CacheControl: "private, no-store"},
	}, nil
}
