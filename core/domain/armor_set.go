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

// ResolveArmorSets returns equipped armor-set piece counts and active set bonuses sorted by SetHash.
// When the equipable item set manifest is loaded and all five armor slots are present, piece counts
// are resolved across every equipped armor slot (including sub-threshold 1-piece sets) while reusing
// stored perk metadata if perk definitions are unavailable. Otherwise, stored ArmorSetBonuses are
// used as a fallback.
func (s CharacterSnapshot) ResolveArmorSets(
	setIdx ItemSetIndex,
	itemDefs map[int64]ItemManifest,
	perkDefs map[int64]PerkManifest,
) ([]ArmorSetCount, bool) {
	if len(setIdx.Sets) > 0 && hasAllArmorSlots(s.Loadout) {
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

		if len(setCounts) == 0 {
			return nil, true
		}

		storedPerks := indexStoredArmorSetPerks(s.ArmorSetBonuses)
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
				} else if stored, found := storedPerks[storedSetPerkKey{setHash: setHash, perkHash: setPerk.SandboxPerkHash}]; found {
					perk.Name = stored.Name
					perk.Description = stored.Description
					perk.IconPath = stored.IconPath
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

type storedSetPerkKey struct {
	setHash  int64
	perkHash int64
}

func indexStoredArmorSetPerks(bonuses []ArmorSetBonus) map[storedSetPerkKey]ArmorSetBonusPerk {
	if len(bonuses) == 0 {
		return nil
	}
	out := make(map[storedSetPerkKey]ArmorSetBonusPerk)
	for _, b := range bonuses {
		for _, p := range b.ActivePerks {
			out[storedSetPerkKey{setHash: b.SetHash, perkHash: p.Hash}] = p
		}
	}
	return out
}

func hasAllArmorSlots(loadout Loadout) bool {
	if len(loadout) == 0 {
		return false
	}
	for _, bucketKey := range inventory.ArmorBucketKeys() {
		item, ok := loadout[bucketKey]
		if !ok || item.EffectiveItemHash() == 0 {
			return false
		}
	}
	return true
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
