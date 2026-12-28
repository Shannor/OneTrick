package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	httpadapter "oneTrick/adapters/driving/http"
	"oneTrick/api"
	"oneTrick/core/domain"
	coresession "oneTrick/core/session"
	"oneTrick/core/snapshot"
	"oneTrick/core/stats"
	"oneTrick/logger"
	"oneTrick/validator"

	clog "github.com/Shannor/canonical-logger"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/gin-gonic/gin"
	ginmiddleware "github.com/oapi-codegen/gin-middleware"
)

type snapshotReadWriteStub struct {
	*mockSnapshotHandlerService
	getErr  error
	saveErr error
}

func (s snapshotReadWriteStub) Get(_ context.Context, id string) (domain.CharacterSnapshot, error) {
	if s.getErr != nil {
		return domain.CharacterSnapshot{}, s.getErr
	}
	if id == "missing" {
		return domain.CharacterSnapshot{}, fmt.Errorf("load snapshot: %w", snapshot.ErrNotFound)
	}
	return domain.CharacterSnapshot{ID: id}, nil
}

func (s snapshotReadWriteStub) Save(context.Context, string, string, string) (domain.CharacterSnapshot, error) {
	return domain.CharacterSnapshot{}, s.saveErr
}

func TestRouterReturnsTypedHandlerErrors(t *testing.T) {
	unavailable := errors.New("store unavailable")
	missingSession := fmt.Errorf("load session: %w", coresession.ErrNotFound)
	sessions := &mockSessionCompleteService{
		mockSessionService: mockSessionService{listErr: unavailable},
		getErr:             missingSession,
		completeErr:        missingSession,
		updateErr:          missingSession,
	}
	server := Server{
		AuthWorkflow: &mockAuthWorkflow{
			verifyUser: domain.User{ID: "user-1", PrimaryMembershipID: "123"},
		},
		SessionService:            sessions,
		SessionCompletionWorkflow: sessions,
		StatsService: &mockStatsService{
			bestErr:              stats.ErrCharacterIDRequired,
			snapshotsErr:         stats.ErrCharacterIDRequired,
			featuredErr:          unavailable,
			emptySimilarTargetID: "empty",
		},
		SnapshotService: snapshotReadWriteStub{
			mockSnapshotHandlerService: &mockSnapshotHandlerService{backfillErr: unavailable},
			saveErr:                    fmt.Errorf("resolve membership: %w", domain.ErrUserNotFound),
		},
		FireteamService: &mockFireteamService{err: fmt.Errorf("load party: %w", domain.ErrPrivateProfile)},
		CompFinalizationWorkflow: &mockCompSessionService{
			finalizeErrors: map[string]error{
				"missing": missingSession,
				"active":  fmt.Errorf("active session: %w", coresession.ErrSessionNotCompleted),
				"broken":  unavailable,
			},
		},
		InternalAPIKey: "test-key",
	}

	tests := []struct {
		name, method, path, body string
		want                     int
	}{
		{"list sessions", "GET", "/sessions?count=1&page=0", "", 500},
		{"list user sessions", "GET", "/users/user-1/sessions?characterId=char-1&count=1&page=0", "", 500},
		{"complete missing session", "PUT", "/sessions/missing/complete", `{"characterId":"char-1","completedAt":"2026-11-24T12:00:00Z"}`, 404},
		{"read missing session on completion", "PUT", "/sessions/missing/complete", `{"characterId":"char-1"}`, 404},
		{"update missing session", "PUT", "/sessions/missing", `{"name":"New name"}`, 404},
		{"get snapshot", "GET", "/snapshots/found", "", 200},
		{"get missing snapshot", "GET", "/snapshots/missing", "", 404},
		{"get similar snapshots with empty result", "GET", "/snapshots/empty/similar", "", 404},
		{"create snapshot for missing user", "POST", "/snapshots", `{"characterId":"char-1"}`, 404},
		{"rejected snapshot query", "GET", "/snapshots?userId=user-1&characterId=char-1&minimumGames=5&gameMode=quickplay", "", 400},
		{"rejected loadout ranking query", "GET", "/metrics/best-performing-loadouts?userId=user-1&characterId=char-1", "", 400},
		{"featured loadouts store unavailable", "GET", "/metrics/featured-loadouts", "", 500},
		{"private fireteam", "GET", "/fireteam", "", 403},
		{"missing session in finalization batch", "POST", "/internal/sessions/finalize-comp", `{"sessionIds":["missing"]}`, 404},
		{"missing and active sessions in finalization batch", "POST", "/internal/sessions/finalize-comp", `{"sessionIds":["missing","active"]}`, 400},
		{"storage failure in finalization batch", "POST", "/internal/sessions/finalize-comp", `{"sessionIds":["missing","active","broken"]}`, 500},
		{"snapshot backfill store unavailable", "POST", "/admin/backfill-snapshot-base-info", "", 500},
	}

	router := newHandlerTestRouter(t, server)

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			request := httptest.NewRequest(tt.method, tt.path, strings.NewReader(tt.body))
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("Authorization", "Bearer token")
			request.Header.Set("X-User-ID", "user-1")
			request.Header.Set("X-Membership-ID", "123")
			request.Header.Set("X-Internal-API-Key", "test-key")
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)
			if response.Code != tt.want {
				t.Fatalf("expected status %d, got %d: %s", tt.want, response.Code, response.Body)
			}
			if tt.want == http.StatusOK {
				var result api.CharacterSnapshot
				if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || result.ID != "found" {
					t.Fatalf("expected snapshot found, got %+v (error: %v)", result, err)
				}
				return
			}
			var failure api.OneTrickError
			if err := json.Unmarshal(response.Body.Bytes(), &failure); err != nil || failure.Message == "" || failure.Status == "" {
				t.Fatalf("expected OneTrickError, got %s (error: %v)", response.Body, err)
			}
		})
	}
}

func newHandlerTestRouter(t *testing.T, server Server) *gin.Engine {
	t.Helper()
	swagger, err := api.GetSwagger()
	if err != nil {
		t.Fatal(err)
	}
	swagger.Servers = nil
	router := gin.New()
	router.ContextWithFallback = true
	router.Use(logger.CanonicalLogger())
	router.Use(ginmiddleware.OapiRequestValidatorWithOptions(swagger, &ginmiddleware.Options{
		ErrorHandler: httpadapter.GinValidationErrorHandler,
		Options:      openapi3filter.Options{AuthenticationFunc: validator.Authenticate},
	}))
	h := api.NewStrictHandler(server, []api.StrictMiddlewareFunc{logger.GinStrictMiddleware[api.StrictHandlerFunc]})
	api.RegisterHandlersWithOptions(router, h, api.GinServerOptions{ErrorHandler: httpadapter.GinParamErrorHandler})
	return router
}

func TestRouterDoesNotRegisterLegacyAggregateRoutes(t *testing.T) {
	router := newHandlerTestRouter(t, Server{})
	for _, path := range []string{"/sessions/example/aggregates", "/snapshots/example/aggregates"} {
		t.Run(path, func(t *testing.T) {
			response := httptest.NewRecorder()
			router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
			if response.Code != http.StatusNotFound {
				t.Fatalf("GET %s returned %d, want 404", path, response.Code)
			}
		})
	}
}

func TestRouterRedactsInternalErrorsAndReportsActivityThrottle(t *testing.T) {
	cause := errors.New("rpc failure in internal backend projects/private/databases/default")
	sessions := &mockSessionCompleteService{
		mockSessionService: mockSessionService{listErr: cause},
		completeErr:        cause,
		updateErr:          cause,
	}
	router := newHandlerTestRouter(t, Server{
		AuthWorkflow: &mockAuthWorkflow{
			verifyUser: domain.User{ID: "user-1", PrimaryMembershipID: "123"},
		},
		SessionService:            sessions,
		SessionCompletionWorkflow: sessions,
		SnapshotService: snapshotReadWriteStub{
			mockSnapshotHandlerService: &mockSnapshotHandlerService{backfillErr: cause},
			getErr:                     cause,
			saveErr:                    cause,
		},
		AggregateService: &mockAggregateService{backfillErr: cause},
		StatsService:     &mockStatsService{snapshotsErr: cause, bestErr: cause},
		FireteamService:  &mockFireteamService{err: cause},
		ActivityService:  &mockActivityService{err: fmt.Errorf("fetch carnage report: %w", domain.ErrBungieThrottled)},
	})
	tests := []struct {
		method, path, body string
	}{
		{"GET", "/snapshots/example", ""},
		{"POST", "/snapshots", `{"characterId":"char-1"}`},
		{"GET", "/snapshots?userId=user-1&characterId=char-1", ""},
		{"GET", "/metrics/best-performing-loadouts?userId=user-1&characterId=char-1", ""},
		{"GET", "/sessions?count=1&page=0", ""},
		{"GET", "/users/user-1/sessions?characterId=char-1&count=1&page=0", ""},
		{"PUT", "/sessions/example", `{"name":"New name"}`},
		{"PUT", "/sessions/example/complete", `{"characterId":"char-1","completedAt":"2026-11-24T12:00:00Z"}`},
		{"GET", "/fireteam", ""},
		{"POST", "/admin/backfill-aggregate-data", ""},
		{"POST", "/admin/backfill-snapshot-base-info", ""},
	}

	serve := func(t *testing.T, method, path, body string, logs *bytes.Buffer) *httptest.ResponseRecorder {
		t.Helper()
		ctx := clog.NewContextWithLogger(t.Context(), slog.New(slog.NewJSONHandler(logs, nil)))
		req := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer token")
		req.Header.Set("X-User-ID", "user-1")
		req.Header.Set("X-Membership-ID", "123")
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		return res
	}

	for _, tt := range tests {
		t.Run(tt.method+" "+tt.path, func(t *testing.T) {
			var logs bytes.Buffer
			res := serve(t, tt.method, tt.path, tt.body, &logs)
			var failure api.OneTrickError
			err := json.Unmarshal(res.Body.Bytes(), &failure)
			if res.Code != http.StatusInternalServerError || err != nil ||
				failure.Status != api.ErrInternalSystemDown || failure.Message != "Internal server error" {
				t.Fatalf("expected public 500, got %d %s (decode error: %v)", res.Code, res.Body, err)
			}
			var event struct {
				Response struct {
					Cause string `json:"cause"`
				} `json:"response"`
			}
			if err := json.Unmarshal(logs.Bytes(), &event); err != nil || event.Response.Cause != cause.Error() {
				t.Fatalf("expected internal cause in canonical log, got %s (decode error: %v)", &logs, err)
			}
		})
	}

	t.Run("Bungie throttles activity detail", func(t *testing.T) {
		var logs bytes.Buffer
		res := serve(t, http.MethodGet, "/activities/123456", "", &logs)
		var failure api.OneTrickError
		err := json.Unmarshal(res.Body.Bytes(), &failure)
		if res.Code != http.StatusServiceUnavailable || err != nil || failure.Status != api.ErrDestinyServerDown {
			t.Fatalf("expected typed 503 for throttle, got %d %s (decode error: %v)", res.Code, res.Body, err)
		}
	})
}

func TestRouterUpdateSessionMissingNameReturnsTypedBadRequest(t *testing.T) {
	sessions := &mockSessionCompleteService{}
	router := newHandlerTestRouter(t, Server{SessionService: sessions})
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPut, "/sessions/example",
		strings.NewReader(`{"description":"Missing session name"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-User-ID", "user-1")
	req.Header.Set("X-Membership-ID", "123")
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, req)

	res, err := api.ParseUpdateSessionClientResponse(recorder.Result())
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode() != http.StatusBadRequest || res.JSON400 == nil ||
		res.JSON400.Status != api.ErrUnknownError || !strings.Contains(res.JSON400.Message, "name") {
		t.Fatalf("expected typed 400 identifying missing name, got %d %s", res.StatusCode(), res.Body)
	}
	if sessions.updateCalls.Load() != 0 {
		t.Fatal("validation must reject the request before the session service runs")
	}
}

func TestRouterUpdateSessionDuplicateUserIDReturnsTypedBadRequest(t *testing.T) {
	sessions := &mockSessionCompleteService{}
	router := newHandlerTestRouter(t, Server{SessionService: sessions})
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPut, "/sessions/example",
		strings.NewReader(`{"name":"New session name"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Add("X-User-ID", "user-1")
	req.Header.Add("X-User-ID", "user-2")
	req.Header.Set("X-Membership-ID", "123")
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, req)

	res, err := api.ParseUpdateSessionClientResponse(recorder.Result())
	if err != nil {
		t.Fatal(err)
	}
	const message = "Expected one value for X-User-ID, got 2"
	if res.StatusCode() != http.StatusBadRequest || res.JSON400 == nil ||
		res.JSON400.Status != api.ErrUnknownError || res.JSON400.Message != message {
		t.Fatalf("expected typed 400 for duplicate header, got %d %s", res.StatusCode(), res.Body)
	}
	var legacy struct {
		Message string `json:"msg"`
	}
	if err := json.Unmarshal(res.Body, &legacy); err != nil || legacy.Message != message {
		t.Fatalf("expected legacy msg in binder response, got %s (decode error: %v)", res.Body, err)
	}
	if sessions.updateCalls.Load() != 0 {
		t.Fatal("the binder must reject the request before the session service runs")
	}
}

func TestHandlerRequestGuards(t *testing.T) {
	ctx := t.Context()
	server := Server{InternalAPIKey: "test-key"}
	check := func(t *testing.T, want int, response any, err error) {
		t.Helper()
		if got, ok := logger.ResponseStatus(response); !ok || got != want || err != nil {
			t.Fatalf("expected typed %d, got %T (error: %v)", want, response, err)
		}
	}
	t.Run("missing bodies", func(t *testing.T) {
		fireteam, err := server.StartFireteamSessions(ctx, api.StartFireteamSessionsRequestObject{})
		check(t, http.StatusBadRequest, fireteam, err)
		start, err := server.StartSession(ctx, api.StartSessionRequestObject{})
		check(t, http.StatusBadRequest, start, err)
		startUser, err := server.StartUserSession(ctx, api.StartUserSessionRequestObject{})
		check(t, http.StatusBadRequest, startUser, err)
		create, err := server.CreateSnapshot(ctx, api.CreateSnapshotRequestObject{})
		check(t, http.StatusBadRequest, create, err)
		merge, err := server.MergeSnapshots(ctx, api.MergeSnapshotsRequestObject{SnapshotID: "target"})
		check(t, http.StatusBadRequest, merge, err)
		search, err := server.Search(ctx, api.SearchRequestObject{})
		check(t, http.StatusBadRequest, search, err)
		finalize, err := server.FinalizeSessionsComp(ctx, api.FinalizeSessionsCompRequestObject{
			Params: api.FinalizeSessionsCompParams{XInternalAPIKey: new("test-key")},
		})
		check(t, http.StatusBadRequest, finalize, err)
	})
	t.Run("missing merge target", func(t *testing.T) {
		response, err := server.MergeSnapshots(ctx, api.MergeSnapshotsRequestObject{Body: &api.MergeSnapshotsJSONRequestBody{}})
		check(t, http.StatusBadRequest, response, err)
	})
	t.Run("missing similar snapshot target", func(t *testing.T) {
		response, err := server.GetSimilarSnapshots(ctx, api.GetSimilarSnapshotsRequestObject{})
		check(t, http.StatusNotFound, response, err)
	})
}

func TestSetSnapshotFocusRouterContract(t *testing.T) {
	focusedAt := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	t.Run("missing Authorization bearer header returns 401", func(t *testing.T) {
		router := newHandlerTestRouter(t, Server{
			AuthWorkflow:    &mockAuthWorkflow{verifyUser: domain.User{ID: "user-1"}},
			SnapshotService: &mockSnapshotMergeAndGetService{},
		})
		req := httptest.NewRequest(http.MethodPut, "/snapshots/snap-1/focus", strings.NewReader(`{"isFocused":true}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-User-ID", "user-1")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 when bearer Authorization is missing, got %d: %s", rec.Code, rec.Body)
		}
	})

	t.Run("missing isFocused field in JSON body returns 400", func(t *testing.T) {
		router := newHandlerTestRouter(t, Server{
			AuthWorkflow:    &mockAuthWorkflow{verifyUser: domain.User{ID: "user-1"}},
			SnapshotService: &mockSnapshotMergeAndGetService{},
		})
		for _, payload := range []string{`{}`, `{"focused":true}`} {
			req := httptest.NewRequest(http.MethodPut, "/snapshots/snap-1/focus", strings.NewReader(payload))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer valid-token")
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("payload %s: expected 400, got %d: %s", payload, rec.Code, rec.Body)
			}
		}
	})

	t.Run("valid bearer request returns 200 JSON with isFocused and focusedAt", func(t *testing.T) {
		authMock := &mockAuthWorkflow{verifyUser: domain.User{ID: "user-1"}}
		snapMock := &mockSnapshotMergeAndGetService{
			focusResp: domain.CharacterSnapshot{
				ID:          "snap-1",
				Name:        "Focus Build",
				UserID:      "user-1",
				CharacterID: "char-1",
				Hash:        "hash-1",
				CreatedAt:   focusedAt,
				UpdatedAt:   focusedAt,
				IsFocused:   true,
				FocusedAt:   new(focusedAt),
			},
		}
		router := newHandlerTestRouter(t, Server{AuthWorkflow: authMock, SnapshotService: snapMock})
		req := httptest.NewRequest(http.MethodPut, "/snapshots/snap-1/focus", strings.NewReader(`{"isFocused":true}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer valid-token")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body)
		}
		if authMock.capturedAccessTok != "valid-token" || snapMock.capturedUserID != "user-1" {
			t.Fatalf("expected verified principal user-1 from bearer token, got tok=%q user=%q", authMock.capturedAccessTok, snapMock.capturedUserID)
		}
		var payload api.CharacterSnapshot
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatalf("decode response failed: %v", err)
		}
		if !payload.IsFocused || payload.FocusedAt == nil || !payload.FocusedAt.Equal(focusedAt) {
			t.Fatalf("expected focused payload, got %+v", payload)
		}
	})

	t.Run("ownership error returns 403", func(t *testing.T) {
		router := newHandlerTestRouter(t, Server{
			AuthWorkflow:    &mockAuthWorkflow{verifyUser: domain.User{ID: "other-user"}},
			SnapshotService: &mockSnapshotMergeAndGetService{focusErr: snapshot.ErrUnauthorized},
		})
		req := httptest.NewRequest(http.MethodPut, "/snapshots/snap-1/focus", strings.NewReader(`{"isFocused":true}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer other-token")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403, got %d: %s", rec.Code, rec.Body)
		}
	})
}

func TestGetMergedLoadoutsHandlerAndSnapshotsMergedGroupCount(t *testing.T) {
	t.Run("missing bearer token returns 401", func(t *testing.T) {
		router := newHandlerTestRouter(t, Server{
			AuthWorkflow: &mockAuthWorkflow{verifyUser: domain.User{ID: "user-1"}},
			StatsService: &mockStatsService{},
		})
		req := httptest.NewRequest(http.MethodGet, "/users/user-1/characters/12345/merged-loadouts", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401, got %d: %s", rec.Code, rec.Body)
		}
	})

	t.Run("non-owner returns 403", func(t *testing.T) {
		router := newHandlerTestRouter(t, Server{
			AuthWorkflow: &mockAuthWorkflow{verifyUser: domain.User{ID: "other-user"}},
			StatsService: &mockStatsService{mergedLoadoutsErr: stats.ErrMergedLoadoutsForbidden},
		})
		req := httptest.NewRequest(http.MethodGet, "/users/user-1/characters/12345/merged-loadouts", nil)
		req.Header.Set("Authorization", "Bearer other-token")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403, got %d: %s", rec.Code, rec.Body)
		}
	})

	t.Run("owner receives 200 with private no-store header", func(t *testing.T) {
		mergedAt := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
		router := newHandlerTestRouter(t, Server{
			AuthWorkflow: &mockAuthWorkflow{verifyUser: domain.User{ID: "user-1"}},
			StatsService: &mockStatsService{
				mergedLoadoutsRes: stats.MergedLoadoutsResult{
					Groups: []stats.MergedLoadoutGroup{
						{
							Primary:                domain.CharacterSnapshot{ID: "snap-b", UserID: "user-1", CharacterID: "12345", Loadout: domain.Loadout{}},
							PrimaryLifetimeMatches: 2,
							TotalBoundMatches:      5,
							HasPostMergeActivity:   true,
							HasOutpacingSource:     true,
							Sources: []stats.MergedLoadoutSource{
								{
									Snapshot:                domain.CharacterSnapshot{ID: "snap-a", UserID: "user-1", CharacterID: "12345", Loadout: domain.Loadout{}},
									MergedAt:                new(mergedAt),
									SourcePostMergeMatches:  3,
									PrimaryPostMergeMatches: 1,
									OutpacingPrimary:        true,
									SourceLifetimeMatches:   3,
									PrimaryLifetimeMatches:  2,
								},
							},
						},
					},
				},
			},
		})
		req := httptest.NewRequest(http.MethodGet, "/users/user-1/characters/12345/merged-loadouts", nil)
		req.Header.Set("Authorization", "Bearer valid-token")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body)
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "private, no-store" {
			t.Fatalf("Cache-Control = %q, want private, no-store", cc)
		}
		var payload api.MergedLoadoutsResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatalf("decode response failed: %v", err)
		}
		if len(payload.Groups) != 1 || payload.Groups[0].Primary.ID != "snap-b" || !payload.Groups[0].HasOutpacingSource {
			t.Fatalf("unexpected payload: %+v", payload)
		}
	})

	t.Run("GET /snapshots includes mergedGroupCount", func(t *testing.T) {
		router := newHandlerTestRouter(t, Server{
			StatsService: &mockStatsService{mergedGroupCount: 2},
		})
		req := httptest.NewRequest(http.MethodGet, "/snapshots?userId=user-1&characterId=12345", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body)
		}
		var body struct {
			MergedGroupCount *int `json:"mergedGroupCount"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode response failed: %v", err)
		}
		if body.MergedGroupCount == nil || *body.MergedGroupCount != 2 {
			t.Fatalf("mergedGroupCount = %v, want 2", body.MergedGroupCount)
		}
	})
}
