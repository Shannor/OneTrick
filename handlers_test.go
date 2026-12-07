package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"oneTrick/api"
	"oneTrick/core/domain"
	coresession "oneTrick/core/session"
	"oneTrick/core/snapshot"
	"oneTrick/core/stats"
	"oneTrick/logger"
	"oneTrick/validator"

	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/gin-gonic/gin"
	ginmiddleware "github.com/oapi-codegen/gin-middleware"
)

type snapshotReadWriteStub struct {
	*mockSnapshotHandlerService
	saveErr error
}

func (s snapshotReadWriteStub) Get(_ context.Context, id string) (domain.CharacterSnapshot, error) {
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
		SessionService:            sessions,
		SessionCompletionWorkflow: sessions,
		StatsService: &mockStatsService{
			bestErr:              stats.ErrCharacterIDRequired,
			snapshotsErr:         stats.ErrCharacterIDRequired,
			featuredErr:          unavailable,
			aggregatesErr:        fmt.Errorf("load snapshot: %w", snapshot.ErrNotFound),
			emptySimilarTargetID: "empty",
		},
		SnapshotService: snapshotReadWriteStub{
			mockSnapshotHandlerService: &mockSnapshotHandlerService{backfillErr: unavailable},
			saveErr:                    fmt.Errorf("resolve membership: %w", domain.ErrUserNotFound),
		},
		FireteamService: &mockFireteamService{err: fmt.Errorf("load party: %w", domain.ErrPrivateProfile)},
		CompFinalizationWorkflow: &mockCompSessionService{
			finalizeErrors: map[string]error{"missing": missingSession, "broken": unavailable},
		},
		InternalAPIKey: "test-key",
	}
	swagger, err := api.GetSwagger()
	if err != nil {
		t.Fatal(err)
	}
	swagger.Servers = nil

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
		{"get aggregates for missing snapshot", "GET", "/snapshots/missing/aggregates", "", 404},
		{"create snapshot for missing user", "POST", "/snapshots", `{"characterId":"char-1"}`, 404},
		{"rejected snapshot query", "GET", "/snapshots?userId=user-1&characterId=char-1&minimumGames=5&gameMode=quickplay", "", 400},
		{"rejected loadout ranking query", "GET", "/metrics/best-performing-loadouts?userId=user-1&characterId=char-1", "", 400},
		{"featured loadouts store unavailable", "GET", "/metrics/featured-loadouts", "", 500},
		{"private fireteam", "GET", "/fireteam", "", 403},
		{"missing session in finalization batch", "POST", "/internal/sessions/finalize-comp", `{"sessionIds":["missing"]}`, 404},
		{"storage failure in finalization batch", "POST", "/internal/sessions/finalize-comp", `{"sessionIds":["missing","broken"]}`, 500},
		{"snapshot backfill store unavailable", "POST", "/admin/backfill-snapshot-base-info", "", 500},
	}

	router := gin.New()
	router.Use(ginmiddleware.OapiRequestValidatorWithOptions(swagger, &ginmiddleware.Options{
		ErrorHandler: logger.GinValidationErrorHandler,
		Options:      openapi3filter.Options{AuthenticationFunc: validator.Authenticate},
	}))
	h := api.NewStrictHandler(server, []api.StrictMiddlewareFunc{logger.GinStrictMiddleware[api.StrictHandlerFunc]})
	api.RegisterHandlersWithOptions(router, h, api.GinServerOptions{ErrorHandler: logger.GinParamErrorHandler})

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
