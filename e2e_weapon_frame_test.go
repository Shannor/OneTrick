package main

import (
	"net/http"
	"oneTrick/api"
	"oneTrick/core/domain"
	"oneTrick/core/gamemode"
	"oneTrick/core/inventory"
	"slices"
	"strconv"
	"testing"
	"time"
)

func TestE2E_VerifiedWeaponFrames(t *testing.T) {
	env := newE2EEnv(t)
	const (
		userID      = "weapon-frame-user"
		characterID = "weapon-frame-character"
		aceHash     = 347366834
		mementoMori = 647617635
		lightweight = 1458010786
		b7Hash      = 3146657388
		dynamicHeat = 1611330137
		unknownHash = 123456
	)
	env.seedUser(e2eSeedUser{
		ID: userID, MemberID: "90000153", PrimaryMembershipID: "4611686018499000153",
		DisplayName: "Frame Tester", UniqueName: "Frame Tester#0153",
		Characters: []domain.Character{{ID: characterID, Class: "Hunter"}},
	})
	for _, definition := range []struct {
		hash           int64
		name, itemType string
		tier           int32
	}{
		{e2eRoseItemHash, "Rose", "Hand Cannon", domain.LegendaryTierType},
		{aceHash, "Ace of Spades", "Hand Cannon", domain.ExoticTierType},
		{lightweight, "Lightweight Frame", "Intrinsic", 0},
	} {
		err := env.setDocument("d2ItemDefinitions", strconv.FormatInt(definition.hash, 10), map[string]any{
			"hash":                definition.hash,
			"displayProperties":   map[string]any{"name": definition.name},
			"itemTypeDisplayName": definition.itemType,
			"inventory":           map[string]any{"tierType": definition.tier},
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	now := time.Now().UTC()
	builds := []struct {
		id, name, socketName, socketType string
		hash                             int64
		tier                             int32
		plug                             int
		verified                         bool
	}{
		{"rose-legacy", "Rose", "Lightweight Frame", "", e2eRoseItemHash, 0, lightweight, true},
		{"ace-legacy", "Ace of Spades", "Memento Mori", "Intrinsic", aceHash, 0, mementoMori, false},
		{"dynamic", "Modified B-7 Pistol", "Dynamic Heat Weapon", "Intrinsic", b7Hash, domain.LegendaryTierType, dynamicHeat, true},
		{"unknown", "Unknown weapon", "Lightweight Frame", "Intrinsic", unknownHash, 0, lightweight, false},
	}
	for i, build := range builds {
		period := now.Add(-time.Duration(i+1) * time.Hour)
		hash := strconv.FormatInt(build.hash, 10)
		env.seedSnapshot(domain.CharacterSnapshot{
			ID: build.id, Name: build.name, UserID: userID, CharacterID: characterID, CreatedAt: period,
			Loadout: domain.Loadout{inventory.KineticKey: {
				ItemHash: build.hash,
				Details: domain.ItemProperties{
					BaseInfo:   domain.BaseItemInfo{Name: build.name, TierType: build.tier, ItemTypeDisplayName: "Hand Cannon"},
					HasSockets: true,
					Sockets: []domain.Socket{{
						PlugHash: build.plug, Name: build.socketName, ItemTypeDisplayName: build.socketType,
						IsVisible: new(true), IsEnabled: new(true),
					}},
				},
			}},
		})
		performance := buildE2EPerformance(10, 5, 0, 0)
		weapon := performance.Weapons[strconv.FormatInt(e2eRoseItemHash, 10)]
		weapon.ReferenceID = build.hash
		weapon.Display.Name = build.name
		performance.Weapons = map[string]domain.WeaponMetrics{hash: weapon}
		env.seedAggregate(domain.Aggregate{
			ID: "aggregate-" + build.id, ActivityID: "990001530" + strconv.Itoa(i),
			CharacterIDs: []string{characterID}, SnapshotIDs: []string{build.id}, CreatedAt: period,
			ActivityDetails: domain.ActivityInfo{EstimatedGameMode: gamemode.Trials, Period: period},
			SnapshotLinks: map[string]domain.SnapshotLink{
				characterID: {CharacterID: characterID, SnapshotID: build.id, UserID: userID, ConfidenceLevel: domain.ConfidenceHigh},
			},
			Performance: map[string]domain.Performance{characterID: performance},
		})
	}

	tel, err := env.client.GetCharacterTelemetryWithResponse(env.ctx, userID, characterID, nil)
	requireStatus(t, "GetCharacterTelemetry", http.StatusOK, tel, err)
	telemetry := requirePayload(t, "GetCharacterTelemetry", tel.Body, tel.JSON200)
	for _, build := range builds {
		check := func(source string, weapon *api.TelemetryWeaponSummary) {
			t.Helper()
			if weapon == nil || weapon.IntrinsicFrame == nil || weapon.IntrinsicFrame.Hash != int64(build.plug) {
				t.Fatalf("%s %s: expected legacy intrinsic %d, got %+v", source, build.id, build.plug, weapon)
			}
			if !build.verified {
				if weapon.WeaponFrame != nil {
					t.Fatalf("%s %s: expected verified frame to be omitted, got %+v", source, build.id, weapon.WeaponFrame)
				}
				return
			}
			if weapon.WeaponFrame == nil || weapon.WeaponFrame.Hash != int64(build.plug) || weapon.WeaponFrame.Name != build.socketName {
				t.Fatalf("%s %s: expected verified frame %q (%d), got %+v", source, build.id, build.socketName, build.plug, weapon.WeaponFrame)
			}
		}
		check("equipped snapshot", telemetry.Snapshots[build.id].Kinetic)
		check("weapon dictionary", new(telemetry.Weapons[strconv.FormatInt(build.hash, 10)]))
	}

	params := api.GetSnapshotsParams{UserID: userID, CharacterID: characterID}
	get := func() api.GetSnapshots200JSONResponse {
		t.Helper()
		resp, err := env.client.GetSnapshotsWithResponse(env.ctx, &params)
		requireStatus(t, "GetSnapshots", http.StatusOK, resp, err)
		return api.GetSnapshots200JSONResponse(*requirePayload(t, "GetSnapshots", resp.Body, resp.JSON200))
	}
	library := get()
	if library.Facets == nil || library.Facets.KineticFrame == nil {
		t.Fatal("expected kinetic frame facets")
	}
	for _, facets := range [][]api.SnapshotFacetOption{*library.Facets.KineticFrame, library.Facets.IntrinsicFrame} {
		if len(facets) != 2 || !slices.ContainsFunc(facets, func(choice api.SnapshotFacetOption) bool {
			return choice.Value == "1458010786" && choice.Count == 1
		}) || !slices.ContainsFunc(facets, func(choice api.SnapshotFacetOption) bool {
			return choice.Value == "1611330137" && choice.Count == 1
		}) {
			t.Fatalf("expected only Lightweight Frame and Dynamic Heat Weapon, got %+v", facets)
		}
	}
	params.KineticFrame = new("1611330137")
	if matches := get().Items; len(matches) != 1 || matches[0].ID != "dynamic" {
		t.Fatalf("expected the verified Dynamic Heat Weapon loadout, got %+v", matches)
	}
	params.KineticFrame = nil
	params.IntrinsicFrame = new("647617635")
	if matches := get().Items; len(matches) != 0 {
		t.Fatalf("expected Memento Mori to be excluded from frame filtering, got %+v", matches)
	}
}
