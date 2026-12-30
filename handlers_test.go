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
	"slices"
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

type snapshotBatchFakeStore struct {
	snapshot.Store
	docs map[string]domain.SnapshotWithMeta
}

func (s *snapshotBatchFakeStore) GetWithMeta(_ context.Context, id string) (domain.SnapshotWithMeta, error) {
	doc, ok := s.docs[id]
	if !ok {
		return domain.SnapshotWithMeta{}, snapshot.ErrNotFound
	}
	return doc, nil
}

func (s *snapshotBatchFakeStore) GetByIDsWithMeta(_ context.Context, ids []string) ([]domain.SnapshotWithMeta, error) {
	docs := make([]domain.SnapshotWithMeta, 0, len(ids))
	for _, id := range ids {
		if doc, ok := s.docs[id]; ok {
			docs = append(docs, doc)
		}
	}
	return docs, nil
}

func (s *snapshotBatchFakeStore) ApplyMakePrimaryBatch(_ context.Context, batch snapshot.MakePrimaryBatchWrite) error {
	if err := batch.Validate(); err != nil {
		return err
	}
	promoted := s.docs[batch.NewPrimaryID]
	promoted.Snapshot.MergedIntoID = ""
	promoted.Snapshot.MergedAt = nil
	promoted.Snapshot.MergedFromIDs = batch.MergedFromIDs
	promoted.Snapshot.IsFocused = batch.TransferFocus
	promoted.Snapshot.FocusedAt = batch.FocusedAt
	promoted.Snapshot.UpdatedAt = batch.UpdatedAt
	s.docs[batch.NewPrimaryID] = promoted

	former := s.docs[batch.OldPrimaryID]
	former.Snapshot.MergedIntoID = batch.NewPrimaryID
	former.Snapshot.MergedAt = new(batch.UpdatedAt)
	former.Snapshot.MergedFromIDs = nil
	former.Snapshot.IsFocused = false
	former.Snapshot.FocusedAt = nil
	former.Snapshot.UpdatedAt = batch.UpdatedAt
	s.docs[batch.OldPrimaryID] = former

	for _, sibling := range batch.Siblings {
		doc := s.docs[sibling.ID]
		doc.Snapshot.MergedIntoID = batch.NewPrimaryID
		doc.Snapshot.UpdatedAt = batch.UpdatedAt
		s.docs[sibling.ID] = doc
	}
	return nil
}

func (s *snapshotBatchFakeStore) ApplyRestoreBatch(_ context.Context, batch snapshot.RestoreBatchWrite) error {
	src := s.docs[batch.SourceID]
	src.Snapshot.MergedIntoID = ""
	src.Snapshot.MergedAt = nil
	src.Snapshot.UpdatedAt = batch.UpdatedAt
	s.docs[batch.SourceID] = src
	for _, tgt := range batch.Targets {
		doc := s.docs[tgt.ID]
		doc.Snapshot.MergedFromIDs = tgt.MergedFromIDs
		doc.Snapshot.UpdatedAt = batch.UpdatedAt
		s.docs[tgt.ID] = doc
	}
	return nil
}

type snapshotLinkUpdaterStub struct {
	snapshot.AggregateLinkUpdater
	calls int
	err   error
}

func (f *snapshotLinkUpdaterStub) RestoreSnapshotLinks(_ context.Context, _, _ string) (int, error) {
	f.calls++
	return 0, f.err
}

func (f *snapshotLinkUpdaterStub) RebindSnapshotLinksForMakePrimary(_ context.Context, _, _, _ string) (int, error) {
	f.calls++
	return 0, f.err
}

func TestRestoreSnapshotRouterContract(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)

	t.Run("missing Authorization bearer header returns 401", func(t *testing.T) {
		snapMock := &mockSnapshotMergeAndGetService{}
		router := newHandlerTestRouter(t, Server{
			AuthWorkflow:    &mockAuthWorkflow{verifyUser: domain.User{ID: "user-1"}},
			SnapshotService: snapMock,
		})
		req := httptest.NewRequest(http.MethodPost, "/snapshots/snap-a/restore", nil)
		req.Header.Set("X-User-ID", "user-1")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized || snapMock.capturedTarget != "" {
			t.Fatalf("expected 401 without calling Restore, got code=%d target=%q body=%s", rec.Code, snapMock.capturedTarget, rec.Body)
		}
	})

	t.Run("rejected bearer token returns 401 without calling Restore", func(t *testing.T) {
		snapMock := &mockSnapshotMergeAndGetService{}
		router := newHandlerTestRouter(t, Server{
			AuthWorkflow:    &mockAuthWorkflow{verifyErr: domain.ErrInvalidCredentials},
			SnapshotService: snapMock,
		})
		req := httptest.NewRequest(http.MethodPost, "/snapshots/snap-a/restore", nil)
		req.Header.Set("Authorization", "Bearer bad-token")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized || snapMock.capturedTarget != "" {
			t.Fatalf("expected 401 without calling Restore, got code=%d target=%q body=%s", rec.Code, snapMock.capturedTarget, rec.Body)
		}
	})

	t.Run("unregistered bearer principal returns 404 user not found without calling Restore", func(t *testing.T) {
		snapMock := &mockSnapshotMergeAndGetService{}
		router := newHandlerTestRouter(t, Server{
			AuthWorkflow:    &mockAuthWorkflow{verifyErr: domain.ErrUserNotFound},
			SnapshotService: snapMock,
		})
		req := httptest.NewRequest(http.MethodPost, "/snapshots/snap-a/restore", nil)
		req.Header.Set("Authorization", "Bearer valid-token")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound || snapMock.capturedTarget != "" {
			t.Fatalf("expected 404 without calling Restore, got code=%d target=%q body=%s", rec.Code, snapMock.capturedTarget, rec.Body)
		}
		var payload api.OneTrickError
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatalf("decode response failed: %v", err)
		}
		if payload.Message != "user not found" {
			t.Fatalf("expected message %q, got %q", "user not found", payload.Message)
		}
	})

	t.Run("nil AuthWorkflow returns 500 without panicking or calling Restore", func(t *testing.T) {
		snapMock := &mockSnapshotMergeAndGetService{}
		router := newHandlerTestRouter(t, Server{
			SnapshotService: snapMock,
		})
		req := httptest.NewRequest(http.MethodPost, "/snapshots/snap-a/restore", nil)
		req.Header.Set("Authorization", "Bearer valid-token")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusInternalServerError || snapMock.capturedTarget != "" {
			t.Fatalf("expected 500 without calling Restore, got code=%d target=%q body=%s", rec.Code, snapMock.capturedTarget, rec.Body)
		}
	})

	t.Run("valid bearer request returns 200 JSON with cleared archive fields", func(t *testing.T) {
		authMock := &mockAuthWorkflow{verifyUser: domain.User{ID: "user-1"}}
		snapMock := &mockSnapshotMergeAndGetService{
			restoreResp: domain.CharacterSnapshot{
				ID:          "snap-a",
				Name:        "Restored Build",
				UserID:      "user-1",
				CharacterID: "char-1",
				Hash:        "hash-a",
				CreatedAt:   now,
				UpdatedAt:   now,
			},
		}
		router := newHandlerTestRouter(t, Server{AuthWorkflow: authMock, SnapshotService: snapMock})
		req := httptest.NewRequest(http.MethodPost, "/snapshots/snap-a/restore", nil)
		req.Header.Set("Authorization", "Bearer valid-token")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body)
		}
		if authMock.capturedAccessTok != "valid-token" || snapMock.capturedUserID != "user-1" || snapMock.capturedTarget != "snap-a" {
			t.Fatalf("unexpected handler call: tok=%q user=%q target=%q", authMock.capturedAccessTok, snapMock.capturedUserID, snapMock.capturedTarget)
		}
		var payload api.CharacterSnapshot
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatalf("decode response failed: %v", err)
		}
		if payload.ID != "snap-a" || payload.MergedIntoID != nil || payload.MergedAt != nil {
			t.Fatalf("expected restored active snapshot payload, got %+v", payload)
		}
	})

	t.Run("error mappings return 400, 403, and 404", func(t *testing.T) {
		cases := []struct {
			name     string
			err      error
			wantCode int
		}{
			{name: "not archived", err: fmt.Errorf("%w: snapshot is not merged", snapshot.ErrInvalidRestore), wantCode: http.StatusBadRequest},
			{name: "non-owner", err: snapshot.ErrUnauthorized, wantCode: http.StatusForbidden},
			{name: "not found", err: snapshot.ErrNotFound, wantCode: http.StatusNotFound},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				router := newHandlerTestRouter(t, Server{
					AuthWorkflow:    &mockAuthWorkflow{verifyUser: domain.User{ID: "user-1"}},
					SnapshotService: &mockSnapshotMergeAndGetService{restoreErr: tc.err},
				})
				req := httptest.NewRequest(http.MethodPost, "/snapshots/snap-a/restore", nil)
				req.Header.Set("Authorization", "Bearer valid-token")
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				if rec.Code != tc.wantCode {
					t.Fatalf("expected %d, got %d: %s", tc.wantCode, rec.Code, rec.Body)
				}
			})
		}
	})

	t.Run("partial-success contract returns 500 on rebind failure then 400 without rebinding again", func(t *testing.T) {
		store := &snapshotBatchFakeStore{
			docs: map[string]domain.SnapshotWithMeta{
				"snap-a": {
					Snapshot: domain.CharacterSnapshot{
						ID:           "snap-a",
						UserID:       "user-1",
						CharacterID:  "char-1",
						MergedIntoID: "snap-b",
						MergedAt:     new(now),
					},
					Revision: now,
				},
				"snap-b": {
					Snapshot: domain.CharacterSnapshot{
						ID:            "snap-b",
						UserID:        "user-1",
						CharacterID:   "char-1",
						MergedFromIDs: []string{"snap-a"},
					},
					Revision: now,
				},
			},
		}
		links := &snapshotLinkUpdaterStub{err: errors.New("aggregate rebind failed")}
		router := newHandlerTestRouter(t, Server{
			AuthWorkflow:    &mockAuthWorkflow{verifyUser: domain.User{ID: "user-1"}},
			SnapshotService: snapshot.NewService(store, nil, nil, links, nil),
		})

		firstReq := httptest.NewRequest(http.MethodPost, "/snapshots/snap-a/restore", nil)
		firstReq.Header.Set("Authorization", "Bearer valid-token")
		firstRec := httptest.NewRecorder()
		router.ServeHTTP(firstRec, firstReq)
		if firstRec.Code != http.StatusInternalServerError {
			t.Fatalf("expected 500 on rebind failure, got %d: %s", firstRec.Code, firstRec.Body)
		}
		if store.docs["snap-a"].Snapshot.IsArchived() {
			t.Fatalf("expected source snapshot unarchived after commit, got %+v", store.docs["snap-a"].Snapshot)
		}
		if links.calls != 1 {
			t.Fatalf("expected 1 rebind call on first POST, got %d", links.calls)
		}

		secondReq := httptest.NewRequest(http.MethodPost, "/snapshots/snap-a/restore", nil)
		secondReq.Header.Set("Authorization", "Bearer valid-token")
		secondRec := httptest.NewRecorder()
		router.ServeHTTP(secondRec, secondReq)
		if secondRec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 on second POST after commit, got %d: %s", secondRec.Code, secondRec.Body)
		}
		if links.calls != 1 {
			t.Fatalf("expected no second rebind attempt, got %d calls", links.calls)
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

type makePrimarySnapshotStub struct {
	snapshot.Service
	err        error
	userID     string
	snapshotID string
}

func (s *makePrimarySnapshotStub) MakePrimary(_ context.Context, userID, snapshotID string) (domain.CharacterSnapshot, error) {
	s.userID = userID
	s.snapshotID = snapshotID
	return domain.CharacterSnapshot{ID: snapshotID, UserID: userID, MergedFromIDs: []string{"snap-b"}}, s.err
}

func TestMakePrimarySnapshotRouterContract(t *testing.T) {
	cases := []struct {
		name        string
		authHeader  string
		verifyErr   error
		snapshotErr error
		wantStatus  int
		wantMessage string
	}{
		{name: "missing bearer header", wantStatus: http.StatusUnauthorized, wantMessage: "Authentication required"},
		{name: "malformed bearer header", authHeader: "Basic token", wantStatus: http.StatusUnauthorized, wantMessage: "Authentication required"},
		{name: "rejected token", authHeader: "Bearer rejected-token", verifyErr: domain.ErrInvalidCredentials, wantStatus: http.StatusUnauthorized, wantMessage: "Authentication required"},
		{name: "unregistered bearer principal", authHeader: "Bearer valid-token", verifyErr: domain.ErrUserNotFound, wantStatus: http.StatusNotFound, wantMessage: "user not found"},
		{name: "promoted", authHeader: "Bearer valid-token", wantStatus: http.StatusOK},
		{name: "already active", authHeader: "Bearer valid-token", snapshotErr: fmt.Errorf("%w: snapshot is not merged", snapshot.ErrInvalidRestore), wantStatus: http.StatusBadRequest, wantMessage: "invalid restore: snapshot is not merged"},
		{name: "non-owner", authHeader: "Bearer valid-token", snapshotErr: snapshot.ErrUnauthorized, wantStatus: http.StatusForbidden, wantMessage: "Only the snapshot owner can promote a merged loadout"},
		{name: "missing snapshot", authHeader: "Bearer valid-token", snapshotErr: snapshot.ErrNotFound, wantStatus: http.StatusNotFound, wantMessage: "snapshot not found"},
		{name: "revision conflict", authHeader: "Bearer valid-token", snapshotErr: snapshot.ErrRevisionConflict, wantStatus: http.StatusConflict, wantMessage: "Snapshot changed concurrently; refresh and try again"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			snapshots := &makePrimarySnapshotStub{err: tc.snapshotErr}
			auth := &mockAuthWorkflow{verifyUser: domain.User{ID: "verified-user"}, verifyErr: tc.verifyErr}
			router := newHandlerTestRouter(t, Server{AuthWorkflow: auth, SnapshotService: snapshots})
			req := httptest.NewRequest(http.MethodPost, "/snapshots/snap-a/make-primary", nil)
			req.Header.Set("Authorization", tc.authHeader)
			req.Header.Set("X-User-ID", "unverified-user")
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("expected %d, got %d: %s", tc.wantStatus, rec.Code, rec.Body)
			}
			if tc.wantStatus == http.StatusUnauthorized || tc.verifyErr != nil {
				if snapshots.snapshotID != "" {
					t.Fatalf("MakePrimary called with snapshot %q after authentication failed", snapshots.snapshotID)
				}
			} else if snapshots.userID != "verified-user" || snapshots.snapshotID != "snap-a" {
				t.Fatalf("unexpected MakePrimary call with user %q and snapshot %q", snapshots.userID, snapshots.snapshotID)
			}

			if tc.wantStatus == http.StatusOK {
				var payload api.CharacterSnapshot
				if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
					t.Fatalf("decode response: %v", err)
				}
				if payload.ID != "snap-a" || payload.MergedIntoID != nil || payload.MergedAt != nil {
					t.Fatalf("expected promoted snapshot, got %+v", payload)
				}
				if payload.MergedFromIDs == nil || !slices.Equal(*payload.MergedFromIDs, []string{"snap-b"}) {
					t.Fatalf("expected former primary snap-b in the merged group, got %s", rec.Body)
				}
				return
			}
			var payload api.OneTrickError
			if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			if payload.Message != tc.wantMessage || payload.Status != api.ErrUnknownError {
				t.Fatalf("expected error %q, got %+v", tc.wantMessage, payload)
			}
		})
	}
}

func TestMakePrimarySnapshotRouterWithService(t *testing.T) {
	mergedAt := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name      string
		rebindErr error
	}{
		{name: "promotes B in a legacy A to B to C group"},
		{name: "rebind failure returns 500 and retry returns 400", rebindErr: errors.New("aggregate rebind failed")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &snapshotBatchFakeStore{docs: make(map[string]domain.SnapshotWithMeta)}
			for _, doc := range []domain.CharacterSnapshot{
				{ID: "snap-a", MergedIntoID: "snap-b", MergedAt: new(mergedAt)},
				{ID: "snap-b", MergedIntoID: "snap-c", MergedAt: new(mergedAt.Add(time.Hour)), MergedFromIDs: []string{"snap-a"}},
				{ID: "snap-c", MergedFromIDs: []string{"snap-b"}},
			} {
				doc.UserID = "user-1"
				doc.CharacterID = "char-1"
				store.docs[doc.ID] = domain.SnapshotWithMeta{Snapshot: doc, Revision: mergedAt}
			}
			links := &snapshotLinkUpdaterStub{err: tc.rebindErr}
			router := newHandlerTestRouter(t, Server{
				AuthWorkflow:    &mockAuthWorkflow{verifyUser: domain.User{ID: "user-1"}},
				SnapshotService: snapshot.NewService(store, nil, nil, links, nil),
			})
			post := func() *httptest.ResponseRecorder {
				req := httptest.NewRequest(http.MethodPost, "/snapshots/snap-b/make-primary", nil)
				req.Header.Set("Authorization", "Bearer valid-token")
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				return rec
			}

			rec := post()
			if tc.rebindErr == nil {
				if rec.Code != http.StatusOK {
					t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body)
				}
				var payload api.CharacterSnapshot
				if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
					t.Fatalf("decode response: %v", err)
				}
				if payload.ID != "snap-b" || payload.MergedIntoID != nil || payload.MergedAt != nil ||
					payload.MergedFromIDs == nil || !slices.Equal(*payload.MergedFromIDs, []string{"snap-c", "snap-a"}) {
					t.Fatalf("expected snap-b promoted with snap-a and snap-c as sources, got %s", rec.Body)
				}
			} else {
				if rec.Code != http.StatusInternalServerError {
					t.Fatalf("expected 500 on rebind failure, got %d: %s", rec.Code, rec.Body)
				}
				var payload api.OneTrickError
				decoder := json.NewDecoder(rec.Body)
				decoder.DisallowUnknownFields()
				if err := decoder.Decode(&payload); err != nil {
					t.Fatalf("decode response: %v", err)
				}
				if payload.Message != "Internal server error" || payload.Status != api.ErrInternalSystemDown {
					t.Fatalf("expected public internal error, got %+v", payload)
				}
				retry := post()
				if retry.Code != http.StatusBadRequest {
					t.Fatalf("expected 400 on retry after promotion, got %d: %s", retry.Code, retry.Body)
				}
			}

			if links.calls != 1 {
				t.Fatalf("expected one rebind attempt, got %d", links.calls)
			}
			promoted := store.docs["snap-b"].Snapshot
			if promoted.IsArchived() || !slices.Equal(promoted.MergedFromIDs, []string{"snap-c", "snap-a"}) {
				t.Fatalf("expected snap-b persisted as primary for snap-a and snap-c, got %+v", promoted)
			}
			archived := store.docs["snap-a"].Snapshot
			if archived.MergedIntoID != "snap-b" || archived.MergedAt == nil || !archived.MergedAt.Equal(mergedAt) {
				t.Fatalf("expected snap-a to keep its archive link and timestamp, got %+v", archived)
			}
		})
	}
}
