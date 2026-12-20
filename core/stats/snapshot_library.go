package stats

import (
	"cmp"
	"context"
	"maps"
	"oneTrick/core/domain"
	"oneTrick/core/inventory"
	"oneTrick/set"
	"slices"
	"strconv"
	"strings"

	clog "github.com/Shannor/canonical-logger"
)

type SnapshotWeaponFilter struct {
	Hash string
	Type string
}

type SnapshotGearFilters struct {
	Kinetic        SnapshotWeaponFilter
	Energy         SnapshotWeaponFilter
	Power          SnapshotWeaponFilter
	Exotic         string
	Perk           string
	IntrinsicFrame string
}

type SnapshotFacetOption struct {
	Value    string
	Label    string
	Icon     string
	TierType int32
	Count    int
}

type SnapshotLibraryFacets struct {
	Kinetic, KineticType []SnapshotFacetOption
	Energy, EnergyType   []SnapshotFacetOption
	Power, PowerType     []SnapshotFacetOption
	Exotic, Perk         []SnapshotFacetOption
	IntrinsicFrame       []SnapshotFacetOption
}

var snapshotWeaponSlots = [...]string{inventory.KineticKey, inventory.EnergyKey, inventory.PowerKey}

type libraryWeapon struct {
	item, weaponType, frame SnapshotFacetOption
	perks                   []domain.WeaponTraitPerk
}

type libraryGear struct {
	weapons [len(snapshotWeaponSlots)]libraryWeapon
	exotic  SnapshotFacetOption
	search  string
}

func itemFacet(item domain.ItemSnapshot, def domain.ItemManifest) SnapshotFacetOption {
	hash := item.EffectiveItemHash()
	if hash == 0 {
		return SnapshotFacetOption{Label: item.DisplayName()}
	}
	value := strconv.FormatInt(hash, 10)
	return SnapshotFacetOption{
		Value:    value,
		Label:    cmp.Or(item.DisplayName(), def.Name, value),
		Icon:     domain.NormalizeBungieIconURL(cmp.Or(item.Details.DisplayIcon(), def.IconURL)),
		TierType: cmp.Or(item.InlineTierType(), domain.ResolveTierType(def.TierType, def.TierTypeName, def.ItemTypeAndTierDisplayName)),
	}
}

func projectLibraryGear(snapshot domain.CharacterSnapshot, defs map[int64]domain.ItemManifest, withSearch bool) libraryGear {
	gear := libraryGear{}
	var weaponNames [len(snapshotWeaponSlots)]string
	for slot, key := range snapshotWeaponSlots {
		item := snapshot.Loadout[key]
		def := defs[item.EffectiveItemHash()]
		if withSearch {
			weaponNames[slot] = cmp.Or(item.DisplayName(), def.Name)
		}
		weaponType := cmp.Or(strings.TrimSpace(item.Details.BaseInfo.ItemTypeDisplayName), strings.TrimSpace(def.ItemTypeDisplayName))
		weapon := libraryWeapon{
			item:       itemFacet(item, def),
			weaponType: SnapshotFacetOption{Value: weaponType, Label: weaponType},
			perks:      item.WeaponTraitPerks(),
		}
		frame, found := item.WeaponIntrinsicFrame()
		if !found {
			frame, found = item.ResolveWeaponIntrinsicFrameFromManifest(defs)
		}
		if !found {
			frame, found = def.ResolveIntrinsicFrame(defs)
		}
		if found {
			weapon.frame = SnapshotFacetOption{Value: strconv.FormatInt(frame.Hash, 10), Label: frame.Name, Icon: frame.Icon}
		}
		gear.weapons[slot] = weapon
	}

	_, exotic, found := snapshot.Loadout.FindExoticArmor(func(hash int64) int32 {
		def := defs[hash]
		return domain.ResolveTierType(def.TierType, def.TierTypeName, def.ItemTypeAndTierDisplayName)
	})
	exoticDef := defs[exotic.EffectiveItemHash()]
	if found {
		gear.exotic = itemFacet(exotic, exoticDef)
	}
	if withSearch {
		subclass := snapshot.Loadout[inventory.SubClassKey]
		gear.search = strings.ToLower(strings.Join([]string{
			snapshot.Name, snapshot.Description, cmp.Or(exotic.DisplayName(), exoticDef.Name),
			cmp.Or(subclass.DisplayName(), defs[subclass.EffectiveItemHash()].Name),
			weaponNames[0], weaponNames[1], weaponNames[2],
		}, "\n"))
	}
	return gear
}

func (gear libraryGear) matches(filters SnapshotGearFilters) bool {
	weapons := [...]SnapshotWeaponFilter{filters.Kinetic, filters.Energy, filters.Power}
	for slot, filter := range weapons {
		weapon := gear.weapons[slot]
		switch {
		case filter.Hash != "":
			if weapon.item.Value != filter.Hash {
				return false
			}
		case filter.Type != "":
			if !strings.EqualFold(weapon.weaponType.Value, filter.Type) {
				return false
			}
		}
	}
	if filters.Exotic != "" && gear.exotic.Value != filters.Exotic {
		return false
	}

	if filters.IntrinsicFrame == "" && filters.Perk == "" {
		return true
	}
	scoped := scopedLibraryWeapons(filters)
	matchesFrame, matchesPerk := filters.IntrinsicFrame == "", filters.Perk == ""
	for slot, weapon := range gear.weapons {
		if !scoped[slot] {
			continue
		}
		matchesFrame = matchesFrame || weapon.frame.Value == filters.IntrinsicFrame
		matchesPerk = matchesPerk || slices.ContainsFunc(weapon.perks, func(perk domain.WeaponTraitPerk) bool {
			return strings.EqualFold(perk.Name, filters.Perk)
		})
	}
	return matchesFrame && matchesPerk
}

func scopedLibraryWeapons(filters SnapshotGearFilters) [len(snapshotWeaponSlots)]bool {
	weapons := [...]SnapshotWeaponFilter{filters.Kinetic, filters.Energy, filters.Power}
	if weapons == ([len(snapshotWeaponSlots)]SnapshotWeaponFilter{}) {
		return [...]bool{true, true, true}
	}

	// Slot matches have already been checked. Perks and frames can only match
	// the actual weapons selected by the slot filters.
	return [...]bool{weapons[0] != (SnapshotWeaponFilter{}), weapons[1] != (SnapshotWeaponFilter{}), weapons[2] != (SnapshotWeaponFilter{})}
}

type facetCounts map[string]SnapshotFacetOption

func (counts facetCounts) add(option SnapshotFacetOption) {
	key := strings.ToLower(option.Value)
	if current, ok := counts[key]; ok {
		if current.Label == current.Value && option.Label != option.Value {
			current.Label = option.Label
		}
		current.Icon = cmp.Or(current.Icon, option.Icon)
		current.TierType = cmp.Or(current.TierType, option.TierType)
		current.Count++
		counts[key] = current
	} else {
		option.Count = 1
		counts[key] = option
	}
}

func (counts facetCounts) options() []SnapshotFacetOption {
	options := make([]SnapshotFacetOption, 0, len(counts))
	for _, option := range counts {
		options = append(options, option)
	}
	slices.SortFunc(options, func(a, b SnapshotFacetOption) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(strings.ToLower(a.Label), strings.ToLower(b.Label)), cmp.Compare(a.Value, b.Value))
	})
	return options
}

func filterSnapshotLibrary(snapshots []domain.CharacterSnapshot, filters SnapshotGearFilters, search string, defs map[int64]domain.ItemManifest) ([]domain.CharacterSnapshot, SnapshotLibraryFacets) {
	keywords := strings.Fields(strings.ToLower(search))
	filtered := make([]domain.CharacterSnapshot, 0, len(snapshots))
	var weapons, weaponTypes [len(snapshotWeaponSlots)]facetCounts
	for slot := range weapons {
		weapons[slot], weaponTypes[slot] = make(facetCounts), make(facetCounts)
	}
	exotics, perks, frames := make(facetCounts), make(facetCounts), make(facetCounts)

	for _, snapshot := range snapshots {
		gear := projectLibraryGear(snapshot, defs, len(keywords) > 0)
		if slices.ContainsFunc(keywords, func(word string) bool { return !strings.Contains(gear.search, word) }) {
			continue
		}
		if gear.matches(filters) {
			filtered = append(filtered, snapshot)
		}

		candidate := filters
		slotFilters := [...]*SnapshotWeaponFilter{&candidate.Kinetic, &candidate.Energy, &candidate.Power}
		for slot, weapon := range gear.weapons {
			original := *slotFilters[slot]
			*slotFilters[slot] = SnapshotWeaponFilter{Hash: weapon.item.Value}
			if weapon.item.Value != "" && gear.matches(candidate) {
				weapons[slot].add(weapon.item)
			}
			*slotFilters[slot] = SnapshotWeaponFilter{Type: weapon.weaponType.Value}
			if weapon.weaponType.Value != "" && gear.matches(candidate) {
				weaponTypes[slot].add(weapon.weaponType)
			}
			*slotFilters[slot] = original
		}

		candidate.Exotic = gear.exotic.Value
		if gear.exotic.Value != "" && gear.matches(candidate) {
			exotics.add(gear.exotic)
		}
		candidate = filters
		candidate.Perk = ""
		if gear.matches(candidate) {
			seen := set.New[string]()
			for slot, scoped := range scopedLibraryWeapons(candidate) {
				if !scoped {
					continue
				}
				for _, perk := range gear.weapons[slot].perks {
					if key := strings.ToLower(perk.Name); key != "" && !seen.Contains(key) {
						seen.Add(key)
						perks.add(SnapshotFacetOption{Value: perk.Name, Label: perk.Name, Icon: perk.Icon})
					}
				}
			}
		}
		candidate = filters
		candidate.IntrinsicFrame = ""
		if gear.matches(candidate) {
			seen := set.New[string]()
			for slot, scoped := range scopedLibraryWeapons(candidate) {
				frame := gear.weapons[slot].frame
				if scoped && frame.Value != "" && !seen.Contains(frame.Value) {
					seen.Add(frame.Value)
					frames.add(frame)
				}
			}
		}
	}
	return filtered, SnapshotLibraryFacets{
		Kinetic: weapons[0].options(), KineticType: weaponTypes[0].options(),
		Energy: weapons[1].options(), EnergyType: weaponTypes[1].options(),
		Power: weapons[2].options(), PowerType: weaponTypes[2].options(),
		Exotic: exotics.options(), Perk: perks.options(), IntrinsicFrame: frames.options(),
	}
}

func (s *Service) loadLibraryGearDefinitions(ctx context.Context, snapshots []domain.CharacterSnapshot, withSearch bool) map[int64]domain.ItemManifest {
	if s.itemManifest == nil {
		return nil
	}
	hashes := set.New[int64]()
	for _, snapshot := range snapshots {
		for _, key := range snapshotWeaponSlots {
			item := snapshot.Loadout[key]
			_, hasFrame := item.WeaponIntrinsicFrame()
			if !hasFrame || item.DisplayName() == "" || strings.TrimSpace(item.Details.BaseInfo.ItemTypeDisplayName) == "" {
				hashes.Add(item.EffectiveItemHash())
			}
			if !hasFrame {
				for _, hash := range item.UntypedVisibleSocketPlugHashes() {
					hashes.Add(hash)
				}
			}
		}
		if _, exotic, found := snapshot.Loadout.FindInlineExoticArmor(); found {
			if exotic.DisplayName() == "" {
				hashes.Add(exotic.EffectiveItemHash())
			}
		} else {
			for _, key := range inventory.ArmorBucketKeys() {
				item := snapshot.Loadout[key]
				if item.InlineTierType() == 0 {
					hashes.Add(item.EffectiveItemHash())
				}
			}
		}
		if withSearch {
			subclass := snapshot.Loadout[inventory.SubClassKey]
			if subclass.DisplayName() == "" {
				hashes.Add(subclass.EffectiveItemHash())
			}
		}
	}
	hashes.Remove(0)
	if hashes.Size() == 0 {
		return nil
	}
	defs, err := s.itemManifest.GetItemsByIDs(ctx, hashes.ToSlice())
	if err != nil {
		clog.Group(ctx, "statsService.getSnapshotsWithMetrics").Warning("libraryGearManifestLookupFailed", clog.Fields{"itemCount": hashes.Size()})
	}

	// Older snapshots may lack socket data. In that case, look up the default
	// intrinsic plug on the weapon definition, as the Metrics projection does.
	plugHashes := set.New[int64]()
	for _, snapshot := range snapshots {
		for _, key := range snapshotWeaponSlots {
			item := snapshot.Loadout[key]
			if _, ok := item.WeaponIntrinsicFrame(); ok {
				continue
			}
			if _, ok := item.ResolveWeaponIntrinsicFrameFromManifest(defs); ok {
				continue
			}
			for _, hash := range defs[item.EffectiveItemHash()].IntrinsicSocketPlugHashes {
				if hash != 0 && !hashes.Contains(hash) {
					plugHashes.Add(hash)
				}
			}
		}
	}
	if plugHashes.Size() > 0 {
		plugs, err := s.itemManifest.GetItemsByIDs(ctx, plugHashes.ToSlice())
		if err != nil {
			clog.Group(ctx, "statsService.getSnapshotsWithMetrics").Warning("libraryFrameManifestLookupFailed", clog.Fields{"itemCount": plugHashes.Size()})
		}
		if len(plugs) > 0 {
			defs = maps.Clone(defs)
			if defs == nil {
				defs = make(map[int64]domain.ItemManifest, len(plugs))
			}
			maps.Copy(defs, plugs)
		}
	}
	return defs
}
