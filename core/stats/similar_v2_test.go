package stats

import (
	"context"
	"errors"
	"oneTrick/core/domain"
	"oneTrick/core/inventory"
	"slices"
	"testing"
)

func boolPtr(v bool) *bool { return &v }

func makeFullV2Snapshot(
	id string,
	exoticHelmHash int64,
	kinTraitHash int64,
	enTraitHash int64,
	superHash int64,
	aspectHash int64,
	fragmentHash int64,
	armorSetBonuses []domain.ArmorSetBonus,
) *domain.CharacterSnapshot {
	lo := makeBaseTestLoadout("kin-1", "en-1", 3003, "pow-1", 4001)
	kin := lo[inventory.KineticKey]
	kin.Details.Sockets = []domain.Socket{
		{PlugHash: int(kinTraitHash), Name: "Opening Shot", ItemTypeDisplayName: "Trait", IsEnabled: boolPtr(true), IsVisible: boolPtr(true)},
	}
	lo[inventory.KineticKey] = kin

	en := lo[inventory.EnergyKey]
	en.Details.Sockets = []domain.Socket{
		{PlugHash: int(enTraitHash), Name: "Snapshot Sights", ItemTypeDisplayName: "Trait", IsEnabled: boolPtr(true), IsVisible: boolPtr(true)},
	}
	lo[inventory.EnergyKey] = en

	sub := lo[inventory.SubClassKey]
	sub.Details.Sockets = []domain.Socket{
		{PlugHash: int(superHash), Name: "Golden Gun", ItemTypeDisplayName: "Super", IsEnabled: boolPtr(true), IsVisible: boolPtr(true)},
		{PlugHash: int(aspectHash), Name: "Knock 'Em Down", ItemTypeDisplayName: "Solar Aspect", IsEnabled: boolPtr(true), IsVisible: boolPtr(true)},
		{PlugHash: int(fragmentHash), Name: "Ember of Mercy", ItemTypeDisplayName: "Solar Fragment", IsEnabled: boolPtr(true), IsVisible: boolPtr(true)},
	}
	lo[inventory.SubClassKey] = sub

	lo[inventory.HelmetArmorKey] = domain.ItemSnapshot{
		InstanceID: "helm",
		ItemHash:   exoticHelmHash,
		Details:    domain.ItemProperties{BaseInfo: domain.BaseItemInfo{TierType: domain.ExoticTierType}},
	}
	lo[inventory.GauntletsArmorKey] = domain.ItemSnapshot{ItemHash: 10, Details: domain.ItemProperties{BaseInfo: domain.BaseItemInfo{TierType: domain.LegendaryTierType}}}
	lo[inventory.ChestArmorKey] = domain.ItemSnapshot{ItemHash: 20, Details: domain.ItemProperties{BaseInfo: domain.BaseItemInfo{TierType: domain.LegendaryTierType}}}
	lo[inventory.LegArmorKey] = domain.ItemSnapshot{ItemHash: 30, Details: domain.ItemProperties{BaseInfo: domain.BaseItemInfo{TierType: domain.LegendaryTierType}}}
	lo[inventory.ClassArmorKey] = domain.ItemSnapshot{ItemHash: 40, Details: domain.ItemProperties{BaseInfo: domain.BaseItemInfo{TierType: domain.LegendaryTierType}}}
	return &domain.CharacterSnapshot{
		ID:              id,
		UserID:          "u1",
		CharacterID:     "c1",
		Loadout:         lo,
		ArmorSetBonuses: armorSetBonuses,
	}
}

func TestCompareSimilarLoadoutV2Rules(t *testing.T) {
	setA2pc := []domain.ArmorSetBonus{{
		SetHash:     1000,
		SetName:     "Set A",
		ActiveCount: 2,
		ActivePerks: []domain.ArmorSetBonusPerk{{RequiredSetCount: 2, Hash: 1002, Name: "A 2pc"}},
	}}
	setA3pc := []domain.ArmorSetBonus{{
		SetHash:     1000,
		SetName:     "Set A",
		ActiveCount: 3,
		ActivePerks: []domain.ArmorSetBonusPerk{{RequiredSetCount: 2, Hash: 1002, Name: "A 2pc"}},
	}}
	setA4pc := []domain.ArmorSetBonus{{
		SetHash:     1000,
		SetName:     "Set A",
		ActiveCount: 4,
		ActivePerks: []domain.ArmorSetBonusPerk{
			{RequiredSetCount: 2, Hash: 1002, Name: "A 2pc"},
			{RequiredSetCount: 4, Hash: 1004, Name: "A 4pc"},
		},
	}}

	baseTarget := makeFullV2Snapshot("t", 555, 11, 22, 101, 201, 301, setA2pc)

	t.Run("flag on grants high when exotic, weapon traits, armor set bonuses, and subclass match despite power/stat diffs", func(t *testing.T) {
		cand := makeFullV2Snapshot("c", 555, 11, 22, 101, 201, 301, setA3pc)
		cand.Loadout[inventory.PowerKey] = domain.ItemSnapshot{InstanceID: "pow-2", ItemHash: 9999}
		cand.Stats = map[string]domain.ClassStat{"2996146975": {Name: "Mobility", Value: 100}}

		res := CompareSimilarLoadoutWithOptions(baseTarget, cand, SimilarityOptions{EnableV2: true})
		if res.Tier != SimilarityHigh {
			t.Fatalf("expected high tier, got %+v", res)
		}
		if !res.ArmorSets.BonusMatch || res.ArmorSets.PieceMatch {
			t.Fatalf("expected BonusMatch=true PieceMatch=false for 2pc vs 3pc, got %+v", res.ArmorSets)
		}
		if res.PowerWeaponMatch {
			t.Fatalf("expected PowerWeaponMatch=false when power weapon differs")
		}
	})

	t.Run("same-instance weapon perk swap drops to base only when v2 is enabled", func(t *testing.T) {
		cand := makeFullV2Snapshot("c", 555, 99, 22, 101, 201, 301, setA2pc)

		v1 := CompareSimilarLoadoutWithOptions(baseTarget, cand, SimilarityOptions{EnableV2: false})
		if v1.Tier != SimilarityHigh {
			t.Fatalf("expected v1 high tier, got %s", v1.Tier)
		}

		v2 := CompareSimilarLoadoutWithOptions(baseTarget, cand, SimilarityOptions{EnableV2: true})
		if v2.Tier != SimilarityBase {
			t.Fatalf("expected v2 base tier on kinetic perk swap, got %s", v2.Tier)
		}
		if !v2.WeaponTraits.Kinetic.Available || v2.WeaponTraits.Kinetic.Match {
			t.Fatalf("unexpected kinetic trait comparison: %+v", v2.WeaponTraits.Kinetic)
		}
		if len(v2.WeaponTraits.Kinetic.Added) != 1 || v2.WeaponTraits.Kinetic.Added[0].Hash != 99 {
			t.Fatalf("expected added trait 99, got %+v", v2.WeaponTraits.Kinetic.Added)
		}
		if len(v2.WeaponTraits.Kinetic.Removed) != 1 || v2.WeaponTraits.Kinetic.Removed[0].Hash != 11 {
			t.Fatalf("expected removed trait 11, got %+v", v2.WeaponTraits.Kinetic.Removed)
		}
	})

	t.Run("armor set bonus difference drops to base when v2 is enabled", func(t *testing.T) {
		cand := makeFullV2Snapshot("c", 555, 11, 22, 101, 201, 301, setA4pc)
		v2 := CompareSimilarLoadoutWithOptions(baseTarget, cand, SimilarityOptions{EnableV2: true})
		if v2.Tier != SimilarityBase || v2.ArmorSets.BonusMatch || v2.ArmorSets.PieceMatch {
			t.Fatalf("expected base tier with bonus/piece mismatch, got tier=%s armorSets=%+v", v2.Tier, v2.ArmorSets)
		}
	})

	t.Run("subclass super, aspect, or fragment mismatch drops to base when v2 is enabled", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			super    int64
			aspect   int64
			fragment int64
		}{
			{name: "super", super: 199, aspect: 201, fragment: 301},
			{name: "aspect", super: 101, aspect: 299, fragment: 301},
			{name: "fragment", super: 101, aspect: 201, fragment: 399},
		} {
			t.Run(tc.name, func(t *testing.T) {
				cand := makeFullV2Snapshot("c", 555, 11, 22, tc.super, tc.aspect, tc.fragment, setA2pc)
				v2 := CompareSimilarLoadoutWithOptions(baseTarget, cand, SimilarityOptions{EnableV2: true})
				if v2.Tier != SimilarityBase {
					t.Fatalf("expected base tier on %s mismatch, got %s", tc.name, v2.Tier)
				}
			})
		}
	})

	t.Run("missing sockets marks unavailable and lands in base tier when v2 is enabled", func(t *testing.T) {
		cand := makeFullV2Snapshot("c", 555, 11, 22, 101, 201, 301, setA2pc)
		sub := cand.Loadout[inventory.SubClassKey]
		sub.Details.Sockets = nil
		cand.Loadout[inventory.SubClassKey] = sub

		v2 := CompareSimilarLoadoutWithOptions(baseTarget, cand, SimilarityOptions{EnableV2: true})
		if v2.Tier != SimilarityBase {
			t.Fatalf("expected base tier when subclass sockets unavailable, got %s", v2.Tier)
		}
		if v2.Subclass.Super.Available || v2.Subclass.Aspects.Available || v2.Subclass.Fragments.Available {
			t.Fatalf("expected unavailable subclass slots, got %+v", v2.Subclass)
		}
	})

	t.Run("unresolved exotic armor tier lands in base tier when v2 is enabled", func(t *testing.T) {
		target := makeFullV2Snapshot("t", 555, 11, 22, 101, 201, 301, setA2pc)
		cand := makeFullV2Snapshot("c", 777, 11, 22, 101, 201, 301, setA2pc)
		target.Loadout[inventory.HelmetArmorKey] = domain.ItemSnapshot{ItemHash: 555}
		cand.Loadout[inventory.HelmetArmorKey] = domain.ItemSnapshot{ItemHash: 777}

		v1 := CompareSimilarLoadoutWithOptions(target, cand, SimilarityOptions{EnableV2: false})
		if v1.Tier != SimilarityHigh {
			t.Fatalf("expected legacy v1 behavior unchanged, got %s", v1.Tier)
		}

		v2 := CompareSimilarLoadoutWithOptions(target, cand, SimilarityOptions{EnableV2: true})
		if v2.Tier != SimilarityBase {
			t.Fatalf("expected v2 base tier when exotic armor tier is unresolved, got %s", v2.Tier)
		}
	})

	t.Run("top-level armorSetBonusMatch keeps stored-data semantics when flag is off", func(t *testing.T) {
		setHash := int64(7000)
		setIdx := domain.NewItemSetIndex(map[int64]domain.EquipableItemSetManifest{
			setHash: {
				Hash:     setHash,
				Name:     "Set",
				SetItems: []int64{10, 20},
				SetPerks: []domain.ItemSetPerk{{RequiredSetCount: 2, SandboxPerkHash: 7002}},
			},
		})
		itemDefs := map[int64]domain.ItemManifest{
			555: {Hash: 555, TierType: domain.ExoticTierType},
			30:  {Hash: 30},
			40:  {Hash: 40},
		}
		target := makeFullV2Snapshot("t", 555, 11, 22, 101, 201, 301, nil)
		cand := makeFullV2Snapshot("c", 555, 11, 22, 101, 201, 301, []domain.ArmorSetBonus{{
			SetHash:     setHash,
			SetName:     "Set",
			ActiveCount: 2,
			ActivePerks: []domain.ArmorSetBonusPerk{{RequiredSetCount: 2, Hash: 7002, Name: "Set 2pc"}},
		}})
		for _, snap := range []*domain.CharacterSnapshot{target, cand} {
			snap.Loadout[inventory.GauntletsArmorKey] = domain.ItemSnapshot{ItemHash: 10}
			snap.Loadout[inventory.ChestArmorKey] = domain.ItemSnapshot{ItemHash: 20}
			snap.Loadout[inventory.LegArmorKey] = domain.ItemSnapshot{ItemHash: 30}
			snap.Loadout[inventory.ClassArmorKey] = domain.ItemSnapshot{ItemHash: 40}
		}

		res := CompareSimilarLoadoutWithOptions(target, cand, SimilarityOptions{
			EnableV2:     false,
			ItemDefs:     itemDefs,
			ItemSetIndex: setIdx,
		})
		if res.ArmorSetBonusMatch {
			t.Fatalf("expected legacy top-level ArmorSetBonusMatch=false when target has no stored bonuses")
		}
		if !res.ArmorSets.Available || !res.ArmorSets.BonusMatch {
			t.Fatalf("expected resolved armorSets.BonusMatch=true via manifest fallback, got %+v", res.ArmorSets)
		}
	})

	t.Run("incomplete legendary-only armor slots cannot confirm no-exotic match in v2", func(t *testing.T) {
		target := makeFullV2Snapshot("t", 555, 11, 22, 101, 201, 301, setA2pc)
		cand := makeFullV2Snapshot("c", 555, 11, 22, 101, 201, 301, setA2pc)
		target.Loadout[inventory.HelmetArmorKey] = domain.ItemSnapshot{ItemHash: 100, Details: domain.ItemProperties{BaseInfo: domain.BaseItemInfo{TierType: domain.LegendaryTierType}}}
		cand.Loadout[inventory.HelmetArmorKey] = domain.ItemSnapshot{ItemHash: 100, Details: domain.ItemProperties{BaseInfo: domain.BaseItemInfo{TierType: domain.LegendaryTierType}}}
		delete(cand.Loadout, inventory.ClassArmorKey)

		v2 := CompareSimilarLoadoutWithOptions(target, cand, SimilarityOptions{EnableV2: true})
		if v2.Tier != SimilarityBase {
			t.Fatalf("expected base tier when candidate is missing an armor slot, got %s", v2.Tier)
		}
		if v2.ArmorSets.Available {
			t.Fatalf("expected armorSets unavailable when candidate is missing an armor slot, got %+v", v2.ArmorSets)
		}
	})
}

type fakeV2SnapshotReader struct {
	all []domain.CharacterSnapshot
}

func (f *fakeV2SnapshotReader) Get(_ context.Context, snapshotID string) (domain.CharacterSnapshot, error) {
	for _, s := range f.all {
		if s.ID == snapshotID {
			return s, nil
		}
	}
	return domain.CharacterSnapshot{}, domain.ErrSnapshotNotFound
}

func (f *fakeV2SnapshotReader) GetByIDs(_ context.Context, snapshotIDs []string) ([]domain.CharacterSnapshot, error) {
	var out []domain.CharacterSnapshot
	for _, id := range snapshotIDs {
		for _, s := range f.all {
			if s.ID == id {
				out = append(out, s)
			}
		}
	}
	return out, nil
}

func (f *fakeV2SnapshotReader) ListByCharacter(_ context.Context, _, _ string) ([]domain.CharacterSnapshot, error) {
	return f.all, nil
}

func (f *fakeV2SnapshotReader) ListRecent(_ context.Context, _ int) ([]domain.CharacterSnapshot, error) {
	return f.all, nil
}

func (f *fakeV2SnapshotReader) ListMergedInto(context.Context, []string) ([]domain.CharacterSnapshot, error) {
	return nil, nil
}

type fakeV2ItemManifestReader struct {
	items    map[int64]domain.ItemManifest
	failHash int64
	calls    int
	lastIDs  []int64
}

func (f *fakeV2ItemManifestReader) GetItemsByIDs(_ context.Context, ids []int64) (map[int64]domain.ItemManifest, error) {
	f.calls++
	f.lastIDs = slices.Clone(ids)
	if f.failHash != 0 && slices.Contains(ids, f.failHash) {
		return nil, errors.New("decode failure on expanded batch")
	}
	out := make(map[int64]domain.ItemManifest, len(ids))
	for _, id := range ids {
		if def, ok := f.items[id]; ok {
			out[id] = def
		}
	}
	return out, nil
}

type fakeEquipableSetReader struct {
	sets  map[int64]domain.EquipableItemSetManifest
	calls int
}

func (f *fakeEquipableSetReader) GetEquipableItemSets(_ context.Context) (map[int64]domain.EquipableItemSetManifest, error) {
	f.calls++
	return f.sets, nil
}

type fakePerkManifestReader struct {
	perks map[int64]domain.PerkManifest
	calls int
}

func (f *fakePerkManifestReader) GetPerksByIDs(_ context.Context, _ []int64) (map[int64]domain.PerkManifest, error) {
	f.calls++
	return f.perks, nil
}

func TestGetSimilarSnapshotsManifestFallbackAndFlag(t *testing.T) {
	setHash := int64(7000)
	armorSet := func(lo domain.Loadout) {
		lo[inventory.HelmetArmorKey] = domain.ItemSnapshot{ItemHash: 555, Details: domain.ItemProperties{BaseInfo: domain.BaseItemInfo{TierType: domain.ExoticTierType}}}
		lo[inventory.GauntletsArmorKey] = domain.ItemSnapshot{ItemHash: 10}
		lo[inventory.ChestArmorKey] = domain.ItemSnapshot{ItemHash: 20}
		lo[inventory.LegArmorKey] = domain.ItemSnapshot{ItemHash: 30}
		lo[inventory.ClassArmorKey] = domain.ItemSnapshot{ItemHash: 40}
	}

	target := makeFullV2Snapshot("target", 555, 11, 22, 101, 201, 301, nil)
	armorSet(target.Loadout)
	// Simulate untyped legacy kinetic trait socket resolved via manifest.
	kin := target.Loadout[inventory.KineticKey]
	kin.Details.Sockets = []domain.Socket{{PlugHash: 11, IsEnabled: boolPtr(true), IsVisible: boolPtr(true)}}
	target.Loadout[inventory.KineticKey] = kin

	cand := makeFullV2Snapshot("cand", 555, 11, 22, 101, 201, 301, nil)
	armorSet(cand.Loadout)

	snapReader := &fakeV2SnapshotReader{
		all: []domain.CharacterSnapshot{*target, *cand},
	}
	itemReader := &fakeV2ItemManifestReader{
		items: map[int64]domain.ItemManifest{
			11:  {Hash: 11, Name: "Opening Shot", ItemTypeDisplayName: "Trait"},
			30:  {Hash: 30, Name: "Normal Boots"},
			40:  {Hash: 40, Name: "Normal Cloak"},
			555: {Hash: 555, Name: "Celestial Nighthawk", TierType: domain.ExoticTierType},
		},
	}
	setReader := &fakeEquipableSetReader{
		sets: map[int64]domain.EquipableItemSetManifest{
			setHash: {
				Hash:     setHash,
				Name:     "Legacy Set",
				SetItems: []int64{10, 20},
				SetPerks: []domain.ItemSetPerk{{RequiredSetCount: 2, SandboxPerkHash: 7002}},
			},
		},
	}
	perkReader := &fakePerkManifestReader{
		perks: map[int64]domain.PerkManifest{
			7002: {Hash: 7002, Name: "Legacy 2pc"},
		},
	}

	svc := NewService(nil, nil, snapReader, nil, itemReader).
		WithArmorSetManifest(setReader, perkReader).
		WithSimilarityV2(true)

	_, items, _, _, err := svc.GetSimilarSnapshots(context.Background(), SimilarSnapshotsParams{
		SnapshotID:   "target",
		IncludeStats: false,
	})
	if err != nil {
		t.Fatalf("GetSimilarSnapshots failed: %v", err)
	}
	if len(items) != 1 || items[0].Tier != SimilarityHigh {
		t.Fatalf("expected 1 high-tier candidate via manifest fallback, got %+v", items)
	}
	if !items[0].ArmorSets.Available || !items[0].ArmorSets.BonusMatch || !items[0].ArmorSets.PieceMatch {
		t.Fatalf("unexpected armor set fallback comparison: %+v", items[0].ArmorSets)
	}
	if setReader.calls != 1 || perkReader.calls != 1 {
		t.Fatalf("expected 1 set and 1 perk manifest call, got sets=%d perks=%d", setReader.calls, perkReader.calls)
	}

	t.Run("armor mod lookup failure preserves high tier", func(t *testing.T) {
		const armorModHash = 3775916472
		legs := target.Loadout[inventory.LegArmorKey]
		legs.Details.Sockets = []domain.Socket{{PlugHash: armorModHash, IsEnabled: new(true), IsVisible: new(true)}}
		target.Loadout[inventory.LegArmorKey] = legs
		itemReader.failHash = armorModHash
		itemReader.calls = 0

		_, items, _, _, err := svc.GetSimilarSnapshots(t.Context(), SimilarSnapshotsParams{
			SnapshotID: "target",
			Tier:       SimilarTierHigh,
		})
		if err != nil {
			t.Fatalf("GetSimilarSnapshots failed: %v", err)
		}
		if len(items) != 1 || items[0].Tier != SimilarityHigh {
			t.Fatalf("expected 1 candidate in high-tier results, got %+v", items)
		}
		if itemReader.calls != 2 {
			t.Fatalf("expected combined batch followed by similarity fallback, got %d calls", itemReader.calls)
		}
	})
}

func TestGetSimilarSnapshotsResolvesUntypedLegMods(t *testing.T) {
	const solarHolsterHash = 3775916472
	const arcHolsterHash = 4294909663
	setBonuses := []domain.ArmorSetBonus{{
		SetHash:     1000,
		SetName:     "Set A",
		ActiveCount: 2,
		ActivePerks: []domain.ArmorSetBonusPerk{{RequiredSetCount: 2, Hash: 1002, Name: "A 2pc"}},
	}}
	withLegMod := func(id string, hash int) *domain.CharacterSnapshot {
		snap := makeFullV2Snapshot(id, 555, 11, 22, 101, 201, 301, setBonuses)
		legs := snap.Loadout[inventory.LegArmorKey]
		legs.Details.Sockets = []domain.Socket{{PlugHash: hash, IsEnabled: new(true), IsVisible: new(true)}}
		snap.Loadout[inventory.LegArmorKey] = legs
		return snap
	}

	target := withLegMod("target", solarHolsterHash)
	candidate := withLegMod("candidate", arcHolsterHash)
	snapReader := &fakeV2SnapshotReader{all: []domain.CharacterSnapshot{*target, *candidate}}
	itemReader := &fakeV2ItemManifestReader{
		items: map[int64]domain.ItemManifest{
			solarHolsterHash: {Name: "Solar Holster", ItemTypeDisplayName: "Leg Armor Mod"},
			arcHolsterHash:   {Name: "Arc Holster", ItemTypeDisplayName: "Leg Armor Mod"},
		},
	}

	svc := NewService(nil, nil, snapReader, nil, itemReader).WithSimilarityV2(true)
	_, items, _, _, err := svc.GetSimilarSnapshots(t.Context(), SimilarSnapshotsParams{SnapshotID: target.ID})
	if err != nil {
		t.Fatalf("GetSimilarSnapshots failed: %v", err)
	}
	if itemReader.calls != 1 || !slices.Contains(itemReader.lastIDs, solarHolsterHash) || !slices.Contains(itemReader.lastIDs, arcHolsterHash) {
		t.Fatalf("expected both leg mods in one manifest batch, got %d calls and last IDs %v", itemReader.calls, itemReader.lastIDs)
	}
	if len(items) != 1 {
		t.Fatalf("expected one candidate, got %d", len(items))
	}
	if items[0].Snapshot.ID != candidate.ID || items[0].Tier != SimilarityHigh {
		t.Fatalf("expected the high similarity candidate %q, got %q with tier %s", candidate.ID, items[0].Snapshot.ID, items[0].Tier)
	}
	legs := items[0].ArmorMods.Legs
	wantAdded := []PerkDiff{{Hash: arcHolsterHash, Name: "Arc Holster"}}
	wantRemoved := []PerkDiff{{Hash: solarHolsterHash, Name: "Solar Holster"}}
	if !legs.Available || legs.Match || !slices.Equal(legs.Added, wantAdded) || !slices.Equal(legs.Removed, wantRemoved) {
		t.Fatalf("expected an available leg mod diff with added=%+v and removed=%+v, got %+v", wantAdded, wantRemoved, legs)
	}
}

func TestGetSimilarSnapshotsExpandedManifestFailureFallsBackToLegacyArmorTiers(t *testing.T) {
	target := makeFullV2Snapshot("target", 555, 11, 22, 101, 201, 301, nil)
	target.Loadout[inventory.HelmetArmorKey] = domain.ItemSnapshot{ItemHash: 555}
	cand := makeFullV2Snapshot("cand", 777, 11, 22, 101, 201, 301, nil)
	cand.Loadout[inventory.HelmetArmorKey] = domain.ItemSnapshot{ItemHash: 777}

	// Add an untyped kinetic plug so the expanded batch differs from the armor-tier-only batch.
	kin := target.Loadout[inventory.KineticKey]
	kin.Details.Sockets = []domain.Socket{{PlugHash: 99, IsEnabled: boolPtr(true), IsVisible: boolPtr(true)}}
	target.Loadout[inventory.KineticKey] = kin

	snapReader := &fakeV2SnapshotReader{all: []domain.CharacterSnapshot{*target, *cand}}
	itemReader := &fakeV2ItemManifestReader{
		items: map[int64]domain.ItemManifest{
			555: {Hash: 555, TierType: domain.ExoticTierType},
			777: {Hash: 777, TierType: domain.ExoticTierType},
		},
		failHash: 99,
	}

	svc := NewService(nil, nil, snapReader, nil, itemReader).WithSimilarityV2(false)
	_, items, _, _, err := svc.GetSimilarSnapshots(context.Background(), SimilarSnapshotsParams{
		SnapshotID:   "target",
		IncludeStats: false,
	})
	if err != nil {
		t.Fatalf("GetSimilarSnapshots failed: %v", err)
	}
	if len(items) != 1 || items[0].Tier != SimilarityBase || items[0].ExoticArmorMatch {
		t.Fatalf("expected legacy armor-tier fallback to detect exotic mismatch (base tier), got %+v", items)
	}
	if itemReader.calls != 2 {
		t.Fatalf("expected expanded batch followed by armor-tier fallback (2 calls), got %d", itemReader.calls)
	}
}

type recordingPerkManifestReader struct {
	perks    map[int64]domain.PerkManifest
	calls    int
	lastIDs  []int64
}

func (f *recordingPerkManifestReader) GetPerksByIDs(_ context.Context, ids []int64) (map[int64]domain.PerkManifest, error) {
	f.calls++
	f.lastIDs = append([]int64(nil), ids...)
	return f.perks, nil
}

func TestGetSimilarSnapshotsRequestsPerksOnlyForEquippedSetsMissingSavedBonuses(t *testing.T) {
	setIdx := domain.NewItemSetIndex(map[int64]domain.EquipableItemSetManifest{
		7000: {
			Hash:     7000,
			Name:     "Fallback Set",
			SetItems: []int64{10, 20},
			SetPerks: []domain.ItemSetPerk{{RequiredSetCount: 2, SandboxPerkHash: 7002}},
		},
		8000: {
			Hash:     8000,
			Name:     "Saved Set",
			SetItems: []int64{80, 81},
			SetPerks: []domain.ItemSetPerk{{RequiredSetCount: 2, SandboxPerkHash: 8002}},
		},
	})

	target := makeFullV2Snapshot("target", 555, 11, 22, 101, 201, 301, []domain.ArmorSetBonus{{
		SetHash:     8000,
		SetName:     "Saved Set",
		ActiveCount: 2,
		ActivePerks: []domain.ArmorSetBonusPerk{{RequiredSetCount: 2, Hash: 8002, Name: "Saved 2pc"}},
	}})
	target.Loadout[inventory.GauntletsArmorKey] = domain.ItemSnapshot{ItemHash: 80}
	target.Loadout[inventory.ChestArmorKey] = domain.ItemSnapshot{ItemHash: 81}

	cand := makeFullV2Snapshot("cand", 555, 11, 22, 101, 201, 301, nil)
	cand.Loadout[inventory.GauntletsArmorKey] = domain.ItemSnapshot{ItemHash: 10}
	cand.Loadout[inventory.ChestArmorKey] = domain.ItemSnapshot{ItemHash: 20}

	snapReader := &fakeV2SnapshotReader{all: []domain.CharacterSnapshot{*target, *cand}}
	itemReader := &fakeV2ItemManifestReader{
		items: map[int64]domain.ItemManifest{
			30:  {Hash: 30},
			40:  {Hash: 40},
			555: {Hash: 555, TierType: domain.ExoticTierType},
		},
	}
	setReader := &fakeEquipableSetReader{sets: setIdx.Sets}
	perkReader := &recordingPerkManifestReader{
		perks: map[int64]domain.PerkManifest{7002: {Hash: 7002, Name: "Fallback 2pc"}},
	}

	svc := NewService(nil, nil, snapReader, nil, itemReader).
		WithArmorSetManifest(setReader, perkReader).
		WithSimilarityV2(true)

	_, items, _, _, err := svc.GetSimilarSnapshots(context.Background(), SimilarSnapshotsParams{SnapshotID: "target"})
	if err != nil {
		t.Fatalf("GetSimilarSnapshots failed: %v", err)
	}
	if perkReader.calls != 1 || len(perkReader.lastIDs) != 1 || perkReader.lastIDs[0] != 7002 {
		t.Fatalf("expected GetPerksByIDs called only for [7002], got calls=%d ids=%v", perkReader.calls, perkReader.lastIDs)
	}
	if len(items) != 1 || len(items[0].ArmorSets.CandidateSets) != 1 ||
		len(items[0].ArmorSets.CandidateSets[0].ActivePerks) != 1 ||
		items[0].ArmorSets.CandidateSets[0].ActivePerks[0].Name != "Fallback 2pc" {
		t.Fatalf("expected hydrated fallback perk metadata on candidate, got %+v", items)
	}
}

func TestCompareSimilarLoadoutArmorMods(t *testing.T) {
	setA2pc := []domain.ArmorSetBonus{{
		SetHash:     1000,
		SetName:     "Set A",
		ActiveCount: 2,
		ActivePerks: []domain.ArmorSetBonusPerk{{RequiredSetCount: 2, Hash: 1002, Name: "A 2pc"}},
	}}

	withArmorMods := func(id string, legModHash int, legModName string, chestMods []domain.Socket) *domain.CharacterSnapshot {
		snap := makeFullV2Snapshot(id, 555, 11, 22, 101, 201, 301, setA2pc)
		for _, bucketKey := range []string{inventory.HelmetArmorKey, inventory.GauntletsArmorKey, inventory.ClassArmorKey} {
			item := snap.Loadout[bucketKey]
			item.Details.Sockets = []domain.Socket{
				{PlugHash: 1180408010, Name: "Health Mod", ItemTypeDisplayName: "General Armor Mod", IsEnabled: new(true), IsVisible: new(true)},
			}
			snap.Loadout[bucketKey] = item
		}
		chest := snap.Loadout[inventory.ChestArmorKey]
		chest.Details.Sockets = chestMods
		snap.Loadout[inventory.ChestArmorKey] = chest

		legs := snap.Loadout[inventory.LegArmorKey]
		legs.Details.Sockets = []domain.Socket{
			{PlugHash: 1180408010, Name: "Health Mod", ItemTypeDisplayName: "General Armor Mod", IsEnabled: new(true), IsVisible: new(true)},
			{PlugHash: legModHash, Name: legModName, ItemTypeDisplayName: "Leg Armor Mod", IsEnabled: new(true), IsVisible: new(true)},
			{PlugHash: 1078080765, Name: "Empty Mod Socket", ItemTypeDisplayName: "Leg Armor Mod", IsEnabled: new(true), IsVisible: new(true)},
		}
		snap.Loadout[inventory.LegArmorKey] = legs
		return snap
	}

	t.Run("armor mod swap stays in high similarity and reports exact slot diff", func(t *testing.T) {
		targetChest := []domain.Socket{
			{PlugHash: 2407398462, Name: "Kinetic Ammo Generation", ItemTypeDisplayName: "Chest Armor Mod", IsEnabled: new(true), IsVisible: new(true)},
			{PlugHash: 2407398462, Name: "Kinetic Ammo Generation", ItemTypeDisplayName: "Chest Armor Mod", IsEnabled: new(true), IsVisible: new(true)},
		}
		candChest := []domain.Socket{
			{PlugHash: 2407398462, Name: "Kinetic Ammo Generation", ItemTypeDisplayName: "Chest Armor Mod", IsEnabled: new(true), IsVisible: new(true)},
		}

		target := withArmorMods("target", 3775916472, "Solar Holster", targetChest)
		cand := withArmorMods("cand", 4294909663, "Arc Holster", candChest)

		res := CompareSimilarLoadoutWithOptions(target, cand, SimilarityOptions{EnableV2: true, IncludeArmorMods: true})
		if res.Tier != SimilarityHigh {
			t.Fatalf("expected armor mod swap to stay in high similarity, got %s", res.Tier)
		}
		if !res.ArmorMods.Helmet.Available || !res.ArmorMods.Helmet.Match {
			t.Fatalf("expected helmet mods to match, got %+v", res.ArmorMods.Helmet)
		}
		if !res.ArmorMods.Legs.Available || res.ArmorMods.Legs.Match {
			t.Fatalf("expected leg mods to differ, got %+v", res.ArmorMods.Legs)
		}
		if len(res.ArmorMods.Legs.Removed) != 1 || res.ArmorMods.Legs.Removed[0].Name != "Solar Holster" {
			t.Fatalf("expected Solar Holster removed, got %+v", res.ArmorMods.Legs.Removed)
		}
		if len(res.ArmorMods.Legs.Added) != 1 || res.ArmorMods.Legs.Added[0].Name != "Arc Holster" {
			t.Fatalf("expected Arc Holster added, got %+v", res.ArmorMods.Legs.Added)
		}
		if !res.ArmorMods.Chest.Available || res.ArmorMods.Chest.Match {
			t.Fatalf("expected stacked chest mod count change to differ, got %+v", res.ArmorMods.Chest)
		}
		if len(res.ArmorMods.Chest.Removed) != 1 || res.ArmorMods.Chest.Removed[0].Hash != 2407398462 || len(res.ArmorMods.Chest.Added) != 0 {
			t.Fatalf("expected 1 Kinetic Ammo Generation removed and 0 added, got removed=%+v added=%+v", res.ArmorMods.Chest.Removed, res.ArmorMods.Chest.Added)
		}
	})

	t.Run("shuffled chest mods report sorted multiset differences", func(t *testing.T) {
		chestMod := func(hash int, name string) domain.Socket {
			return domain.Socket{PlugHash: hash, Name: name, ItemTypeDisplayName: "Chest Armor Mod", IsEnabled: new(true), IsVisible: new(true)}
		}
		stacked := chestMod(30, "Stacked Mod")
		shared := chestMod(40, "Shared Mod")
		targetChest := []domain.Socket{chestMod(50, "Removed Mod B"), shared, chestMod(10, "Removed Mod A"), stacked}
		candidateChest := []domain.Socket{chestMod(60, "Added Mod B"), stacked, shared, chestMod(20, "Added Mod A"), stacked}
		target := withArmorMods("target", 3775916472, "Solar Holster", targetChest)
		candidate := withArmorMods("candidate", 3775916472, "Solar Holster", candidateChest)

		res := CompareSimilarLoadoutWithOptions(target, candidate, SimilarityOptions{EnableV2: true, IncludeArmorMods: true})
		chest := res.ArmorMods.Chest
		wantAdded := []PerkDiff{{Hash: 20, Name: "Added Mod A"}, {Hash: 30, Name: "Stacked Mod"}, {Hash: 60, Name: "Added Mod B"}}
		wantRemoved := []PerkDiff{{Hash: 10, Name: "Removed Mod A"}, {Hash: 50, Name: "Removed Mod B"}}
		if !chest.Available || chest.Match {
			t.Fatalf("expected chest mods to differ, got %+v", chest)
		}
		if !slices.Equal(chest.Added, wantAdded) || !slices.Equal(chest.Removed, wantRemoved) {
			t.Fatalf("expected added=%+v and removed=%+v, got added=%+v and removed=%+v", wantAdded, wantRemoved, chest.Added, chest.Removed)
		}
	})

	t.Run("legacy armor with only cosmetic sockets marks mods unavailable", func(t *testing.T) {
		chest := []domain.Socket{
			{PlugHash: 2407398462, Name: "Kinetic Ammo Generation", ItemTypeDisplayName: "Chest Armor Mod", IsEnabled: new(true), IsVisible: new(true)},
		}
		target := withArmorMods("target", 3775916472, "Solar Holster", chest)
		cand := withArmorMods("cand", 3775916472, "Solar Holster", chest)
		legs := cand.Loadout[inventory.LegArmorKey]
		legs.Details.Sockets = []domain.Socket{{PlugHash: 1422712818, IsEnabled: new(true), IsVisible: new(true)}}
		cand.Loadout[inventory.LegArmorKey] = legs

		res := CompareSimilarLoadoutWithOptions(target, cand, SimilarityOptions{
			EnableV2:         true,
			IncludeArmorMods: true,
			ItemDefs: map[int64]domain.ItemManifest{
				1422712818: {Name: "Calus's Selected", ItemTypeDisplayName: "Shader"},
			},
		})
		if res.Tier != SimilarityHigh {
			t.Fatalf("expected high tier even with unavailable armor mods, got %s", res.Tier)
		}
		if res.ArmorMods.Legs.Available || res.ArmorMods.Legs.Match || len(res.ArmorMods.Legs.Added) != 0 || len(res.ArmorMods.Legs.Removed) != 0 {
			t.Fatalf("expected leg mods unavailable, got %+v", res.ArmorMods.Legs)
		}
		if !res.ArmorMods.Helmet.Available || !res.ArmorMods.Helmet.Match {
			t.Fatalf("expected helmet mods to remain available and matched, got %+v", res.ArmorMods.Helmet)
		}
	})

	t.Run("collectSimilarityItemHashes includes untyped visible armor sockets", func(t *testing.T) {
		target := makeFullV2Snapshot("target", 555, 11, 22, 101, 201, 301, setA2pc)
		legs := target.Loadout[inventory.LegArmorKey]
		legs.Details.Sockets = []domain.Socket{
			{PlugHash: 3775916472, IsEnabled: new(true), IsVisible: new(true)},
		}
		target.Loadout[inventory.LegArmorKey] = legs

		hashes := collectSimilarityItemHashes(target, nil, true)
		if !slices.Contains(hashes, 3775916472) {
			t.Fatalf("expected untyped armor socket plug hash 3775916472 in %v", hashes)
		}
	})
}
