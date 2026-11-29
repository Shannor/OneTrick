package session

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"oneTrick/api"
	"oneTrick/core/inventory"
	"strings"
	"testing"
	"time"

	clog "github.com/Shannor/canonical-logger"
)

func TestIsSessionCacheable(t *testing.T) {
	now := time.Date(2026, 11, 28, 22, 0, 0, 0, time.UTC)
	settledAt := now.Add(-completedGracePeriod - time.Minute)
	recentAt := now.Add(-5 * time.Minute)

	cases := []struct {
		name string
		ses  api.Session
		want bool
	}{
		{
			name: "pending session is never cacheable",
			ses: api.Session{
				ID:     "ses-pending",
				Status: new(api.SessionPending),
			},
			want: false,
		},
		{
			name: "nil status is not cacheable",
			ses:  api.Session{ID: "ses-nil-status"},
			want: false,
		},
		{
			name: "completed session awaiting comp finalization is not cacheable",
			ses: api.Session{
				ID:           "ses-comp-unfinalized",
				Status:       new(api.SessionComplete),
				CompletedAt:  &settledAt,
				AggregateIDs: []string{"agg-1"},
				CompTracking: &api.CompTracking{Enabled: true},
			},
			want: false,
		},
		{
			name: "completed session inside post-completion grace period is not cacheable",
			ses: api.Session{
				ID:           "ses-recent-complete",
				Status:       new(api.SessionComplete),
				CompletedAt:  &recentAt,
				AggregateIDs: []string{"agg-1"},
			},
			want: false,
		},
		{
			name: "completed session past grace period with finalized comp is cacheable",
			ses: api.Session{
				ID:           "ses-comp-finalized",
				Status:       new(api.SessionComplete),
				CompletedAt:  &settledAt,
				AggregateIDs: []string{"agg-1"},
				CompTracking: &api.CompTracking{
					Enabled: true,
					End:     &api.CompRankSnapshot{Points: 5400},
				},
			},
			want: true,
		},
		{
			name: "completed session past grace period without comp tracking is cacheable",
			ses: api.Session{
				ID:           "ses-complete-settled",
				Status:       new(api.SessionComplete),
				CompletedAt:  &settledAt,
				AggregateIDs: []string{"agg-1"},
			},
			want: true,
		},
		{
			name: "legacy completed session with nil CompletedAt is cacheable",
			ses: api.Session{
				ID:           "ses-legacy-complete",
				Status:       new(api.SessionComplete),
				AggregateIDs: []string{"agg-1"},
			},
			want: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsSessionCacheable(tc.ses, now); got != tc.want {
				t.Fatalf("IsSessionCacheable() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestGetSessionDetail(t *testing.T) {
	now := time.Date(2026, 11, 28, 22, 0, 0, 0, time.UTC)
	settledAt := now.Add(-completedGracePeriod - 10*time.Minute)

	t.Run("projects slim matches, owner loadouts, companion previews, and participants", func(t *testing.T) {
		store := newMemorySessionStore()
		store.docs["ses-A"] = &api.Session{
			ID:           "ses-A",
			UserID:       "user-A",
			CharacterID:  "char-A",
			Name:         new("Trials Card"),
			Status:       new(api.SessionComplete),
			CompletedAt:  &settledAt,
			AggregateIDs: []string{"agg-old", "agg-new", "agg-priv"},
		}

		aggSvc := newFakeSessionAggregateService()
		// Older match (match 1) with companion B + opposing player D
		aggSvc.seed(api.Aggregate{
			ID:         "agg-old",
			ActivityID: "act-old",
			ActivityDetails: api.ActivityHistory{
				InstanceID:        "act-old",
				Period:            now.Add(-40 * time.Minute),
				Location:          "Javelin-4",
				Activity:          "Trials of Osiris",
				Mode:              new("Elimination"),
				EstimatedGameMode: new(api.GameModeTrials),
				ImageURL:          "/img/jav4.jpg",
				ActivityIcon:      "/img/trials.png",
				IsPrivate:         new(false),
			},
			SnapshotLinks: map[string]api.SnapshotLink{
				"char-A": {
					CharacterID:     "char-A",
					SessionID:       new("ses-A"),
					SnapshotID:      new("snap-A1"),
					ConfidenceLevel: api.HighConfidenceLevel,
					UserID:          new("user-A"),
					DisplayName:     new("Alpha#1111"),
				},
				"char-B": {
					CharacterID:    "char-B",
					SessionID:      new("ses-B"),
					SnapshotID:     new("snap-B1"),
					UserID:         new("user-B"),
					DisplayName:    new("Bravo#2222"),
					CharacterClass: new("Warlock"),
					EmblemURL:      new("/img/emblem-b.jpg"),
				},
				"char-D": {
					CharacterID: "char-D",
					SessionID:   new("ses-D"),
					SnapshotID:  new("snap-D1"),
					UserID:      new("user-D"),
					DisplayName: new("Opponent#4444"),
				},
			},
			Performance: map[string]api.InstancePerformance{
				"char-A": makeDetailedPerf(0, 17, 99001, "99001", 12, 4, 3),
				"char-B": makeDetailedPerf(0, 17, 99001, "99001", 9, 5, 6),
				"char-D": makeDetailedPerf(1, 18, 99001, "99001", 4, 10, 1),
			},
		})
		// Newer solo match (match 2)
		aggSvc.seed(api.Aggregate{
			ID:         "agg-new",
			ActivityID: "act-new",
			ActivityDetails: api.ActivityHistory{
				InstanceID:   "act-new",
				Period:       now.Add(-20 * time.Minute),
				Location:     "Burnout",
				Activity:     "Control",
				ImageURL:     "/img/burnout.jpg",
				ActivityIcon: "/img/control.png",
				IsPrivate:    new(false),
			},
			SnapshotLinks: map[string]api.SnapshotLink{
				"char-A": {
					CharacterID:     "char-A",
					SessionID:       new("ses-A"),
					SnapshotID:      new("snap-A1"),
					ConfidenceLevel: api.MediumConfidenceLevel,
				},
			},
			Performance: map[string]api.InstancePerformance{
				"char-A": makeDetailedPerf(1, 17, 99002, "99002", 8, 12, 2),
			},
		})
		// Private match with C -> C excluded from companions and companionLoadouts
		aggSvc.seed(api.Aggregate{
			ID:         "agg-priv",
			ActivityID: "act-priv",
			ActivityDetails: api.ActivityHistory{
				InstanceID:   "act-priv",
				Period:       now.Add(-30 * time.Minute),
				Location:     "Endless Vale",
				Activity:     "Private Match",
				ImageURL:     "/img/vale.jpg",
				ActivityIcon: "/img/priv.png",
				IsPrivate:    new(true),
			},
			SnapshotLinks: map[string]api.SnapshotLink{
				"char-A": {
					CharacterID:     "char-A",
					SessionID:       new("ses-A"),
					SnapshotID:      new("snap-A1"),
					ConfidenceLevel: api.HighConfidenceLevel,
				},
				"char-C": {
					CharacterID: "char-C",
					SessionID:   new("ses-C"),
					SnapshotID:  new("snap-C1"),
					UserID:      new("user-C"),
					DisplayName: new("Private#3333"),
				},
			},
			Performance: map[string]api.InstancePerformance{
				"char-A": makeDetailedPerf(0, 17, 99003, "99003", 15, 7, 1),
				"char-C": makeDetailedPerf(0, 17, 99003, "99003", 10, 9, 4),
			},
		})

		snapSvc := &fakeSessionSnapshotService{
			byID: map[string]api.CharacterSnapshot{
				"snap-A1": makeRichSnapshot("snap-A1", "user-A", "char-A", "Solar Hunter"),
				"snap-B1": makeRichSnapshot("snap-B1", "user-B", "char-B", "Void Warlock"),
				"snap-C1": makeRichSnapshot("snap-C1", "user-C", "char-C", "Private Loadout"),
			},
		}
		uSvc := &fakeSessionUserService{}
		svc := NewService(store, aggSvc, uSvc, nil, nil, nil, snapSvc, nil).(*service)
		svc.nowFn = func() time.Time { return now }

		res, err := svc.GetSessionDetail(clog.NewContext(context.Background()), "ses-A")
		if err != nil {
			t.Fatalf("GetSessionDetail failed: %v", err)
		}

		if !res.Cacheable {
			t.Fatalf("expected settled completed session to be cacheable")
		}
		if res.Session.ID != "ses-A" || res.Session.Name == nil || *res.Session.Name != "Trials Card" {
			t.Fatalf("unexpected session metadata: %+v", res.Session)
		}
		if uSvc.findByCharCalls.Load() != 0 || uSvc.userCalls.Load() != 0 {
			t.Fatalf("expected 0 userService calls with stamped metadata")
		}

		// Matches must be sorted newest-first: agg-new (-20m), agg-priv (-30m), agg-old (-40m).
		if len(res.Matches) != 3 {
			t.Fatalf("expected 3 matches, got %d", len(res.Matches))
		}
		if res.Matches[0].ID != "agg-new" || res.Matches[1].ID != "agg-priv" || res.Matches[2].ID != "agg-old" {
			t.Fatalf("unexpected match ordering: [%s, %s, %s]", res.Matches[0].ID, res.Matches[1].ID, res.Matches[2].ID)
		}

		// Verify agg-old owner stats + companion stats.
		oldMatch := res.Matches[2]
		if !oldMatch.HasPerformance || !oldMatch.Won || oldMatch.Kills != 12 || oldMatch.Deaths != 4 || oldMatch.Assists != 3 {
			t.Fatalf("unexpected owner match stats: %+v", oldMatch)
		}
		if oldMatch.EstimatedGameMode != "trials" || oldMatch.SnapshotID != "snap-A1" || oldMatch.ConfidenceLevel != "high" {
			t.Fatalf("unexpected owner match metadata: %+v", oldMatch)
		}
		if len(oldMatch.Companions) != 1 {
			t.Fatalf("expected exactly 1 verified companion on agg-old, got %+v", oldMatch.Companions)
		}
		compB := oldMatch.Companions[0]
		if compB.CharacterID != "char-B" || compB.SessionID != "ses-B" || compB.SnapshotID != "snap-B1" ||
			!compB.HasPerformance || compB.Kills != 9 || compB.Deaths != 5 || compB.Assists != 6 {
			t.Fatalf("unexpected companion match entry: %+v", compB)
		}

		// Private match must exclude companion C.
		if len(res.Matches[1].Companions) != 0 {
			t.Fatalf("expected 0 companions on private match, got %+v", res.Matches[1].Companions)
		}

		// Owner loadouts must contain only snap-A1 with slim projection.
		if len(res.Loadouts) != 1 {
			t.Fatalf("expected 1 owner loadout, got %d", len(res.Loadouts))
		}
		ownerLoadout := res.Loadouts["snap-A1"]
		if ownerLoadout.Subclass == nil || ownerLoadout.Subclass.ItemHash != 333001 || ownerLoadout.Subclass.Super == nil || ownerLoadout.Subclass.Super.Name != "Golden Gun" {
			t.Fatalf("unexpected owner subclass projection: %+v", ownerLoadout.Subclass)
		}
		if len(ownerLoadout.Weapons) != 3 {
			t.Fatalf("expected 3 weapons (Kinetic, Energy, Power), got %d", len(ownerLoadout.Weapons))
		}
		// Kinetic: Legendary enhanced weapon with ornament styleBasicInfo icon and filtered sockets.
		kin := ownerLoadout.Weapons[0]
		if kin.BucketHash != inventory.Kinetic || kin.InstanceID != "inst-kinetic-real" || kin.Icon != "/ornament-rose.png" ||
			!kin.IsEnhanced || kin.CatalystState != CatalystStateNone {
			t.Fatalf("unexpected kinetic weapon projection: %+v", kin)
		}
		if len(kin.Sockets) != 2 {
			t.Fatalf("expected 2 displayable sockets (filtered out hidden/kill-tracker/upgrade), got %+v", kin.Sockets)
		}
		// Energy: Exotic weapon with active catalyst.
		en := ownerLoadout.Weapons[1]
		if en.BucketHash != inventory.Energy || en.IsEnhanced || en.CatalystState != CatalystStateActive {
			t.Fatalf("unexpected energy exotic weapon projection: %+v", en)
		}
		// Power: Exotic weapon with empty catalyst socket.
		pow := ownerLoadout.Weapons[2]
		if pow.BucketHash != inventory.Power || pow.CatalystState != CatalystStateEmpty {
			t.Fatalf("unexpected power exotic weapon projection: %+v", pow)
		}
		// Class stats must exclude Power and be sorted alphabetically.
		if len(ownerLoadout.Stats) != 2 || ownerLoadout.Stats[0].Name != "Mobility" || ownerLoadout.Stats[1].Name != "Recovery" {
			t.Fatalf("unexpected owner class stats: %+v", ownerLoadout.Stats)
		}

		// Companion loadouts must contain only snap-B1 (not snap-C1 or snap-D1).
		if len(res.CompanionLoadouts) != 1 {
			t.Fatalf("expected 1 companion loadout, got %d", len(res.CompanionLoadouts))
		}
		compLoadout := res.CompanionLoadouts["snap-B1"]
		if compLoadout.Subclass == nil || compLoadout.Subclass.Name != "Gunslinger" || len(compLoadout.Weapons) != 3 {
			t.Fatalf("unexpected companion loadout preview: %+v", compLoadout)
		}
		if !compLoadout.Weapons[0].IsEnhanced || compLoadout.Weapons[0].HasActiveCatalyst ||
			!compLoadout.Weapons[1].HasActiveCatalyst || compLoadout.Weapons[2].HasActiveCatalyst {
			t.Fatalf("unexpected companion weapon flags: %+v", compLoadout.Weapons)
		}
	})

	t.Run("returns empty collections without fetching aggregates for empty session", func(t *testing.T) {
		store := newMemorySessionStore()
		store.docs["ses-empty"] = &api.Session{
			ID:           "ses-empty",
			UserID:       "user-A",
			CharacterID:  "char-A",
			Status:       new(api.SessionPending),
			AggregateIDs: []string{},
		}
		aggSvc := newFakeSessionAggregateService()
		snapSvc := &fakeSessionSnapshotService{}
		svc := NewService(store, aggSvc, nil, nil, nil, nil, snapSvc, nil)

		res, err := svc.GetSessionDetail(clog.NewContext(context.Background()), "ses-empty")
		if err != nil {
			t.Fatalf("GetSessionDetail failed: %v", err)
		}
		if res.Cacheable {
			t.Fatalf("expected pending empty session to be uncacheable")
		}
		if aggSvc.getCalls.Load() != 0 || snapSvc.getByIDsCalls.Load() != 0 {
			t.Fatalf("expected 0 aggregate/snapshot reads for empty session")
		}
		if res.Matches == nil || res.Loadouts == nil || res.CompanionLoadouts == nil || res.Participants == nil {
			t.Fatalf("expected non-nil empty collections")
		}
	})

	t.Run("propagates ErrNotFound when session does not exist", func(t *testing.T) {
		store := newMemorySessionStore()
		svc := NewService(store, newFakeSessionAggregateService(), nil, nil, nil, nil, &fakeSessionSnapshotService{}, nil)

		_, err := svc.GetSessionDetail(clog.NewContext(context.Background()), "missing")
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("expected ErrNotFound, got %v", err)
		}
	})
}

func TestSessionDetailWirePayloadReduction(t *testing.T) {
	now := time.Date(2026, 11, 28, 22, 0, 0, 0, time.UTC)
	settledAt := now.Add(-completedGracePeriod - time.Hour)

	const matchCount = 20
	aggIDs := make([]string, 0, matchCount)
	aggSvc := newFakeSessionAggregateService()
	snapOwner := makeRichSnapshot("snap-owner", "user-A", "char-A", "Main Competitive Loadout")
	snapComp1 := makeRichSnapshot("snap-comp-1", "user-B", "char-B", "Companion One Loadout")
	snapComp2 := makeRichSnapshot("snap-comp-2", "user-C", "char-C", "Companion Two Loadout")

	for i := range matchCount {
		aggID := fmt.Sprintf("agg-%02d", i)
		actID := fmt.Sprintf("198273645%02d", i)
		aggIDs = append(aggIDs, aggID)
		aggSvc.seed(api.Aggregate{
			ID:           aggID,
			ActivityID:   actID,
			CreatedAt:    now.Add(-time.Duration(i) * 10 * time.Minute),
			SessionIds:   []string{"ses-A", "ses-B", "ses-C"},
			CharacterIds: []string{"char-A", "char-B", "char-C", "char-opp-1", "char-opp-2", "char-opp-3"},
			SnapshotIds:  []string{"snap-owner", "snap-comp-1", "snap-comp-2"},
			ActivityDetails: api.ActivityHistory{
				InstanceID:        actID,
				Period:            now.Add(-time.Duration(i) * 10 * time.Minute),
				Location:          "Javelin-4",
				Activity:          "Competitive",
				Description:       "Compete against opponents in 3v3 Clash and Collision matches.",
				Mode:              new("Collision"),
				EstimatedGameMode: new(api.GameModeCompetitive),
				ImageURL:          "/img/destiny_content/pgcr/crucible_javelin_4.jpg",
				ActivityIcon:      "/common/destiny2_content/icons/crucible_comp.png",
				IsPrivate:         new(false),
			},
			SnapshotLinks: map[string]api.SnapshotLink{
				"char-A": {CharacterID: "char-A", SessionID: new("ses-A"), SnapshotID: new("snap-owner"), ConfidenceLevel: api.HighConfidenceLevel, UserID: new("user-A"), DisplayName: new("Alpha#1111")},
				"char-B": {CharacterID: "char-B", SessionID: new("ses-B"), SnapshotID: new("snap-comp-1"), ConfidenceLevel: api.HighConfidenceLevel, UserID: new("user-B"), DisplayName: new("Bravo#2222"), CharacterClass: new("Hunter"), EmblemURL: new("/img/b.jpg")},
				"char-C": {CharacterID: "char-C", SessionID: new("ses-C"), SnapshotID: new("snap-comp-2"), ConfidenceLevel: api.HighConfidenceLevel, UserID: new("user-C"), DisplayName: new("Charlie#3333"), CharacterClass: new("Titan"), EmblemURL: new("/img/c.jpg")},
			},
			Performance: map[string]api.InstancePerformance{
				"char-A":     makeBloatedPerf(0, 17, 99001, "99001", snapOwner),
				"char-B":     makeBloatedPerf(0, 17, 99001, "99001", snapComp1),
				"char-C":     makeBloatedPerf(0, 17, 99001, "99001", snapComp2),
				"char-opp-1": makeBloatedPerf(1, 18, 99002, "99002", snapComp1),
				"char-opp-2": makeBloatedPerf(1, 18, 99002, "99002", snapComp2),
				"char-opp-3": makeBloatedPerf(1, 18, 99002, "99002", snapOwner),
			},
		})
	}

	store := newMemorySessionStore()
	store.docs["ses-A"] = &api.Session{
		ID:           "ses-A",
		UserID:       "user-A",
		CharacterID:  "char-A",
		Status:       new(api.SessionComplete),
		CompletedAt:  &settledAt,
		AggregateIDs: aggIDs,
	}
	snapSvc := &fakeSessionSnapshotService{
		byID: map[string]api.CharacterSnapshot{
			"snap-owner":  snapOwner,
			"snap-comp-1": snapComp1,
			"snap-comp-2": snapComp2,
		},
	}
	svc := NewService(store, aggSvc, &fakeSessionUserService{}, nil, nil, nil, snapSvc, nil).(*service)
	svc.nowFn = func() time.Time { return now }

	legacyRes, err := svc.GetSessionAggregates(clog.NewContext(context.Background()), "ses-A")
	if err != nil {
		t.Fatalf("GetSessionAggregates failed: %v", err)
	}
	detailRes, err := svc.GetSessionDetail(clog.NewContext(context.Background()), "ses-A")
	if err != nil {
		t.Fatalf("GetSessionDetail failed: %v", err)
	}

	legacyRaw, err := json.Marshal(legacyRes)
	if err != nil {
		t.Fatalf("marshal legacy failed: %v", err)
	}
	detailRaw, err := json.Marshal(detailRes)
	if err != nil {
		t.Fatalf("marshal detail failed: %v", err)
	}

	var gzBuf bytes.Buffer
	gz := gzip.NewWriter(&gzBuf)
	_, _ = gz.Write(detailRaw)
	_ = gz.Close()

	t.Logf("20-match 3-player session payload: legacy raw=%d B, detail raw=%d B (%.1f%% smaller), detail gzip=%d B (%.1f%% smaller)",
		len(legacyRaw),
		len(detailRaw),
		100.0*(1.0-float64(len(detailRaw))/float64(len(legacyRaw))),
		gzBuf.Len(),
		100.0*(1.0-float64(gzBuf.Len())/float64(len(legacyRaw))),
	)

	if len(detailRaw)*10 >= len(legacyRaw) {
		t.Fatalf("expected >90%% raw payload reduction, got legacy=%d B vs detail=%d B", len(legacyRaw), len(detailRaw))
	}
	if gzBuf.Len()*30 >= len(legacyRaw) {
		t.Fatalf("expected >96.7%% gzipped wire reduction, got legacy=%d B vs detail gzip=%d B", len(legacyRaw), gzBuf.Len())
	}
}

func makeDetailedPerf(standing, team, ftVal float64, ftDisplay string, kills, deaths, assists float64) api.InstancePerformance {
	p := makeCompanionPerf(standing, team, ftVal, ftDisplay)
	p.PlayerStats.Kills = &api.StatsValuePair{Value: new(kills), DisplayValue: new(fmt.Sprintf("%.0f", kills))}
	p.PlayerStats.Deaths = &api.StatsValuePair{Value: new(deaths), DisplayValue: new(fmt.Sprintf("%.0f", deaths))}
	p.PlayerStats.Assists = &api.StatsValuePair{Value: new(assists), DisplayValue: new(fmt.Sprintf("%.0f", assists))}
	return p
}

func makeBloatedPerf(standing, team, ftVal float64, ftDisplay string, snap api.CharacterSnapshot) api.InstancePerformance {
	p := makeDetailedPerf(standing, team, ftVal, ftDisplay, 16, 10, 5)
	extra := make(map[string]api.UniqueStatValue, 20)
	for i := range 20 {
		name := fmt.Sprintf("extendedStat_%02d", i)
		extra[name] = api.UniqueStatValue{
			Name:  new(name),
			Basic: api.StatsValuePair{Value: new(float64(i * 3)), DisplayValue: new(fmt.Sprintf("%d", i*3))},
		}
	}
	p.Extra = &extra
	weapons := make(map[string]api.WeaponInstanceMetrics, 3)
	for _, key := range weaponBucketOrder {
		item := snap.Loadout[key]
		props := item.ItemProperties
		stats := map[string]api.UniqueStatValue{
			"uniqueWeaponKills":          {Basic: api.StatsValuePair{Value: new(float64(6)), DisplayValue: new("6")}},
			"uniqueWeaponPrecisionKills": {Basic: api.StatsValuePair{Value: new(float64(4)), DisplayValue: new("4")}},
		}
		weapons[fmt.Sprintf("%d", item.ItemHash)] = api.WeaponInstanceMetrics{
			ReferenceID:    new(item.ItemHash),
			ItemProperties: &props,
			Stats:          &stats,
		}
	}
	p.Weapons = weapons
	return p
}

func makeRichSnapshot(id, userID, charID, name string) api.CharacterSnapshot {
	longDesc := strings.Repeat("Detailed Destiny 2 manifest perk description text. ", 4)
	loadout := api.Loadout{
		inventory.SubClassKey: {
			InstanceID: "inst-sub",
			ItemHash:   333001,
			Name:       "Gunslinger",
			BucketHash: new(int64(inventory.SubClass)),
			ItemProperties: api.ItemProperties{
				BaseInfo: api.BaseItemInfo{
					Name:       "Gunslinger",
					Icon:       new("/sub-gunslinger.png"),
					ItemHash:   333001,
					BucketHash: inventory.SubClass,
				},
				Sockets: &[]api.Socket{
					{PlugHash: 11, Name: "Golden Gun", Description: longDesc, Icon: new("/gg.png"), IsEnabled: new(true), IsVisible: new(true), ItemTypeDisplayName: new("Super Ability")},
					{PlugHash: 12, Name: "Marksman's Dodge", Description: longDesc, Icon: new("/dodge.png"), IsEnabled: new(true), IsVisible: new(true), ItemTypeDisplayName: new("Class Ability")},
					{PlugHash: 13, Name: "Tripmine Grenade", Description: longDesc, Icon: new("/nade.png"), IsEnabled: new(true), IsVisible: new(true), ItemTypeDisplayName: new("Grenade")},
				},
			},
		},
		inventory.KineticKey: {
			InstanceID: "111001",
			ItemHash:   111001,
			Name:       "Rose",
			BucketHash: new(int64(inventory.Kinetic)),
			ItemProperties: api.ItemProperties{
				BaseInfo: api.BaseItemInfo{
					Name:                "Rose",
					Icon:                new("/base-rose.png"),
					ItemHash:            111001,
					InstanceId:          "inst-kinetic-real",
					BucketHash:          inventory.Kinetic,
					ItemTypeDisplayName: "Hand Cannon",
					TierType:            5,
					TierTypeName:        "Legendary",
					StyleBasicInfo: &api.BaseItemInfo{
						Icon: new("/ornament-rose.png"),
					},
				},
				Perks: []api.Perk{{Hash: 1, Name: "Lightweight", Description: new(longDesc)}},
				Stats: api.Stats{"range": {Hash: 1, Name: "Range", Description: longDesc, Value: 75}},
				Sockets: &[]api.Socket{
					{PlugHash: 101, Name: "Smallbore", Description: longDesc, Icon: new("/barrel.png"), IsEnabled: new(true), IsVisible: new(true), ItemTypeDisplayName: new("Barrel")},
					{PlugHash: 102, Name: "Slideshot", Description: longDesc, Icon: new("/trait.png"), IsEnabled: new(true), IsVisible: new(true), ItemTypeDisplayName: new("Enhanced Trait")},
					{PlugHash: enhancement3PlugHash, Name: "Enhancement 3", Description: longDesc, IsEnabled: new(true), IsVisible: new(false), ItemTypeDisplayName: new("Upgrade")},
					{PlugHash: 103, Name: "Crucible Tracker", Description: longDesc, IsEnabled: new(true), IsVisible: new(true), ItemTypeDisplayName: new("Tracker")},
				},
			},
		},
		inventory.EnergyKey: {
			InstanceID: "inst-energy-real",
			ItemHash:   222001,
			Name:       "Cloudstrike",
			BucketHash: new(int64(inventory.Energy)),
			ItemProperties: api.ItemProperties{
				BaseInfo: api.BaseItemInfo{
					Name:                "Cloudstrike",
					Icon:                new("/cloudstrike.png"),
					ItemHash:            222001,
					InstanceId:          "inst-energy-real",
					BucketHash:          inventory.Energy,
					ItemTypeDisplayName: "Sniper Rifle",
					TierType:            6,
					TierTypeName:        "Exotic",
				},
				Sockets: &[]api.Socket{
					{PlugHash: 201, Name: "Mortal Polarity", Description: longDesc, Icon: new("/intr.png"), IsEnabled: new(true), IsVisible: new(true), ItemTypeDisplayName: new("Intrinsic")},
					{PlugHash: 202, Name: "Cloudstrike Catalyst", Description: longDesc, Icon: new("/cat.png"), IsEnabled: new(true), IsVisible: new(true), ItemTypeDisplayName: new("Exotic Catalyst")},
				},
			},
		},
		inventory.PowerKey: {
			InstanceID: "inst-power-real",
			ItemHash:   444001,
			Name:       "Wardcliff Coil",
			BucketHash: new(int64(inventory.Power)),
			ItemProperties: api.ItemProperties{
				BaseInfo: api.BaseItemInfo{
					Name:                "Wardcliff Coil",
					Icon:                new("/wardcliff.png"),
					ItemHash:            444001,
					InstanceId:          "inst-power-real",
					BucketHash:          inventory.Power,
					ItemTypeDisplayName: "Rocket Launcher",
					TierType:            6,
					TierTypeName:        "Exotic",
				},
				Sockets: &[]api.Socket{
					{PlugHash: emptyCatalystSocketHash, Name: "Empty Catalyst Socket", Description: longDesc, IsEnabled: new(true), IsVisible: new(true), ItemTypeDisplayName: new("Exotic Catalyst")},
				},
			},
		},
	}

	// Add 5 bulky armor slots to reflect real Firestore CharacterSnapshot bloat.
	for idx, armorKey := range inventory.ArmorBucketKeys() {
		sockets := make([]api.Socket, 0, 8)
		for s := range 8 {
			sockets = append(sockets, api.Socket{
				PlugHash:            5000 + idx*10 + s,
				Name:                fmt.Sprintf("Armor Mod %d", s),
				Description:         longDesc,
				Icon:                new("/mod.png"),
				IsEnabled:           new(true),
				IsVisible:           new(true),
				ItemTypeDisplayName: new("Armor Mod"),
			})
		}
		loadout[armorKey] = api.ItemSnapshot{
			InstanceID: fmt.Sprintf("armor-%d", idx),
			ItemHash:   int64(600000 + idx),
			Name:       fmt.Sprintf("Armor Piece %d", idx),
			ItemProperties: api.ItemProperties{
				BaseInfo: api.BaseItemInfo{Name: fmt.Sprintf("Armor Piece %d", idx), Icon: new("/armor.png")},
				Perks:    []api.Perk{{Hash: 99, Name: "Armor Perk", Description: new(longDesc)}},
				Stats:    api.Stats{"res": {Hash: 1, Name: "Resilience", Description: longDesc, Value: 22}},
				Sockets:  &sockets,
			},
		}
	}

	stats := map[string]api.ClassStat{
		"power":    {Name: "Power", Description: longDesc, Value: 2010},
		"recovery": {Name: "Recovery", Description: longDesc, Value: 100},
		"mobility": {Name: "Mobility", Description: longDesc, Value: 100},
	}

	return api.CharacterSnapshot{
		ID:          id,
		UserID:      userID,
		CharacterID: charID,
		Name:        name,
		Loadout:     loadout,
		Stats:       &stats,
	}
}
