package main

import (
	"context"
	"strings"

	httpadapter "oneTrick/adapters/driving/http"
	"oneTrick/api"

	clog "github.com/Shannor/canonical-logger"
)

func (s Server) GetUser(ctx context.Context, request api.GetUserRequestObject) (api.GetUserResponseObject, error) {
	ctx = httpadapter.RequestContext(ctx)
	clog.WithGroupField(ctx, "request", "userId", request.UserID)
	u, err := s.UserService.GetProfile(ctx, request.UserID)
	if err != nil {
		return httpadapter.ToAPIGetUserError(err), nil
	}
	return httpadapter.ToAPIGetUserResponse(u), nil
}

func (s Server) Search(ctx context.Context, request api.SearchRequestObject) (api.SearchResponseObject, error) {
	if request.Body == nil {
		return api.Search400JSONResponse{Message: "prefix must be non-empty and page must be >= 0"}, nil
	}
	prefix := strings.TrimSpace(request.Body.Prefix)
	clog.WithGroupFields(ctx, "request", clog.Fields{
		"queryLen": len(prefix),
		"page":     request.Body.Page,
	})
	if prefix == "" || request.Body.Page < 0 {
		return api.Search400JSONResponse{Message: "prefix must be non-empty and page must be >= 0"}, nil
	}

	results, hasMore, err := s.UserService.Search(ctx, prefix, int(request.Body.Page))
	if err != nil {
		return api.Search500JSONResponse{
			Message: err.Error(),
			Status:  api.ErrInternalSystemDown,
		}, nil
	}
	return httpadapter.ToAPISearchResponse(results, hasMore), nil
}
