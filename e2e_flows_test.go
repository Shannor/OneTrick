package main

import (
	"net/http"
	"oneTrick/api"
	"oneTrick/core/domain"
	"oneTrick/core/gamemode"
	"testing"
	"time"
)

func TestE2E_HealthAndDiscovery(t *testing.T) {
	t.Parallel()
	env := newE2EEnv(t)

	env.seedUser(e2eSeedUser{
		ID:                  "user_primary",
		MemberID:            "90000001",
		PrimaryMembershipID: "4611686018499000001",
		DisplayName:         "E2EGuardian",
		UniqueName:          "E2EGuardian#9001",
		Characters: []domain.Character{
			{ID: "2305843009900000001", Class: "Hunter", Race: "Human", Light: 2020},
			{ID: "2305843009900000002", Class: "Warlock", Race: "Awoken", Light: 2015},
		},
	})
	env.bungie.searchResults = []map[string]any{
		{
			"bungieGlobalDisplayName":     "E2EBungieOnly",
			"bungieGlobalDisplayNameCode": 7777,
			"bungieNetMembershipId":       "90000099",
			"destinyMemberships": []map[string]any{
				{"membershipId": "4611686018499000099", "membershipType": 3, "displayName": "E2EBungieOnly"},
			},
		},
	}

	t.Run("ping and openapi schema", func(t *testing.T) {
		pingResp, err := env.client.GetPingWithResponse(env.ctx)
		if err != nil {
			t.Fatalf("GetPing failed: %v", err)
		}
		if pingResp.StatusCode() != http.StatusOK || pingResp.JSON200 == nil || pingResp.JSON200.Ping != "pong" {
			t.Fatalf("expected 200 pong, got status=%d body=%s", pingResp.StatusCode(), string(pingResp.Body))
		}

		specResp, err := env.server.Client().Get(env.server.URL + "/openapi")
		if err != nil {
			t.Fatalf("GET /openapi failed: %v", err)
		}
		defer specResp.Body.Close()
		if specResp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 on /openapi, got %d", specResp.StatusCode)
		}
	})

	t.Run("get user by internal ID, memberId, primaryMembershipId, and 404", func(t *testing.T) {
		for _, lookupID := range []string{"user_primary", "90000001", "4611686018499000001"} {
			resp, err := env.client.GetUserWithResponse(env.ctx, lookupID)
			if err != nil {
				t.Fatalf("GetUser(%s) failed: %v", lookupID, err)
			}
			if resp.StatusCode() != http.StatusOK || resp.JSON200 == nil {
				t.Fatalf("GetUser(%s): expected 200, got %d (%s)", lookupID, resp.StatusCode(), string(resp.Body))
			}
			if resp.JSON200.Id != "user_primary" || resp.JSON200.DisplayName != "E2EGuardian" {
				t.Fatalf("GetUser(%s): unexpected user %+v", lookupID, resp.JSON200)
			}
			if len(resp.JSON200.Characters) != 2 {
				t.Fatalf("GetUser(%s): expected 2 characters, got %d", lookupID, len(resp.JSON200.Characters))
			}
		}

		missingResp, err := env.client.GetUserWithResponse(env.ctx, "does_not_exist")
		if err != nil {
			t.Fatalf("GetUser(missing) failed: %v", err)
		}
		if missingResp.StatusCode() != http.StatusNotFound {
			t.Fatalf("expected 404 for unknown user, got %d", missingResp.StatusCode())
		}
	})

	t.Run("search merges recorded Firestore users and Bungie results and rejects blank prefix", func(t *testing.T) {
		resp, err := env.client.SearchWithResponse(env.ctx, api.SearchJSONRequestBody{
			Prefix: "E2EGuardian",
			Page:   0,
		})
		if err != nil {
			t.Fatalf("Search failed: %v", err)
		}
		if resp.StatusCode() != http.StatusOK || resp.JSON200 == nil {
			t.Fatalf("expected 200, got %d (%s)", resp.StatusCode(), string(resp.Body))
		}
		var foundRecorded, foundBungie bool
		for _, item := range resp.JSON200.Results {
			if item.UserID != nil && *item.UserID == "user_primary" && item.IsRecorded {
				foundRecorded = true
			}
			if item.DisplayName == "E2EBungieOnly" && !item.IsRecorded {
				foundBungie = true
			}
		}
		if !foundRecorded || !foundBungie {
			t.Fatalf("expected both recorded and Bungie search matches, got %+v", resp.JSON200.Results)
		}

		badResp, err := env.client.SearchWithResponse(env.ctx, api.SearchJSONRequestBody{
			Prefix: "   ",
			Page:   0,
		})
		if err != nil {
			t.Fatalf("Search(blank) failed: %v", err)
		}
		if badResp.StatusCode() != http.StatusBadRequest {
			t.Fatalf("expected 400 for blank prefix, got %d", badResp.StatusCode())
		}
	})
}

func TestE2E_SessionLifecycleAndFireteam(t *testing.T) {
	t.Parallel()
	env := newE2EEnv(t)

	const (
		userID       = "user_session_owner"
		otherUserID  = "user_other"
		charID       = "2305843009900000101"
		altCharID    = "2305843009900000102"
		primaryMemID = "4611686018499000101"
		otherMemID   = "4611686018499000102"
	)

	env.seedUser(e2eSeedUser{
		ID:                  userID,
		MemberID:            "90000101",
		PrimaryMembershipID: primaryMemID,
		DisplayName:         "SessionOwner",
		UniqueName:          "SessionOwner#1001",
		Characters: []domain.Character{
			{ID: charID, Class: "Hunter", Light: 2020},
			{ID: altCharID, Class: "Warlock", Light: 2015},
		},
	})
	env.seedUser(e2eSeedUser{
		ID:                  otherUserID,
		MemberID:            "90000102",
		PrimaryMembershipID: otherMemID,
		DisplayName:         "OtherPlayer",
		UniqueName:          "OtherPlayer#1002",
	})

	// 1. Start session
	startResp, err := env.client.StartSessionWithResponse(env.ctx, &api.StartSessionParams{
		XUserID:       userID,
		XMembershipID: primaryMemID,
	}, api.StartSessionJSONRequestBody{
		UserID:      userID,
		CharacterID: charID,
		TrackComp:   new(false),
	})
	if err != nil {
		t.Fatalf("StartSession failed: %v", err)
	}
	if startResp.StatusCode() != http.StatusCreated || startResp.JSON201 == nil {
		t.Fatalf("StartSession: expected 201, got %d (%s)", startResp.StatusCode(), string(startResp.Body))
	}
	sessionID := startResp.JSON201.ID
	if sessionID == "" || startResp.JSON201.Status == nil || *startResp.JSON201.Status != api.SessionPending {
		t.Fatalf("unexpected created session: %+v", startResp.JSON201)
	}

	// 2. Duplicate active session on same character -> 400
	dupResp, err := env.client.StartSessionWithResponse(env.ctx, &api.StartSessionParams{
		XUserID:       userID,
		XMembershipID: primaryMemID,
	}, api.StartSessionJSONRequestBody{
		UserID:      userID,
		CharacterID: charID,
		TrackComp:   new(false),
	})
	if err != nil {
		t.Fatalf("duplicate StartSession failed: %v", err)
	}
	if dupResp.StatusCode() != http.StatusBadRequest {
		t.Fatalf("expected 400 for duplicate active session, got %d", dupResp.StatusCode())
	}

	// 3. Get & List filters (both /sessions and /users/{userId}/sessions)
	getResp, err := env.client.GetSessionWithResponse(env.ctx, sessionID)
	if err != nil || getResp.StatusCode() != http.StatusOK || getResp.JSON200 == nil || getResp.JSON200.ID != sessionID {
		t.Fatalf("GetSession failed: err=%v status=%d", err, getResp.StatusCode())
	}

	listResp, err := env.client.GetSessionsWithResponse(env.ctx, &api.GetSessionsParams{
		UserID:      new(userID),
		CharacterID: new(charID),
		Status:      new(api.GetSessionsParamsStatusSessionRequestPending),
		Count:       10,
		Page:        0,
	})
	if err != nil || listResp.StatusCode() != http.StatusOK || listResp.JSON200 == nil {
		t.Fatalf("GetSessions failed: err=%v status=%d", err, listResp.StatusCode())
	}
	if len(*listResp.JSON200) != 1 || (*listResp.JSON200)[0].ID != sessionID {
		t.Fatalf("expected 1 matching pending session, got %+v", *listResp.JSON200)
	}

	userListResp, err := env.client.GetUserSessionsWithResponse(env.ctx, userID, &api.GetUserSessionsParams{
		CharacterID: charID,
		Status:      new(api.GetUserSessionsParamsStatusSessionRequestPending),
		Count:       10,
		Page:        0,
	})
	if err != nil || userListResp.StatusCode() != http.StatusOK || userListResp.JSON200 == nil {
		t.Fatalf("GetUserSessions failed: err=%v status=%d", err, userListResp.StatusCode())
	}
	if len(*userListResp.JSON200) != 1 || (*userListResp.JSON200)[0].ID != sessionID {
		t.Fatalf("expected 1 user session, got %+v", *userListResp.JSON200)
	}

	// 4. Rename session via PUT
	updateResp, err := env.client.UpdateSessionWithResponse(env.ctx, sessionID, &api.UpdateSessionParams{
		XUserID:       userID,
		XMembershipID: primaryMemID,
	}, api.UpdateSessionJSONRequestBody{
		Name:        "Renamed Control Run",
		Description: new("Updated description"),
	})
	if err != nil || updateResp.StatusCode() != http.StatusOK || updateResp.JSON200 == nil {
		t.Fatalf("UpdateSession failed: err=%v status=%d", err, updateResp.StatusCode())
	}
	if updateResp.JSON200.Name == nil || *updateResp.JSON200.Name != "Renamed Control Run" {
		t.Fatalf("expected renamed session, got %+v", updateResp.JSON200.Name)
	}

	// 5. Complete session
	completeResp, err := env.client.CompleteSessionWithResponse(env.ctx, sessionID, &api.CompleteSessionParams{
		XUserID:       userID,
		XMembershipID: primaryMemID,
	}, api.CompleteSessionJSONRequestBody{
		CharacterID: charID,
		Name:        new("Completed Control Run"),
		CompletedAt: new(time.Now().UTC().Format(time.RFC3339)),
	})
	if err != nil || completeResp.StatusCode() != http.StatusOK || completeResp.JSON200 == nil {
		t.Fatalf("CompleteSession failed: err=%v status=%d", err, completeResp.StatusCode())
	}
	if completeResp.JSON200.Status == nil || *completeResp.JSON200.Status != api.SessionComplete || completeResp.JSON200.CompletedAt == nil {
		t.Fatalf("expected complete status and completedAt, got %+v", completeResp.JSON200)
	}
	// Wait for the detached complete-session-finalize-bg goroutine to persist the final
	// check-in snapshot before deleting the session or opening another transaction.
	finalizeDeadline := time.Now().Add(2 * time.Second)
	for {
		doc, err := env.db.Collection("sessions").Doc(sessionID).Get(env.ctx)
		if err == nil {
			if snapID, _ := doc.Data()["lastSnapshotId"].(string); snapID != "" {
				break
			}
		}
		if time.Now().After(finalizeDeadline) {
			t.Fatalf("timed out waiting for async CompleteSession finalization on %s", sessionID)
		}
		time.Sleep(10 * time.Millisecond)
	}

	// 6. Ownership guard on DELETE (401 for non-owner, 204 for owner, then 404 on GET)
	unauthDel, err := env.client.DeleteSessionWithResponse(env.ctx, sessionID, &api.DeleteSessionParams{
		XUserID: otherUserID,
	})
	if err != nil || unauthDel.StatusCode() != http.StatusUnauthorized {
		t.Fatalf("expected 401 on non-owner delete, got err=%v status=%d", err, unauthDel.StatusCode())
	}

	delResp, err := env.client.DeleteSessionWithResponse(env.ctx, sessionID, &api.DeleteSessionParams{
		XUserID: userID,
	})
	if err != nil || delResp.StatusCode() != http.StatusNoContent {
		t.Fatalf("expected 204 on owner delete, got err=%v status=%d", err, delResp.StatusCode())
	}

	afterDel, err := env.client.GetSessionWithResponse(env.ctx, sessionID)
	if err != nil || afterDel.StatusCode() != http.StatusNotFound {
		t.Fatalf("expected 404 after delete, got err=%v status=%d", err, afterDel.StatusCode())
	}

	// 7. POST /users/{userId}/sessions validation + happy path
	mismatchResp, err := env.client.StartUserSessionWithResponse(env.ctx, userID, &api.StartUserSessionParams{
		XUserID:       userID,
		XMembershipID: primaryMemID,
	}, api.StartUserSessionJSONRequestBody{
		UserID:      otherUserID,
		CharacterID: altCharID,
		TrackComp:   new(false),
	})
	if err != nil || mismatchResp.StatusCode() != http.StatusBadRequest {
		t.Fatalf("expected 400 for mismatched path/body userId, got err=%v status=%d", err, mismatchResp.StatusCode())
	}

	userRouteResp, err := env.client.StartUserSessionWithResponse(env.ctx, userID, &api.StartUserSessionParams{
		XUserID:       userID,
		XMembershipID: primaryMemID,
	}, api.StartUserSessionJSONRequestBody{
		UserID:      userID,
		CharacterID: altCharID,
		TrackComp:   new(false),
	})
	if err != nil || userRouteResp.StatusCode() != http.StatusCreated || userRouteResp.JSON201 == nil {
		t.Fatalf("StartUserSession failed: err=%v status=%d", err, userRouteResp.StatusCode())
	}
	_, _ = env.client.DeleteSessionWithResponse(env.ctx, userRouteResp.JSON201.ID, &api.DeleteSessionParams{XUserID: userID})

	// 8. POST /fireteam/sessions idempotency (started -> skipped_active)
	ftReq := api.StartFireteamSessionsJSONRequestBody{
		TrackComp: new(false),
		Members: []api.FireteamSessionMemberTarget{
			{UserID: userID, CharacterID: altCharID},
		},
	}
	ft1, err := env.client.StartFireteamSessionsWithResponse(
		env.ctx,
		&api.StartFireteamSessionsParams{XUserID: userID, XMembershipID: primaryMemID},
		ftReq,
		withBearer("e2e-bearer"),
	)
	if err != nil || ft1.StatusCode() != http.StatusOK || ft1.JSON200 == nil {
		t.Fatalf("StartFireteamSessions #1 failed: err=%v status=%d body=%s", err, ft1.StatusCode(), string(ft1.Body))
	}
	if len(ft1.JSON200.Results) != 1 || ft1.JSON200.Results[0].Outcome != api.FireteamSessionOutcomeStarted {
		t.Fatalf("expected started outcome, got %+v", ft1.JSON200.Results)
	}

	ft2, err := env.client.StartFireteamSessionsWithResponse(
		env.ctx,
		&api.StartFireteamSessionsParams{XUserID: userID, XMembershipID: primaryMemID},
		ftReq,
		withBearer("e2e-bearer"),
	)
	if err != nil || ft2.StatusCode() != http.StatusOK || ft2.JSON200 == nil {
		t.Fatalf("StartFireteamSessions #2 failed: err=%v status=%d", err, ft2.StatusCode())
	}
	if len(ft2.JSON200.Results) != 1 || ft2.JSON200.Results[0].Outcome != api.FireteamSessionOutcomeSkippedActive {
		t.Fatalf("expected skipped_active on repeat call, got %+v", ft2.JSON200.Results)
	}
}

func TestE2E_SessionAggregatesAndTelemetry(t *testing.T) {
	t.Parallel()
	env := newE2EEnv(t)

	now := time.Now().UTC()
	const (
		ownerID        = "user_telemetry"
		teammateID     = "user_teammate"
		ownerCharID    = "2305843009900000201"
		teammateCharID = "2305843009900000202"
		snapID         = "snap_telemetry_main"
		sessionID      = "ses_telemetry_complete"
	)

	env.seedUser(e2eSeedUser{
		ID:                  ownerID,
		MemberID:            "90000201",
		PrimaryMembershipID: "4611686018499000201",
		DisplayName:         "TelemetryHero",
		UniqueName:          "TelemetryHero#2001",
		Characters:          []domain.Character{{ID: ownerCharID, Class: "Hunter", Light: 2020}},
	})
	env.seedUser(e2eSeedUser{
		ID:                  teammateID,
		MemberID:            "90000202",
		PrimaryMembershipID: "4611686018499000202",
		DisplayName:         "TelemetryMate",
		UniqueName:          "TelemetryMate#2002",
		Characters:          []domain.Character{{ID: teammateCharID, Class: "Titan", Light: 2018}},
	})

	env.seedSnapshot(domain.CharacterSnapshot{
		ID:          snapID,
		Name:        "Rose + Matador",
		UserID:      ownerID,
		CharacterID: ownerCharID,
		CreatedAt:   now.Add(-6 * time.Hour),
		UpdatedAt:   now.Add(-2 * time.Hour),
		Loadout: buildE2ELoadout(
			ownerCharID,
			"inst1", "Rose", e2eRoseItemHash,
			"inst2", "Matador 64", e2eMatadorItemHash,
			"inst3", "Cataphract GL3", e2eCataphractItemHash,
			"inst4", "Nightstalker", e2eNightstalkerHash,
			"inst5", "St0mp-EE5", e2eStompeesItemHash,
		),
	})

	aggIDs := make([]string, 0, 5)
	modes := []string{gamemode.QuickPlay, gamemode.QuickPlay, gamemode.QuickPlay, gamemode.Competitive, gamemode.Competitive}
	for i, gm := range modes {
		aggID := "agg_tel_" + string(rune('1'+i))
		aggIDs = append(aggIDs, aggID)
		period := now.Add(time.Duration(-4+i) * 20 * time.Minute)
		links := map[string]domain.SnapshotLink{
			ownerCharID: {
				CharacterID:      ownerCharID,
				SnapshotID:       snapID,
				SessionID:        sessionID,
				ConfidenceLevel:  domain.ConfidenceHigh,
				ConfidenceSource: domain.ConfidenceSourceSystem,
				CreatedAt:        period,
				UserID:           ownerID,
				DisplayName:      "TelemetryHero",
				CharacterClass:   "Hunter",
			},
		}
		perfs := map[string]domain.Performance{
			ownerCharID: buildE2EPerformance(18, 9, 6, 0),
		}
		charIDs := []string{ownerCharID}
		if i == 0 {
			charIDs = append(charIDs, teammateCharID)
			links[teammateCharID] = domain.SnapshotLink{
				CharacterID:      teammateCharID,
				SessionID:        "ses_teammate_companion",
				ConfidenceLevel:  domain.ConfidenceMedium,
				ConfidenceSource: domain.ConfidenceSourceSystem,
				CreatedAt:        period,
				UserID:           teammateID,
				DisplayName:      "TelemetryMate",
				CharacterClass:   "Titan",
			}
			perfs[teammateCharID] = buildE2EPerformance(16, 10, 8, 0)
		}
		env.seedAggregate(domain.Aggregate{
			ID:           aggID,
			ActivityID:   "9900002000" + string(rune('1'+i)),
			SessionIDs:   []string{sessionID},
			CharacterIDs: charIDs,
			SnapshotIDs:  []string{snapID},
			ActivityDetails: domain.ActivityInfo{
				ReferenceID:       e2eJavelin4RefHash,
				ActivityHash:      e2eJavelin4RefHash,
				InstanceID:        "9900002000" + string(rune('1'+i)),
				Location:          "Javelin-4",
				Activity:          "Control",
				Mode:              "Control",
				EstimatedGameMode: gm,
				Period:            period,
				IsPrivate:         false,
				HasIsPrivate:      true,
			},
			SnapshotLinks: links,
			Performance:   perfs,
			CreatedAt:     period,
		})
	}

	env.seedSession(api.Session{
		ID:           sessionID,
		Name:         new("Telemetry Session"),
		UserID:       ownerID,
		CharacterID:  ownerCharID,
		Status:       new(api.SessionComplete),
		StartedAt:    now.Add(-4 * time.Hour),
		CompletedAt:  new(now.Add(-2 * time.Hour)),
		AggregateIDs: aggIDs,
		Summary: &api.SessionSummary{
			TotalMatches: new(5),
			Wins:         new(5),
			WinRate:      new(100.0),
			Kills:        new(90),
			Deaths:       new(45),
			Assists:      new(30),
			KDRatio:      new(2.0),
			KDARatio:     new(2.33),
		},
	})

	// Session aggregates hydration + companion participants (owner excluded, verified teammate included)
	aggResp, err := env.client.GetSessionAggregatesWithResponse(env.ctx, sessionID)
	if err != nil || aggResp.StatusCode() != http.StatusOK || aggResp.JSON200 == nil {
		t.Fatalf("GetSessionAggregates failed: err=%v status=%d", err, aggResp.StatusCode())
	}
	if len(aggResp.JSON200.Aggregates) != 5 {
		t.Fatalf("expected 5 aggregates, got %d", len(aggResp.JSON200.Aggregates))
	}
	if _, ok := aggResp.JSON200.Snapshots[snapID]; !ok {
		t.Fatalf("expected snapshot %s hydrated in response", snapID)
	}
	if _, ownerPresent := aggResp.JSON200.Participants[ownerCharID]; ownerPresent {
		t.Fatalf("expected session owner to be excluded from companion participants")
	}
	mate, matePresent := aggResp.JSON200.Participants[teammateCharID]
	if !matePresent || mate.UserID != teammateID {
		t.Fatalf("expected verified teammate %s in participants, got %+v", teammateCharID, aggResp.JSON200.Participants)
	}

	missingSesAgg, err := env.client.GetSessionAggregatesWithResponse(env.ctx, "unknown_session")
	if err != nil || missingSesAgg.StatusCode() != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown session aggregates, got err=%v status=%d", err, missingSesAgg.StatusCode())
	}

	// Telemetry unfiltered
	telAll, err := env.client.GetCharacterTelemetryWithResponse(env.ctx, ownerID, ownerCharID, nil)
	if err != nil || telAll.StatusCode() != http.StatusOK || telAll.JSON200 == nil {
		t.Fatalf("GetCharacterTelemetry(all) failed: err=%v status=%d", err, telAll.StatusCode())
	}
	if len(telAll.JSON200.Matches) != 5 || telAll.JSON200.TotalCount != 5 || telAll.JSON200.Truncated {
		t.Fatalf("unexpected telemetry all result: count=%d total=%d truncated=%v", len(telAll.JSON200.Matches), telAll.JSON200.TotalCount, telAll.JSON200.Truncated)
	}
	if _, ok := telAll.JSON200.Snapshots[snapID]; !ok {
		t.Fatalf("expected snapshot summary in telemetry response")
	}

	// Telemetry filtered by competitive gameMode
	telComp, err := env.client.GetCharacterTelemetryWithResponse(env.ctx, ownerID, ownerCharID, &api.GetCharacterTelemetryParams{
		GameMode: new(api.GameMode(gamemode.Competitive)),
	})
	if err != nil || telComp.StatusCode() != http.StatusOK || telComp.JSON200 == nil {
		t.Fatalf("GetCharacterTelemetry(comp) failed: err=%v status=%d", err, telComp.StatusCode())
	}
	if len(telComp.JSON200.Matches) != 2 {
		t.Fatalf("expected 2 competitive matches, got %d", len(telComp.JSON200.Matches))
	}
	for _, m := range telComp.JSON200.Matches {
		if m.EstimatedGameMode == nil || string(*m.EstimatedGameMode) != gamemode.Competitive {
			t.Fatalf("expected estimatedGameMode=competitive, got %+v", m.EstimatedGameMode)
		}
	}

	// Telemetry pagination truncation + validation 400 + unknown user 404
	telLim, err := env.client.GetCharacterTelemetryWithResponse(env.ctx, ownerID, ownerCharID, &api.GetCharacterTelemetryParams{
		Limit: new(2),
	})
	if err != nil || telLim.StatusCode() != http.StatusOK || telLim.JSON200 == nil {
		t.Fatalf("GetCharacterTelemetry(limit=2) failed: err=%v status=%d", err, telLim.StatusCode())
	}
	if len(telLim.JSON200.Matches) != 2 || !telLim.JSON200.Truncated {
		t.Fatalf("expected 2 matches with truncated=true, got len=%d truncated=%v", len(telLim.JSON200.Matches), telLim.JSON200.Truncated)
	}

	telBadLim, err := env.client.GetCharacterTelemetryWithResponse(env.ctx, ownerID, ownerCharID, &api.GetCharacterTelemetryParams{
		Limit: new(5000),
	})
	if err != nil || telBadLim.StatusCode() != http.StatusBadRequest {
		t.Fatalf("expected 400 for limit=5000, got err=%v status=%d", err, telBadLim.StatusCode())
	}

	telMissingUser, err := env.client.GetCharacterTelemetryWithResponse(env.ctx, "unknown_user", ownerCharID, nil)
	if err != nil || telMissingUser.StatusCode() != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown telemetry user, got err=%v status=%d", err, telMissingUser.StatusCode())
	}
}

func TestE2E_SnapshotsMergeAndDelete(t *testing.T) {
	t.Parallel()
	env := newE2EEnv(t)

	now := time.Now().UTC()
	const (
		ownerID    = "user_snap_owner"
		otherID    = "user_snap_other"
		charID     = "2305843009900000301"
		targetID   = "snap_target"
		sourceID   = "snap_merge_source"
		disposable = "snap_disposable"
	)

	env.seedUser(e2eSeedUser{
		ID:                  ownerID,
		MemberID:            "90000301",
		PrimaryMembershipID: "4611686018499000301",
		DisplayName:         "SnapOwner",
		UniqueName:          "SnapOwner#3001",
		Characters:          []domain.Character{{ID: charID, Class: "Hunter", Light: 2020}},
	})

	env.seedSnapshot(domain.CharacterSnapshot{
		ID:          targetID,
		Name:        "Target Rose + Matador",
		UserID:      ownerID,
		CharacterID: charID,
		CreatedAt:   now.Add(-6 * time.Hour),
		UpdatedAt:   now.Add(-2 * time.Hour),
		Loadout: buildE2ELoadout(
			charID,
			"k1", "Rose", e2eRoseItemHash,
			"e1", "Matador 64", e2eMatadorItemHash,
			"p1", "Cataphract GL3", e2eCataphractItemHash,
			"s1", "Nightstalker", e2eNightstalkerHash,
			"x1", "St0mp-EE5", e2eStompeesItemHash,
		),
	})
	// Identical Kinetic, Energy, Subclass, and Exotic armor -> high-tier similar & mergeable.
	env.seedSnapshot(domain.CharacterSnapshot{
		ID:          sourceID,
		Name:        "Heavy Swap Variant",
		UserID:      ownerID,
		CharacterID: charID,
		CreatedAt:   now.Add(-5 * time.Hour),
		UpdatedAt:   now.Add(-2 * time.Hour),
		Loadout: buildE2ELoadout(
			charID,
			"k1", "Rose", e2eRoseItemHash,
			"e1", "Matador 64", e2eMatadorItemHash,
			"p9", "Apex Predator", 1851777734,
			"s1", "Nightstalker", e2eNightstalkerHash,
			"x1", "St0mp-EE5", e2eStompeesItemHash,
		),
	})
	// Distinct Kinetic, Energy, Subclass -> incompatible for merge.
	env.seedSnapshot(domain.CharacterSnapshot{
		ID:          disposable,
		Name:        "Disposable Loadout",
		UserID:      ownerID,
		CharacterID: charID,
		CreatedAt:   now.Add(-4 * time.Hour),
		UpdatedAt:   now.Add(-2 * time.Hour),
		Loadout: buildE2ELoadout(
			charID,
			"k2", "Ace of Spades", 347366834,
			"e2", "Beloved", 4190932264,
			"p2", "Hammerhead", 603242241,
			"s2", "Gunslinger", 2240888816,
			"x2", "Wormhusk Crown", 3562696927,
		),
	})

	seedSnapAgg := func(id, actID, snapID, mode string, offsetMin int) {
		period := now.Add(time.Duration(-offsetMin) * time.Minute)
		env.seedAggregate(domain.Aggregate{
			ID:           id,
			ActivityID:   actID,
			CharacterIDs: []string{charID},
			SnapshotIDs:  []string{snapID},
			ActivityDetails: domain.ActivityInfo{
				ReferenceID:       e2eJavelin4RefHash,
				ActivityHash:      e2eJavelin4RefHash,
				InstanceID:        actID,
				Location:          "Javelin-4",
				Activity:          "Control",
				Mode:              "Control",
				EstimatedGameMode: mode,
				Period:            period,
				IsPrivate:         false,
				HasIsPrivate:      true,
			},
			SnapshotLinks: map[string]domain.SnapshotLink{
				charID: {
					CharacterID:      charID,
					SnapshotID:       snapID,
					ConfidenceLevel:  domain.ConfidenceHigh,
					ConfidenceSource: domain.ConfidenceSourceSystem,
					CreatedAt:        period,
					UserID:           ownerID,
				},
			},
			Performance: map[string]domain.Performance{
				charID: buildE2EPerformance(20, 10, 6, 0),
			},
			CreatedAt: period,
		})
	}
	seedSnapAgg("agg_s1", "9900003001", targetID, gamemode.QuickPlay, 180)
	seedSnapAgg("agg_s2", "9900003002", targetID, gamemode.QuickPlay, 160)
	seedSnapAgg("agg_s3", "9900003003", targetID, gamemode.Competitive, 140)
	seedSnapAgg("agg_s4", "9900003004", sourceID, gamemode.QuickPlay, 120)
	seedSnapAgg("agg_s5_orphan", "9900003005", disposable, gamemode.QuickPlay, 100)

	// 1. List snapshots with stats & similarCounts
	listResp, err := env.client.GetSnapshotsWithResponse(env.ctx, &api.GetSnapshotsParams{
		UserID:       ownerID,
		CharacterID:  charID,
		IncludeStats: new(true),
		SortBy:       new(api.SortByMatchesPlayed),
		Count:        new(10),
		Page:         new(0),
	})
	if err != nil || listResp.StatusCode() != http.StatusOK || listResp.JSON200 == nil {
		t.Fatalf("GetSnapshots failed: err=%v status=%d", err, listResp.StatusCode())
	}
	if len(listResp.JSON200.Items) != 3 {
		t.Fatalf("expected 3 snapshots, got %d", len(listResp.JSON200.Items))
	}
	if listResp.JSON200.SimilarCounts == nil || (*listResp.JSON200.SimilarCounts)[targetID] < 1 {
		t.Fatalf("expected similarCounts[%s] >= 1, got %+v", targetID, listResp.JSON200.SimilarCounts)
	}

	// 2. Metadata update (non-owner 401 -> owner 200)
	unauthUpd, err := env.client.UpdateSnapshotWithResponse(env.ctx, targetID, &api.UpdateSnapshotParams{
		XUserID: otherID,
	}, api.UpdateSnapshotJSONRequestBody{Name: "Hacked"})
	if err != nil || unauthUpd.StatusCode() != http.StatusUnauthorized {
		t.Fatalf("expected 401 for non-owner snapshot update, got err=%v status=%d", err, unauthUpd.StatusCode())
	}

	updResp, err := env.client.UpdateSnapshotWithResponse(env.ctx, targetID, &api.UpdateSnapshotParams{
		XUserID: ownerID,
	}, api.UpdateSnapshotJSONRequestBody{
		Name:        "Updated Rose + Matador",
		Description: new("Verified via Go E2E"),
	})
	if err != nil || updResp.StatusCode() != http.StatusOK || updResp.JSON200 == nil {
		t.Fatalf("UpdateSnapshot failed: err=%v status=%d", err, updResp.StatusCode())
	}
	if updResp.JSON200.Name != "Updated Rose + Matador" {
		t.Fatalf("expected updated snapshot name, got %q", updResp.JSON200.Name)
	}

	// 3. Snapshot aggregates filtered by quickplay
	snapAggs, err := env.client.GetSnapshotAggregatesWithResponse(env.ctx, targetID, &api.GetSnapshotAggregatesParams{
		GameMode: new(api.GameMode(gamemode.QuickPlay)),
	})
	if err != nil || snapAggs.StatusCode() != http.StatusOK || snapAggs.JSON200 == nil {
		t.Fatalf("GetSnapshotAggregates failed: err=%v status=%d", err, snapAggs.StatusCode())
	}
	if len(*snapAggs.JSON200) != 2 {
		t.Fatalf("expected 2 quickplay aggregates on target before merge, got %d", len(*snapAggs.JSON200))
	}

	// 4. Similar snapshots (tier=high finds merge source)
	simResp, err := env.client.GetSimilarSnapshotsWithResponse(env.ctx, targetID, &api.GetSimilarSnapshotsParams{
		IncludeStats: new(true),
		Tier:         new(api.SimilarTierFilterHigh),
	})
	if err != nil || simResp.StatusCode() != http.StatusOK || simResp.JSON200 == nil {
		t.Fatalf("GetSimilarSnapshots failed: err=%v status=%d", err, simResp.StatusCode())
	}
	if len(simResp.JSON200.Items) != 1 || simResp.JSON200.Items[0].Snapshot.ID != sourceID {
		t.Fatalf("expected merge source %s in similar results, got %+v", sourceID, simResp.JSON200.Items)
	}

	// 5. Merge validation guards (self 400, incompatible 400, non-owner 401)
	selfMerge, _ := env.client.MergeSnapshotsWithResponse(env.ctx, targetID, &api.MergeSnapshotsParams{
		XUserID: ownerID,
	}, api.MergeSnapshotsJSONRequestBody{SourceSnapshotIDs: new([]string{targetID})})
	if selfMerge.StatusCode() != http.StatusBadRequest {
		t.Fatalf("expected 400 on self-merge, got %d", selfMerge.StatusCode())
	}

	incompatMerge, _ := env.client.MergeSnapshotsWithResponse(env.ctx, targetID, &api.MergeSnapshotsParams{
		XUserID: ownerID,
	}, api.MergeSnapshotsJSONRequestBody{SourceSnapshotIDs: new([]string{disposable})})
	if incompatMerge.StatusCode() != http.StatusBadRequest {
		t.Fatalf("expected 400 on incompatible merge, got %d", incompatMerge.StatusCode())
	}

	unauthMerge, _ := env.client.MergeSnapshotsWithResponse(env.ctx, targetID, &api.MergeSnapshotsParams{
		XUserID: otherID,
	}, api.MergeSnapshotsJSONRequestBody{SourceSnapshotIDs: new([]string{sourceID})})
	if unauthMerge.StatusCode() != http.StatusUnauthorized {
		t.Fatalf("expected 401 on non-owner merge, got %d", unauthMerge.StatusCode())
	}

	// 6. Execute compatible merge -> verify aggregate rebinding + telemetry auto-forwarding
	mergeResp, err := env.client.MergeSnapshotsWithResponse(env.ctx, targetID, &api.MergeSnapshotsParams{
		XUserID: ownerID,
	}, api.MergeSnapshotsJSONRequestBody{SourceSnapshotIDs: new([]string{sourceID})})
	if err != nil || mergeResp.StatusCode() != http.StatusOK || mergeResp.JSON200 == nil || !*mergeResp.JSON200 {
		t.Fatalf("MergeSnapshots failed: err=%v status=%d body=%s", err, mergeResp.StatusCode(), string(mergeResp.Body))
	}

	mergedAggs, err := env.client.GetSnapshotAggregatesWithResponse(env.ctx, targetID, nil)
	if err != nil || mergedAggs.StatusCode() != http.StatusOK || mergedAggs.JSON200 == nil || len(*mergedAggs.JSON200) != 4 {
		t.Fatalf("expected 4 aggregates on merged target, got err=%v status=%d", err, mergedAggs.StatusCode())
	}

	// Querying telemetry with archived source snapshot ID auto-forwards to surviving target.
	fwdTel, err := env.client.GetCharacterTelemetryWithResponse(env.ctx, ownerID, charID, &api.GetCharacterTelemetryParams{
		SnapshotID: new(sourceID),
	})
	if err != nil || fwdTel.StatusCode() != http.StatusOK || fwdTel.JSON200 == nil || len(fwdTel.JSON200.Matches) != 4 {
		t.Fatalf("expected telemetry auto-forward to return 4 matches, got err=%v status=%d", err, fwdTel.StatusCode())
	}

	// 7. Delete disposable snapshot (non-owner 401 -> owner 204 -> repeat 404 -> similar 404 -> orphan aggregate deleted)
	unauthDel, _ := env.client.DeleteSnapshotWithResponse(env.ctx, disposable, &api.DeleteSnapshotParams{XUserID: otherID})
	if unauthDel.StatusCode() != http.StatusUnauthorized {
		t.Fatalf("expected 401 on non-owner delete, got %d", unauthDel.StatusCode())
	}

	delResp, err := env.client.DeleteSnapshotWithResponse(env.ctx, disposable, &api.DeleteSnapshotParams{XUserID: ownerID})
	if err != nil || delResp.StatusCode() != http.StatusNoContent {
		t.Fatalf("expected 204 on owner snapshot delete, got err=%v status=%d", err, delResp.StatusCode())
	}

	delAgain, _ := env.client.DeleteSnapshotWithResponse(env.ctx, disposable, &api.DeleteSnapshotParams{XUserID: ownerID})
	if delAgain.StatusCode() != http.StatusNotFound {
		t.Fatalf("expected 404 on repeat snapshot delete, got %d", delAgain.StatusCode())
	}

	simDeleted, _ := env.client.GetSimilarSnapshotsWithResponse(env.ctx, disposable, nil)
	if simDeleted.StatusCode() != http.StatusNotFound {
		t.Fatalf("expected 404 on similar lookup for deleted snapshot, got %d", simDeleted.StatusCode())
	}

	// Confirm orphaned aggregate was cleaned up in Firestore
	if _, err := env.db.Collection("aggregates").Doc("agg_s5_orphan").Get(env.ctx); err == nil {
		t.Fatalf("expected orphaned aggregate agg_s5_orphan to be deleted with snapshot")
	}

	// Confirm only target remains active
	finalList, err := env.client.GetSnapshotsWithResponse(env.ctx, &api.GetSnapshotsParams{
		UserID:      ownerID,
		CharacterID: charID,
	})
	if err != nil || finalList.StatusCode() != http.StatusOK || len(finalList.JSON200.Items) != 1 || finalList.JSON200.Items[0].ID != targetID {
		t.Fatalf("expected only target snapshot active, got %+v", finalList.JSON200)
	}
}

func TestE2E_MetricsAndLeaderboards(t *testing.T) {
	t.Parallel()
	env := newE2EEnv(t)

	now := time.Now().UTC()
	const (
		userID = "user_metrics"
		charID = "2305843009900000401"
		snapID = "snap_metrics_top"
	)

	env.seedUser(e2eSeedUser{
		ID:                  userID,
		MemberID:            "90000401",
		PrimaryMembershipID: "4611686018499000401",
		DisplayName:         "MetricsLegend",
		UniqueName:          "MetricsLegend#4001",
		Characters:          []domain.Character{{ID: charID, Class: "Hunter", Light: 2020}},
	})
	env.seedSnapshot(domain.CharacterSnapshot{
		ID:          snapID,
		Name:        "Top Performer",
		UserID:      userID,
		CharacterID: charID,
		CreatedAt:   now.Add(-6 * time.Hour),
		UpdatedAt:   now.Add(-2 * time.Hour),
		Loadout: buildE2ELoadout(
			charID,
			"k1", "Rose", e2eRoseItemHash,
			"e1", "Matador 64", e2eMatadorItemHash,
			"p1", "Cataphract GL3", e2eCataphractItemHash,
			"s1", "Nightstalker", e2eNightstalkerHash,
			"x1", "St0mp-EE5", e2eStompeesItemHash,
		),
	})

	modes := []string{gamemode.QuickPlay, gamemode.QuickPlay, gamemode.QuickPlay, gamemode.Competitive, gamemode.Competitive}
	for i, gm := range modes {
		period := now.Add(time.Duration(-120+i*15) * time.Minute)
		actID := "990000400" + string(rune('1'+i))
		env.seedAggregate(domain.Aggregate{
			ID:           "agg_m_" + string(rune('1'+i)),
			ActivityID:   actID,
			CharacterIDs: []string{charID},
			SnapshotIDs:  []string{snapID},
			ActivityDetails: domain.ActivityInfo{
				ReferenceID:       e2eJavelin4RefHash,
				ActivityHash:      e2eJavelin4RefHash,
				InstanceID:        actID,
				Location:          "Javelin-4",
				Activity:          "Control",
				Mode:              "Control",
				EstimatedGameMode: gm,
				Period:            period,
				IsPrivate:         false,
				HasIsPrivate:      true,
			},
			SnapshotLinks: map[string]domain.SnapshotLink{
				charID: {
					CharacterID:      charID,
					SnapshotID:       snapID,
					ConfidenceLevel:  domain.ConfidenceHigh,
					ConfidenceSource: domain.ConfidenceSourceSystem,
					CreatedAt:        period,
					UserID:           userID,
				},
			},
			Performance: map[string]domain.Performance{
				charID: buildE2EPerformance(22, 10, 6, 0),
			},
			CreatedAt: period,
		})
	}

	bestAll, err := env.client.GetBestPerformingLoadoutsWithResponse(env.ctx, &api.GetBestPerformingLoadoutsParams{
		UserID:       userID,
		CharacterID:  charID,
		Count:        new(5),
		MinimumGames: new(5),
	})
	if err != nil || bestAll.StatusCode() != http.StatusOK || bestAll.JSON200 == nil {
		t.Fatalf("GetBestPerformingLoadouts(all) failed: err=%v status=%d", err, bestAll.StatusCode())
	}
	if len(bestAll.JSON200.Items) != 1 || bestAll.JSON200.Items[0].ID != snapID || bestAll.JSON200.Count[snapID] != 5 {
		t.Fatalf("unexpected best-performing loadouts: %+v", bestAll.JSON200)
	}

	bestQP, err := env.client.GetBestPerformingLoadoutsWithResponse(env.ctx, &api.GetBestPerformingLoadoutsParams{
		UserID:       userID,
		CharacterID:  charID,
		GameMode:     new(api.GameMode(gamemode.QuickPlay)),
		MinimumGames: new(3),
	})
	if err != nil || bestQP.StatusCode() != http.StatusOK || bestQP.JSON200 == nil || len(bestQP.JSON200.Items) != 1 || bestQP.JSON200.Count[snapID] != 3 {
		t.Fatalf("unexpected quickplay best-performing loadouts: err=%v status=%d body=%s", err, bestQP.StatusCode(), string(bestQP.Body))
	}

	bestCutoff, err := env.client.GetBestPerformingLoadoutsWithResponse(env.ctx, &api.GetBestPerformingLoadoutsParams{
		UserID:       userID,
		CharacterID:  charID,
		MinimumGames: new(50),
	})
	if err != nil || bestCutoff.StatusCode() != http.StatusOK || len(bestCutoff.JSON200.Items) != 0 {
		t.Fatalf("expected empty items above minimumGames cutoff, got %+v", bestCutoff.JSON200)
	}

	featured, err := env.client.GetFeaturedLoadoutsWithResponse(env.ctx, &api.GetFeaturedLoadoutsParams{
		Count: new(5),
	})
	if err != nil || featured.StatusCode() != http.StatusOK || featured.JSON200 == nil || len(featured.JSON200.Items) != 1 {
		t.Fatalf("expected 1 featured loadout in isolated DB, got err=%v status=%d body=%s", err, featured.StatusCode(), string(featured.Body))
	}
	if featured.JSON200.Items[0].Snapshot.ID != snapID || featured.JSON200.Items[0].User == nil || featured.JSON200.Items[0].User.ID != userID {
		t.Fatalf("unexpected featured loadout: %+v", featured.JSON200.Items[0])
	}
}

func TestE2E_InternalAndAdminEndpoints(t *testing.T) {
	t.Parallel()
	env := newE2EEnv(t)

	now := time.Now().UTC()
	const (
		userID    = "user_internal"
		charID    = "2305843009900000501"
		sessionID = "ses_internal_done"
	)

	env.seedSession(api.Session{
		ID:          sessionID,
		UserID:      userID,
		CharacterID: charID,
		Status:      new(api.SessionComplete),
		StartedAt:   now.Add(-4 * time.Hour),
		CompletedAt: new(now.Add(-2 * time.Hour)),
	})

	// 1. Missing/invalid X-Internal-API-Key guards -> 401
	tickNoKey, _ := env.client.RunSessionTickWithResponse(env.ctx, nil, api.RunSessionTickJSONRequestBody{
		DryRun:   new(true),
		SkipSave: new(true),
	})
	if tickNoKey.StatusCode() != http.StatusUnauthorized {
		t.Fatalf("expected 401 for tick without key, got %d", tickNoKey.StatusCode())
	}

	finBadKey, _ := env.client.FinalizeSessionsCompWithResponse(env.ctx, nil, api.FinalizeSessionsCompJSONRequestBody{
		SessionIDs: []string{sessionID},
	}, withInternalKey("wrong-key"))
	if finBadKey.StatusCode() != http.StatusUnauthorized {
		t.Fatalf("expected 401 for finalize-comp with wrong key, got %d", finBadKey.StatusCode())
	}

	backfillNoKey, _ := env.client.BackfillSessionSummariesWithResponse(env.ctx, &api.BackfillSessionSummariesParams{
		DryRun: new(true),
	})
	if backfillNoKey.StatusCode() != http.StatusUnauthorized {
		t.Fatalf("expected 401 for backfill without key, got %d", backfillNoKey.StatusCode())
	}

	// 2. Authorized calls succeed
	finOK, err := env.client.FinalizeSessionsCompWithResponse(env.ctx, nil, api.FinalizeSessionsCompJSONRequestBody{
		SessionIDs: []string{sessionID},
	}, withInternalKey(e2eInternalAPIKey))
	if err != nil || finOK.StatusCode() != http.StatusNoContent {
		t.Fatalf("expected 204 for finalize-comp, got err=%v status=%d", err, finOK.StatusCode())
	}

	backfillOK, err := env.client.BackfillSessionSummariesWithResponse(env.ctx, &api.BackfillSessionSummariesParams{
		DryRun: new(true),
	}, withInternalKey(e2eInternalAPIKey))
	if err != nil || backfillOK.StatusCode() != http.StatusOK || backfillOK.JSON200 == nil || !backfillOK.JSON200.DryRun {
		t.Fatalf("expected 200 dryRun=true on backfill, got err=%v status=%d body=%s", err, backfillOK.StatusCode(), string(backfillOK.Body))
	}

	tickOK, err := env.client.RunSessionTickWithResponse(env.ctx, nil, api.RunSessionTickJSONRequestBody{
		DryRun:   new(true),
		SkipSave: new(true),
	}, withInternalKey(e2eInternalAPIKey))
	if err != nil || tickOK.StatusCode() != http.StatusOK || tickOK.JSON200 == nil {
		t.Fatalf("expected 200 on dry-run tick, got err=%v status=%d body=%s", err, tickOK.StatusCode(), string(tickOK.Body))
	}
	if !tickOK.JSON200.DryRun || tickOK.JSON200.ErrorsTotal != 0 {
		t.Fatalf("unexpected dry-run tick result: %+v", tickOK.JSON200)
	}
}
