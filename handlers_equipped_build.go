package main

import (
	"context"

	bungiedriven "oneTrick/adapters/driven/bungie"
	httpadapter "oneTrick/adapters/driving/http"
	"oneTrick/api"
	"oneTrick/core/domain"
	"oneTrick/validator"

	clog "github.com/Shannor/canonical-logger"
)

func (s Server) GetEquippedBuild(ctx context.Context, request api.GetEquippedBuildRequestObject) (api.GetEquippedBuildResponseObject, error) {
	clog.WithGroupFields(ctx, "request", clog.Fields{"userId": request.UserID, "characterId": request.CharacterID})
	access, ok := validator.FromContext(ctx)
	if !ok {
		return httpadapter.ToAPIEquippedBuildError(ctx, domain.ErrInvalidCredentials), nil
	}
	owner, err := s.AuthWorkflow.VerifyPrincipal(ctx, access.AccessToken)
	if err != nil {
		return httpadapter.ToAPIEquippedBuildError(ctx, err), nil
	}

	clog.WithGroupField(ctx, "actor", "userId", owner.ID)
	ctx = bungiedriven.WithAuthCredentials(ctx, bungiedriven.AuthCredentials{AccessToken: access.AccessToken})
	build, err := s.SnapshotService.GetEquippedBuild(ctx, owner, request.UserID, request.CharacterID)
	if err != nil {
		return httpadapter.ToAPIEquippedBuildError(ctx, err), nil
	}

	return api.GetEquippedBuild200JSONResponse{
		Body:    httpadapter.ToAPIEquippedBuild(build),
		Headers: api.GetEquippedBuild200ResponseHeaders{CacheControl: "private, no-store"},
	}, nil
}
