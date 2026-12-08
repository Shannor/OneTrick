package session

import (
	"oneTrick/core/domain"
	"oneTrick/core/inventory"
	"slices"
	"testing"
)

func TestDetailLoadoutsShareWeaponAndSubclassPreviews(t *testing.T) {
	enhancementHash := uint32(enhancement1PlugHash)
	snapshot := domain.CharacterSnapshot{
		ID: "snap", Name: "Trials", CharacterID: "hunter",
		Loadout: domain.Loadout{
			inventory.PowerKey: {ItemHash: 3, Name: "Rocket Launcher"},
			inventory.KineticKey: {
				Name: "  Pulse Rifle  ", BucketHash: new(int64(inventory.Kinetic)),
				Details: domain.ItemProperties{
					BaseInfo: domain.BaseItemInfo{
						ItemHash: 1, InstanceID: "instance", TierType: exoticTierType,
						ItemTypeDisplayName: "Pulse Rifle", Icon: "/base.png",
						StyleBasicInfo: &domain.BaseItemInfo{Icon: " /style.png "},
					},
					Sockets: []domain.Socket{
						{PlugHash: int(enhancementHash), IsEnabled: new(true)},
						{PlugHash: emptyCatalystSocketHash, Name: "Empty Catalyst", IsEnabled: new(true), IsVisible: new(true)},
						{PlugHash: 20, Name: "Upgraded Masterwork", IsEnabled: new(true), IsVisible: new(true), Icon: " /catalyst.png "},
						{PlugHash: 21, ItemTypeDisplayName: "Barrel", IsEnabled: new(true), IsVisible: new(true)},
						{PlugHash: 22, ItemTypeDisplayName: "Trait", IsEnabled: new(true), IsVisible: new(false)},
					},
				},
			},
			inventory.SubClassKey: {ItemHash: 2, Details: domain.ItemProperties{
				BaseInfo: domain.BaseItemInfo{Icon: " /subclass.png "},
				Sockets:  []domain.Socket{{PlugHash: 30, ItemTypeDisplayName: "Solar Super", IsEnabled: new(true), IsVisible: new(true)}},
			}},
		},
		Stats: map[string]domain.ClassStat{
			"power": {Name: "Power", Value: 200}, "health": {Name: "Health", Value: 42},
			"build": {Name: "Class", Value: 80}, "unnamed": {Value: 10},
		},
	}

	owner, companion := projectOwnerLoadout(snapshot), projectCompanionLoadout(snapshot)
	if owner.ID != "snap" || owner.CharacterID != "hunter" || owner.Name != "Trials" {
		t.Fatalf("unexpected owner loadout: %+v", owner)
	}
	if owner.Subclass == nil || owner.Subclass.ItemHash != 2 || owner.Subclass.Super == nil || owner.Subclass.Super.PlugHash != 30 {
		t.Fatalf("unexpected owner subclass: %+v", owner.Subclass)
	}
	if companion.Subclass == nil || *companion.Subclass != (SessionSubclassPreview{Name: "Subclass", Icon: "/subclass.png"}) {
		t.Fatalf("unexpected companion subclass: %+v", companion.Subclass)
	}
	if len(owner.Weapons) != 2 || len(companion.Weapons) != 2 || owner.Weapons[1].ItemHash != 3 || companion.Weapons[1].ItemHash != 3 {
		t.Fatalf("expected kinetic then power: %+v / %+v", owner.Weapons, companion.Weapons)
	}
	weapon := owner.Weapons[0]
	if weapon.BucketHash != inventory.Kinetic || weapon.InstanceID != "instance" || weapon.CatalystState != CatalystStateActive {
		t.Fatalf("unexpected owner weapon: %+v", weapon)
	}
	if len(weapon.Sockets) != 2 || weapon.Sockets[0].PlugHash != 20 || weapon.Sockets[0].Icon != "/catalyst.png" || weapon.Sockets[1].PlugHash != 21 {
		t.Fatalf("unexpected visible sockets: %+v", weapon.Sockets)
	}
	want := SessionWeaponPreview{ItemHash: 1, Name: "Pulse Rifle", Icon: "/style.png", IsEnhanced: true, HasActiveCatalyst: true}
	if got := companion.Weapons[0]; got != want || got != weapon.preview() {
		t.Fatalf("got weapon preview %+v, want %+v", got, want)
	}
	if expected := []SessionClassStat{{Name: "Class", Value: 80}, {Name: "Health", Value: 42}}; !slices.Equal(owner.Stats, expected) {
		t.Fatalf("got stats %+v, want %+v", owner.Stats, expected)
	}
	if snapshot.Loadout[inventory.KineticKey].Details.Sockets[2].Icon != " /catalyst.png " {
		t.Fatal("projection mutated the snapshot's socket")
	}
}

func TestWeaponPreviewCatalystStates(t *testing.T) {
	for _, tc := range []struct {
		name    string
		sockets []domain.Socket
		want    CatalystState
	}{
		{name: "none", want: CatalystStateNone},
		{name: "empty", sockets: []domain.Socket{{PlugHash: emptyCatalystSocketHash, IsEnabled: new(true)}}, want: CatalystStateEmpty},
		{name: "disabled", sockets: []domain.Socket{{Name: "Catalyst", IsEnabled: new(false)}}, want: CatalystStateNone},
		{name: "active", sockets: []domain.Socket{{Name: "Catalyst", IsEnabled: new(true)}}, want: CatalystStateActive},
	} {
		t.Run(tc.name, func(t *testing.T) {
			weapon := projectWeapon(domain.ItemSnapshot{Details: domain.ItemProperties{
				BaseInfo: domain.BaseItemInfo{TierTypeName: "Exotic"},
				Sockets:  tc.sockets,
			}})
			if weapon.CatalystState != tc.want || weapon.preview().HasActiveCatalyst != (tc.want == CatalystStateActive) {
				t.Fatalf("unexpected catalyst state %q and preview %+v", weapon.CatalystState, weapon.preview())
			}
		})
	}
}
