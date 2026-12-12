package main

import (
	"net/http"
	"oneTrick/api"
	"oneTrick/core/domain"
	"testing"
	"time"
)

func TestE2E_EquippedBuild(t *testing.T) {
	t.Parallel()
	env := newE2EEnv(t)
	env.seedManifest()
	const ownerID = "equipped-build-owner"
	characterID := env.bungie.characterID
	env.seedUser(e2eSeedUser{
		ID: ownerID, MemberID: env.bungie.bungieMemberID, PrimaryMembershipID: env.bungie.destinyMemberID,
		Characters: []domain.Character{{ID: characterID, Class: "Hunter"}},
	})
	ownerToken := withBearer(env.bungie.accessToken)

	raw, err := env.client.GetEquippedBuildWithResponse(env.ctx, ownerID, characterID)
	requireStatus(t, "unauthenticated build", http.StatusUnauthorized, raw, err)
	raw, err = env.client.GetEquippedBuildWithResponse(env.ctx, "another-owner", characterID, ownerToken)
	requireStatus(t, "another owner's build", http.StatusForbidden, raw, err)

	raw, err = env.client.GetEquippedBuildWithResponse(env.ctx, ownerID, characterID, ownerToken)
	resp := requireStatus(t, "build with no tracking history", http.StatusOK, raw, err)
	build := requirePayload(t, "equipped build", resp.Body, resp.JSON200)
	if characterCalls, profileCalls, itemCalls := env.bungie.equippedCharacterCalls.Load(), env.bungie.profileCalls.Load(), env.bungie.itemCalls.Load(); characterCalls != 1 || profileCalls != 0 || itemCalls != 0 {
		t.Fatalf("expected a single GetCharacter read, got character=%d profile=%d item=%d", characterCalls, profileCalls, itemCalls)
	}
	if build.MatchedSnapshotID != nil || build.CheckedAt.IsZero() || resp.HTTPResponse.Header.Get("Cache-Control") != "private, no-store" {
		t.Fatalf("unexpected unmatched build %+v", build)
	}
	if len(build.Weapons) != 3 || build.Weapons[0].Name != "Rose" ||
		build.Subclass == nil || build.Subclass.ItemHash != e2eNightstalkerHash ||
		len(build.ExoticArmor) != 1 || build.ExoticArmor[0].ItemHash != e2eStompeesItemHash {
		t.Fatalf("unexpected equipment %+v", build)
	}
	snapshots, err := env.snapshots.ListByCharacter(env.ctx, ownerID, characterID)
	if err != nil || len(snapshots) != 0 {
		t.Fatalf("opening Home wrote snapshots: %v, %v", snapshots, err)
	}

	rawStart, err := env.client.StartSessionWithResponse(env.ctx, &api.StartSessionParams{
		XUserID: ownerID, XMembershipID: env.bungie.destinyMemberID,
	}, api.StartSessionJSONRequestBody{UserID: ownerID, CharacterID: characterID}, ownerToken)
	created := requireStatus(t, "start session", http.StatusCreated, rawStart, err)
	session := requirePayload(t, "start session", created.Body, created.JSON201)
	started, err := env.sessions.GetWithMeta(env.ctx, session.ID)
	if err != nil || started.LastSnapshotID == "" || started.LastSnapshotHash == "" || started.LastSnapshotRecordedAt.IsZero() {
		t.Fatalf("start response did not record the equipped build: %+v, %v", started, err)
	}
	tracked, err := env.snapshots.Get(env.ctx, started.LastSnapshotID)
	if err != nil || tracked.Hash != started.LastSnapshotHash {
		t.Fatalf("starting snapshot does not match session metadata: %+v, %v", tracked, err)
	}
	exactHash := tracked.Hash

	// A matching hash on another account and one on another character must be ignored.
	for _, snap := range []domain.CharacterSnapshot{
		{ID: "other-owner", UserID: "someone-else", CharacterID: characterID, Hash: exactHash},
		{ID: "other-character", UserID: ownerID, CharacterID: "another-character", Hash: exactHash},
	} {
		if _, err := env.snapshots.Create(env.ctx, snap); err != nil {
			t.Fatal(err)
		}
	}

	raw, err = env.client.GetEquippedBuildWithResponse(env.ctx, ownerID, characterID, ownerToken)
	resp = requireStatus(t, "tracked build match", http.StatusOK, raw, err)
	build = requirePayload(t, "tracked build match", resp.Body, resp.JSON200)
	if build.MatchedSnapshotID == nil || *build.MatchedSnapshotID != tracked.ID {
		t.Fatalf("expected tracked build %q, got %+v", tracked.ID, build)
	}
	history, err := env.snapshots.ListHistoriesInWindow(env.ctx, ownerID, characterID, time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	if err != nil || len(history) != 1 {
		t.Fatalf("expected only the tracked history entry, got %d entries (%v)", len(history), err)
	}
}

func TestE2E_StartSessionStillSucceedsWithoutGear(t *testing.T) {
	t.Parallel()
	env := newE2EEnv(t)
	env.seedManifest()
	const ownerID = "owner-without-equipment"
	characterID := env.bungie.characterID
	env.seedUser(e2eSeedUser{
		ID: ownerID, MemberID: env.bungie.bungieMemberID, PrimaryMembershipID: env.bungie.destinyMemberID,
		Characters: []domain.Character{{ID: characterID, Class: "Hunter"}},
	})
	env.bungie.mu.Lock()
	env.bungie.equipped = nil
	env.bungie.mu.Unlock()

	raw, err := env.client.StartSessionWithResponse(env.ctx, &api.StartSessionParams{
		XUserID: ownerID, XMembershipID: env.bungie.destinyMemberID,
	}, api.StartSessionJSONRequestBody{UserID: ownerID, CharacterID: characterID}, withBearer(env.bungie.accessToken))
	response := requireStatus(t, "start session with unavailable gear", http.StatusCreated, raw, err)
	started := requirePayload(t, "start session with unavailable gear", response.Body, response.JSON201)
	if started.Status == nil || *started.Status != api.SessionPending || env.bungie.profileCalls.Load() != 1 {
		t.Fatalf("unexpected session or capture attempts: %+v, %d", started, env.bungie.profileCalls.Load())
	}
	snapshots, err := env.snapshots.ListByCharacter(env.ctx, ownerID, characterID)
	if err != nil || len(snapshots) != 0 {
		t.Fatalf("unavailable gear produced a snapshot: %+v, %v", snapshots, err)
	}
}
