package domain

import (
	"oneTrick/core/inventory"
	"testing"
)

func boolPtr(v bool) *bool { return &v }

func TestResolveWeaponTraitPerks(t *testing.T) {
	t.Run("missing sockets marks unavailable", func(t *testing.T) {
		item := ItemSnapshot{ItemHash: 100}
		traits, avail := item.ResolveWeaponTraitPerks(nil)
		if avail || len(traits) != 0 {
			t.Fatalf("expected unavailable empty traits, got avail=%v traits=%+v", avail, traits)
		}
	})

	t.Run("extracts typed column traits and origin trait and ignores disabled or non-trait sockets", func(t *testing.T) {
		item := ItemSnapshot{
			ItemHash: 100,
			Details: ItemProperties{
				Sockets: []Socket{
					{PlugHash: 11, Name: "Opening Shot", ItemTypeDisplayName: "Trait", IsEnabled: boolPtr(true), IsVisible: boolPtr(true)},
					{PlugHash: 12, Name: "Eye of the Storm", ItemTypeDisplayName: "Enhanced Trait", IsEnabled: boolPtr(true), IsVisible: boolPtr(true)},
					{PlugHash: 13, Name: "Alacrity", ItemTypeDisplayName: "Origin Trait", IsEnabled: boolPtr(true), IsVisible: boolPtr(true)},
					{PlugHash: 14, Name: "Disabled Perk", ItemTypeDisplayName: "Trait", IsEnabled: boolPtr(false), IsVisible: boolPtr(true)},
					{PlugHash: 15, Name: "Accurized Rounds", ItemTypeDisplayName: "Magazine", IsEnabled: boolPtr(true), IsVisible: boolPtr(true)},
				},
			},
		}
		traits, avail := item.ResolveWeaponTraitPerks(nil)
		if !avail || len(traits) != 3 {
			t.Fatalf("expected 3 available traits, got avail=%v traits=%+v", avail, traits)
		}
		if traits[0].Hash != 11 || traits[1].Hash != 12 || traits[2].Hash != 13 {
			t.Fatalf("unexpected traits: %+v", traits)
		}
	})

	t.Run("falls back to manifest definitions for untyped legacy sockets", func(t *testing.T) {
		item := ItemSnapshot{
			ItemHash: 100,
			Details: ItemProperties{
				Sockets: []Socket{
					{PlugHash: 21, Name: "", IsEnabled: boolPtr(true), IsVisible: boolPtr(true)},
					{PlugHash: 22, Name: "", IsEnabled: boolPtr(true), IsVisible: boolPtr(true)},
				},
			},
		}
		defs := map[int64]ItemManifest{
			21: {Hash: 21, Name: "Keep Away", ItemTypeDisplayName: "Trait", IconURL: "/keep-away.png"},
			22: {Hash: 22, Name: "Fluted Barrel", ItemTypeDisplayName: "Barrel"},
		}
		traits, avail := item.ResolveWeaponTraitPerks(defs)
		if !avail || len(traits) != 1 || traits[0].Hash != 21 || traits[0].Name != "Keep Away" {
			t.Fatalf("unexpected manifest fallback traits: avail=%v traits=%+v", avail, traits)
		}
	})

	t.Run("untyped socket missing from manifest marks unavailable", func(t *testing.T) {
		item := ItemSnapshot{
			ItemHash: 100,
			Details: ItemProperties{
				Sockets: []Socket{
					{PlugHash: 99, IsEnabled: boolPtr(true), IsVisible: boolPtr(true)},
				},
			},
		}
		_, avail := item.ResolveWeaponTraitPerks(map[int64]ItemManifest{})
		if avail {
			t.Fatalf("expected unavailable when untyped plug is missing from manifest")
		}
	})

	t.Run("non-empty sockets with none visible and enabled marks unavailable", func(t *testing.T) {
		item := ItemSnapshot{
			ItemHash: 100,
			Details: ItemProperties{
				Sockets: []Socket{
					{PlugHash: 11, Name: "Opening Shot", ItemTypeDisplayName: "Trait", IsEnabled: boolPtr(true)},
					{PlugHash: 0, Name: "Empty", ItemTypeDisplayName: "Trait", IsEnabled: boolPtr(true), IsVisible: boolPtr(true)},
				},
			},
		}
		_, avail := item.ResolveWeaponTraitPerks(nil)
		if avail {
			t.Fatalf("expected unavailable when no socket is visible and enabled with non-zero plug hash")
		}
	})
}

func TestSubclassChoices(t *testing.T) {
	t.Run("missing sockets marks unavailable", func(t *testing.T) {
		got := (ItemSnapshot{ItemHash: 3001}).SubclassChoices(nil)
		if got.Available {
			t.Fatalf("expected unavailable subclass choices, got %+v", got)
		}
	})

	t.Run("extracts typed super, aspects, and fragments", func(t *testing.T) {
		sub := ItemSnapshot{
			ItemHash: 3001,
			Details: ItemProperties{
				Sockets: []Socket{
					{PlugHash: 101, Name: "Golden Gun", ItemTypeDisplayName: "Super", IsEnabled: boolPtr(true), IsVisible: boolPtr(true)},
					{PlugHash: 202, Name: "Knock 'Em Down", ItemTypeDisplayName: "Solar Aspect", IsEnabled: boolPtr(true), IsVisible: boolPtr(true)},
					{PlugHash: 201, Name: "On Your Mark", ItemTypeDisplayName: "Solar Aspect", IsEnabled: boolPtr(true), IsVisible: boolPtr(true)},
					{PlugHash: 302, Name: "Ember of Mercy", ItemTypeDisplayName: "Solar Fragment", IsEnabled: boolPtr(true), IsVisible: boolPtr(true)},
					{PlugHash: 301, Name: "Ember of Torches", ItemTypeDisplayName: "Solar Fragment", IsEnabled: boolPtr(true), IsVisible: boolPtr(true)},
					{PlugHash: 400, Name: "Healing Grenade", ItemTypeDisplayName: "Grenade", IsEnabled: boolPtr(true), IsVisible: boolPtr(true)},
				},
			},
		}
		got := sub.SubclassChoices(nil)
		if !got.Available {
			t.Fatalf("expected available subclass choices")
		}
		if len(got.Super) != 1 || got.Super[0].Hash != 101 {
			t.Fatalf("unexpected super: %+v", got.Super)
		}
		if len(got.Aspects) != 2 || got.Aspects[0].Hash != 201 || got.Aspects[1].Hash != 202 {
			t.Fatalf("unexpected sorted aspects: %+v", got.Aspects)
		}
		if len(got.Fragments) != 2 || got.Fragments[0].Hash != 301 || got.Fragments[1].Hash != 302 {
			t.Fatalf("unexpected sorted fragments: %+v", got.Fragments)
		}
	})

	t.Run("falls back to manifest definitions for untyped subclass sockets", func(t *testing.T) {
		sub := ItemSnapshot{
			ItemHash: 3001,
			Details: ItemProperties{
				Sockets: []Socket{
					{PlugHash: 111, IsEnabled: boolPtr(true), IsVisible: boolPtr(true)},
					{PlugHash: 222, IsEnabled: boolPtr(true), IsVisible: boolPtr(true)},
					{PlugHash: 333, IsEnabled: boolPtr(true), IsVisible: boolPtr(true)},
				},
			},
		}
		defs := map[int64]ItemManifest{
			111: {Hash: 111, Name: "Daybreak", ItemTypeDisplayName: "Super"},
			222: {Hash: 222, Name: "Icarus Dash", ItemTypeDisplayName: "Solar Aspect"},
			333: {Hash: 333, Name: "Ember of Singeing", ItemTypeDisplayName: "Solar Fragment"},
		}
		got := sub.SubclassChoices(defs)
		if !got.Available || !got.SuperAvailable || len(got.Super) != 1 || len(got.Aspects) != 1 || len(got.Fragments) != 1 {
			t.Fatalf("unexpected manifest fallback subclass choices: %+v", got)
		}
	})

	t.Run("aspects without super keeps super unavailable while aspects and fragments remain available", func(t *testing.T) {
		sub := ItemSnapshot{
			ItemHash: 3001,
			Details: ItemProperties{
				Sockets: []Socket{
					{PlugHash: 201, Name: "On Your Mark", ItemTypeDisplayName: "Solar Aspect", IsEnabled: boolPtr(true), IsVisible: boolPtr(true)},
					{PlugHash: 301, Name: "Ember of Torches", ItemTypeDisplayName: "Solar Fragment", IsEnabled: boolPtr(true), IsVisible: boolPtr(true)},
				},
			},
		}
		got := sub.SubclassChoices(nil)
		if got.Available || got.SuperAvailable {
			t.Fatalf("expected super unavailable when super socket is missing, got %+v", got)
		}
		if !got.AspectsAvailable || !got.FragmentsAvailable {
			t.Fatalf("expected aspects and fragments available, got %+v", got)
		}
	})
}

func TestCharacterSnapshotResolveArmorSets(t *testing.T) {
	setHash := int64(500001)
	setIdx := NewItemSetIndex(map[int64]EquipableItemSetManifest{
		setHash: {
			Hash:     setHash,
			Name:     "Techsec",
			SetItems: []int64{10, 20, 30, 40},
			SetPerks: []ItemSetPerk{
				{RequiredSetCount: 2, SandboxPerkHash: 2002},
				{RequiredSetCount: 4, SandboxPerkHash: 2004},
			},
		},
	})
	perkDefs := map[int64]PerkManifest{
		2002: {Hash: 2002, Name: "Techsec 2pc"},
		2004: {Hash: 2004, Name: "Techsec 4pc"},
	}

	fullArmor := func(helmetHash, gauntletsHash, chestHash, legsHash, classHash int64) Loadout {
		return Loadout{
			inventory.HelmetArmorKey:    {ItemHash: helmetHash},
			inventory.GauntletsArmorKey: {ItemHash: gauntletsHash},
			inventory.ChestArmorKey:     {ItemHash: chestHash},
			inventory.LegArmorKey:       {ItemHash: legsHash},
			inventory.ClassArmorKey:     {ItemHash: classHash},
		}
	}

	t.Run("manifest fallback computes piece count and unlocked perks for older snapshot", func(t *testing.T) {
		snap := CharacterSnapshot{Loadout: fullArmor(10, 20, 30, 99, 100)}
		itemDefs := map[int64]ItemManifest{
			99:  {Hash: 99, Name: "Other Boots"},
			100: {Hash: 100, Name: "Other Cloak"},
		}
		sets, avail := snap.ResolveArmorSets(setIdx, itemDefs, perkDefs)
		if !avail || len(sets) != 1 {
			t.Fatalf("expected 1 available set, got avail=%v sets=%+v", avail, sets)
		}
		if sets[0].PieceCount != 3 || len(sets[0].ActivePerks) != 1 || sets[0].ActivePerks[0].Name != "Techsec 2pc" {
			t.Fatalf("unexpected resolved set: %+v", sets[0])
		}
	})

	t.Run("missing armor slot marks unavailable when stored bonuses are absent", func(t *testing.T) {
		snap := CharacterSnapshot{
			Loadout: Loadout{
				inventory.HelmetArmorKey: {ItemHash: 10},
			},
		}
		_, avail := snap.ResolveArmorSets(setIdx, nil, perkDefs)
		if avail {
			t.Fatalf("expected unavailable when armor slots are missing")
		}
	})

	t.Run("unresolved item manifest hash marks unavailable when inline set hash is nil", func(t *testing.T) {
		snap := CharacterSnapshot{Loadout: fullArmor(10, 20, 999, 99, 100)}
		itemDefs := map[int64]ItemManifest{
			99:  {Hash: 99, Name: "Other Boots"},
			100: {Hash: 100, Name: "Other Cloak"},
		}
		_, avail := snap.ResolveArmorSets(setIdx, itemDefs, perkDefs)
		if avail {
			t.Fatalf("expected unavailable when armor item hash is missing from manifest")
		}
	})

	t.Run("uses inline EquipableItemSetHash when present", func(t *testing.T) {
		snap := CharacterSnapshot{
			Loadout: Loadout{
				inventory.HelmetArmorKey:    {ItemHash: 501, Details: ItemProperties{BaseInfo: BaseItemInfo{EquipableItemSetHash: new(setHash)}}},
				inventory.GauntletsArmorKey: {ItemHash: 502, Details: ItemProperties{BaseInfo: BaseItemInfo{EquipableItemSetHash: new(setHash)}}},
				inventory.ChestArmorKey:     {ItemHash: 503, Details: ItemProperties{BaseInfo: BaseItemInfo{EquipableItemSetHash: new(int64(0))}}},
				inventory.LegArmorKey:       {ItemHash: 504, Details: ItemProperties{BaseInfo: BaseItemInfo{EquipableItemSetHash: new(int64(0))}}},
				inventory.ClassArmorKey:     {ItemHash: 505, Details: ItemProperties{BaseInfo: BaseItemInfo{EquipableItemSetHash: new(int64(0))}}},
			},
		}
		sets, avail := snap.ResolveArmorSets(setIdx, nil, perkDefs)
		if !avail || len(sets) != 1 || sets[0].PieceCount != 2 || len(sets[0].ActivePerks) != 1 {
			t.Fatalf("expected inline 2pc set, got avail=%v sets=%+v", avail, sets)
		}
	})

	t.Run("resolves 1pc sub-threshold armor set even when stored ArmorSetBonuses is populated", func(t *testing.T) {
		setBHash := int64(600001)
		twoSetIdx := NewItemSetIndex(map[int64]EquipableItemSetManifest{
			setHash: {
				Hash:     setHash,
				Name:     "Techsec",
				SetItems: []int64{10, 20},
				SetPerks: []ItemSetPerk{{RequiredSetCount: 2, SandboxPerkHash: 2002}},
			},
			setBHash: {
				Hash:     setBHash,
				Name:     "Secondary Set",
				SetItems: []int64{30},
				SetPerks: []ItemSetPerk{{RequiredSetCount: 2, SandboxPerkHash: 6002}},
			},
		})
		snap := CharacterSnapshot{
			Loadout: fullArmor(10, 20, 30, 99, 100),
			ArmorSetBonuses: []ArmorSetBonus{{
				SetHash:     setHash,
				SetName:     "Techsec",
				ActiveCount: 2,
				ActivePerks: []ArmorSetBonusPerk{{RequiredSetCount: 2, Hash: 2002, Name: "Stored 2pc"}},
			}},
		}
		itemDefs := map[int64]ItemManifest{
			99:  {Hash: 99, Name: "Other Boots"},
			100: {Hash: 100, Name: "Other Cloak"},
		}
		sets, avail := snap.ResolveArmorSets(twoSetIdx, itemDefs, nil)
		if !avail || len(sets) != 2 {
			t.Fatalf("expected 2 armor sets including 1pc set B, got avail=%v sets=%+v", avail, sets)
		}
		if sets[0].SetHash != setHash || sets[0].PieceCount != 2 || sets[0].ActivePerks[0].Name != "Stored 2pc" {
			t.Fatalf("expected stored perk metadata reused for set A, got %+v", sets[0])
		}
		if sets[1].SetHash != setBHash || sets[1].PieceCount != 1 || len(sets[1].ActivePerks) != 0 {
			t.Fatalf("expected 1pc sub-threshold set B with no active perks, got %+v", sets[1])
		}
	})

	t.Run("keeps saved ArmorSetBonuses authoritative when manifest perk hash or threshold changes", func(t *testing.T) {
		changedSetIdx := NewItemSetIndex(map[int64]EquipableItemSetManifest{
			setHash: {
				Hash:     setHash,
				Name:     "Techsec",
				SetItems: []int64{10, 20},
				SetPerks: []ItemSetPerk{{RequiredSetCount: 2, SandboxPerkHash: 9999}},
			},
		})
		snap := CharacterSnapshot{
			Loadout: fullArmor(10, 20, 30, 99, 100),
			ArmorSetBonuses: []ArmorSetBonus{{
				SetHash:     setHash,
				SetName:     "Techsec",
				ActiveCount: 2,
				ActivePerks: []ArmorSetBonusPerk{{RequiredSetCount: 2, Hash: 2002, Name: "Original 2pc"}},
			}},
		}
		itemDefs := map[int64]ItemManifest{
			30:  {Hash: 30, Name: "Other Chest"},
			99:  {Hash: 99, Name: "Other Boots"},
			100: {Hash: 100, Name: "Other Cloak"},
		}
		sets, avail := snap.ResolveArmorSets(changedSetIdx, itemDefs, map[int64]PerkManifest{9999: {Hash: 9999, Name: "New 2pc"}})
		if !avail || len(sets) != 1 || len(sets[0].ActivePerks) != 1 {
			t.Fatalf("expected 1 saved perk, got avail=%v sets=%+v", avail, sets)
		}
		if sets[0].ActivePerks[0].Hash != 2002 || sets[0].ActivePerks[0].Name != "Original 2pc" {
			t.Fatalf("expected saved perk 2002 preserved over manifest 9999, got %+v", sets[0].ActivePerks[0])
		}
	})

	t.Run("missing armor slot returns unavailable even when saved ArmorSetBonuses is non-empty", func(t *testing.T) {
		snap := CharacterSnapshot{
			Loadout: Loadout{
				inventory.HelmetArmorKey: {ItemHash: 10},
			},
			ArmorSetBonuses: []ArmorSetBonus{{
				SetHash:     setHash,
				SetName:     "Techsec",
				ActiveCount: 2,
				ActivePerks: []ArmorSetBonusPerk{{RequiredSetCount: 2, Hash: 2002, Name: "Techsec 2pc"}},
			}},
		}
		if _, avail := snap.ResolveArmorSets(setIdx, nil, perkDefs); avail {
			t.Fatalf("expected unavailable when armor slots are missing even with saved bonuses")
		}
	})

	t.Run("partial saved ArmorSetBonuses missing an unlocked tier marks unavailable", func(t *testing.T) {
		snap := CharacterSnapshot{
			Loadout: fullArmor(10, 20, 30, 40, 100),
			ArmorSetBonuses: []ArmorSetBonus{{
				SetHash:     setHash,
				SetName:     "Techsec",
				ActiveCount: 4,
				ActivePerks: []ArmorSetBonusPerk{{RequiredSetCount: 2, Hash: 2002, Name: "Techsec 2pc"}},
			}},
		}
		itemDefs := map[int64]ItemManifest{
			100: {Hash: 100, Name: "Other Cloak"},
		}
		if _, avail := snap.ResolveArmorSets(setIdx, itemDefs, perkDefs); avail {
			t.Fatalf("expected unavailable when 4pc saved bonuses are missing the 4pc tier")
		}
	})
}

func TestResolveArmorMods(t *testing.T) {
	t.Run("missing sockets marks unavailable", func(t *testing.T) {
		mods, avail := (ItemSnapshot{ItemHash: 100}).ResolveArmorMods(nil)
		if avail || len(mods) != 0 {
			t.Fatalf("expected unavailable empty armor mods, got avail=%v mods=%+v", avail, mods)
		}
	})

	t.Run("preserves duplicate active mods and skips empty, shader, ornament, and hidden sockets", func(t *testing.T) {
		item := ItemSnapshot{
			ItemHash: 200,
			Details: ItemProperties{
				Sockets: []Socket{
					{PlugHash: 1180408010, Name: "Health Mod", ItemTypeDisplayName: "General Armor Mod", IsEnabled: new(true), IsVisible: new(true)},
					{PlugHash: 2407398462, Name: "Kinetic Ammo Generation", ItemTypeDisplayName: "Chest Armor Mod", IsEnabled: new(true), IsVisible: new(true)},
					{PlugHash: 2407398462, Name: "Kinetic Ammo Generation", ItemTypeDisplayName: "Chest Armor Mod", IsEnabled: new(true), IsVisible: new(true)},
					{PlugHash: 1078080765, Name: "Empty Mod Socket", ItemTypeDisplayName: "Chest Armor Mod", IsEnabled: new(true), IsVisible: new(true)},
					{PlugHash: 1422712818, Name: "Calus's Selected", ItemTypeDisplayName: "Shader", IsEnabled: new(true), IsVisible: new(true)},
					{PlugHash: 848193348, Name: "Tiamat", ItemTypeDisplayName: "Hunter Ornament", IsEnabled: new(true), IsVisible: new(true)},
					{PlugHash: 549468645, Name: "Bulwark", ItemTypeDisplayName: "General Armor Mod", IsEnabled: new(true), IsVisible: new(false)},
					{PlugHash: 3122197216, Name: "Balanced Tuning", ItemTypeDisplayName: "General Armor Mod", IsEnabled: new(true), IsVisible: new(true)},
				},
			},
		}
		mods, avail := item.ResolveArmorMods(nil)
		if !avail || len(mods) != 4 {
			t.Fatalf("expected 4 active armor mods preserving duplicate, got avail=%v mods=%+v", avail, mods)
		}
		if mods[1].Hash != 2407398462 || mods[2].Hash != 2407398462 {
			t.Fatalf("expected stacked Kinetic Ammo Generation mods preserved, got %+v", mods)
		}
	})

	t.Run("falls back to manifest definitions for untyped visible armor sockets", func(t *testing.T) {
		item := ItemSnapshot{
			ItemHash: 300,
			Details: ItemProperties{
				Sockets: []Socket{
					{PlugHash: 3775916472, Name: "Solar Holster", IsEnabled: new(true), IsVisible: new(true)},
					{PlugHash: 1283668722, Name: "Upgrade Armor", IsEnabled: new(true), IsVisible: new(true)},
				},
			},
		}
		defs := map[int64]ItemManifest{
			3775916472: {Hash: 3775916472, Name: "Solar Holster", ItemTypeDisplayName: "Leg Armor Mod", IconURL: "/solar-holster.png"},
			1283668722: {Hash: 1283668722, Name: "Upgrade Armor", ItemTypeDisplayName: ""},
		}
		mods, avail := item.ResolveArmorMods(defs)
		if !avail || len(mods) != 1 || mods[0].Hash != 3775916472 || mods[0].Name != "Solar Holster" {
			t.Fatalf("unexpected manifest fallback armor mods: avail=%v mods=%+v", avail, mods)
		}
	})

	t.Run("recognized empty mod socket marks mods available", func(t *testing.T) {
		socket := Socket{PlugHash: 1078080765, Name: "Empty Mod Socket", ItemTypeDisplayName: "Chest Armor Mod", IsEnabled: new(true), IsVisible: new(true)}
		item := ItemSnapshot{Details: ItemProperties{Sockets: []Socket{socket}}}
		mods, avail := item.ResolveArmorMods(nil)
		if !avail || len(mods) != 0 {
			t.Fatalf("expected known empty armor mods, got avail=%v mods=%+v", avail, mods)
		}

		item.Details.Sockets[0].ItemTypeDisplayName = ""
		mods, avail = item.ResolveArmorMods(map[int64]ItemManifest{
			1078080765: {Name: "Empty Mod Socket"},
		})
		if !avail || len(mods) != 0 {
			t.Fatalf("expected known empty armor mods from manifest, got avail=%v mods=%+v", avail, mods)
		}
	})

	t.Run("untyped visible socket missing from manifest marks unavailable", func(t *testing.T) {
		item := ItemSnapshot{
			ItemHash: 300,
			Details: ItemProperties{
				Sockets: []Socket{
					{PlugHash: 999999, Name: "Unknown Socket", IsEnabled: new(true), IsVisible: new(true)},
				},
			},
		}
		_, avail := item.ResolveArmorMods(map[int64]ItemManifest{})
		if avail {
			t.Fatalf("expected unavailable when untyped armor socket is missing from manifest")
		}
	})

	t.Run("non-empty sockets with none visible and enabled marks unavailable", func(t *testing.T) {
		item := ItemSnapshot{
			ItemHash: 300,
			Details: ItemProperties{
				Sockets: []Socket{
					{PlugHash: 3775916472, Name: "Solar Holster", ItemTypeDisplayName: "Leg Armor Mod", IsEnabled: new(true), IsVisible: new(false)},
					{PlugHash: 0, Name: "Empty Mod Socket", ItemTypeDisplayName: "Leg Armor Mod", IsEnabled: new(true), IsVisible: new(true)},
				},
			},
		}
		_, avail := item.ResolveArmorMods(nil)
		if avail {
			t.Fatalf("expected unavailable when no armor socket is visible and enabled with non-zero plug hash")
		}
	})
}
