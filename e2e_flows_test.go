package main

import (
	"net/http"
	"oneTrick/api"
	"oneTrick/core/domain"
	"oneTrick/core/gamemode"
	"oneTrick/core/inventory"
	"strconv"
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
	env.bungie.setSearchResults([]map[string]any{
		{
			"bungieGlobalDisplayName":     "E2EBungieOnly",
			"bungieGlobalDisplayNameCode": 7777,
			"bungieNetMembershipId":       "90000099",
			"destinyMemberships": []map[string]any{
				{"membershipId": "4611686018499000099", "membershipType": 3, "displayName": "E2EBungieOnly"},
			},
		},
	})

	t.Run("ping and openapi schema", func(t *testing.T) {
		rawPing, err := env.client.GetPingWithResponse(env.ctx)
		pingResp := requireStatus(t, "GetPing", http.StatusOK, rawPing, err)
		pingBody := requirePayload(t, "GetPing", pingResp.Body, pingResp.JSON200)
		if pingBody.Ping != "pong" {
			t.Fatalf("expected pong, got %q", pingBody.Ping)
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
			rawResp, err := env.client.GetUserWithResponse(env.ctx, lookupID)
			resp := requireStatus(t, "GetUser("+lookupID+")", http.StatusOK, rawResp, err)
			user := requirePayload(t, "GetUser("+lookupID+")", resp.Body, resp.JSON200)
			if user.Id != "user_primary" || user.DisplayName != "E2EGuardian" {
				t.Fatalf("GetUser(%s): unexpected user %+v", lookupID, user)
			}
			if len(user.Characters) != 2 {
				t.Fatalf("GetUser(%s): expected 2 characters, got %d", lookupID, len(user.Characters))
			}
		}

		missingResp, err := env.client.GetUserWithResponse(env.ctx, "does_not_exist")
		requireStatus(t, "GetUser(missing)", http.StatusNotFound, missingResp, err)
	})

	t.Run("search merges recorded Firestore users and Bungie results and rejects blank prefix", func(t *testing.T) {
		rawResp, err := env.client.SearchWithResponse(env.ctx, api.SearchJSONRequestBody{
			Prefix: "E2EGuardian",
			Page:   0,
		})
		resp := requireStatus(t, "Search", http.StatusOK, rawResp, err)
		body := requirePayload(t, "Search", resp.Body, resp.JSON200)
		var foundRecorded, foundBungie bool
		for _, item := range body.Results {
			if item.UserID != nil && *item.UserID == "user_primary" && item.IsRecorded {
				foundRecorded = true
			}
			if item.DisplayName == "E2EBungieOnly" && !item.IsRecorded {
				foundBungie = true
			}
		}
		if !foundRecorded || !foundBungie {
			t.Fatalf("expected both recorded and Bungie search matches, got %+v", body.Results)
		}

		badResp, err := env.client.SearchWithResponse(env.ctx, api.SearchJSONRequestBody{
			Prefix: "   ",
			Page:   0,
		})
		requireStatus(t, "Search(blank)", http.StatusBadRequest, badResp, err)
	})
}

func TestE2E_SessionLifecycleAndFireteam(t *testing.T) {
	t.Parallel()
	env := newE2EEnv(t)

	const (
		userID      = "user_session_owner"
		otherUserID = "user_other"
		charID      = "2305843009900000101"
		altCharID   = "2305843009900000102"
		otherMemID  = "4611686018499000102"
	)
	primaryMemID := env.bungie.destinyMemberID

	env.seedUser(e2eSeedUser{
		ID:                  userID,
		MemberID:            env.bungie.bungieMemberID,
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
	rawStart, err := env.client.StartSessionWithResponse(env.ctx, &api.StartSessionParams{
		XUserID:       userID,
		XMembershipID: primaryMemID,
	}, api.StartSessionJSONRequestBody{
		UserID:      userID,
		CharacterID: charID,
		TrackComp:   new(false),
	})
	startResp := requireStatus(t, "StartSession", http.StatusCreated, rawStart, err)
	created := requirePayload(t, "StartSession", startResp.Body, startResp.JSON201)
	sessionID := created.ID
	if sessionID == "" || created.Status == nil || *created.Status != api.SessionPending {
		t.Fatalf("unexpected created session: %+v", created)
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
	requireStatus(t, "StartSession(duplicate)", http.StatusBadRequest, dupResp, err)

	// 3. Get & List filters (both /sessions and /users/{userId}/sessions)
	rawGet, err := env.client.GetSessionWithResponse(env.ctx, sessionID)
	getResp := requireStatus(t, "GetSession", http.StatusOK, rawGet, err)
	gotSes := requirePayload(t, "GetSession", getResp.Body, getResp.JSON200)
	if gotSes.ID != sessionID {
		t.Fatalf("expected session ID %s, got %s", sessionID, gotSes.ID)
	}

	rawList, err := env.client.GetSessionsWithResponse(env.ctx, &api.GetSessionsParams{
		UserID:      new(userID),
		CharacterID: new(charID),
		Status:      new(api.GetSessionsParamsStatusSessionRequestPending),
		Count:       10,
		Page:        0,
	})
	listResp := requireStatus(t, "GetSessions", http.StatusOK, rawList, err)
	listBody := requirePayload(t, "GetSessions", listResp.Body, listResp.JSON200)
	if len(*listBody) != 1 || (*listBody)[0].ID != sessionID {
		t.Fatalf("expected 1 matching pending session, got %+v", *listBody)
	}

	rawUserList, err := env.client.GetUserSessionsWithResponse(env.ctx, userID, &api.GetUserSessionsParams{
		CharacterID: charID,
		Status:      new(api.GetUserSessionsParamsStatusSessionRequestPending),
		Count:       10,
		Page:        0,
	})
	userListResp := requireStatus(t, "GetUserSessions", http.StatusOK, rawUserList, err)
	userListBody := requirePayload(t, "GetUserSessions", userListResp.Body, userListResp.JSON200)
	if len(*userListBody) != 1 || (*userListBody)[0].ID != sessionID {
		t.Fatalf("expected 1 user session, got %+v", *userListBody)
	}

	// 4. Rename session via PUT
	rawUpdate, err := env.client.UpdateSessionWithResponse(env.ctx, sessionID, &api.UpdateSessionParams{
		XUserID:       userID,
		XMembershipID: primaryMemID,
	}, api.UpdateSessionJSONRequestBody{
		Name:        "Renamed Control Run",
		Description: new("Updated description"),
	})
	updateResp := requireStatus(t, "UpdateSession", http.StatusOK, rawUpdate, err)
	updatedSes := requirePayload(t, "UpdateSession", updateResp.Body, updateResp.JSON200)
	if updatedSes.Name == nil || *updatedSes.Name != "Renamed Control Run" {
		t.Fatalf("expected renamed session, got %+v", updatedSes.Name)
	}

	// 5. Complete session
	rawComplete, err := env.client.CompleteSessionWithResponse(env.ctx, sessionID, &api.CompleteSessionParams{
		XUserID:       userID,
		XMembershipID: primaryMemID,
	}, api.CompleteSessionJSONRequestBody{
		CharacterID: charID,
		Name:        new("Completed Control Run"),
		CompletedAt: new(time.Now().UTC().Format(time.RFC3339)),
	})
	completeResp := requireStatus(t, "CompleteSession", http.StatusOK, rawComplete, err)
	completedSes := requirePayload(t, "CompleteSession", completeResp.Body, completeResp.JSON200)
	if completedSes.Status == nil || *completedSes.Status != api.SessionComplete || completedSes.CompletedAt == nil {
		t.Fatalf("expected complete status and completedAt, got %+v", completedSes)
	}
	// Wait for the detached complete-session-finalize-bg goroutine to persist the final
	// check-in snapshot before deleting the session or opening another transaction.
	finalizeDeadline := time.Now().Add(2 * time.Second)
	for {
		session, err := env.sessions.GetWithMeta(env.ctx, sessionID)
		if err == nil && session.LastSnapshotID != "" {
			break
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
	requireStatus(t, "DeleteSession(non-owner)", http.StatusUnauthorized, unauthDel, err)

	delResp, err := env.client.DeleteSessionWithResponse(env.ctx, sessionID, &api.DeleteSessionParams{
		XUserID: userID,
	})
	requireStatus(t, "DeleteSession(owner)", http.StatusNoContent, delResp, err)

	afterDel, err := env.client.GetSessionWithResponse(env.ctx, sessionID)
	requireStatus(t, "GetSession(after delete)", http.StatusNotFound, afterDel, err)

	// 7. POST /users/{userId}/sessions validation + happy path
	mismatchResp, err := env.client.StartUserSessionWithResponse(env.ctx, userID, &api.StartUserSessionParams{
		XUserID:       userID,
		XMembershipID: primaryMemID,
	}, api.StartUserSessionJSONRequestBody{
		UserID:      otherUserID,
		CharacterID: altCharID,
		TrackComp:   new(false),
	})
	requireStatus(t, "StartUserSession(mismatched userId)", http.StatusBadRequest, mismatchResp, err)

	rawUserRoute, err := env.client.StartUserSessionWithResponse(env.ctx, userID, &api.StartUserSessionParams{
		XUserID:       userID,
		XMembershipID: primaryMemID,
	}, api.StartUserSessionJSONRequestBody{
		UserID:      userID,
		CharacterID: altCharID,
		TrackComp:   new(false),
	})
	userRouteResp := requireStatus(t, "StartUserSession", http.StatusCreated, rawUserRoute, err)
	userRouteSes := requirePayload(t, "StartUserSession", userRouteResp.Body, userRouteResp.JSON201)

	delAlt, err := env.client.DeleteSessionWithResponse(env.ctx, userRouteSes.ID, &api.DeleteSessionParams{XUserID: userID})
	requireStatus(t, "DeleteSession(alt)", http.StatusNoContent, delAlt, err)

	// 8. POST /fireteam/sessions idempotency (started -> skipped_active)
	ftReq := api.StartFireteamSessionsJSONRequestBody{
		TrackComp: new(false),
		Members: []api.FireteamSessionMemberTarget{
			{UserID: userID, CharacterID: new(altCharID)},
		},
	}
	rawFT1, err := env.client.StartFireteamSessionsWithResponse(
		env.ctx,
		&api.StartFireteamSessionsParams{XUserID: userID, XMembershipID: primaryMemID},
		ftReq,
		withBearer("e2e-bearer"),
	)
	ft1 := requireStatus(t, "StartFireteamSessions #1", http.StatusOK, rawFT1, err)
	ft1Body := requirePayload(t, "StartFireteamSessions #1", ft1.Body, ft1.JSON200)
	if len(ft1Body.Results) != 1 || ft1Body.Results[0].Outcome != api.FireteamSessionOutcomeStarted {
		t.Fatalf("expected started outcome, got %+v", ft1Body.Results)
	}

	rawFT2, err := env.client.StartFireteamSessionsWithResponse(
		env.ctx,
		&api.StartFireteamSessionsParams{XUserID: userID, XMembershipID: primaryMemID},
		ftReq,
		withBearer("e2e-bearer"),
	)
	ft2 := requireStatus(t, "StartFireteamSessions #2", http.StatusOK, rawFT2, err)
	ft2Body := requirePayload(t, "StartFireteamSessions #2", ft2.Body, ft2.JSON200)
	if len(ft2Body.Results) != 1 || ft2Body.Results[0].Outcome != api.FireteamSessionOutcomeSkippedActive {
		t.Fatalf("expected skipped_active on repeat call, got %+v", ft2Body.Results)
	}
}

func TestE2E_SessionDetailAndTelemetry(t *testing.T) {
	t.Parallel()
	env := newE2EEnv(t)

	now := time.Now().UTC()
	const (
		ownerID        = "user_telemetry"
		teammateID     = "user_teammate"
		ownerCharID    = "2305843009900000201"
		teammateCharID = "2305843009900000202"
		snapID         = "snap_telemetry_main"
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

	telLoadout := buildE2ELoadout(
		ownerCharID,
		"inst1", "Rose", e2eRoseItemHash,
		"inst2", "Matador 64", e2eMatadorItemHash,
		"inst3", "Cataphract GL3", e2eCataphractItemHash,
		"inst4", "Nightstalker", e2eNightstalkerHash,
		"inst5", "St0mp-EE5", e2eStompeesItemHash,
	)
	roseItem := telLoadout[inventory.KineticKey]
	roseItem.Details.HasSockets = true
	roseItem.Details.Sockets = []domain.Socket{
		{PlugHash: 11, Name: "Smallbore", ItemTypeDisplayName: "Barrel", IsEnabled: new(true), IsVisible: new(true)},
		{PlugHash: e2eSlideshotPerkHash, Name: "Slideshot", Icon: "/icons/slideshot.png", ItemTypeDisplayName: "Trait", IsEnabled: new(true), IsVisible: new(true)},
		{PlugHash: 4071163871, Name: "Opening Shot", Icon: "/icons/opening-shot.png", ItemTypeDisplayName: "Enhanced Trait", IsEnabled: new(true), IsVisible: new(true)},
	}
	telLoadout[inventory.KineticKey] = roseItem

	env.seedSnapshot(domain.CharacterSnapshot{
		ID:          snapID,
		Name:        "Rose + Matador",
		UserID:      ownerID,
		CharacterID: ownerCharID,
		CreatedAt:   now.Add(-6 * time.Hour),
		UpdatedAt:   now.Add(-2 * time.Hour),
		Loadout:     telLoadout,
	})

	sessionID := env.seedSession(domain.Session{
		Name:        "Telemetry Session",
		UserID:      ownerID,
		CharacterID: ownerCharID,
		Status:      domain.SessionStatusComplete,
		StartedAt:   now.Add(-4 * time.Hour),
		CompletedAt: new(now.Add(-2 * time.Hour)),
		Summary: &domain.SessionSummary{
			TotalMatches: 5,
			Wins:         5,
			WinRate:      100,
			Kills:        90,
			Deaths:       45,
			Assists:      30,
			KDRatio:      2,
			KDARatio:     2.33,
		},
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

	if err := env.sessions.AddAggregateIDs(env.ctx, sessionID, aggIDs); err != nil {
		t.Fatalf("seed session aggregate IDs: %v", err)
	}

	// Session detail includes verified teammates and the owner's loadout.
	rawDetail, err := env.client.GetSessionDetailWithResponse(env.ctx, sessionID)
	detailResp := requireStatus(t, "GetSessionDetail", http.StatusOK, rawDetail, err)
	detail := requirePayload(t, "GetSessionDetail", detailResp.Body, detailResp.JSON200)
	if len(detail.Matches) != 5 {
		t.Fatalf("expected 5 matches, got %d", len(detail.Matches))
	}
	if _, ok := detail.Loadouts[snapID]; !ok {
		t.Fatalf("expected loadout %s in response", snapID)
	}
	if _, ownerPresent := detail.Participants[ownerCharID]; ownerPresent {
		t.Fatalf("expected session owner to be excluded from companion participants")
	}
	mate, matePresent := detail.Participants[teammateCharID]
	if !matePresent || mate.UserID != teammateID {
		t.Fatalf("expected verified teammate %s in participants, got %+v", teammateCharID, detail.Participants)
	}

	missingDetail, err := env.client.GetSessionDetailWithResponse(env.ctx, "unknown_session")
	requireStatus(t, "GetSessionDetail(unknown)", http.StatusNotFound, missingDetail, err)

	// Telemetry unfiltered
	rawTelAll, err := env.client.GetCharacterTelemetryWithResponse(env.ctx, ownerID, ownerCharID, nil)
	telAll := requireStatus(t, "GetCharacterTelemetry(all)", http.StatusOK, rawTelAll, err)
	telAllBody := requirePayload(t, "GetCharacterTelemetry(all)", telAll.Body, telAll.JSON200)
	if len(telAllBody.Matches) != 5 || telAllBody.TotalCount != 5 || telAllBody.Truncated {
		t.Fatalf("unexpected telemetry all result: count=%d total=%d truncated=%v", len(telAllBody.Matches), telAllBody.TotalCount, telAllBody.Truncated)
	}
	snapSummary, ok := telAllBody.Snapshots[snapID]
	if !ok {
		t.Fatalf("expected snapshot summary in telemetry response")
	}
	if snapSummary.Kinetic == nil || snapSummary.Kinetic.Name != "Rose" ||
		snapSummary.Kinetic.InstanceID == nil || *snapSummary.Kinetic.InstanceID != "inst1" ||
		snapSummary.Kinetic.TraitPerks == nil || len(*snapSummary.Kinetic.TraitPerks) != 2 ||
		(*snapSummary.Kinetic.TraitPerks)[0].Name != "Slideshot" || (*snapSummary.Kinetic.TraitPerks)[1].Name != "Opening Shot" ||
		snapSummary.Energy == nil || snapSummary.Energy.Name != "Matador 64" ||
		snapSummary.Power == nil || snapSummary.Power.Name != "Cataphract GL3" ||
		snapSummary.ExoticArmor == nil || snapSummary.ExoticArmor.Name != "St0mp-EE5" ||
		snapSummary.Subclass == nil || snapSummary.Subclass.Name != "Nightstalker" {
		t.Fatalf("expected enriched snapshot gear slots with instanceId and traitPerks, got %+v", snapSummary)
	}
	roseKey := strconv.FormatInt(e2eRoseItemHash, 10)
	if roseWeapon, ok := telAllBody.Weapons[roseKey]; !ok || roseWeapon.Name != "Rose" ||
		roseWeapon.ItemTypeDisplayName == nil || *roseWeapon.ItemTypeDisplayName != "Hand Cannon" ||
		roseWeapon.InstanceID != nil || roseWeapon.TraitPerks != nil {
		t.Fatalf("expected definition-only Rose in top-level weapons dictionary, got %+v", telAllBody.Weapons)
	}
	for _, m := range telAllBody.Matches {
		if m.WeaponKills == nil || (*m.WeaponKills)[roseKey] <= 0 {
			t.Fatalf("expected positive Rose weaponKills on match %s, got %+v", m.ActivityID, m.WeaponKills)
		}
		if m.WeaponPrecisionKills == nil || (*m.WeaponPrecisionKills)[roseKey] <= 0 {
			t.Fatalf("expected positive Rose weaponPrecisionKills on match %s, got %+v", m.ActivityID, m.WeaponPrecisionKills)
		}
	}

	// Telemetry filtered by competitive gameMode
	rawTelComp, err := env.client.GetCharacterTelemetryWithResponse(env.ctx, ownerID, ownerCharID, &api.GetCharacterTelemetryParams{
		GameMode: new(api.GameMode(gamemode.Competitive)),
	})
	telComp := requireStatus(t, "GetCharacterTelemetry(comp)", http.StatusOK, rawTelComp, err)
	telCompBody := requirePayload(t, "GetCharacterTelemetry(comp)", telComp.Body, telComp.JSON200)
	if len(telCompBody.Matches) != 2 {
		t.Fatalf("expected 2 competitive matches, got %d", len(telCompBody.Matches))
	}
	for _, m := range telCompBody.Matches {
		if m.EstimatedGameMode == nil || string(*m.EstimatedGameMode) != gamemode.Competitive {
			t.Fatalf("expected estimatedGameMode=competitive, got %+v", m.EstimatedGameMode)
		}
	}

	// Telemetry pagination truncation + validation 400 + unknown user 404
	rawTelLim, err := env.client.GetCharacterTelemetryWithResponse(env.ctx, ownerID, ownerCharID, &api.GetCharacterTelemetryParams{
		Limit: new(2),
	})
	telLim := requireStatus(t, "GetCharacterTelemetry(limit=2)", http.StatusOK, rawTelLim, err)
	telLimBody := requirePayload(t, "GetCharacterTelemetry(limit=2)", telLim.Body, telLim.JSON200)
	if len(telLimBody.Matches) != 2 || !telLimBody.Truncated {
		t.Fatalf("expected 2 matches with truncated=true, got len=%d truncated=%v", len(telLimBody.Matches), telLimBody.Truncated)
	}

	telBadLim, err := env.client.GetCharacterTelemetryWithResponse(env.ctx, ownerID, ownerCharID, &api.GetCharacterTelemetryParams{
		Limit: new(5000),
	})
	requireStatus(t, "GetCharacterTelemetry(limit=5000)", http.StatusBadRequest, telBadLim, err)

	telMissingUser, err := env.client.GetCharacterTelemetryWithResponse(env.ctx, "unknown_user", ownerCharID, nil)
	requireStatus(t, "GetCharacterTelemetry(unknown user)", http.StatusNotFound, telMissingUser, err)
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
	rawList, err := env.client.GetSnapshotsWithResponse(env.ctx, &api.GetSnapshotsParams{
		UserID:       ownerID,
		CharacterID:  charID,
		IncludeStats: new(true),
		SortBy:       new(api.SortByMatchesPlayed),
		Count:        new(10),
		Page:         new(0),
	})
	listResp := requireStatus(t, "GetSnapshots", http.StatusOK, rawList, err)
	listBody := requirePayload(t, "GetSnapshots", listResp.Body, listResp.JSON200)
	if len(listBody.Items) != 3 {
		t.Fatalf("expected 3 snapshots, got %d", len(listBody.Items))
	}
	if listBody.SimilarCounts == nil || (*listBody.SimilarCounts)[targetID] < 1 {
		t.Fatalf("expected similarCounts[%s] >= 1, got %+v", targetID, listBody.SimilarCounts)
	}

	// 2. Metadata update (non-owner 401 -> owner 200)
	unauthUpd, err := env.client.UpdateSnapshotWithResponse(env.ctx, targetID, &api.UpdateSnapshotParams{
		XUserID: otherID,
	}, api.UpdateSnapshotJSONRequestBody{Name: "Hacked"})
	requireStatus(t, "UpdateSnapshot(non-owner)", http.StatusUnauthorized, unauthUpd, err)

	rawUpd, err := env.client.UpdateSnapshotWithResponse(env.ctx, targetID, &api.UpdateSnapshotParams{
		XUserID: ownerID,
	}, api.UpdateSnapshotJSONRequestBody{
		Name:        "Updated Rose + Matador",
		Description: new("Verified via Go E2E"),
	})
	updResp := requireStatus(t, "UpdateSnapshot(owner)", http.StatusOK, rawUpd, err)
	updBody := requirePayload(t, "UpdateSnapshot(owner)", updResp.Body, updResp.JSON200)
	if updBody.Name != "Updated Rose + Matador" {
		t.Fatalf("expected updated snapshot name, got %q", updBody.Name)
	}

	// 3. Snapshot telemetry filtered by quickplay
	rawSnapTelemetry, err := env.client.GetCharacterTelemetryWithResponse(env.ctx, ownerID, charID, &api.GetCharacterTelemetryParams{
		GameMode:   new(api.GameMode(gamemode.QuickPlay)),
		SnapshotID: new(targetID),
	})
	snapTelemetry := requireStatus(t, "GetCharacterTelemetry(quickplay snapshot)", http.StatusOK, rawSnapTelemetry, err)
	snapTelemetryBody := requirePayload(t, "GetCharacterTelemetry(quickplay snapshot)", snapTelemetry.Body, snapTelemetry.JSON200)
	if len(snapTelemetryBody.Matches) != 2 {
		t.Fatalf("expected 2 quickplay matches on target before merge, got %d", len(snapTelemetryBody.Matches))
	}

	// 4. Similar snapshots (tier=high finds merge source)
	rawSim, err := env.client.GetSimilarSnapshotsWithResponse(env.ctx, targetID, &api.GetSimilarSnapshotsParams{
		IncludeStats: new(true),
		Tier:         new(api.SimilarTierFilterHigh),
	})
	simResp := requireStatus(t, "GetSimilarSnapshots", http.StatusOK, rawSim, err)
	simBody := requirePayload(t, "GetSimilarSnapshots", simResp.Body, simResp.JSON200)
	if len(simBody.Items) != 1 || simBody.Items[0].Snapshot.ID != sourceID {
		t.Fatalf("expected merge source %s in similar results, got %+v", sourceID, simBody.Items)
	}

	// 5. Merge validation guards (self 400, incompatible 400, non-owner 401)
	selfMerge, err := env.client.MergeSnapshotsWithResponse(env.ctx, targetID, &api.MergeSnapshotsParams{
		XUserID: ownerID,
	}, api.MergeSnapshotsJSONRequestBody{SourceSnapshotIDs: new([]string{targetID})})
	requireStatus(t, "MergeSnapshots(self)", http.StatusBadRequest, selfMerge, err)

	incompatMerge, err := env.client.MergeSnapshotsWithResponse(env.ctx, targetID, &api.MergeSnapshotsParams{
		XUserID: ownerID,
	}, api.MergeSnapshotsJSONRequestBody{SourceSnapshotIDs: new([]string{disposable})})
	requireStatus(t, "MergeSnapshots(incompatible)", http.StatusBadRequest, incompatMerge, err)

	unauthMerge, err := env.client.MergeSnapshotsWithResponse(env.ctx, targetID, &api.MergeSnapshotsParams{
		XUserID: otherID,
	}, api.MergeSnapshotsJSONRequestBody{SourceSnapshotIDs: new([]string{sourceID})})
	requireStatus(t, "MergeSnapshots(non-owner)", http.StatusUnauthorized, unauthMerge, err)

	// 6. Execute compatible merge -> verify aggregate rebinding + telemetry auto-forwarding
	rawMerge, err := env.client.MergeSnapshotsWithResponse(env.ctx, targetID, &api.MergeSnapshotsParams{
		XUserID: ownerID,
	}, api.MergeSnapshotsJSONRequestBody{SourceSnapshotIDs: new([]string{sourceID})})
	mergeResp := requireStatus(t, "MergeSnapshots", http.StatusOK, rawMerge, err)
	mergeOK := requirePayload(t, "MergeSnapshots", mergeResp.Body, mergeResp.JSON200)
	if !*mergeOK {
		t.Fatalf("expected MergeSnapshots to return true, got false")
	}

	// Querying telemetry with archived source snapshot ID auto-forwards to surviving target.
	rawFwdTel, err := env.client.GetCharacterTelemetryWithResponse(env.ctx, ownerID, charID, &api.GetCharacterTelemetryParams{
		SnapshotID: new(sourceID),
	})
	fwdTel := requireStatus(t, "GetCharacterTelemetry(merged source)", http.StatusOK, rawFwdTel, err)
	fwdTelBody := requirePayload(t, "GetCharacterTelemetry(merged source)", fwdTel.Body, fwdTel.JSON200)
	if len(fwdTelBody.Matches) != 4 {
		t.Fatalf("expected telemetry auto-forward to return 4 matches, got %d", len(fwdTelBody.Matches))
	}
	reboundWithOrig := 0
	for _, match := range fwdTelBody.Matches {
		if match.SnapshotID == nil || *match.SnapshotID != targetID {
			t.Fatalf("expected match %s to link to merged snapshot %s, got %v", match.ActivityID, targetID, match.SnapshotID)
		}
		if match.OriginalSnapshotID != nil && *match.OriginalSnapshotID == sourceID {
			reboundWithOrig++
		}
	}
	if reboundWithOrig == 0 {
		t.Fatalf("expected merged matches to preserve originalSnapshotId=%s, got %+v", sourceID, fwdTelBody.Matches)
	}
	if _, hasTarget := fwdTelBody.Snapshots[targetID]; !hasTarget {
		t.Fatalf("expected surviving target snapshot %s in telemetry snapshots map", targetID)
	}
	if _, hasSource := fwdTelBody.Snapshots[sourceID]; !hasSource {
		t.Fatalf("expected pre-merge source snapshot %s in telemetry snapshots map", sourceID)
	}

	// 7. Delete disposable snapshot (non-owner 401 -> owner 204 -> repeat 404 -> similar 404 -> orphan aggregate deleted)
	unauthDel, err := env.client.DeleteSnapshotWithResponse(env.ctx, disposable, &api.DeleteSnapshotParams{XUserID: otherID})
	requireStatus(t, "DeleteSnapshot(non-owner)", http.StatusUnauthorized, unauthDel, err)

	delResp, err := env.client.DeleteSnapshotWithResponse(env.ctx, disposable, &api.DeleteSnapshotParams{XUserID: ownerID})
	requireStatus(t, "DeleteSnapshot(owner)", http.StatusNoContent, delResp, err)

	delAgain, err := env.client.DeleteSnapshotWithResponse(env.ctx, disposable, &api.DeleteSnapshotParams{XUserID: ownerID})
	requireStatus(t, "DeleteSnapshot(repeat)", http.StatusNotFound, delAgain, err)

	simDeleted, err := env.client.GetSimilarSnapshotsWithResponse(env.ctx, disposable, nil)
	requireStatus(t, "GetSimilarSnapshots(deleted)", http.StatusNotFound, simDeleted, err)

	// Confirm orphaned aggregate was cleaned up in Firestore
	orphaned, err := env.aggregates.ListByIDs(env.ctx, []string{"agg_s5_orphan"})
	if err != nil || len(orphaned) != 0 {
		t.Fatalf("expected orphaned aggregate to be deleted, got %+v (error: %v)", orphaned, err)
	}

	// Confirm only target remains active
	rawFinalList, err := env.client.GetSnapshotsWithResponse(env.ctx, &api.GetSnapshotsParams{
		UserID:      ownerID,
		CharacterID: charID,
	})
	finalList := requireStatus(t, "GetSnapshots(final)", http.StatusOK, rawFinalList, err)
	finalBody := requirePayload(t, "GetSnapshots(final)", finalList.Body, finalList.JSON200)
	if len(finalBody.Items) != 1 || finalBody.Items[0].ID != targetID {
		t.Fatalf("expected only target snapshot active, got %+v", finalBody)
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

	rawBestAll, err := env.client.GetBestPerformingLoadoutsWithResponse(env.ctx, &api.GetBestPerformingLoadoutsParams{
		UserID:       userID,
		CharacterID:  charID,
		Count:        new(5),
		MinimumGames: new(5),
	})
	bestAll := requireStatus(t, "GetBestPerformingLoadouts(all)", http.StatusOK, rawBestAll, err)
	bestAllBody := requirePayload(t, "GetBestPerformingLoadouts(all)", bestAll.Body, bestAll.JSON200)
	if len(bestAllBody.Items) != 1 || bestAllBody.Items[0].ID != snapID || bestAllBody.Count[snapID] != 5 {
		t.Fatalf("unexpected best-performing loadouts: %+v", bestAllBody)
	}

	rawBestQP, err := env.client.GetBestPerformingLoadoutsWithResponse(env.ctx, &api.GetBestPerformingLoadoutsParams{
		UserID:       userID,
		CharacterID:  charID,
		GameMode:     new(api.GameMode(gamemode.QuickPlay)),
		MinimumGames: new(3),
	})
	bestQP := requireStatus(t, "GetBestPerformingLoadouts(quickplay)", http.StatusOK, rawBestQP, err)
	bestQPBody := requirePayload(t, "GetBestPerformingLoadouts(quickplay)", bestQP.Body, bestQP.JSON200)
	if len(bestQPBody.Items) != 1 || bestQPBody.Count[snapID] != 3 {
		t.Fatalf("unexpected quickplay best-performing loadouts: %+v", bestQPBody)
	}

	rawBestCutoff, err := env.client.GetBestPerformingLoadoutsWithResponse(env.ctx, &api.GetBestPerformingLoadoutsParams{
		UserID:       userID,
		CharacterID:  charID,
		MinimumGames: new(50),
	})
	bestCutoff := requireStatus(t, "GetBestPerformingLoadouts(cutoff)", http.StatusOK, rawBestCutoff, err)
	bestCutoffBody := requirePayload(t, "GetBestPerformingLoadouts(cutoff)", bestCutoff.Body, bestCutoff.JSON200)
	if len(bestCutoffBody.Items) != 0 {
		t.Fatalf("expected empty items above minimumGames cutoff, got %+v", bestCutoffBody)
	}

	rawFeatured, err := env.client.GetFeaturedLoadoutsWithResponse(env.ctx, &api.GetFeaturedLoadoutsParams{
		Count: new(5),
	})
	featured := requireStatus(t, "GetFeaturedLoadouts", http.StatusOK, rawFeatured, err)
	featuredBody := requirePayload(t, "GetFeaturedLoadouts", featured.Body, featured.JSON200)
	if len(featuredBody.Items) != 1 {
		t.Fatalf("expected 1 featured loadout in isolated DB, got %+v", featuredBody)
	}
	if featuredBody.Items[0].Snapshot.ID != snapID || featuredBody.Items[0].User == nil || featuredBody.Items[0].User.ID != userID {
		t.Fatalf("unexpected featured loadout: %+v", featuredBody.Items[0])
	}
}

func TestE2E_InternalAndAdminEndpoints(t *testing.T) {
	t.Parallel()
	env := newE2EEnv(t)

	now := time.Now().UTC()
	const (
		userID = "user_internal"
		charID = "2305843009900000501"
	)

	sessionID := env.seedSession(domain.Session{
		UserID:      userID,
		CharacterID: charID,
		Status:      domain.SessionStatusComplete,
		StartedAt:   now.Add(-4 * time.Hour),
		CompletedAt: new(now.Add(-2 * time.Hour)),
	})

	// 1. Missing/invalid X-Internal-API-Key guards -> 401
	tickNoKey, err := env.client.RunSessionTickWithResponse(env.ctx, nil, api.RunSessionTickJSONRequestBody{
		DryRun:   new(true),
		SkipSave: new(true),
	})
	requireStatus(t, "RunSessionTick(no key)", http.StatusUnauthorized, tickNoKey, err)

	finBadKey, err := env.client.FinalizeSessionsCompWithResponse(env.ctx, nil, api.FinalizeSessionsCompJSONRequestBody{
		SessionIDs: []string{sessionID},
	}, withInternalKey("wrong-key"))
	requireStatus(t, "FinalizeSessionsComp(wrong key)", http.StatusUnauthorized, finBadKey, err)

	backfillNoKey, err := env.client.BackfillSessionSummariesWithResponse(env.ctx, &api.BackfillSessionSummariesParams{
		DryRun: new(true),
	})
	requireStatus(t, "BackfillSessionSummaries(no key)", http.StatusUnauthorized, backfillNoKey, err)

	// 2. Authorized calls succeed
	finOK, err := env.client.FinalizeSessionsCompWithResponse(env.ctx, nil, api.FinalizeSessionsCompJSONRequestBody{
		SessionIDs: []string{sessionID},
	}, withInternalKey(e2eInternalAPIKey))
	requireStatus(t, "FinalizeSessionsComp", http.StatusNoContent, finOK, err)

	rawBackfill, err := env.client.BackfillSessionSummariesWithResponse(env.ctx, &api.BackfillSessionSummariesParams{
		DryRun: new(true),
	}, withInternalKey(e2eInternalAPIKey))
	backfillOK := requireStatus(t, "BackfillSessionSummaries(dryRun)", http.StatusOK, rawBackfill, err)
	backfillBody := requirePayload(t, "BackfillSessionSummaries(dryRun)", backfillOK.Body, backfillOK.JSON200)
	if !backfillBody.DryRun {
		t.Fatalf("expected dryRun=true on backfill, got %+v", backfillBody)
	}

	rawTick, err := env.client.RunSessionTickWithResponse(env.ctx, nil, api.RunSessionTickJSONRequestBody{
		DryRun:   new(true),
		SkipSave: new(true),
	}, withInternalKey(e2eInternalAPIKey))
	tickOK := requireStatus(t, "RunSessionTick(dryRun)", http.StatusOK, rawTick, err)
	tickBody := requirePayload(t, "RunSessionTick(dryRun)", tickOK.Body, tickOK.JSON200)
	if !tickBody.DryRun || tickBody.ErrorsTotal != 0 {
		t.Fatalf("unexpected dry-run tick result: %+v", tickBody)
	}
}
