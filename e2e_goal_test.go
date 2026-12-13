package main

import (
	"errors"
	"net/http"
	"oneTrick/api"
	"oneTrick/core/domain"
	"oneTrick/core/goal"
	"strconv"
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

	seedGoalMatch(e, key, "801", now.Add(-time.Hour), "previous-session", 8, 4, 0, domain.ActivityInfo{Mode: "Iron Banner Control", Activity: "Iron Banner", IsPrivate: true, HasIsPrivate: true})
	seedGoalMatch(e, key, "802", now.Add(-20*time.Minute), "", 0, 20, 1, domain.ActivityInfo{})
	seedGoalMatch(e, key, "803", now.Add(-10*time.Minute), "private-session", 0, 20, 1, domain.ActivityInfo{IsPrivate: true, HasIsPrivate: true})

	seedGoalMatch(e, key, "804", now.Add(-5*time.Minute), "legacy-private-session", 0, 20, 1, domain.ActivityInfo{Mode: "Private Matches Control"})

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

	seedGoalMatch(e, key, "902", time.Now().UTC(), "next-session", 0, 10, 1, domain.ActivityInfo{})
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
	seedGoalMatch(e, key, "903", time.Now().UTC(), "next-session", 0, 10, 1, domain.ActivityInfo{})
	checkpoint, err := e.goals.PendingMatches(e.ctx, key)
	if err != nil || checkpoint.From.IsZero() {
		t.Fatalf("pending matches = %+v, %v", checkpoint, err)
	}
	seedGoalMatch(e, key, "904", time.Now().UTC(), "next-session", 0, 10, 1, domain.ActivityInfo{})
	if _, err := e.goals.ApplyMatchCheckpoint(e.ctx, key, checkpoint, nil); err != nil {
		t.Fatal(err)
	}
	pending, err := e.goals.PendingMatches(e.ctx, key)
	if err != nil || !pending.From.Equal(checkpoint.From) || pending.Version.Equal(checkpoint.Version) {
		t.Fatalf("stale evaluation cleared concurrently saved work: %+v, %v", pending, err)
	}
	stale, err := e.goals.ApplyMatchCheckpoint(e.ctx, key, pending, []goal.Completion{{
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

func TestE2EStarterGoalUsesTrackedWindowWithoutAnActiveGoal(t *testing.T) {
	e := newE2EEnv(t)
	fb := e.bungie
	key := goal.Key{UserID: "starter-window-owner", CharacterID: fb.characterID}
	e.seedUser(e2eSeedUser{
		ID: key.UserID, MemberID: fb.bungieMemberID, PrimaryMembershipID: fb.destinyMemberID,
		DisplayName: fb.displayName, UniqueName: fb.uniqueName,
		Characters: []domain.Character{{ID: key.CharacterID, Class: "Hunter"}},
	})
	now := time.Now().UTC()
	fb.setActivities([]fakeBungieActivity{
		{ActivityID: "701", Mode: 10, Period: now.Add(-48 * time.Hour), Kills: 12, Deaths: 6, Standing: 0},
		{ActivityID: "700", Mode: 10, Period: now.Add(-72 * time.Hour), Kills: 8, Deaths: 4, Standing: 1},
	})
	bearer := withBearer(fb.accessToken)
	cached, err := e.client.GetCharacterBaselineWithResponse(e.ctx, key.UserID, key.CharacterID, &api.GetCharacterBaselineParams{}, bearer)
	requireStatus(t, "cache recent Crucible baseline", http.StatusOK, cached, err)
	for i := range goal.DefaultWindow {
		standing := 1.0
		if i < 12 {
			standing = 0
		}
		seedGoalMatch(e, key, strconv.Itoa(1000+i), now.Add(-time.Hour-time.Duration(i)*time.Minute),
			"tracked-session", 3, 4, standing, domain.ActivityInfo{Mode: "Control"})
	}
	response, err := e.client.ListCharacterGoalsWithResponse(e.ctx, key.UserID, key.CharacterID, bearer)
	requireStatus(t, "list starters with no active goal", http.StatusOK, response, err)
	overview := requirePayload(t, "list starters", response.Body, response.JSON200)
	if len(overview.Goals) != 0 || overview.NeedsTrackedMatches || len(overview.Suggestions) != 2 ||
		overview.Suggestions[0].Target != .85 || overview.Suggestions[1].Target != .65 {
		t.Fatalf("starters should use the tracked window: %+v", overview)
	}

	for _, suggestion := range overview.Suggestions {
		created, err := e.client.CreateCharacterGoalWithResponse(e.ctx, key.UserID, key.CharacterID,
			api.CreateCharacterGoalJSONRequestBody{Type: suggestion.Type, Source: new(api.PlayerGoalSource(goal.System))}, bearer)
		requireStatus(t, "adopt tracked-window starter", http.StatusCreated, created, err)
		item := requirePayload(t, "adopt starter", created.Body, created.JSON201)
		if item.Target != suggestion.Target || item.BaselineValue == nil || *item.BaselineValue != suggestion.BaselineValue ||
			item.Progress.Value == nil || *item.Progress.Value != suggestion.BaselineValue ||
			item.Progress.MatchesPlayed != goal.DefaultWindow {
			t.Fatalf("stored starter and progress should share one window: %+v, suggestion %+v", item, suggestion)
		}
	}
}

func TestE2EGoalListUsesCachedBaselineWhenMatchReadFails(t *testing.T) {
	e := newE2EEnv(t)
	fb := e.bungie
	key := goal.Key{UserID: "starter-fallback-owner", CharacterID: fb.characterID}
	e.seedUser(e2eSeedUser{
		ID: key.UserID, MemberID: fb.bungieMemberID, PrimaryMembershipID: fb.destinyMemberID,
		DisplayName: fb.displayName, UniqueName: fb.uniqueName,
		Characters: []domain.Character{{ID: key.CharacterID, Class: "Hunter"}},
	})
	now := time.Now().UTC().Truncate(time.Second)
	item, err := e.goals.Create(e.ctx, key, goal.Goal{
		Type: goal.RollingKD, Target: 2, Window: goal.DefaultWindow,
		Source: goal.User, Status: goal.Active, CreatedAt: now.Add(-time.Hour), UpdatedAt: now.Add(-time.Hour), Revision: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	seedGoalMatch(e, key, "910", now.Add(-time.Minute), "tracked-session", 3, 4, 0, domain.ActivityInfo{Mode: "Control"})
	setMatchProjection := func(activityID any) {
		t.Helper()
		if err := e.setDocument("aggregates", "911", map[string]any{
			"activityId": activityID, "characterIds": []string{key.CharacterID},
			"activityHistory": map[string]any{"period": now},
		}); err != nil {
			t.Fatal(err)
		}
	}
	setMatchProjection(911) // The query finds the document but cannot decode its activity ID.
	checkpoint, err := e.goals.PendingMatches(e.ctx, key)
	if err != nil || !checkpoint.From.Equal(now.Add(-time.Minute)) {
		t.Fatalf("expected the tracked match to mark a pending checkpoint: %+v, %v", checkpoint, err)
	}

	bearer := withBearer(fb.accessToken)
	fb.setActivities([]fakeBungieActivity{
		{ActivityID: "701", Mode: 10, Period: now.Add(-48 * time.Hour), Kills: 12, Deaths: 6, Standing: 0},
		{ActivityID: "700", Mode: 10, Period: now.Add(-72 * time.Hour), Kills: 8, Deaths: 4, Standing: 1},
	})
	cached, err := e.client.GetCharacterBaselineWithResponse(e.ctx, key.UserID, key.CharacterID, &api.GetCharacterBaselineParams{}, bearer)
	requireStatus(t, "cache recent Crucible baseline", http.StatusOK, cached, err)
	active, err := e.client.ListCharacterGoalsWithResponse(e.ctx, key.UserID, key.CharacterID, bearer)
	requireStatus(t, "match read failure with active progress", http.StatusInternalServerError, active, err)

	if err := e.goals.Update(e.ctx, key, item.ID, goal.UpdateInput{Abandon: true}, now); err != nil {
		t.Fatal(err)
	}
	response, err := e.client.ListCharacterGoalsWithResponse(e.ctx, key.UserID, key.CharacterID, bearer)
	requireStatus(t, "match read failure without active progress", http.StatusOK, response, err)
	overview := requirePayload(t, "fallback to cached starters", response.Body, response.JSON200)
	if len(overview.Goals) != 1 || overview.Goals[0].Status != api.PlayerGoalStatus(goal.Abandoned) ||
		overview.NeedsTrackedMatches || len(overview.Suggestions) != 2 ||
		overview.Suggestions[0].Target != 2.1 || overview.Suggestions[1].Target != .55 {
		t.Fatalf("expected cached starters and goal history: %+v", overview)
	}
	pending, err := e.goals.PendingMatches(e.ctx, key)
	if err != nil || !pending.From.Equal(checkpoint.From) || !pending.Version.Equal(checkpoint.Version) {
		t.Fatalf("fallback changed the pending checkpoint: %+v, %v", pending, err)
	}

	setMatchProjection("911")
	recovered, err := e.client.ListCharacterGoalsWithResponse(e.ctx, key.UserID, key.CharacterID, bearer)
	requireStatus(t, "retry the goal match read", http.StatusOK, recovered, err)
	pending, err = e.goals.PendingMatches(e.ctx, key)
	if err != nil || !pending.From.IsZero() {
		t.Fatalf("successful retry left a pending checkpoint: %+v, %v", pending, err)
	}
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

func TestE2EGoalReplaysEveryWindow(t *testing.T) {
	for _, tc := range []struct {
		name      string
		failFirst bool
	}{
		{name: "first tick"},
		{name: "retry without new matches", failFirst: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newE2EEnv(t)
			e.seedManifest()
			fb := e.bungie
			key := goal.Key{UserID: "goal-batch-owner", CharacterID: fb.characterID}
			e.seedUser(e2eSeedUser{
				ID: key.UserID, MemberID: fb.bungieMemberID, PrimaryMembershipID: fb.destinyMemberID,
				DisplayName: fb.displayName, UniqueName: fb.uniqueName,
				Characters: []domain.Character{{ID: key.CharacterID, Class: "Hunter"}},
			})
			now := time.Now().UTC().Truncate(time.Second)
			createdAt := now.Add(-2 * time.Minute)
			item, err := e.goals.Create(e.ctx, key, goal.Goal{
				Type: goal.RollingWinRate, Source: goal.User, Status: goal.Active, Window: 1, Target: 1,
				CreatedAt: createdAt, UpdatedAt: createdAt, Revision: 1,
			})
			if err != nil {
				t.Fatal(err)
			}
			win := fakeBungieActivity{
				ActivityID: "911", Mode: 10, ReferenceHash: e2eJavelin4RefHash,
				Period: now.Add(-time.Minute), Kills: 12, Deaths: 4, Standing: 0,
				TeamID: 16, FireteamID: 1, WeaponRefHash: e2eRoseItemHash, WeaponKills: 9,
				CharacterID: key.CharacterID, CharacterClass: "Hunter", MembershipID: fb.destinyMemberID,
				MembershipType: fb.membershipType, DisplayName: fb.displayName, DisplayCode: 4242,
			}
			loss := win
			loss.ActivityID, loss.Period, loss.Standing = "912", now.Add(-30*time.Second), 1
			fb.setActivities([]fakeBungieActivity{loss, win})
			sessionID := e.seedSession(domain.Session{
				UserID: key.UserID, CharacterID: key.CharacterID, Status: domain.SessionStatusPending,
				StartedAt: now.Add(-3 * time.Minute),
			})
			setTarget := func(target any) {
				t.Helper()
				path := "users/" + key.UserID + "/characterGoals/" + key.CharacterID + "/goals"
				if err := e.setDocument(path, item.ID, map[string]any{
					"type": item.Type, "source": item.Source, "status": item.Status, "window": item.Window,
					"createdAt": item.CreatedAt, "updatedAt": item.UpdatedAt, "revision": item.Revision, "target": target,
				}); err != nil {
					t.Fatal(err)
				}
			}
			if tc.failFirst {
				// Fail goal decoding while allowing match storage and the activity cursor to advance.
				setTarget("invalid")
			}
			tick := func() *api.SessionTickResponse {
				t.Helper()
				res, err := e.client.RunSessionTickWithResponse(e.ctx, nil, api.RunSessionTickJSONRequestBody{DryRun: new(false)}, withInternalKey(e2eInternalAPIKey))
				requireStatus(t, "track the batch", http.StatusOK, res, err)
				return requirePayload(t, "track the batch", res.Body, res.JSON200)
			}
			if result := tick(); result.AggregatesAddedTotal != 2 {
				t.Fatalf("tick failed to save both the win and the loss: %+v", result)
			}
			if tc.failFirst {
				session, err := e.sessions.Get(e.ctx, sessionID)
				if err != nil || session.LastSeenActivityID != loss.ActivityID {
					t.Fatalf("session did not advance past both games: %+v, %v", session, err)
				}
				checkpoint, err := e.goals.PendingMatches(e.ctx, key)
				if err != nil || !checkpoint.From.Equal(win.Period) {
					t.Fatalf("failed evaluation lost the oldest pending match: %+v, %v", checkpoint, err)
				}
				setTarget(item.Target)
				if result := tick(); result.AggregatesAddedTotal != 0 || result.ActivitiesFoundTotal != 0 {
					t.Fatalf("retry unexpectedly needed a match write: %+v", result)
				}
			}

			stored, err := e.goals.List(e.ctx, key)
			if err != nil || len(stored) != 1 || stored[0].Status != goal.Completed || stored[0].Progress.Value != 1 {
				t.Fatalf("earlier winning window did not complete the goal: %+v, %v", stored, err)
			}
			checkpoint, err := e.goals.PendingMatches(e.ctx, key)
			if err != nil || !checkpoint.From.IsZero() {
				t.Fatalf("successful evaluation retained pending work: %+v, %v", checkpoint, err)
			}
		})
	}
}

func seedGoalMatch(e *e2eEnv, key goal.Key, id string, playedAt time.Time, sessionID string, kills, deaths, standing float64, activity domain.ActivityInfo) {
	e.t.Helper()
	activity.InstanceID, activity.Period = id, playedAt
	e.seedAggregate(domain.Aggregate{
		ID: id, ActivityID: id,
		ActivityDetails: activity,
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
