package main

import (
	"context"

	httpadapter "oneTrick/adapters/driving/http"
	"oneTrick/api"
	"oneTrick/utils"

	clog "github.com/Shannor/canonical-logger"
)

func (s Server) Login(ctx context.Context, request api.LoginRequestObject) (api.LoginResponseObject, error) {
	ctx = httpadapter.RequestContext(ctx)
	if request.Body == nil {
		return api.Login400JSONResponse{Message: "body cannot be empty", Status: api.ErrUnknownError}, nil
	}
	code := request.Body.Code
	clog.WithGroupFields(ctx, "request", clog.Fields{
		"codeLen":     len(code),
		"codeSnippet": utils.MaskOAuthCode(code),
	})

	result, err := s.AuthWorkflow.Login(ctx, code)
	if err != nil {
		return httpadapter.ToAPILoginError(err), nil
	}

	clog.WithGroupFields(ctx, "actor", clog.Fields{
		"userId":              result.UserID,
		"membershipId":        result.Token.MembershipID,
		"primaryMembershipId": result.PrimaryMembershipID,
		"isNewUser":           result.IsNewUser,
	})
	return httpadapter.ToAPILoginResponse(result), nil
}

func (s Server) RefreshToken(ctx context.Context, request api.RefreshTokenRequestObject) (api.RefreshTokenResponseObject, error) {
	if request.Body == nil {
		return api.RefreshToken400JSONResponse{Message: "body cannot be empty", Status: api.ErrUnknownError}, nil
	}
	clog.WithGroupField(ctx, "request", "refreshTokenLen", len(request.Body.Code))

	result, err := s.AuthWorkflow.RefreshToken(ctx, request.Body.Code)
	if err != nil {
		return httpadapter.ToAPIRefreshTokenError(err), nil
	}

	clog.WithGroupFields(ctx, "actor", clog.Fields{
		"userId":       result.UserID,
		"membershipId": result.Token.MembershipID,
	})
	return httpadapter.ToAPIRefreshTokenResponse(result), nil
}
