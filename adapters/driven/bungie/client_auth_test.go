package bungie

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"oneTrick/clients/bungie"
	"oneTrick/core/domain"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

type stubRefresher struct {
	token domain.OAuthToken
	err   error
	calls atomic.Int32
}

func (s *stubRefresher) RefreshAccessToken(_ context.Context, _ string) (domain.OAuthToken, error) {
	s.calls.Add(1)
	return s.token, s.err
}

func TestNewClient_HeadersMidRequestOAuthRefreshAndThrottleRetry(t *testing.T) {
	t.Run("injects Bungie headers and refreshes bearer token once on 401", func(t *testing.T) {
		var attempts atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if got := r.Header.Get("X-API-KEY"); got != "test-api-key" {
				t.Errorf("expected X-API-KEY=test-api-key, got %q", got)
			}
			if got := r.Header.Get("User-Agent"); got != "oneTrick-backend" {
				t.Errorf("expected User-Agent=oneTrick-backend, got %q", got)
			}
			n := attempts.Add(1)
			auth := r.Header.Get("Authorization")
			if n == 1 {
				if auth != "Bearer expired-token" {
					t.Errorf("attempt 1: expected Bearer expired-token, got %q", auth)
				}
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = fmt.Fprint(w, `{"ErrorCode":99,"Message":"Unauthorized"}`)
				return
			}
			if auth != "Bearer fresh-token" {
				t.Errorf("attempt 2: expected Bearer fresh-token, got %q", auth)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, `{"ErrorCode":1,"Response":{"profileTransitoryData":{"data":{"partyMembers":[{"membershipId":"42"}]}}}}`)
		}))
		defer srv.Close()

		refresher := &stubRefresher{
			token: domain.OAuthToken{
				AccessToken:  "fresh-token",
				RefreshToken: "fresh-refresh",
				ExpiresIn:    3600,
			},
		}
		cli, err := NewClient(
			"test-api-key",
			srv.Client(),
			WithBaseURL(srv.URL),
			WithOAuthRefresher(refresher),
			WithThrottleRetry(1, 5*time.Millisecond),
		)
		if err != nil {
			t.Fatalf("NewClient failed: %v", err)
		}

		var callbackTok domain.OAuthToken
		ctx := WithAuthCredentials(context.Background(), AuthCredentials{
			AccessToken:  "expired-token",
			RefreshToken: "valid-refresh",
			OnRefresh: func(tok domain.OAuthToken) {
				callbackTok = tok
			},
		})

		partyGW := NewPartyGateway(cli, nil)
		snap, err := partyGW.GetParty(ctx, 1001, 3)
		if err != nil {
			t.Fatalf("expected 401 refresh replay to succeed, got %v", err)
		}
		if len(snap.MembershipIDs) != 1 || snap.MembershipIDs[0] != "42" {
			t.Fatalf("unexpected party IDs: %+v", snap.MembershipIDs)
		}
		if refresher.calls.Load() != 1 {
			t.Fatalf("expected 1 refresh call, got %d", refresher.calls.Load())
		}
		if callbackTok.AccessToken != "fresh-token" {
			t.Fatalf("expected OnRefresh callback with fresh-token, got %+v", callbackTok)
		}
	})

	t.Run("retries transient throttle responses and maps exhausted throttle to ErrBungieThrottled", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			n := calls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			if n == 1 {
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = fmt.Fprint(w, `{"ErrorCode":36,"ThrottleSeconds":1,"ErrorStatus":"ThrottleLimitExceededMinutes"}`)
				return
			}
			_, _ = fmt.Fprint(w, `{"ErrorCode":1,"Response":{"profileTransitoryData":{"data":{"partyMembers":[{"membershipId":"99"}]}}}}`)
		}))
		defer srv.Close()

		cli, err := NewClient(
			"test-api-key",
			srv.Client(),
			WithBaseURL(srv.URL),
			WithThrottleRetry(2, 5*time.Millisecond),
		)
		if err != nil {
			t.Fatalf("NewClient failed: %v", err)
		}

		partyGW := NewPartyGateway(cli, nil)
		snap, err := partyGW.GetParty(context.Background(), 1001, 3)
		if err != nil {
			t.Fatalf("expected retry after transient 429 to succeed, got %v", err)
		}
		if len(snap.MembershipIDs) != 1 || snap.MembershipIDs[0] != "99" || calls.Load() != 2 {
			t.Fatalf("unexpected ids=%+v calls=%d", snap.MembershipIDs, calls.Load())
		}

		alwaysThrottled := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, `{"ErrorCode":36,"ThrottleSeconds":15,"ErrorStatus":"ThrottleLimitExceededMinutes"}`)
		}))
		defer alwaysThrottled.Close()

		cliExhausted, err := NewClient(
			"test-api-key",
			alwaysThrottled.Client(),
			WithBaseURL(alwaysThrottled.URL),
			WithThrottleRetry(1, 5*time.Millisecond),
		)
		if err != nil {
			t.Fatalf("NewClient failed: %v", err)
		}
		_, err = NewPartyGateway(cliExhausted, nil).GetParty(context.Background(), 1001, 3)
		if !errors.Is(err, domain.ErrBungieThrottled) {
			t.Fatalf("expected domain.ErrBungieThrottled after retry exhaustion, got %v", err)
		}
		if secs, ok := domain.RetryAfterSeconds(err); !ok || secs != 15 {
			t.Fatalf("expected RetryAfterSeconds=15 preserved on throttled error, got (%d, %v)", secs, ok)
		}
	})
}

type fakeAuthBungieClient struct {
	bungie.ClientWithResponsesInterface
	resp       *bungie.UserGetMembershipDataForCurrentUserResponse
	err        error
	authHeader string
}

func (f *fakeAuthBungieClient) UserGetMembershipDataForCurrentUserWithResponse(
	ctx context.Context,
	reqEditors ...bungie.RequestEditorFn,
) (*bungie.UserGetMembershipDataForCurrentUserResponse, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://example.test", nil)
	for _, ed := range reqEditors {
		_ = ed(ctx, req)
	}
	f.authHeader = req.Header.Get("Authorization")
	return f.resp, f.err
}

func TestOAuthGateway(t *testing.T) {
	t.Run("ExchangeCode and RefreshAccessToken use stdlib form encoding and Basic auth", func(t *testing.T) {
		expectedBasic := "Basic " + base64.StdEncoding.EncodeToString([]byte("cid:csecret"))
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != expectedBasic {
				t.Errorf("expected Basic auth %q, got %q", expectedBasic, r.Header.Get("Authorization"))
			}
			if r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
				t.Errorf("unexpected Content-Type %q", r.Header.Get("Content-Type"))
			}
			if err := r.ParseForm(); err != nil {
				t.Fatalf("ParseForm: %v", err)
			}
			w.Header().Set("Content-Type", "application/json")
			switch r.Form.Get("grant_type") {
			case "authorization_code":
				if r.Form.Get("code") != "auth-code-1234" {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = fmt.Fprint(w, `{"error":"invalid_grant","error_description":"bad code"}`)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"access_token":       "acc-1",
					"token_type":         "Bearer",
					"expires_in":         3600,
					"refresh_token":      "ref-1",
					"refresh_expires_in": 7776000,
					"membership_id":      "999888",
				})
			case "refresh_token":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"access_token":       "acc-2",
					"token_type":         "Bearer",
					"expires_in":         3600,
					"refresh_token":      "ref-2",
					"refresh_expires_in": 7776000,
					"membership_id":      "999888",
				})
			}
		}))
		defer srv.Close()

		gw := NewOAuthGateway(srv.Client(), nil, "cid", "csecret", WithTokenEndpoint(srv.URL))

		tok, err := gw.ExchangeCode(context.Background(), "auth-code-1234")
		if err != nil {
			t.Fatalf("ExchangeCode failed: %v", err)
		}
		if tok.AccessToken != "acc-1" || tok.RefreshToken != "ref-1" || tok.MembershipID != "999888" {
			t.Fatalf("unexpected exchanged token: %+v", tok)
		}

		if _, err := gw.ExchangeCode(context.Background(), "wrong"); !errors.Is(err, domain.ErrInvalidCredentials) {
			t.Fatalf("expected domain.ErrInvalidCredentials on 400 oauth response, got %v", err)
		}

		refreshed, err := gw.RefreshAccessToken(context.Background(), "ref-1")
		if err != nil {
			t.Fatalf("RefreshAccessToken failed: %v", err)
		}
		if refreshed.AccessToken != "acc-2" {
			t.Fatalf("unexpected refreshed token: %+v", refreshed)
		}
	})

	t.Run("maps user OAuth grant, throttle, and outage responses to sentinel errors without masking client config errors", func(t *testing.T) {
		for _, tc := range []struct {
			name      string
			status    int
			body      string
			want      error
			notTarget error
		}{
			{
				name:   "400 invalid_grant -> ErrInvalidCredentials",
				status: http.StatusBadRequest,
				body:   `{"error":"invalid_grant","error_description":"expired token"}`,
				want:   domain.ErrInvalidCredentials,
			},
			{
				name:   "400 invalid_request -> ErrInvalidCredentials",
				status: http.StatusBadRequest,
				body:   `{"error":"invalid_request","error_description":"missing code"}`,
				want:   domain.ErrInvalidCredentials,
			},
			{
				name:   "401 invalid_grant -> ErrInvalidCredentials",
				status: http.StatusUnauthorized,
				body:   `{"error":"invalid_grant","error_description":"revoked"}`,
				want:   domain.ErrInvalidCredentials,
			},
			{
				name:      "401 invalid_client stays plain error",
				status:    http.StatusUnauthorized,
				body:      `{"error":"invalid_client","error_description":"bad client secret"}`,
				notTarget: domain.ErrInvalidCredentials,
			},
			{
				name:      "400 unauthorized_client stays plain error",
				status:    http.StatusBadRequest,
				body:      `{"error":"unauthorized_client","error_description":"app disabled"}`,
				notTarget: domain.ErrInvalidCredentials,
			},
			{
				name:      "400 unsupported_grant_type stays plain error",
				status:    http.StatusBadRequest,
				body:      `{"error":"unsupported_grant_type","error_description":"bad grant"}`,
				notTarget: domain.ErrInvalidCredentials,
			},
			{
				name:   "429 throttled -> ErrBungieThrottled",
				status: http.StatusTooManyRequests,
				body:   `{"error":"throttled","error_description":"slow down"}`,
				want:   domain.ErrBungieThrottled,
			},
			{
				name:   "503 unavailable -> ErrDestinyUnavailable",
				status: http.StatusServiceUnavailable,
				body:   `{"error":"unavailable","error_description":"maintenance"}`,
				want:   domain.ErrDestinyUnavailable,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(tc.status)
					_, _ = fmt.Fprint(w, tc.body)
				}))
				defer srv.Close()

				gw := NewOAuthGateway(srv.Client(), nil, "cid", "csecret", WithTokenEndpoint(srv.URL))
				_, err := gw.RefreshAccessToken(context.Background(), "ref-1")
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				if tc.want != nil && !errors.Is(err, tc.want) {
					t.Fatalf("expected %v, got %v", tc.want, err)
				}
				if tc.notTarget != nil && errors.Is(err, tc.notTarget) {
					t.Fatalf("expected error NOT to match %v, got %v", tc.notTarget, err)
				}
			})
		}
	})

	t.Run("GetCurrentAccount translates Bungie membership data cleanly", func(t *testing.T) {
		fake := &fakeAuthBungieClient{
			resp: &bungie.UserGetMembershipDataForCurrentUserResponse{
				HTTPResponse: &http.Response{StatusCode: http.StatusOK},
				JSON200: &bungie.UserUserMembershipData{
					ErrorCode: new(int32(1)),
					MembershipData: &bungie.MembershipData{
						PrimaryMembershipId: new("4611686018467484863"),
						BungieNetUser: &bungie.UserGeneralUser{
							MembershipId: new("bnet-1"),
							DisplayName:  new("Guardian"),
							UniqueName:   new("Guardian#1234"),
						},
						DestinyMemberships: &[]bungie.GroupsV2GroupUserInfoCard{
							{
								MembershipId:   new("4611686018467484863"),
								MembershipType: new(int32(3)),
								DisplayName:    new("GuardianSteam"),
							},
						},
					},
				},
			},
		}
		gw := NewOAuthGateway(nil, fake, "cid", "csecret")

		acct, err := gw.GetCurrentAccount(context.Background(), "tok-abc")
		if err != nil {
			t.Fatalf("GetCurrentAccount failed: %v", err)
		}
		if fake.authHeader != "Bearer tok-abc" {
			t.Fatalf("expected Bearer tok-abc header, got %q", fake.authHeader)
		}
		if acct.BungieNetMembershipID != "bnet-1" || acct.PrimaryMembershipID != "4611686018467484863" || len(acct.DestinyMemberships) != 1 {
			t.Fatalf("unexpected BungieAccount: %+v", acct)
		}
	})

	t.Run("GetCurrentAccount maps bearer auth failures to ErrInvalidCredentials but keeps API-key 401s as plain errors", func(t *testing.T) {
		for _, tc := range []struct {
			name        string
			resp        *bungie.UserGetMembershipDataForCurrentUserResponse
			wantInvalid bool
		}{
			{
				name: "HTTP 401 with WebAuthRequired (99)",
				resp: &bungie.UserGetMembershipDataForCurrentUserResponse{
					HTTPResponse: &http.Response{StatusCode: http.StatusUnauthorized},
					Body:         []byte(`{"ErrorCode":99,"ErrorStatus":"WebAuthRequired","Message":"Please sign in"}`),
				},
				wantInvalid: true,
			},
			{
				name: "HTTP 200 envelope with WebAuthRequired (99)",
				resp: &bungie.UserGetMembershipDataForCurrentUserResponse{
					HTTPResponse: &http.Response{StatusCode: http.StatusOK},
					JSON200: &bungie.UserUserMembershipData{
						ErrorCode:   new(int32(99)),
						ErrorStatus: new("WebAuthRequired"),
						Message:     new("Please sign in"),
					},
				},
				wantInvalid: true,
			},
			{
				name: "HTTP 401 with empty body",
				resp: &bungie.UserGetMembershipDataForCurrentUserResponse{
					HTTPResponse: &http.Response{StatusCode: http.StatusUnauthorized},
				},
				wantInvalid: true,
			},
			{
				name: "HTTP 401 with ApiInvalidOrExpiredKey (2101) stays plain error",
				resp: &bungie.UserGetMembershipDataForCurrentUserResponse{
					HTTPResponse: &http.Response{StatusCode: http.StatusUnauthorized},
					Body:         []byte(`{"ErrorCode":2101,"ErrorStatus":"ApiInvalidOrExpiredKey","Message":"Invalid API key"}`),
				},
				wantInvalid: false,
			},
			{
				name: "HTTP 401 with ApiKeyMissingFromRequest (2102) stays plain error",
				resp: &bungie.UserGetMembershipDataForCurrentUserResponse{
					HTTPResponse: &http.Response{StatusCode: http.StatusUnauthorized},
					Body:         []byte(`{"ErrorCode":2102,"ErrorStatus":"ApiKeyMissingFromRequest","Message":"API key missing"}`),
				},
				wantInvalid: false,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				gw := NewOAuthGateway(nil, &fakeAuthBungieClient{resp: tc.resp}, "cid", "csecret")
				_, err := gw.GetCurrentAccount(context.Background(), "tok-abc")
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				if got := errors.Is(err, domain.ErrInvalidCredentials); got != tc.wantInvalid {
					t.Fatalf("errors.Is(err, ErrInvalidCredentials) = %v, want %v (err=%v)", got, tc.wantInvalid, err)
				}
			})
		}
	})
}

func TestBungieErrorCodes_ThrottleClassificationAndNonPGCR404(t *testing.T) {
	t.Run("matches exact Bungie PlatformErrorCodes throttle values and rejects 38 and 39", func(t *testing.T) {
		for _, code := range []int32{31, 35, 36, 37, 51, 54, 55, 56, 57, 1672} {
			if !isThrottleErrorCode(code) {
				t.Errorf("expected PlatformErrorCode %d to be classified as throttle", code)
			}
			err := checkBungieResponse(context.Background(), "test", http.StatusOK, nil, bungieEnvelope{
				ErrorCode: &code,
			})
			if !errors.Is(err, domain.ErrBungieThrottled) {
				t.Errorf("expected ErrorCode %d to map to ErrBungieThrottled, got %v", code, err)
			}
		}

		// 38 = ExternalServiceUnknown, 39 = ValidationWordLengthError
		for _, nonThrottle := range []int32{1, 5, 38, 39, 1653, 1665} {
			if isThrottleErrorCode(nonThrottle) {
				t.Errorf("expected PlatformErrorCode %d NOT to be classified as throttle", nonThrottle)
			}
		}

		var calls39 atomic.Int32
		srv39 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			calls39.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, `{"ErrorCode":39,"ThrottleSeconds":0,"ErrorStatus":"ValidationWordLengthError","Message":"Word too short"}`)
		}))
		defer srv39.Close()

		cli, err := NewClient("test-key", srv39.Client(), WithBaseURL(srv39.URL), WithThrottleRetry(2, 5*time.Millisecond))
		if err != nil {
			t.Fatalf("NewClient failed: %v", err)
		}
		_, err = NewPartyGateway(cli, nil).GetParty(context.Background(), 1001, 3)
		if err == nil || errors.Is(err, domain.ErrBungieThrottled) {
			t.Fatalf("expected non-throttle error for ErrorCode 39, got %v", err)
		}
		if calls39.Load() != 1 {
			t.Fatalf("expected ErrorCode 39 not to be retried, got %d calls", calls39.Load())
		}
	})

	t.Run("generic HTTP 404 on non-PGCR gateway does not return ErrActivityNotFound", func(t *testing.T) {
		srv404 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			_, _ = fmt.Fprint(w, `{"ErrorCode":217,"ErrorStatus":"UserCannotFindRequestedUser","Message":"Not found"}`)
		}))
		defer srv404.Close()

		cli, err := NewClient("test-key", srv404.Client(), WithBaseURL(srv404.URL))
		if err != nil {
			t.Fatalf("NewClient failed: %v", err)
		}
		_, err = NewPartyGateway(cli, nil).GetParty(context.Background(), 1001, 3)
		if err == nil {
			t.Fatal("expected error on 404 response")
		}
		if errors.Is(err, domain.ErrActivityNotFound) {
			t.Fatalf("expected non-PGCR 404 NOT to map to ErrActivityNotFound, got %v", err)
		}
	})

	t.Run("HTTP 401 API-key error on non-OAuth gateway does not return ErrInvalidCredentials", func(t *testing.T) {
		srv401 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = fmt.Fprint(w, `{"ErrorCode":2101,"ErrorStatus":"ApiInvalidOrExpiredKey","Message":"Invalid API key"}`)
		}))
		defer srv401.Close()

		cli, err := NewClient("bad-key", srv401.Client(), WithBaseURL(srv401.URL))
		if err != nil {
			t.Fatalf("NewClient failed: %v", err)
		}
		_, err = NewPartyGateway(cli, nil).GetParty(context.Background(), 1001, 3)
		if err == nil {
			t.Fatal("expected error on 401 API-key response")
		}
		if errors.Is(err, domain.ErrInvalidCredentials) {
			t.Fatalf("expected API-key 401 NOT to map to ErrInvalidCredentials, got %v", err)
		}
	})

	t.Run("healthy 200 OK fast-path handles large trailing envelope and does not confuse ErrorCode 1672 with 1", func(t *testing.T) {
		padding := make([]byte, 64*1024)
		for i := range padding {
			padding[i] = 'a'
		}
		largeHealthy := []byte(fmt.Sprintf(
			`{"Response":{"blob":"%s"},"ErrorCode":1,"ThrottleSeconds":0,"ErrorStatus":"Success","Message":"Ok"}`,
			string(padding),
		))
		if !isHealthySuccessEnvelope(largeHealthy) {
			t.Fatal("expected large healthy trailing-envelope response to match fast-path")
		}
		if isHealthySuccessEnvelope([]byte(`{"ErrorCode":1672,"ThrottleSeconds":0}`)) {
			t.Fatal("expected ErrorCode 1672 NOT to match ErrorCode 1 fast-path")
		}
		if isHealthySuccessEnvelope([]byte(`{"ErrorCode":1,"ThrottleSeconds":2}`)) {
			t.Fatal("expected positive ThrottleSeconds NOT to match healthy fast-path")
		}

		var calls1672 atomic.Int32
		srv1672 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			n := calls1672.Add(1)
			w.Header().Set("Content-Type", "application/json")
			if n == 1 {
				_, _ = fmt.Fprint(w, `{"ErrorCode":1672,"ThrottleSeconds":0,"ErrorStatus":"DestinyThrottledByGameServer"}`)
				return
			}
			_, _ = fmt.Fprint(w, `{"Response":{"profileTransitoryData":{"data":{"partyMembers":[{"membershipId":"77"}]}}},"ErrorCode":1,"ThrottleSeconds":0}`)
		}))
		defer srv1672.Close()

		cli, err := NewClient("test-key", srv1672.Client(), WithBaseURL(srv1672.URL), WithThrottleRetry(1, 5*time.Millisecond))
		if err != nil {
			t.Fatalf("NewClient failed: %v", err)
		}
		snap, err := NewPartyGateway(cli, nil).GetParty(context.Background(), 1001, 3)
		if err != nil || len(snap.MembershipIDs) != 1 || snap.MembershipIDs[0] != "77" || calls1672.Load() != 2 {
			t.Fatalf("expected ErrorCode 1672 retry to succeed on attempt 2, got ids=%v calls=%d err=%v", snap.MembershipIDs, calls1672.Load(), err)
		}
	})

	t.Run("HTTP 429 without Retry-After header honors JSON body ThrottleSeconds before retrying", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var attempts atomic.Int32
			var firstAttemptAt time.Time
			var secondAttemptDelay time.Duration

			fakeRT := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				n := attempts.Add(1)
				if n == 1 {
					firstAttemptAt = time.Now()
					return &http.Response{
						StatusCode: http.StatusTooManyRequests,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(bytes.NewBufferString(`{"ErrorCode":36,"ThrottleSeconds":1,"ErrorStatus":"ThrottleLimitExceededMomentarily"}`)),
						Request:    req,
					}, nil
				}
				secondAttemptDelay = time.Since(firstAttemptAt)
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewBufferString(`{"ErrorCode":1,"Response":{"profileTransitoryData":{"data":{"partyMembers":[{"membershipId":"42"}]}}}}`)),
					Request:    req,
				}, nil
			})

			cli, err := NewClient(
				"test-key",
				&http.Client{Transport: fakeRT},
				WithBaseURL("http://bungie.test"),
				WithThrottleRetry(2, 2*time.Second),
			)
			if err != nil {
				t.Fatalf("NewClient failed: %v", err)
			}

			snap, err := NewPartyGateway(cli, nil).GetParty(t.Context(), 1001, 3)
			if err != nil {
				t.Fatalf("expected 429 body ThrottleSeconds retry to succeed, got %v", err)
			}
			if len(snap.MembershipIDs) != 1 || snap.MembershipIDs[0] != "42" || attempts.Load() != 2 {
				t.Fatalf("unexpected snap=%+v attempts=%d", snap, attempts.Load())
			}
			if secondAttemptDelay != time.Second {
				t.Fatalf("expected retry to wait exact 1s from body ThrottleSeconds, got %v", secondAttemptDelay)
			}
		})
	})
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestMembershipDataMarathonMembershipID(t *testing.T) {
	tests := []struct {
		name    string
		payload string
		want    string
		wantNil bool
		wantErr bool
	}{
		{
			name:    "quoted string id",
			payload: `{"Response":{"primaryMembershipId":"4611686018467484863","marathonMembershipId":"4611686018467484864"}}`,
			want:    "4611686018467484864",
		},
		{
			name:    "json integer id",
			payload: `{"Response":{"primaryMembershipId":"4611686018467484863","marathonMembershipId":4611686018467484864}}`,
			want:    "4611686018467484864",
		},
		{
			name:    "null id",
			payload: `{"Response":{"primaryMembershipId":"4611686018467484863","marathonMembershipId":null}}`,
			wantNil: true,
		},
		{
			name:    "omitted id",
			payload: `{"Response":{"primaryMembershipId":"4611686018467484863"}}`,
			wantNil: true,
		},
		{
			name:    "invalid object",
			payload: `{"Response":{"marathonMembershipId":{}}}`,
			wantErr: true,
		},
		{
			name:    "invalid boolean",
			payload: `{"Response":{"marathonMembershipId":true}}`,
			wantErr: true,
		},
		{
			name:    "invalid float",
			payload: `{"Response":{"marathonMembershipId":12.34}}`,
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var parsed bungie.UserUserMembershipData
			err := json.Unmarshal([]byte(tc.payload), &parsed)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %s, got nil", tc.payload)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected unmarshal error for %s: %v", tc.payload, err)
			}
			if parsed.MembershipData == nil {
				t.Fatal("expected non-nil MembershipData")
			}
			got := parsed.MembershipData.MarathonMembershipId
			if tc.wantNil {
				if got != nil {
					t.Fatalf("expected nil MarathonMembershipId, got %q", *got)
				}
				return
			}
			if got == nil || string(*got) != tc.want {
				t.Fatalf("expected MarathonMembershipId=%q, got %v", tc.want, got)
			}
		})
	}
}
