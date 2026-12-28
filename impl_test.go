package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	httpadapter "oneTrick/adapters/driving/http"
	"oneTrick/api"
	"oneTrick/core/activity"
	"oneTrick/core/aggregate"
	"oneTrick/core/auth"
	"oneTrick/core/domain"
	"oneTrick/core/fireteam"
	coresession "oneTrick/core/session"
	"oneTrick/core/sessionstart"
	"oneTrick/core/snapshot"
	"oneTrick/core/stats"
	"oneTrick/core/telemetry"
	"oneTrick/core/ticker"
	"oneTrick/core/user"
	"oneTrick/logger"
	"oneTrick/validator"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	clog "github.com/Shannor/canonical-logger"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/gin-gonic/gin"
	ginmiddleware "github.com/oapi-codegen/gin-middleware"
)

type mockAuthWorkflow struct {
	auth.LoginWorkflow
	loginResult       auth.Result
	loginErr          error
	refreshResult     auth.Result
	refreshErr        error
	verifyUser        domain.User
	verifyErr         error
	capturedCode      string
	capturedRefTok    string
	capturedAccessTok string
}

func (m *mockAuthWorkflow) VerifyPrincipal(_ context.Context, accessToken string) (domain.User, error) {
	m.capturedAccessTok = accessToken
	if m.verifyErr != nil {
		return domain.User{}, m.verifyErr
	}
	return m.verifyUser, nil
}

func (m *mockAuthWorkflow) Login(_ context.Context, code string) (auth.Result, error) {
	m.capturedCode = code
	if m.loginErr != nil {
		return auth.Result{}, m.loginErr
	}
	return m.loginResult, nil
}

func (m *mockAuthWorkflow) RefreshToken(_ context.Context, refreshToken string) (auth.Result, error) {
	m.capturedRefTok = refreshToken
	if m.refreshErr != nil {
		return auth.Result{}, m.refreshErr
	}
	return m.refreshResult, nil
}

type mockUserService struct {
	user.Service
	profileUser         *domain.User
	profileErr          error
	capturedProfileID   string
	searchResults       []user.SearchResult
	searchHasMore       bool
	searchErr           error
	capturedSearchQuery string
	capturedSearchPage  int
	backfillResult      user.BackfillResult
	backfillErr         error
}

func (m *mockUserService) GetProfile(_ context.Context, id string) (domain.User, error) {
	m.capturedProfileID = id
	if m.profileErr != nil {
		return domain.User{}, m.profileErr
	}
	if m.profileUser != nil {
		return *m.profileUser, nil
	}
	return domain.User{}, user.ErrNotFound
}

func (m *mockUserService) Search(_ context.Context, query string, page int) ([]user.SearchResult, bool, error) {
	m.capturedSearchQuery = query
	m.capturedSearchPage = page
	if m.searchErr != nil {
		return nil, false, m.searchErr
	}
	return m.searchResults, m.searchHasMore, nil
}

func (m *mockUserService) BackfillAllUsersCharacters(_ context.Context) (user.BackfillResult, error) {
	if m.backfillErr != nil {
		return user.BackfillResult{}, m.backfillErr
	}
	return m.backfillResult, nil
}

type mockFireteamService struct {
	fireteam.Service
	members               []fireteam.Member
	err                   error
	capturedUserID        string
	capturedIncludeUnregistered bool
	capturedActorUserID         string
	capturedTargetUserID  string
	capturedCharacterID   string
	capturedTrackComp     bool
	startedSession        *fireteam.Session
	startErr              error
	capturedBulkTargets   []fireteam.StartSessionTarget
	capturedBulkTrackComp bool
	bulkResults           []fireteam.StartSessionResult
	bulkErr               error
}

func (m *mockFireteamService) GetFireteam(_ context.Context, userID string, includeUnregistered bool) ([]fireteam.Member, error) {
	m.capturedUserID = userID
	m.capturedIncludeUnregistered = includeUnregistered
	if m.err != nil {
		return nil, m.err
	}
	return m.members, nil
}

func (m *mockFireteamService) StartSession(_ context.Context, actorUserID string, target fireteam.StartSessionTarget, trackComp bool) (fireteam.Session, error) {
	m.capturedActorUserID = actorUserID
	m.capturedTargetUserID = target.UserID
	m.capturedCharacterID = target.CharacterID
	m.capturedTrackComp = trackComp
	if m.startErr != nil {
		return fireteam.Session{}, m.startErr
	}
	if m.startedSession != nil {
		return *m.startedSession, nil
	}
	return fireteam.Session{
		ID:           "ses-comp-1",
		UserID:       target.UserID,
		CharacterID:  target.CharacterID,
		Status:       fireteam.SessionStatusPending,
		StartedAt:    time.Now(),
		AggregateIDs: []string{},
		StartedBy:    &fireteam.AuditField{ID: actorUserID},
	}, nil
}

func (m *mockFireteamService) StartSessions(_ context.Context, actorUserID string, targets []fireteam.StartSessionTarget, trackComp bool) ([]fireteam.StartSessionResult, error) {
	m.capturedActorUserID = actorUserID
	m.capturedBulkTargets = targets
	m.capturedBulkTrackComp = trackComp
	if m.bulkErr != nil {
		return nil, m.bulkErr
	}
	return m.bulkResults, nil
}

func TestServerLogin(t *testing.T) {
	t.Run("delegates code to AuthWorkflow and returns 200 AuthResponse", func(t *testing.T) {
		issuedAt := time.Date(2026, 11, 29, 20, 0, 0, 0, time.UTC)
		wf := &mockAuthWorkflow{
			loginResult: auth.Result{
				Token: domain.OAuthToken{
					AccessToken:      "acc-1",
					TokenType:        "Bearer",
					ExpiresIn:        3600,
					RefreshToken:     "ref-1",
					RefreshExpiresIn: 7776000,
					MembershipID:     "9999",
				},
				UserID:              "user-1",
				PrimaryMembershipID: "4611686018499886480",
				IsNewUser:           true,
				IssuedAt:            issuedAt,
			},
		}
		server := Server{AuthWorkflow: wf}

		resp, err := server.Login(context.Background(), api.LoginRequestObject{
			Body: &api.LoginJSONRequestBody{Code: "valid-code-12345"},
		})
		if err != nil {
			t.Fatalf("expected nil transport error, got: %v", err)
		}
		if wf.capturedCode != "valid-code-12345" {
			t.Fatalf("expected code valid-code-12345, got %q", wf.capturedCode)
		}
		okResp, ok := resp.(api.Login200JSONResponse)
		if !ok {
			t.Fatalf("expected Login200JSONResponse, got %T", resp)
		}
		if okResp.Id != "user-1" || okResp.PrimaryMembershipId != "4611686018499886480" || okResp.AccessToken != "acc-1" || !okResp.Timestamp.Equal(issuedAt) {
			t.Fatalf("unexpected Login200JSONResponse: %+v", okResp)
		}
	})

	t.Run("maps workflow sentinel errors to OpenAPI status responses", func(t *testing.T) {
		cases := []struct {
			name string
			err  error
			want func(api.LoginResponseObject) bool
		}{
			{
				name: "no destiny membership -> 400",
				err:  auth.ErrNoDestinyMembership,
				want: func(r api.LoginResponseObject) bool { _, ok := r.(api.Login400JSONResponse); return ok },
			},
			{
				name: "invalid credentials -> 401",
				err:  auth.ErrInvalidCredentials,
				want: func(r api.LoginResponseObject) bool { _, ok := r.(api.Login401JSONResponse); return ok },
			},
			{
				name: "destiny unavailable -> 503",
				err:  auth.ErrDestinyUnavailable,
				want: func(r api.LoginResponseObject) bool { _, ok := r.(api.Login503JSONResponse); return ok },
			},
			{
				name: "internal error -> 500",
				err:  errors.New("boom"),
				want: func(r api.LoginResponseObject) bool { _, ok := r.(api.Login500JSONResponse); return ok },
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				server := Server{AuthWorkflow: &mockAuthWorkflow{loginErr: tc.err}}
				resp, err := server.Login(context.Background(), api.LoginRequestObject{
					Body: &api.LoginJSONRequestBody{Code: "some-code"},
				})
				if err != nil {
					t.Fatalf("expected nil transport error, got %v", err)
				}
				if !tc.want(resp) {
					t.Fatalf("unexpected response type %T (%+v)", resp, resp)
				}
			})
		}
	})

	t.Run("returns 400 when request body is nil", func(t *testing.T) {
		server := Server{}
		resp, err := server.Login(context.Background(), api.LoginRequestObject{})
		if err != nil {
			t.Fatalf("expected nil transport error, got %v", err)
		}
		if res400, ok := resp.(api.Login400JSONResponse); !ok || res400.Status != api.ErrUnknownError {
			t.Fatalf("expected Login400JSONResponse, got %T (%+v)", resp, resp)
		}
	})
}

func TestServerRefreshToken(t *testing.T) {
	t.Run("delegates refresh token to AuthWorkflow and returns 200 AuthResponse", func(t *testing.T) {
		issuedAt := time.Date(2026, 11, 29, 20, 5, 0, 0, time.UTC)
		wf := &mockAuthWorkflow{
			refreshResult: auth.Result{
				Token: domain.OAuthToken{
					AccessToken:  "acc-2",
					RefreshToken: "ref-2",
					MembershipID: "9999",
					TokenType:    "Bearer",
					ExpiresIn:    3600,
				},
				UserID:              "user-1",
				PrimaryMembershipID: "4611686018499886480",
				IssuedAt:            issuedAt,
			},
		}
		server := Server{AuthWorkflow: wf}

		resp, err := server.RefreshToken(context.Background(), api.RefreshTokenRequestObject{
			Body: &api.RefreshTokenJSONRequestBody{Code: "refresh-token-123"},
		})
		if err != nil {
			t.Fatalf("expected nil transport error, got: %v", err)
		}
		if wf.capturedRefTok != "refresh-token-123" {
			t.Fatalf("expected refresh token refresh-token-123, got %q", wf.capturedRefTok)
		}
		okResp, ok := resp.(api.RefreshToken200JSONResponse)
		if !ok {
			t.Fatalf("expected RefreshToken200JSONResponse, got %T", resp)
		}
		if okResp.Id != "user-1" || okResp.AccessToken != "acc-2" || okResp.RefreshToken != "ref-2" {
			t.Fatalf("unexpected RefreshToken200JSONResponse: %+v", okResp)
		}
	})

	t.Run("maps workflow sentinel errors to OpenAPI status responses", func(t *testing.T) {
		cases := []struct {
			name string
			err  error
			want func(api.RefreshTokenResponseObject) bool
		}{
			{
				name: "invalid credentials -> 401",
				err:  auth.ErrInvalidCredentials,
				want: func(r api.RefreshTokenResponseObject) bool { _, ok := r.(api.RefreshToken401JSONResponse); return ok },
			},
			{
				name: "user not found -> 404",
				err:  auth.ErrUserNotFound,
				want: func(r api.RefreshTokenResponseObject) bool { _, ok := r.(api.RefreshToken404JSONResponse); return ok },
			},
			{
				name: "bungie throttled -> 503",
				err:  auth.ErrBungieThrottled,
				want: func(r api.RefreshTokenResponseObject) bool { _, ok := r.(api.RefreshToken503JSONResponse); return ok },
			},
			{
				name: "internal error -> 500",
				err:  errors.New("boom"),
				want: func(r api.RefreshTokenResponseObject) bool { _, ok := r.(api.RefreshToken500JSONResponse); return ok },
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				server := Server{AuthWorkflow: &mockAuthWorkflow{refreshErr: tc.err}}
				resp, err := server.RefreshToken(context.Background(), api.RefreshTokenRequestObject{
					Body: &api.RefreshTokenJSONRequestBody{Code: "ref-token"},
				})
				if err != nil {
					t.Fatalf("expected nil transport error, got %v", err)
				}
				if !tc.want(resp) {
					t.Fatalf("unexpected response type %T (%+v)", resp, resp)
				}
			})
		}
	})

	t.Run("returns 400 when request body is nil", func(t *testing.T) {
		server := Server{}
		resp, err := server.RefreshToken(context.Background(), api.RefreshTokenRequestObject{})
		if err != nil {
			t.Fatalf("expected nil transport error, got %v", err)
		}
		if res400, ok := resp.(api.RefreshToken400JSONResponse); !ok || res400.Status != api.ErrUnknownError {
			t.Fatalf("expected RefreshToken400JSONResponse, got %T (%+v)", resp, resp)
		}
	})
}

type mockSessionService struct {
	coresession.Service
	capturedFilter coresession.ListFilter
	listErr        error
}

func (m *mockSessionService) GetAll(_ context.Context, filter coresession.ListFilter) ([]domain.Session, error) {
	m.capturedFilter = filter
	if m.listErr != nil {
		return nil, m.listErr
	}
	return []domain.Session{
		{ID: "session1", UserID: filter.UserID},
	}, nil
}

func TestGetUserSessionsEmptyCharacterID(t *testing.T) {
	sessionMock := &mockSessionService{}
	server := Server{
		SessionService: sessionMock,
	}

	req := api.GetUserSessionsRequestObject{
		UserID: "test-user-id",
		Params: api.GetUserSessionsParams{
			CharacterID: "", // Omitted / empty string in query params
		},
	}

	resp, err := server.GetUserSessions(context.Background(), req)
	if err != nil {
		t.Fatalf("expected GetUserSessions to succeed, got: %v", err)
	}

	if _, ok := resp.(api.GetUserSessions200JSONResponse); !ok {
		t.Fatalf("expected GetUserSessions200JSONResponse, got: %T", resp)
	}

	if sessionMock.capturedFilter.CharacterID != "" {
		t.Errorf("expected empty CharacterID when CharacterID parameter is empty, got %q", sessionMock.capturedFilter.CharacterID)
	}
}

func TestGetSessionsZeroIndexedPageOffset(t *testing.T) {
	tests := []struct {
		name           string
		page           int
		count          int
		expectedOffset int
	}{
		{name: "page 0 uses offset 0", page: 0, count: 12, expectedOffset: 0},
		{name: "page 1 uses offset 12", page: 1, count: 12, expectedOffset: 12},
		{name: "page 2 uses offset 24", page: 2, count: 12, expectedOffset: 24},
	}

	for _, tt := range tests {
		t.Run("GetSessions/"+tt.name, func(t *testing.T) {
			sessionMock := &mockSessionService{}
			server := Server{SessionService: sessionMock}

			_, err := server.GetSessions(context.Background(), api.GetSessionsRequestObject{
				Params: api.GetSessionsParams{
					Count: tt.count,
					Page:  tt.page,
				},
			})
			if err != nil {
				t.Fatalf("GetSessions failed: %v", err)
			}
			if sessionMock.capturedFilter.Limit != tt.count || sessionMock.capturedFilter.Offset != tt.expectedOffset {
				t.Fatalf("expected count=%d offset=%d, got count=%d offset=%d", tt.count, tt.expectedOffset, sessionMock.capturedFilter.Limit, sessionMock.capturedFilter.Offset)
			}
		})

		t.Run("GetUserSessions/"+tt.name, func(t *testing.T) {
			sessionMock := &mockSessionService{}
			server := Server{SessionService: sessionMock}

			_, err := server.GetUserSessions(context.Background(), api.GetUserSessionsRequestObject{
				UserID: "user-1",
				Params: api.GetUserSessionsParams{
					CharacterID: "char-1",
					Count:       int64(tt.count),
					Page:        int64(tt.page),
				},
			})
			if err != nil {
				t.Fatalf("GetUserSessions failed: %v", err)
			}
			if sessionMock.capturedFilter.Limit != tt.count || sessionMock.capturedFilter.Offset != tt.expectedOffset {
				t.Fatalf("expected count=%d offset=%d, got count=%d offset=%d", tt.count, tt.expectedOffset, sessionMock.capturedFilter.Limit, sessionMock.capturedFilter.Offset)
			}
		})
	}
}

type mockStatsService struct {
	stats.Queries
	capturedCount           int
	capturedOffset          int
	capturedGameMode        string
	capturedCharacterID     string
	capturedMinimumGames    int
	capturedLimit           int
	bestLoadouts            []domain.CharacterSnapshot
	bestStats               map[string]domain.PlayerStats
	bestCounts              map[string]int
	bestErr                 error
	snapshotsErr            error
	featuredErr             error
	emptySimilarTargetID    string
	similarCountsResp       map[string]int
	similarTarget           domain.CharacterSnapshot
	similarItems            []stats.SimilarSnapshot
	similarStats            map[string]domain.PlayerStats
	similarCountsMap        map[string]int
	similarErr              error
	capturedSimilarParams   stats.SimilarSnapshotsParams
	capturedSnapshotsParams stats.SnapshotsWithMetricsParams
	loadoutSessionsRes      stats.LoadoutSessionsResult
	loadoutSessionsErr      error
	capturedSessionsParams  stats.LoadoutSessionsParams
	mergedLoadoutsRes       stats.MergedLoadoutsResult
	mergedLoadoutsErr       error
	mergedGroupCount        int
}

func (m *mockStatsService) GetMergedLoadouts(context.Context, domain.User, stats.MergedLoadoutsParams) (stats.MergedLoadoutsResult, error) {
	if m.mergedLoadoutsErr != nil {
		return stats.MergedLoadoutsResult{}, m.mergedLoadoutsErr
	}
	return m.mergedLoadoutsRes, nil
}

func (m *mockStatsService) GetLoadoutComparison(context.Context, domain.User, stats.LoadoutComparisonParams) (stats.LoadoutComparison, error) {
	return stats.LoadoutComparison{}, nil
}

func (m *mockStatsService) GetSnapshotSessions(ctx context.Context, params stats.LoadoutSessionsParams) (stats.LoadoutSessionsResult, error) {
	m.capturedSessionsParams = params
	if m.loadoutSessionsErr != nil {
		return stats.LoadoutSessionsResult{}, m.loadoutSessionsErr
	}
	return m.loadoutSessionsRes, nil
}

func (m *mockStatsService) GetBestPerformingLoadouts(
	ctx context.Context,
	characterID string,
	gameMode string,
	limit int,
	minimumGames int,
) ([]domain.CharacterSnapshot, map[string]domain.PlayerStats, map[string]int, error) {
	m.capturedCharacterID = characterID
	m.capturedGameMode = gameMode
	m.capturedLimit = limit
	m.capturedMinimumGames = minimumGames
	if m.bestErr != nil {
		return nil, nil, nil, m.bestErr
	}
	return m.bestLoadouts, m.bestStats, m.bestCounts, nil
}

func (m *mockStatsService) GetSnapshotsWithMetrics(
	ctx context.Context,
	params stats.SnapshotsWithMetricsParams,
) (stats.SnapshotsWithMetricsResult, error) {
	m.capturedSnapshotsParams = params
	m.capturedCount = params.Count
	m.capturedOffset = params.Offset
	m.capturedGameMode = params.GameMode
	if m.snapshotsErr != nil {
		return stats.SnapshotsWithMetricsResult{}, m.snapshotsErr
	}
	return stats.SnapshotsWithMetricsResult{
		Items:            []domain.CharacterSnapshot{},
		SimilarCounts:    m.similarCountsResp,
		MergedGroupCount: m.mergedGroupCount,
	}, nil
}

func (m *mockStatsService) GetSimilarSnapshots(
	ctx context.Context,
	params stats.SimilarSnapshotsParams,
) (domain.CharacterSnapshot, []stats.SimilarSnapshot, map[string]domain.PlayerStats, map[string]int, error) {
	m.capturedSimilarParams = params
	if m.similarErr != nil {
		return domain.CharacterSnapshot{}, nil, nil, nil, m.similarErr
	}
	if params.SnapshotID == m.emptySimilarTargetID {
		return domain.CharacterSnapshot{}, nil, nil, nil, nil
	}
	if m.similarTarget.ID != "" {
		return m.similarTarget, m.similarItems, m.similarStats, m.similarCountsMap, nil
	}
	return domain.CharacterSnapshot{ID: params.SnapshotID, Name: "Trials Hawkmoon", Loadout: domain.Loadout{}}, []stats.SimilarSnapshot{}, nil, nil, nil
}

func (m *mockStatsService) GetFeaturedLoadouts(ctx context.Context, count int, gameMode string) ([]stats.FeaturedLoadout, error) {
	if m.featuredErr != nil {
		return nil, m.featuredErr
	}
	return []stats.FeaturedLoadout{
		{
			FeaturedReason: "Top Hunter PvP Loadout of the Day",
			UsageCount:     5,
			Snapshot: domain.CharacterSnapshot{
				ID:   "snap-1",
				Name: "Featured Hunter Loadout",
			},
		},
	}, nil
}

func TestGetBestPerformingLoadoutsHandler(t *testing.T) {
	mode := api.GameModeAll
	statsMock := &mockStatsService{
		bestLoadouts: []domain.CharacterSnapshot{{ID: "snap-1", Name: "Best Loadout"}},
		bestStats: map[string]domain.PlayerStats{
			"snap-1": {KD: domain.StatValuePair{Value: 2.5, Present: true}},
		},
		bestCounts: map[string]int{"snap-1": 12},
	}
	server := Server{StatsService: statsMock}

	resp, err := server.GetBestPerformingLoadouts(context.Background(), api.GetBestPerformingLoadoutsRequestObject{
		Params: api.GetBestPerformingLoadoutsParams{
			CharacterID:  "char-123",
			Count:        new(3),
			MinimumGames: new(10),
			GameMode:     &mode,
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	okResp, ok := resp.(api.GetBestPerformingLoadouts200JSONResponse)
	if !ok {
		t.Fatalf("expected GetBestPerformingLoadouts200JSONResponse, got %T", resp)
	}
	if statsMock.capturedCharacterID != "char-123" || statsMock.capturedLimit != 3 || statsMock.capturedMinimumGames != 10 {
		t.Fatalf("unexpected captured args: char=%q limit=%d minGames=%d", statsMock.capturedCharacterID, statsMock.capturedLimit, statsMock.capturedMinimumGames)
	}
	if statsMock.capturedGameMode != string(api.GameModeAll) {
		t.Fatalf("expected allGameModes forwarded, got %v", statsMock.capturedGameMode)
	}
	if len(okResp.Items) != 1 || okResp.Items[0].ID != "snap-1" || okResp.Count["snap-1"] != 12 {
		t.Fatalf("unexpected response body: %+v", okResp)
	}
}

func TestGetSnapshotSessionsHandler(t *testing.T) {
	mode := api.GameModeTrials
	statsMock := &mockStatsService{
		loadoutSessionsRes: stats.LoadoutSessionsResult{
			Items: []domain.Session{{ID: "ses-1", Status: domain.SessionStatusComplete}},
			LoadoutStats: map[string]stats.LoadoutSessionStats{
				"ses-1": {MatchesPlayed: 4, Wins: 3, Losses: 1, Kills: 28, Deaths: 14, Assists: 8, KDRatio: 2.0, WinRate: 0.75},
			},
		},
	}
	server := Server{StatsService: statsMock}

	resp, err := server.GetSnapshotSessions(t.Context(), api.GetSnapshotSessionsRequestObject{
		SnapshotID: "snap-1",
		Params:     api.GetSnapshotSessionsParams{GameMode: &mode},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	okResp, ok := resp.(api.GetSnapshotSessions200JSONResponse)
	if !ok {
		t.Fatalf("expected GetSnapshotSessions200JSONResponse, got %T", resp)
	}
	if statsMock.capturedSessionsParams.SnapshotID != "snap-1" || statsMock.capturedSessionsParams.GameMode != string(api.GameModeTrials) {
		t.Fatalf("unexpected captured params: %+v", statsMock.capturedSessionsParams)
	}
	if len(okResp.Items) != 1 || okResp.Items[0].ID != "ses-1" || okResp.LoadoutStats["ses-1"].MatchesPlayed != 4 {
		t.Fatalf("unexpected response: %+v", okResp)
	}

	notFoundServer := Server{StatsService: &mockStatsService{loadoutSessionsErr: domain.ErrSnapshotNotFound}}
	notFoundResp, err := notFoundServer.GetSnapshotSessions(t.Context(), api.GetSnapshotSessionsRequestObject{SnapshotID: "missing"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, ok := notFoundResp.(api.GetSnapshotSessions404JSONResponse); !ok {
		t.Fatalf("expected 404 response, got %T", notFoundResp)
	}
}

func TestGetFeaturedLoadouts(t *testing.T) {
	statsMock := &mockStatsService{}
	server := Server{
		StatsService: statsMock,
	}

	req := api.GetFeaturedLoadoutsRequestObject{
		Params: api.GetFeaturedLoadoutsParams{
			Count: new(5),
		},
	}

	resp, err := server.GetFeaturedLoadouts(context.Background(), req)
	if err != nil {
		t.Fatalf("expected GetFeaturedLoadouts to succeed, got: %v", err)
	}

	jsonResp, ok := resp.(api.GetFeaturedLoadouts200JSONResponse)
	if !ok {
		t.Fatalf("expected GetFeaturedLoadouts200JSONResponse, got: %T", resp)
	}

	if len(jsonResp.Items) != 1 {
		t.Fatalf("expected 1 item, got %d", len(jsonResp.Items))
	}

	if jsonResp.Items[0].Snapshot.ID != "snap-1" {
		t.Errorf("expected snapshot ID snap-1, got %s", jsonResp.Items[0].Snapshot.ID)
	}
}

func TestGetSnapshotsZeroIndexedPageOffset(t *testing.T) {
	tests := []struct {
		name           string
		page           *int
		count          *int
		expectedOffset int
	}{
		{name: "nil page defaults to offset 0", page: nil, count: new(10), expectedOffset: 0},
		{name: "page 0 uses offset 0", page: new(0), count: new(10), expectedOffset: 0},
		{name: "page 1 uses offset 10", page: new(1), count: new(10), expectedOffset: 10},
		{name: "page 2 uses offset 20", page: new(2), count: new(10), expectedOffset: 20},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			statsMock := &mockStatsService{}
			server := Server{
				StatsService: statsMock,
			}

			req := api.GetSnapshotsRequestObject{
				Params: api.GetSnapshotsParams{
					UserID:      "u1",
					CharacterID: "c1",
					Page:        tt.page,
					Count:       tt.count,
				},
			}

			_, err := server.GetSnapshots(context.Background(), req)
			if err != nil {
				t.Fatalf("expected GetSnapshots to succeed, got: %v", err)
			}
			if statsMock.capturedOffset != tt.expectedOffset {
				t.Errorf("expected offset %d, got %d", tt.expectedOffset, statsMock.capturedOffset)
			}
		})
	}
}

func TestGetSnapshotsForwardsLibraryParams(t *testing.T) {
	statsMock := &mockStatsService{}
	server := Server{StatsService: statsMock}

	resp, err := server.GetSnapshots(t.Context(), api.GetSnapshotsRequestObject{
		Params: api.GetSnapshotsParams{
			UserID:         "u1",
			CharacterID:    "c1",
			FocusedOnly:    new(true),
			FocusedFirst:   new(true),
			MinimumGames:   new(0),
			SortDir:        new(api.GetSnapshotsParamsSortDir("asc")),
			Search:         new(" Solar "),
			Kinetic:        new("100"),
			KineticType:    new("Hand Cannon"),
			Energy:         new("200"),
			EnergyType:     new("Shotgun"),
			Power:          new("300"),
			PowerType:      new("Rocket Launcher"),
			Exotic:         new("400"),
			Perk:           new(" Opening Shot "),
			IntrinsicFrame: new("3661387068"),
		},
	})
	if err != nil {
		t.Fatalf("GetSnapshots failed: %v", err)
	}
	got := statsMock.capturedSnapshotsParams
	wantGear := stats.SnapshotGearFilters{
		Kinetic:        stats.SnapshotWeaponFilter{Hash: "100", Type: "Hand Cannon"},
		Energy:         stats.SnapshotWeaponFilter{Hash: "200", Type: "Shotgun"},
		Power:          stats.SnapshotWeaponFilter{Hash: "300", Type: "Rocket Launcher"},
		Exotic:         "400",
		Perk:           "Opening Shot",
		IntrinsicFrame: "3661387068",
	}
	if !got.FocusedOnly || !got.FocusedFirst || got.MinimumGames != 0 || got.SortDir != stats.SortAscending || got.Search != "Solar" || got.Gear != wantGear {
		t.Fatalf("unexpected library query: %+v", got)
	}
	result, ok := resp.(api.GetSnapshots200JSONResponse)
	if !ok || result.TotalCount == nil || *result.TotalCount != 0 || result.Facets == nil || result.Facets.IntrinsicFrame == nil {
		t.Fatalf("expected zero counts and empty facet arrays: %+v", resp)
	}
}

func TestSetSnapshotFocusHandler(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	withBearer := func(token string) context.Context {
		return context.WithValue(t.Context(), "access_info", &validator.Access{AccessToken: token})
	}

	t.Run("missing bearer access in context returns 401", func(t *testing.T) {
		server := Server{
			AuthWorkflow:    &mockAuthWorkflow{verifyUser: domain.User{ID: "user-1"}},
			SnapshotService: &mockSnapshotMergeAndGetService{},
		}
		resp, err := server.SetSnapshotFocus(t.Context(), api.SetSnapshotFocusRequestObject{
			SnapshotID: "snap-1",
			Body:       &api.SetSnapshotFocusJSONRequestBody{IsFocused: new(true)},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if _, ok := resp.(api.SetSnapshotFocus401JSONResponse); !ok {
			t.Fatalf("expected SetSnapshotFocus401JSONResponse, got %T", resp)
		}
	})

	t.Run("invalid bearer principal returns 401", func(t *testing.T) {
		server := Server{
			AuthWorkflow:    &mockAuthWorkflow{verifyErr: domain.ErrInvalidCredentials},
			SnapshotService: &mockSnapshotMergeAndGetService{},
		}
		resp, err := server.SetSnapshotFocus(withBearer("bad-token"), api.SetSnapshotFocusRequestObject{
			SnapshotID: "snap-1",
			Body:       &api.SetSnapshotFocusJSONRequestBody{IsFocused: new(true)},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if _, ok := resp.(api.SetSnapshotFocus401JSONResponse); !ok {
			t.Fatalf("expected SetSnapshotFocus401JSONResponse, got %T", resp)
		}
	})

	t.Run("nil body or missing isFocused field returns 400", func(t *testing.T) {
		server := Server{
			AuthWorkflow:    &mockAuthWorkflow{verifyUser: domain.User{ID: "user-1"}},
			SnapshotService: &mockSnapshotMergeAndGetService{},
		}
		for _, body := range []*api.SetSnapshotFocusJSONRequestBody{nil, {}} {
			resp, err := server.SetSnapshotFocus(withBearer("good-token"), api.SetSnapshotFocusRequestObject{
				SnapshotID: "snap-1",
				Body:       body,
			})
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if _, ok := resp.(api.SetSnapshotFocus400JSONResponse); !ok {
				t.Fatalf("expected SetSnapshotFocus400JSONResponse, got %T", resp)
			}
		}
	})

	t.Run("happy path verifies principal and returns 200 with focus fields", func(t *testing.T) {
		authMock := &mockAuthWorkflow{verifyUser: domain.User{ID: "user-1"}}
		mockSnap := &mockSnapshotMergeAndGetService{
			focusResp: domain.CharacterSnapshot{
				ID:          "snap-1",
				Name:        "Focus Build",
				UserID:      "user-1",
				CharacterID: "char-1",
				IsFocused:   true,
				FocusedAt:   new(now),
			},
		}
		server := Server{AuthWorkflow: authMock, SnapshotService: mockSnap}
		resp, err := server.SetSnapshotFocus(withBearer("valid-token"), api.SetSnapshotFocusRequestObject{
			SnapshotID: "snap-1",
			Body:       &api.SetSnapshotFocusJSONRequestBody{IsFocused: new(true)},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		okResp, ok := resp.(api.SetSnapshotFocus200JSONResponse)
		if !ok {
			t.Fatalf("expected SetSnapshotFocus200JSONResponse, got %T", resp)
		}
		if authMock.capturedAccessTok != "valid-token" {
			t.Fatalf("expected VerifyPrincipal called with valid-token, got %q", authMock.capturedAccessTok)
		}
		if mockSnap.capturedUserID != "user-1" || mockSnap.capturedTarget != "snap-1" || !mockSnap.capturedFocus {
			t.Fatalf("unexpected SetFocus args: user=%q target=%q focus=%v", mockSnap.capturedUserID, mockSnap.capturedTarget, mockSnap.capturedFocus)
		}
		if !okResp.IsFocused || okResp.FocusedAt == nil || !okResp.FocusedAt.Equal(now) {
			t.Fatalf("expected focus fields in 200 response, got %+v", okResp)
		}
	})

	t.Run("maps InvalidFocus->400, Unauthorized->403, NotFound->404, unknown->500", func(t *testing.T) {
		cases := []struct {
			err   error
			check func(api.SetSnapshotFocusResponseObject) bool
			label string
		}{
			{
				err: fmt.Errorf("%w: %w", snapshot.ErrInvalidFocus, snapshot.ErrFocusLimitReached),
				check: func(r api.SetSnapshotFocusResponseObject) bool {
					_, ok := r.(api.SetSnapshotFocus400JSONResponse)
					return ok
				},
				label: "400",
			},
			{
				err: snapshot.ErrUnauthorized,
				check: func(r api.SetSnapshotFocusResponseObject) bool {
					_, ok := r.(api.SetSnapshotFocus403JSONResponse)
					return ok
				},
				label: "403",
			},
			{
				err: snapshot.ErrNotFound,
				check: func(r api.SetSnapshotFocusResponseObject) bool {
					_, ok := r.(api.SetSnapshotFocus404JSONResponse)
					return ok
				},
				label: "404",
			},
			{
				err: errors.New("firestore unavailable"),
				check: func(r api.SetSnapshotFocusResponseObject) bool {
					_, ok := r.(api.SetSnapshotFocus500JSONResponse)
					return ok
				},
				label: "500",
			},
		}
		for _, tc := range cases {
			server := Server{
				AuthWorkflow:    &mockAuthWorkflow{verifyUser: domain.User{ID: "user-1"}},
				SnapshotService: &mockSnapshotMergeAndGetService{focusErr: tc.err},
			}
			resp, err := server.SetSnapshotFocus(withBearer("valid-token"), api.SetSnapshotFocusRequestObject{
				SnapshotID: "snap-1",
				Body:       &api.SetSnapshotFocusJSONRequestBody{IsFocused: new(true)},
			})
			if err != nil {
				t.Fatalf("unexpected error for %s: %v", tc.label, err)
			}
			if !tc.check(resp) {
				t.Fatalf("expected %s response for %v, got %T", tc.label, tc.err, resp)
			}
		}
	})
}

type mockSessionQueryService struct {
	coresession.Service
	coresession.MaintenanceWorkflow
	capturedSessionID string
	getResult         domain.Session
	getErr            error
	capturedDryRun    bool
	backfillCalled    bool
	backfillResult    coresession.BackfillSessionSummariesResult
	backfillErr       error
}

func (m *mockSessionQueryService) Get(_ context.Context, id string) (domain.Session, error) {
	m.capturedSessionID = id
	if m.getErr != nil {
		return domain.Session{}, m.getErr
	}
	return m.getResult, nil
}

func (m *mockSessionQueryService) BackfillSessionSummaries(_ context.Context, dryRun bool) (coresession.BackfillSessionSummariesResult, error) {
	m.backfillCalled = true
	m.capturedDryRun = dryRun
	if m.backfillErr != nil {
		return coresession.BackfillSessionSummariesResult{}, m.backfillErr
	}
	return m.backfillResult, nil
}

func TestGetSessionHandler(t *testing.T) {
	t.Run("returns 200 when session exists", func(t *testing.T) {
		svcMock := &mockSessionQueryService{
			getResult: domain.Session{
				ID:          "ses-42",
				UserID:      "user-1",
				CharacterID: "char-1",
			},
		}
		server := Server{SessionService: svcMock}

		resp, err := server.GetSession(context.Background(), api.GetSessionRequestObject{
			SessionId: "ses-42",
		})
		if err != nil {
			t.Fatalf("expected nil error, got %v", err)
		}
		if svcMock.capturedSessionID != "ses-42" {
			t.Fatalf("expected capturedSessionID=ses-42, got %q", svcMock.capturedSessionID)
		}
		okResp, ok := resp.(api.GetSession200JSONResponse)
		if !ok {
			t.Fatalf("expected GetSession200JSONResponse, got %T", resp)
		}
		if okResp.ID != "ses-42" {
			t.Fatalf("expected session ID ses-42, got %q", okResp.ID)
		}
	})

	t.Run("maps coresession.ErrNotFound to 404 JSON response", func(t *testing.T) {
		svcMock := &mockSessionQueryService{
			getErr: fmt.Errorf("lookup failed: %w", coresession.ErrNotFound),
		}
		server := Server{SessionService: svcMock}

		resp, err := server.GetSession(context.Background(), api.GetSessionRequestObject{
			SessionId: "missing-session",
		})
		if err != nil {
			t.Fatalf("expected handled 404 response with nil error, got %v", err)
		}
		notFoundResp, ok := resp.(api.GetSession404JSONResponse)
		if !ok {
			t.Fatalf("expected GetSession404JSONResponse, got %T", resp)
		}
		if notFoundResp.Message != "session not found" {
			t.Fatalf("unexpected 404 message: %q", notFoundResp.Message)
		}
	})

	t.Run("maps unexpected errors to 500 JSON response", func(t *testing.T) {
		svcMock := &mockSessionQueryService{
			getErr: errors.New("firestore unavailable"),
		}
		server := Server{SessionService: svcMock}

		resp, err := server.GetSession(context.Background(), api.GetSessionRequestObject{
			SessionId: "ses-500",
		})
		if err != nil {
			t.Fatalf("expected handled 500 response with nil error, got %v", err)
		}
		if _, ok := resp.(api.GetSession500JSONResponse); !ok {
			t.Fatalf("expected GetSession500JSONResponse, got %T", resp)
		}
	})
}

func TestBackfillSessionSummariesHandler(t *testing.T) {
	t.Run("rejects missing or invalid internal API key with 401", func(t *testing.T) {
		svcMock := &mockSessionQueryService{}
		server := Server{SessionMaintenanceWorkflow: svcMock, InternalAPIKey: "secret-key"}

		resp, err := server.BackfillSessionSummaries(context.Background(), api.BackfillSessionSummariesRequestObject{})
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		unauthResp, ok := resp.(api.BackfillSessionSummaries401JSONResponse)
		if !ok {
			t.Fatalf("expected 401 response, got %T", resp)
		}
		if unauthResp.Status != api.ErrUnknownError {
			t.Fatalf("expected Status=%q on 401 response, got %q", api.ErrUnknownError, unauthResp.Status)
		}
		if svcMock.backfillCalled {
			t.Fatalf("expected service not called when unauthorized")
		}
	})

	t.Run("forwards dryRun and maps summary counts on 200", func(t *testing.T) {
		svcMock := &mockSessionQueryService{
			backfillResult: coresession.BackfillSessionSummariesResult{
				DryRun:            true,
				AggregatesScanned: 5,
				AggregatesUpdated: 2,
				SessionsScanned:   3,
				SessionsUpdated:   2,
			},
		}
		server := Server{SessionMaintenanceWorkflow: svcMock, InternalAPIKey: "secret-key"}

		resp, err := server.BackfillSessionSummaries(context.Background(), api.BackfillSessionSummariesRequestObject{
			Params: api.BackfillSessionSummariesParams{
				XInternalAPIKey: new("secret-key"),
				DryRun:          new(true),
			},
		})
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		okResp, ok := resp.(api.BackfillSessionSummaries200JSONResponse)
		if !ok {
			t.Fatalf("expected 200 response, got %T", resp)
		}
		if !svcMock.backfillCalled || !svcMock.capturedDryRun {
			t.Fatalf("expected BackfillSessionSummaries called with dryRun=true")
		}
		if !okResp.DryRun || okResp.AggregatesUpdated != 2 || okResp.SessionsUpdated != 2 {
			t.Fatalf("unexpected backfill response: %+v", okResp)
		}
	})

	t.Run("maps service error to 500", func(t *testing.T) {
		svcMock := &mockSessionQueryService{backfillErr: errors.New("firestore down")}
		server := Server{SessionMaintenanceWorkflow: svcMock, InternalAPIKey: "secret-key"}

		resp, err := server.BackfillSessionSummaries(context.Background(), api.BackfillSessionSummariesRequestObject{
			Params: api.BackfillSessionSummariesParams{
				XInternalAPIKey: new("secret-key"),
			},
		})
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		errResp, ok := resp.(api.BackfillSessionSummaries500JSONResponse)
		if !ok {
			t.Fatalf("expected 500 response, got %T", resp)
		}
		if errResp.Status != api.ErrInternalSystemDown {
			t.Fatalf("expected Status=%q on 500 response, got %q", api.ErrInternalSystemDown, errResp.Status)
		}
	})
}

type mockSnapshotMergeAndGetService struct {
	snapshot.Service
	snap            domain.CharacterSnapshot
	getErr          error
	mergeErr        error
	restoreErr      error
	restoreResp     domain.CharacterSnapshot
	focusErr        error
	focusResp       domain.CharacterSnapshot
	capturedUserID  string
	capturedTarget  string
	capturedSources []string
	capturedFocus   bool
}

func (m *mockSnapshotMergeAndGetService) Get(ctx context.Context, id string) (domain.CharacterSnapshot, error) {
	if m.getErr != nil {
		return domain.CharacterSnapshot{}, m.getErr
	}
	return m.snap, nil
}

func (m *mockSnapshotMergeAndGetService) Merge(ctx context.Context, userID string, targetID string, sourceIDs []string) (domain.CharacterSnapshot, error) {
	m.capturedUserID = userID
	m.capturedTarget = targetID
	m.capturedSources = sourceIDs
	if m.mergeErr != nil {
		return domain.CharacterSnapshot{}, m.mergeErr
	}
	return domain.CharacterSnapshot{ID: targetID}, nil
}

func (m *mockSnapshotMergeAndGetService) SetFocus(ctx context.Context, userID, snapshotID string, isFocused bool) (domain.CharacterSnapshot, error) {
	m.capturedUserID = userID
	m.capturedTarget = snapshotID
	m.capturedFocus = isFocused
	if m.focusErr != nil {
		return domain.CharacterSnapshot{}, m.focusErr
	}
	return m.focusResp, nil
}

func (m *mockSnapshotMergeAndGetService) Restore(ctx context.Context, userID, snapshotID string) (domain.CharacterSnapshot, error) {
	m.capturedUserID = userID
	m.capturedTarget = snapshotID
	if m.restoreErr != nil {
		return domain.CharacterSnapshot{}, m.restoreErr
	}
	return m.restoreResp, nil
}

func TestOpenAPISpecLoadsAndValidates(t *testing.T) {
	swagger, err := api.GetSwagger()
	if err != nil {
		t.Fatalf("expected embedded swagger spec to load cleanly, got: %v", err)
	}
	if err := swagger.Validate(context.Background()); err != nil {
		t.Fatalf("expected bundled swagger spec to pass kin-openapi validation, got: %v", err)
	}
	if swagger.Paths.Find("/snapshots/{snapshotId}/similar") == nil {
		t.Fatal("expected /snapshots/{snapshotId}/similar path in swagger spec")
	}
	if swagger.Paths.Find("/snapshots/{snapshotId}/focus") == nil {
		t.Fatal("expected /snapshots/{snapshotId}/focus path in swagger spec")
	}
	if swagger.Paths.Find("/snapshots/{snapshotId}/restore") == nil {
		t.Fatal("expected /snapshots/{snapshotId}/restore path in swagger spec")
	}
	if swagger.Paths.Find("/users/{userId}/characters/{characterId}/telemetry") == nil {
		t.Fatal("expected /users/{userId}/characters/{characterId}/telemetry path in swagger spec")
	}
	if swagger.Paths.Find("/fireteam/sessions") == nil {
		t.Fatal("expected /fireteam/sessions path in swagger spec")
	}
}

func TestMergeSnapshotsSingleAndBatchRequestValidation(t *testing.T) {
	t.Run("rejects empty source IDs with 400", func(t *testing.T) {
		server := Server{SnapshotService: &mockSnapshotMergeAndGetService{}}
		resp, err := server.MergeSnapshots(context.Background(), api.MergeSnapshotsRequestObject{
			SnapshotID: "target-1",
			Params:     api.MergeSnapshotsParams{XUserID: "user-1"},
			Body:       &api.MergeSnapshotsJSONRequestBody{},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if _, ok := resp.(api.MergeSnapshots400JSONResponse); !ok {
			t.Fatalf("expected MergeSnapshots400JSONResponse, got %T", resp)
		}
	})

	t.Run("rejects self-merge in batch with 400", func(t *testing.T) {
		server := Server{SnapshotService: &mockSnapshotMergeAndGetService{}}
		resp, err := server.MergeSnapshots(context.Background(), api.MergeSnapshotsRequestObject{
			SnapshotID: "target-1",
			Params:     api.MergeSnapshotsParams{XUserID: "user-1"},
			Body: &api.MergeSnapshotsJSONRequestBody{
				SourceSnapshotIDs: new([]string{"src-1", "target-1"}),
			},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if _, ok := resp.(api.MergeSnapshots400JSONResponse); !ok {
			t.Fatalf("expected MergeSnapshots400JSONResponse, got %T", resp)
		}
	})

	t.Run("deduplicates single and batch sourceSnapshotIds and forwards X-User-ID", func(t *testing.T) {
		mockSnap := &mockSnapshotMergeAndGetService{}
		server := Server{SnapshotService: mockSnap}
		resp, err := server.MergeSnapshots(context.Background(), api.MergeSnapshotsRequestObject{
			SnapshotID: "target-1",
			Params:     api.MergeSnapshotsParams{XUserID: "user-1"},
			Body: &api.MergeSnapshotsJSONRequestBody{
				SourceSnapshotID:  new("src-1"),
				SourceSnapshotIDs: new([]string{"src-1", "src-2"}),
			},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if _, ok := resp.(api.MergeSnapshots200JSONResponse); !ok {
			t.Fatalf("expected MergeSnapshots200JSONResponse, got %T", resp)
		}
		if mockSnap.capturedUserID != "user-1" || mockSnap.capturedTarget != "target-1" {
			t.Fatalf("unexpected user/target passed to Merge: user=%q target=%q", mockSnap.capturedUserID, mockSnap.capturedTarget)
		}
		if len(mockSnap.capturedSources) != 2 || mockSnap.capturedSources[0] != "src-1" || mockSnap.capturedSources[1] != "src-2" {
			t.Fatalf("expected [src-1 src-2], got %v", mockSnap.capturedSources)
		}
	})

	t.Run("maps InvalidMerge->400, Unauthorized->401, NotFound->404", func(t *testing.T) {
		cases := []struct {
			err      error
			checkTyp func(api.MergeSnapshotsResponseObject) bool
			label    string
		}{
			{
				err: fmt.Errorf("%w: incompatible subclass", snapshot.ErrInvalidMerge),
				checkTyp: func(r api.MergeSnapshotsResponseObject) bool {
					_, ok := r.(api.MergeSnapshots400JSONResponse)
					return ok
				},
				label: "400",
			},
			{
				err: snapshot.ErrUnauthorized,
				checkTyp: func(r api.MergeSnapshotsResponseObject) bool {
					_, ok := r.(api.MergeSnapshots401JSONResponse)
					return ok
				},
				label: "401",
			},
			{
				err: snapshot.ErrNotFound,
				checkTyp: func(r api.MergeSnapshotsResponseObject) bool {
					_, ok := r.(api.MergeSnapshots404JSONResponse)
					return ok
				},
				label: "404",
			},
		}

		for _, tc := range cases {
			server := Server{SnapshotService: &mockSnapshotMergeAndGetService{mergeErr: tc.err}}
			resp, err := server.MergeSnapshots(context.Background(), api.MergeSnapshotsRequestObject{
				SnapshotID: "target-1",
				Params:     api.MergeSnapshotsParams{XUserID: "user-1"},
				Body:       &api.MergeSnapshotsJSONRequestBody{SourceSnapshotID: new("src-1")},
			})
			if err != nil {
				t.Fatalf("unexpected error for %s: %v", tc.label, err)
			}
			if !tc.checkTyp(resp) {
				t.Fatalf("expected %s response for %v, got %T", tc.label, tc.err, resp)
			}
		}
	})
}

func TestGetSimilarSnapshotsAndSimilarCountsHandler(t *testing.T) {
	t.Run("returns 404 when target not found", func(t *testing.T) {
		server := Server{StatsService: &mockStatsService{similarErr: domain.ErrSnapshotNotFound}}
		resp, err := server.GetSimilarSnapshots(context.Background(), api.GetSimilarSnapshotsRequestObject{
			SnapshotID: "missing",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if _, ok := resp.(api.GetSimilarSnapshots404JSONResponse); !ok {
			t.Fatalf("expected GetSimilarSnapshots404JSONResponse, got %T", resp)
		}
	})

	t.Run("returns 200 with target, tiered items, stats, and counts using default params", func(t *testing.T) {
		counts := map[string]int{"target-1": 12, "cand-1": 3}
		statsMap := map[string]domain.PlayerStats{
			"target-1": {KD: domain.StatValuePair{Value: 1.50, Present: true}},
			"cand-1":   {KD: domain.StatValuePair{Value: 2.00, Present: true}},
		}
		diffs := map[string]int{"Recovery": 10}
		statsMock := &mockStatsService{
			similarTarget: domain.CharacterSnapshot{ID: "target-1", Name: "Trials Hawkmoon", Loadout: domain.Loadout{}},
			similarItems: []stats.SimilarSnapshot{
				{
					Snapshot:         domain.CharacterSnapshot{ID: "cand-1", Name: "Offshoot", Loadout: domain.Loadout{}},
					Tier:             stats.SimilarityHigh,
					ExoticArmorMatch: true,
					PowerWeaponMatch: false,
					StatDiffs:        diffs,
				},
			},
			similarCountsMap: counts,
			similarStats:     statsMap,
		}
		server := Server{StatsService: statsMock}
		resp, err := server.GetSimilarSnapshots(context.Background(), api.GetSimilarSnapshotsRequestObject{
			SnapshotID: "target-1",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		okResp, ok := resp.(api.GetSimilarSnapshots200JSONResponse)
		if !ok {
			t.Fatalf("expected GetSimilarSnapshots200JSONResponse, got %T", resp)
		}
		if !statsMock.capturedSimilarParams.IncludeStats || statsMock.capturedSimilarParams.Tier != stats.SimilarTierAll || statsMock.capturedSimilarParams.GameMode != "" {
			t.Fatalf("expected default params (includeStats=true, tier=all, gameMode=''), got %+v", statsMock.capturedSimilarParams)
		}
		if okResp.Target.ID != "target-1" || len(okResp.Items) != 1 || okResp.Items[0].Tier != api.SimilarityTierHigh {
			t.Fatalf("unexpected response payload: %+v", okResp)
		}
		if okResp.Count == nil || (*okResp.Count)["cand-1"] != 3 {
			t.Fatalf("expected candidate count 3, got %+v", okResp.Count)
		}
	})

	t.Run("forwards includeStats=false, tier=high, and gameMode and omits stats/count in JSON", func(t *testing.T) {
		includeStats := false
		tier := api.SimilarTierFilterHigh
		gameMode := api.GameModeTrials
		statsMock := &mockStatsService{
			similarTarget: domain.CharacterSnapshot{ID: "target-1", Name: "Trials Hawkmoon", Loadout: domain.Loadout{}},
			similarItems: []stats.SimilarSnapshot{
				{
					Snapshot:         domain.CharacterSnapshot{ID: "cand-1", Name: "Offshoot", Loadout: domain.Loadout{}},
					Tier:             stats.SimilarityHigh,
					ExoticArmorMatch: true,
				},
			},
		}
		server := Server{StatsService: statsMock}

		resp, err := server.GetSimilarSnapshots(context.Background(), api.GetSimilarSnapshotsRequestObject{
			SnapshotID: "target-1",
			Params: api.GetSimilarSnapshotsParams{
				IncludeStats: &includeStats,
				Tier:         &tier,
				GameMode:     &gameMode,
			},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		okResp, ok := resp.(api.GetSimilarSnapshots200JSONResponse)
		if !ok {
			t.Fatalf("expected GetSimilarSnapshots200JSONResponse, got %T", resp)
		}
		if statsMock.capturedSimilarParams.SnapshotID != "target-1" ||
			statsMock.capturedSimilarParams.IncludeStats != false ||
			statsMock.capturedSimilarParams.Tier != stats.SimilarTierHigh ||
			statsMock.capturedSimilarParams.GameMode != string(api.GameModeTrials) {
			t.Fatalf("unexpected forwarded params: %+v", statsMock.capturedSimilarParams)
		}
		if okResp.Stats != nil || okResp.Count != nil {
			t.Fatalf("expected nil Stats and Count, got stats=%v count=%v", okResp.Stats, okResp.Count)
		}

		raw, err := json.Marshal(okResp)
		if err != nil {
			t.Fatalf("failed to marshal response: %v", err)
		}
		var payload map[string]any
		if err := json.Unmarshal(raw, &payload); err != nil {
			t.Fatalf("failed to unmarshal response: %v", err)
		}
		if _, hasStats := payload["stats"]; hasStats {
			t.Fatalf("expected stats omitted from JSON payload, got %s", string(raw))
		}
		if _, hasCount := payload["count"]; hasCount {
			t.Fatalf("expected count omitted from JSON payload, got %s", string(raw))
		}
	})

	t.Run("GetSnapshots returns similarCounts", func(t *testing.T) {
		simCounts := map[string]int{"snap-a": 2}
		statsMock := &mockStatsService{similarCountsResp: simCounts}
		server := Server{StatsService: statsMock}

		resp, err := server.GetSnapshots(context.Background(), api.GetSnapshotsRequestObject{
			Params: api.GetSnapshotsParams{
				UserID:      "u1",
				CharacterID: "c1",
			},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		okResp, ok := resp.(api.GetSnapshots200JSONResponse)
		if !ok {
			t.Fatalf("expected GetSnapshots200JSONResponse, got %T", resp)
		}
		if okResp.SimilarCounts == nil || (*okResp.SimilarCounts)["snap-a"] != 2 {
			t.Fatalf("expected similarCounts[snap-a]=2, got %+v", okResp.SimilarCounts)
		}
	})
}

func TestHTTPRouterOpenAPIMiddlewareEndpoints(t *testing.T) {
	gin.SetMode(gin.TestMode)
	swagger, err := api.GetSwagger()
	if err != nil {
		t.Fatalf("GetSwagger failed: %v", err)
	}
	swagger.Servers = nil

	snapMock := &mockSnapshotMergeAndGetService{
		snap: domain.CharacterSnapshot{ID: "target-1", Name: "Trials Hawkmoon", Loadout: domain.Loadout{}},
	}
	statsMock := &mockStatsService{}

	server := Server{
		SnapshotService: snapMock,
		StatsService:    statsMock,
	}

	r := gin.New()
	r.ContextWithFallback = true
	r.Use(ginmiddleware.OapiRequestValidatorWithOptions(swagger, &ginmiddleware.Options{
		ErrorHandler: httpadapter.GinValidationErrorHandler,
		Options: openapi3filter.Options{
			AuthenticationFunc: validator.Authenticate,
		},
	}))
	h := api.NewStrictHandler(server, []api.StrictMiddlewareFunc{
		logger.GinStrictMiddleware[api.StrictHandlerFunc],
	})
	api.RegisterHandlersWithOptions(r, h, api.GinServerOptions{
		ErrorHandler: httpadapter.GinParamErrorHandler,
	})

	t.Run("POST /snapshots/{snapshotId}/merge validates batch body and X-User-ID header", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/snapshots/target-1/merge", strings.NewReader(`{"sourceSnapshotIds":["src-1","src-2"]}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-User-ID", "user-1")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d: %s", w.Code, w.Body.String())
		}
	})

	t.Run("POST /snapshots/{snapshotId}/merge rejects missing X-User-ID header", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/snapshots/target-1/merge", strings.NewReader(`{"sourceSnapshotId":"src-1"}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code == http.StatusOK {
			t.Fatalf("expected non-200 when required X-User-ID header is missing, got 200")
		}
	})

	t.Run("GET /snapshots/{snapshotId}/similar allows public read", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/snapshots/target-1/similar", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d: %s", w.Code, w.Body.String())
		}
		if !statsMock.capturedSimilarParams.IncludeStats || statsMock.capturedSimilarParams.Tier != stats.SimilarTierAll || statsMock.capturedSimilarParams.GameMode != "" {
			t.Fatalf("expected default similar params, got %+v", statsMock.capturedSimilarParams)
		}
	})

	t.Run("GET /snapshots/{snapshotId}/similar binds includeStats, tier, and gameMode query params", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/snapshots/target-1/similar?includeStats=false&tier=high&gameMode=trials", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d: %s", w.Code, w.Body.String())
		}
		if statsMock.capturedSimilarParams.SnapshotID != "target-1" ||
			statsMock.capturedSimilarParams.IncludeStats != false ||
			statsMock.capturedSimilarParams.Tier != stats.SimilarTierHigh ||
			statsMock.capturedSimilarParams.GameMode != string(api.GameModeTrials) {
			t.Fatalf("unexpected bound similar params: %+v", statsMock.capturedSimilarParams)
		}
	})

	t.Run("GET /snapshots ignores unknown legacy query params", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/snapshots?userId=u1&characterId=c1&hasSimilar=true", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d: %s", w.Code, w.Body.String())
		}
	})
}

func TestGetUserEndpoint(t *testing.T) {
	t.Run("delegates to UserService.GetProfile and returns 200 with mapped characters", func(t *testing.T) {
		uMock := &mockUserService{
			profileUser: &domain.User{
				ID:                  "u-1",
				DisplayName:         "Guardian",
				UniqueName:          "Guardian#1234",
				PrimaryMembershipID: "4611686018499886480",
				Characters: []domain.Character{
					{ID: "char1", Class: "Titan", Light: 2010},
				},
			},
		}
		server := Server{UserService: uMock}

		resp, err := server.GetUser(context.Background(), api.GetUserRequestObject{UserID: "u-1"})
		if err != nil {
			t.Fatalf("expected GetUser to succeed, got %v", err)
		}
		if uMock.capturedProfileID != "u-1" {
			t.Fatalf("expected GetProfile to receive user ID u-1, got %q", uMock.capturedProfileID)
		}
		okResp, ok := resp.(api.GetUser200JSONResponse)
		if !ok {
			t.Fatalf("expected GetUser200JSONResponse, got %T", resp)
		}
		if okResp.Id != "u-1" || okResp.MembershipId != "4611686018499886480" || len(okResp.Characters) != 1 || okResp.Characters[0].Id != "char1" {
			t.Fatalf("unexpected GetUser 200 payload: %+v", okResp)
		}
	})

	t.Run("maps user.ErrNotFound to 404", func(t *testing.T) {
		server := Server{UserService: &mockUserService{profileErr: user.ErrNotFound}}

		resp, err := server.GetUser(context.Background(), api.GetUserRequestObject{UserID: "missing"})
		if err != nil {
			t.Fatalf("expected typed 404 response, got error: %v", err)
		}
		if _, ok := resp.(api.GetUser404JSONResponse); !ok {
			t.Fatalf("expected GetUser404JSONResponse, got %T", resp)
		}
	})

	t.Run("maps domain.ErrDestinyUnavailable to 503", func(t *testing.T) {
		server := Server{UserService: &mockUserService{profileErr: domain.ErrDestinyUnavailable}}

		resp, err := server.GetUser(context.Background(), api.GetUserRequestObject{UserID: "u-1"})
		if err != nil {
			t.Fatalf("expected typed 503 response, got error: %v", err)
		}
		if _, ok := resp.(api.GetUser503JSONResponse); !ok {
			t.Fatalf("expected GetUser503JSONResponse, got %T", resp)
		}
	})

	t.Run("maps unexpected errors to 500", func(t *testing.T) {
		server := Server{UserService: &mockUserService{profileErr: errors.New("firestore boom")}}

		resp, err := server.GetUser(context.Background(), api.GetUserRequestObject{UserID: "u-1"})
		if err != nil {
			t.Fatalf("expected typed 500 response, got error: %v", err)
		}
		if _, ok := resp.(api.GetUser500JSONResponse); !ok {
			t.Fatalf("expected GetUser500JSONResponse, got %T", resp)
		}
	})
}

func TestBackfillAllUsersCharacterIdsEndpoint(t *testing.T) {
	t.Run("returns 200 with updated and failed counts", func(t *testing.T) {
		server := Server{
			UserService: &mockUserService{
				backfillResult: user.BackfillResult{Updated: 12, Failed: 2},
			},
		}
		resp, err := server.BackfillAllUsersCharacterIds(context.Background(), api.BackfillAllUsersCharacterIdsRequestObject{})
		if err != nil {
			t.Fatalf("expected nil error, got %v", err)
		}
		okResp, ok := resp.(api.BackfillAllUsersCharacterIds200JSONResponse)
		if !ok {
			t.Fatalf("expected BackfillAllUsersCharacterIds200JSONResponse, got %T", resp)
		}
		if okResp.Updated != 12 || okResp.Failed != 2 {
			t.Fatalf("expected Updated=12 Failed=2, got %+v", okResp)
		}
	})

	t.Run("maps errors to 500", func(t *testing.T) {
		server := Server{
			UserService: &mockUserService{
				backfillErr: errors.New("list failed"),
			},
		}
		resp, err := server.BackfillAllUsersCharacterIds(context.Background(), api.BackfillAllUsersCharacterIdsRequestObject{})
		if err != nil {
			t.Fatalf("expected typed 500 response, got error: %v", err)
		}
		if _, ok := resp.(api.BackfillAllUsersCharacterIds500JSONResponse); !ok {
			t.Fatalf("expected BackfillAllUsersCharacterIds500JSONResponse, got %T", resp)
		}
	})
}

type mockCompSessionService struct {
	coresession.CompFinalizationWorkflow
	finalizeErrors map[string]error
	finalizedIDs   []string
}

func (m *mockCompSessionService) FinalizeSession(_ context.Context, sessionID string) error {
	m.finalizedIDs = append(m.finalizedIDs, sessionID)
	if err, ok := m.finalizeErrors[sessionID]; ok {
		return err
	}
	return nil
}

func (m *mockCompSessionService) FinalizeSessions(ctx context.Context, sessionIDs []string) error {
	var nonEmpty []string
	for _, raw := range sessionIDs {
		id := strings.TrimSpace(raw)
		if id != "" {
			nonEmpty = append(nonEmpty, id)
		}
	}
	if len(nonEmpty) == 0 {
		return fmt.Errorf("%w: sessionIds cannot be empty", coresession.ErrInvalidRequest)
	}
	var errs []error
	for _, id := range nonEmpty {
		if err := m.FinalizeSession(ctx, id); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func TestStartSessionAndFinalizeSessionsCompHandlers(t *testing.T) {
	t.Run("StartSession and StartUserSession forward trackComp=true", func(t *testing.T) {
		ftMock := &mockFireteamService{
			startedSession: &fireteam.Session{
				ID:           "ses-1",
				UserID:       "user-1",
				CharacterID:  "char-1",
				Status:       fireteam.SessionStatusPending,
				StartedAt:    time.Now(),
				AggregateIDs: []string{},
				CompTracking: &fireteam.CompTracking{
					Enabled: true,
					Start: &fireteam.CompRankSnapshot{
						Points:       5820,
						DivisionName: "Platinum III",
					},
				},
			},
		}
		server := Server{
			FireteamService:      ftMock,
			SessionStartWorkflow: sessionstart.NewWorkflow(ftMock, nil, nil),
		}

		resp, err := server.StartSession(context.Background(), api.StartSessionRequestObject{
			Params: api.StartSessionParams{XUserID: "user-1", XMembershipID: "4611686018467484863"},
			Body: &api.StartSessionJSONRequestBody{
				UserID:      "user-1",
				CharacterID: "char-1",
				TrackComp:   new(true),
			},
		})
		if err != nil {
			t.Fatalf("StartSession failed: %v", err)
		}
		if !ftMock.capturedTrackComp {
			t.Fatal("expected trackComp=true to be forwarded to FireteamService.StartSession")
		}
		created, ok := resp.(api.StartSession201JSONResponse)
		if !ok || created.CompTracking == nil || !created.CompTracking.Enabled {
			t.Fatalf("expected 201 with CompTracking.Enabled=true, got %+v", resp)
		}

		ftMock.capturedTrackComp = false
		uResp, err := server.StartUserSession(context.Background(), api.StartUserSessionRequestObject{
			UserID: "user-1",
			Params: api.StartUserSessionParams{XUserID: "user-1", XMembershipID: "4611686018467484863"},
			Body: &api.StartUserSessionJSONRequestBody{
				UserID:      "user-1",
				CharacterID: "char-1",
				TrackComp:   new(true),
			},
		})
		if err != nil {
			t.Fatalf("StartUserSession failed: %v", err)
		}
		if !ftMock.capturedTrackComp {
			t.Fatal("expected trackComp=true to be forwarded in StartUserSession")
		}
		uCreated, ok := uResp.(api.StartUserSession201JSONResponse)
		if !ok || uCreated.CompTracking == nil || !uCreated.CompTracking.Enabled {
			t.Fatalf("expected 201 with CompTracking.Enabled=true, got %+v", uResp)
		}
	})

	t.Run("POST /internal/sessions/finalize-comp enforces X-Internal-API-Key, returns 204 on success, 400 on invalid request, and 500 on batch failure", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		swagger, err := api.GetSwagger()
		if err != nil {
			t.Fatalf("GetSwagger failed: %v", err)
		}
		swagger.Servers = nil

		sesMock := &mockCompSessionService{
			finalizeErrors: map[string]error{
				"ses-failed": fmt.Errorf("bungie timeout"),
			},
		}
		server := Server{
			CompFinalizationWorkflow: sesMock,
			InternalAPIKey:           "secret-internal-key",
		}

		r := gin.New()
		r.ContextWithFallback = true
		r.Use(ginmiddleware.OapiRequestValidatorWithOptions(swagger, &ginmiddleware.Options{
			ErrorHandler: httpadapter.GinValidationErrorHandler,
			Options: openapi3filter.Options{
				AuthenticationFunc: validator.Authenticate,
			},
		}))
		h := api.NewStrictHandler(server, []api.StrictMiddlewareFunc{
			logger.GinStrictMiddleware[api.StrictHandlerFunc],
		})
		api.RegisterHandlersWithOptions(r, h, api.GinServerOptions{
			ErrorHandler: httpadapter.GinParamErrorHandler,
		})

		// Missing key -> 401
		reqNoKey := httptest.NewRequest(http.MethodPost, "/internal/sessions/finalize-comp", strings.NewReader(`{"sessionIds":["ses-updated"]}`))
		reqNoKey.Header.Set("Content-Type", "application/json")
		wNoKey := httptest.NewRecorder()
		r.ServeHTTP(wNoKey, reqNoKey)
		if wNoKey.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 when X-Internal-API-Key is missing, got %d: %s", wNoKey.Code, wNoKey.Body.String())
		}

		// Wrong key -> 401
		reqBadKey := httptest.NewRequest(http.MethodPost, "/internal/sessions/finalize-comp", strings.NewReader(`{"sessionIds":["ses-updated"]}`))
		reqBadKey.Header.Set("Content-Type", "application/json")
		reqBadKey.Header.Set("X-Internal-API-Key", "wrong-key")
		wBadKey := httptest.NewRecorder()
		r.ServeHTTP(wBadKey, reqBadKey)
		if wBadKey.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 when X-Internal-API-Key is invalid, got %d: %s", wBadKey.Code, wBadKey.Body.String())
		}

		// Valid key with only blank IDs -> 400 Bad Request
		reqBlank := httptest.NewRequest(http.MethodPost, "/internal/sessions/finalize-comp", strings.NewReader(`{"sessionIds":["  ",""]}`))
		reqBlank.Header.Set("Content-Type", "application/json")
		reqBlank.Header.Set("X-Internal-API-Key", "secret-internal-key")
		wBlank := httptest.NewRecorder()
		r.ServeHTTP(wBlank, reqBlank)
		if wBlank.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 Bad Request for blank sessionIds, got %d: %s", wBlank.Code, wBlank.Body.String())
		}

		// Valid key with clean batch -> 204 No Content
		reqOK := httptest.NewRequest(http.MethodPost, "/internal/sessions/finalize-comp", strings.NewReader(`{"sessionIds":["ses-updated","","ses-skipped"]}`))
		reqOK.Header.Set("Content-Type", "application/json")
		reqOK.Header.Set("X-Internal-API-Key", "secret-internal-key")
		wOK := httptest.NewRecorder()
		r.ServeHTTP(wOK, reqOK)
		if wOK.Code != http.StatusNoContent {
			t.Fatalf("expected 204 No Content, got %d: %s", wOK.Code, wOK.Body.String())
		}
		if len(sesMock.finalizedIDs) != 2 {
			t.Fatalf("expected 2 non-empty session IDs forwarded to FinalizeSession, got %v", sesMock.finalizedIDs)
		}

		// Valid key with failing item -> 500 so server-tick can retry and wide event logs ERROR
		sesMock.finalizedIDs = nil
		reqFail := httptest.NewRequest(http.MethodPost, "/internal/sessions/finalize-comp", strings.NewReader(`{"sessionIds":["ses-updated","ses-failed","ses-skipped"]}`))
		reqFail.Header.Set("Content-Type", "application/json")
		reqFail.Header.Set("X-Internal-API-Key", "secret-internal-key")
		wFail := httptest.NewRecorder()
		r.ServeHTTP(wFail, reqFail)
		if wFail.Code != http.StatusInternalServerError {
			t.Fatalf("expected 500 when batch contains failures, got %d: %s", wFail.Code, wFail.Body.String())
		}
		if len(sesMock.finalizedIDs) != 3 {
			t.Fatalf("expected all 3 non-empty session IDs attempted before returning 500, got %v", sesMock.finalizedIDs)
		}
	})
}

func TestSearchEndpoint(t *testing.T) {
	gin.SetMode(gin.TestMode)
	swagger, err := api.GetSwagger()
	if err != nil {
		t.Fatalf("GetSwagger failed: %v", err)
	}
	swagger.Servers = nil

	userMock := &mockUserService{
		searchResults: []user.SearchResult{
			{
				IsRecorded:          true,
				UserID:              "user-1",
				PrimaryMembershipID: "4611686018467484863",
				DisplayName:         "Weegee",
				UniqueName:          "Weegee#1234",
				AlternateNames:      []string{"WeegeeSteam"},
			},
		},
		searchHasMore: true,
	}
	server := Server{UserService: userMock}

	r := gin.New()
	r.ContextWithFallback = true
	r.Use(logger.CanonicalLogger())
	r.Use(ginmiddleware.OapiRequestValidatorWithOptions(swagger, &ginmiddleware.Options{
		ErrorHandler: httpadapter.GinValidationErrorHandler,
		Options: openapi3filter.Options{
			AuthenticationFunc: validator.Authenticate,
		},
	}))
	h := api.NewStrictHandler(server, []api.StrictMiddlewareFunc{
		logger.GinStrictMiddleware[api.StrictHandlerFunc],
	})
	api.RegisterHandlersWithOptions(r, h, api.GinServerOptions{
		ErrorHandler: httpadapter.GinParamErrorHandler,
	})

	t.Run("public unauthenticated POST /search returns 200 with results and hasMore", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/search", strings.NewReader(`{"prefix":"  Weegee  ","page":0}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("expected 200 OK without auth headers, got %d: %s", w.Code, w.Body.String())
		}
		if userMock.capturedSearchQuery != "Weegee" || userMock.capturedSearchPage != 0 {
			t.Errorf("expected trimmed query=Weegee page=0, got query=%q page=%d", userMock.capturedSearchQuery, userMock.capturedSearchPage)
		}
		body := w.Body.String()
		if !strings.Contains(body, `"isRecorded":true`) || !strings.Contains(body, `"hasMore":true`) {
			t.Errorf("unexpected response body: %s", body)
		}
	})

	t.Run("whitespace-only prefix returns 400", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/search", strings.NewReader(`{"prefix":"   ","page":0}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 Bad Request for whitespace prefix, got %d: %s", w.Code, w.Body.String())
		}
	})

	t.Run("negative page returns 400", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/search", strings.NewReader(`{"prefix":"Weegee","page":-1}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 Bad Request for negative page, got %d: %s", w.Code, w.Body.String())
		}
	})

	t.Run("service error returns 500", func(t *testing.T) {
		userMock.searchErr = fmt.Errorf("firestore unavailable")
		defer func() { userMock.searchErr = nil }()

		req := httptest.NewRequest(http.MethodPost, "/search", strings.NewReader(`{"prefix":"Weegee","page":0}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusInternalServerError {
			t.Fatalf("expected 500 Internal Server Error, got %d: %s", w.Code, w.Body.String())
		}
	})
}

type mockTickSessionService struct {
	capturedOpts ticker.Options
	calls        int
	result       *ticker.Result
	err          error
}

func (m *mockTickSessionService) Run(_ context.Context, opts ticker.Options) (ticker.Result, error) {
	m.calls++
	m.capturedOpts = opts
	if m.err != nil {
		return ticker.Result{}, m.err
	}
	if m.result != nil {
		return *m.result, nil
	}
	return ticker.Result{
		DryRun:     opts.DryRun,
		DurationMs: 12,
	}, nil
}

func TestRunSessionTickHandler(t *testing.T) {
	gin.SetMode(gin.TestMode)
	swagger, err := api.GetSwagger()
	if err != nil {
		t.Fatalf("GetSwagger failed: %v", err)
	}
	swagger.Servers = nil

	newRouter := func(srv Server) *gin.Engine {
		r := gin.New()
		r.ContextWithFallback = true
		r.Use(ginmiddleware.OapiRequestValidatorWithOptions(swagger, &ginmiddleware.Options{
			ErrorHandler: httpadapter.GinValidationErrorHandler,
			Options: openapi3filter.Options{
				AuthenticationFunc: validator.Authenticate,
			},
		}))
		h := api.NewStrictHandler(srv, []api.StrictMiddlewareFunc{
			logger.GinStrictMiddleware[api.StrictHandlerFunc],
		})
		api.RegisterHandlersWithOptions(r, h, api.GinServerOptions{
			ErrorHandler: httpadapter.GinParamErrorHandler,
		})
		return r
	}

	t.Run("missing or invalid X-Internal-API-Key returns 401", func(t *testing.T) {
		sesMock := &mockTickSessionService{}
		r := newRouter(Server{
			SessionTicker:  sesMock,
			InternalAPIKey: "secret-tick-key",
		})

		// Missing header
		reqMissing := httptest.NewRequest(http.MethodPost, "/internal/sessions/tick", strings.NewReader(`{}`))
		reqMissing.Header.Set("Content-Type", "application/json")
		wMissing := httptest.NewRecorder()
		r.ServeHTTP(wMissing, reqMissing)
		if wMissing.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 when key missing, got %d: %s", wMissing.Code, wMissing.Body.String())
		}

		// Empty header directly on handler -> 401
		emptyKey := ""
		emptyResp, err := (Server{
			SessionTicker:  sesMock,
			InternalAPIKey: "secret-tick-key",
		}).RunSessionTick(context.Background(), api.RunSessionTickRequestObject{
			Params: api.RunSessionTickParams{XInternalAPIKey: &emptyKey},
		})
		if err != nil {
			t.Fatalf("RunSessionTick with empty key returned unexpected error: %v", err)
		}
		if _, ok := emptyResp.(api.RunSessionTick401JSONResponse); !ok {
			t.Fatalf("expected 401 when key empty, got %T", emptyResp)
		}

		// Invalid key
		reqBad := httptest.NewRequest(http.MethodPost, "/internal/sessions/tick", strings.NewReader(`{}`))
		reqBad.Header.Set("Content-Type", "application/json")
		reqBad.Header.Set("X-Internal-API-Key", "wrong-key")
		wBad := httptest.NewRecorder()
		r.ServeHTTP(wBad, reqBad)
		if wBad.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 when key invalid, got %d: %s", wBad.Code, wBad.Body.String())
		}

		// Unconfigured Server.InternalAPIKey
		rNoServerKey := newRouter(Server{
			SessionTicker:  sesMock,
			InternalAPIKey: "",
		})
		reqUnconf := httptest.NewRequest(http.MethodPost, "/internal/sessions/tick", strings.NewReader(`{}`))
		reqUnconf.Header.Set("Content-Type", "application/json")
		reqUnconf.Header.Set("X-Internal-API-Key", "secret-tick-key")
		wUnconf := httptest.NewRecorder()
		rNoServerKey.ServeHTTP(wUnconf, reqUnconf)
		if wUnconf.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 when server InternalAPIKey is empty, got %d: %s", wUnconf.Code, wUnconf.Body.String())
		}

		if sesMock.calls != 0 {
			t.Fatalf("expected 0 RunTick calls on unauthorized requests, got %d", sesMock.calls)
		}
	})

	t.Run("default options via empty JSON object and nil Body return 200", func(t *testing.T) {
		sesMock := &mockTickSessionService{
			result: &ticker.Result{
				TotalSessions:           28,
				SessionsProcessed:       13,
				SessionsSkipped:         2,
				SessionsStaleEnded:      3,
				SessionsStaleDeleted:    4,
				SessionsInactiveDeleted: 5,
				SessionsErrored:         1,
				LoadoutsSaved:           11,
				LoadoutsFailed:          7,
				ActivitiesFoundTotal:    19,
				AggregatesAddedTotal:    17,
				CompFinalizedCount:      6,
				EmptySessionsCleaned:    8,
				ErrorsTotal:             9,
				DurationMs:              42,
			},
		}
		srv := Server{
			SessionTicker:  sesMock,
			InternalAPIKey: "secret-tick-key",
		}
		r := newRouter(srv)

		req := httptest.NewRequest(http.MethodPost, "/internal/sessions/tick", strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Internal-API-Key", "secret-tick-key")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d: %s", w.Code, w.Body.String())
		}
		if sesMock.capturedOpts.DryRun || sesMock.capturedOpts.SkipSave {
			t.Fatalf("expected default options (false, false), got %+v", sesMock.capturedOpts)
		}

		var got api.SessionTickResponse
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatalf("failed to unmarshal response: %v", err)
		}
		if want := api.SessionTickResponse(*sesMock.result); got != want {
			t.Fatalf("unexpected SessionTickResponse: got %+v, want %+v", got, want)
		}

		// Direct call with nil Body
		key := "secret-tick-key"
		directResp, err := srv.RunSessionTick(clog.NewContext(context.Background()), api.RunSessionTickRequestObject{
			Params: api.RunSessionTickParams{XInternalAPIKey: &key},
			Body:   nil,
		})
		if err != nil {
			t.Fatalf("RunSessionTick with nil body failed: %v", err)
		}
		if _, ok := directResp.(api.RunSessionTick200JSONResponse); !ok {
			t.Fatalf("expected RunSessionTick200JSONResponse, got %T", directResp)
		}
		if sesMock.capturedOpts.DryRun || sesMock.capturedOpts.SkipSave {
			t.Fatalf("expected default options for nil body, got %+v", sesMock.capturedOpts)
		}

		// Empty HTTP body rejected with 400 per OpenAPI required requestBody
		reqEmpty := httptest.NewRequest(http.MethodPost, "/internal/sessions/tick", nil)
		reqEmpty.Header.Set("Content-Type", "application/json")
		reqEmpty.Header.Set("X-Internal-API-Key", "secret-tick-key")
		wEmpty := httptest.NewRecorder()
		r.ServeHTTP(wEmpty, reqEmpty)
		if wEmpty.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 Bad Request when required JSON body is omitted, got %d: %s", wEmpty.Code, wEmpty.Body.String())
		}
	})

	t.Run("explicit dryRun and skipSave options are forwarded and enriched via clog", func(t *testing.T) {
		sesMock := &mockTickSessionService{
			result: &ticker.Result{
				DryRun:        true,
				TotalSessions: 2,
				DurationMs:    15,
			},
		}
		srv := Server{
			SessionTicker:  sesMock,
			InternalAPIKey: "secret-tick-key",
		}
		r := newRouter(srv)

		req := httptest.NewRequest(http.MethodPost, "/internal/sessions/tick", strings.NewReader(`{"dryRun":true,"skipSave":true}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Internal-API-Key", "secret-tick-key")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d: %s", w.Code, w.Body.String())
		}
		if !sesMock.capturedOpts.DryRun || !sesMock.capturedOpts.SkipSave {
			t.Fatalf("expected TickOptions{DryRun: true, SkipSave: true}, got %+v", sesMock.capturedOpts)
		}

		// Verify clog enrichment directly
		ctx := clog.NewContext(context.Background())
		key := "secret-tick-key"
		_, err := srv.RunSessionTick(ctx, api.RunSessionTickRequestObject{
			Params: api.RunSessionTickParams{XInternalAPIKey: &key},
			Body: &api.RunSessionTickJSONRequestBody{
				DryRun:   new(true),
				SkipSave: new(true),
			},
		})
		if err != nil {
			t.Fatalf("RunSessionTick failed: %v", err)
		}
		if !clog.BagFromContext(ctx).HasGroup("request") {
			t.Fatal("expected request group enriched on clog FieldBag")
		}
	})

	t.Run("service error maps to 500 JSON response", func(t *testing.T) {
		sesMock := &mockTickSessionService{
			err: fmt.Errorf("firestore unavailable"),
		}
		r := newRouter(Server{
			SessionTicker:  sesMock,
			InternalAPIKey: "secret-tick-key",
		})

		req := httptest.NewRequest(http.MethodPost, "/internal/sessions/tick", strings.NewReader(`{"dryRun":false}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Internal-API-Key", "secret-tick-key")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusInternalServerError {
			t.Fatalf("expected 500 Internal Server Error, got %d: %s", w.Code, w.Body.String())
		}
		var errResp api.OneTrickError
		if err := json.Unmarshal(w.Body.Bytes(), &errResp); err != nil {
			t.Fatalf("failed to unmarshal OneTrickError: %v", err)
		}
		if !strings.Contains(errResp.Message, "firestore unavailable") {
			t.Fatalf("expected error message to include service error, got %q", errResp.Message)
		}
	})
}

type mockSnapshotHandlerService struct {
	snapshot.Service
	backfillRes    snapshot.BackfillResult
	backfillErr    error
	updatedSnap    domain.CharacterSnapshot
	updateErr      error
	deleteErr      error
	capturedUserID string
	capturedSnapID string
	capturedUpdIn  snapshot.UpdateInput
}

func (m *mockSnapshotHandlerService) BackfillSnapshotInfo(_ context.Context) (snapshot.BackfillResult, error) {
	if m.backfillErr != nil {
		return snapshot.BackfillResult{}, m.backfillErr
	}
	return m.backfillRes, nil
}

func (m *mockSnapshotHandlerService) Update(_ context.Context, userID, snapshotID string, input snapshot.UpdateInput) (domain.CharacterSnapshot, error) {
	m.capturedUserID = userID
	m.capturedSnapID = snapshotID
	m.capturedUpdIn = input
	if m.updateErr != nil {
		return domain.CharacterSnapshot{}, m.updateErr
	}
	return m.updatedSnap, nil
}

func (m *mockSnapshotHandlerService) Delete(_ context.Context, snapshotID, userID string) error {
	m.capturedSnapID = snapshotID
	m.capturedUserID = userID
	return m.deleteErr
}

func TestBackfillUpdateAndDeleteSnapshotHandlers(t *testing.T) {
	t.Run("BackfillSnapshotInfo delegates to SnapshotService and maps counts", func(t *testing.T) {
		srv := Server{
			SnapshotService: &mockSnapshotHandlerService{
				backfillRes: snapshot.BackfillResult{TotalSnapshots: 5, Updated: 4, Failed: 1},
			},
		}

		resp, err := srv.BackfillSnapshotInfo(context.Background(), api.BackfillSnapshotInfoRequestObject{})
		if err != nil {
			t.Fatalf("BackfillSnapshotInfo failed: %v", err)
		}
		okResp, ok := resp.(api.BackfillSnapshotInfo200JSONResponse)
		if !ok || okResp.Updated != 4 || okResp.Failed != 1 {
			t.Fatalf("expected Updated=4 Failed=1, got %+v", resp)
		}
	})

	t.Run("UpdateSnapshot maps 200, 400 nil body, 401 unauthorized, and 404 not found", func(t *testing.T) {
		srv := Server{}
		respNil, err := srv.UpdateSnapshot(context.Background(), api.UpdateSnapshotRequestObject{
			SnapshotID: "snap-1",
			Params:     api.UpdateSnapshotParams{XUserID: "user-1"},
		})
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if _, ok := respNil.(api.UpdateSnapshot400JSONResponse); !ok {
			t.Fatalf("expected 400 on nil body, got %T", respNil)
		}

		mockSvc := &mockSnapshotHandlerService{
			updatedSnap: domain.CharacterSnapshot{
				ID:          "snap-1",
				Name:        "Renamed",
				Description: "Updated notes",
				UserID:      "user-1",
				CharacterID: "char-1",
				Loadout:     domain.Loadout{},
			},
		}
		srv.SnapshotService = mockSvc
		respOK, err := srv.UpdateSnapshot(context.Background(), api.UpdateSnapshotRequestObject{
			SnapshotID: "snap-1",
			Params:     api.UpdateSnapshotParams{XUserID: "user-1"},
			Body:       &api.UpdateSnapshotJSONRequestBody{Name: "Renamed", Description: new("Updated notes")},
		})
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		okResp, ok := respOK.(api.UpdateSnapshot200JSONResponse)
		if !ok || okResp.Name != "Renamed" || okResp.Description == nil || *okResp.Description != "Updated notes" {
			t.Fatalf("unexpected UpdateSnapshot 200 response: %+v", respOK)
		}
		if mockSvc.capturedUserID != "user-1" || mockSvc.capturedSnapID != "snap-1" || mockSvc.capturedUpdIn.Name != "Renamed" {
			t.Fatalf("unexpected forwarded Update args: user=%q snap=%q in=%+v", mockSvc.capturedUserID, mockSvc.capturedSnapID, mockSvc.capturedUpdIn)
		}

		mockSvc.updateErr = snapshot.ErrUnauthorized
		resp401, _ := srv.UpdateSnapshot(context.Background(), api.UpdateSnapshotRequestObject{
			SnapshotID: "snap-1",
			Params:     api.UpdateSnapshotParams{XUserID: "intruder"},
			Body:       &api.UpdateSnapshotJSONRequestBody{Name: "Hack"},
		})
		if _, ok := resp401.(api.UpdateSnapshot401JSONResponse); !ok {
			t.Fatalf("expected 401 response, got %T", resp401)
		}

		mockSvc.updateErr = snapshot.ErrNotFound
		resp404, _ := srv.UpdateSnapshot(context.Background(), api.UpdateSnapshotRequestObject{
			SnapshotID: "missing",
			Params:     api.UpdateSnapshotParams{XUserID: "user-1"},
			Body:       &api.UpdateSnapshotJSONRequestBody{Name: "Missing"},
		})
		if _, ok := resp404.(api.UpdateSnapshot404JSONResponse); !ok {
			t.Fatalf("expected 404 response, got %T", resp404)
		}
	})

	t.Run("DeleteSnapshot maps 204, 401, and 404", func(t *testing.T) {
		mockSvc := &mockSnapshotHandlerService{}
		srv := Server{SnapshotService: mockSvc}

		resp204, err := srv.DeleteSnapshot(context.Background(), api.DeleteSnapshotRequestObject{
			SnapshotID: "snap-1",
			Params:     api.DeleteSnapshotParams{XUserID: "user-1"},
		})
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if _, ok := resp204.(api.DeleteSnapshot204Response); !ok {
			t.Fatalf("expected 204 response, got %T", resp204)
		}

		mockSvc.deleteErr = snapshot.ErrUnauthorized
		resp401, _ := srv.DeleteSnapshot(context.Background(), api.DeleteSnapshotRequestObject{
			SnapshotID: "snap-1",
			Params:     api.DeleteSnapshotParams{XUserID: "intruder"},
		})
		if _, ok := resp401.(api.DeleteSnapshot401JSONResponse); !ok {
			t.Fatalf("expected 401 response, got %T", resp401)
		}

		mockSvc.deleteErr = snapshot.ErrNotFound
		resp404, _ := srv.DeleteSnapshot(context.Background(), api.DeleteSnapshotRequestObject{
			SnapshotID: "missing",
			Params:     api.DeleteSnapshotParams{XUserID: "user-1"},
		})
		if _, ok := resp404.(api.DeleteSnapshot404JSONResponse); !ok {
			t.Fatalf("expected 404 response, got %T", resp404)
		}
	})
}

type mockTelemetryService struct {
	result        telemetry.Result
	err           error
	capturedQuery telemetry.Query
	calls         int
}

func (m *mockTelemetryService) GetCharacterTelemetry(_ context.Context, query telemetry.Query) (telemetry.Result, error) {
	m.calls++
	m.capturedQuery = query
	if m.err != nil {
		return telemetry.Result{}, m.err
	}
	return m.result, nil
}

func TestGetCharacterTelemetryHandler(t *testing.T) {
	period := time.Date(2026, 11, 20, 4, 12, 33, 0, time.UTC)

	t.Run("converts request params and returns 200 DTO with optional fields", func(t *testing.T) {
		mockSvc := &mockTelemetryService{
			result: telemetry.Result{
				Matches: []telemetry.Match{
					{
						ActivityID:           "15482930123",
						Period:               period,
						Location:             "Javelin-4",
						Activity:             "Trials of Osiris",
						EstimatedGameMode:    telemetry.GameModeTrials,
						Kills:                14,
						Deaths:               5,
						Assists:              6,
						Won:                  true,
						TimePlayedSeconds:    512,
						HasTimePlayedSeconds: true,
						SessionID:            "sess_987xyz",
						SnapshotID:           "snap_abc123",
						OriginalSnapshotID:   "snap_orig",
						SnapshotConfidence:   telemetry.ConfidenceHigh,
						WeaponKills:          map[int64]int{1001: 8},
						WeaponPrecisionKills: map[int64]int{1001: 5},
					},
					{
						ActivityID:         "15482930124",
						Period:             period.Add(time.Minute),
						Location:           "Burnout",
						Activity:           "Control",
						Kills:              10,
						Deaths:             8,
						Assists:            2,
						Won:                false,
						SnapshotConfidence: telemetry.ConfidenceNoMatch,
					},
				},
				Snapshots: map[string]telemetry.SnapshotSummary{
					"snap_abc123": {
						ID:   "snap_abc123",
						Name: "Solar Hand Cannon",
						Kinetic: &telemetry.WeaponSummary{
							ItemHash:   1001,
							Name:       "Rose",
							TierType:   5,
							InstanceID: "inst-rose-1",
							TraitPerks: []telemetry.TraitPerk{{Hash: 201, Name: "Slideshot"}},
						},
					},
					"snap_orig": {ID: "snap_orig", Name: "Pre-Merge Solar"},
				},
				Weapons: map[int64]telemetry.WeaponSummary{
					1001: {ItemHash: 1001, Name: "Rose", TierType: 5},
				},
				TotalCount: 248,
				Truncated:  true,
			},
		}
		srv := Server{TelemetryService: mockSvc, TelemetryCacheTTL: 60 * time.Second}
		from := period.Add(-time.Hour)
		to := period.Add(time.Hour)
		ctx := clog.NewContext(context.Background())

		resp, err := srv.GetCharacterTelemetry(ctx, api.GetCharacterTelemetryRequestObject{
			UserID:      "u1",
			CharacterID: "c1",
			Params: api.GetCharacterTelemetryParams{
				From:       &from,
				To:         &to,
				GameMode:   new(api.GameModeTrials),
				SnapshotID: new("snap_abc123"),
				Limit:      new(250),
			},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		okResp, ok := resp.(api.GetCharacterTelemetry200JSONResponse)
		if !ok {
			t.Fatalf("expected 200 response, got %T", resp)
		}
		if mockSvc.capturedQuery.UserID != "u1" || mockSvc.capturedQuery.CharacterID != "c1" || mockSvc.capturedQuery.GameMode != telemetry.GameModeTrials || mockSvc.capturedQuery.SnapshotID != "snap_abc123" || mockSvc.capturedQuery.Limit != 250 {
			t.Fatalf("unexpected query passed to service: %+v", mockSvc.capturedQuery)
		}
		if okResp.Headers.CacheControl != "public, max-age=60" || okResp.Headers.CDNCacheControl != "public, max-age=60" {
			t.Fatalf("unexpected cache headers: %+v", okResp.Headers)
		}
		if len(okResp.Body.Matches) != 2 || okResp.Body.TotalCount != 248 || !okResp.Body.Truncated {
			t.Fatalf("unexpected response summary: %+v", okResp.Body)
		}
		m0 := okResp.Body.Matches[0]
		if m0.EstimatedGameMode == nil || *m0.EstimatedGameMode != api.GameModeTrials || m0.TimePlayedSeconds == nil || *m0.TimePlayedSeconds != 512 || m0.SessionID == nil || *m0.SessionID != "sess_987xyz" || m0.SnapshotID == nil || *m0.SnapshotID != "snap_abc123" || m0.OriginalSnapshotID == nil || *m0.OriginalSnapshotID != "snap_orig" || m0.SnapshotConfidence == nil || *m0.SnapshotConfidence != api.HighConfidenceLevel || m0.WeaponKills == nil || (*m0.WeaponKills)["1001"] != 8 || m0.WeaponPrecisionKills == nil || (*m0.WeaponPrecisionKills)["1001"] != 5 {
			t.Fatalf("unexpected match[0] DTO: %+v", m0)
		}
		m1 := okResp.Body.Matches[1]
		if m1.EstimatedGameMode != nil || m1.TimePlayedSeconds != nil || m1.SessionID != nil || m1.SnapshotID != nil || m1.OriginalSnapshotID != nil || m1.WeaponKills != nil || m1.WeaponPrecisionKills != nil || m1.SnapshotConfidence == nil || *m1.SnapshotConfidence != api.NoMatchConfidenceLevel {
			t.Fatalf("unexpected match[1] DTO: %+v", m1)
		}
		snapABC := okResp.Body.Snapshots["snap_abc123"]
		if snapABC.Name != "Solar Hand Cannon" || snapABC.Kinetic == nil || snapABC.Kinetic.InstanceID == nil || *snapABC.Kinetic.InstanceID != "inst-rose-1" || snapABC.Kinetic.TraitPerks == nil || len(*snapABC.Kinetic.TraitPerks) != 1 || (*snapABC.Kinetic.TraitPerks)[0].Name != "Slideshot" || okResp.Body.Snapshots["snap_orig"].Name != "Pre-Merge Solar" {
			t.Fatalf("unexpected snapshots DTO: %+v", okResp.Body.Snapshots)
		}
		if okResp.Body.Weapons["1001"].Name != "Rose" {
			t.Fatalf("unexpected weapons DTO: %+v", okResp.Body.Weapons)
		}

		reqAttrs := make(map[string]string)
		for _, attr := range clog.BagFromContext(ctx).Attrs() {
			if attr.Key == "request" {
				for _, child := range attr.Value.Group() {
					reqAttrs[child.Key] = child.Value.String()
				}
			}
		}
		if reqAttrs["from"] != from.Format(time.RFC3339) || reqAttrs["to"] != to.Format(time.RFC3339) {
			t.Fatalf("expected request.from=%q and request.to=%q, got %+v", from.Format(time.RFC3339), to.Format(time.RFC3339), reqAttrs)
		}
	})

	t.Run("rejects explicit limit < 1 or > 2000 with 400 before calling service", func(t *testing.T) {
		for _, badLimit := range []int{0, -5, telemetry.MaxLimit + 1} {
			mockSvc := &mockTelemetryService{}
			srv := Server{TelemetryService: mockSvc}
			resp, err := srv.GetCharacterTelemetry(context.Background(), api.GetCharacterTelemetryRequestObject{
				UserID:      "u1",
				CharacterID: "c1",
				Params:      api.GetCharacterTelemetryParams{Limit: new(badLimit)},
			})
			if err != nil {
				t.Fatalf("unexpected error for limit=%d: %v", badLimit, err)
			}
			if _, ok := resp.(api.GetCharacterTelemetry400JSONResponse); !ok {
				t.Fatalf("expected 400 response for limit=%d, got %T", badLimit, resp)
			}
			if mockSvc.calls != 0 {
				t.Fatalf("expected service not to be called for limit=%d", badLimit)
			}
		}
	})

	t.Run("maps ErrInvalidQuery->400, ErrNotFound->404, internal error->500", func(t *testing.T) {
		cases := []struct {
			name  string
			err   error
			check func(api.GetCharacterTelemetryResponseObject) bool
		}{
			{
				name: "400",
				err:  fmt.Errorf("%w: from must not be after to", telemetry.ErrInvalidQuery),
				check: func(r api.GetCharacterTelemetryResponseObject) bool {
					_, ok := r.(api.GetCharacterTelemetry400JSONResponse)
					return ok
				},
			},
			{
				name: "404",
				err:  fmt.Errorf("user missing: %w", telemetry.ErrNotFound),
				check: func(r api.GetCharacterTelemetryResponseObject) bool {
					_, ok := r.(api.GetCharacterTelemetry404JSONResponse)
					return ok
				},
			},
			{
				name: "500",
				err:  errors.New("firestore unavailable"),
				check: func(r api.GetCharacterTelemetryResponseObject) bool {
					_, ok := r.(api.GetCharacterTelemetry500JSONResponse)
					return ok
				},
			},
		}
		for _, tc := range cases {
			srv := Server{TelemetryService: &mockTelemetryService{err: tc.err}}
			resp, err := srv.GetCharacterTelemetry(context.Background(), api.GetCharacterTelemetryRequestObject{
				UserID:      "u1",
				CharacterID: "c1",
			})
			if err != nil {
				t.Fatalf("unexpected error for %s: %v", tc.name, err)
			}
			if !tc.check(resp) {
				t.Fatalf("expected %s response, got %T", tc.name, resp)
			}
		}
	})
}

func TestHTTPRouterCharacterTelemetryEndpoint(t *testing.T) {
	gin.SetMode(gin.TestMode)
	swagger, err := api.GetSwagger()
	if err != nil {
		t.Fatalf("GetSwagger failed: %v", err)
	}
	swagger.Servers = nil

	mockSvc := &mockTelemetryService{}
	server := Server{TelemetryService: mockSvc, TelemetryCacheTTL: 60 * time.Second}

	r := gin.New()
	r.ContextWithFallback = true
	r.Use(ginmiddleware.OapiRequestValidatorWithOptions(swagger, &ginmiddleware.Options{
		ErrorHandler: httpadapter.GinValidationErrorHandler,
		Options: openapi3filter.Options{
			AuthenticationFunc: validator.Authenticate,
		},
	}))
	h := api.NewStrictHandler(server, []api.StrictMiddlewareFunc{
		logger.GinStrictMiddleware[api.StrictHandlerFunc],
	})
	api.RegisterHandlersWithOptions(r, h, api.GinServerOptions{
		ErrorHandler: httpadapter.GinParamErrorHandler,
	})

	t.Run("public GET returns 200 with empty matches array and snapshots object", func(t *testing.T) {
		mockSvc.err = nil
		mockSvc.result = telemetry.Result{Matches: []telemetry.Match{}, Snapshots: map[string]telemetry.SnapshotSummary{}}
		req := httptest.NewRequest(http.MethodGet, "/users/u1/characters/c1/telemetry", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d: %s", w.Code, w.Body.String())
		}
		if got := w.Header().Get("Cache-Control"); got != "public, max-age=60" {
			t.Fatalf("expected Cache-Control header, got %q", got)
		}
		if got := w.Header().Get("CDN-Cache-Control"); got != "public, max-age=60" {
			t.Fatalf("expected CDN-Cache-Control header, got %q", got)
		}
		var body map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("failed decoding JSON body: %v", err)
		}
		if matches, ok := body["matches"].([]any); !ok || len(matches) != 0 {
			t.Fatalf("expected empty JSON array for matches, got %#v", body["matches"])
		}
		if snaps, ok := body["snapshots"].(map[string]any); !ok || len(snaps) != 0 {
			t.Fatalf("expected empty JSON object for snapshots, got %#v", body["snapshots"])
		}
	})

	t.Run("rejects malformed timestamp, invalid gameMode, and out-of-range limit with 400", func(t *testing.T) {
		badURLs := []string{
			"/users/u1/characters/c1/telemetry?from=not-a-timestamp",
			"/users/u1/characters/c1/telemetry?gameMode=gambit",
			"/users/u1/characters/c1/telemetry?limit=0",
			"/users/u1/characters/c1/telemetry?limit=2001",
		}
		for _, url := range badURLs {
			req := httptest.NewRequest(http.MethodGet, url, nil)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("expected 400 for %s, got %d: %s", url, w.Code, w.Body.String())
			}
			if got := w.Header().Get("Cache-Control"); got != "no-store" {
				t.Fatalf("expected Cache-Control: no-store on 400 for %s, got %q", url, got)
			}
			if got := w.Header().Get("CDN-Cache-Control"); got != "" {
				t.Fatalf("expected no CDN-Cache-Control header on 400 for %s, got %q", url, got)
			}
		}
	})

	t.Run("returns 400 when from > to", func(t *testing.T) {
		mockSvc.err = fmt.Errorf("%w: from must not be after to", telemetry.ErrInvalidQuery)
		req := httptest.NewRequest(http.MethodGet, "/users/u1/characters/c1/telemetry?from=2026-11-21T00:00:00Z&to=2026-11-20T00:00:00Z", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for from > to, got %d: %s", w.Code, w.Body.String())
		}
		if got := w.Header().Get("Cache-Control"); got != "no-store" {
			t.Fatalf("expected Cache-Control: no-store on 400, got %q", got)
		}
		if got := w.Header().Get("CDN-Cache-Control"); got != "" {
			t.Fatalf("expected no CDN-Cache-Control header on 400, got %q", got)
		}
	})

	t.Run("returns Cache-Control: no-store on 404 and 500", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			err  error
			code int
		}{
			{name: "404", err: fmt.Errorf("missing: %w", telemetry.ErrNotFound), code: http.StatusNotFound},
			{name: "500", err: errors.New("boom"), code: http.StatusInternalServerError},
		} {
			mockSvc.err = tc.err
			req := httptest.NewRequest(http.MethodGet, "/users/u1/characters/c1/telemetry", nil)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != tc.code {
				t.Fatalf("%s: expected %d, got %d", tc.name, tc.code, w.Code)
			}
			if got := w.Header().Get("Cache-Control"); got != "no-store" {
				t.Fatalf("%s: expected Cache-Control: no-store, got %q", tc.name, got)
			}
			if got := w.Header().Get("CDN-Cache-Control"); got != "" {
				t.Fatalf("%s: expected no CDN-Cache-Control header, got %q", tc.name, got)
			}
		}
	})
}

func TestGetFireteamEndpoint(t *testing.T) {
	gin.SetMode(gin.TestMode)
	swagger, err := api.GetSwagger()
	if err != nil {
		t.Fatalf("GetSwagger failed: %v", err)
	}
	swagger.Servers = nil

	newRouterWithAuth := func(ftMock *mockFireteamService, authMock *mockAuthWorkflow) *gin.Engine {
		if authMock == nil {
			authMock = &mockAuthWorkflow{
				verifyUser: domain.User{
					ID:                  "u-1",
					PrimaryMembershipID: "4611686018467484863",
				},
			}
		}
		server := Server{
			AuthWorkflow:    authMock,
			FireteamService: ftMock,
		}
		r := gin.New()
		r.ContextWithFallback = true
		r.Use(logger.CanonicalLogger())
		r.Use(ginmiddleware.OapiRequestValidatorWithOptions(swagger, &ginmiddleware.Options{
			ErrorHandler: httpadapter.GinValidationErrorHandler,
			Options: openapi3filter.Options{
				AuthenticationFunc: validator.Authenticate,
			},
		}))
		h := api.NewStrictHandler(server, []api.StrictMiddlewareFunc{
			logger.GinStrictMiddleware[api.StrictHandlerFunc],
		})
		api.RegisterHandlersWithOptions(r, h, api.GinServerOptions{
			ErrorHandler: httpadapter.GinParamErrorHandler,
		})
		return r
	}
	newRouter := func(ftMock *mockFireteamService) *gin.Engine {
		return newRouterWithAuth(ftMock, nil)
	}

	t.Run("200 returns members converted to OpenAPI DTOs with activeSessions", func(t *testing.T) {
		startedAt := time.Date(2026, 5, 1, 20, 0, 0, 0, time.UTC)
		ftMock := &mockFireteamService{
			members: []fireteam.Member{
				{
					ID:           "u-1",
					MembershipID: "4611686018467484863",
					DisplayName:  "GuardianOne",
					Characters: []fireteam.Character{
						{
							ID:          "char-1",
							Class:       "Hunter",
							Light:       2010,
							EmblemColor: fireteam.Color{Red: 10, Green: 20, Blue: 30, Alpha: 255},
							Stats: map[string]fireteam.ClassStat{
								"mobility": {Name: "Mobility", Value: 100, HasIcon: true},
							},
						},
					},
					ActiveSessions: []fireteam.ActiveSession{
						{
							SessionID:   "ses-1",
							UserID:      "u-1",
							CharacterID: "char-1",
							StartedAt:   startedAt,
							TrackComp:   true,
						},
					},
				},
				{
					ID:             "u-2",
					MembershipID:   "4611686018467484002",
					DisplayName:    "GuardianTwo",
					Characters:     nil,
					ActiveSessions: []fireteam.ActiveSession{},
				},
			},
		}

		r := newRouter(ftMock)
		req := httptest.NewRequest(http.MethodGet, "/fireteam", nil)
		req.Header.Set("Authorization", "Bearer test-token")
		req.Header.Set("X-User-ID", "u-1")
		req.Header.Set("X-Membership-ID", "4611686018467484863")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d: %s", w.Code, w.Body.String())
		}
		if ftMock.capturedUserID != "u-1" {
			t.Fatalf("expected actor userId=u-1, got %q", ftMock.capturedUserID)
		}
		if ftMock.capturedIncludeUnregistered {
			t.Fatal("expected default includeUnregistered=false")
		}

		var got []api.FireteamMember
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatalf("failed to decode response JSON: %v", err)
		}
		if len(got) != 2 {
			t.Fatalf("expected 2 members, got %d", len(got))
		}
		if len(got[0].Characters) != 1 || got[0].Characters[0].Id != "char-1" || got[0].Characters[0].EmblemColor.Red != 10 {
			t.Fatalf("unexpected converted character on first member: %+v", got[0].Characters)
		}
		if got[0].Characters[0].Stats == nil || (*got[0].Characters[0].Stats)["mobility"].Value != 100 {
			t.Fatalf("unexpected converted stats on first member: %+v", got[0].Characters[0].Stats)
		}
		if got[0].ActiveSessions == nil || len(*got[0].ActiveSessions) != 1 {
			t.Fatalf("expected 1 active session on first member, got %+v", got[0])
		}
		s0 := (*got[0].ActiveSessions)[0]
		if s0.SessionID != "ses-1" || s0.CharacterID != "char-1" || !s0.StartedAt.Equal(startedAt) || s0.TrackComp == nil || !*s0.TrackComp {
			t.Fatalf("unexpected active session decoded: %+v", s0)
		}
		if got[1].Characters == nil || got[1].ActiveSessions == nil || len(*got[1].ActiveSessions) != 0 {
			t.Fatalf("expected empty non-nil characters and activeSessions on second member, got %+v", got[1])
		}
	})

	t.Run("200 forwards includeUnregistered=true and returns registered flag", func(t *testing.T) {
		ftMock := &mockFireteamService{
			members: []fireteam.Member{
				{
					ID:           "u-1",
					MembershipID: "4611686018467484863",
					DisplayName:  "GuardianOne",
					Registered:   true,
				},
				{
					ID:             "",
					MembershipID:   "4611686018499999999",
					DisplayName:    "UnrecordedFriend",
					Characters:     []fireteam.Character{},
					ActiveSessions: []fireteam.ActiveSession{},
					Registered:     false,
				},
			},
		}

		r := newRouter(ftMock)
		req := httptest.NewRequest(http.MethodGet, "/fireteam?includeUnregistered=true", nil)
		req.Header.Set("Authorization", "Bearer test-token")
		req.Header.Set("X-User-ID", "u-1")
		req.Header.Set("X-Membership-ID", "4611686018467484863")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d: %s", w.Code, w.Body.String())
		}
		if !ftMock.capturedIncludeUnregistered {
			t.Fatal("expected includeUnregistered=true to be forwarded to FireteamService")
		}

		var got []api.FireteamMember
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatalf("failed to decode response JSON: %v", err)
		}
		if len(got) != 2 {
			t.Fatalf("expected 2 members, got %d", len(got))
		}
		if got[0].Registered == nil || !*got[0].Registered {
			t.Fatalf("expected registered=true on first member, got %+v", got[0])
		}
		if got[1].Registered == nil || *got[1].Registered || got[1].ID != "" ||
			got[1].MembershipID != "4611686018499999999" || got[1].DisplayName != "UnrecordedFriend" ||
			got[1].Characters == nil || len(got[1].Characters) != 0 ||
			got[1].ActiveSessions == nil || len(*got[1].ActiveSessions) != 0 {
			t.Fatalf("unexpected unrecorded member payload: %+v", got[1])
		}
	})

	t.Run("400 returns validation error for invalid includeUnregistered query param", func(t *testing.T) {
		ftMock := &mockFireteamService{}

		r := newRouter(ftMock)
		req := httptest.NewRequest(http.MethodGet, "/fireteam?includeUnregistered=maybe", nil)
		req.Header.Set("Authorization", "Bearer test-token")
		req.Header.Set("X-User-ID", "u-1")
		req.Header.Set("X-Membership-ID", "4611686018467484863")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 Bad Request, got %d: %s", w.Code, w.Body.String())
		}
		parsed, err := api.ParseGetFireteamClientResponse(w.Result())
		if err != nil {
			t.Fatalf("failed to parse 400 response with generated client: %v", err)
		}
		if parsed.JSON400 == nil || parsed.JSON400.Message == "" {
			t.Fatalf("expected non-empty JSON400 error message, got %+v", parsed.JSON400)
		}
	})

	t.Run("404 returns user not found when caller does not exist", func(t *testing.T) {
		ftMock := &mockFireteamService{
			err: fmt.Errorf("failed to fetch user: %w", fireteam.ErrUserNotFound),
		}

		r := newRouterWithAuth(ftMock, &mockAuthWorkflow{verifyErr: fireteam.ErrUserNotFound})
		req := httptest.NewRequest(http.MethodGet, "/fireteam", nil)
		req.Header.Set("Authorization", "Bearer test-token")
		req.Header.Set("X-User-ID", "missing-user")
		req.Header.Set("X-Membership-ID", "4611686018467484863")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusNotFound {
			t.Fatalf("expected 404 Not Found, got %d: %s", w.Code, w.Body.String())
		}
		var body api.GetFireteam404JSONResponse
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("failed to decode 404 JSON: %v", err)
		}
		if body.Message != "user not found" {
			t.Fatalf("expected message %q, got %q", "user not found", body.Message)
		}
	})

	t.Run("401 on invalid token and 403 on identity header mismatch", func(t *testing.T) {
		ftMock := &mockFireteamService{}
		rUnauth := newRouterWithAuth(ftMock, &mockAuthWorkflow{verifyErr: domain.ErrInvalidCredentials})
		reqUnauth := httptest.NewRequest(http.MethodGet, "/fireteam", nil)
		reqUnauth.Header.Set("Authorization", "Bearer invalid-token")
		reqUnauth.Header.Set("X-User-ID", "u-1")
		reqUnauth.Header.Set("X-Membership-ID", "4611686018467484863")
		wUnauth := httptest.NewRecorder()
		rUnauth.ServeHTTP(wUnauth, reqUnauth)
		if wUnauth.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 on invalid token, got %d: %s", wUnauth.Code, wUnauth.Body.String())
		}

		rMismatch := newRouter(ftMock)
		reqMismatch := httptest.NewRequest(http.MethodGet, "/fireteam", nil)
		reqMismatch.Header.Set("Authorization", "Bearer test-token")
		reqMismatch.Header.Set("X-User-ID", "spoofed-user")
		reqMismatch.Header.Set("X-Membership-ID", "4611686018467484863")
		wMismatch := httptest.NewRecorder()
		rMismatch.ServeHTTP(wMismatch, reqMismatch)
		if wMismatch.Code != http.StatusForbidden {
			t.Fatalf("expected 403 on X-User-ID mismatch, got %d: %s", wMismatch.Code, wMismatch.Body.String())
		}
		if ftMock.capturedUserID != "" {
			t.Fatalf("expected FireteamService not to be called on header mismatch, got %q", ftMock.capturedUserID)
		}
	})

	t.Run("503 returns ErrDestinyServerDown when Destiny servers are unavailable", func(t *testing.T) {
		ftMock := &mockFireteamService{
			err: fmt.Errorf("%w: %w", fireteam.ErrDestinyUnavailable, domain.ErrDestinyUnavailable),
		}

		r := newRouter(ftMock)
		req := httptest.NewRequest(http.MethodGet, "/fireteam", nil)
		req.Header.Set("Authorization", "Bearer test-token")
		req.Header.Set("X-User-ID", "u-1")
		req.Header.Set("X-Membership-ID", "4611686018467484863")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusServiceUnavailable {
			t.Fatalf("expected 503 Service Unavailable, got %d: %s", w.Code, w.Body.String())
		}
		var body api.GetFireteam503JSONResponse
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("failed to decode 503 JSON: %v", err)
		}
		if body.Status != api.ErrDestinyServerDown {
			t.Fatalf("expected status %q, got %q", api.ErrDestinyServerDown, body.Status)
		}
		if body.Message == "" {
			t.Fatal("expected non-empty error message on 503 response")
		}
	})
}

func TestStartFireteamSessionsEndpoint(t *testing.T) {
	gin.SetMode(gin.TestMode)
	swagger, err := api.GetSwagger()
	if err != nil {
		t.Fatalf("GetSwagger failed: %v", err)
	}
	swagger.Servers = nil

	newRouter := func(ftMock *mockFireteamService) *gin.Engine {
		server := Server{
			AuthWorkflow: &mockAuthWorkflow{
				verifyUser: domain.User{
					ID:                  "actor-1",
					PrimaryMembershipID: "4611686018467484863",
				},
			},
			FireteamService: ftMock,
		}
		r := gin.New()
		r.ContextWithFallback = true
		r.Use(logger.CanonicalLogger())
		r.Use(ginmiddleware.OapiRequestValidatorWithOptions(swagger, &ginmiddleware.Options{
			ErrorHandler: httpadapter.GinValidationErrorHandler,
			Options: openapi3filter.Options{
				AuthenticationFunc: validator.Authenticate,
			},
		}))
		h := api.NewStrictHandler(server, []api.StrictMiddlewareFunc{
			logger.GinStrictMiddleware[api.StrictHandlerFunc],
		})
		api.RegisterHandlersWithOptions(r, h, api.GinServerOptions{
			ErrorHandler: httpadapter.GinParamErrorHandler,
		})
		return r
	}

	newAuthRequest := func(body string) *http.Request {
		req := httptest.NewRequest(http.MethodPost, "/fireteam/sessions", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer test-token")
		req.Header.Set("X-User-ID", "actor-1")
		req.Header.Set("X-Membership-ID", "4611686018467484863")
		return req
	}

	t.Run("200 returns started and skipped_active results and forwards actor, targets, and trackComp", func(t *testing.T) {
		startedAt := time.Date(2026, 5, 2, 18, 0, 0, 0, time.UTC)
		ftMock := &mockFireteamService{
			bulkResults: []fireteam.StartSessionResult{
				{
					UserID:      "actor-1",
					CharacterID: "char-1",
					Outcome:     fireteam.StartSessionOutcomeStarted,
					Session: fireteam.Session{
						ID:           "ses-new-1",
						UserID:       "actor-1",
						CharacterID:  "char-1",
						Status:       fireteam.SessionStatusPending,
						StartedAt:    startedAt,
						AggregateIDs: []string{},
						StartedBy:    &fireteam.AuditField{ID: "actor-1", Username: "Leader"},
					},
				},
				{
					UserID:      "mate-2",
					CharacterID: "char-2",
					Outcome:     fireteam.StartSessionOutcomeSkippedActive,
					Session: fireteam.Session{
						ID:           "ses-existing-2",
						UserID:       "mate-2",
						CharacterID:  "char-2",
						Status:       fireteam.SessionStatusPending,
						StartedAt:    startedAt.Add(-time.Hour),
						AggregateIDs: []string{},
					},
				},
			},
		}

		r := newRouter(ftMock)
		req := newAuthRequest(`{"members":[{"userId":"actor-1","characterId":"char-1"},{"userId":"mate-2","characterId":"char-2"}],"trackComp":true}`)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d: %s", w.Code, w.Body.String())
		}
		if ftMock.capturedActorUserID != "actor-1" {
			t.Fatalf("expected actorUserID=actor-1, got %q", ftMock.capturedActorUserID)
		}
		if !ftMock.capturedBulkTrackComp {
			t.Fatal("expected trackComp=true forwarded to StartSessions")
		}
		if len(ftMock.capturedBulkTargets) != 2 || ftMock.capturedBulkTargets[1].UserID != "mate-2" || ftMock.capturedBulkTargets[1].CharacterID != "char-2" {
			t.Fatalf("unexpected forwarded targets: %+v", ftMock.capturedBulkTargets)
		}

		var got api.StartFireteamSessionsResponse
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatalf("failed to decode 200 JSON: %v", err)
		}
		if len(got.Results) != 2 {
			t.Fatalf("expected 2 results, got %d", len(got.Results))
		}
		if got.Results[0].Outcome != api.FireteamSessionOutcomeStarted || got.Results[0].Session.ID != "ses-new-1" {
			t.Fatalf("unexpected first result: %+v", got.Results[0])
		}
		if got.Results[1].Outcome != api.FireteamSessionOutcomeSkippedActive || got.Results[1].Session.ID != "ses-existing-2" {
			t.Fatalf("unexpected second result: %+v", got.Results[1])
		}
	})

	t.Run("400 rejects empty members array and ErrInvalidRequest", func(t *testing.T) {
		r := newRouter(&mockFireteamService{})
		req := newAuthRequest(`{"members":[]}`)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for empty members, got %d: %s", w.Code, w.Body.String())
		}

		rInvalid := newRouter(&mockFireteamService{
			bulkErr: fmt.Errorf("%w: empty characterId", fireteam.ErrInvalidRequest),
		})
		reqInvalid := newAuthRequest(`{"members":[{"userId":"actor-1","characterId":"   "}]}`)
		wInvalid := httptest.NewRecorder()
		rInvalid.ServeHTTP(wInvalid, reqInvalid)
		if wInvalid.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for ErrInvalidRequest, got %d: %s", wInvalid.Code, wInvalid.Body.String())
		}
	})

	t.Run("rejects missing bearer auth and maps ErrUnauthorized to 401", func(t *testing.T) {
		r := newRouter(&mockFireteamService{})
		reqNoAuth := httptest.NewRequest(http.MethodPost, "/fireteam/sessions", strings.NewReader(`{"members":[{"userId":"actor-1","characterId":"char-1"}]}`))
		reqNoAuth.Header.Set("Content-Type", "application/json")
		reqNoAuth.Header.Set("X-User-ID", "actor-1")
		reqNoAuth.Header.Set("X-Membership-ID", "4611686018467484863")
		wNoAuth := httptest.NewRecorder()
		r.ServeHTTP(wNoAuth, reqNoAuth)
		if wNoAuth.Code != http.StatusBadRequest && wNoAuth.Code != http.StatusUnauthorized {
			t.Fatalf("expected 400 or 401 without Authorization header, got %d: %s", wNoAuth.Code, wNoAuth.Body.String())
		}

		rUnauth := newRouter(&mockFireteamService{bulkErr: fireteam.ErrUnauthorized})
		wUnauth := httptest.NewRecorder()
		rUnauth.ServeHTTP(wUnauth, newAuthRequest(`{"members":[{"userId":"actor-1","characterId":"char-1"}]}`))
		if wUnauth.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 on ErrUnauthorized, got %d: %s", wUnauth.Code, wUnauth.Body.String())
		}
	})

	t.Run("maps sentinel errors to 403, 404, 500, and 503", func(t *testing.T) {
		cases := []struct {
			name       string
			err        error
			wantCode   int
			wantStatus api.InternalError
		}{
			{
				name:     "403 not in fireteam",
				err:      fmt.Errorf("%w: outsider", fireteam.ErrNotInFireteam),
				wantCode: http.StatusForbidden,
			},
			{
				name:     "404 user not found",
				err:      fmt.Errorf("%w: actor-1", fireteam.ErrUserNotFound),
				wantCode: http.StatusNotFound,
			},
			{
				name:       "500 internal error",
				err:        errors.New("firestore write failed"),
				wantCode:   http.StatusInternalServerError,
				wantStatus: api.ErrInternalSystemDown,
			},
			{
				name:       "503 destiny unavailable",
				err:        fmt.Errorf("%w: %w", fireteam.ErrDestinyUnavailable, domain.ErrDestinyUnavailable),
				wantCode:   http.StatusServiceUnavailable,
				wantStatus: api.ErrDestinyServerDown,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				r := newRouter(&mockFireteamService{bulkErr: tc.err})
				w := httptest.NewRecorder()
				r.ServeHTTP(w, newAuthRequest(`{"members":[{"userId":"outsider","characterId":"char-9"}]}`))
				if w.Code != tc.wantCode {
					t.Fatalf("expected %d, got %d: %s", tc.wantCode, w.Code, w.Body.String())
				}
				var body api.OneTrickError
				if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
					t.Fatalf("failed to decode OneTrickError: %v", err)
				}
				if body.Message == "" {
					t.Fatal("expected non-empty error message")
				}
				if tc.wantStatus != "" && body.Status != tc.wantStatus {
					t.Fatalf("expected status %q, got %q", tc.wantStatus, body.Status)
				}
			})
		}
	})
}

func TestStartSessionAndStartUserSessionFireteamGuard(t *testing.T) {
	gin.SetMode(gin.TestMode)
	swagger, err := api.GetSwagger()
	if err != nil {
		t.Fatalf("GetSwagger failed: %v", err)
	}
	swagger.Servers = nil

	newRouter := func(ftMock *mockFireteamService) *gin.Engine {
		server := Server{FireteamService: ftMock, SessionStartWorkflow: sessionstart.NewWorkflow(ftMock, nil, nil)}
		r := gin.New()
		r.ContextWithFallback = true
		r.Use(logger.CanonicalLogger())
		r.Use(ginmiddleware.OapiRequestValidatorWithOptions(swagger, &ginmiddleware.Options{
			ErrorHandler: httpadapter.GinValidationErrorHandler,
			Options: openapi3filter.Options{
				AuthenticationFunc: validator.Authenticate,
			},
		}))
		h := api.NewStrictHandler(server, []api.StrictMiddlewareFunc{
			logger.GinStrictMiddleware[api.StrictHandlerFunc],
		})
		api.RegisterHandlersWithOptions(r, h, api.GinServerOptions{
			ErrorHandler: httpadapter.GinParamErrorHandler,
		})
		return r
	}

	postJSON := func(r *gin.Engine, path, actorID, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer test-token")
		req.Header.Set("X-User-ID", actorID)
		req.Header.Set("X-Membership-ID", "4611686018467484863")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	endpoints := []struct {
		name string
		path string
		body string
	}{
		{
			name: "POST /sessions",
			path: "/sessions",
			body: `{"userId":"target-user","characterId":"char-1","trackComp":false}`,
		},
		{
			name: "POST /users/{userId}/sessions",
			path: "/users/target-user/sessions",
			body: `{"userId":"target-user","characterId":"char-1","trackComp":false}`,
		},
	}

	for _, ep := range endpoints {
		t.Run(ep.name+" maps 201, 400, 403, 404, 500, and 503", func(t *testing.T) {
			cases := []struct {
				name     string
				err      error
				wantCode int
			}{
				{name: "201 created", err: nil, wantCode: http.StatusCreated},
				{name: "400 already active", err: fireteam.ErrAlreadyActive, wantCode: http.StatusBadRequest},
				{name: "400 invalid request", err: fireteam.ErrInvalidRequest, wantCode: http.StatusBadRequest},
				{name: "403 not in fireteam", err: fireteam.ErrNotInFireteam, wantCode: http.StatusForbidden},
				{name: "404 user not found", err: fireteam.ErrUserNotFound, wantCode: http.StatusNotFound},
				{name: "500 unexpected", err: errors.New("boom"), wantCode: http.StatusInternalServerError},
				{name: "503 destiny down", err: fireteam.ErrDestinyUnavailable, wantCode: http.StatusServiceUnavailable},
			}
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					ftMock := &mockFireteamService{startErr: tc.err}
					r := newRouter(ftMock)
					w := postJSON(r, ep.path, "actor-1", ep.body)
					if w.Code != tc.wantCode {
						t.Fatalf("expected %d, got %d: %s", tc.wantCode, w.Code, w.Body.String())
					}
					if ftMock.capturedTargetUserID != "target-user" || ftMock.capturedActorUserID != "actor-1" {
						t.Fatalf("expected targetUserID=target-user and actorID=actor-1, got target=%q actor=%q", ftMock.capturedTargetUserID, ftMock.capturedActorUserID)
					}
				})
			}
		})
	}

	t.Run("POST /users/{userId}/sessions rejects mismatched path and body userId with 400", func(t *testing.T) {
		ftMock := &mockFireteamService{}
		r := newRouter(ftMock)
		w := postJSON(r, "/users/path-user/sessions", "actor-1", `{"userId":"different-user","characterId":"char-1"}`)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 on mismatched path/body userId, got %d: %s", w.Code, w.Body.String())
		}
		if ftMock.capturedTargetUserID != "" {
			t.Fatalf("expected FireteamService.StartSession not to be called on mismatch, got %q", ftMock.capturedTargetUserID)
		}
	})

	t.Run("POST /fireteam/sessions rejects >12 members with 400", func(t *testing.T) {
		ftMock := &mockFireteamService{}
		r := newRouter(ftMock)
		members := make([]map[string]string, 13)
		for i := range members {
			members[i] = map[string]string{
				"userId":      "actor-1",
				"characterId": fmt.Sprintf("char-%d", i),
			}
		}
		payload, err := json.Marshal(map[string]any{"members": members})
		if err != nil {
			t.Fatalf("failed marshaling payload: %v", err)
		}
		w := postJSON(r, "/fireteam/sessions", "actor-1", string(payload))
		if w.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 when >12 members are requested, got %d: %s", w.Code, w.Body.String())
		}
		if len(ftMock.capturedBulkTargets) != 0 {
			t.Fatalf("expected FireteamService.StartSessions not to be called on >12 members, got %d targets", len(ftMock.capturedBulkTargets))
		}
	})
}

type mockSessionCompleteService struct {
	mockSessionService
	coresession.CompletionWorkflow
	completeCalls       atomic.Int32
	getCalls            atomic.Int32
	updateCalls         atomic.Int32
	deleteCalls         atomic.Int32
	completeSes         *domain.Session
	completeErr         error
	getSes              *domain.Session
	getErr              error
	updateSes           *domain.Session
	updateErr           error
	deleteErr           error
	capturedUpdateID    string
	capturedUpdateInput coresession.UpdateInput
	capturedDeleteID    string
	capturedDeleteUser  string
}

func (m *mockSessionCompleteService) Complete(_ context.Context, id string) (domain.Session, error) {
	m.completeCalls.Add(1)
	if m.completeErr != nil {
		return domain.Session{}, m.completeErr
	}
	if m.completeSes != nil {
		return *m.completeSes, nil
	}
	now := time.Now().UTC()
	return domain.Session{
		ID:          id,
		CompletedAt: &now,
		Status:      domain.SessionStatusComplete,
	}, nil
}

func (m *mockSessionCompleteService) Get(_ context.Context, id string) (domain.Session, error) {
	m.getCalls.Add(1)
	if m.getErr != nil {
		return domain.Session{}, m.getErr
	}
	if m.getSes != nil {
		return *m.getSes, nil
	}
	return domain.Session{
		ID:     id,
		Status: domain.SessionStatusPending,
	}, nil
}

func (m *mockSessionCompleteService) Update(_ context.Context, id string, input coresession.UpdateInput) (domain.Session, error) {
	m.updateCalls.Add(1)
	m.capturedUpdateID = id
	m.capturedUpdateInput = input
	if m.updateErr != nil {
		return domain.Session{}, m.updateErr
	}
	if m.updateSes != nil {
		return *m.updateSes, nil
	}
	return domain.Session{
		ID:          id,
		Name:        input.Name,
		Description: input.Description,
		Status:      domain.SessionStatusPending,
	}, nil
}

func (m *mockSessionCompleteService) Delete(_ context.Context, id string, userID string) error {
	m.deleteCalls.Add(1)
	m.capturedDeleteID = id
	m.capturedDeleteUser = userID
	return m.deleteErr
}

func TestCompleteSessionHandler(t *testing.T) {
	t.Run("returns completed session directly without calling Get when completedAt is provided", func(t *testing.T) {
		completedAt := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)
		sesMock := &mockSessionCompleteService{
			completeSes: &domain.Session{
				ID:           "ses-73",
				UserID:       "user-1",
				CharacterID:  "char-1",
				CompletedAt:  &completedAt,
				Status:       domain.SessionStatusComplete,
				AggregateIDs: []string{},
			},
		}
		server := Server{SessionService: sesMock, SessionCompletionWorkflow: sesMock}
		ctx := clog.NewContext(context.Background())

		resp, err := server.CompleteSession(ctx, api.CompleteSessionRequestObject{
			SessionId: "ses-73",
			Params: api.CompleteSessionParams{
				XUserID: "user-1",
			},
			Body: &api.CompleteSessionJSONRequestBody{
				CharacterID: "char-1",
				CompletedAt: new(completedAt.Format(time.RFC3339)),
			},
		})
		if err != nil {
			t.Fatalf("CompleteSession returned unexpected error: %v", err)
		}
		okResp, ok := resp.(api.CompleteSession200JSONResponse)
		if !ok {
			t.Fatalf("expected CompleteSession200JSONResponse, got %T", resp)
		}
		if sesMock.completeCalls.Load() != 1 {
			t.Fatalf("expected 1 Complete call, got %d", sesMock.completeCalls.Load())
		}
		if sesMock.getCalls.Load() != 0 {
			t.Fatalf("expected 0 redundant Get calls when completedAt is set, got %d", sesMock.getCalls.Load())
		}
		if okResp.ID != "ses-73" || okResp.Status == nil || *okResp.Status != api.SessionComplete || okResp.CompletedAt == nil {
			t.Fatalf("unexpected CompleteSession response: %+v", okResp)
		}
		if !clog.BagFromContext(ctx).HasGroup("actor") {
			t.Fatal("expected actor group enriched with userId on CompleteSession")
		}
	})

	t.Run("falls back to Get without calling Complete when completedAt is nil", func(t *testing.T) {
		sesMock := &mockSessionCompleteService{}
		server := Server{SessionService: sesMock, SessionCompletionWorkflow: sesMock}

		resp, err := server.CompleteSession(clog.NewContext(context.Background()), api.CompleteSessionRequestObject{
			SessionId: "ses-73",
			Body: &api.CompleteSessionJSONRequestBody{
				CharacterID: "char-1",
			},
		})
		if err != nil {
			t.Fatalf("CompleteSession returned unexpected error: %v", err)
		}
		if _, ok := resp.(api.CompleteSession200JSONResponse); !ok {
			t.Fatalf("expected CompleteSession200JSONResponse, got %T", resp)
		}
		if sesMock.completeCalls.Load() != 0 {
			t.Fatalf("expected 0 Complete calls when completedAt is nil, got %d", sesMock.completeCalls.Load())
		}
		if sesMock.getCalls.Load() != 1 {
			t.Fatalf("expected 1 Get call when completedAt is nil, got %d", sesMock.getCalls.Load())
		}
	})

	t.Run("returns typed 500 without calling Get when Complete fails", func(t *testing.T) {
		sesMock := &mockSessionCompleteService{
			completeErr: errors.New("firestore unavailable"),
		}
		server := Server{SessionService: sesMock, SessionCompletionWorkflow: sesMock}

		resp, err := server.CompleteSession(clog.NewContext(context.Background()), api.CompleteSessionRequestObject{
			SessionId: "ses-73",
			Body: &api.CompleteSessionJSONRequestBody{
				CharacterID: "char-1",
				CompletedAt: new("2026-11-24T12:00:00Z"),
			},
		})
		if _, ok := resp.(api.CompleteSession500JSONResponse); !ok || err != nil {
			t.Fatalf("expected typed 500, got %T (error: %v)", resp, err)
		}
		if sesMock.getCalls.Load() != 0 {
			t.Fatalf("expected 0 Get calls when Complete fails, got %d", sesMock.getCalls.Load())
		}
	})
}

func TestUpdateAndDeleteSessionHandlers(t *testing.T) {
	t.Run("UpdateSession calls SessionService.Update once without redundant Get and returns 200", func(t *testing.T) {
		sesMock := &mockSessionCompleteService{}
		server := Server{SessionService: sesMock}

		resp, err := server.UpdateSession(clog.NewContext(context.Background()), api.UpdateSessionRequestObject{
			SessionID: "ses-99",
			Body: &api.UpdateSessionJSONRequestBody{
				Name:        "Trials Card",
				Description: new("Flawless run"),
			},
		})
		if err != nil {
			t.Fatalf("UpdateSession returned unexpected error: %v", err)
		}
		okResp, ok := resp.(api.UpdateSession200JSONResponse)
		if !ok {
			t.Fatalf("expected UpdateSession200JSONResponse, got %T", resp)
		}
		if sesMock.updateCalls.Load() != 1 {
			t.Fatalf("expected 1 Update call, got %d", sesMock.updateCalls.Load())
		}
		if sesMock.getCalls.Load() != 0 {
			t.Fatalf("expected 0 redundant Get calls, got %d", sesMock.getCalls.Load())
		}
		if sesMock.capturedUpdateID != "ses-99" || sesMock.capturedUpdateInput.Name != "Trials Card" || sesMock.capturedUpdateInput.Description != "Flawless run" || !sesMock.capturedUpdateInput.HasDescription {
			t.Fatalf("unexpected Update capture: id=%q input=%+v", sesMock.capturedUpdateID, sesMock.capturedUpdateInput)
		}
		if okResp.ID != "ses-99" || okResp.Name == nil || *okResp.Name != "Trials Card" || okResp.Description == nil || *okResp.Description != "Flawless run" {
			t.Fatalf("unexpected UpdateSession response: %+v", okResp)
		}
	})

	t.Run("UpdateSession guards nil body and preserves explicit empty vs omitted description", func(t *testing.T) {
		sesMock := &mockSessionCompleteService{}
		server := Server{SessionService: sesMock}

		resp, err := server.UpdateSession(clog.NewContext(t.Context()), api.UpdateSessionRequestObject{
			SessionID: "ses-99",
		})
		if _, ok := resp.(api.UpdateSession400JSONResponse); !ok || err != nil {
			t.Fatalf("expected typed 400 for nil body, got %T (error: %v)", resp, err)
		}
		if sesMock.updateCalls.Load() != 0 {
			t.Fatalf("expected 0 Update calls on nil body, got %d", sesMock.updateCalls.Load())
		}

		if _, err := server.UpdateSession(clog.NewContext(context.Background()), api.UpdateSessionRequestObject{
			SessionID: "ses-99",
			Body:      &api.UpdateSessionJSONRequestBody{Description: new("")},
		}); err != nil {
			t.Fatalf("UpdateSession clear description failed: %v", err)
		}
		if !sesMock.capturedUpdateInput.HasDescription || sesMock.capturedUpdateInput.Description != "" {
			t.Fatalf("expected HasDescription=true with empty Description, got %+v", sesMock.capturedUpdateInput)
		}

		if _, err := server.UpdateSession(clog.NewContext(context.Background()), api.UpdateSessionRequestObject{
			SessionID: "ses-99",
			Body:      &api.UpdateSessionJSONRequestBody{Name: "Name Only"},
		}); err != nil {
			t.Fatalf("UpdateSession name-only failed: %v", err)
		}
		if sesMock.capturedUpdateInput.HasDescription || sesMock.capturedUpdateInput.Name != "Name Only" {
			t.Fatalf("expected HasDescription=false when Description is nil, got %+v", sesMock.capturedUpdateInput)
		}
	})

	t.Run("DeleteSession returns 204 on success and maps domain errors to 401/404/500", func(t *testing.T) {
		sesMock := &mockSessionCompleteService{}
		server := Server{SessionService: sesMock}

		resp, err := server.DeleteSession(clog.NewContext(context.Background()), api.DeleteSessionRequestObject{
			SessionID: "ses-10",
			Params:    api.DeleteSessionParams{XUserID: "user-1"},
		})
		if err != nil {
			t.Fatalf("DeleteSession returned unexpected error: %v", err)
		}
		if _, ok := resp.(api.DeleteSession204Response); !ok {
			t.Fatalf("expected DeleteSession204Response, got %T", resp)
		}
		if sesMock.capturedDeleteID != "ses-10" || sesMock.capturedDeleteUser != "user-1" {
			t.Fatalf("unexpected Delete capture: id=%q user=%q", sesMock.capturedDeleteID, sesMock.capturedDeleteUser)
		}

		unauthServer := Server{SessionService: &mockSessionCompleteService{deleteErr: coresession.ErrUnauthorized}}
		resp, err = unauthServer.DeleteSession(clog.NewContext(context.Background()), api.DeleteSessionRequestObject{
			SessionID: "ses-10",
			Params:    api.DeleteSessionParams{XUserID: "user-other"},
		})
		if err != nil {
			t.Fatalf("expected handled 401 with nil error, got %v", err)
		}
		if _, ok := resp.(api.DeleteSession401JSONResponse); !ok {
			t.Fatalf("expected DeleteSession401JSONResponse, got %T", resp)
		}

		notFoundServer := Server{SessionService: &mockSessionCompleteService{deleteErr: coresession.ErrNotFound}}
		resp, err = notFoundServer.DeleteSession(clog.NewContext(context.Background()), api.DeleteSessionRequestObject{
			SessionID: "missing",
			Params:    api.DeleteSessionParams{XUserID: "user-1"},
		})
		if err != nil {
			t.Fatalf("expected handled 404 with nil error, got %v", err)
		}
		if _, ok := resp.(api.DeleteSession404JSONResponse); !ok {
			t.Fatalf("expected DeleteSession404JSONResponse, got %T", resp)
		}

		errServer := Server{SessionService: &mockSessionCompleteService{deleteErr: errors.New("firestore down")}}
		resp, err = errServer.DeleteSession(clog.NewContext(context.Background()), api.DeleteSessionRequestObject{
			SessionID: "ses-10",
			Params:    api.DeleteSessionParams{XUserID: "user-1"},
		})
		if err != nil {
			t.Fatalf("expected handled 500 with nil error, got %v", err)
		}
		if _, ok := resp.(api.DeleteSession500JSONResponse); !ok {
			t.Fatalf("expected DeleteSession500JSONResponse, got %T", resp)
		}
	})
}

type mockActivityService struct {
	report             activity.MatchReport
	activities         []activity.ActivityInfo
	err                error
	capturedActivityID string
	capturedQuery      activity.ActivityHistoryQuery
}

func (m *mockActivityService) GetActivity(_ context.Context, activityID string) (activity.MatchReport, error) {
	m.capturedActivityID = activityID
	if m.err != nil {
		return activity.MatchReport{}, m.err
	}
	return m.report, nil
}

func (m *mockActivityService) GetActivities(_ context.Context, query activity.ActivityHistoryQuery) ([]activity.ActivityInfo, error) {
	m.capturedQuery = query
	if m.err != nil {
		return nil, m.err
	}
	return m.activities, nil
}

func TestGetActivitiesHandler(t *testing.T) {
	t.Run("returns 200 with detailed activities and enriches actor and request clog fields", func(t *testing.T) {
		actMock := &mockActivityService{
			activities: []activity.ActivityInfo{
				{InstanceID: "999001", Location: "Javelin-4", Mode: "Control"},
				{InstanceID: "999002", Location: "Burnout"},
			},
		}
		server := Server{ActivityService: actMock}
		ctx := clog.NewContext(context.Background())
		mode := api.Competitive

		resp, err := server.GetActivities(ctx, api.GetActivitiesRequestObject{
			Params: api.GetActivitiesParams{
				XUserID:       "user-1",
				XMembershipID: "12345",
				CharacterID:   "67890",
				Mode:          &mode,
				Count:         25,
				Page:          1,
			},
		})
		if err != nil {
			t.Fatalf("GetActivities returned unexpected error: %v", err)
		}
		okResp, ok := resp.(api.GetActivities200JSONResponse)
		if !ok {
			t.Fatalf("expected GetActivities200JSONResponse, got %T", resp)
		}
		if actMock.capturedQuery.UserID != "user-1" ||
			actMock.capturedQuery.MembershipID != "12345" ||
			actMock.capturedQuery.CharacterID != "67890" ||
			actMock.capturedQuery.Mode != domain.ActivityQueryCompetitive ||
			actMock.capturedQuery.Count != 25 ||
			actMock.capturedQuery.Page != 1 {
			t.Fatalf("unexpected forwarded query: %+v", actMock.capturedQuery)
		}
		if len(okResp) != 2 || okResp[0].Activity.InstanceID != "999001" || okResp[1].Activity.InstanceID != "999002" {
			t.Fatalf("unexpected activity history: %+v", okResp)
		}
		if !clog.BagFromContext(ctx).HasGroup("actor") || !clog.BagFromContext(ctx).HasGroup("request") {
			t.Fatal("expected actor and request groups enriched on GetActivities")
		}
	})

	t.Run("maps domain sentinel errors to 400, 403, 404, 503, and 500 responses", func(t *testing.T) {
		cases := []struct {
			name   string
			err    error
			assert func(t *testing.T, resp api.GetActivitiesResponseObject)
		}{
			{
				name: "invalid query -> 400",
				err:  activity.ErrInvalidQuery,
				assert: func(t *testing.T, resp api.GetActivitiesResponseObject) {
					if _, ok := resp.(api.GetActivities400JSONResponse); !ok {
						t.Fatalf("expected GetActivities400JSONResponse, got %T", resp)
					}
				},
			},
			{
				name: "private profile -> 403",
				err:  activity.ErrPrivateProfile,
				assert: func(t *testing.T, resp api.GetActivitiesResponseObject) {
					r, ok := resp.(api.GetActivities403JSONResponse)
					if !ok {
						t.Fatalf("expected GetActivities403JSONResponse, got %T", resp)
					}
					if r.Status != api.ErrUnknownError {
						t.Fatalf("expected ErrUnknownError, got %q", r.Status)
					}
				},
			},
			{
				name: "user not found -> 404",
				err:  activity.ErrUserNotFound,
				assert: func(t *testing.T, resp api.GetActivitiesResponseObject) {
					if _, ok := resp.(api.GetActivities404JSONResponse); !ok {
						t.Fatalf("expected GetActivities404JSONResponse, got %T", resp)
					}
				},
			},
			{
				name: "destiny unavailable -> 503 with ErrDestinyServerDown",
				err:  activity.ErrDestinyUnavailable,
				assert: func(t *testing.T, resp api.GetActivitiesResponseObject) {
					r, ok := resp.(api.GetActivities503JSONResponse)
					if !ok {
						t.Fatalf("expected GetActivities503JSONResponse, got %T", resp)
					}
					if r.Status != api.ErrDestinyServerDown {
						t.Fatalf("expected ErrDestinyServerDown, got %q", r.Status)
					}
				},
			},
			{
				name: "bungie throttled -> 503 with ErrDestinyServerDown",
				err:  activity.ErrBungieThrottled,
				assert: func(t *testing.T, resp api.GetActivitiesResponseObject) {
					r, ok := resp.(api.GetActivities503JSONResponse)
					if !ok {
						t.Fatalf("expected GetActivities503JSONResponse, got %T", resp)
					}
					if r.Status != api.ErrDestinyServerDown {
						t.Fatalf("expected ErrDestinyServerDown, got %q", r.Status)
					}
				},
			},
			{
				name: "unexpected error -> 500 with ErrInternalSystemDown",
				err:  errors.New("boom"),
				assert: func(t *testing.T, resp api.GetActivitiesResponseObject) {
					r, ok := resp.(api.GetActivities500JSONResponse)
					if !ok {
						t.Fatalf("expected GetActivities500JSONResponse, got %T", resp)
					}
					if r.Status != api.ErrInternalSystemDown {
						t.Fatalf("expected ErrInternalSystemDown, got %q", r.Status)
					}
				},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				server := Server{ActivityService: &mockActivityService{err: tc.err}}
				resp, err := server.GetActivities(clog.NewContext(context.Background()), api.GetActivitiesRequestObject{
					Params: api.GetActivitiesParams{
						XUserID:       "user-1",
						XMembershipID: "12345",
						CharacterID:   "67890",
						Count:         10,
						Page:          0,
					},
				})
				if err != nil {
					t.Fatalf("expected nil Go error (typed HTTP response), got %v", err)
				}
				tc.assert(t, resp)
			})
		}
	})
}

func TestGetActivityHandler(t *testing.T) {
	t.Run("returns 200 with participants and enriches clog request fields", func(t *testing.T) {
		actMock := &mockActivityService{
			report: activity.MatchReport{
				Activity: activity.ActivityInfo{
					InstanceID: "123456",
					Location:   "Javelin-4",
					Mode:       "Control",
				},
				Participants: []activity.Participant{
					{
						CharacterID:     "char-1",
						MembershipID:    "mem-1",
						MembershipType:  3,
						DisplayName:     "Guardian",
						DisplayNameCode: "1234",
						CharacterClass:  "Hunter",
						LightLevel:      2010,
						TeamID:          "18",
						Completed:       true,
						UserID:          "user-1",
						SessionID:       "ses-1",
						SnapshotID:      "snap-1",
						ConfidenceLevel: activity.ConfidenceHigh,
					},
				},
			},
		}
		server := Server{ActivityService: actMock}
		ctx := clog.NewContext(context.Background())

		resp, err := server.GetActivity(ctx, api.GetActivityRequestObject{
			ActivityID: "123456",
			Params: api.GetActivityParams{
				CharacterID: new("char-1"),
			},
		})
		if err != nil {
			t.Fatalf("GetActivity returned unexpected error: %v", err)
		}
		okResp, ok := resp.(api.GetActivity200JSONResponse)
		if !ok {
			t.Fatalf("expected GetActivity200JSONResponse, got %T", resp)
		}
		if actMock.capturedActivityID != "123456" {
			t.Fatalf("expected activityId 123456 forwarded, got %q", actMock.capturedActivityID)
		}
		if len(okResp.Participants) != 1 || okResp.Participants[0].CharacterID != "char-1" {
			t.Fatalf("unexpected participants in response: %+v", okResp.Participants)
		}
		if okResp.Participants[0].SnapshotID == nil || *okResp.Participants[0].SnapshotID != "snap-1" {
			t.Fatalf("expected snapshotId snap-1, got %v", okResp.Participants[0].SnapshotID)
		}
		if !clog.BagFromContext(ctx).HasGroup("request") {
			t.Fatal("expected request group enriched on GetActivity")
		}
	})

	t.Run("maps domain sentinel errors to 400, 404, and 500 responses", func(t *testing.T) {
		cases := []struct {
			name   string
			err    error
			assert func(t *testing.T, resp api.GetActivityResponseObject)
		}{
			{
				name: "invalid activity ID -> 400",
				err:  activity.ErrInvalidActivityID,
				assert: func(t *testing.T, resp api.GetActivityResponseObject) {
					if _, ok := resp.(api.GetActivity400JSONResponse); !ok {
						t.Fatalf("expected GetActivity400JSONResponse, got %T", resp)
					}
				},
			},
			{
				name: "not found -> 404",
				err:  activity.ErrActivityNotFound,
				assert: func(t *testing.T, resp api.GetActivityResponseObject) {
					if _, ok := resp.(api.GetActivity404JSONResponse); !ok {
						t.Fatalf("expected GetActivity404JSONResponse, got %T", resp)
					}
				},
			},
			{
				name: "destiny unavailable -> 500 with ErrDestinyServerDown",
				err:  activity.ErrDestinyUnavailable,
				assert: func(t *testing.T, resp api.GetActivityResponseObject) {
					r, ok := resp.(api.GetActivity500JSONResponse)
					if !ok {
						t.Fatalf("expected GetActivity500JSONResponse, got %T", resp)
					}
					if r.Status != api.ErrDestinyServerDown {
						t.Fatalf("expected ErrDestinyServerDown, got %q", r.Status)
					}
				},
			},
			{
				name: "unexpected error -> 500 with ErrInternalSystemDown",
				err:  errors.New("boom"),
				assert: func(t *testing.T, resp api.GetActivityResponseObject) {
					r, ok := resp.(api.GetActivity500JSONResponse)
					if !ok {
						t.Fatalf("expected GetActivity500JSONResponse, got %T", resp)
					}
					if r.Status != api.ErrInternalSystemDown {
						t.Fatalf("expected ErrInternalSystemDown, got %q", r.Status)
					}
				},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				server := Server{ActivityService: &mockActivityService{err: tc.err}}
				resp, err := server.GetActivity(clog.NewContext(context.Background()), api.GetActivityRequestObject{
					ActivityID: "123456",
				})
				if err != nil {
					t.Fatalf("expected nil Go error (typed HTTP response), got %v", err)
				}
				tc.assert(t, resp)
			})
		}
	})
}

type mockAggregateService struct {
	aggregate.Service
	backfillRes aggregate.BackfillResult
	backfillErr error
}

func (m *mockAggregateService) BackfillAggregateData(_ context.Context) (aggregate.BackfillResult, error) {
	if m.backfillErr != nil {
		return aggregate.BackfillResult{}, m.backfillErr
	}
	return m.backfillRes, nil
}

func TestServerBackfillAggregateData(t *testing.T) {
	t.Run("maps core BackfillResult including non-zero failed count", func(t *testing.T) {
		server := Server{
			AggregateService: &mockAggregateService{
				backfillRes: aggregate.BackfillResult{Total: 10, Updated: 7, Failed: 2},
			},
		}

		resp, err := server.BackfillAggregateData(context.Background(), api.BackfillAggregateDataRequestObject{})
		if err != nil {
			t.Fatalf("BackfillAggregateData returned error: %v", err)
		}
		okResp, ok := resp.(api.BackfillAggregateData200JSONResponse)
		if !ok {
			t.Fatalf("expected BackfillAggregateData200JSONResponse, got %T", resp)
		}
		if okResp.Updated != 7 || okResp.Failed != 2 {
			t.Fatalf("expected Updated=7 Failed=2, got %+v", okResp)
		}
	})

	t.Run("returns typed 500 on service error", func(t *testing.T) {
		wantErr := errors.New("firestore unavailable")
		server := Server{
			AggregateService: &mockAggregateService{backfillErr: wantErr},
		}

		resp, err := server.BackfillAggregateData(t.Context(), api.BackfillAggregateDataRequestObject{})
		failure, ok := resp.(api.BackfillAggregateData500JSONResponse)
		if !ok || err != nil || failure.Message != "Internal server error" {
			t.Fatalf("expected typed 500 for %v, got %+v (error: %v)", wantErr, resp, err)
		}
	})
}
