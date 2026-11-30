package httpadapter

import (
	"errors"
	"oneTrick/api"
	coreauth "oneTrick/core/auth"
)

func ToAPIAuthResponse(res coreauth.Result) api.AuthResponse {
	return api.AuthResponse{
		AccessToken:         res.Token.AccessToken,
		ExpiresIn:           res.Token.ExpiresIn,
		MembershipId:        res.Token.MembershipID,
		RefreshExpiresIn:    res.Token.RefreshExpiresIn,
		RefreshToken:        res.Token.RefreshToken,
		TokenType:           res.Token.TokenType,
		Id:                  res.UserID,
		PrimaryMembershipId: res.PrimaryMembershipID,
		Timestamp:           res.IssuedAt,
	}
}

func ToAPILoginResponse(res coreauth.Result) api.Login200JSONResponse {
	return api.Login200JSONResponse(ToAPIAuthResponse(res))
}

func ToAPILoginError(err error) api.LoginResponseObject {
	switch {
	case errors.Is(err, coreauth.ErrNoDestinyMembership):
		return api.Login400JSONResponse{
			Message: "user has no destiny memberships linked",
			Status:  api.ErrUnknownError,
		}
	case errors.Is(err, coreauth.ErrInvalidCredentials):
		return api.Login401JSONResponse{
			Message: "invalid or expired authorization code",
			Status:  api.ErrUnknownError,
		}
	case errors.Is(err, coreauth.ErrDestinyUnavailable), errors.Is(err, coreauth.ErrBungieThrottled):
		return api.Login503JSONResponse{
			Message: "Destiny 2 API is temporarily unavailable",
			Status:  api.ErrDestinyServerDown,
		}
	default:
		return api.Login500JSONResponse{
			Message: err.Error(),
			Status:  api.ErrInternalSystemDown,
		}
	}
}

func ToAPIRefreshTokenResponse(res coreauth.Result) api.RefreshToken200JSONResponse {
	return api.RefreshToken200JSONResponse(ToAPIAuthResponse(res))
}

func ToAPIRefreshTokenError(err error) api.RefreshTokenResponseObject {
	switch {
	case errors.Is(err, coreauth.ErrInvalidCredentials):
		return api.RefreshToken401JSONResponse{
			Message: "invalid or expired refresh token",
			Status:  api.ErrUnknownError,
		}
	case errors.Is(err, coreauth.ErrUserNotFound):
		return api.RefreshToken404JSONResponse{
			Message: "user not found",
			Status:  api.ErrUnknownError,
		}
	case errors.Is(err, coreauth.ErrDestinyUnavailable), errors.Is(err, coreauth.ErrBungieThrottled):
		return api.RefreshToken503JSONResponse{
			Message: "Destiny 2 API is temporarily unavailable",
			Status:  api.ErrDestinyServerDown,
		}
	default:
		return api.RefreshToken500JSONResponse{
			Message: err.Error(),
			Status:  api.ErrInternalSystemDown,
		}
	}
}

func MaskOAuthCode(code string) string {
	if len(code) == 0 {
		return "<empty>"
	}
	if len(code) <= 8 {
		return "***"
	}
	return code[:4] + "..." + code[len(code)-4:]
}
