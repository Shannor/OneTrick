package main

import (
	"net/http"
	"oneTrick/api"
	"oneTrick/core/domain"
	"oneTrick/core/gamemode"
	"slices"
	"testing"
	"time"
)

const comparisonOwnerID = "comparison-owner"

func seedLoadoutComparison(env *e2eEnv) {
	characterID := env.bungie.characterID
	env.seedUser(e2eSeedUser{
		ID: comparisonOwnerID, MemberID: env.bungie.bungieMemberID,
		PrimaryMembershipID: env.bungie.destinyMemberID,
		DisplayName:         "Comparison Guardian", UniqueName: "Comparison Guardian#1234",
		Characters: []domain.Character{{ID: characterID, Class: "Hunter", Light: 2020}},
	})
	now := time.Now().UTC()
	for i, build := range []struct {
		id, name, kinetic, heavy string
		kineticHash, heavyHash   int64
	}{
		{"rose", "Rose + Matador", "Rose", "Cataphract GL3", e2eRoseItemHash, e2eCataphractItemHash},
		{"heavy-swap", "Rose + Apex Predator", "Rose", "Apex Predator", e2eRoseItemHash, 1851777734},
		{"pulse", "Pulse Rifle Build", "Messenger", "Cataphract GL3", 1053105955, e2eCataphractItemHash},
	} {
		snapshot := domain.CharacterSnapshot{
			ID: build.id, Name: build.name, UserID: comparisonOwnerID, CharacterID: characterID,
			CreatedAt: now.Add(-time.Duration(i+1) * time.Hour), UpdatedAt: now,
			Loadout: buildE2ELoadout(characterID,
				"k", build.kinetic, build.kineticHash,
				"e", "Matador 64", e2eMatadorItemHash,
				"p", build.heavy, build.heavyHash,
				"s", "Nightstalker", e2eNightstalkerHash,
				"x", "St0mp-EE5", e2eStompeesItemHash,
			),
			Stats: map[string]domain.ClassStat{"health": {Name: "Health", Value: int32(60 + 5*i)}},
		}
		env.seedSnapshot(snapshot)
		if build.id == "pulse" {
			continue
		}
		performance := buildE2EPerformance(12, 6, 3, 0)
		performance.FireteamContext = domain.FireteamSolo
		mode := gamemode.Trials
		activity := ""
		snapshotIDs := []string{build.id}
		if build.id == "heavy-swap" {
			mode = ""
			activity = "Control: Matchmade"
			performance.FireteamContext = ""
			snapshotIDs = nil // Legacy aggregate missing denormalized snapshotIds array.
		}
		env.seedAggregate(domain.Aggregate{
			ID: "agg-" + build.id, ActivityID: "activity-" + build.id,
			CharacterIDs: []string{characterID}, SnapshotIDs: snapshotIDs, CreatedAt: now,
			ActivityDetails: domain.ActivityInfo{EstimatedGameMode: mode, Activity: activity, Location: "Eventide Labs", Period: now},
			SnapshotLinks: map[string]domain.SnapshotLink{
				characterID: {CharacterID: characterID, SnapshotID: build.id, UserID: comparisonOwnerID},
			},
			Performance: map[string]domain.Performance{characterID: performance},
		})
	}
}

func TestE2E_LoadoutComparison(t *testing.T) {
	t.Parallel()
	env := newE2EEnv(t)
	seedLoadoutComparison(env)
	characterID := env.bungie.characterID
	params := &api.GetLoadoutComparisonParams{
		SnapshotIDs: []string{"pulse", "rose", "heavy-swap"},
		GameMode:    new(api.GameModeTrials),
	}
	bearer := withBearer("e2e-bearer")

	anonymous, err := env.client.GetLoadoutComparisonWithResponse(env.ctx, comparisonOwnerID, characterID, params)
	requireStatus(t, "GetLoadoutComparison(anonymous)", http.StatusUnauthorized, anonymous, err)
	forbidden, err := env.client.GetLoadoutComparisonWithResponse(env.ctx, "other-owner", characterID, params, bearer)
	requireStatus(t, "GetLoadoutComparison(other owner)", http.StatusForbidden, forbidden, err)

	raw, err := env.client.GetLoadoutComparisonWithResponse(env.ctx, comparisonOwnerID, characterID, params, bearer)
	response := requireStatus(t, "GetLoadoutComparison(Trials)", http.StatusOK, raw, err)
	body := requirePayload(t, "GetLoadoutComparison(Trials)", response.Body, response.JSON200)
	items := body.Items
	if response.HTTPResponse.Header.Get("Cache-Control") != "private, no-store" ||
		len(items) != 3 || items[0].Snapshot.ID != "pulse" || items[1].Snapshot.ID != "rose" || items[2].Snapshot.ID != "heavy-swap" ||
		items[0].MatchesPlayed != 0 || items[0].KD != nil || items[0].WinRate != nil ||
		items[1].MatchesPlayed != 1 || items[1].KD == nil || *items[1].KD != 2 || items[1].WinRate == nil || *items[1].WinRate != 1 ||
		items[2].MatchesPlayed != 0 || items[2].KD != nil || items[2].WinRate != nil {
		t.Fatalf("unexpected comparison: %s", response.Body)
	}

	// Parity check: heavy-swap has empty estimatedGameMode with "Control: Matchmade" activity
	// and no denormalized snapshotIds array. Enabling context must match non-context totals for
	// both QuickPlay (0 matches) and All modes (1 match with nil gameMode).
	assertSameTotals := func(label string, plain, contextual []api.ComparedLoadout) {
		t.Helper()
		if len(plain) != len(contextual) {
			t.Fatalf("%s: item count mismatch plain=%d contextual=%d", label, len(plain), len(contextual))
		}
		for i := range plain {
			a, b := plain[i], contextual[i]
			kdEqual := (a.KD == nil && b.KD == nil) || (a.KD != nil && b.KD != nil && *a.KD == *b.KD)
			wrEqual := (a.WinRate == nil && b.WinRate == nil) || (a.WinRate != nil && b.WinRate != nil && *a.WinRate == *b.WinRate)
			if a.Snapshot.ID != b.Snapshot.ID || a.MatchesPlayed != b.MatchesPlayed || !kdEqual || !wrEqual {
				t.Fatalf("%s[%d]: totals mismatch plain=%+v contextual=%+v", label, i, a, b)
			}
		}
	}

	params.GameMode = new(api.GameModeQuickPlay)
	params.IncludeContext = nil
	raw, err = env.client.GetLoadoutComparisonWithResponse(env.ctx, comparisonOwnerID, characterID, params, bearer)
	response = requireStatus(t, "GetLoadoutComparison(QuickPlay)", http.StatusOK, raw, err)
	quickplayPlain := requirePayload(t, "GetLoadoutComparison(QuickPlay)", response.Body, response.JSON200)

	params.IncludeContext = new(true)
	raw, err = env.client.GetLoadoutComparisonWithResponse(env.ctx, comparisonOwnerID, characterID, params, bearer)
	response = requireStatus(t, "GetLoadoutComparison(QuickPlay+context)", http.StatusOK, raw, err)
	quickplayContext := requirePayload(t, "GetLoadoutComparison(QuickPlay+context)", response.Body, response.JSON200)
	assertSameTotals("QuickPlay", quickplayPlain.Items, quickplayContext.Items)
	if quickplayContext.Items[2].MatchesPlayed != 0 || quickplayContext.Splits == nil || len(*quickplayContext.Splits) != 0 {
		t.Fatalf("heavy-swap should have zero QuickPlay matches with context enabled: %s", response.Body)
	}

	params.GameMode = nil
	params.IncludeContext = nil
	raw, err = env.client.GetLoadoutComparisonWithResponse(env.ctx, comparisonOwnerID, characterID, params, bearer)
	response = requireStatus(t, "GetLoadoutComparison(All)", http.StatusOK, raw, err)
	allPlain := requirePayload(t, "GetLoadoutComparison(All)", response.Body, response.JSON200)

	params.IncludeContext = new(true)
	raw, err = env.client.GetLoadoutComparisonWithResponse(env.ctx, comparisonOwnerID, characterID, params, bearer)
	response = requireStatus(t, "GetLoadoutComparison(context)", http.StatusOK, raw, err)
	body = requirePayload(t, "GetLoadoutComparison(context)", response.Body, response.JSON200)
	assertSameTotals("All", allPlain.Items, body.Items)
	if body.Items[1].MatchesPlayed != 1 || body.Items[2].MatchesPlayed != 1 {
		t.Fatalf("expected legacy heavy-swap aggregate included in All totals: %s", response.Body)
	}
	if body.Splits == nil || len(*body.Splits) != 2 ||
		(*body.Splits)[0].SnapshotID != "heavy-swap" || string((*body.Splits)[0].FireteamContext) != "unknown" ||
		(*body.Splits)[0].GameMode != nil ||
		(*body.Splits)[1].SnapshotID != "rose" || string((*body.Splits)[1].FireteamContext) != "solo" ||
		(*body.Splits)[1].GameMode == nil || *(*body.Splits)[1].GameMode != api.GameModeTrials ||
		(*body.Splits)[1].Map != "Eventide Labs" || (*body.Splits)[1].Kills != 12 || (*body.Splits)[1].Deaths != 6 {
		t.Fatalf("unexpected context splits: %s", response.Body)
	}

	if body.TrendMatches != nil {
		t.Fatalf("trend matches should require includeTrend: %s", response.Body)
	}
	params.IncludeTrend = new(true)
	params.IncludeContext = nil
	raw, err = env.client.GetLoadoutComparisonWithResponse(env.ctx, comparisonOwnerID, characterID, params, bearer)
	response = requireStatus(t, "GetLoadoutComparison(trend)", http.StatusOK, raw, err)
	body = requirePayload(t, "GetLoadoutComparison(trend)", response.Body, response.JSON200)
	if body.Splits == nil || body.TrendMatches == nil || len(*body.TrendMatches) != 2 {
		t.Fatalf("unexpected trend matches: %s", response.Body)
	}
	rose, heavy := (*body.TrendMatches)[1], (*body.TrendMatches)[0]
	if rose.SnapshotID != "rose" || rose.Map != "Eventide Labs" || rose.Kills != 12 || rose.Deaths != 6 ||
		!rose.Won || string(rose.FireteamContext) != "solo" || rose.GameMode == nil || *rose.GameMode != api.GameModeTrials ||
		heavy.SnapshotID != "heavy-swap" || heavy.GameMode != nil {
		t.Fatalf("unexpected match results: %s", response.Body)
	}

	params.SnapshotIDs = []string{"rose", "removed"}
	raw, err = env.client.GetLoadoutComparisonWithResponse(env.ctx, comparisonOwnerID, characterID, params, bearer)
	response = requireStatus(t, "GetLoadoutComparison(removed)", http.StatusOK, raw, err)
	body = requirePayload(t, "GetLoadoutComparison(removed)", response.Body, response.JSON200)
	if len(body.Items) != 1 || !slices.Equal(body.UnavailableSnapshotIDs, []string{"removed"}) {
		t.Fatalf("unexpected incomplete comparison: %s", response.Body)
	}

	params.SnapshotIDs = []string{"rose", "rose"}
	duplicate, err := env.client.GetLoadoutComparisonWithResponse(env.ctx, comparisonOwnerID, characterID, params, bearer)
	requireStatus(t, "GetLoadoutComparison(duplicate)", http.StatusBadRequest, duplicate, err)

	params.SnapshotIDs = []string{"rose", "invalid-\xff"}
	invalid, err := env.client.GetLoadoutComparisonWithResponse(env.ctx, comparisonOwnerID, characterID, params, bearer)
	requireStatus(t, "GetLoadoutComparison(invalid UTF-8)", http.StatusBadRequest, invalid, err)
}
