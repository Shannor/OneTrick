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

func TestE2E_SessionHandoverAndZeroMatchSelfHealFlow(t *testing.T) {
	t.Parallel()
	env := newE2EEnv(t)
	env.seedManifest()

	const (
		userID      = "user_e2e_handover"
		hunterChar  = "2305843009900001001"
		warlockChar = "2305843009900001002"
		titanChar   = "2305843009900001003"

		hunterRoseInst      = "6917529000000002001"
		warlockHawkmoonInst = "6917529000000002002"
		titanMatadorInst    = "6917529000000002003"
	)

	hunterEquip := []fakeBungieEquippedItem{
		{InstanceID: hunterRoseInst, ItemHash: e2eRoseItemHash, BucketHash: uint32(inventory.Kinetic)},
	}
	warlockEquip := []fakeBungieEquippedItem{
		{InstanceID: warlockHawkmoonInst, ItemHash: e2eHawkmoonItemHash, BucketHash: uint32(inventory.Kinetic)},
	}
	titanEquip := []fakeBungieEquippedItem{
		{InstanceID: titanMatadorInst, ItemHash: e2eMatadorItemHash, BucketHash: uint32(inventory.Energy)},
	}

	// User initially only has Hunter cached; Bungie live profile also has Warlock and Titan.
	env.seedUser(e2eSeedUser{
		ID:                  userID,
		MemberID:            env.bungie.bungieMemberID,
		PrimaryMembershipID: env.bungie.destinyMemberID,
		DisplayName:         env.bungie.displayName,
		UniqueName:          env.bungie.uniqueName,
		Characters:          []domain.Character{{ID: hunterChar, Class: "Hunter", Light: 2015}},
	})

	base := time.Now().UTC()
	setActiveChar := func(activeID string, playedAt time.Time) {
		hunterPlayed := base.Add(-30 * time.Minute)
		warlockPlayed := base.Add(-25 * time.Minute)
		titanPlayed := base.Add(-20 * time.Minute)
		switch activeID {
		case hunterChar:
			hunterPlayed = playedAt
		case warlockChar:
			warlockPlayed = playedAt
		case titanChar:
			titanPlayed = playedAt
		}
		env.bungie.setCharacters([]fakeBungieCharacterState{
			{CharacterID: hunterChar, ClassHash: e2eHunterClassHash, Light: 2015, DateLastPlayed: hunterPlayed, Equipped: hunterEquip},
			{CharacterID: warlockChar, ClassHash: e2eWarlockClassHash, Light: 2020, DateLastPlayed: warlockPlayed, Equipped: warlockEquip},
			{CharacterID: titanChar, ClassHash: e2eTitanClassHash, Light: 2018, DateLastPlayed: titanPlayed, Equipped: titanEquip},
		})
	}

	// Player is already logged into Warlock when a 0-match session is accidentally started on Hunter.
	setActiveChar(warlockChar, base.Add(10*time.Second))

	rawStart, err := env.client.StartSessionWithResponse(env.ctx, &api.StartSessionParams{
		XUserID:       userID,
		XMembershipID: env.bungie.destinyMemberID,
	}, api.StartSessionJSONRequestBody{
		UserID:      userID,
		CharacterID: hunterChar,
	})
	startResp := requireStatus(t, "StartSession(wrong character Hunter)", http.StatusCreated, rawStart, err)
	wrongSession := requirePayload(t, "StartSession(wrong character Hunter)", startResp.Body, startResp.JSON201)

	runTick := func(label string) *api.SessionTickResponse {
		t.Helper()
		rawTick, tickErr := env.client.RunSessionTickWithResponse(env.ctx, nil, api.RunSessionTickJSONRequestBody{
			DryRun:   new(false),
			SkipSave: new(false),
		}, withInternalKey(e2eInternalAPIKey))
		tickResp := requireStatus(t, label, http.StatusOK, rawTick, tickErr)
		return requirePayload(t, label, tickResp.Body, tickResp.JSON200)
	}

	// Tick 1: Pre-match staging on Warlock (0 matches yet). Must make 1 GetProfile call,
	// skip GetItem on inactive Hunter, save Warlock's Hawkmoon loadout, sync User roster,
	// and create zero ghost sessions.
	env.bungie.profileCalls.Store(0)
	env.bungie.resetItemRequests()
	tick1 := runTick("Tick 1 (stage Warlock)")
	if env.bungie.profileCalls.Load() != 1 {
		t.Fatalf("expected 1 GetProfile call on Tick 1, got %d", env.bungie.profileCalls.Load())
	}
	items1 := env.bungie.requestedItems()
	if len(items1) != 1 || items1[0] != warlockHawkmoonInst {
		t.Fatalf("expected GetItem only for Warlock Hawkmoon (%s), got %v", warlockHawkmoonInst, items1)
	}
	if tick1.LoadoutsSaved != 1 || tick1.ErrorsTotal != 0 {
		t.Fatalf("expected 1 pre-match loadout saved and 0 errors, got %+v", tick1)
	}

	rawUser, err := env.client.GetUserWithResponse(env.ctx, userID)
	userResp := requireStatus(t, "GetUser after roster sync", http.StatusOK, rawUser, err)
	userBody := requirePayload(t, "GetUser after roster sync", userResp.Body, userResp.JSON200)
	if len(userBody.Characters) != 3 {
		t.Fatalf("expected 3 synced characters on user profile, got %+v", userBody.Characters)
	}

	rawPending1, err := env.client.GetSessionsWithResponse(env.ctx, &api.GetSessionsParams{
		UserID: new(userID),
		Status: new(api.GetSessionsParamsStatusSessionRequestPending),
		Count:  10,
		Page:   0,
	})
	pending1Resp := requireStatus(t, "GetSessions(pending after stage)", http.StatusOK, rawPending1, err)
	pending1 := requirePayload(t, "GetSessions(pending after stage)", pending1Resp.Body, pending1Resp.JSON200)
	if len(*pending1) != 1 || (*pending1)[0].ID != wrongSession.ID {
		t.Fatalf("expected only original pending session before Warlock completes a match, got %+v", *pending1)
	}
	var rawSessionMap []map[string]json.RawMessage
	if err := json.Unmarshal(pending1Resp.Body, &rawSessionMap); err != nil {
		t.Fatalf("decode GetSessions JSON: %v", err)
	}
	if _, exposed := rawSessionMap[0]["stagedHandover"]; exposed {
		t.Fatal("internal stagedHandover leaked onto public Session DTO")
	}

	// Tick 2: Warlock finishes first Crucible match -> 0-match wrongSession deleted, S1 created on Warlock.
	warlockMatchTime := time.Now().UTC().Add(time.Minute)
	env.bungie.setActivities([]fakeBungieActivity{
		{
			ActivityID:     "9900012501",
			ReferenceHash:  e2eJavelin4RefHash,
			Mode:           10,
			Period:         warlockMatchTime,
			Standing:       0,
			Kills:          23,
			Deaths:         7,
			Assists:        4,
			TeamID:         16,
			FireteamID:     1,
			WeaponRefHash:  e2eHawkmoonItemHash,
			WeaponKills:    17,
			CharacterID:    warlockChar,
			CharacterClass: "Warlock",
			MembershipID:   env.bungie.destinyMemberID,
			MembershipType: env.bungie.membershipType,
			DisplayName:    env.bungie.displayName,
			DisplayCode:    4242,
		},
	})
	tick2 := runTick("Tick 2 (self-heal 0-match Hunter -> Warlock)")
	if tick2.AggregatesAddedTotal != 1 || tick2.ErrorsTotal != 0 {
		t.Fatalf("expected 1 aggregate added on Warlock self-heal, got %+v", tick2)
	}

	deletedResp, err := env.client.GetSessionWithResponse(env.ctx, wrongSession.ID)
	requireStatus(t, "GetSession(deleted 0-match Hunter session)", http.StatusNotFound, deletedResp, err)

	rawPending2, err := env.client.GetSessionsWithResponse(env.ctx, &api.GetSessionsParams{
		UserID: new(userID),
		Status: new(api.GetSessionsParamsStatusSessionRequestPending),
		Count:  10,
		Page:   0,
	})
	pending2Resp := requireStatus(t, "GetSessions(pending after self-heal)", http.StatusOK, rawPending2, err)
	pending2 := requirePayload(t, "GetSessions(pending after self-heal)", pending2Resp.Body, pending2Resp.JSON200)
	if len(*pending2) != 1 || (*pending2)[0].CharacterID != warlockChar {
		t.Fatalf("expected single active session on Warlock (%s), got %+v", warlockChar, *pending2)
	}
	warlockSession := (*pending2)[0]
	if warlockSession.StartedBy == nil || wrongSession.StartedBy == nil || warlockSession.StartedBy.ID != wrongSession.StartedBy.ID {
		t.Fatalf("expected Warlock session to inherit StartedBy=%+v, got %+v", wrongSession.StartedBy, warlockSession.StartedBy)
	}

	rawWarlockDetail, err := env.client.GetSessionDetailWithResponse(env.ctx, warlockSession.ID)
	warlockDetailResp := requireStatus(t, "GetSessionDetail(Warlock)", http.StatusOK, rawWarlockDetail, err)
	warlockDetail := requirePayload(t, "GetSessionDetail(Warlock)", warlockDetailResp.Body, warlockDetailResp.JSON200)
	if len(warlockDetail.Matches) != 1 || len(warlockDetail.Loadouts) != 1 {
		t.Fatalf("expected 1 match and 1 pre-match Hawkmoon loadout on Warlock session, got matches=%d loadouts=%d", len(warlockDetail.Matches), len(warlockDetail.Loadouts))
	}

	// Tick 3 & 4: Brief non-PvP Tower errand to Hunter (0 matches on Hunter) and back to Warlock.
	setActiveChar(hunterChar, warlockMatchTime.Add(2*time.Minute))
	_ = runTick("Tick 3 (Tower visit on Hunter)")
	setActiveChar(warlockChar, warlockMatchTime.Add(3*time.Minute))
	_ = runTick("Tick 4 (return to Warlock after Tower visit)")

	rawAllAfterErrand, err := env.client.GetSessionsWithResponse(env.ctx, &api.GetSessionsParams{
		UserID: new(userID),
		Count:  10,
		Page:   0,
	})
	allAfterErrandResp := requireStatus(t, "GetSessions(after errand)", http.StatusOK, rawAllAfterErrand, err)
	allAfterErrand := requirePayload(t, "GetSessions(after errand)", allAfterErrandResp.Body, allAfterErrandResp.JSON200)
	if len(*allAfterErrand) != 1 || (*allAfterErrand)[0].ID != warlockSession.ID || (*allAfterErrand)[0].Status == nil || *(*allAfterErrand)[0].Status != api.SessionPending {
		t.Fatalf("expected Warlock session uninterrupted with zero ghost sessions after errand, got %+v", *allAfterErrand)
	}

	// Tick 5: Mid-session switch from Warlock (1 match) to Titan (pre-match staging).
	setActiveChar(titanChar, warlockMatchTime.Add(4*time.Minute))
	env.bungie.profileCalls.Store(0)
	env.bungie.resetItemRequests()
	tick5 := runTick("Tick 5 (stage Titan mid-session)")
	if env.bungie.profileCalls.Load() != 1 {
		t.Fatalf("expected 1 GetProfile call on Tick 5, got %d", env.bungie.profileCalls.Load())
	}
	items5 := env.bungie.requestedItems()
	if len(items5) != 1 || items5[0] != titanMatadorInst {
		t.Fatalf("expected GetItem only for Titan Matador (%s), skipping inactive Warlock, got %v", titanMatadorInst, items5)
	}
	if tick5.LoadoutsSaved != 1 {
		t.Fatalf("expected Titan pre-match loadout saved, got %+v", tick5)
	}

	// Tick 6: Titan finishes Crucible match -> Warlock session completed by system, Titan session S2 created.
	titanMatchTime := warlockMatchTime.Add(6 * time.Minute)
	env.bungie.setActivities([]fakeBungieActivity{
		{
			ActivityID:     "9900012501",
			ReferenceHash:  e2eJavelin4RefHash,
			Mode:           10,
			Period:         warlockMatchTime,
			Standing:       0,
			Kills:          23,
			Deaths:         7,
			Assists:        4,
			TeamID:         16,
			FireteamID:     1,
			WeaponRefHash:  e2eHawkmoonItemHash,
			WeaponKills:    17,
			CharacterID:    warlockChar,
			CharacterClass: "Warlock",
			MembershipID:   env.bungie.destinyMemberID,
			MembershipType: env.bungie.membershipType,
			DisplayName:    env.bungie.displayName,
			DisplayCode:    4242,
		},
		{
			ActivityID:     "9900012502",
			ReferenceHash:  e2eJavelin4RefHash,
			Mode:           10,
			Period:         titanMatchTime,
			Standing:       0,
			Kills:          27,
			Deaths:         6,
			Assists:        5,
			TeamID:         16,
			FireteamID:     1,
			WeaponRefHash:  e2eMatadorItemHash,
			WeaponKills:    19,
			CharacterID:    titanChar,
			CharacterClass: "Titan",
			MembershipID:   env.bungie.destinyMemberID,
			MembershipType: env.bungie.membershipType,
			DisplayName:    env.bungie.displayName,
			DisplayCode:    4242,
		},
	})
	tick6 := runTick("Tick 6 (commit Warlock -> Titan handover)")
	if tick6.AggregatesAddedTotal != 1 || tick6.ErrorsTotal != 0 {
		t.Fatalf("expected 1 Titan aggregate added on handover, got %+v", tick6)
	}

	rawWarlockDone, err := env.client.GetSessionWithResponse(env.ctx, warlockSession.ID)
	warlockDoneResp := requireStatus(t, "GetSession(completed Warlock)", http.StatusOK, rawWarlockDone, err)
	completedWarlock := requirePayload(t, "GetSession(completed Warlock)", warlockDoneResp.Body, warlockDoneResp.JSON200)
	if completedWarlock.Status == nil || *completedWarlock.Status != api.SessionComplete || completedWarlock.CompletedBy == nil || completedWarlock.CompletedBy.ID != "system" {
		t.Fatalf("expected Warlock session completed by system, got %+v", completedWarlock)
	}
	if completedWarlock.Summary == nil || completedWarlock.Summary.TotalMatches == nil || *completedWarlock.Summary.TotalMatches != 1 {
		t.Fatalf("expected recomputed summary on completed Warlock session, got %+v", completedWarlock.Summary)
	}

	rawPending6, err := env.client.GetSessionsWithResponse(env.ctx, &api.GetSessionsParams{
		UserID: new(userID),
		Status: new(api.GetSessionsParamsStatusSessionRequestPending),
		Count:  10,
		Page:   0,
	})
	pending6Resp := requireStatus(t, "GetSessions(pending Titan after handover)", http.StatusOK, rawPending6, err)
	pending6 := requirePayload(t, "GetSessions(pending Titan after handover)", pending6Resp.Body, pending6Resp.JSON200)
	if len(*pending6) != 1 || (*pending6)[0].CharacterID != titanChar {
		t.Fatalf("expected single active session on Titan (%s), got %+v", titanChar, *pending6)
	}
	titanSession := (*pending6)[0]
	if completedWarlock.CompletedAt == nil || completedWarlock.CompletedAt.After(titanSession.StartedAt) {
		t.Fatalf("expected non-overlapping CompletedAt <= Titan StartedAt, got completedAt=%v startedAt=%v", completedWarlock.CompletedAt, titanSession.StartedAt)
	}
	if titanSession.StartedBy == nil || titanSession.StartedBy.ID != wrongSession.StartedBy.ID {
		t.Fatalf("expected Titan session to inherit StartedBy, got %+v", titanSession.StartedBy)
	}

	rawTitanDetail, err := env.client.GetSessionDetailWithResponse(env.ctx, titanSession.ID)
	titanDetailResp := requireStatus(t, "GetSessionDetail(Titan)", http.StatusOK, rawTitanDetail, err)
	titanDetail := requirePayload(t, "GetSessionDetail(Titan)", titanDetailResp.Body, titanDetailResp.JSON200)
	if len(titanDetail.Matches) != 1 || titanDetail.Matches[0].ActivityID != "9900012502" || len(titanDetail.Loadouts) != 1 {
		t.Fatalf("expected Titan match and pre-match loadout linked on Titan session, got matches=%+v loadouts=%d", titanDetail.Matches, len(titanDetail.Loadouts))
	}
}

func TestE2E_SessionHandoverCompetitiveStitchingFlow(t *testing.T) {
	t.Parallel()
	env := newE2EEnv(t)
	env.seedManifest()

	const (
		userID      = "user_e2e_comp_handover"
		hunterChar  = "2305843009900002001"
		warlockChar = "2305843009900002002"

		hunterRoseInst      = "6917529000000003001"
		warlockHawkmoonInst = "6917529000000003002"
	)

	hunterEquip := []fakeBungieEquippedItem{
		{InstanceID: hunterRoseInst, ItemHash: e2eRoseItemHash, BucketHash: uint32(inventory.Kinetic)},
	}
	warlockEquip := []fakeBungieEquippedItem{
		{InstanceID: warlockHawkmoonInst, ItemHash: e2eHawkmoonItemHash, BucketHash: uint32(inventory.Kinetic)},
	}

	env.seedUser(e2eSeedUser{
		ID:                  userID,
		MemberID:            env.bungie.bungieMemberID,
		PrimaryMembershipID: env.bungie.destinyMemberID,
		DisplayName:         env.bungie.displayName,
		UniqueName:          env.bungie.uniqueName,
		Characters: []domain.Character{
			{ID: hunterChar, Class: "Hunter", Light: 2020},
			{ID: warlockChar, Class: "Warlock", Light: 2018},
		},
	})

	base := time.Now().UTC()
	setActiveChar := func(activeID string, playedAt time.Time) {
		hunterPlayed := base.Add(-30 * time.Minute)
		warlockPlayed := base.Add(-25 * time.Minute)
		switch activeID {
		case hunterChar:
			hunterPlayed = playedAt
		case warlockChar:
			warlockPlayed = playedAt
		}
		env.bungie.setCharacters([]fakeBungieCharacterState{
			{CharacterID: hunterChar, ClassHash: e2eHunterClassHash, Light: 2020, DateLastPlayed: hunterPlayed, Equipped: hunterEquip},
			{CharacterID: warlockChar, ClassHash: e2eWarlockClassHash, Light: 2018, DateLastPlayed: warlockPlayed, Equipped: warlockEquip},
		})
	}

	runTick := func(label string) *api.SessionTickResponse {
		t.Helper()
		rawTick, tickErr := env.client.RunSessionTickWithResponse(env.ctx, nil, api.RunSessionTickJSONRequestBody{
			DryRun:   new(false),
			SkipSave: new(false),
		}, withInternalKey(e2eInternalAPIKey))
		tickResp := requireStatus(t, label, http.StatusOK, rawTick, tickErr)
		return requirePayload(t, label, tickResp.Body, tickResp.JSON200)
	}

	// Start Comp-tracked session S1 on Hunter at 5800 points.
	env.bungie.setCompRank(5800, 2)
	setActiveChar(hunterChar, base)
	rawStart, err := env.client.StartSessionWithResponse(env.ctx, &api.StartSessionParams{
		XUserID:       userID,
		XMembershipID: env.bungie.destinyMemberID,
	}, api.StartSessionJSONRequestBody{
		UserID:      userID,
		CharacterID: hunterChar,
		TrackComp:   new(true),
	})
	startResp := requireStatus(t, "StartSession(Hunter comp)", http.StatusCreated, rawStart, err)
	hunterSession := requirePayload(t, "StartSession(Hunter comp)", startResp.Body, startResp.JSON201)
	if hunterSession.CompTracking == nil || !hunterSession.CompTracking.Enabled || hunterSession.CompTracking.Start == nil || hunterSession.CompTracking.Start.Points != 5800 {
		t.Fatalf("expected Hunter session comp tracking enabled at 5800, got %+v", hunterSession.CompTracking)
	}

	// Tick 1: Hunter finishes match 1; account comp score rises to 5920.
	hunterMatchTime := base.Add(time.Minute)
	env.bungie.setCompRank(5920, 2)
	env.bungie.setActivities([]fakeBungieActivity{
		{
			ActivityID:     "9900012601",
			ReferenceHash:  e2eJavelin4RefHash,
			Mode:           10,
			Period:         hunterMatchTime,
			Standing:       0,
			Kills:          18,
			Deaths:         6,
			Assists:        5,
			TeamID:         16,
			FireteamID:     1,
			WeaponRefHash:  e2eRoseItemHash,
			WeaponKills:    12,
			CharacterID:    hunterChar,
			CharacterClass: "Hunter",
			MembershipID:   env.bungie.destinyMemberID,
			MembershipType: env.bungie.membershipType,
			DisplayName:    env.bungie.displayName,
			DisplayCode:    4242,
		},
	})
	tick1 := runTick("Tick 1 (Hunter match)")
	if tick1.AggregatesAddedTotal != 1 || tick1.ErrorsTotal != 0 {
		t.Fatalf("expected 1 Hunter aggregate added, got %+v", tick1)
	}

	// Tick 2: Switch to Warlock in Orbit -> captures CompRankAtSwap = 5920.
	setActiveChar(warlockChar, hunterMatchTime.Add(2*time.Minute))
	_ = runTick("Tick 2 (stage Warlock with CompRankAtSwap=5920)")

	// Tick 3: Warlock finishes match 2; account comp score rises to 5980.
	// Handover must finalize Hunter at 5920 (+120) without calling live finalization,
	// and open Warlock session seeded at Start=5920.
	warlockMatchTime := hunterMatchTime.Add(4 * time.Minute)
	env.bungie.setCompRank(5980, 2)
	env.bungie.setActivities([]fakeBungieActivity{
		{
			ActivityID:     "9900012601",
			ReferenceHash:  e2eJavelin4RefHash,
			Mode:           10,
			Period:         hunterMatchTime,
			Standing:       0,
			Kills:          18,
			Deaths:         6,
			Assists:        5,
			TeamID:         16,
			FireteamID:     1,
			WeaponRefHash:  e2eRoseItemHash,
			WeaponKills:    12,
			CharacterID:    hunterChar,
			CharacterClass: "Hunter",
			MembershipID:   env.bungie.destinyMemberID,
			MembershipType: env.bungie.membershipType,
			DisplayName:    env.bungie.displayName,
			DisplayCode:    4242,
		},
		{
			ActivityID:     "9900012602",
			ReferenceHash:  e2eJavelin4RefHash,
			Mode:           10,
			Period:         warlockMatchTime,
			Standing:       0,
			Kills:          21,
			Deaths:         5,
			Assists:        3,
			TeamID:         16,
			FireteamID:     1,
			WeaponRefHash:  e2eHawkmoonItemHash,
			WeaponKills:    15,
			CharacterID:    warlockChar,
			CharacterClass: "Warlock",
			MembershipID:   env.bungie.destinyMemberID,
			MembershipType: env.bungie.membershipType,
			DisplayName:    env.bungie.displayName,
			DisplayCode:    4242,
		},
	})
	tick3 := runTick("Tick 3 (commit Hunter -> Warlock comp handover)")
	if tick3.AggregatesAddedTotal != 1 || tick3.ErrorsTotal != 0 || tick3.CompFinalizedCount != 0 {
		t.Fatalf("expected handover with 1 Warlock aggregate, 0 errors, and 0 live comp finalizations, got %+v", tick3)
	}

	rawHunterDone, err := env.client.GetSessionWithResponse(env.ctx, hunterSession.ID)
	hunterDoneResp := requireStatus(t, "GetSession(completed Hunter)", http.StatusOK, rawHunterDone, err)
	completedHunter := requirePayload(t, "GetSession(completed Hunter)", hunterDoneResp.Body, hunterDoneResp.JSON200)
	if completedHunter.CompTracking == nil ||
		completedHunter.CompTracking.End == nil ||
		completedHunter.CompTracking.End.Points != 5920 ||
		completedHunter.CompTracking.PointDelta == nil ||
		*completedHunter.CompTracking.PointDelta != 120 {
		t.Fatalf("expected Hunter finalized at CompRankAtSwap=5920 PointDelta=+120, got %+v", completedHunter.CompTracking)
	}

	rawPending, err := env.client.GetSessionsWithResponse(env.ctx, &api.GetSessionsParams{
		UserID: new(userID),
		Status: new(api.GetSessionsParamsStatusSessionRequestPending),
		Count:  10,
		Page:   0,
	})
	pendingResp := requireStatus(t, "GetSessions(pending Warlock)", http.StatusOK, rawPending, err)
	pending := requirePayload(t, "GetSessions(pending Warlock)", pendingResp.Body, pendingResp.JSON200)
	if len(*pending) != 1 || (*pending)[0].CharacterID != warlockChar {
		t.Fatalf("expected single active session on Warlock, got %+v", *pending)
	}
	warlockSession := (*pending)[0]
	if warlockSession.CompTracking == nil ||
		!warlockSession.CompTracking.Enabled ||
		warlockSession.CompTracking.Start == nil ||
		warlockSession.CompTracking.Start.Points != 5920 {
		t.Fatalf("expected Warlock comp tracking seeded at Start=5920, got %+v", warlockSession.CompTracking)
	}

	// Complete Warlock session and wait for async comp finalization at live 5980 (+60),
	// verifying total across S1+S2 = +180 == 5980-5800.
	rawComplete, err := env.client.CompleteSessionWithResponse(env.ctx, warlockSession.ID, &api.CompleteSessionParams{
		XUserID:       userID,
		XMembershipID: env.bungie.destinyMemberID,
	}, api.CompleteSessionJSONRequestBody{
		CharacterID: warlockChar,
		CompletedAt: new(time.Now().UTC().Format(time.RFC3339)),
	})
	completeResp := requireStatus(t, "CompleteSession(Warlock)", http.StatusOK, rawComplete, err)
	completedWarlock := requirePayload(t, "CompleteSession(Warlock)", completeResp.Body, completeResp.JSON200)
	if completedWarlock.Status == nil || *completedWarlock.Status != api.SessionComplete {
		t.Fatalf("expected Warlock session completed, got %+v", completedWarlock)
	}

	finalizeDeadline := time.Now().Add(2 * time.Second)
	for {
		rawWarlockDone, getErr := env.client.GetSessionWithResponse(env.ctx, warlockSession.ID)
		warlockDoneResp := requireStatus(t, "GetSession(completed Warlock)", http.StatusOK, rawWarlockDone, getErr)
		completedWarlock = requirePayload(t, "GetSession(completed Warlock)", warlockDoneResp.Body, warlockDoneResp.JSON200)
		if completedWarlock.CompTracking != nil && completedWarlock.CompTracking.End != nil {
			break
		}
		if time.Now().After(finalizeDeadline) {
			t.Fatalf("timed out waiting for async comp finalization on Warlock session %s: %+v", warlockSession.ID, completedWarlock.CompTracking)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if completedWarlock.CompTracking.End.Points != 5980 ||
		completedWarlock.CompTracking.PointDelta == nil ||
		*completedWarlock.CompTracking.PointDelta != 60 {
		t.Fatalf("expected Warlock finalized at 5980 PointDelta=+60, got %+v", completedWarlock.CompTracking)
	}

	tick4 := runTick("Tick 4 (verify Hunter not overwritten)")
	if tick4.ErrorsTotal != 0 || tick4.CompFinalizedCount != 0 {
		t.Fatalf("expected 0 errors and 0 re-finalizations on tick 4, got %+v", tick4)
	}

	rawHunterCheck, err := env.client.GetSessionWithResponse(env.ctx, hunterSession.ID)
	hunterCheckResp := requireStatus(t, "GetSession(re-check completed Hunter)", http.StatusOK, rawHunterCheck, err)
	recheckedHunter := requirePayload(t, "GetSession(re-check completed Hunter)", hunterCheckResp.Body, hunterCheckResp.JSON200)
	if recheckedHunter.CompTracking == nil ||
		recheckedHunter.CompTracking.End == nil ||
		recheckedHunter.CompTracking.End.Points != 5920 ||
		recheckedHunter.CompTracking.PointDelta == nil ||
		*recheckedHunter.CompTracking.PointDelta != 120 {
		t.Fatalf("expected Hunter to remain finalized at 5920 PointDelta=+120, got %+v", recheckedHunter.CompTracking)
	}
}
