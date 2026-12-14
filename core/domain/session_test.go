package domain

import (
	"strconv"
	"testing"
	"time"
)

func TestSessionSummaryWeaponKills(t *testing.T) {
	const owner = "owner"
	ses := Session{CharacterID: owner}
	report := func(kills float64, weapons map[string]WeaponMetrics) Aggregate {
		return Aggregate{Performance: map[string]Performance{
			owner: {PlayerStats: PlayerStats{Kills: StatValuePair{Value: kills, Present: true}}, Weapons: weapons, HasWeaponStats: weapons != nil},
		}}
	}

	t.Run("counts all weapons before truncation and sums precision across matches", func(t *testing.T) {
		weapons := make(map[string]WeaponMetrics, sessionTopWeaponsLimit+1)
		for i := 1; i <= sessionTopWeaponsLimit+1; i++ {
			weapons[strconv.Itoa(i)] = WeaponMetrics{
				ReferenceID: int64(i),
				Stats: map[string]UniqueStatValue{
					uniqueWeaponKillsKey:          {Basic: StatValuePair{Value: float64(i), Present: true}},
					uniqueWeaponPrecisionKillsKey: {Basic: StatValuePair{Value: 1, Present: true}},
				},
			}
		}
		legacyWeapons := map[string]WeaponMetrics{
			"6": {Stats: map[string]UniqueStatValue{
				"finalBlows": {Name: uniqueWeaponKillsKey, Basic: StatValuePair{Value: 3, Present: true}},
				"precision":  {Name: uniqueWeaponPrecisionKillsKey, Basic: StatValuePair{Value: 2, Present: true}},
				"ratio":      {Name: "uniqueWeaponKillsPrecisionKills", Basic: StatValuePair{Value: 1, Present: true}},
			}},
		}
		summary := PrepareSessionSummary(ses, []Aggregate{report(30, weapons), report(5, legacyWeapons)}).
			Build(SessionSummaryLookups{})
		if !summary.HasWeaponKills || summary.WeaponKills != 24 || summary.Kills != 35 {
			t.Fatalf("unexpected weapon or combat totals: %+v", summary)
		}
		if len(summary.TopWeapons) != sessionTopWeaponsLimit || summary.TopWeapons[0].Kills != 9 ||
			summary.TopWeapons[0].PrecisionKills != 3 || summary.TopWeapons[sessionTopWeaponsLimit-1].Kills != 2 {
			t.Fatalf("unexpected top weapons: %+v", summary.TopWeapons)
		}

		incomplete := PrepareSessionSummary(ses, []Aggregate{report(30, weapons), report(5, nil)}).
			Build(SessionSummaryLookups{})
		if incomplete.HasWeaponKills || incomplete.WeaponKills != 0 || incomplete.Kills != 35 || len(incomplete.TopWeapons) != 5 {
			t.Fatalf("partial report should suppress the exact weapon total while retaining basic kills: %+v", incomplete)
		}
	})

	t.Run("counts zero weapon kills in an abilities-only match", func(t *testing.T) {
		summary := PrepareSessionSummary(ses, []Aggregate{report(10, map[string]WeaponMetrics{})}).Build(SessionSummaryLookups{})
		if !summary.HasWeaponKills || summary.WeaponKills != 0 || summary.Kills != 10 || len(summary.TopWeapons) != 0 {
			t.Fatalf("unexpected abilities-only summary: %+v", summary)
		}
	})
}

func TestSessionStateTransitionsAndPredicates(t *testing.T) {
	base := time.Date(2026, 12, 1, 18, 0, 0, 0, time.UTC)
	ses := Session{
		ID:          "ses-1",
		UserID:      "u-1",
		CharacterID: "char-1",
		Status:      SessionStatusPending,
		StartedAt:   base,
	}

	if ses.IsCompleted() {
		t.Fatal("expected pending session not to be completed")
	}
	if ses.Key() != (SessionKey{UserID: "u-1", CharacterID: "char-1"}) {
		t.Fatalf("unexpected key: %+v", ses.Key())
	}

	withComp := ses.WithCompTracking(&CompRankSnapshot{Points: 5000})
	if ses.CompTracking != nil {
		t.Fatal("expected WithCompTracking not to mutate original session")
	}
	if !withComp.WantsCompFinalization() {
		t.Fatal("expected comp-enabled session without End to want comp finalization")
	}
	if withComp.ShouldFinalizeComp() {
		t.Fatal("expected session without aggregates not to trigger ShouldFinalizeComp")
	}
	withComp.AggregateIDs = []string{"agg-1"}
	if !withComp.ShouldFinalizeComp() {
		t.Fatal("expected session with aggregates to trigger ShouldFinalizeComp")
	}
	delta := withComp.ComputeCompPointDelta(CompRankSnapshot{Points: 5140})
	if delta == nil || *delta != 140 {
		t.Fatalf("expected delta 140, got %v", delta)
	}

	completedAt := base.Add(30 * time.Minute)
	completed, transitioned := withComp.Complete(completedAt)
	if !transitioned {
		t.Fatal("expected first Complete call to transition")
	}
	if !completed.IsCompleted() || completed.Status != SessionStatusComplete || completed.CompletedAt == nil || !completed.CompletedAt.Equal(completedAt) {
		t.Fatalf("unexpected completed session: %+v", completed)
	}
	if withComp.CompletedAt != nil {
		t.Fatal("expected Complete not to mutate receiver")
	}

	_, transitionedAgain := completed.Complete(completedAt.Add(time.Minute))
	if transitionedAgain {
		t.Fatal("expected second Complete call to be idempotent")
	}

	legacyCompleted := Session{
		ID:     "ses-legacy",
		Status: SessionStatusComplete,
	}
	legacyOut, legacyTransitioned := legacyCompleted.Complete(completedAt)
	if legacyTransitioned {
		t.Fatal("expected legacy completed session with nil CompletedAt not to transition again")
	}
	if legacyOut.Status != SessionStatusComplete || legacyOut.CompletedAt != nil {
		t.Fatalf("expected legacy completed session to preserve nil CompletedAt and complete status, got %+v", legacyOut)
	}

	unnormalizedCompletedAt := completedAt
	completedWithPendingStatus := Session{
		ID:          "ses-ts-only",
		Status:      SessionStatusPending,
		CompletedAt: &unnormalizedCompletedAt,
	}
	tsOut, tsTransitioned := completedWithPendingStatus.Complete(completedAt.Add(time.Minute))
	if tsTransitioned || tsOut.Status != SessionStatusComplete {
		t.Fatalf("expected timestamp-completed session not to transition and normalize status, got %+v transitioned=%v", tsOut, tsTransitioned)
	}

	cutoff := 2 * time.Hour
	if !ses.IsInactive(base.Add(cutoff), cutoff) {
		t.Fatal("expected session at cutoff to be inactive")
	}
	if ses.IsInactive(base.Add(cutoff-time.Second), cutoff) {
		t.Fatal("expected session before cutoff not to be inactive")
	}
	seen := base.Add(10 * time.Minute)
	ses.LastSeenTimestamp = &seen
	if !ses.IsStale(nil, seen.Add(cutoff), cutoff) {
		t.Fatal("expected session at cutoff from lastSeen to be stale")
	}
	if ses.IsStale(nil, seen.Add(cutoff-time.Second), cutoff) {
		t.Fatal("expected session before cutoff from lastSeen not to be stale")
	}
	ses.LastSeenTimestamp = nil
	updated := base.Add(20 * time.Minute)
	if !ses.IsStale(&updated, updated.Add(cutoff), cutoff) {
		t.Fatal("expected session at cutoff from updatedAt to be stale")
	}
}

func TestPrepareAndBuildSessionSummary(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 18, 0, 0, 0, time.UTC)
	ses := Session{
		ID:          "ses-a",
		UserID:      "user-a",
		CharacterID: "char-a",
	}

	aggs := []Aggregate{
		{
			ID:        "agg-1",
			CreatedAt: t0,
			ActivityDetails: ActivityInfo{
				Mode: "Control",
			},
			SnapshotLinks: map[string]SnapshotLink{
				"char-a": {CharacterID: "char-a", SessionID: "ses-a", UserID: "user-a"},
				"char-b": {CharacterID: "char-b", SessionID: "ses-b", UserID: "user-b", DisplayName: "Bravo", CharacterClass: "Hunter", EmblemURL: "/emblem-b.png"},
				"char-c": {CharacterID: "char-c", SessionID: "ses-c"},
			},
			Performance: map[string]Performance{
				"char-a": {
					PlayerStats: PlayerStats{
						Kills:      StatValuePair{Value: 20, Present: true},
						Deaths:     StatValuePair{Value: 10, Present: true},
						Assists:    StatValuePair{Value: 4, Present: true},
						Standing:   StatValuePair{Value: 0, Present: true},
						Team:       StatValuePair{Value: 16, Present: true},
						FireteamID: StatValuePair{Value: 777, DisplayValue: "777", Present: true},
					},
					Weapons: map[string]WeaponMetrics{
						"1001": {
							ReferenceID: 1001,
							Display:     WeaponDisplay{Name: "Fallback Rose", Icon: "/fallback.png"},
							HasDisplay:  true,
							Stats: map[string]UniqueStatValue{
								"uniqueWeaponKills": {Basic: StatValuePair{Value: 12, Present: true}},
							},
						},
					},
				},
				"char-b": {
					PlayerStats: PlayerStats{
						Standing:   StatValuePair{Value: 0, Present: true},
						Team:       StatValuePair{Value: 16, Present: true},
						FireteamID: StatValuePair{Value: 777, DisplayValue: "777", Present: true},
					},
				},
				"char-c": {
					PlayerStats: PlayerStats{
						Standing:   StatValuePair{Value: 0, Present: true},
						Team:       StatValuePair{Value: 16, Present: true},
						FireteamID: StatValuePair{Value: 777, DisplayValue: "777", Present: true},
					},
				},
			},
		},
		{
			ID:        "agg-2",
			CreatedAt: t0.Add(10 * time.Minute),
			ActivityDetails: ActivityInfo{
				ActivityHash: 999,
			},
			SnapshotLinks: map[string]SnapshotLink{
				"char-a": {CharacterID: "char-a", SessionID: "ses-a", UserID: "user-a"},
			},
			Performance: map[string]Performance{
				"char-a": {
					HasWeaponStats: true,
					PlayerStats: PlayerStats{
						Kills:    StatValuePair{Value: 10, Present: true},
						Deaths:   StatValuePair{Value: 10, Present: true},
						Assists:  StatValuePair{Value: 2, Present: true},
						Standing: StatValuePair{Value: 1, Present: true},
					},
				},
			},
		},
	}

	draft := PrepareSessionSummary(ses, aggs)
	if len(draft.MissingModeHashes()) != 1 || draft.MissingModeHashes()[0] != 999 {
		t.Fatalf("expected missing mode hash 999, got %v", draft.MissingModeHashes())
	}
	missingChars := draft.MissingCompanionCharIDs(nil)
	if len(missingChars) != 1 || missingChars[0] != "char-c" {
		t.Fatalf("expected missing companion char-c, got %v", missingChars)
	}

	resolvedMeta := IndexUserCharacterMeta([]User{
		{
			ID:          "user-c",
			DisplayName: "Charlie",
			Characters:  []Character{{ID: "char-c", Class: "Warlock", EmblemURL: "/emblem-c.png"}},
		},
	})
	summary := draft.Build(SessionSummaryLookups{
		ExtraModes: []string{"Trials of Osiris"},
		ItemDefs: map[int64]ItemManifest{
			1001: {Name: "Rose", IconURL: "/img/rose.png", TierType: 5, TierTypeName: "Legendary"},
		},
		ParticipantMeta: resolvedMeta,
	})

	if summary.TotalMatches != 2 || summary.Wins != 1 || summary.Losses != 1 || summary.WinRate != 0.5 {
		t.Fatalf("unexpected match totals: %+v", summary)
	}
	if summary.Kills != 30 || summary.Deaths != 20 || summary.Assists != 6 || summary.KDRatio != 1.5 || summary.KDARatio != 1.65 {
		t.Fatalf("unexpected combat totals: %+v", summary)
	}
	if len(summary.ModesPlayed) != 2 || summary.ModesPlayed[0] != "Control" || summary.ModesPlayed[1] != "Trials of Osiris" {
		t.Fatalf("unexpected modes: %+v", summary.ModesPlayed)
	}
	wantWeapon := SessionWeaponSummary{
		Name: "Rose", Icon: "https://www.bungie.net/img/rose.png", Kills: 12, TierType: 5, TierTypeName: "Legendary",
	}
	if len(summary.TopWeapons) != 1 || summary.TopWeapons[0] != wantWeapon {
		t.Fatalf("unexpected top weapons: %+v", summary.TopWeapons)
	}
	if len(summary.Companions) != 2 || summary.Companions[0].UserID != "user-b" || summary.Companions[1].UserID != "user-c" {
		t.Fatalf("unexpected companions: %+v", summary.Companions)
	}

	copySum := summary
	if !summary.Equal(&copySum) {
		t.Fatal("expected identical summaries to be equal")
	}
	var nilSum *SessionSummary
	if !nilSum.Equal(nil) || nilSum.Equal(&summary) || summary.Equal(nil) {
		t.Fatal("expected nil-safe SessionSummary.Equal semantics")
	}
	copySum.Kills++
	if summary.Equal(&copySum) {
		t.Fatal("expected modified summary not to be equal")
	}
	copySum = summary
	copySum.Companions = []SessionCompanion{summary.Companions[0], summary.Companions[1]}
	copySum.Companions[0].Wins++
	if summary.Companions[0].Equal(copySum.Companions[0]) {
		t.Fatal("expected modified companion not to be equal")
	}
	if summary.Equal(&copySum) {
		t.Fatal("expected summary with modified companion not to be equal")
	}
}

func TestPlayerStats_IsFireteamCompanion(t *testing.T) {
	statVal := func(v float64) StatValuePair {
		return StatValuePair{Value: v, Present: true}
	}
	statPair := func(v float64, display string) StatValuePair {
		return StatValuePair{Value: v, DisplayValue: display, Present: true}
	}

	tests := []struct {
		name string
		a    PlayerStats
		b    PlayerStats
		want bool
	}{
		{
			name: "matching non-zero fireteam and matching team",
			a:    PlayerStats{FireteamID: statPair(99001, "99001"), Team: statVal(17), Standing: statVal(0)},
			b:    PlayerStats{FireteamID: statPair(99001, "99001"), Team: statVal(17), Standing: statVal(0)},
			want: true,
		},
		{
			name: "opposing team with same fireteam id is not a companion",
			a:    PlayerStats{FireteamID: statPair(99001, "99001"), Team: statVal(17), Standing: statVal(0)},
			b:    PlayerStats{FireteamID: statPair(99001, "99001"), Team: statVal(18), Standing: statVal(1)},
			want: false,
		},
		{
			name: "different fireteam id on same team is random matchmade teammate",
			a:    PlayerStats{FireteamID: statPair(99001, "99001"), Team: statVal(17), Standing: statVal(0)},
			b:    PlayerStats{FireteamID: statPair(99002, "99002"), Team: statVal(17), Standing: statVal(0)},
			want: false,
		},
		{
			name: "zero fireteam id is never a companion",
			a:    PlayerStats{FireteamID: statPair(0, "0"), Team: statVal(17), Standing: statVal(0)},
			b:    PlayerStats{FireteamID: statPair(0, "0"), Team: statVal(17), Standing: statVal(0)},
			want: false,
		},
		{
			name: "missing fireteam id is never a companion",
			a:    PlayerStats{Team: statVal(17), Standing: statVal(0)},
			b:    PlayerStats{FireteamID: statPair(99001, "99001"), Team: statVal(17), Standing: statVal(0)},
			want: false,
		},
		{
			name: "differing 64-bit fireteam display values do not falsely collide",
			a:    PlayerStats{FireteamID: statPair(9007199254740992, "9007199254740992"), Team: statVal(17)},
			b:    PlayerStats{FireteamID: statPair(9007199254740992, "9007199254740993"), Team: statVal(17)},
			want: false,
		},
		{
			name: "legacy aggregate without team falls back to matching standing",
			a:    PlayerStats{FireteamID: statVal(777), Standing: statVal(0)},
			b:    PlayerStats{FireteamID: statVal(777), Standing: statVal(0)},
			want: true,
		},
		{
			name: "legacy aggregate without team rejects opposing standing",
			a:    PlayerStats{FireteamID: statVal(777), Standing: statVal(0)},
			b:    PlayerStats{FireteamID: statVal(777), Standing: statVal(1)},
			want: false,
		},
		{
			name: "missing both team and standing rejects match",
			a:    PlayerStats{FireteamID: statVal(777)},
			b:    PlayerStats{FireteamID: statVal(777)},
			want: false,
		},
		{
			name: "FFA negative team sentinel (-1) is never a companion",
			a:    PlayerStats{FireteamID: statPair(99001, "99001"), Team: statVal(-1), Standing: statVal(0)},
			b:    PlayerStats{FireteamID: statPair(99001, "99001"), Team: statVal(-1), Standing: statVal(0)},
			want: false,
		},
		{
			name: "single negative team sentinel (-1) does not fall back to standing",
			a:    PlayerStats{FireteamID: statPair(99001, "99001"), Team: statVal(-1), Standing: statVal(0)},
			b:    PlayerStats{FireteamID: statPair(99001, "99001"), Standing: statVal(0)},
			want: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.a.IsFireteamCompanion(tc.b); got != tc.want {
				t.Fatalf("IsFireteamCompanion() = %v, want %v", got, tc.want)
			}
		})
	}
}
