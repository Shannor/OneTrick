package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	bungiedriven "oneTrick/adapters/driven/bungie"
	httpadapter "oneTrick/adapters/driving/http"
	"oneTrick/api"
	"oneTrick/core/domain"
	"oneTrick/core/fireteam"
	"oneTrick/logger"
	"oneTrick/validator"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/gin-gonic/gin"
	ginmiddleware "github.com/oapi-codegen/gin-middleware"
)

type memFireteamUserStore struct {
	mu           sync.Mutex
	byID         map[string]domain.User
	updatedUsers []string
}

func (s *memFireteamUserStore) GetUser(_ context.Context, lookupID string) (domain.User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, u := range s.byID {
		if u.ID == lookupID || u.MemberID == lookupID || u.PrimaryMembershipID == lookupID {
			return u, nil
		}
	}
	return domain.User{}, domain.ErrUserNotFound
}

func (s *memFireteamUserStore) FindByPartyMembershipIDs(_ context.Context, membershipIDs []string) ([]domain.User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	wanted := make(map[string]struct{}, len(membershipIDs))
	for _, id := range membershipIDs {
		wanted[id] = struct{}{}
	}
	out := make([]domain.User, 0, len(membershipIDs))
	for _, u := range s.byID {
		if _, ok := wanted[u.PrimaryMembershipID]; ok {
			out = append(out, u)
		} else if _, ok := wanted[u.MemberID]; ok {
			out = append(out, u)
		}
	}
	return out, nil
}

func (s *memFireteamUserStore) UpdateCharactersIfUnchanged(
	_ context.Context,
	userID string,
	expectedUpdatedAt time.Time,
	characters []domain.Character,
	characterIDs []string,
	observedAt time.Time,
) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.byID[userID]
	if !ok {
		return false, domain.ErrUserNotFound
	}
	storedAt := u.LastUpdatedCharacters.UTC().Truncate(time.Microsecond)
	expectedAt := expectedUpdatedAt.UTC().Truncate(time.Microsecond)
	if !storedAt.Equal(expectedAt) || observedAt.UTC().Before(storedAt) {
		return false, nil
	}
	u.Characters = slices.Clone(characters)
	u.CharacterIDs = slices.Clone(characterIDs)
	u.LastUpdatedCharacters = observedAt.UTC()
	s.byID[userID] = u
	s.updatedUsers = append(s.updatedUsers, userID)
	return true, nil
}

type memFireteamSessionStore struct {
	mu       sync.Mutex
	sessions []domain.Session
	nextID   int
}

func (s *memFireteamSessionStore) GetSessionByID(_ context.Context, sessionID string) (domain.Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, ses := range s.sessions {
		if ses.ID == sessionID {
			return ses, nil
		}
	}
	return domain.Session{}, domain.ErrSessionNotFound
}

func (s *memFireteamSessionStore) EnableCompTrackingIfInactive(_ context.Context, sessionID string, tracking domain.CompTracking) (domain.Session, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, ses := range s.sessions {
		if ses.ID != sessionID {
			continue
		}
		if !ses.IsPending() {
			return domain.Session{}, false, fireteam.ErrSessionNotActive
		}
		if ses.TracksComp() {
			return ses, false, nil
		}
		ses.CompTracking = &tracking
		s.sessions[i] = ses
		return ses, true, nil
	}
	return domain.Session{}, false, domain.ErrSessionNotFound
}

func (s *memFireteamSessionStore) EnableCompTrackingForActiveSession(ctx context.Context, sessionID string, key domain.SessionKey, tracking domain.CompTracking) (domain.Session, bool, error) {
	return s.EnableCompTrackingIfInactive(ctx, sessionID, tracking)
}

func (s *memFireteamSessionStore) GetActiveByUserIDs(_ context.Context, userIDs []string) ([]domain.ActiveSession, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	allowed := make(map[string]struct{}, len(userIDs))
	for _, id := range userIDs {
		allowed[id] = struct{}{}
	}
	var out []domain.ActiveSession
	for _, ses := range s.sessions {
		if _, ok := allowed[ses.UserID]; ok && ses.IsPending() {
			out = append(out, domain.ActiveSession{
				SessionID:   ses.ID,
				UserID:      ses.UserID,
				CharacterID: ses.CharacterID,
				StartedAt:   ses.StartedAt,
				TrackComp:   ses.TracksComp(),
			})
		}
	}
	return out, nil
}

func (s *memFireteamSessionStore) GetActiveSessionsByUserIDs(_ context.Context, userIDs []string) ([]domain.Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	allowed := make(map[string]struct{}, len(userIDs))
	for _, id := range userIDs {
		allowed[id] = struct{}{}
	}
	var out []domain.Session
	for _, ses := range s.sessions {
		if _, ok := allowed[ses.UserID]; ok && ses.IsPending() {
			out = append(out, ses)
		}
	}
	return out, nil
}

func (s *memFireteamSessionStore) CreateSessionsIfInactive(_ context.Context, sessions []domain.Session) ([]fireteam.CreateSessionResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	results := make([]fireteam.CreateSessionResult, len(sessions))
	for i, ses := range sessions {
		s.nextID++
		ses.ID = fmt.Sprintf("ses-seam-%d", s.nextID)
		s.sessions = append(s.sessions, ses)
		results[i] = fireteam.CreateSessionResult{Session: ses, Created: true}
	}
	return results, nil
}

type staticFireteamManifest struct{}

func (staticFireteamManifest) GetClasses(context.Context) (map[int64]domain.ClassManifest, error) {
	return map[int64]domain.ClassManifest{
		671679327:  {Hash: 671679327, Name: "Hunter"},
		3655393761: {Hash: 3655393761, Name: "Titan"},
		2271682572: {Hash: 2271682572, Name: "Warlock"},
	}, nil
}

func (staticFireteamManifest) GetRaces(context.Context) (map[int64]domain.RaceManifest, error) {
	return map[int64]domain.RaceManifest{
		3887404748: {Hash: 3887404748, Name: "Human"},
	}, nil
}

func (staticFireteamManifest) GetRecord(context.Context, int64) (domain.RecordManifest, bool, error) {
	return domain.RecordManifest{}, false, nil
}

func (staticFireteamManifest) GetProgression(context.Context, int64) (domain.ProgressionManifest, bool, error) {
	return domain.ProgressionManifest{
		Hash: 3696598664,
		Name: "Competitive Division",
		Steps: []domain.ProgressionStep{
			{StepName: "Unranked", ProgressTotal: 1, Icon: "/icons/unranked.png"},
			{StepName: "Gold I", ProgressTotal: 5000, Icon: "/icons/gold1.png"},
			{StepName: "Platinum III", ProgressTotal: 1000, Icon: "/icons/plat3.png"},
		},
	}, true, nil
}

type recordedBungieProfileCall struct {
	membershipID string
	components   string
}

func TestFireteamHTTPToBungieStubSeam(t *testing.T) {
	gin.SetMode(gin.TestMode)
	swagger, err := api.GetSwagger()
	if err != nil {
		t.Fatalf("GetSwagger failed: %v", err)
	}
	swagger.Servers = nil

	const (
		callerID    = "user-caller"
		callerMemID = "4611686018467000001"
		mate1ID     = "user-mate1"
		mate1MemID  = "4611686018467000002"
		mate2ID     = "user-mate2"
		mate2MemID  = "4611686018467000003"
	)

	var (
		stubMu               sync.Mutex
		profileCalls         []recordedBungieProfileCall
		mate1FailMode        string
		mate1ThrottleUntil   time.Time
		mate1ThrottlePending bool
	)

	older := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC).Format(time.RFC3339)
	newer := time.Date(2026, 6, 1, 14, 0, 0, 0, time.UTC).Format(time.RFC3339)

	bungieStub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		trimmed := strings.TrimSuffix(r.URL.Path, "/")
		parts := strings.Split(trimmed, "/")
		memID := parts[len(parts)-1]
		components := strings.Join(r.URL.Query()["components"], ",")

		stubMu.Lock()
		profileCalls = append(profileCalls, recordedBungieProfileCall{
			membershipID: memID,
			components:   components,
		})
		failMode := mate1FailMode
		shouldThrottleNow := false
		if memID == mate1MemID {
			if mate1ThrottlePending {
				mate1ThrottlePending = false
				mate1ThrottleUntil = time.Now().Add(900 * time.Millisecond)
				shouldThrottleNow = true
			} else if !mate1ThrottleUntil.IsZero() && time.Now().Before(mate1ThrottleUntil) {
				shouldThrottleNow = true
			}
		}
		stubMu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		if shouldThrottleNow {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = fmt.Fprint(w, `{"ErrorCode":36,"ThrottleSeconds":1,"ErrorStatus":"ThrottleLimitExceededMomentarily"}`)
			return
		}
		if memID == mate1MemID && failMode == "throttle15" {
			w.Header().Set("Retry-After", "15")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = fmt.Fprint(w, `{"ErrorCode":36,"ThrottleSeconds":15,"ErrorStatus":"ThrottleLimitExceededMinutes"}`)
			return
		}

		switch memID {
		case callerMemID:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ErrorCode": 1,
				"Response": map[string]any{
					"profileTransitoryData": map[string]any{
						"data": map[string]any{
							"partyMembers": []map[string]any{
								{"membershipId": callerMemID},
								{"membershipId": mate1MemID},
								{"membershipId": mate2MemID},
							},
						},
					},
					"characters": map[string]any{
						"data": map[string]any{
							"char-caller-old": map[string]any{
								"characterId":    "char-caller-old",
								"light":          2020,
								"classHash":      671679327,
								"raceHash":       3887404748,
								"dateLastPlayed": older,
							},
							"char-caller-live": map[string]any{
								"characterId":    "char-caller-live",
								"light":          2015,
								"classHash":      2271682572,
								"raceHash":       3887404748,
								"dateLastPlayed": newer,
							},
						},
					},
				},
			})
		case mate1MemID:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ErrorCode": 1,
				"Response": map[string]any{
					"characters": map[string]any{
						"data": map[string]any{
							"char-mate1-new": map[string]any{
								"characterId":    "char-mate1-new",
								"light":          2025,
								"classHash":      3655393761,
								"raceHash":       3887404748,
								"dateLastPlayed": newer,
							},
						},
					},
					"characterProgressions": map[string]any{
						"data": map[string]any{
							"char-mate1-new": map[string]any{
								"progressions": map[string]any{
									"3696598664": map[string]any{
										"currentProgress": 5800,
										"stepIndex":       2,
									},
								},
							},
						},
					},
				},
			})
		case mate2MemID:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ErrorCode": 1,
				"Response": map[string]any{
					"characters": map[string]any{
						"data": map[string]any{
							"char-mate2-active": map[string]any{
								"characterId":    "char-mate2-active",
								"light":          2018,
								"classHash":      671679327,
								"raceHash":       3887404748,
								"dateLastPlayed": newer,
							},
						},
					},
					"characterProgressions": map[string]any{
						"data": map[string]any{
							"char-mate2-active": map[string]any{
								"progressions": map[string]any{
									"3696598664": map[string]any{
										"currentProgress": 4600,
										"stepIndex":       1,
									},
								},
							},
						},
					},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer bungieStub.Close()

	bungieCli, err := bungiedriven.NewClient(
		"test-key",
		bungieStub.Client(),
		bungiedriven.WithBaseURL(bungieStub.URL),
		bungiedriven.WithThrottleRetry(2, 1100*time.Millisecond),
	)
	if err != nil {
		t.Fatalf("NewClient failed: %v", err)
	}

	userStore := &memFireteamUserStore{
		byID: map[string]domain.User{
			callerID: {
				ID:                  callerID,
				PrimaryMembershipID: callerMemID,
				DisplayName:         "Caller",
				Memberships:         []domain.Membership{{ID: callerMemID, Type: 3}},
				CharacterIDs:        []string{"char-caller-old"},
				Characters:          []domain.Character{{ID: "char-caller-old", Class: "Hunter", Light: 2020}},
			},
			mate1ID: {
				ID:                  mate1ID,
				PrimaryMembershipID: mate1MemID,
				DisplayName:         "MateOne",
				Memberships:         []domain.Membership{{ID: mate1MemID, Type: 3}},
				CharacterIDs:        []string{"char-mate1-deleted"},
				Characters:          []domain.Character{{ID: "char-mate1-deleted", Class: "Hunter", Light: 2000}},
			},
			mate2ID: {
				ID:                  mate2ID,
				PrimaryMembershipID: mate2MemID,
				DisplayName:         "MateTwo",
				Memberships:         []domain.Membership{{ID: mate2MemID, Type: 3}},
				CharacterIDs:        []string{"char-mate2-active"},
				Characters:          []domain.Character{{ID: "char-mate2-active", Class: "Hunter", Light: 2018}},
			},
		},
	}
	sessionStore := &memFireteamSessionStore{
		sessions: []domain.Session{
			{
				ID:          "ses-mate2-existing",
				UserID:      mate2ID,
				CharacterID: "char-mate2-active",
				Status:      domain.SessionStatusPending,
				StartedAt:   time.Date(2026, 6, 1, 13, 0, 0, 0, time.UTC),
			},
		},
	}

	manifest := staticFireteamManifest{}
	partyGW := bungiedriven.NewPartyGateway(bungieCli, manifest)
	compGW := bungiedriven.NewCompRankGateway(bungieCli, manifest)
	ftSvc := fireteam.NewService(userStore, partyGW, partyGW, sessionStore, compGW)

	r := gin.New()
	r.ContextWithFallback = true
	r.Use(logger.CanonicalLogger())
	r.Use(ginmiddleware.OapiRequestValidatorWithOptions(swagger, &ginmiddleware.Options{
		ErrorHandler: httpadapter.GinValidationErrorHandler,
		Options: openapi3filter.Options{
			AuthenticationFunc: validator.Authenticate,
		},
	}))
	authWorkflow := &mockAuthWorkflow{
		verifyUser: domain.User{
			ID:                  callerID,
			PrimaryMembershipID: callerMemID,
		},
	}
	h := api.NewStrictHandler(Server{AuthWorkflow: authWorkflow, FireteamService: ftSvc}, []api.StrictMiddlewareFunc{
		logger.GinStrictMiddleware[api.StrictHandlerFunc],
	})
	api.RegisterHandlersWithOptions(r, h, api.GinServerOptions{
		ErrorHandler: httpadapter.GinParamErrorHandler,
	})

	resetCalls := func() {
		stubMu.Lock()
		profileCalls = nil
		stubMu.Unlock()
	}

	// 0. Identity header mismatch against verified bearer principal returns 403 with zero Bungie calls and zero writes.
	reqSpoofFT := httptest.NewRequest(http.MethodGet, "/fireteam", nil)
	reqSpoofFT.Header.Set("Authorization", "Bearer test-token")
	reqSpoofFT.Header.Set("X-User-ID", mate1ID)
	reqSpoofFT.Header.Set("X-Membership-ID", mate1MemID)
	wSpoofFT := httptest.NewRecorder()
	r.ServeHTTP(wSpoofFT, reqSpoofFT)
	if wSpoofFT.Code != http.StatusForbidden {
		t.Fatalf("GET /fireteam with mismatched X-User-ID expected 403, got %d: %s", wSpoofFT.Code, wSpoofFT.Body.String())
	}

	reqSpoofStart := httptest.NewRequest(http.MethodPost, "/fireteam/sessions", strings.NewReader(`{"members":[{"userId":"user-mate1"}]}`))
	reqSpoofStart.Header.Set("Content-Type", "application/json")
	reqSpoofStart.Header.Set("Authorization", "Bearer test-token")
	reqSpoofStart.Header.Set("X-User-ID", callerID)
	reqSpoofStart.Header.Set("X-Membership-ID", mate1MemID)
	wSpoofStart := httptest.NewRecorder()
	r.ServeHTTP(wSpoofStart, reqSpoofStart)
	if wSpoofStart.Code != http.StatusForbidden {
		t.Fatalf("POST /fireteam/sessions with mismatched X-Membership-ID expected 403, got %d: %s", wSpoofStart.Code, wSpoofStart.Body.String())
	}
	stubMu.Lock()
	if len(profileCalls) != 0 {
		t.Fatalf("expected 0 Bungie calls on identity header mismatch, got %+v", profileCalls)
	}
	stubMu.Unlock()
	if len(userStore.updatedUsers) != 0 || len(sessionStore.sessions) != 1 {
		t.Fatalf("expected 0 roster writes and 0 new sessions on header mismatch, got updated=%v sessions=%d", userStore.updatedUsers, len(sessionStore.sessions))
	}

	// 1. GET /fireteam: single [1000, 200] call for caller, 0 teammate calls, caller currentCharacterId + roster sync.
	reqFT := httptest.NewRequest(http.MethodGet, "/fireteam", nil)
	reqFT.Header.Set("Authorization", "Bearer test-token")
	reqFT.Header.Set("X-User-ID", callerID)
	reqFT.Header.Set("X-Membership-ID", callerMemID)
	wFT := httptest.NewRecorder()
	r.ServeHTTP(wFT, reqFT)
	if wFT.Code != http.StatusOK {
		t.Fatalf("GET /fireteam expected 200, got %d: %s", wFT.Code, wFT.Body.String())
	}
	var gotMembers []api.FireteamMember
	if err := json.Unmarshal(wFT.Body.Bytes(), &gotMembers); err != nil {
		t.Fatalf("decode GET /fireteam: %v", err)
	}
	if len(gotMembers) != 3 {
		t.Fatalf("expected 3 fireteam members, got %d", len(gotMembers))
	}
	if gotMembers[0].CurrentCharacterID == nil || *gotMembers[0].CurrentCharacterID != "char-caller-live" {
		t.Fatalf("expected caller currentCharacterId=char-caller-live, got %+v", gotMembers[0].CurrentCharacterID)
	}
	if gotMembers[1].CurrentCharacterID != nil || gotMembers[2].CurrentCharacterID != nil {
		t.Fatalf("expected teammate currentCharacterId omitted, got mate1=%v mate2=%v", gotMembers[1].CurrentCharacterID, gotMembers[2].CurrentCharacterID)
	}
	stubMu.Lock()
	if len(profileCalls) != 1 || profileCalls[0].membershipID != callerMemID || profileCalls[0].components != "1000,200" {
		t.Fatalf("expected exactly 1 Bungie GetProfile([1000,200]) call for caller, got %+v", profileCalls)
	}
	stubMu.Unlock()
	if !slices.Equal(userStore.byID[callerID].CharacterIDs, []string{"char-caller-old", "char-caller-live"}) {
		t.Fatalf("expected caller roster synced, got %v", userStore.byID[callerID].CharacterIDs)
	}

	// 2. POST /fireteam/sessions rejects expectedSessionId without characterId with 400.
	reqBad := httptest.NewRequest(http.MethodPost, "/fireteam/sessions", strings.NewReader(`{"members":[{"userId":"user-mate2","expectedSessionId":"ses-mate2-existing"}]}`))
	reqBad.Header.Set("Content-Type", "application/json")
	reqBad.Header.Set("Authorization", "Bearer test-token")
	reqBad.Header.Set("X-User-ID", callerID)
	reqBad.Header.Set("X-Membership-ID", callerMemID)
	wBad := httptest.NewRecorder()
	r.ServeHTTP(wBad, reqBad)
	if wBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when expectedSessionId lacks characterId, got %d: %s", wBad.Code, wBad.Body.String())
	}

	// 3. POST /fireteam/sessions persistent Bungie throttle fails atomically with 503 + Retry-After + retryAfterSeconds and 0 writes.
	resetCalls()
	stubMu.Lock()
	mate1FailMode = "throttle15"
	stubMu.Unlock()
	req503 := httptest.NewRequest(http.MethodPost, "/fireteam/sessions", strings.NewReader(`{"members":[{"userId":"user-caller","characterId":"char-caller-live"},{"userId":"user-mate1"},{"userId":"user-mate2"}],"trackComp":true}`))
	req503.Header.Set("Content-Type", "application/json")
	req503.Header.Set("Authorization", "Bearer test-token")
	req503.Header.Set("X-User-ID", callerID)
	req503.Header.Set("X-Membership-ID", callerMemID)
	w503 := httptest.NewRecorder()
	r.ServeHTTP(w503, req503)
	if w503.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 on persistent Bungie throttle, got %d: %s", w503.Code, w503.Body.String())
	}
	if w503.Header().Get("Retry-After") != "15" {
		t.Fatalf("expected Retry-After: 15 header, got %q", w503.Header().Get("Retry-After"))
	}
	var errBody api.OneTrickError
	if err := json.Unmarshal(w503.Body.Bytes(), &errBody); err != nil {
		t.Fatalf("decode 503 body: %v", err)
	}
	if errBody.Status != api.ErrDestinyServerDown || errBody.RetryAfterSeconds == nil || *errBody.RetryAfterSeconds != 15 {
		t.Fatalf("unexpected 503 body: %+v", errBody)
	}
	if len(sessionStore.sessions) != 1 {
		t.Fatalf("expected zero new sessions written on 503 atomic failure, got %d total", len(sessionStore.sessions))
	}

	// 4. POST /fireteam/sessions succeeds after waiting for body ThrottleSeconds=1 on 429 (without Retry-After header), uses single [200, 202, 1100] per auto target, syncs mate1 roster, and upgrades mate2 skipped_active session.
	resetCalls()
	stubMu.Lock()
	mate1FailMode = ""
	mate1ThrottlePending = true
	mate1ThrottleUntil = time.Time{}
	stubMu.Unlock()
	reqOK := httptest.NewRequest(http.MethodPost, "/fireteam/sessions", strings.NewReader(`{"members":[{"userId":"user-mate1"},{"userId":"user-mate2"}],"trackComp":true}`))
	reqOK.Header.Set("Content-Type", "application/json")
	reqOK.Header.Set("Authorization", "Bearer test-token")
	reqOK.Header.Set("X-User-ID", callerID)
	reqOK.Header.Set("X-Membership-ID", callerMemID)
	wOK := httptest.NewRecorder()
	r.ServeHTTP(wOK, reqOK)
	if wOK.Code != http.StatusOK {
		t.Fatalf("expected 200 OK after transient throttle retry, got %d: %s", wOK.Code, wOK.Body.String())
	}
	var startResp api.StartFireteamSessionsResponse
	if err := json.Unmarshal(wOK.Body.Bytes(), &startResp); err != nil {
		t.Fatalf("decode 200 start response: %v", err)
	}
	if len(startResp.Results) != 2 {
		t.Fatalf("expected 2 start results, got %d", len(startResp.Results))
	}
	if startResp.Results[0].UserID != mate1ID || startResp.Results[0].CharacterID != "char-mate1-new" ||
		startResp.Results[0].Outcome != api.FireteamSessionOutcomeStarted ||
		startResp.Results[0].Session == nil || startResp.Results[0].Session.CompTracking == nil ||
		startResp.Results[0].Session.CompTracking.Start == nil || startResp.Results[0].Session.CompTracking.Start.Points != 5800 {
		t.Fatalf("unexpected mate1 result: %+v", startResp.Results[0])
	}
	if startResp.Results[1].UserID != mate2ID || startResp.Results[1].CharacterID != "char-mate2-active" ||
		startResp.Results[1].Outcome != api.FireteamSessionOutcomeSkippedActive ||
		startResp.Results[1].Session == nil || startResp.Results[1].Session.ID != "ses-mate2-existing" ||
		startResp.Results[1].Session.CompTracking == nil || !startResp.Results[1].Session.CompTracking.Enabled ||
		startResp.Results[1].Session.CompTracking.Start == nil || startResp.Results[1].Session.CompTracking.Start.Points != 4600 {
		t.Fatalf("unexpected mate2 result: %+v", startResp.Results[1])
	}

	// Verify single [200,202,1100] component request per auto target (mate1 had 1 transient 429 + 1 retry, mate2 had 1 call; zero [202,1100] follow-up calls!).
	stubMu.Lock()
	mate1Calls, mate2Calls := 0, 0
	for _, call := range profileCalls {
		switch call.membershipID {
		case mate1MemID:
			mate1Calls++
			if call.components != "200,202,1100" {
				t.Fatalf("expected mate1 components 200,202,1100, got %q", call.components)
			}
		case mate2MemID:
			mate2Calls++
			if call.components != "200,202,1100" {
				t.Fatalf("expected mate2 components 200,202,1100, got %q", call.components)
			}
		}
	}
	stubMu.Unlock()
	if mate1Calls != 2 || mate2Calls != 1 {
		t.Fatalf("expected mate1=2 (1 throttled + 1 retry) and mate2=1 single combined calls, got mate1=%d mate2=%d", mate1Calls, mate2Calls)
	}
	if !slices.Equal(userStore.byID[mate1ID].CharacterIDs, []string{"char-mate1-new"}) {
		t.Fatalf("expected mate1 roster synced to [char-mate1-new], got %v", userStore.byID[mate1ID].CharacterIDs)
	}

	// 5. POST /fireteam/sessions with trackComp=false requests [200] only for auto targets and preserves explicit targets.
	resetCalls()
	reqNoComp := httptest.NewRequest(http.MethodPost, "/fireteam/sessions", strings.NewReader(`{"members":[{"userId":"user-caller","characterId":"char-caller-live"},{"userId":"user-mate1"}],"trackComp":false}`))
	reqNoComp.Header.Set("Content-Type", "application/json")
	reqNoComp.Header.Set("Authorization", "Bearer test-token")
	reqNoComp.Header.Set("X-User-ID", callerID)
	reqNoComp.Header.Set("X-Membership-ID", callerMemID)
	wNoComp := httptest.NewRecorder()
	r.ServeHTTP(wNoComp, reqNoComp)
	if wNoComp.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for trackComp=false start, got %d: %s", wNoComp.Code, wNoComp.Body.String())
	}
	var noCompResp api.StartFireteamSessionsResponse
	if err := json.Unmarshal(wNoComp.Body.Bytes(), &noCompResp); err != nil {
		t.Fatalf("decode trackComp=false response: %v", err)
	}
	if len(noCompResp.Results) != 2 ||
		noCompResp.Results[0].Outcome != api.FireteamSessionOutcomeStarted || noCompResp.Results[0].CharacterID != "char-caller-live" ||
		noCompResp.Results[1].Outcome != api.FireteamSessionOutcomeSkippedActive || noCompResp.Results[1].CharacterID != "char-mate1-new" {
		t.Fatalf("unexpected trackComp=false results: %+v", noCompResp.Results)
	}
	stubMu.Lock()
	mate1NoCompCalls := 0
	for _, call := range profileCalls {
		if call.membershipID == mate1MemID {
			mate1NoCompCalls++
			if call.components != "200" {
				t.Fatalf("expected mate1 components 200 when trackComp=false, got %q", call.components)
			}
		}
	}
	stubMu.Unlock()
	if mate1NoCompCalls != 1 {
		t.Fatalf("expected exactly 1 [200] call for mate1 when trackComp=false, got %d", mate1NoCompCalls)
	}
}
