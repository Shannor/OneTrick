package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	httpadapter "oneTrick/adapters/driving/http"
	"oneTrick/api"
	"oneTrick/core/domain"
	"oneTrick/core/inventory"
	coresession "oneTrick/core/session"
	"oneTrick/logger"
	"oneTrick/ptr"
	"oneTrick/validator"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/gin-gonic/gin"
	"github.com/oapi-codegen/gin-middleware"
)

func TestSessionDetailHTTP(t *testing.T) {
	const (
		matchCount = 20
		// Keep the original 95% reduction budget for the 383,655-byte legacy fixture.
		maxDetailBytes = 19_182
	)
	store := sessionDetailFixture(matchCount)
	svc := coresession.NewService(store, store, store, nil, nil)
	router := newSessionDetailTestRouter(t, svc)

	detail := getSessionDetailTestResponse(router, "/sessions/fireteam/detail", "")
	compressed := getSessionDetailTestResponse(router, "/sessions/fireteam/detail", "gzip")
	for _, response := range []*httptest.ResponseRecorder{detail, compressed} {
		if response.Code != http.StatusOK {
			t.Fatalf("expected success, got %d: %s", response.Code, response.Body)
		}
	}
	if detail.Header().Get("Content-Encoding") != "" || compressed.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("unexpected encodings: plain=%q compressed=%q", detail.Header().Get("Content-Encoding"), compressed.Header().Get("Content-Encoding"))
	}
	if detail.Body.Len() > maxDetailBytes {
		t.Fatalf("uncompressed session detail is %d bytes, want at most %d", detail.Body.Len(), maxDetailBytes)
	}

	reader, err := gzip.NewReader(compressed.Body)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	body, err := io.ReadAll(reader)
	if err != nil || !bytes.Equal(body, detail.Body.Bytes()) {
		t.Fatalf("gzip round trip differs from uncompressed response: %v", err)
	}
	if !strings.Contains(compressed.Header().Get("Vary"), "Accept-Encoding") {
		t.Fatalf("expected encoding negotiation in Vary, got %q", compressed.Header().Get("Vary"))
	}

	var result api.SessionDetailResponse
	if err := json.Unmarshal(body, &result); err != nil {
		t.Fatal(err)
	}
	if result.Session.ID != "fireteam" || len(result.Matches) != matchCount || len(result.Participants) != 2 ||
		len(result.Loadouts) != 1 || len(result.CompanionLoadouts) != 2 {
		t.Fatalf("unexpected projection counts: session=%q matches=%d participants=%d owner loadouts=%d companion loadouts=%d",
			result.Session.ID, len(result.Matches), len(result.Participants), len(result.Loadouts), len(result.CompanionLoadouts))
	}
	latest := result.Matches[0]
	if latest.ID != "aggregate-19" || latest.ActivityID != "activity-19" || !latest.HasPerformance || !latest.Won ||
		latest.Kills != 12 || latest.Deaths != 5 || latest.Assists != 2 || len(latest.Companions) != 2 {
		t.Fatalf("unexpected latest match: %+v", latest)
	}
	if len(ptr.Deref(latest.WeaponKills)) != 8 || len(ptr.Deref(latest.PrecisionKills)) != 5 ||
		ptr.Deref(latest.WeaponKills)["1001"] != 1 || ptr.Deref(latest.PrecisionKills)["1001"] != 1 {
		t.Fatalf("unexpected latest owner weapon tallies: %+v / %+v", latest.WeaponKills, latest.PrecisionKills)
	}
	if m := result.WeaponMetadata["1001"]; len(result.WeaponMetadata) != 8 ||
		m.Name != "Exotic Pulse Rifle" || ptr.Deref(m.ItemTypeDisplayName) != "Pulse Rifle" || m.TierType != 6 {
		t.Fatalf("unexpected weapon metadata: %+v", result.WeaponMetadata)
	}
	companion := latest.Companions[0]
	if companion.CharacterID != "companion-a" || !companion.HasPerformance || companion.Kills != 12 ||
		ptr.Deref(companion.SessionID) != "session-companion-a" || ptr.Deref(companion.SnapshotID) != "snapshot-companion-a" {
		t.Fatalf("unexpected verified companion: %+v", companion)
	}
	private := result.Matches[len(result.Matches)-1]
	if !private.IsPrivate || private.Companions == nil || len(private.Companions) != 0 {
		t.Fatalf("unexpected companion data in private match: %+v", private)
	}
	owner := result.Loadouts["snapshot-owner"]
	preview := result.CompanionLoadouts["snapshot-companion-a"]
	if len(owner.Weapons) != 1 || len(preview.Weapons) != 1 || owner.Subclass == nil ||
		owner.Subclass.Super == nil || preview.Subclass == nil || owner.Subclass.Name != "Solar" ||
		preview.Subclass.Name != owner.Subclass.Name || len(owner.Stats) != 1 || owner.Stats[0].Name != "Health" {
		t.Fatalf("unexpected loadout projections: owner=%+v companion=%+v", owner, preview)
	}
	weapon, previewWeapon := owner.Weapons[0], preview.Weapons[0]
	if weapon.ItemHash != 1001 || weapon.ItemHash != previewWeapon.ItemHash || weapon.InstanceID != "weapon-instance" ||
		!weapon.IsEnhanced || !previewWeapon.IsEnhanced || !previewWeapon.HasActiveCatalyst ||
		string(weapon.CatalystState) != "active" || len(weapon.Sockets) != 1 {
		t.Fatalf("unexpected weapon projections: owner=%+v companion=%+v", weapon, previewWeapon)
	}
}

func TestSessionWeaponAttributionHTTP(t *testing.T) {
	const owner = "owner"
	store := &sessionDetailTestStore{sessions: make(map[string]domain.Session)}
	service := coresession.NewService(store, store, nil, nil, nil)
	router := newSessionDetailTestRouter(t, service)

	for _, tc := range []struct {
		name             string
		hasWeaponStats   bool
		weapons          map[string]domain.WeaponMetrics
		wantTotal        *int
		wantIdentified   int
		wantUnattributed int
	}{
		{name: "basic kills before extended stats"},
		{name: "confirmed zero", hasWeaponStats: true, wantTotal: new(0)},
		{
			name: "extended stats arrived", hasWeaponStats: true,
			weapons: map[string]domain.WeaponMetrics{"101": {
				ReferenceID: 101,
				Stats: map[string]domain.UniqueStatValue{
					"uniqueWeaponKills":          {Basic: domain.StatValuePair{Value: 8, Present: true}},
					"uniqueWeaponPrecisionKills": {Basic: domain.StatValuePair{Value: 4, Present: true}},
				},
			}},
			wantTotal: new(8), wantIdentified: 8,
		},
		{
			name: "legacy weapon with an unresolved hash",
			weapons: map[string]domain.WeaponMetrics{"legacy-weapon": {
				Stats: map[string]domain.UniqueStatValue{
					"uniqueWeaponKills": {Basic: domain.StatValuePair{Value: 8, Present: true}},
				},
			}},
			wantTotal: new(8), wantUnattributed: 8,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ses := domain.Session{ID: "session", CharacterID: owner, AggregateIDs: []string{"match"}}
			store.aggregates = []domain.Aggregate{{
				ID: "match", Performance: map[string]domain.Performance{
					owner: {
						PlayerStats: domain.PlayerStats{Kills: domain.StatValuePair{Value: 10, Present: true}},
						Weapons:     tc.weapons, HasWeaponStats: tc.hasWeaponStats,
					},
				},
			}}
			gotSummary := domain.PrepareSessionSummary(ses, store.aggregates).Build(domain.SessionSummaryLookups{})
			ses.Summary = &gotSummary
			store.sessions[ses.ID] = ses

			read := func(path string, dest any) {
				t.Helper()
				response := getSessionDetailTestResponse(router, path, "")
				if response.Code != http.StatusOK {
					t.Fatalf("GET %s returned %d: %s", path, response.Code, response.Body)
				}
				if err := json.Unmarshal(response.Body.Bytes(), dest); err != nil {
					t.Fatal(err)
				}
			}
			var card api.Session
			read("/sessions/session", &card)
			if card.Summary == nil || (card.Summary.WeaponKills == nil) != (tc.wantTotal == nil) ||
				ptr.Deref(card.Summary.WeaponKills) != ptr.Deref(tc.wantTotal) {
				t.Fatalf("unexpected card weapon total: %+v", card.Summary)
			}
			var detail api.SessionDetailResponse
			read("/sessions/session/detail", &detail)
			match := detail.Matches[0]
			if (match.WeaponKills == nil) != (tc.wantTotal == nil) ||
				(match.PrecisionKills == nil) != (tc.wantTotal == nil) ||
				ptr.Deref(match.WeaponKills)["101"] != tc.wantIdentified ||
				ptr.Deref(match.UnattributedWeaponKills) != tc.wantUnattributed {
				t.Fatalf("unexpected detail weapon tally: %+v", match)
			}
			if tc.wantIdentified > 0 && ptr.Deref(match.PrecisionKills)["101"] != 4 {
				t.Fatalf("expected precision kills after the report arrived: %+v", match)
			}
		})
	}
}

func TestSessionDetailHTTPErrorsAndEmptySession(t *testing.T) {
	store := &sessionDetailTestStore{sessions: map[string]domain.Session{
		"empty": {CharacterID: "owner"},
	}}
	svc := coresession.NewService(store, nil, nil, nil, nil)
	router := newSessionDetailTestRouter(t, svc)

	for _, tc := range []struct {
		path string
		code int
	}{
		{"/sessions/empty/detail", http.StatusOK},
		{"/sessions/%20/detail", http.StatusBadRequest},
		{"/sessions/%FF/detail", http.StatusBadRequest},
		{"/sessions/missing/detail", http.StatusNotFound},
		{"/sessions/unavailable/detail", http.StatusInternalServerError},
	} {
		t.Run(tc.path, func(t *testing.T) {
			response := getSessionDetailTestResponse(router, tc.path, "gzip")
			if response.Code != tc.code || response.Header().Get("Content-Encoding") != "" {
				t.Fatalf("got status %d and encoding %q: %s", response.Code, response.Header().Get("Content-Encoding"), response.Body)
			}
			if tc.code != http.StatusOK {
				var result api.OneTrickError
				if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || result.Message == "" || result.Status == "" {
					t.Fatalf("expected a documented error: %s (%v)", response.Body, err)
				}
				return
			}
			var result api.SessionDetailResponse
			if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if result.Session.ID != "empty" || result.Session.AggregateIDs == nil || result.Matches == nil ||
				result.Loadouts == nil || result.CompanionLoadouts == nil || result.Participants == nil || result.WeaponMetadata == nil {
				t.Fatalf("expected empty arrays and maps: %s", response.Body)
			}
		})
	}
}

func TestHTTPCompressionThreshold(t *testing.T) {
	for _, tc := range []struct {
		name     string
		size     int
		accept   string
		encoding string
	}{
		{"below threshold", 1023, "gzip", ""},
		{"at threshold", 1024, "gzip", "gzip"},
		{"gzip declined", 1024, "gzip;q=0", ""},
		{"zstd disabled", 1024, "zstd", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			router := gin.New()
			router.GET("/example", func(c *gin.Context) {
				c.String(http.StatusOK, "%s", strings.Repeat("a", tc.size))
			})
			handler, err := compressHTTPHandler(router)
			if err != nil {
				t.Fatal(err)
			}
			response := getSessionDetailTestResponse(handler, "/example", tc.accept)
			if response.Code != http.StatusOK || response.Header().Get("Content-Encoding") != tc.encoding {
				t.Fatalf("got status %d and encoding %q, want 200 and %q", response.Code, response.Header().Get("Content-Encoding"), tc.encoding)
			}
		})
	}
}

func TestHTTPCompressionPreservesGinRecovery(t *testing.T) {
	router := gin.New()
	router.Use(logger.SlogRecovery())
	router.GET("/panic", func(c *gin.Context) {
		c.Status(http.StatusOK)
		panic("test recovery")
	})
	handler, err := compressHTTPHandler(router)
	if err != nil {
		t.Fatal(err)
	}
	response := getSessionDetailTestResponse(handler, "/panic", "gzip")
	if response.Code != http.StatusInternalServerError || response.Header().Get("Content-Encoding") != "" {
		t.Fatalf("got status %d and encoding %q after panic", response.Code, response.Header().Get("Content-Encoding"))
	}
}

func newSessionDetailTestRouter(t *testing.T, svc coresession.Service) http.Handler {
	t.Helper()
	swagger, err := api.GetSwagger()
	if err != nil {
		t.Fatal(err)
	}
	swagger.Servers = nil
	router := gin.New()
	router.Use(logger.CanonicalLogger(), logger.SlogRecovery())
	router.Use(ginmiddleware.OapiRequestValidatorWithOptions(swagger, &ginmiddleware.Options{
		ErrorHandler: httpadapter.GinValidationErrorHandler,
		Options:      openapi3filter.Options{AuthenticationFunc: validator.Authenticate},
	}))
	handler := api.NewStrictHandler(Server{SessionService: svc}, []api.StrictMiddlewareFunc{
		logger.GinStrictMiddleware[api.StrictHandlerFunc],
	})
	api.RegisterHandlersWithOptions(router, handler, api.GinServerOptions{ErrorHandler: httpadapter.GinParamErrorHandler})
	wrapped, err := compressHTTPHandler(router)
	if err != nil {
		t.Fatal(err)
	}
	return wrapped
}

func getSessionDetailTestResponse(handler http.Handler, path, encoding string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if encoding != "" {
		req.Header.Set("Accept-Encoding", encoding)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, req)
	return response
}

type sessionDetailTestStore struct {
	coresession.Store
	coresession.AggregateStore
	sessions   map[string]domain.Session
	aggregates []domain.Aggregate
	snapshots  map[string]domain.CharacterSnapshot
}

func (s *sessionDetailTestStore) Get(_ context.Context, id string) (domain.Session, error) {
	if !utf8.ValidString(id) {
		return domain.Session{}, errors.New("store rejected invalid UTF-8")
	}
	if id == "unavailable" {
		return domain.Session{}, errors.New("store unavailable")
	}
	if ses, ok := s.sessions[id]; ok {
		return ses, nil
	}
	return domain.Session{}, coresession.ErrNotFound
}

func (s *sessionDetailTestStore) ListByIDs(_ context.Context, ids []string) ([]domain.Aggregate, error) {
	if len(ids) != len(s.aggregates) {
		return nil, fmt.Errorf("unexpected aggregate IDs: %v", ids)
	}
	return slices.Clone(s.aggregates), nil
}

func (s *sessionDetailTestStore) GetByIDs(_ context.Context, ids []string) ([]domain.CharacterSnapshot, error) {
	result := make([]domain.CharacterSnapshot, 0, len(ids))
	for _, id := range ids {
		if snapshot, ok := s.snapshots[id]; ok {
			result = append(result, snapshot)
		} else {
			return nil, fmt.Errorf("unexpected snapshot ID: %s", id)
		}
	}
	return result, nil
}

func sessionDetailFixture(matchCount int) *sessionDetailTestStore {
	store := &sessionDetailTestStore{snapshots: make(map[string]domain.CharacterSnapshot)}
	ses := domain.Session{
		ID: "fireteam", UserID: "user-owner", CharacterID: "owner",
		AggregateIDs: make([]string, 0, matchCount),
	}
	sockets := []domain.Socket{
		{PlugHash: 1, Name: "Catalyst", ItemTypeDisplayName: "Catalyst", IsEnabled: new(true), IsVisible: new(true)},
		{PlugHash: 2, Name: "Enhancement 1", IsEnabled: new(true), IsVisible: new(false)},
	}
	weapon := domain.ItemSnapshot{Details: domain.ItemProperties{
		BaseInfo: domain.BaseItemInfo{
			ItemHash: 1001, InstanceID: "weapon-instance", Name: "Exotic Pulse Rifle", TierType: 6,
			ItemTypeDisplayName: "Pulse Rifle", BucketHash: inventory.Kinetic,
		},
		Sockets: sockets, HasSockets: true,
	}}
	subclass := domain.ItemSnapshot{Name: " Solar ", Details: domain.ItemProperties{
		BaseInfo: domain.BaseItemInfo{ItemHash: 1002, Name: "  "},
		Sockets: []domain.Socket{
			{PlugHash: 3, Name: "Golden Gun", ItemTypeDisplayName: "Solar Super", IsEnabled: new(true), IsVisible: new(true)},
		},
	}}
	characters := []string{"owner", "companion-a", "companion-b"}
	for _, charID := range characters {
		id := "snapshot-" + charID
		store.snapshots[id] = domain.CharacterSnapshot{
			ID: id, Name: "Solar Pulse", CharacterID: charID,
			Loadout: domain.Loadout{inventory.KineticKey: weapon, inventory.SubClassKey: subclass},
			Stats:   map[string]domain.ClassStat{"health": {Name: "Health", Value: 45}, "power": {Name: "Power", Value: 200}},
		}
	}

	for i := range matchCount {
		id := fmt.Sprintf("aggregate-%02d", i)
		period := time.Date(2026, time.April, 20, 20, i, 0, 0, time.UTC)
		aggregate := domain.Aggregate{
			ID: id, CreatedAt: period,
			ActivityDetails: domain.ActivityInfo{
				InstanceID: fmt.Sprintf("activity-%02d", i), Period: period,
				Location: "Endless Vale", Activity: "Trials of Osiris", EstimatedGameMode: "trials",
				IsPrivate: i == 0, HasIsPrivate: true,
			},
			SnapshotLinks: make(map[string]domain.SnapshotLink, len(characters)),
			Performance:   make(map[string]domain.Performance, len(characters)),
		}
		for j, charID := range characters {
			link := domain.SnapshotLink{
				CharacterID: charID, SnapshotID: "snapshot-" + charID, UserID: "user-" + charID,
				DisplayName: charID, SessionID: "session-" + charID, ConfidenceLevel: domain.ConfidenceHigh,
			}
			if charID == ses.CharacterID {
				link.SessionID = ses.ID
			}
			aggregate.SnapshotLinks[charID] = link
			aggregate.Performance[charID] = sessionDetailFixturePerformance(i, j, weapon.Details)
		}
		// Same fireteam ID on the opposite team must never grant companion access.
		aggregate.SnapshotLinks["opponent"] = domain.SnapshotLink{
			CharacterID: "opponent", SessionID: "opponent-session", UserID: "opponent-user", SnapshotID: "opponent-snapshot",
		}
		aggregate.Performance["opponent"] = domain.Performance{
			PlayerStats: domain.PlayerStats{
				Team: domain.StatValuePair{Present: true, Value: 2}, FireteamID: domain.StatValuePair{Present: true, Value: 99},
			},
		}
		ses.AggregateIDs = append(ses.AggregateIDs, id)
		store.aggregates = append(store.aggregates, aggregate)
	}
	store.sessions = map[string]domain.Session{ses.ID: ses}
	return store
}

func sessionDetailFixturePerformance(match, player int, item domain.ItemProperties) domain.Performance {
	present := func(value float64) domain.StatValuePair {
		return domain.StatValuePair{Present: true, Value: value}
	}
	performance := domain.Performance{
		PlayerStats: domain.PlayerStats{
			Kills: present(12), Deaths: present(5), Assists: present(2), Standing: present(0),
			Team: present(1), FireteamID: present(99), TimePlayed: present(420),
		},
		Weapons: make(map[string]domain.WeaponMetrics),
	}
	for slot := range 8 {
		hash := 1000 + slot
		performance.Weapons[fmt.Sprint(hash)] = domain.WeaponMetrics{
			ReferenceID: int64(hash), Properties: &item,
			Stats: map[string]domain.UniqueStatValue{
				"uniqueWeaponKills":          {Basic: present(float64((match+player+slot)%5 + 1))},
				"uniqueWeaponPrecisionKills": {Basic: present(float64((match*player + slot) % 3))},
			},
		}
	}
	return performance
}
