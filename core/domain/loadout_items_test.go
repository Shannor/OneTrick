package domain

import (
	"oneTrick/core/inventory"
	"testing"
)

func TestItemSnapshotLegacyFieldFallbacks(t *testing.T) {
	item := ItemSnapshot{
		Name: " Pulse Rifle ", BucketHash: new(int64(inventory.Kinetic)),
		Details: ItemProperties{BaseInfo: BaseItemInfo{ItemHash: 123, Name: "   "}},
	}
	if item.DisplayName() != "Pulse Rifle" || item.EffectiveItemHash() != 123 || item.EffectiveBucketHash() != inventory.Kinetic {
		t.Fatalf("unexpected effective item fields: %+v", item)
	}
	item.ItemHash = 456
	item.Details.BaseInfo.BucketHash = inventory.SubClass
	item.Details.BaseInfo.Name = " Solar "
	if item.DisplayName() != "Solar" || item.EffectiveItemHash() != 456 ||
		item.EffectiveBucketHash() != inventory.SubClass || !item.IsNonWeapon() {
		t.Fatalf("unexpected item fields after adding nested metadata: %+v", item)
	}
}

func TestItemPropertiesDisplayIcon(t *testing.T) {
	props := ItemProperties{
		BaseInfo: BaseItemInfo{
			ItemTypeDisplayName: "Pulse Rifle", Icon: " /base.png ",
			StyleBasicInfo: &BaseItemInfo{Icon: " /style.png "},
		},
		Sockets: []Socket{
			{ItemTypeDisplayName: "Ornament", IsEnabled: new(true), IsVisible: new(false), Icon: "/hidden.png"},
			{ItemTypeDisplayName: "Ornament", IsEnabled: new(true), IsVisible: new(true), Icon: bungieAssetBaseURL},
			{ItemTypeDisplayName: "Pulse Rifle", IsEnabled: new(true), IsVisible: new(true), Icon: " /legacy.png "},
		},
	}
	if got := props.DisplayIcon(); got != "/style.png" {
		t.Fatalf("got %q, want the styled asset", got)
	}
	props.BaseInfo.StyleBasicInfo.Icon = " " + bungieAssetBaseURL + " "
	if got := props.DisplayIcon(); got != "/legacy.png" {
		t.Fatalf("got %q, want the visible legacy ornament", got)
	}
	props.Sockets = nil
	if got := props.DisplayIcon(); got != "/base.png" {
		t.Fatalf("got %q, want the base asset", got)
	}
	props.BaseInfo.Icon = bungieAssetBaseURL
	if got := props.DisplayIcon(); got != "" {
		t.Fatalf("got %q, want no asset for a bare host URL", got)
	}
}

func TestItemPropertiesSuperSocket(t *testing.T) {
	props := ItemProperties{Sockets: []Socket{
		{Name: "Hidden", ItemTypeDisplayName: "Solar Super", IsEnabled: new(true), IsVisible: new(false)},
		{Name: "Solar", ItemTypeDisplayName: "Solar Super", IsEnabled: new(true), IsVisible: new(true), Icon: " /super.png "},
	}}
	got := props.SuperSocket()
	if got == nil || got.Name != "Solar" || got.Icon != "/super.png" || props.Sockets[1].Icon != " /super.png " {
		t.Fatalf("unexpected super or mutated source socket: %+v", got)
	}
}

func TestItemSnapshotEnhancements(t *testing.T) {
	enhancementHash := uint32(enhancement1PlugHash)
	empty := Socket{PlugHash: emptyEnhancementSocketHash, Name: "Enhancement 1", IsEnabled: new(true)}
	active := Socket{PlugHash: int(enhancementHash), IsEnabled: new(true)}
	if empty.IsEnhancement() || !active.IsEnhancement() {
		t.Fatal("expected the enhancement hash to distinguish an active socket from a placeholder")
	}
	item := ItemSnapshot{Details: ItemProperties{Sockets: []Socket{empty, active}}}
	if !item.IsEnhancedWeapon() {
		t.Fatal("expected enhanced weapon")
	}
	item.Details.BaseInfo.BucketHash = inventory.SubClass
	if item.IsEnhancedWeapon() {
		t.Fatal("subclass should not count as an enhanced weapon")
	}
}

func TestItemSnapshotCatalystState(t *testing.T) {
	empty := Socket{PlugHash: emptyCatalystSocketHash, Name: "Exotic Catalyst", IsEnabled: new(true)}
	active := Socket{Name: "Upgraded Masterwork", IsEnabled: new(true)}
	disabled := Socket{Name: "Catalyst", IsEnabled: new(false)}
	for _, tc := range []struct {
		name    string
		base    BaseItemInfo
		sockets []Socket
		want    CatalystState
	}{
		{name: "placeholder wins over name", base: BaseItemInfo{TierType: exoticTierType}, sockets: []Socket{empty, disabled}, want: CatalystStateEmpty},
		{name: "active wins over placeholder", base: BaseItemInfo{TierTypeName: "Exotic"}, sockets: []Socket{empty, active}, want: CatalystStateActive},
		{name: "non-exotic", sockets: []Socket{active}, want: CatalystStateNone},
		{name: "disabled", base: BaseItemInfo{TierType: exoticTierType}, sockets: []Socket{disabled}, want: CatalystStateNone},
		{name: "subclass", base: BaseItemInfo{BucketHash: inventory.SubClass, TierType: exoticTierType}, sockets: []Socket{active}, want: CatalystStateNone},
	} {
		t.Run(tc.name, func(t *testing.T) {
			item := ItemSnapshot{Details: ItemProperties{BaseInfo: tc.base, Sockets: tc.sockets}}
			if got := item.CatalystState(); got != tc.want {
				t.Fatalf("got catalyst state %q, want %q", got, tc.want)
			}
		})
	}
}
