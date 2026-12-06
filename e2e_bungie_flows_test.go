package main

import (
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
	seedE2EManifest(t, env.ctx, env.db)

	// 1. Invalid OAuth code -> 401
	badLogin, err := env.client.LoginWithResponse(env.ctx, api.LoginJSONRequestBody{
		Code: "bad-oauth-code",
	})
	if err != nil || badLogin.StatusCode() != http.StatusUnauthorized {
		t.Fatalf("expected 401 for bad OAuth code, got err=%v status=%d body=%s", err, badLogin.StatusCode(), string(badLogin.Body))
	}

	// 2. Valid OAuth login -> exchanges code, fetches memberships + characters, provisions Firestore user
	loginResp, err := env.client.LoginWithResponse(env.ctx, api.LoginJSONRequestBody{
		Code: env.bungie.validAuthCode,
	})
	if err != nil || loginResp.StatusCode() != http.StatusOK || loginResp.JSON200 == nil {
		t.Fatalf("Login failed: err=%v status=%d body=%s", err, loginResp.StatusCode(), string(loginResp.Body))
	}
	if loginResp.JSON200.AccessToken != env.bungie.accessToken {
		t.Fatalf("unexpected access token: %+v", loginResp.JSON200)
	}
	userID := loginResp.JSON200.Id
	if userID == "" || loginResp.JSON200.PrimaryMembershipId != env.bungie.destinyMemberID {
		t.Fatalf("unexpected login response: %+v", loginResp.JSON200)
	}

	// 3. Provisioned user is persisted in Firestore with manifest-hydrated characters
	getUserResp, err := env.client.GetUserWithResponse(env.ctx, userID)
	if err != nil || getUserResp.StatusCode() != http.StatusOK || getUserResp.JSON200 == nil {
		t.Fatalf("GetUser after login failed: err=%v status=%d", err, getUserResp.StatusCode())
	}
	if getUserResp.JSON200.DisplayName != env.bungie.displayName ||
		getUserResp.JSON200.UniqueName != env.bungie.uniqueName ||
		getUserResp.JSON200.MembershipId != env.bungie.destinyMemberID {
		t.Fatalf("unexpected persisted profile: %+v", getUserResp.JSON200)
	}
	if len(getUserResp.JSON200.Characters) != 1 || getUserResp.JSON200.Characters[0].Class != "Hunter" || getUserResp.JSON200.Characters[0].CurrentTitle != "Flawless" {
		t.Fatalf("expected hydrated Hunter/Flawless character from manifest, got %+v", getUserResp.JSON200.Characters)
	}

	// 4. Refresh token rotates access & refresh tokens
	refreshResp, err := env.client.RefreshTokenWithResponse(env.ctx, api.RefreshTokenJSONRequestBody{
		Code: loginResp.JSON200.RefreshToken,
	})
	if err != nil || refreshResp.StatusCode() != http.StatusOK || refreshResp.JSON200 == nil {
		t.Fatalf("RefreshToken failed: err=%v status=%d body=%s", err, refreshResp.StatusCode(), string(refreshResp.Body))
	}
	if refreshResp.JSON200.AccessToken != env.bungie.accessToken+"-refreshed" {
		t.Fatalf("unexpected refreshed access token: %+v", refreshResp.JSON200)
	}
}

func TestE2E_LiveSnapshotAndActivityFlows(t *testing.T) {
	t.Parallel()
	env := newE2EEnv(t)
	seedE2EManifest(t, env.ctx, env.db)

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
	env.bungie.activities = []fakeBungieActivity{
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
	}

	// 1. Create live snapshot from fake Bungie equipment + Firestore manifest hydration
	createResp, err := env.client.CreateSnapshotWithResponse(env.ctx, &api.CreateSnapshotParams{
		XUserID:       userID,
		XMembershipID: env.bungie.destinyMemberID,
	}, api.CreateSnapshotJSONRequestBody{
		CharacterID: charID,
	})
	if err != nil || createResp.StatusCode() != http.StatusCreated || createResp.JSON201 == nil {
		t.Fatalf("CreateSnapshot failed: err=%v status=%d body=%s", err, createResp.StatusCode(), string(createResp.Body))
	}
	snap := createResp.JSON201
	if snap.ID == "" || snap.Hash == "" {
		t.Fatalf("expected persisted snapshot ID and hash, got %+v", snap)
	}
	kinetic, ok := snap.Loadout[inventory.KineticKey]
	if !ok || kinetic.Name != "Rose" {
		t.Fatalf("expected hydrated Kinetic weapon 'Rose' under bucket %s, got %+v", inventory.KineticKey, snap.Loadout)
	}

	// 2. Repeating CreateSnapshot with identical equipped loadout deduplicates to the same snapshot ID
	dupResp, err := env.client.CreateSnapshotWithResponse(env.ctx, &api.CreateSnapshotParams{
		XUserID:       userID,
		XMembershipID: env.bungie.destinyMemberID,
	}, api.CreateSnapshotJSONRequestBody{
		CharacterID: charID,
	})
	if err != nil || dupResp.StatusCode() != http.StatusCreated || dupResp.JSON201 == nil {
		t.Fatalf("duplicate CreateSnapshot failed: err=%v status=%d", err, dupResp.StatusCode())
	}
	if dupResp.JSON201.ID != snap.ID {
		t.Fatalf("expected identical loadout to deduplicate to %s, got %s", snap.ID, dupResp.JSON201.ID)
	}

	// 3. GET /activities reads live history from fake Bungie & hydrates map/mode from manifest
	actsResp, err := env.client.GetActivitiesWithResponse(env.ctx, &api.GetActivitiesParams{
		XUserID:       userID,
		XMembershipID: env.bungie.destinyMemberID,
		CharacterID:   charID,
		Count:         10,
		Page:          0,
	})
	if err != nil || actsResp.StatusCode() != http.StatusOK || actsResp.JSON200 == nil {
		t.Fatalf("GetActivities failed: err=%v status=%d body=%s", err, actsResp.StatusCode(), string(actsResp.Body))
	}
	if len(*actsResp.JSON200) != 1 || (*actsResp.JSON200)[0].Activity.InstanceID != activityID {
		t.Fatalf("unexpected activity history: %+v", *actsResp.JSON200)
	}
	if (*actsResp.JSON200)[0].Activity.Location != "Javelin-4" {
		t.Fatalf("expected manifest-hydrated location 'Javelin-4', got %q", (*actsResp.JSON200)[0].Activity.Location)
	}

	// 4. GET /activities/{activityId} fetches PGCR & hydrates map/participants from manifest
	pgcrResp, err := env.client.GetActivityWithResponse(env.ctx, activityID, &api.GetActivityParams{
		CharacterID: new(charID),
	})
	if err != nil || pgcrResp.StatusCode() != http.StatusOK || pgcrResp.JSON200 == nil {
		t.Fatalf("GetActivity(PGCR) failed: err=%v status=%d body=%s", err, pgcrResp.StatusCode(), string(pgcrResp.Body))
	}
	if pgcrResp.JSON200.Activity.Location != "Javelin-4" || len(pgcrResp.JSON200.Participants) != 1 {
		t.Fatalf("unexpected PGCR response: location=%q participants=%d", pgcrResp.JSON200.Activity.Location, len(pgcrResp.JSON200.Participants))
	}
}

func TestE2E_LiveFireteamAndCompSessionTickFlow(t *testing.T) {
	t.Parallel()
	env := newE2EEnv(t)
	seedE2EManifest(t, env.ctx, env.db)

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
	env.bungie.partyMembers = []string{env.bungie.destinyMemberID, teammateMemID}

	// 1. GET /fireteam reads live party from fake Bungie & enriches registered teammate from Firestore
	ftResp, err := env.client.GetFireteamWithResponse(
		env.ctx,
		&api.GetFireteamParams{
			XUserID:       actorID,
			XMembershipID: env.bungie.destinyMemberID,
		},
		withBearer("e2e-bearer"),
	)
	if err != nil || ftResp.StatusCode() != http.StatusOK || ftResp.JSON200 == nil {
		t.Fatalf("GetFireteam failed: err=%v status=%d body=%s", err, ftResp.StatusCode(), string(ftResp.Body))
	}
	ftByID := make(map[string]string, len(*ftResp.JSON200))
	for _, member := range *ftResp.JSON200 {
		ftByID[member.ID] = member.MembershipID
	}
	if len(ftByID) != 2 || ftByID[actorID] != env.bungie.destinyMemberID || ftByID[teammateID] != teammateMemID {
		t.Fatalf("expected actor %s and registered teammate %s in fireteam response, got %+v", actorID, teammateID, *ftResp.JSON200)
	}

	// 2. Start Comp-tracked session -> snapshots starting Competitive rank via fake Bungie + manifest
	startResp, err := env.client.StartSessionWithResponse(env.ctx, &api.StartSessionParams{
		XUserID:       actorID,
		XMembershipID: env.bungie.destinyMemberID,
	}, api.StartSessionJSONRequestBody{
		UserID:      actorID,
		CharacterID: actorCharID,
		TrackComp:   new(true),
	})
	if err != nil || startResp.StatusCode() != http.StatusCreated || startResp.JSON201 == nil {
		t.Fatalf("StartSession(trackComp=true) failed: err=%v status=%d body=%s", err, startResp.StatusCode(), string(startResp.Body))
	}
	ses := startResp.JSON201
	if ses.CompTracking == nil || !ses.CompTracking.Enabled || ses.CompTracking.Start == nil || ses.CompTracking.Start.Points != 5800 || ses.CompTracking.Start.DivisionName == nil || *ses.CompTracking.Start.DivisionName != "Platinum III" {
		t.Fatalf("expected starting comp rank Platinum III (5800), got %+v", ses.CompTracking)
	}

	// 3. Simulate a match finishing after the session started and run a REAL (non-dry-run) session tick!
	env.bungie.activities = []fakeBungieActivity{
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
	}

	tickResp, err := env.client.RunSessionTickWithResponse(env.ctx, nil, api.RunSessionTickJSONRequestBody{
		DryRun:   new(false),
		SkipSave: new(false),
	}, withInternalKey(e2eInternalAPIKey))
	if err != nil || tickResp.StatusCode() != http.StatusOK || tickResp.JSON200 == nil {
		t.Fatalf("RunSessionTick failed: err=%v status=%d body=%s", err, tickResp.StatusCode(), string(tickResp.Body))
	}
	if tickResp.JSON200.AggregatesAddedTotal != 1 {
		t.Fatalf("expected 1 aggregate added during tick, got %+v", tickResp.JSON200)
	}

	// 4. Verify the tick ingested the match, created a live snapshot, and linked the aggregate to the session!
	sesAggs, err := env.client.GetSessionAggregatesWithResponse(env.ctx, ses.ID)
	if err != nil || sesAggs.StatusCode() != http.StatusOK || sesAggs.JSON200 == nil {
		t.Fatalf("GetSessionAggregates after tick failed: err=%v status=%d", err, sesAggs.StatusCode())
	}
	if len(sesAggs.JSON200.Aggregates) != 1 || sesAggs.JSON200.Aggregates[0].ActivityID != tickActivityID {
		t.Fatalf("expected 1 ingested aggregate %s after tick, got %+v", tickActivityID, sesAggs.JSON200.Aggregates)
	}
	if len(sesAggs.JSON200.Snapshots) != 1 {
		t.Fatalf("expected live snapshot created & hydrated during tick, got %d", len(sesAggs.JSON200.Snapshots))
	}
}
