package main

import (
	"oneTrick/core/domain"
	"oneTrick/core/inventory"
	"reflect"
	"slices"
	"strconv"
	"testing"
)

func TestPreviewFixtureProgression(t *testing.T) {
	fixtures, err := buildFixtures()
	if err != nil {
		t.Fatal(err)
	}
	retry, err := buildFixtures()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(fixtures, retry) {
		t.Fatal("the same fixture version generated different records")
	}

	want := map[string]struct{ characters, sessions, snapshots int }{
		guardianID: {1, 0, 0},
		regularID:  {2, 2, 2},
		veteranID:  {3, 6, 4},
	}
	if len(fixtures.Users) != len(want) {
		t.Fatalf("found %d users, want %d", len(fixtures.Users), len(want))
	}
	for _, u := range fixtures.Users {
		var sessions, snapshots int
		for _, s := range fixtures.Sessions {
			if s.UserID == u.ID {
				sessions++
			}
		}
		for _, s := range fixtures.Snapshots {
			if s.UserID == u.ID {
				snapshots++
			}
		}
		if expected, ok := want[u.ID]; !ok || len(u.Characters) != expected.characters || sessions != expected.sessions || snapshots != expected.snapshots {
			t.Errorf("%s has %d characters, %d sessions and %d snapshots", u.ID, len(u.Characters), sessions, snapshots)
		}
	}
}

func TestPreviewFixtureMatchLinks(t *testing.T) {
	fixtures, err := buildFixtures()
	if err != nil {
		t.Fatal(err)
	}
	users := make(map[string]domain.User, len(fixtures.Users))
	for _, u := range fixtures.Users {
		users[u.ID] = u
	}
	sessions := make(map[string]domain.Session, len(fixtures.Sessions))
	for _, s := range fixtures.Sessions {
		sessions[s.ID] = s
	}
	snapshots := make(map[string]domain.CharacterSnapshot, len(fixtures.Snapshots))
	for _, snapshot := range fixtures.Snapshots {
		snapshots[snapshot.ID] = snapshot
	}
	for _, h := range fixtures.Histories {
		snapshot, ok := snapshots[h.ParentID]
		if !ok || !snapshot.BelongsTo(h.UserID, h.CharacterID) {
			t.Errorf("history %s does not match its snapshot", h.ID)
		}
	}

	for _, match := range fixtures.Aggregates {
		for characterID, link := range match.SnapshotLinks {
			u := users[link.UserID]
			s := sessions[link.SessionID]
			snapshot := snapshots[link.SnapshotID]
			if !slices.Contains(u.CharacterIDs, characterID) || s.CharacterID != characterID || s.UserID != u.ID ||
				!snapshot.BelongsTo(u.ID, characterID) || !slices.Contains(s.AggregateIDs, match.ID) {
				t.Errorf("match %s has inconsistent links for %s", match.ID, characterID)
			}
			if _, ok := match.PerformanceFor(characterID); !ok {
				t.Errorf("match %s has no performance for %s", match.ID, characterID)
			}
		}
	}
	for id, companionID := range map[string]string{
		"preview-regular-trials": veteranID,
		"preview-veteran-trials": regularID,
	} {
		summary := sessions[id].Summary
		if summary == nil || len(summary.Companions) != 1 ||
			summary.Companions[0].UserID != companionID || summary.Companions[0].SharedMatches != summary.TotalMatches {
			t.Errorf("%s does not show %s as the companion in all matches", id, companionID)
		}
	}
}

func TestPreviewFixtureActivityReports(t *testing.T) {
	fixtures, err := buildFixtures()
	if err != nil {
		t.Fatal(err)
	}
	if len(fixtures.Reports) != len(fixtures.Aggregates) {
		t.Fatalf("got %d reports for %d matches", len(fixtures.Reports), len(fixtures.Aggregates))
	}
	usersByCharacter := make(map[string]domain.User)
	for _, user := range fixtures.Users {
		for _, id := range user.CharacterIDs {
			usersByCharacter[id] = user
		}
	}
	guestMemberships := make(map[string]string)
	for i, report := range fixtures.Reports {
		match := fixtures.Aggregates[i]
		if report.ActivityDetails.InstanceID != match.ActivityID || len(report.Teams) != 2 {
			t.Fatalf("invalid scoreboard for %s", match.ActivityID)
		}
		teamCounts := make(map[string]int, len(report.Teams))
		for _, entry := range report.Entries {
			teamCounts[entry.TeamID(true)]++
			id, err := strconv.ParseInt(entry.MembershipID, 10, 64)
			if err != nil || id <= 0 || entry.MembershipType <= 0 {
				t.Errorf("match %s has an invalid membership for %s: %q (type %d)", match.ActivityID, entry.CharacterID, entry.MembershipID, entry.MembershipType)
			}
			if user, tracked := usersByCharacter[entry.CharacterID]; tracked {
				if entry.MembershipID != user.PrimaryMembershipID || int64(entry.MembershipType) != user.PrimaryMembershipType() {
					t.Errorf("match %s does not match the profile membership for %s", match.ActivityID, entry.CharacterID)
				}
			} else {
				if characterID, exists := guestMemberships[entry.MembershipID]; exists && characterID != entry.CharacterID {
					t.Errorf("guests %s and %s share membership %s", characterID, entry.CharacterID, entry.MembershipID)
				}
				guestMemberships[entry.MembershipID] = entry.CharacterID
			}
			if perf, tracked := match.Performance[entry.CharacterID]; tracked && perf.PlayerStats != entry.PlayerStats {
				t.Errorf("match %s reports inconsistent stats for %s", match.ActivityID, entry.CharacterID)
			}
		}
		if teamCounts["0"] == 0 || teamCounts["0"] != teamCounts["1"] {
			t.Errorf("match %s has unbalanced teams: %v", match.ActivityID, teamCounts)
		}
	}
}

func TestPreviewLoadoutsClearDefaultMinimumGames(t *testing.T) {
	fixtures, err := buildFixtures()
	if err != nil {
		t.Fatal(err)
	}
	gamesBySnapshot := make(map[string]int, len(fixtures.Snapshots))
	for _, match := range fixtures.Aggregates {
		for _, snapshotID := range match.SnapshotIDs {
			gamesBySnapshot[snapshotID]++
		}
	}
	// The home page's Top Loadouts requires ten games. This also covers
	// the Loadouts page's five-game default.
	const homeMinimumGames = 10
	for _, snapshot := range fixtures.Snapshots {
		if games := gamesBySnapshot[snapshot.ID]; games < homeMinimumGames {
			t.Errorf("%s has %d matches, want at least %d", snapshot.ID, games, homeMinimumGames)
		}
	}
}

func TestPreviewLoadoutDetailGear(t *testing.T) {
	fixtures, err := buildFixtures()
	if err != nil {
		t.Fatal(err)
	}
	for _, snapshot := range fixtures.Snapshots {
		slots := []string{inventory.SubClassKey, inventory.KineticKey, inventory.EnergyKey, inventory.PowerKey}
		armor := inventory.ArmorBucketKeys()
		slots = append(slots, armor[:]...)
		for _, slot := range slots {
			details := snapshot.Loadout[slot].Details
			if !details.HasSockets || len(details.Sockets) == 0 {
				t.Errorf("loadout %s has no details for slot %s", snapshot.ID, slot)
			}
		}
		for _, slot := range slots[1:] {
			if len(snapshot.Loadout[slot].Details.Stats) == 0 {
				t.Errorf("loadout %s has no item stats for slot %s", snapshot.ID, slot)
			}
		}
	}
}
