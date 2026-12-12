package main

import (
	"errors"
	"net/http"
	"oneTrick/api"
	"oneTrick/core/domain"
	"oneTrick/core/goal"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestE2ERollingGoals(t *testing.T) {
	e := newE2EEnv(t)
	e.seedManifest()
	fb := e.bungie
	key := goal.Key{UserID: "rolling-goal-owner", CharacterID: fb.characterID}
	e.seedUser(e2eSeedUser{
		ID: key.UserID, MemberID: fb.bungieMemberID, PrimaryMembershipID: fb.destinyMemberID,
		DisplayName: fb.displayName, UniqueName: fb.uniqueName,
		Characters: []domain.Character{{ID: key.CharacterID, Class: "Hunter"}},
	})
	bearer := withBearer(fb.accessToken)
	missingBearer, err := e.client.ListCharacterGoalsWithResponse(e.ctx, key.UserID, key.CharacterID)
	requireStatus(t, "anonymous goal listing", http.StatusUnauthorized, missingBearer, err)
	otherOwner, err := e.client.ListCharacterGoalsWithResponse(e.ctx, "another-owner", key.CharacterID, bearer)
	requireStatus(t, "another user's goal listing", http.StatusForbidden, otherOwner, err)
	unknown, err := e.client.ListCharacterGoalsWithResponse(e.ctx, key.UserID, "123", bearer)
	requireStatus(t, "unknown goal character", http.StatusNotFound, unknown, err)

	list := func() *api.CharacterGoals {
		t.Helper()
		response, err := e.client.ListCharacterGoalsWithResponse(e.ctx, key.UserID, key.CharacterID, bearer)
		requireStatus(t, "list goals", http.StatusOK, response, err)
		if response.HTTPResponse.Header.Get("Cache-Control") != "private, no-store" {
			t.Fatal("owner-only goals are missing private cache controls")
		}
		return requirePayload(t, "list goals", response.Body, response.JSON200)
	}
	if empty := list(); !empty.NeedsTrackedMatches || len(empty.Suggestions) != 0 {
		t.Fatalf("cold owner did not get an empty goal state: %+v", empty)
	}

	now := time.Now().UTC()
	fb.setActivities([]fakeBungieActivity{
		{ActivityID: "701", Mode: 10, Period: now.Add(-48 * time.Hour), Kills: 12, Deaths: 6, Standing: 0},
		{ActivityID: "700", Mode: 10, Period: now.Add(-72 * time.Hour), Kills: 8, Deaths: 4, Standing: 1},
	})
	cached, err := e.client.GetCharacterBaselineWithResponse(e.ctx, key.UserID, key.CharacterID, &api.GetCharacterBaselineParams{}, bearer)
	requireStatus(t, "cache recent Crucible baseline", http.StatusOK, cached, err)
	overview := list()
	if overview.NeedsTrackedMatches || len(overview.Suggestions) != 2 ||
		overview.Suggestions[0].Target != 2.1 || overview.Suggestions[1].Target != .55 {
		t.Fatalf("unexpected cached-baseline suggestions: %+v", overview)
	}
	system := api.PlayerGoalSource(goal.System)
	invalid, err := e.client.CreateCharacterGoalWithResponse(e.ctx, key.UserID, key.CharacterID,
		api.CreateCharacterGoalJSONRequestBody{Type: api.PlayerGoalType(goal.RollingWinRate), Source: &system, Target: new(.99)}, bearer)
	requireStatus(t, "override of system target", http.StatusBadRequest, invalid, err)
	adopted, err := e.client.CreateCharacterGoalWithResponse(e.ctx, key.UserID, key.CharacterID,
		api.CreateCharacterGoalJSONRequestBody{Type: api.PlayerGoalType(goal.RollingKD), Source: &system}, bearer)
	requireStatus(t, "adopt starter K/D goal", http.StatusCreated, adopted, err)
	adoptedGoal := requirePayload(t, "adopt starter", adopted.Body, adopted.JSON201)
	if adoptedGoal.Target != 2.1 || adoptedGoal.Window != goal.DefaultWindow || adoptedGoal.Source != system ||
		adoptedGoal.BaselineValue == nil || *adoptedGoal.BaselineValue != 2 {
		t.Fatalf("unexpected persisted starter goal: %+v", adoptedGoal)
	}

	seedGoalMatch(e, key, "801", now.Add(-time.Hour), "previous-session", 8, 4, 0, false)
	seedGoalMatch(e, key, "802", now.Add(-20*time.Minute), "", 0, 20, 1, false)
	seedGoalMatch(e, key, "803", now.Add(-10*time.Minute), "private-session", 0, 20, 1, true)

	custom, err := e.client.CreateCharacterGoalWithResponse(e.ctx, key.UserID, key.CharacterID,
		api.CreateCharacterGoalJSONRequestBody{Type: api.PlayerGoalType(goal.RollingWinRate), Target: new(.9), Window: new(2)}, bearer)
	requireStatus(t, "create rolling win-rate goal", http.StatusCreated, custom, err)
	customGoal := requirePayload(t, "create rolling win-rate goal", custom.Body, custom.JSON201)
	if customGoal.BaselineValue == nil || *customGoal.BaselineValue != .5 ||
		customGoal.Progress.MatchesPlayed != 1 || customGoal.Progress.Value == nil || *customGoal.Progress.Value != 1 ||
		customGoal.Status != api.PlayerGoalStatus(goal.Active) {
		t.Fatalf("invalid or untracked games reached the rolling window: %+v", customGoal)
	}

	fb.mu.RLock()
	historyCalls := 0
	for path, count := range fb.requests {
		if strings.HasSuffix(path, "/Stats/Activities/") {
			historyCalls += count
		}
	}
	fb.mu.RUnlock()
	if historyCalls != 1 {
		t.Fatalf("goal reads or writes made extra Bungie activity history calls: %d", historyCalls)
	}

	e.seedSession(domain.Session{
		UserID: key.UserID, CharacterID: key.CharacterID, Status: domain.SessionStatusPending,
		StartedAt: now,
	})
	// The fixture serializes activity dates at second precision.
	time.Sleep(time.Until(customGoal.CreatedAt.Truncate(time.Second).Add(time.Second)))
	fb.setActivities([]fakeBungieActivity{{
		ActivityID: "901", ReferenceHash: e2eJavelin4RefHash, Mode: 10, Period: time.Now().UTC(),
		Kills: 12, Deaths: 4, Assists: 2, Standing: 0,
		TeamID: 16, FireteamID: 1, WeaponRefHash: e2eRoseItemHash, WeaponKills: 9,
		CharacterID: key.CharacterID, CharacterClass: "Hunter", MembershipID: fb.destinyMemberID,
		MembershipType: fb.membershipType, DisplayName: fb.displayName, DisplayCode: 4242,
	}})
	tick, err := e.client.RunSessionTickWithResponse(e.ctx, nil, api.RunSessionTickJSONRequestBody{DryRun: new(false)}, withInternalKey(e2eInternalAPIKey))
	requireStatus(t, "track qualifying win", http.StatusOK, tick, err)
	tickResult := requirePayload(t, "track qualifying win", tick.Body, tick.JSON200)
	if tickResult.AggregatesAddedTotal != 1 {
		t.Fatalf("tick failed to save the new match: %+v", tickResult)
	}

	// Read directly from storage so a Goals GET cannot be responsible for the transition.
	stored, err := e.goals.List(e.ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	var completed goal.Goal
	for _, item := range stored {
		if item.ID == customGoal.ID {
			completed = item
		}
	}
	if completed.Status != goal.Completed || completed.CompletedAt.IsZero() ||
		completed.Progress.MatchesPlayed != 2 || completed.Progress.Value != 1 {
		t.Fatalf("tick did not record completion across tracked sessions: %+v", completed)
	}

	seedGoalMatch(e, key, "902", time.Now().UTC(), "next-session", 0, 10, 1, false)
	for _, item := range list().Goals {
		if item.ID == completed.ID && (item.Progress.Value == nil || *item.Progress.Value != 1) {
			t.Fatalf("completed goal lost its frozen progress: %+v", item)
		}
	}
	badTarget, err := e.client.UpdateCharacterGoalWithResponse(e.ctx, key.UserID, key.CharacterID, adoptedGoal.ID,
		api.UpdateCharacterGoalJSONRequestBody{Target: new(-1.0)}, bearer)
	requireStatus(t, "invalid target edit", http.StatusBadRequest, badTarget, err)
	updated, err := e.client.UpdateCharacterGoalWithResponse(e.ctx, key.UserID, key.CharacterID, adoptedGoal.ID,
		api.UpdateCharacterGoalJSONRequestBody{Target: new(2.4)}, bearer)
	requireStatus(t, "edit an active target", http.StatusNoContent, updated, err)
	stale, err := e.goals.Complete(e.ctx, key, []goal.Completion{{
		ID: adoptedGoal.ID, Revision: 1, CompletedAt: time.Now(),
		Progress: goal.Progress{MatchesPlayed: 20, Value: 2.3, HasValue: true},
	}})
	if err != nil || len(stale) != 1 || stale[0].Status != goal.Active || stale[0].Target != 2.4 {
		t.Fatalf("stale evaluation changed the edited goal: %+v, %v", stale, err)
	}
	archived, err := e.client.UpdateCharacterGoalWithResponse(e.ctx, key.UserID, key.CharacterID, adoptedGoal.ID,
		api.UpdateCharacterGoalJSONRequestBody{Status: new(api.UpdatePlayerGoalStatus(goal.Abandoned))}, bearer)
	requireStatus(t, "abandon an active goal", http.StatusNoContent, archived, err)
	closed, err := e.client.UpdateCharacterGoalWithResponse(e.ctx, key.UserID, key.CharacterID, adoptedGoal.ID,
		api.UpdateCharacterGoalJSONRequestBody{Target: new(2.2)}, bearer)
	requireStatus(t, "edit an abandoned goal", http.StatusConflict, closed, err)
	anonymousDelete, err := e.client.DeleteCharacterGoalWithResponse(e.ctx, key.UserID, key.CharacterID, adoptedGoal.ID)
	requireStatus(t, "anonymous goal deletion", http.StatusUnauthorized, anonymousDelete, err)
	deleted, err := e.client.DeleteCharacterGoalWithResponse(e.ctx, key.UserID, key.CharacterID, adoptedGoal.ID, bearer)
	requireStatus(t, "delete a goal", http.StatusNoContent, deleted, err)
	retry, err := e.client.DeleteCharacterGoalWithResponse(e.ctx, key.UserID, key.CharacterID, adoptedGoal.ID, bearer)
	requireStatus(t, "delete nonexistent goal", http.StatusNotFound, retry, err)
}

func TestE2EGoalCapUnderConcurrentCreates(t *testing.T) {
	e := newE2EEnv(t)
	key := goal.Key{UserID: "concurrent-goal-owner", CharacterID: e.bungie.characterID}
	result := make(chan error, goal.MaxActiveGoals+1)
	var workers sync.WaitGroup
	for range cap(result) {
		workers.Go(func() {
			_, err := e.goals.Create(t.Context(), key, goal.Goal{
				Type: goal.RollingKD, Target: 2, Window: goal.DefaultWindow, Source: goal.User,
				Status: goal.Active, CreatedAt: time.Now(), UpdatedAt: time.Now(), Revision: 1,
			})
			result <- err
		})
	}
	workers.Wait()
	close(result)
	var created, capped int
	for err := range result {
		switch {
		case err == nil:
			created++
		case errors.Is(err, goal.ErrActiveLimit):
			capped++
		default:
			t.Fatal(err)
		}
	}
	if created != goal.MaxActiveGoals || capped != 1 {
		t.Fatalf("created %d and capped %d concurrent goals", created, capped)
	}
}

func seedGoalMatch(e *e2eEnv, key goal.Key, id string, playedAt time.Time, sessionID string, kills, deaths, standing float64, private bool) {
	e.t.Helper()
	e.seedAggregate(domain.Aggregate{
		ID: id, ActivityID: id,
		ActivityDetails: domain.ActivityInfo{InstanceID: id, Period: playedAt, IsPrivate: private, HasIsPrivate: true},
		CharacterIDs:    []string{key.CharacterID},
		SnapshotLinks: map[string]domain.SnapshotLink{
			key.CharacterID: {CharacterID: key.CharacterID, SessionID: sessionID, UserID: key.UserID},
		},
		Performance: map[string]domain.Performance{
			key.CharacterID: {PlayerStats: domain.PlayerStats{
				Kills:    domain.StatValuePair{Present: true, Value: kills},
				Deaths:   domain.StatValuePair{Present: true, Value: deaths},
				Standing: domain.StatValuePair{Present: true, Value: standing},
			}},
		},
	})
}
