package domain

import (
	"cmp"
	"oneTrick/core/inventory"
	"slices"
)

type ArmorSetCount struct {
	SetHash     int64
	SetName     string
	PieceCount  int
	ActivePerks []ArmorSetBonusPerk
}

type ItemSetIndex struct {
	Sets          map[int64]EquipableItemSetManifest
	ItemToSetHash map[int64]int64
}

func NewItemSetIndex(sets map[int64]EquipableItemSetManifest) ItemSetIndex {
	if len(sets) == 0 {
		return ItemSetIndex{}
	}
	itemToSetHash := make(map[int64]int64)
	for _, setDef := range sets {
		for _, itemHash := range setDef.SetItems {
			itemToSetHash[itemHash] = setDef.Hash
		}
	}
	return ItemSetIndex{
		Sets:          sets,
		ItemToSetHash: itemToSetHash,
	}
}

func (idx ItemSetIndex) ResolveItemSetHash(item ItemSnapshot, itemDefs map[int64]ItemManifest) (setHash int64, resolved bool) {
	itemHash := item.EffectiveItemHash()
	if itemHash == 0 {
		return 0, false
	}
	if setHash, ok := idx.ItemToSetHash[itemHash]; ok && setHash != 0 {
		return setHash, true
	}
	if item.Details.BaseInfo.EquipableItemSetHash != nil {
		return *item.Details.BaseInfo.EquipableItemSetHash, true
	}
	if def, ok := itemDefs[itemHash]; ok {
		if def.EquipableItemSetHash != nil {
			return *def.EquipableItemSetHash, true
		}
		return 0, true
	}
	return 0, false
}

// HasAllArmorSlots reports whether all five armor buckets are populated with non-zero item hashes.
func (l Loadout) HasAllArmorSlots() bool {
	if len(l) == 0 {
		return false
	}
	for _, bucketKey := range inventory.ArmorBucketKeys() {
		item, ok := l[bucketKey]
		if !ok || item.EffectiveItemHash() == 0 {
			return false
		}
	}
	return true
}

// ResolveArmorSets returns equipped armor-set piece counts and active set bonuses sorted by SetHash.
// When the equipable item set manifest is loaded and all five armor slots are present, piece counts
// are resolved across every equipped armor slot (including sub-threshold 1-piece sets). Saved
// ArmorSetBonuses remain authoritative for active perks when present; active bonuses are derived
// from the manifest only for snapshots without saved bonuses.
func (s CharacterSnapshot) ResolveArmorSets(
	setIdx ItemSetIndex,
	itemDefs map[int64]ItemManifest,
	perkDefs map[int64]PerkManifest,
) ([]ArmorSetCount, bool) {
	if !s.Loadout.HasAllArmorSlots() {
		return nil, false
	}

	if len(setIdx.Sets) > 0 {
		setCounts := make(map[int64]int)
		for _, bucketKey := range inventory.ArmorBucketKeys() {
			item := s.Loadout[bucketKey]
			setHash, resolved := setIdx.ResolveItemSetHash(item, itemDefs)
			if !resolved {
				return nil, false
			}
			if setHash != 0 {
				setCounts[setHash]++
			}
		}

		if len(s.ArmorSetBonuses) > 0 {
			return mergeStoredBonusesWithCounts(s.ArmorSetBonuses, setCounts, setIdx.Sets)
		}

		if len(setCounts) == 0 {
			return nil, true
		}

		results := make([]ArmorSetCount, 0, len(setCounts))
		for setHash, equippedCount := range setCounts {
			setDef, ok := setIdx.Sets[setHash]
			if !ok {
				return nil, false
			}
			var activePerks []ArmorSetBonusPerk
			for _, setPerk := range setDef.SetPerks {
				if setPerk.RequiredSetCount <= 0 || equippedCount < setPerk.RequiredSetCount {
					continue
				}
				perk := ArmorSetBonusPerk{
					RequiredSetCount: setPerk.RequiredSetCount,
					Hash:             setPerk.SandboxPerkHash,
				}
				if perkDef, found := perkDefs[setPerk.SandboxPerkHash]; found {
					perk.Name = perkDef.Name
					perk.Description = perkDef.Description
					perk.IconPath = NormalizeBungieIconURL(perkDef.IconURL)
				}
				activePerks = append(activePerks, perk)
			}
			slices.SortFunc(activePerks, sortArmorSetBonusPerk)
			results = append(results, ArmorSetCount{
				SetHash:     setDef.Hash,
				SetName:     setDef.Name,
				PieceCount:  equippedCount,
				ActivePerks: activePerks,
			})
		}
		slices.SortFunc(results, func(a, b ArmorSetCount) int {
			return cmp.Compare(a.SetHash, b.SetHash)
		})
		return results, true
	}

	if len(s.ArmorSetBonuses) > 0 {
		return armorSetsFromStored(s.ArmorSetBonuses), true
	}
	return nil, false
}

func mergeStoredBonusesWithCounts(
	bonuses []ArmorSetBonus,
	setCounts map[int64]int,
	sets map[int64]EquipableItemSetManifest,
) ([]ArmorSetCount, bool) {
	storedBySet := make(map[int64]ArmorSetBonus, len(bonuses))
	for _, b := range bonuses {
		storedBySet[b.SetHash] = b
	}

	results := make([]ArmorSetCount, 0, max(len(setCounts), len(storedBySet)))
	for setHash, equippedCount := range setCounts {
		setDef := sets[setHash]
		if stored, ok := storedBySet[setHash]; ok {
			if !hasCompleteSavedTiers(stored, setDef, equippedCount) {
				return nil, false
			}
			perks := slices.Clone(stored.ActivePerks)
			slices.SortFunc(perks, sortArmorSetBonusPerk)
			setName := stored.SetName
			if setName == "" {
				setName = setDef.Name
			}
			results = append(results, ArmorSetCount{
				SetHash:     setHash,
				SetName:     setName,
				PieceCount:  equippedCount,
				ActivePerks: perks,
			})
			delete(storedBySet, setHash)
			continue
		}
		if hasUnlockedSetTier(setDef, equippedCount) {
			return nil, false
		}
		results = append(results, ArmorSetCount{
			SetHash:    setHash,
			SetName:    setDef.Name,
			PieceCount: equippedCount,
		})
	}
	for _, stored := range storedBySet {
		perks := slices.Clone(stored.ActivePerks)
		slices.SortFunc(perks, sortArmorSetBonusPerk)
		results = append(results, ArmorSetCount{
			SetHash:     stored.SetHash,
			SetName:     stored.SetName,
			PieceCount:  stored.ActiveCount,
			ActivePerks: perks,
		})
	}
	slices.SortFunc(results, func(a, b ArmorSetCount) int {
		return cmp.Compare(a.SetHash, b.SetHash)
	})
	return results, true
}

func hasCompleteSavedTiers(stored ArmorSetBonus, setDef EquipableItemSetManifest, equippedCount int) bool {
	savedCounts := make(map[int]bool, len(stored.ActivePerks))
	for _, p := range stored.ActivePerks {
		savedCounts[p.RequiredSetCount] = true
	}
	for _, sp := range setDef.SetPerks {
		if sp.RequiredSetCount > 0 && equippedCount >= sp.RequiredSetCount && !savedCounts[sp.RequiredSetCount] {
			return false
		}
	}
	return true
}

func hasUnlockedSetTier(setDef EquipableItemSetManifest, equippedCount int) bool {
	for _, sp := range setDef.SetPerks {
		if sp.RequiredSetCount > 0 && equippedCount >= sp.RequiredSetCount {
			return true
		}
	}
	return false
}

func armorSetsFromStored(bonuses []ArmorSetBonus) []ArmorSetCount {
	results := make([]ArmorSetCount, 0, len(bonuses))
	for _, b := range bonuses {
		perks := slices.Clone(b.ActivePerks)
		slices.SortFunc(perks, sortArmorSetBonusPerk)
		results = append(results, ArmorSetCount{
			SetHash:     b.SetHash,
			SetName:     b.SetName,
			PieceCount:  b.ActiveCount,
			ActivePerks: perks,
		})
	}
	slices.SortFunc(results, func(a, b ArmorSetCount) int {
		return cmp.Compare(a.SetHash, b.SetHash)
	})
	return results
}

func sortArmorSetBonusPerk(a, b ArmorSetBonusPerk) int {
	if c := cmp.Compare(a.RequiredSetCount, b.RequiredSetCount); c != 0 {
		return c
	}
	return cmp.Compare(a.Hash, b.Hash)
}
