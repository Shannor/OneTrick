package main

import (
	"net/http"
	"oneTrick/api"
	"oneTrick/core/domain"
	"oneTrick/core/gamemode"
	"oneTrick/core/inventory"
	"testing"
	"time"
)

func TestE2ESnapshotLibraryFiltersAndFacets(t *testing.T) {
	env := newE2EEnv(t)
	const (
		userID      = "library-user"
		characterID = "library-character"
		lightweight = 1458010786
		precision   = 1322370662
		aggressive  = 1831499663
	)
	weapon := func(hash int64, name, weaponType string, frame int) domain.ItemSnapshot {
		item := domain.ItemSnapshot{ItemHash: hash, Details: domain.ItemProperties{
			BaseInfo:   domain.BaseItemInfo{Name: name, ItemTypeDisplayName: weaponType, TierType: domain.LegendaryTierType},
			HasSockets: true,
			Sockets: []domain.Socket{{
				PlugHash: 123, Name: "Opening Shot", ItemTypeDisplayName: "Trait",
				IsVisible: new(true), IsEnabled: new(true),
			}},
		}}
		if frame != 0 {
			name := map[int]string{
				lightweight: "Lightweight Frame",
				precision:   "Precision Frame",
				aggressive:  "Aggressive Frame",
			}[frame]
			item.Details.Sockets = append(item.Details.Sockets, domain.Socket{
				PlugHash: frame, Name: name, ItemTypeDisplayName: "Intrinsic",
				IsVisible: new(true), IsEnabled: new(true),
			})
		}
		return item
	}
	now := time.Now().UTC().Truncate(time.Second)
	for i, entry := range []struct {
		id           string
		kineticFrame int
		energyFrame  int
		powerFrame   int
		mergedIntoID string
	}{
		{"oldest", lightweight, lightweight, aggressive, ""},
		{"newer", lightweight, 0, precision, ""},
		{"wrong-slot", precision, lightweight, aggressive, ""},
		{"no-frame", 0, 0, 0, ""},
		{"archived", lightweight, lightweight, aggressive, "oldest"},
	} {
		_, err := env.snapshots.Create(env.ctx, domain.CharacterSnapshot{
			ID: entry.id, UserID: userID, CharacterID: characterID, CreatedAt: now.Add(time.Duration(i) * time.Minute),
			Name: "Arena", Description: "For competitive play", MergedIntoID: entry.mergedIntoID,
			Loadout: domain.Loadout{
				inventory.KineticKey: weapon(100, "Rose", "Hand Cannon", entry.kineticFrame),
				inventory.EnergyKey:  weapon(200, "Matador", "Shotgun", entry.energyFrame),
				inventory.PowerKey:   weapon(300, "Hammerhead", "Machine Gun", entry.powerFrame),
				inventory.HelmetArmorKey: {
					ItemHash: 500, Name: "Wormhusk Crown",
					Details: domain.ItemProperties{BaseInfo: domain.BaseItemInfo{TierType: domain.ExoticTierType}},
				},
				inventory.SubClassKey: {Name: "Gunslinger"},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	params := api.GetSnapshotsParams{
		UserID: userID, CharacterID: characterID, MinimumGames: new(0), Count: new(1),
		Search: new("  ARENA competitive Rose gunslinger wormhusk  "), SortDir: new(api.GetSnapshotsParamsSortDir("asc")),
		KineticType: new("Hand Cannon"), Exotic: new("500"), Perk: new("opening shot"),
		IntrinsicFrame: new("1458010786"),
	}
	get := func() *api.GetSnapshots200JSONResponse {
		resp, err := env.client.GetSnapshotsWithResponse(env.ctx, &params)
		requireStatus(t, "GetSnapshots", http.StatusOK, resp, err)
		return (*api.GetSnapshots200JSONResponse)(requirePayload(t, "GetSnapshots", resp.Body, resp.JSON200))
	}
	check := func(page int, wantID string, wantTotal, wantFrameCount int) {
		t.Helper()
		params.Page = new(page)
		got := get()
		if got.TotalCount == nil || *got.TotalCount != wantTotal ||
			got.UnfilteredTotalCount == nil || *got.UnfilteredTotalCount != 4 ||
			got.Facets == nil || len(got.Facets.IntrinsicFrame) == 0 {
			t.Fatalf("unexpected counts or facets on page %d: %+v", page, got)
		}
		frames := got.Facets.IntrinsicFrame
		if frames[0].Value != "1458010786" || frames[0].Count != wantFrameCount {
			t.Fatalf("expected lightweight frame count %d on page %d, got %+v", wantFrameCount, page, frames)
		}
		if params.KineticType != nil && (len(frames) != 2 || frames[1].Value != "1322370662" || frames[1].Count != 1) {
			t.Fatalf("expected the alternate kinetic frame even while lightweight is selected, got %+v", frames)
		}
		if len(got.Facets.Perk) == 0 || got.Facets.Perk[0].Value != "Opening Shot" || got.Facets.Perk[0].Count != wantTotal {
			t.Fatalf("expected distinct loadout perk counts, got %+v", got.Facets.Perk)
		}
		if wantID == "" {
			if len(got.Items) != 0 {
				t.Fatalf("expected empty page %d, got %+v", page, got.Items)
			}
			return
		}
		if len(got.Items) != 1 || got.Items[0].ID != wantID {
			t.Fatalf("page %d: wanted %q, got %+v", page, wantID, got.Items)
		}
	}
	check(0, "oldest", 2, 2)
	check(1, "newer", 2, 2)
	check(2, "", 2, 2)

	params.Energy = new("200")
	check(0, "oldest", 2, 2)
	check(1, "newer", 2, 2)
	params.Energy = nil

	params.KineticType = nil
	params.SortDir = new(api.GetSnapshotsParamsSortDir("desc"))
	check(0, "wrong-slot", 3, 3)
	check(2, "oldest", 3, 3)

	params.IntrinsicFrame = nil
	check(0, "no-frame", 4, 3)

	params.IntrinsicFrame = new("999")
	params.KineticType = new("Hand Cannon")
	params.KineticFrame = new("1458010786")
	params.EnergyFrame = new("1458010786")
	params.PowerFrame = new("1831499663")
	slotFrames := get()
	if slotFrames.TotalCount == nil || *slotFrames.TotalCount != 1 || len(slotFrames.Items) != 1 || slotFrames.Items[0].ID != "oldest" {
		t.Fatalf("expected one build matching all three slot frames, got %+v", slotFrames)
	}
	if slotFrames.Facets == nil || slotFrames.Facets.IntrinsicFrame == nil || len(slotFrames.Facets.IntrinsicFrame) != 0 {
		t.Fatalf("expected an empty legacy frame facet with explicit slot frames, got %+v", slotFrames.Facets)
	}
	checkSlotFacets := func(options *[]api.SnapshotFacetOption, want ...string) {
		t.Helper()
		if options == nil || len(*options) != len(want) {
			t.Fatalf("expected slot options %v, got %+v", want, options)
		}
		for index, option := range *options {
			if option.Count != 1 || option.Value != want[index] {
				t.Fatalf("expected slot options %v with counts of one, got %+v", want, *options)
			}
		}
	}
	checkSlotFacets(slotFrames.Facets.KineticFrame, "1458010786", "1322370662")
	checkSlotFacets(slotFrames.Facets.EnergyFrame, "1458010786")
	checkSlotFacets(slotFrames.Facets.PowerFrame, "1831499663")
	checkTypeFrames := func(groups *[]api.SnapshotTypeFrameFacet, wantType string, wantCount int, wantFrames ...string) {
		t.Helper()
		if groups == nil || len(*groups) != 1 || (*groups)[0].Value != wantType || (*groups)[0].Count != wantCount {
			t.Fatalf("expected type-frame group %q (count %d), got %+v", wantType, wantCount, groups)
		}
		frames := (*groups)[0].Frames
		if len(frames) != len(wantFrames) {
			t.Fatalf("expected frames %v for %q, got %+v", wantFrames, wantType, frames)
		}
		for index, frame := range frames {
			if frame.Value != wantFrames[index] {
				t.Fatalf("expected frame %q at index %d for %q, got %+v", wantFrames[index], index, wantType, frames)
			}
		}
	}
	checkTypeFrames(slotFrames.Facets.KineticTypeFrames, "Hand Cannon", 2, "1458010786", "1322370662")
	checkTypeFrames(slotFrames.Facets.EnergyTypeFrames, "Shotgun", 1, "1458010786")
	checkTypeFrames(slotFrames.Facets.PowerTypeFrames, "Machine Gun", 1, "1831499663")
	params.Page = new(1)
	if beyond := get(); beyond.TotalCount == nil || *beyond.TotalCount != 1 || len(beyond.Items) != 0 {
		t.Fatalf("expected filtering before pagination, got %+v", beyond)
	}
	params.Page = new(0)
	params.EnergyFrame = new("1322370662")
	if wrongSlot := get(); wrongSlot.TotalCount == nil || *wrongSlot.TotalCount != 0 {
		t.Fatalf("expected an energy frame to require matching the energy weapon, got %+v", wrongSlot)
	}
	params.EnergyFrame = new("1458010786")
	params.KineticType = new("Shotgun")
	if wrongType := get(); wrongType.TotalCount == nil || *wrongType.TotalCount != 0 {
		t.Fatalf("expected the kinetic weapon to match both type and frame, got %+v", wrongType)
	}
	params.IntrinsicFrame, params.KineticType = nil, nil
	params.KineticFrame, params.EnergyFrame, params.PowerFrame = nil, nil, nil

	params.Exotic = new("999")
	noExotic := get()
	if noExotic.TotalCount == nil || *noExotic.TotalCount != 0 || noExotic.Facets == nil ||
		len(noExotic.Facets.Exotic) != 1 || noExotic.Facets.Exotic[0].Value != "500" || noExotic.Facets.Exotic[0].Count != 4 {
		t.Fatalf("expected no matches and the available exotic armor choice, got %+v", noExotic)
	}
	params.Exotic = new("500")
	params.Perk = new("Missing Trait")
	noPerk := get()
	if noPerk.TotalCount == nil || *noPerk.TotalCount != 0 || noPerk.Facets == nil ||
		len(noPerk.Facets.Perk) != 1 || noPerk.Facets.Perk[0].Value != "Opening Shot" || noPerk.Facets.Perk[0].Count != 4 {
		t.Fatalf("expected no matches and the available perk, got %+v", noPerk)
	}
	params.Perk = new("opening shot")
	params.MinimumGames = new(1)
	resp := get()
	if resp.TotalCount == nil || *resp.TotalCount != 0 || resp.UnfilteredTotalCount == nil || *resp.UnfilteredTotalCount != 4 || len(resp.Items) != 0 {
		t.Fatalf("minimum games should hide all zero-match loadouts: %+v", resp)
	}

	for _, match := range []struct{ snapshotID, mode string }{
		{"oldest", gamemode.Trials},
		{"newer", gamemode.QuickPlay},
	} {
		env.seedAggregate(domain.Aggregate{
			ID: "agg-" + match.snapshotID, ActivityID: "activity-" + match.snapshotID,
			CharacterIDs: []string{characterID}, SnapshotIDs: []string{match.snapshotID}, CreatedAt: now,
			ActivityDetails: domain.ActivityInfo{EstimatedGameMode: match.mode, Period: now},
			SnapshotLinks: map[string]domain.SnapshotLink{
				characterID: {CharacterID: characterID, SnapshotID: match.snapshotID, UserID: userID},
			},
			Performance: map[string]domain.Performance{characterID: buildE2EPerformance(12, 6, 3, 0)},
		})
	}
	params.GameMode = new(api.GameModeTrials)
	params.SortBy = new(api.SortByMatchesPlayed)
	params.SortDir = new(api.GetSnapshotsParamsSortDir("asc"))
	params.Count = new(10)
	params.MinimumGames = nil
	modeOnly := get()
	if len(modeOnly.Items) != 1 || modeOnly.Items[0].ID != "oldest" {
		t.Fatalf("expected only builds with Trials matches when the minimum is omitted, got %+v", modeOnly.Items)
	}
	params.MinimumGames = new(0)
	withZero := get()
	if withZero.TotalCount == nil || *withZero.TotalCount != 4 || len(withZero.Items) != 4 ||
		withZero.Items[0].ID != "no-frame" || withZero.Items[3].ID != "oldest" {
		t.Fatalf("expected all four builds sorted by Trials matches, got %+v", withZero)
	}
	if withZero.Count == nil || (*withZero.Count)["newer"] != 0 || (*withZero.Count)["oldest"] != 1 || withZero.Stats == nil {
		t.Fatalf("expected Trials-only counts and stats, got %+v", withZero)
	}
	newerKills, oldestKills := (*withZero.Stats)["newer"].Kills, (*withZero.Stats)["oldest"].Kills
	if newerKills == nil || newerKills.Value == nil || *newerKills.Value != 0 ||
		oldestKills == nil || oldestKills.Value == nil || *oldestKills.Value != 12 {
		t.Fatalf("expected 0 kills for the Quickplay-only build and 12 for the Trials build, got %+v / %+v", newerKills, oldestKills)
	}

	params.SortDir = new(api.GetSnapshotsParamsSortDir("invalid"))
	bad, err := env.client.GetSnapshotsWithResponse(env.ctx, &params)
	requireStatus(t, "GetSnapshots invalid sortDir", http.StatusBadRequest, bad, err)

	t.Run("type-frame facets honor exotic perk and search filters", func(t *testing.T) {
		const (
			scopedUser      = "library-facet-filter-user"
			scopedCharacter = "library-facet-filter-character"
			rapidFire       = 1909038036
		)
		framedWeapon := func(hash int64, name, weaponType string, frame int, frameName, perkName string) domain.ItemSnapshot {
			return domain.ItemSnapshot{ItemHash: hash, Details: domain.ItemProperties{
				BaseInfo:   domain.BaseItemInfo{Name: name, ItemTypeDisplayName: weaponType, TierType: domain.LegendaryTierType},
				HasSockets: true,
				Sockets: []domain.Socket{
					{PlugHash: 123, Name: perkName, ItemTypeDisplayName: "Trait", IsVisible: new(true), IsEnabled: new(true)},
					{PlugHash: frame, Name: frameName, ItemTypeDisplayName: "Intrinsic", IsVisible: new(true), IsEnabled: new(true)},
				},
			}}
		}
		for i, entry := range []struct {
			id         string
			name       string
			weaponType string
			frame      int
			frameName  string
			exoticHash int64
			perkName   string
		}{
			{"match", "Arena", "Hand Cannon", lightweight, "Lightweight Frame", 500, "Opening Shot"},
			{"wrong-exotic", "Arena", "Hand Cannon", precision, "Precision Frame", 600, "Opening Shot"},
			{"wrong-perk", "Arena", "Pulse Rifle", rapidFire, "Rapid-Fire Frame", 500, "Snapshot Sights"},
			{"wrong-search", "Trials", "Scout Rifle", precision, "Precision Frame", 500, "Opening Shot"},
		} {
			_, err := env.snapshots.Create(env.ctx, domain.CharacterSnapshot{
				ID: entry.id, UserID: scopedUser, CharacterID: scopedCharacter,
				CreatedAt: now.Add(time.Duration(i) * time.Minute), Name: entry.name,
				Loadout: domain.Loadout{
					inventory.KineticKey: framedWeapon(100+int64(i), "Weapon", entry.weaponType, entry.frame, entry.frameName, entry.perkName),
					inventory.HelmetArmorKey: {
						ItemHash: entry.exoticHash, Name: "Exotic Helm",
						Details: domain.ItemProperties{BaseInfo: domain.BaseItemInfo{TierType: domain.ExoticTierType}},
					},
				},
			})
			if err != nil {
				t.Fatal(err)
			}
		}

		filteredParams := api.GetSnapshotsParams{
			UserID: scopedUser, CharacterID: scopedCharacter, MinimumGames: new(0),
			Search: new("arena"), Exotic: new("500"), Perk: new("opening shot"),
		}
		resp, err := env.client.GetSnapshotsWithResponse(env.ctx, &filteredParams)
		requireStatus(t, "GetSnapshots type-frame filter scoping", http.StatusOK, resp, err)
		got := (*api.GetSnapshots200JSONResponse)(requirePayload(t, "GetSnapshots type-frame filter scoping", resp.Body, resp.JSON200))
		if got.TotalCount == nil || *got.TotalCount != 1 || got.Facets == nil || got.Facets.KineticTypeFrames == nil {
			t.Fatalf("expected 1 matching loadout with kineticTypeFrames, got %+v", got)
		}
		groups := *got.Facets.KineticTypeFrames
		if len(groups) != 1 || groups[0].Value != "Hand Cannon" || groups[0].Count != 1 ||
			len(groups[0].Frames) != 1 || groups[0].Frames[0].Value != "1458010786" || groups[0].Frames[0].Count != 1 {
			t.Fatalf("expected only the matching Hand Cannon / Lightweight Frame group, got %+v", groups)
		}
	})

	t.Run("cross-slot weaponType and weaponFrame match any slot on same weapon", func(t *testing.T) {
		const (
			crossUser      = "library-cross-slot-user"
			crossCharacter = "library-cross-slot-character"
			adaptive       = 1909038036
		)
		framedWeapon := func(hash int64, weaponType string, frame int, frameName string) domain.ItemSnapshot {
			return domain.ItemSnapshot{ItemHash: hash, Details: domain.ItemProperties{
				BaseInfo:   domain.BaseItemInfo{Name: weaponType, ItemTypeDisplayName: weaponType, TierType: domain.LegendaryTierType},
				HasSockets: true,
				Sockets: []domain.Socket{
					{PlugHash: frame, Name: frameName, ItemTypeDisplayName: "Intrinsic", IsVisible: new(true), IsEnabled: new(true)},
				},
			}}
		}
		for i, entry := range []struct {
			id      string
			loadout domain.Loadout
		}{
			{"kinetic-agg", domain.Loadout{inventory.KineticKey: framedWeapon(100, "Hand Cannon", aggressive, "Aggressive Frame")}},
			{"energy-agg", domain.Loadout{inventory.EnergyKey: framedWeapon(200, "Hand Cannon", aggressive, "Aggressive Frame")}},
			{"both-agg", domain.Loadout{
				inventory.KineticKey: framedWeapon(100, "Hand Cannon", aggressive, "Aggressive Frame"),
				inventory.EnergyKey:  framedWeapon(200, "Hand Cannon", aggressive, "Aggressive Frame"),
			}},
			{"power-agg", domain.Loadout{
				inventory.PowerKey: framedWeapon(301, "Hand Cannon", aggressive, "Aggressive Frame"),
			}},
			{"split", domain.Loadout{
				inventory.KineticKey: framedWeapon(101, "Hand Cannon", adaptive, "Adaptive Frame"),
				inventory.PowerKey:   framedWeapon(300, "Rocket Launcher", aggressive, "Aggressive Frame"),
			}},
		} {
			_, err := env.snapshots.Create(env.ctx, domain.CharacterSnapshot{
				ID: entry.id, UserID: crossUser, CharacterID: crossCharacter,
				CreatedAt: now.Add(time.Duration(i) * time.Minute), Name: entry.id, Loadout: entry.loadout,
			})
			if err != nil {
				t.Fatal(err)
			}
		}

		crossParams := api.GetSnapshotsParams{
			UserID: crossUser, CharacterID: crossCharacter, MinimumGames: new(0),
			WeaponType: new("hand cannon"), WeaponFrame: new("aggressive frame"),
		}
		resp, err := env.client.GetSnapshotsWithResponse(env.ctx, &crossParams)
		requireStatus(t, "GetSnapshots cross-slot weaponType/weaponFrame", http.StatusOK, resp, err)
		got := (*api.GetSnapshots200JSONResponse)(requirePayload(t, "GetSnapshots cross-slot weaponType/weaponFrame", resp.Body, resp.JSON200))
		if got.TotalCount == nil || *got.TotalCount != 4 || len(got.Items) != 4 {
			t.Fatalf("expected 4 deduplicated cross-slot Aggressive Hand Cannon loadouts, got %+v", got)
		}
		wantIDs := []string{"power-agg", "both-agg", "energy-agg", "kinetic-agg"}
		for i, wantID := range wantIDs {
			if got.Items[i].ID != wantID {
				t.Fatalf("item[%d] = %q, want %q (all: %+v)", i, got.Items[i].ID, wantID, got.Items)
			}
		}
	})
}
