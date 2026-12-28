package main

import (
	"net/http"
	"oneTrick/api"
	"oneTrick/core/domain"
	"oneTrick/core/gamemode"
	"testing"
	"time"
)

const mergedLoadoutsOwnerID = "merged-owner"

func seedMergedLoadoutsScenario(env *e2eEnv) (primaryID, sourceA1ID, sourceA2ID, dormantPrimaryID string) {
	characterID := env.bungie.characterID
	env.seedUser(e2eSeedUser{
		ID:                  mergedLoadoutsOwnerID,
		MemberID:            env.bungie.bungieMemberID,
		PrimaryMembershipID: env.bungie.destinyMemberID,
		DisplayName:         "Merged Guardian",
		UniqueName:          "Merged Guardian#1234",
		Characters:          []domain.Character{{ID: characterID, Class: "Hunter", Light: 2020}},
	})

	baseTime := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	a1MergedAt := baseTime.Add(2 * time.Hour)
	a2MergedAt := baseTime.Add(6 * time.Hour)
	dormantMergedAt := baseTime.Add(3 * time.Hour)

	primaryID = "merged-primary-b"
	sourceA1ID = "merged-source-a1"
	sourceA2ID = "merged-source-a2"
	dormantPrimaryID = "merged-dormant-b"

	env.seedSnapshot(domain.CharacterSnapshot{
		ID: primaryID, Name: "Primary B", UserID: mergedLoadoutsOwnerID, CharacterID: characterID,
		CreatedAt: baseTime, UpdatedAt: a2MergedAt, MergedFromIDs: []string{sourceA1ID, sourceA2ID},
		Loadout: buildE2ELoadout(characterID,
			"k", "Rose", e2eRoseItemHash,
			"e", "Matador 64", e2eMatadorItemHash,
			"p", "Cataphract GL3", e2eCataphractItemHash,
			"s", "Nightstalker", e2eNightstalkerHash,
			"x", "St0mp-EE5", e2eStompeesItemHash,
		),
		Stats: map[string]domain.ClassStat{"1943323491": {Name: "Recovery", Value: 80}},
	})
	env.seedSnapshot(domain.CharacterSnapshot{
		ID: sourceA1ID, Name: "Source A1", UserID: mergedLoadoutsOwnerID, CharacterID: characterID,
		CreatedAt: baseTime.Add(-time.Hour), UpdatedAt: a1MergedAt,
		MergedIntoID: primaryID, MergedAt: new(a1MergedAt),
		Loadout: buildE2ELoadout(characterID,
			"k", "Rose", e2eRoseItemHash,
			"e", "Matador 64", e2eMatadorItemHash,
			"p", "Cataphract GL3", e2eCataphractItemHash,
			"s", "Nightstalker", e2eNightstalkerHash,
			"x", "St0mp-EE5", e2eStompeesItemHash,
		),
		Stats: map[string]domain.ClassStat{"1943323491": {Name: "Recovery", Value: 100}},
	})
	env.seedSnapshot(domain.CharacterSnapshot{
		ID: sourceA2ID, Name: "Source A2", UserID: mergedLoadoutsOwnerID, CharacterID: characterID,
		CreatedAt: baseTime.Add(-2 * time.Hour), UpdatedAt: a2MergedAt,
		MergedIntoID: primaryID, MergedAt: new(a2MergedAt),
		Loadout: buildE2ELoadout(characterID,
			"k", "Rose", e2eRoseItemHash,
			"e", "Matador 64", e2eMatadorItemHash,
			"p2", "Apex Predator", 1851777734,
			"s", "Nightstalker", e2eNightstalkerHash,
			"x", "St0mp-EE5", e2eStompeesItemHash,
		),
	})
	env.seedSnapshot(domain.CharacterSnapshot{
		ID: dormantPrimaryID, Name: "Dormant Primary", UserID: mergedLoadoutsOwnerID, CharacterID: characterID,
		CreatedAt: baseTime.Add(-3 * time.Hour), UpdatedAt: dormantMergedAt, MergedFromIDs: []string{"merged-dormant-a"},
		Loadout: buildE2ELoadout(characterID,
			"k", "Rose", e2eRoseItemHash,
			"e", "Matador 64", e2eMatadorItemHash,
			"p", "Cataphract GL3", e2eCataphractItemHash,
			"s", "Nightstalker", e2eNightstalkerHash,
			"x", "St0mp-EE5", e2eStompeesItemHash,
		),
	})
	env.seedSnapshot(domain.CharacterSnapshot{
		ID: "merged-dormant-a", Name: "Dormant Source", UserID: mergedLoadoutsOwnerID, CharacterID: characterID,
		CreatedAt: baseTime.Add(-4 * time.Hour), UpdatedAt: dormantMergedAt,
		MergedIntoID: dormantPrimaryID, MergedAt: new(dormantMergedAt),
		Loadout: buildE2ELoadout(characterID,
			"k", "Rose", e2eRoseItemHash,
			"e", "Matador 64", e2eMatadorItemHash,
			"p", "Cataphract GL3", e2eCataphractItemHash,
			"s", "Nightstalker", e2eNightstalkerHash,
			"x", "St0mp-EE5", e2eStompeesItemHash,
		),
	})

	seedMatch := func(id, snapID, origID string, period time.Time, includeSnapshotIDs bool) {
		var snapshotIDs []string
		if includeSnapshotIDs {
			snapshotIDs = []string{snapID}
		}
		env.seedAggregate(domain.Aggregate{
			ID: id, ActivityID: id, CharacterIDs: []string{characterID}, SnapshotIDs: snapshotIDs, CreatedAt: period,
			ActivityDetails: domain.ActivityInfo{EstimatedGameMode: gamemode.Trials, Location: "Javelin-4", Period: period},
			SnapshotLinks: map[string]domain.SnapshotLink{
				characterID: {CharacterID: characterID, SnapshotID: snapID, OriginalSnapshotID: origID, UserID: mergedLoadoutsOwnerID},
			},
			Performance: map[string]domain.Performance{characterID: buildE2EPerformance(10, 5, 2, 0)},
		})
	}

	// Pre-merge rebound match for A1
	seedMatch("agg-a1-pre", primaryID, sourceA1ID, baseTime.Add(time.Hour), true)
	// Post-merge match for A1 (legacy doc missing snapshotIds array)
	seedMatch("agg-a1-post", primaryID, sourceA1ID, baseTime.Add(3*time.Hour), false)
	// Direct match on B between A1.mergedAt and A2.mergedAt
	seedMatch("agg-b-mid", primaryID, "", baseTime.Add(4*time.Hour), true)
	// Two post-merge matches for A2 (including exact boundary period == A2.mergedAt)
	seedMatch("agg-a2-boundary", primaryID, sourceA2ID, a2MergedAt, true)
	seedMatch("agg-a2-post", primaryID, sourceA2ID, baseTime.Add(8*time.Hour), true)
	// Direct match on B after both merges
	seedMatch("agg-b-late", primaryID, "", baseTime.Add(7*time.Hour), true)
	// Dormant group pre-merge only
	seedMatch("agg-dormant-pre", dormantPrimaryID, "merged-dormant-a", baseTime.Add(time.Hour), true)

	return primaryID, sourceA1ID, sourceA2ID, dormantPrimaryID
}

func TestE2E_MergedLoadouts(t *testing.T) {
	t.Parallel()
	env := newE2EEnv(t)
	primaryID, sourceA1ID, sourceA2ID, dormantPrimaryID := seedMergedLoadoutsScenario(env)
	characterID := env.bungie.characterID
	bearer := withBearer("e2e-bearer")

	anon, err := env.client.GetMergedLoadoutsWithResponse(env.ctx, mergedLoadoutsOwnerID, characterID)
	requireStatus(t, "GetMergedLoadouts(anonymous)", http.StatusUnauthorized, anon, err)

	forbidden, err := env.client.GetMergedLoadoutsWithResponse(env.ctx, "other-user", characterID, bearer)
	requireStatus(t, "GetMergedLoadouts(non-owner)", http.StatusForbidden, forbidden, err)

	badChar, err := env.client.GetMergedLoadoutsWithResponse(env.ctx, mergedLoadoutsOwnerID, "garbage", bearer)
	requireStatus(t, "GetMergedLoadouts(invalid char)", http.StatusBadRequest, badChar, err)

	missingChar, err := env.client.GetMergedLoadoutsWithResponse(env.ctx, mergedLoadoutsOwnerID, "100", bearer)
	requireStatus(t, "GetMergedLoadouts(unowned char)", http.StatusNotFound, missingChar, err)

	raw, err := env.client.GetMergedLoadoutsWithResponse(env.ctx, mergedLoadoutsOwnerID, characterID, bearer)
	resp := requireStatus(t, "GetMergedLoadouts(owner)", http.StatusOK, raw, err)
	body := requirePayload(t, "GetMergedLoadouts(owner)", resp.Body, resp.JSON200)
	if cc := resp.HTTPResponse.Header.Get("Cache-Control"); cc != "private, no-store" {
		t.Fatalf("Cache-Control = %q, want private, no-store", cc)
	}
	if len(body.Groups) != 2 {
		t.Fatalf("expected 2 merged groups, got %d: %s", len(body.Groups), resp.Body)
	}

	g0 := body.Groups[0]
	if g0.Primary.ID != primaryID || !g0.HasOutpacingSource || !g0.HasPostMergeActivity ||
		g0.PrimaryLifetimeMatches != 2 || g0.TotalBoundMatches != 6 || len(g0.Sources) != 2 {
		t.Fatalf("unexpected primary group: %s", resp.Body)
	}
	a2, a1 := g0.Sources[0], g0.Sources[1]
	if a2.Snapshot.ID != sourceA2ID || a2.SourcePostMergeMatches != 2 || a2.PrimaryPostMergeMatches != 1 || !a2.OutpacingPrimary || a2.PowerWeaponMatch {
		t.Fatalf("unexpected A2 source: %s", resp.Body)
	}
	if a1.Snapshot.ID != sourceA1ID || a1.SourcePostMergeMatches != 1 || a1.PrimaryPostMergeMatches != 2 || a1.OutpacingPrimary || a1.SourceLifetimeMatches != 2 || !a1.PowerWeaponMatch {
		t.Fatalf("unexpected A1 source: %s", resp.Body)
	}
	if a1.StatDiffs == nil || (*a1.StatDiffs)["Recovery"] != 20 {
		t.Fatalf("expected Recovery +20 stat diff on A1, got %+v", a1.StatDiffs)
	}

	g1 := body.Groups[1]
	if g1.Primary.ID != dormantPrimaryID || g1.HasPostMergeActivity || g1.HasOutpacingSource || g1.Sources[0].SourcePostMergeMatches != 0 {
		t.Fatalf("unexpected dormant group: %s", resp.Body)
	}

	snapsRaw, err := env.client.GetSnapshotsWithResponse(env.ctx, &api.GetSnapshotsParams{
		UserID:      mergedLoadoutsOwnerID,
		CharacterID: characterID,
	})
	snapsResp := requireStatus(t, "GetSnapshots(mergedGroupCount)", http.StatusOK, snapsRaw, err)
	snapsBody := requirePayload(t, "GetSnapshots(mergedGroupCount)", snapsResp.Body, snapsResp.JSON200)
	if snapsBody.MergedGroupCount == nil || *snapsBody.MergedGroupCount != 2 {
		t.Fatalf("mergedGroupCount = %v, want 2 (body: %s)", snapsBody.MergedGroupCount, snapsResp.Body)
	}
	t.Logf("E2E GetMergedLoadouts verified: groups=%d a2_outpacing=%v a1_src=%d/%d mergedGroupCount=%d",
		len(body.Groups), a2.OutpacingPrimary, a1.SourcePostMergeMatches, a1.PrimaryPostMergeMatches, *snapsBody.MergedGroupCount)
}
