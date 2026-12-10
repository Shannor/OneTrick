package main

import (
	"net/http"
	"oneTrick/api"
	"oneTrick/core/domain"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestE2ECharacterBaseline(t *testing.T) {
	e := newE2EEnv(t)
	fb := e.bungie
	const userID = "baseline-owner"
	e.seedUser(e2eSeedUser{
		ID: userID, MemberID: fb.bungieMemberID, PrimaryMembershipID: fb.destinyMemberID,
		DisplayName: fb.displayName, UniqueName: fb.uniqueName,
		Characters: []domain.Character{{ID: fb.characterID, Class: "Hunter"}},
	})
	rose := map[string]any{
		"displayProperties": map[string]any{"name": "Rose"}, "itemTypeDisplayName": "Hand Cannon",
		"stats": map[string]any{"stats": map[string]any{"4284893193": map[string]any{"value": 140}}},
	}
	if err := e.setDocument("d2ItemDefinitions", strconv.Itoa(e2eRoseItemHash), rose); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	e.bungie.setActivities([]fakeBungieActivity{
		{ActivityID: "101", ReferenceHash: e2eJavelin4RefHash, Mode: 10, Period: now.Add(-time.Hour), Kills: 10, Deaths: 5, Standing: 0},
		{ActivityID: "102", ReferenceHash: e2eJavelin4RefHash, Mode: 69, Period: now.Add(-2 * time.Hour), Kills: 8, Deaths: 4, Standing: 1},
	})
	params := &api.GetCharacterBaselineParams{}
	unauthenticated, err := e.client.GetCharacterBaselineWithResponse(e.ctx, userID, fb.characterID, params)
	requireStatus(t, "baseline without bearer", http.StatusUnauthorized, unauthenticated, err)
	bearer := withBearer(fb.accessToken)
	forbidden, err := e.client.GetCharacterBaselineWithResponse(e.ctx, "another-user", fb.characterID, params, bearer)
	requireStatus(t, "baseline as another owner", http.StatusForbidden, forbidden, err)
	invalid, err := e.client.GetCharacterBaselineWithResponse(e.ctx, userID, "garbage", params, bearer)
	requireStatus(t, "invalid baseline character ID", http.StatusBadRequest, invalid, err)
	missing, err := e.client.GetCharacterBaselineWithResponse(e.ctx, userID, "100", params, bearer)
	requireStatus(t, "unknown baseline character", http.StatusNotFound, missing, err)

	response, err := e.client.GetCharacterBaselineWithResponse(e.ctx, userID, fb.characterID, params, bearer)
	requireStatus(t, "compute baseline", http.StatusOK, response, err)
	r := requirePayload(t, "compute baseline", response.Body, response.JSON200)
	if r.Overall.MatchesPlayed != 2 || r.Overall.KD != 2 || r.Overall.WinRate != 0.5 ||
		r.ThreeVsThree.MatchesPlayed != 1 || r.SixVsSix.MatchesPlayed != 1 ||
		len(r.TopWeapons) != 1 || r.TopWeapons[0].PrecisionRate != 0.5 ||
		r.CompRank == nil || r.CompRank.Points != 5800 || len(r.EquippedWeapons) != 3 ||
		r.Subclass == nil || len(r.StarterGoals) < 2 {
		t.Fatalf("unexpected baseline: %+v", r)
	}
	if w := r.TopWeapons[0].Item; w.Name != "Rose" || w.RoundsPerMinute == nil || *w.RoundsPerMinute != 140 {
		t.Fatalf("weapon was not hydrated with manifest name and firing rate: %+v", w)
	}
	if response.HTTPResponse.Header.Get("Cache-Control") != "private, no-store" {
		t.Fatal("owner-only baseline was returned without private cache controls")
	}

	response, err = e.client.GetCharacterBaselineWithResponse(e.ctx, userID, fb.characterID, &api.GetCharacterBaselineParams{Refresh: new(true)}, bearer)
	requireStatus(t, "baseline during cooldown", http.StatusOK, response, err)
	cached := requirePayload(t, "baseline during cooldown", response.Body, response.JSON200)
	// Firestore persists timestamps at microsecond precision.
	r.ComputedAt, r.WindowStart, r.RefreshAvailableAt = r.ComputedAt.Truncate(time.Microsecond), r.WindowStart.Truncate(time.Microsecond), r.RefreshAvailableAt.Truncate(time.Microsecond)
	if r.CompRank.RecordedAt != nil {
		r.CompRank.RecordedAt = new(r.CompRank.RecordedAt.Truncate(time.Microsecond))
	}
	if !reflect.DeepEqual(cached, r) {
		t.Fatalf("cached report differs from computed report: computed=%+v cached=%+v", r, cached)
	}

	fb.mu.RLock()
	defer fb.mu.RUnlock()
	for path, calls := range fb.requests {
		switch {
		case strings.Contains(path, "/PostGameCarnageReport/"):
			t.Errorf("unexpected PGCR calls: %d", calls)
		case strings.HasSuffix(path, "/Stats/Activities/"), strings.HasSuffix(path, "/Stats/UniqueWeapons/"), strings.Contains(path, "/Profile/"):
			if calls != 1 {
				t.Errorf("expected one request for %s, got %d", path, calls)
			}
		}
	}
}
