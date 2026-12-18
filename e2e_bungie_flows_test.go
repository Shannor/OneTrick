package main

import (
	"encoding/json"
	"net/http"
	"oneTrick/api"
	"oneTrick/core/domain"
	"oneTrick/core/inventory"
	"testing"
	"time"
)

func TestE2E_AuthLoginAndRefreshFlow(t *testing.T) {
	t.Parallel()
	env := newE2EEnv(t)
	env.seedManifest()

	badLogin, err := env.client.LoginWithResponse(env.ctx, api.LoginJSONRequestBody{
		Code: "bad-oauth-code",
	})
	requireStatus(t, "Login(bad code)", http.StatusUnauthorized, badLogin, err)

	rawLogin, err := env.client.LoginWithResponse(env.ctx, api.LoginJSONRequestBody{
		Code: env.bungie.validAuthCode,
	})
	loginResp := requireStatus(t, "Login", http.StatusOK, rawLogin, err)
	loginBody := requirePayload(t, "Login", loginResp.Body, loginResp.JSON200)
	if loginBody.AccessToken != env.bungie.accessToken {
		t.Fatalf("unexpected access token: %+v", loginBody)
	}
	userID := loginBody.Id
	if userID == "" || loginBody.PrimaryMembershipId != env.bungie.destinyMemberID {
		t.Fatalf("unexpected login response: %+v", loginBody)
	}

	rawGetUser, err := env.client.GetUserWithResponse(env.ctx, userID)
	getUserResp := requireStatus(t, "GetUser after login", http.StatusOK, rawGetUser, err)
	profile := requirePayload(t, "GetUser after login", getUserResp.Body, getUserResp.JSON200)
	if profile.DisplayName != env.bungie.displayName ||
		profile.UniqueName != env.bungie.uniqueName ||
		profile.MembershipId != env.bungie.destinyMemberID {
		t.Fatalf("unexpected persisted profile: %+v", profile)
	}
	if len(profile.Characters) != 1 || profile.Characters[0].Class != "Hunter" || profile.Characters[0].CurrentTitle != "Flawless" {
		t.Fatalf("expected hydrated Hunter/Flawless character from manifest, got %+v", profile.Characters)
	}

	rawRefresh, err := env.client.RefreshTokenWithResponse(env.ctx, api.RefreshTokenJSONRequestBody{
		Code: loginBody.RefreshToken,
	})
	refreshResp := requireStatus(t, "RefreshToken", http.StatusOK, rawRefresh, err)
	refreshBody := requirePayload(t, "RefreshToken", refreshResp.Body, refreshResp.JSON200)
	if refreshBody.AccessToken != env.bungie.accessToken+"-refreshed" {
		t.Fatalf("unexpected refreshed access token: %+v", refreshBody)
	}
}

func TestE2E_LiveSnapshotAndActivityFlows(t *testing.T) {
	t.Parallel()
	env := newE2EEnv(t)
	env.seedManifest()

	now := time.Now().UTC()
	const (
		userID     = "user_live_bungie"
		activityID = "9900008001"
	)
	charID := env.bungie.characterID

	env.seedUser(e2eSeedUser{
		ID:                  userID,
		MemberID:            env.bungie.bungieMemberID,
		PrimaryMembershipID: env.bungie.destinyMemberID,
		DisplayName:         env.bungie.displayName,
		UniqueName:          env.bungie.uniqueName,
		Characters:          []domain.Character{{ID: charID, Class: "Hunter", Light: 2020}},
	})
	env.bungie.setActivities([]fakeBungieActivity{
		{
			ActivityID:     activityID,
			ReferenceHash:  e2eJavelin4RefHash,
			Mode:           10, // Control
			Period:         now.Add(-15 * time.Minute),
			Standing:       0,
			Kills:          21,
			Deaths:         7,
			Assists:        6,
			TeamID:         16,
			FireteamID:     1,
			WeaponRefHash:  e2eRoseItemHash,
			WeaponKills:    14,
			CharacterID:    charID,
			CharacterClass: "Hunter",
			MembershipID:   env.bungie.destinyMemberID,
			MembershipType: env.bungie.membershipType,
			DisplayName:    env.bungie.displayName,
			DisplayCode:    4242,
		},
	})

	rawCreate, err := env.client.CreateSnapshotWithResponse(env.ctx, &api.CreateSnapshotParams{
		XUserID:       userID,
		XMembershipID: env.bungie.destinyMemberID,
	}, api.CreateSnapshotJSONRequestBody{
		CharacterID: charID,
	})
	createResp := requireStatus(t, "CreateSnapshot", http.StatusCreated, rawCreate, err)
	snap := requirePayload(t, "CreateSnapshot", createResp.Body, createResp.JSON201)
	if snap.ID == "" || snap.Hash == "" {
		t.Fatalf("expected persisted snapshot ID and hash, got %+v", snap)
	}
	kinetic, ok := snap.Loadout[inventory.KineticKey]
	if !ok || kinetic.Name != "Rose" {
		t.Fatalf("expected hydrated Kinetic weapon 'Rose' under bucket %s, got %+v", inventory.KineticKey, snap.Loadout)
	}

	rawDup, err := env.client.CreateSnapshotWithResponse(env.ctx, &api.CreateSnapshotParams{
		XUserID:       userID,
		XMembershipID: env.bungie.destinyMemberID,
	}, api.CreateSnapshotJSONRequestBody{
		CharacterID: charID,
	})
	dupResp := requireStatus(t, "CreateSnapshot(duplicate)", http.StatusCreated, rawDup, err)
	dupSnap := requirePayload(t, "CreateSnapshot(duplicate)", dupResp.Body, dupResp.JSON201)
	if dupSnap.ID != snap.ID {
		t.Fatalf("expected identical loadout to deduplicate to %s, got %s", snap.ID, dupSnap.ID)
	}

	rawActs, err := env.client.GetActivitiesWithResponse(env.ctx, &api.GetActivitiesParams{
		XUserID:       userID,
		XMembershipID: env.bungie.destinyMemberID,
		CharacterID:   charID,
		Count:         10,
		Page:          0,
	})
	actsResp := requireStatus(t, "GetActivities", http.StatusOK, rawActs, err)
	acts := requirePayload(t, "GetActivities", actsResp.Body, actsResp.JSON200)
	if len(*acts) != 1 || (*acts)[0].Activity.InstanceID != activityID {
		t.Fatalf("unexpected activity history: %+v", *acts)
	}
	if (*acts)[0].Activity.Location != "Javelin-4" {
		t.Fatalf("expected manifest-hydrated location 'Javelin-4', got %q", (*acts)[0].Activity.Location)
	}

	rawPGCR, err := env.client.GetActivityWithResponse(env.ctx, activityID, &api.GetActivityParams{
		CharacterID: new(charID),
	})
	pgcrResp := requireStatus(t, "GetActivity(PGCR)", http.StatusOK, rawPGCR, err)
	pgcr := requirePayload(t, "GetActivity(PGCR)", pgcrResp.Body, pgcrResp.JSON200)
	if pgcr.Activity.Location != "Javelin-4" || len(pgcr.Participants) != 1 {
		t.Fatalf("unexpected PGCR response: location=%q participants=%d", pgcr.Activity.Location, len(pgcr.Participants))
	}
}

func TestE2E_LiveFireteamAndCompSessionTickFlow(t *testing.T) {
	t.Parallel()
	env := newE2EEnv(t)
	env.seedManifest()

	now := time.Now().UTC()
	const (
		actorID        = "user_ft_actor"
		teammateID     = "user_ft_mate"
		teammateMemID  = "4611686018499000999"
		teammateCharID = "2305843009900000999"
		tickActivityID = "9900009001"
	)
	actorCharID := env.bungie.characterID

	env.seedUser(e2eSeedUser{
		ID:                  actorID,
		MemberID:            env.bungie.bungieMemberID,
		PrimaryMembershipID: env.bungie.destinyMemberID,
		DisplayName:         env.bungie.displayName,
		UniqueName:          env.bungie.uniqueName,
		Characters:          []domain.Character{{ID: actorCharID, Class: "Hunter", Light: 2020}},
	})
	env.seedUser(e2eSeedUser{
		ID:                  teammateID,
		MemberID:            "90000999",
		PrimaryMembershipID: teammateMemID,
		DisplayName:         "FireteamPal",
		UniqueName:          "FireteamPal#9999",
		Characters:          []domain.Character{{ID: teammateCharID, Class: "Titan", Light: 2019}},
	})
	env.bungie.setPartyMembers([]string{env.bungie.destinyMemberID, teammateMemID})

	rawFT, err := env.client.GetFireteamWithResponse(
		env.ctx,
		&api.GetFireteamParams{
			XUserID:       actorID,
			XMembershipID: env.bungie.destinyMemberID,
		},
		withBearer("e2e-bearer"),
	)
	ftResp := requireStatus(t, "GetFireteam", http.StatusOK, rawFT, err)
	ftMembers := requirePayload(t, "GetFireteam", ftResp.Body, ftResp.JSON200)
	ftByID := make(map[string]api.FireteamMember, len(*ftMembers))
	for _, member := range *ftMembers {
		ftByID[member.ID] = member
	}
	if len(ftByID) != 2 || ftByID[actorID].MembershipID != env.bungie.destinyMemberID || ftByID[teammateID].MembershipID != teammateMemID {
		t.Fatalf("expected actor %s and registered teammate %s in fireteam response, got %+v", actorID, teammateID, *ftMembers)
	}
	if ftByID[actorID].CurrentCharacterID == nil || *ftByID[actorID].CurrentCharacterID != actorCharID {
		t.Fatalf("expected caller currentCharacterId=%s, got %+v", actorCharID, ftByID[actorID].CurrentCharacterID)
	}
	if ftByID[teammateID].CurrentCharacterID != nil {
		t.Fatalf("expected teammate currentCharacterId omitted on GET /fireteam, got %v", *ftByID[teammateID].CurrentCharacterID)
	}

	rawStart, err := env.client.StartSessionWithResponse(env.ctx, &api.StartSessionParams{
		XUserID:       actorID,
		XMembershipID: env.bungie.destinyMemberID,
	}, api.StartSessionJSONRequestBody{
		UserID:      actorID,
		CharacterID: actorCharID,
		TrackComp:   new(true),
	})
	startResp := requireStatus(t, "StartSession(trackComp=true)", http.StatusCreated, rawStart, err)
	ses := requirePayload(t, "StartSession(trackComp=true)", startResp.Body, startResp.JSON201)
	if ses.CompTracking == nil || !ses.CompTracking.Enabled || ses.CompTracking.Start == nil || ses.CompTracking.Start.Points != 5800 || ses.CompTracking.Start.DivisionName == nil || *ses.CompTracking.Start.DivisionName != "Platinum III" {
		t.Fatalf("expected starting comp rank Platinum III (5800), got %+v", ses.CompTracking)
	}

	// Simulate a match finishing after the session started and run a real (non-dry-run) session tick.
	env.bungie.setActivities([]fakeBungieActivity{
		{
			ActivityID:     tickActivityID,
			ReferenceHash:  e2eJavelin4RefHash,
			Mode:           10,
			Period:         now.Add(2 * time.Minute),
			Standing:       0,
			Kills:          24,
			Deaths:         8,
			Assists:        5,
			TeamID:         16,
			FireteamID:     1,
			WeaponRefHash:  e2eRoseItemHash,
			WeaponKills:    16,
			CharacterID:    actorCharID,
			CharacterClass: "Hunter",
			MembershipID:   env.bungie.destinyMemberID,
			MembershipType: env.bungie.membershipType,
			DisplayName:    env.bungie.displayName,
			DisplayCode:    4242,
		},
	})

	rawTick, err := env.client.RunSessionTickWithResponse(env.ctx, nil, api.RunSessionTickJSONRequestBody{
		DryRun:   new(false),
		SkipSave: new(false),
	}, withInternalKey(e2eInternalAPIKey))
	tickResp := requireStatus(t, "RunSessionTick", http.StatusOK, rawTick, err)
	tickBody := requirePayload(t, "RunSessionTick", tickResp.Body, tickResp.JSON200)
	if tickBody.AggregatesAddedTotal != 1 {
		t.Fatalf("expected 1 aggregate added during tick, got %+v", tickBody)
	}

	rawDetail, err := env.client.GetSessionDetailWithResponse(env.ctx, ses.ID)
	detailResp := requireStatus(t, "GetSessionDetail after tick", http.StatusOK, rawDetail, err)
	detail := requirePayload(t, "GetSessionDetail after tick", detailResp.Body, detailResp.JSON200)
	if len(detail.Matches) != 1 || detail.Matches[0].ActivityID != tickActivityID {
		t.Fatalf("expected 1 ingested match %s after tick, got %+v", tickActivityID, detail.Matches)
	}
	if len(detail.Loadouts) != 1 {
		t.Fatalf("expected live loadout created and hydrated during tick, got %d", len(detail.Loadouts))
	}

	rawHistory, err := env.client.GetActivitiesWithResponse(env.ctx, &api.GetActivitiesParams{
		XUserID:       actorID,
		XMembershipID: env.bungie.destinyMemberID,
		CharacterID:   actorCharID,
		Count:         10,
		Page:          0,
	})
	historyResp := requireStatus(t, "GetActivities after tick", http.StatusOK, rawHistory, err)
	history := requirePayload(t, "GetActivities after tick", historyResp.Body, historyResp.JSON200)
	if len(*history) != 1 || (*history)[0].Activity.InstanceID != tickActivityID {
		t.Fatalf("expected the tracked activity in history, got %+v", *history)
	}
	var historyPayload []map[string]json.RawMessage
	if err := json.Unmarshal(historyResp.Body, &historyPayload); err != nil {
		t.Fatalf("decode activity history response: %v", err)
	}
	if _, ok := historyPayload[0]["aggregate"]; ok {
		t.Fatal("activity history response contains retired aggregate field")
	}

	rawActivity, err := env.client.GetActivityWithResponse(env.ctx, tickActivityID, nil)
	activityResp := requireStatus(t, "GetActivity after tick", http.StatusOK, rawActivity, err)
	match := requirePayload(t, "GetActivity after tick", activityResp.Body, activityResp.JSON200)
	if _, ok := match.Snapshots[actorCharID]; !ok {
		t.Fatalf("expected tracked snapshot for %s after tick", actorCharID)
	}
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(activityResp.Body, &payload); err != nil {
		t.Fatalf("decode activity response: %v", err)
	}
	if _, ok := payload["aggregate"]; ok {
		t.Fatal("activity response contains retired aggregate field")
	}
}

func TestE2E_EnableSessionCompTracking(t *testing.T) {
	t.Parallel()
	env := newE2EEnv(t)
	env.seedManifest()

	const userID = "user_mid_comp"
	characterID := env.bungie.characterID
	env.seedUser(e2eSeedUser{
		ID:                  userID,
		MemberID:            env.bungie.bungieMemberID,
		PrimaryMembershipID: env.bungie.destinyMemberID,
		DisplayName:         env.bungie.displayName,
		UniqueName:          env.bungie.uniqueName,
		Characters:          []domain.Character{{ID: characterID, Class: "Hunter", Light: 2020}},
	})
	rawStart, err := env.client.StartSessionWithResponse(env.ctx, &api.StartSessionParams{
		XUserID:       userID,
		XMembershipID: env.bungie.destinyMemberID,
	}, api.StartSessionJSONRequestBody{
		UserID:      userID,
		CharacterID: characterID,
	})
	created := requireStatus(t, "StartSession", http.StatusCreated, rawStart, err)
	session := requirePayload(t, "StartSession", created.Body, created.JSON201)

	bearer := withBearer("e2e-bearer")
	missingActor, err := env.client.EnableSessionCompTrackingWithResponse(env.ctx, session.ID, nil, bearer)
	requireStatus(t, "EnableSessionCompTracking without caller", http.StatusUnauthorized, missingActor, err)

	mismatchedUser, err := env.client.EnableSessionCompTrackingWithResponse(env.ctx, session.ID,
		&api.EnableSessionCompTrackingParams{XUserID: new("other-user")}, bearer)
	requireStatus(t, "EnableSessionCompTracking with mismatched user", http.StatusForbidden, mismatchedUser, err)
	mismatchedMembership, err := env.client.EnableSessionCompTrackingWithResponse(env.ctx, session.ID,
		&api.EnableSessionCompTrackingParams{XUserID: new(userID), XMembershipID: new("other-membership")}, bearer)
	requireStatus(t, "EnableSessionCompTracking with mismatched membership", http.StatusForbidden, mismatchedMembership, err)

	params := &api.EnableSessionCompTrackingParams{XUserID: new(userID), XMembershipID: new(env.bungie.destinyMemberID)}
	for range 2 {
		raw, err := env.client.EnableSessionCompTrackingWithResponse(env.ctx, session.ID, params, bearer)
		response := requireStatus(t, "EnableSessionCompTracking", http.StatusOK, raw, err)
		updated := requirePayload(t, "EnableSessionCompTracking", response.Body, response.JSON200)
		tracking := updated.CompTracking
		if updated.ID != session.ID || tracking == nil || !tracking.Enabled || tracking.AutoTriggered == nil ||
			*tracking.AutoTriggered || tracking.Start == nil || tracking.Start.Points != 5800 {
			t.Fatalf("expected manual tracking on the same session, got %+v", tracking)
		}
	}
}
