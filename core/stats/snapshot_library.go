package stats

import (
	"cmp"
	"context"
	"fmt"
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
	Hash  string
	Type  string
	Frame string
}

type SnapshotGearFilters struct {
	Kinetic        SnapshotWeaponFilter
	Energy         SnapshotWeaponFilter
	Power          SnapshotWeaponFilter
	Exotic         string
	Perk           string
	WeaponType     string
	WeaponFrame    string
	IntrinsicFrame string
}

func (filters SnapshotGearFilters) weapons() [len(snapshotWeaponSlots)]SnapshotWeaponFilter {
	return [...]SnapshotWeaponFilter{filters.Kinetic, filters.Energy, filters.Power}
}

func (filters SnapshotGearFilters) hasSlotFrameFilter() bool {
	return filters.Kinetic.Frame != "" || filters.Energy.Frame != "" || filters.Power.Frame != ""
}

func (filters SnapshotGearFilters) legacyFrame() string {
	if filters.hasSlotFrameFilter() {
		return ""
	}
	return filters.IntrinsicFrame
}

func (filters SnapshotGearFilters) matchesWeaponHashes(loadout domain.Loadout) bool {
	for slot, filter := range filters.weapons() {
		if filter.Hash == "" {
			continue
		}
		hash := loadout[snapshotWeaponSlots[slot]].EffectiveItemHash()
		if hash == 0 || strconv.FormatInt(hash, 10) != filter.Hash {
			return false
		}
	}
	return true
}

func (filters SnapshotGearFilters) weaponScopes() (perkSlots, frameSlots [len(snapshotWeaponSlots)]bool) {
	for slot, filter := range filters.weapons() {
		perkSlots[slot] = filter.Hash != "" || filter.Type != ""
		frameSlots[slot] = filter.Hash == "" && filter.Type != ""
	}
	if perkSlots == ([len(snapshotWeaponSlots)]bool{}) {
		perkSlots = [...]bool{true, true, true}
	}
	// Frame filters prefer weapon types when the request mixes types and exact hashes.
	if frameSlots == ([len(snapshotWeaponSlots)]bool{}) {
		frameSlots = perkSlots
	}
	return perkSlots, frameSlots
}

type SnapshotFacetOption struct {
	Value    string
	Label    string
	Icon     string
	TierType int32
	Count    int
}

type SnapshotTypeFrameFacet struct {
	Value  string
	Label  string
	Count  int
	Frames []SnapshotFacetOption
}

type SnapshotLibraryFacets struct {
	Kinetic, KineticType []SnapshotFacetOption
	Energy, EnergyType   []SnapshotFacetOption
	Power, PowerType     []SnapshotFacetOption
	Exotic, Perk         []SnapshotFacetOption
	KineticFrame         []SnapshotFacetOption
	EnergyFrame          []SnapshotFacetOption
	PowerFrame           []SnapshotFacetOption
	KineticTypeFrames    []SnapshotTypeFrameFacet
	EnergyTypeFrames     []SnapshotTypeFrameFacet
	PowerTypeFrames      []SnapshotTypeFrameFacet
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

func libraryTierType(item domain.ItemSnapshot, def domain.ItemManifest) int32 {
	return cmp.Or(item.InlineTierType(), domain.ResolveTierType(def.TierType, def.TierTypeName, def.ItemTypeAndTierDisplayName))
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
		TierType: libraryTierType(item, def),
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
		if domain.WeaponTierHasFrame(weapon.item.TierType) {
			frame := item.ResolveWeaponIntrinsic(defs).ForWeaponTier(weapon.item.TierType)
			if frame.IsValid() {
				weapon.frame = SnapshotFacetOption{Value: strconv.FormatInt(frame.Hash, 10), Label: frame.Name, Icon: frame.Icon}
			}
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
	for slot, filter := range filters.weapons() {
		weapon := gear.weapons[slot]
		if filter.Frame != "" && weapon.frame.Value != filter.Frame {
			return false
		}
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
	if filters.WeaponType != "" && !gear.matchesCrossSlotWeapon(filters.WeaponType, filters.WeaponFrame) {
		return false
	}

	legacyFrame := filters.legacyFrame()
	if legacyFrame == "" && filters.Perk == "" {
		return true
	}
	perkSlots, frameSlots := filters.weaponScopes()
	matchesFrame, matchesPerk := legacyFrame == "", filters.Perk == ""
	for slot, weapon := range gear.weapons {
		matchesFrame = matchesFrame || (frameSlots[slot] && weapon.frame.Value == legacyFrame)
		matchesPerk = matchesPerk || (perkSlots[slot] && slices.ContainsFunc(weapon.perks, func(perk domain.WeaponTraitPerk) bool {
			return strings.EqualFold(perk.Name, filters.Perk)
		}))
	}
	return matchesFrame && matchesPerk
}

func (gear libraryGear) matchesCrossSlotWeapon(weaponType, weaponFrame string) bool {
	for _, weapon := range gear.weapons {
		if !strings.EqualFold(weapon.weaponType.Value, weaponType) {
			continue
		}
		if weaponFrame != "" && !strings.EqualFold(weapon.frame.Label, weaponFrame) {
			continue
		}
		return true
	}
	return false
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

type typeFrameEntry struct {
	option SnapshotFacetOption
	frames facetCounts
}

type typeFrameCounts map[string]typeFrameEntry

func (counts typeFrameCounts) add(weaponType, frame SnapshotFacetOption) {
	key := strings.ToLower(weaponType.Value)
	entry, ok := counts[key]
	if !ok {
		entry = typeFrameEntry{
			option: SnapshotFacetOption{Value: weaponType.Value, Label: weaponType.Label},
			frames: make(facetCounts),
		}
	}
	entry.option.Count++
	entry.frames.add(frame)
	counts[key] = entry
}

func (counts typeFrameCounts) options() []SnapshotTypeFrameFacet {
	groups := make([]SnapshotTypeFrameFacet, 0, len(counts))
	for _, entry := range counts {
		groups = append(groups, SnapshotTypeFrameFacet{
			Value:  entry.option.Value,
			Label:  entry.option.Label,
			Count:  entry.option.Count,
			Frames: entry.frames.options(),
		})
	}
	slices.SortFunc(groups, func(a, b SnapshotTypeFrameFacet) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(strings.ToLower(a.Label), strings.ToLower(b.Label)), cmp.Compare(a.Value, b.Value))
	})
	return groups
}

func filterSnapshotLibrary(snapshots []domain.CharacterSnapshot, filters SnapshotGearFilters, search string, defs map[int64]domain.ItemManifest) ([]domain.CharacterSnapshot, SnapshotLibraryFacets) {
	keywords := strings.Fields(strings.ToLower(search))
	includeLegacyFrameFacet := !filters.hasSlotFrameFilter()
	filtered := make([]domain.CharacterSnapshot, 0, len(snapshots))
	var weapons, weaponTypes, slotFrames [len(snapshotWeaponSlots)]facetCounts
	var slotTypeFrames [len(snapshotWeaponSlots)]typeFrameCounts
	for slot := range weapons {
		weapons[slot], weaponTypes[slot], slotFrames[slot] = make(facetCounts), make(facetCounts), make(facetCounts)
		slotTypeFrames[slot] = make(typeFrameCounts)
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
			*slotFilters[slot] = SnapshotWeaponFilter{Hash: weapon.item.Value, Frame: original.Frame}
			if weapon.item.Value != "" && gear.matches(candidate) {
				weapons[slot].add(weapon.item)
			}
			*slotFilters[slot] = SnapshotWeaponFilter{Type: weapon.weaponType.Value, Frame: original.Frame}
			if weapon.weaponType.Value != "" && gear.matches(candidate) {
				weaponTypes[slot].add(weapon.weaponType)
			}
			*slotFilters[slot] = original
			slotFilters[slot].Frame = weapon.frame.Value
			if weapon.frame.Value != "" && gear.matches(candidate) {
				slotFrames[slot].add(weapon.frame)
			}
			*slotFilters[slot] = SnapshotWeaponFilter{Type: weapon.weaponType.Value, Frame: weapon.frame.Value}
			if weapon.weaponType.Value != "" && weapon.frame.Value != "" && gear.matches(candidate) {
				slotTypeFrames[slot].add(weapon.weaponType, weapon.frame)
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
			perkSlots, _ := candidate.weaponScopes()
			for slot, scoped := range perkSlots {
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
		if !includeLegacyFrameFacet {
			continue
		}
		candidate = filters
		candidate.IntrinsicFrame = ""
		if gear.matches(candidate) {
			seen := set.New[string]()
			_, frameSlots := candidate.weaponScopes()
			for slot, scoped := range frameSlots {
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
		KineticFrame: slotFrames[0].options(), EnergyFrame: slotFrames[1].options(), PowerFrame: slotFrames[2].options(),
		KineticTypeFrames: slotTypeFrames[0].options(), EnergyTypeFrames: slotTypeFrames[1].options(), PowerTypeFrames: slotTypeFrames[2].options(),
		Exotic: exotics.options(), Perk: perks.options(), IntrinsicFrame: frames.options(),
	}
}

// libraryManifestRequests marks definitions needed to evaluate the active filters.
type libraryManifestRequests map[int64]bool

func (requests libraryManifestRequests) add(hash int64, required bool) {
	if hash != 0 {
		requests[hash] = requests[hash] || required
	}
}

func (requests libraryManifestRequests) missingRequired(defs map[int64]domain.ItemManifest) bool {
	for hash, required := range requests {
		if _, found := defs[hash]; required && !found {
			return true
		}
	}
	return false
}

func resolvedWeaponType(item domain.ItemSnapshot, def domain.ItemManifest) string {
	return cmp.Or(strings.TrimSpace(item.Details.BaseInfo.ItemTypeDisplayName), strings.TrimSpace(def.ItemTypeDisplayName))
}

func crossSlotMatchWithDefs(item domain.ItemSnapshot, defs map[int64]domain.ItemManifest, weaponType, weaponFrame string) bool {
	if weaponType == "" {
		return false
	}
	def := defs[item.EffectiveItemHash()]
	if !strings.EqualFold(resolvedWeaponType(item, def), weaponType) {
		return false
	}
	if weaponFrame == "" {
		return true
	}
	tierType := libraryTierType(item, def)
	if !domain.WeaponTierHasFrame(tierType) {
		return false
	}
	frame := item.ResolveWeaponIntrinsic(defs).ForWeaponTier(tierType)
	return frame.IsValid() && strings.EqualFold(frame.Name, weaponFrame)
}

func loadoutSatisfiesCrossSlot(loadout domain.Loadout, defs map[int64]domain.ItemManifest, weaponType, weaponFrame string) bool {
	if weaponType == "" {
		return false
	}
	for _, key := range snapshotWeaponSlots {
		if crossSlotMatchWithDefs(loadout[key], defs, weaponType, weaponFrame) {
			return true
		}
	}
	return false
}

func crossSlotSlotCanMatchType(item domain.ItemSnapshot, defs map[int64]domain.ItemManifest, weaponType string) bool {
	itemType := resolvedWeaponType(item, defs[item.EffectiveItemHash()])
	return itemType == "" || strings.EqualFold(itemType, weaponType)
}

func (s *Service) loadLibraryGearDefinitions(
	ctx context.Context,
	snapshots []domain.CharacterSnapshot,
	filters SnapshotGearFilters,
	withSearch bool,
) (map[int64]domain.ItemManifest, error) {
	if s.itemManifest == nil {
		return nil, nil
	}
	weaponFilters := filters.weapons()
	_, requiredFrameSlots := filters.weaponScopes()
	legacyFrame := filters.legacyFrame()
	for slot, filter := range weaponFilters {
		requiredFrameSlots[slot] = filter.Frame != "" || (legacyFrame != "" && requiredFrameSlots[slot])
	}
	hasRequiredFrameSlot := requiredFrameSlots != ([len(snapshotWeaponSlots)]bool{})
	requireCrossSlotFrame := filters.WeaponType != "" && filters.WeaponFrame != ""
	requests := make(libraryManifestRequests)
	for _, snapshot := range snapshots {
		// Frame reads for excluded loadouts can still provide alternate weapon facets.
		matchesHashes := filters.matchesWeaponHashes(snapshot.Loadout)
		crossSlotSatisfiedInline := loadoutSatisfiesCrossSlot(snapshot.Loadout, nil, filters.WeaponType, filters.WeaponFrame)
		for slot, key := range snapshotWeaponSlots {
			item := snapshot.Loadout[key]
			_, hasFrame := item.WeaponIntrinsicFrame()
			missingName := item.DisplayName() == ""
			missingType := strings.TrimSpace(item.Details.BaseInfo.ItemTypeDisplayName) == ""
			filter := weaponFilters[slot]
			tierType := item.InlineTierType()
			needsFrameMetadata := tierType == 0 || domain.WeaponTierHasFrame(tierType) && !hasFrame
			needSlotFrame := hasRequiredFrameSlot && requiredFrameSlots[slot]
			needCrossSlotFrame := requireCrossSlotFrame && !crossSlotSatisfiedInline && crossSlotSlotCanMatchType(item, nil, filters.WeaponType)
			requiresFrame := matchesHashes && (needSlotFrame || needCrossSlotFrame) && needsFrameMetadata
			requiresType := ((filter.Hash == "" && filter.Type != "") || (filters.WeaponType != "" && !crossSlotSatisfiedInline)) && missingType
			if needsFrameMetadata || missingName || missingType {
				requests.add(item.EffectiveItemHash(), requiresFrame || requiresType || (withSearch && missingName))
			}
			if needsFrameMetadata && !hasFrame {
				for _, hash := range item.UntypedVisibleSocketPlugHashes() {
					requests.add(hash, requiresFrame)
				}
			}
		}
		if _, exotic, found := snapshot.Loadout.FindInlineExoticArmor(); found {
			if exotic.DisplayName() == "" {
				requests.add(exotic.EffectiveItemHash(), withSearch)
			}
		} else {
			for _, key := range inventory.ArmorBucketKeys() {
				item := snapshot.Loadout[key]
				if item.InlineTierType() == 0 {
					requests.add(item.EffectiveItemHash(), withSearch || filters.Exotic != "")
				}
			}
		}
		if withSearch {
			subclass := snapshot.Loadout[inventory.SubClassKey]
			if subclass.DisplayName() == "" {
				requests.add(subclass.EffectiveItemHash(), true)
			}
		}
	}
	if len(requests) == 0 {
		return nil, nil
	}
	defs, itemErr := s.itemManifest.GetItemsByIDs(ctx, slices.Collect(maps.Keys(requests)))
	log := clog.Group(ctx, "statsService.getSnapshotsWithMetrics")
	if itemErr != nil {
		log.Warning("libraryGearManifestLookupFailed", clog.Fields{"itemCount": len(requests)})
		if requests.missingRequired(defs) {
			return nil, fmt.Errorf("%w: %w", ErrLibraryManifestUnavailable, itemErr)
		}
	}

	// Older snapshots may lack socket data. Resolve default frames for weapons
	// that have neither an inline frame nor an identified legacy socket.
	plugRequests := make(libraryManifestRequests)
	for _, snapshot := range snapshots {
		matchesHashes := filters.matchesWeaponHashes(snapshot.Loadout)
		crossSlotSatisfied := loadoutSatisfiesCrossSlot(snapshot.Loadout, defs, filters.WeaponType, filters.WeaponFrame)
		for slot, key := range snapshotWeaponSlots {
			item := snapshot.Loadout[key]
			def := defs[item.EffectiveItemHash()]
			if !domain.WeaponTierHasFrame(libraryTierType(item, def)) {
				continue
			}
			if _, ok := item.WeaponIntrinsicFrame(); ok {
				continue
			}
			if _, ok := item.ResolveWeaponIntrinsicFrameFromManifest(defs); ok {
				continue
			}
			needSlotFrame := hasRequiredFrameSlot && requiredFrameSlots[slot]
			needCrossSlotFrame := requireCrossSlotFrame && !crossSlotSatisfied && crossSlotSlotCanMatchType(item, defs, filters.WeaponType)
			for _, hash := range def.IntrinsicSocketPlugHashes {
				_, attempted := requests[hash]
				_, found := defs[hash]
				if !found && (!attempted || itemErr != nil) {
					plugRequests.add(hash, matchesHashes && (needSlotFrame || needCrossSlotFrame))
				}
			}
		}
	}
	if len(plugRequests) > 0 {
		plugs, err := s.itemManifest.GetItemsByIDs(ctx, slices.Collect(maps.Keys(plugRequests)))
		if err != nil {
			log.Warning("libraryFrameManifestLookupFailed", clog.Fields{"itemCount": len(plugRequests)})
			if plugRequests.missingRequired(plugs) {
				return nil, fmt.Errorf("%w: %w", ErrLibraryManifestUnavailable, err)
			}
		}
		if len(plugs) > 0 {
			defs = maps.Clone(defs)
			if defs == nil {
				defs = make(map[int64]domain.ItemManifest, len(plugs))
			}
			maps.Copy(defs, plugs)
		}
	}
	return defs, nil
}
