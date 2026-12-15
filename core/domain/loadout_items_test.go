package domain

import (
	"oneTrick/core/inventory"
	"slices"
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

func TestResolveTierTypeAndExoticArmorLookup(t *testing.T) {
	if got := ResolveTierType(ExoticTierType, "", ""); got != ExoticTierType {
		t.Fatalf("got %d, want %d", got, ExoticTierType)
	}
	if got := ResolveTierType(0, "Exotic", ""); got != ExoticTierType {
		t.Fatalf("got %d, want %d", got, ExoticTierType)
	}
	if got := ResolveTierType(0, "", "Exotic Leg Armor"); got != ExoticTierType {
		t.Fatalf("got %d, want %d", got, ExoticTierType)
	}
	if got := ResolveTierType(0, "", "Legendary Helmet"); got != LegendaryTierType {
		t.Fatalf("got %d, want %d", got, LegendaryTierType)
	}
	if got := ResolveTierType(0, "", "Unknown"); got != 0 {
		t.Fatalf("got %d, want 0", got)
	}

	legacyLoadout := Loadout{
		inventory.HelmetArmorKey: {ItemHash: 1001, Name: "Legendary Helm"},
		inventory.LegArmorKey:    {ItemHash: 2002, Name: "St0mp-EE5"},
	}
	if _, _, ok := legacyLoadout.FindInlineExoticArmor(); ok {
		t.Fatal("did not expect inline exotic armor when tierType is unset")
	}
	bucket, item, ok := legacyLoadout.FindExoticArmor(func(hash int64) int32 {
		if hash == 2002 {
			return ExoticTierType
		}
		return LegendaryTierType
	})
	if !ok || bucket != inventory.LegArmorKey || item.ItemHash != 2002 {
		t.Fatalf("unexpected fallback exotic armor: ok=%v bucket=%q item=%+v", ok, bucket, item)
	}
}

func TestItemSnapshotUniquePerkHashes(t *testing.T) {
	item := ItemSnapshot{
		Details: ItemProperties{
			Perks: []Perk{
				{Hash: 300},
				{Hash: 0},
				{Hash: 100},
				{Hash: 300},
				{Hash: 200},
			},
		},
	}
	want := []int64{100, 200, 300}
	if got := item.UniquePerkHashes(); !slices.Equal(got, want) {
		t.Fatalf("UniquePerkHashes() = %v, want %v", got, want)
	}
	if got := (ItemSnapshot{}).UniquePerkHashes(); got != nil {
		t.Fatalf("expected nil perk hashes for empty item, got %v", got)
	}
}

func TestNormalizeBungieIconURL(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{in: "", want: ""},
		{in: "  " + bungieAssetBaseURL + "  ", want: ""},
		{in: "/common/icon.png", want: bungieAssetBaseURL + "/common/icon.png"},
		{in: "common/icon.png", want: bungieAssetBaseURL + "/common/icon.png"},
		{in: "https://www.bungie.net/common/icon.png", want: "https://www.bungie.net/common/icon.png"},
	}
	for _, tc := range cases {
		if got := NormalizeBungieIconURL(tc.in); got != tc.want {
			t.Errorf("NormalizeBungieIconURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestWeaponTraitPerks(t *testing.T) {
	t.Run("extracts visible enabled trait and origin trait sockets while filtering non-trait noise", func(t *testing.T) {
		item := ItemSnapshot{
			Details: ItemProperties{
				HasSockets: true,
				Sockets: []Socket{
					{PlugHash: 10, Name: "Lightweight Frame", ItemTypeDisplayName: "Intrinsic", IsEnabled: new(true), IsVisible: new(true)},
					{PlugHash: 11, Name: "Smallbore", ItemTypeDisplayName: "Barrel", IsEnabled: new(true), IsVisible: new(true)},
					{PlugHash: 12, Name: "Accurized Rounds", ItemTypeDisplayName: "Magazine", IsEnabled: new(true), IsVisible: new(true)},
					{PlugHash: 101, Name: "Slideshot", Icon: "/icons/slideshot.png", ItemTypeDisplayName: "Trait", IsEnabled: new(true), IsVisible: new(true)},
					{PlugHash: 101, Name: "Slideshot", Icon: "/icons/slideshot.png", ItemTypeDisplayName: "Trait", IsEnabled: new(true), IsVisible: new(true)},
					{PlugHash: 102, Name: "Precision Instrument", Icon: "https://www.bungie.net/icons/pi.png", ItemTypeDisplayName: "Enhanced Trait", IsEnabled: new(true), IsVisible: new(true)},
					{PlugHash: 103, Name: "Alacrity", Icon: "/icons/alacrity.png", ItemTypeTieredDisplayName: "Common Origin Trait", IsEnabled: new(true), IsVisible: new(true)},
					{PlugHash: 104, Name: "Hidden Trait", ItemTypeDisplayName: "Trait", IsEnabled: new(true), IsVisible: new(false)},
					{PlugHash: 105, Name: "Disabled Trait", ItemTypeDisplayName: "Trait", IsEnabled: new(false), IsVisible: new(true)},
					{PlugHash: 106, Name: "Empty Origin Trait", ItemTypeDisplayName: "Origin Trait", IsEnabled: new(true), IsVisible: new(true)},
					{PlugHash: 107, Name: "Kill Clip", ItemTypeDisplayName: "Empty Trait Socket", IsEnabled: new(true), IsVisible: new(true)},
					{PlugHash: 108, Name: "Range Masterwork", ItemTypeDisplayName: "Tier 10 Weapon", IsEnabled: new(true), IsVisible: new(true)},
					{PlugHash: 109, Name: "Ballistics", ItemTypeDisplayName: "Weapon Mod", IsEnabled: new(true), IsVisible: new(true)},
					{PlugHash: 110, Name: "Superblack", ItemTypeDisplayName: "Shader", IsEnabled: new(true), IsVisible: new(true)},
				},
				Perks: []Perk{
					{Hash: 999, Name: "Should Not Leak When Sockets Present"},
				},
			},
		}

		want := []WeaponTraitPerk{
			{Hash: 101, Name: "Slideshot", Icon: bungieAssetBaseURL + "/icons/slideshot.png"},
			{Hash: 102, Name: "Precision Instrument", Icon: "https://www.bungie.net/icons/pi.png"},
			{Hash: 103, Name: "Alacrity", Icon: bungieAssetBaseURL + "/icons/alacrity.png"},
		}
		if got := item.WeaponTraitPerks(); !slices.Equal(got, want) {
			t.Fatalf("WeaponTraitPerks() = %+v, want %+v", got, want)
		}
	})

	t.Run("does not fall back to perks when sockets are present but contain no traits", func(t *testing.T) {
		item := ItemSnapshot{
			Details: ItemProperties{
				HasSockets: true,
				Sockets: []Socket{
					{PlugHash: 10, Name: "Intrinsic", ItemTypeDisplayName: "Intrinsic", IsEnabled: new(true), IsVisible: new(true)},
				},
				Perks: []Perk{
					{Hash: 500, Name: "Intrinsic Sandbox Perk"},
				},
			},
		}
		if got := item.WeaponTraitPerks(); len(got) != 0 {
			t.Fatalf("expected no trait perks when sockets have no trait plugs, got %+v", got)
		}
	})

	t.Run("falls back to Details.Perks for legacy snapshots without socket metadata", func(t *testing.T) {
		item := ItemSnapshot{
			Details: ItemProperties{
				Perks: []Perk{
					{Hash: 0, Name: "Zero Hash"},
					{Hash: 201, Name: "  Kill Clip  ", IconPath: "/icons/killclip.png"},
					{Hash: 201, Name: "Kill Clip", IconPath: "/icons/killclip.png"},
					{Hash: 202, Name: "   "},
				},
			},
		}
		want := []WeaponTraitPerk{
			{Hash: 201, Name: "Kill Clip", Icon: bungieAssetBaseURL + "/icons/killclip.png"},
		}
		if got := item.WeaponTraitPerks(); !slices.Equal(got, want) {
			t.Fatalf("legacy WeaponTraitPerks() = %+v, want %+v", got, want)
		}
	})
}
