package httpadapter

import (
	"errors"
	"fmt"
	"oneTrick/api"
	coreauth "oneTrick/core/auth"
	"oneTrick/core/domain"
	"testing"
	"time"
)

func TestToAPIAuthResponses(t *testing.T) {
	issuedAt := time.Date(2026, 11, 29, 20, 0, 0, 0, time.UTC)
	res := coreauth.Result{
		Token: domain.OAuthToken{
			AccessToken:      "acc-1",
			TokenType:        "Bearer",
			ExpiresIn:        3600,
			RefreshToken:     "ref-1",
			RefreshExpiresIn: 7776000,
			MembershipID:     "bnet-1",
		},
		UserID:              "user-1",
		PrimaryMembershipID: "4611686018499886480",
		IsNewUser:           true,
		IssuedAt:            issuedAt,
	}

	authResp := ToAPIAuthResponse(res)
	if authResp.Id != "user-1" ||
		authResp.PrimaryMembershipId != "4611686018499886480" ||
		authResp.MembershipId != "bnet-1" ||
		authResp.AccessToken != "acc-1" ||
		authResp.RefreshToken != "ref-1" ||
		authResp.TokenType != "Bearer" ||
		authResp.ExpiresIn != 3600 ||
		authResp.RefreshExpiresIn != 7776000 ||
		!authResp.Timestamp.Equal(issuedAt) {
		t.Fatalf("unexpected AuthResponse: %+v", authResp)
	}

	loginResp := ToAPILoginResponse(res)
	if api.AuthResponse(loginResp) != authResp {
		t.Fatalf("expected Login200JSONResponse to match AuthResponse, got %+v", loginResp)
	}

	refreshResp := ToAPIRefreshTokenResponse(res)
	if api.AuthResponse(refreshResp) != authResp {
		t.Fatalf("expected RefreshToken200JSONResponse to match AuthResponse, got %+v", refreshResp)
	}
}

func TestToAPILoginError(t *testing.T) {
	noMem := ToAPILoginError(coreauth.ErrNoDestinyMembership)
	if res400, ok := noMem.(api.Login400JSONResponse); !ok || res400.Status != api.ErrUnknownError {
		t.Fatalf("expected 400 response, got %T (%+v)", noMem, noMem)
	}

	invalidCreds := ToAPILoginError(fmt.Errorf("wrapped: %w", coreauth.ErrInvalidCredentials))
	if res401, ok := invalidCreds.(api.Login401JSONResponse); !ok || res401.Status != api.ErrUnknownError {
		t.Fatalf("expected 401 response, got %T (%+v)", invalidCreds, invalidCreds)
	}

	unavail := ToAPILoginError(coreauth.ErrDestinyUnavailable)
	if res503, ok := unavail.(api.Login503JSONResponse); !ok || res503.Status != api.ErrDestinyServerDown {
		t.Fatalf("expected 503 response for ErrDestinyUnavailable, got %T (%+v)", unavail, unavail)
	}

	throttled := ToAPILoginError(coreauth.ErrBungieThrottled)
	if res503, ok := throttled.(api.Login503JSONResponse); !ok || res503.Status != api.ErrDestinyServerDown {
		t.Fatalf("expected 503 response for ErrBungieThrottled, got %T (%+v)", throttled, throttled)
	}

	generic := ToAPILoginError(errors.New("db down"))
	if res500, ok := generic.(api.Login500JSONResponse); !ok || res500.Status != api.ErrInternalSystemDown || res500.Message != "db down" {
		t.Fatalf("expected 500 response, got %T (%+v)", generic, generic)
	}
}

func TestToAPIRefreshTokenError(t *testing.T) {
	invalidCreds := ToAPIRefreshTokenError(fmt.Errorf("wrapped: %w", coreauth.ErrInvalidCredentials))
	if res401, ok := invalidCreds.(api.RefreshToken401JSONResponse); !ok || res401.Status != api.ErrUnknownError {
		t.Fatalf("expected 401 response, got %T (%+v)", invalidCreds, invalidCreds)
	}

	notFound := ToAPIRefreshTokenError(coreauth.ErrUserNotFound)
	if res404, ok := notFound.(api.RefreshToken404JSONResponse); !ok || res404.Status != api.ErrUnknownError {
		t.Fatalf("expected 404 response, got %T (%+v)", notFound, notFound)
	}

	unavail := ToAPIRefreshTokenError(coreauth.ErrDestinyUnavailable)
	if res503, ok := unavail.(api.RefreshToken503JSONResponse); !ok || res503.Status != api.ErrDestinyServerDown {
		t.Fatalf("expected 503 response for ErrDestinyUnavailable, got %T (%+v)", unavail, unavail)
	}

	throttled := ToAPIRefreshTokenError(coreauth.ErrBungieThrottled)
	if res503, ok := throttled.(api.RefreshToken503JSONResponse); !ok || res503.Status != api.ErrDestinyServerDown {
		t.Fatalf("expected 503 response for ErrBungieThrottled, got %T (%+v)", throttled, throttled)
	}

	generic := ToAPIRefreshTokenError(errors.New("db down"))
	if res500, ok := generic.(api.RefreshToken500JSONResponse); !ok || res500.Status != api.ErrInternalSystemDown || res500.Message != "db down" {
		t.Fatalf("expected 500 response, got %T (%+v)", generic, generic)
	}
}

func TestMaskOAuthCode(t *testing.T) {
	if got := MaskOAuthCode(""); got != "<empty>" {
		t.Fatalf("expected <empty>, got %q", got)
	}
	if got := MaskOAuthCode("12345678"); got != "***" {
		t.Fatalf("expected ***, got %q", got)
	}
	if got := MaskOAuthCode("abcd12345678wxyz"); got != "abcd...wxyz" {
		t.Fatalf("expected abcd...wxyz, got %q", got)
	}
}
