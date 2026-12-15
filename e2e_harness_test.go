package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	firestoredriven "oneTrick/adapters/driven/firestore"
	"oneTrick/api"
	"oneTrick/clients/gcp"
	"oneTrick/core/domain"
	"oneTrick/core/inventory"
	"os"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

const e2eInternalAPIKey = "e2e-test-internal-key"

var e2eProjectSeq atomic.Int64

func init() {
	gin.SetMode(gin.TestMode)
}

type e2eEnv struct {
	t           *testing.T
	ctx         context.Context
	sessions    *firestoredriven.SessionStore
	snapshots   *firestoredriven.SnapshotStore
	aggregates  *firestoredriven.AggregateStore
	goals       *firestoredriven.GoalStore
	setDocument func(collection, id string, data map[string]any) error
	bungie      *fakeBungieServer
	server      *httptest.Server
	client      *api.ClientWithResponses
}

func newE2EEnv(t *testing.T) *e2eEnv {
	t.Helper()

	emulatorHost := os.Getenv("FIRESTORE_EMULATOR_HOST")
	if emulatorHost == "" {
		t.Skip("FIRESTORE_EMULATOR_HOST not set; skipping E2E test (start emulator and run `make test-e2e`)")
	}

	ctx := t.Context()
	projectID := fmt.Sprintf("onetrick-e2e-%d-%d", time.Now().UnixNano(), e2eProjectSeq.Add(1))
	db, err := gcp.NewFirestoreClient(ctx, projectID, "")
	if err != nil {
		t.Fatalf("create emulator firestore client: %v", err)
	}

	bungieStub := newFakeBungieServer()

	router, err := buildRouter(appConfig{
		appDB:              db,
		httpClient:         bungieStub.server.Client(),
		bungieAPIKey:       "e2e-test-bungie-api-key",
		bungieClientID:     "e2e-test-client-id",
		bungieClientSecret: "e2e-test-client-secret",
		bungieBaseURL:      bungieStub.URL(),
		bungieTokenURL:     bungieStub.TokenURL(),
		disableBungieRetry: true,
		internalAPIKey:     e2eInternalAPIKey,
		openAPIFilePath:    "./openapi.yaml",
	})
	if err != nil {
		bungieStub.Close()
		_ = db.Close()
		t.Fatalf("buildRouter failed: %v", err)
	}

	ts := httptest.NewServer(router)
	cli, err := api.NewClientWithResponses(ts.URL, api.WithHTTPClient(ts.Client()))
	if err != nil {
		ts.Close()
		bungieStub.Close()
		_ = db.Close()
		t.Fatalf("create typed API client: %v", err)
	}

	t.Cleanup(func() {
		ts.Close()
		bungieStub.Close()
		clearEmulatorProject(t, emulatorHost, projectID)
		_ = db.Close()
	})

	goalStore := firestoredriven.NewGoalStore(db)
	aggregateStore := firestoredriven.NewAggregateStore(db)
	aggregateStore.EnableGoalCheckpoints(goalStore)
	return &e2eEnv{
		t:          t,
		ctx:        ctx,
		sessions:   firestoredriven.NewSessionStore(db),
		snapshots:  firestoredriven.NewSnapshotStore(db),
		aggregates: aggregateStore,
		goals:      goalStore,
		setDocument: func(collection, id string, data map[string]any) error {
			_, err := db.Collection(collection).Doc(id).Set(ctx, data)
			return err
		},
		bungie: bungieStub,
		server: ts,
		client: cli,
	}
}

func clearEmulatorProject(t *testing.T, emulatorHost, projectID string) {
	t.Helper()
	clearURL := fmt.Sprintf("http://%s/emulator/v1/projects/%s/databases/(default)/documents", emulatorHost, projectID)
	req, err := http.NewRequest(http.MethodDelete, clearURL, nil)
	if err != nil {
		return
	}
	resp, err := http.DefaultClient.Do(req)
	if err == nil {
		_ = resp.Body.Close()
	}
}

func withBearer(token string) api.RequestEditorFn {
	return func(_ context.Context, req *http.Request) error {
		req.Header.Set("Authorization", "Bearer "+token)
		return nil
	}
}

func withInternalKey(key string) api.RequestEditorFn {
	return func(_ context.Context, req *http.Request) error {
		req.Header.Set("X-Internal-API-Key", key)
		return nil
	}
}

func requireStatus[T any, PT interface {
	*T
	StatusCode() int
}](t *testing.T, op string, wantStatus int, resp PT, err error) PT {
	t.Helper()
	if err != nil {
		t.Fatalf("%s request failed: %v", op, err)
	}
	if resp == nil {
		t.Fatalf("%s returned nil response", op)
	}
	if resp.StatusCode() != wantStatus {
		t.Fatalf("%s: expected status %d, got %d (body=%s)", op, wantStatus, resp.StatusCode(), responseBody(resp))
	}
	return resp
}

func requirePayload[T any](t *testing.T, op string, body []byte, payload *T) *T {
	t.Helper()
	if payload == nil {
		t.Fatalf("%s returned nil JSON payload (body=%s)", op, string(body))
	}
	return payload
}

func responseBody(resp any) string {
	v := reflect.ValueOf(resp)
	if !v.IsValid() || (v.Kind() == reflect.Ptr && v.IsNil()) {
		return ""
	}
	if v.Kind() == reflect.Ptr {
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return ""
	}
	bodyField := v.FieldByName("Body")
	if !bodyField.IsValid() || bodyField.Kind() != reflect.Slice || bodyField.Type().Elem().Kind() != reflect.Uint8 {
		return ""
	}
	return string(bodyField.Bytes())
}

type e2eSeedUser struct {
	ID                  string
	MemberID            string
	PrimaryMembershipID string
	DisplayName         string
	UniqueName          string
	Characters          []domain.Character
}

func (e *e2eEnv) seedUser(u e2eSeedUser) {
	e.t.Helper()
	now := time.Now().UTC()

	charIDs := make([]string, 0, len(u.Characters))
	chars := make([]map[string]any, 0, len(u.Characters))
	for _, ch := range u.Characters {
		charIDs = append(charIDs, ch.ID)
		chars = append(chars, map[string]any{
			"id":                  ch.ID,
			"class":               ch.Class,
			"race":                ch.Race,
			"currentTitle":        ch.CurrentTitle,
			"light":               ch.Light,
			"emblemUrl":           ch.EmblemURL,
			"emblemBackgroundUrl": ch.EmblemBackgroundURL,
			"color": map[string]any{
				"red": ch.EmblemColor.Red, "green": ch.EmblemColor.Green, "blue": ch.EmblemColor.Blue, "alpha": ch.EmblemColor.Alpha,
			},
		})
	}

	doc := map[string]any{
		"id":                    u.ID,
		"memberId":              u.MemberID,
		"primaryMembershipId":   u.PrimaryMembershipID,
		"displayName":           u.DisplayName,
		"uniqueName":            u.UniqueName,
		"displayNameLower":      lowercaseASCII(u.DisplayName),
		"uniqueNameLower":       lowercaseASCII(u.UniqueName),
		"createdAt":             now.Add(-48 * time.Hour),
		"lastUpdatedCharacters": now,
		"memberships": []map[string]any{
			{"id": u.PrimaryMembershipID, "type": 3, "displayName": u.DisplayName},
		},
		"characterIds": charIDs,
		"characters":   chars,
	}

	if err := e.setDocument("users", u.ID, doc); err != nil {
		e.t.Fatalf("seed user %s: %v", u.ID, err)
	}
}

func lowercaseASCII(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return string(b)
}

func (e *e2eEnv) seedSnapshot(snap domain.CharacterSnapshot) {
	e.t.Helper()
	if snap.Hash == "" {
		h, err := snap.Loadout.Hash()
		if err != nil {
			e.t.Fatalf("hash loadout for %s: %v", snap.ID, err)
		}
		snap.Hash = h
	}
	if _, err := e.snapshots.Create(e.ctx, snap); err != nil {
		e.t.Fatalf("seed snapshot %s: %v", snap.ID, err)
	}
	hist := domain.HistoryEntry{
		ParentID:    snap.ID,
		UserID:      snap.UserID,
		CharacterID: snap.CharacterID,
		Timestamp:   snap.CreatedAt.Add(5 * time.Minute),
		Meta:        snap.Loadout.HistoryMeta(),
	}
	if _, err := e.snapshots.CreateHistory(e.ctx, hist, snap.UpdatedAt); err != nil {
		e.t.Fatalf("seed snapshot history %s: %v", snap.ID, err)
	}
}

func (e *e2eEnv) seedAggregate(agg domain.Aggregate) {
	e.t.Helper()
	if _, err := e.aggregates.Create(e.ctx, agg); err != nil {
		e.t.Fatalf("seed aggregate %s: %v", agg.ID, err)
	}
}

func (e *e2eEnv) seedSession(ses domain.Session) string {
	e.t.Helper()
	result, err := e.sessions.CreateSessionsIfInactive(e.ctx, []domain.Session{ses})
	if err != nil {
		e.t.Fatalf("seed session: %v", err)
	}
	if len(result) != 1 || !result[0].Created {
		e.t.Fatalf("expected one newly seeded session, got %+v", result)
	}
	return result[0].Session.ID
}

func buildE2ELoadout(
	charID string,
	kinInst, kinName string, kinHash int64,
	enInst, enName string, enHash int64,
	powInst, powName string, powHash int64,
	subInst, subName string, subHash int64,
	exoticInst, exoticName string, exoticHash int64,
) domain.Loadout {
	makeItem := func(inst, name string, hash, bucket int64, typeName, tierName string, tierType int32) domain.ItemSnapshot {
		b := bucket
		return domain.ItemSnapshot{
			InstanceID: inst,
			Name:       name,
			ItemHash:   hash,
			BucketHash: &b,
			Details: domain.ItemProperties{
				CharacterID: charID,
				BaseInfo: domain.BaseItemInfo{
					Name:                       name,
					ItemHash:                   hash,
					InstanceID:                 inst,
					BucketHash:                 bucket,
					ItemTypeDisplayName:        typeName,
					TierTypeName:               tierName,
					TierType:                   tierType,
					ItemTypeAndTierDisplayName: fmt.Sprintf("%s %s", tierName, typeName),
				},
			},
		}
	}
	return domain.Loadout{
		inventory.KineticKey:  makeItem(kinInst, kinName, kinHash, inventory.Kinetic, "Hand Cannon", "Legendary", 5),
		inventory.EnergyKey:   makeItem(enInst, enName, enHash, inventory.Energy, "Shotgun", "Legendary", 5),
		inventory.PowerKey:    makeItem(powInst, powName, powHash, inventory.Power, "Grenade Launcher", "Legendary", 5),
		inventory.SubClassKey: makeItem(subInst, subName, subHash, inventory.SubClass, "Void Subclass", "Common", 2),
		inventory.LegArmorKey: makeItem(exoticInst, exoticName, exoticHash, inventory.LegArmor, "Leg Armor", "Exotic", 6),
	}
}

func buildE2EPerformance(kills, deaths, assists, standing float64) domain.Performance {
	kd := kills
	kda := kills + assists/2.0
	if deaths > 0 {
		kd = kills / deaths
		kda = (kills + assists/2.0) / deaths
	}
	pair := func(v float64, disp string) domain.StatValuePair {
		return domain.StatValuePair{Value: v, DisplayValue: disp, Present: true}
	}
	return domain.Performance{
		PlayerStats: domain.PlayerStats{
			Kills:      pair(kills, fmt.Sprintf("%.0f", kills)),
			Deaths:     pair(deaths, fmt.Sprintf("%.0f", deaths)),
			Assists:    pair(assists, fmt.Sprintf("%.0f", assists)),
			KD:         pair(kd, fmt.Sprintf("%.2f", kd)),
			KDA:        pair(kda, fmt.Sprintf("%.2f", kda)),
			Standing:   pair(standing, standingText(standing)),
			Team:       pair(16, "Alpha"),
			FireteamID: pair(1, "1"),
			TimePlayed: pair(480, "8m 0s"),
		},
		Weapons: map[string]domain.WeaponMetrics{
			fmt.Sprintf("%d", e2eRoseItemHash): {
				ReferenceID:         e2eRoseItemHash,
				BucketHash:          inventory.Kinetic,
				ItemTypeDisplayName: "Hand Cannon",
				HasDisplay:          true,
				Display:             domain.WeaponDisplay{Name: "Rose"},
				Stats: map[string]domain.UniqueStatValue{
					"uniqueWeaponKills": {
						Name:  "uniqueWeaponKills",
						Basic: pair(kills*0.6, fmt.Sprintf("%.0f", kills*0.6)),
					},
					"uniqueWeaponPrecisionKills": {
						Name:  "uniqueWeaponPrecisionKills",
						Basic: pair(kills*0.4, fmt.Sprintf("%.0f", kills*0.4)),
					},
				},
			},
		},
	}
}
