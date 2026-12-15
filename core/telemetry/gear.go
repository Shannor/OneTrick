package telemetry

import (
	"cmp"
	"maps"
	"oneTrick/core/domain"
	"oneTrick/core/inventory"
	"oneTrick/set"
	"slices"
	"strings"
)

const (
	fallbackWeaponName      = "Unknown Weapon"
	fallbackExoticArmorName = "Unknown Exotic Armor"
	fallbackSubclassName    = "Subclass"
)

type weaponSlotSpec struct {
	bucketKey  string
	bucketHash int64
}

var weaponSlotSpecs = [...]weaponSlotSpec{
	{bucketKey: inventory.KineticKey, bucketHash: inventory.Kinetic},
	{bucketKey: inventory.EnergyKey, bucketHash: inventory.Energy},
	{bucketKey: inventory.PowerKey, bucketHash: inventory.Power},
}

type weaponHint struct {
	Name                string
	Icon                string
	BucketHash          int64
	ItemTypeDisplayName string
	TierType            int32
	IntrinsicFrame      IntrinsicFrame
}

func mergeWeaponHint(existing weaponHint, raw RawWeaponKill) weaponHint {
	rawTier := domain.ResolveTierType(raw.TierType, raw.TierTypeName, "")
	return weaponHint{
		Name:                cmp.Or(existing.Name, strings.TrimSpace(raw.Name)),
		Icon:                cmp.Or(existing.Icon, domain.NormalizeBungieIconURL(raw.Icon)),
		BucketHash:          cmp.Or(existing.BucketHash, raw.BucketHash),
		ItemTypeDisplayName: cmp.Or(existing.ItemTypeDisplayName, strings.TrimSpace(raw.ItemTypeDisplayName)),
		TierType:            cmp.Or(existing.TierType, rawTier),
		IntrinsicFrame:      existing.IntrinsicFrame,
	}
}

func enrichWeaponHintsFromSnapshots(hints map[int64]weaponHint, snaps map[string]Snapshot) map[int64]weaponHint {
	if len(hints) == 0 || len(snaps) == 0 {
		return hints
	}
	enriched := maps.Clone(hints)
	for _, snapID := range slices.Sorted(maps.Keys(snaps)) {
		snap := snaps[snapID]
		for _, spec := range weaponSlotSpecs {
			item, ok := snap.Loadout[spec.bucketKey]
			if !ok {
				continue
			}
			hash := item.EffectiveItemHash()
			if hash == 0 {
				continue
			}
			existing, needed := enriched[hash]
			if !needed {
				continue
			}
			intrinsicFrame := existing.IntrinsicFrame
			if !intrinsicFrame.IsValid() {
				if frame, found := item.WeaponIntrinsicFrame(); found {
					intrinsicFrame = frame
				}
			}
			base := item.Details.BaseInfo
			enriched[hash] = weaponHint{
				Name:                cmp.Or(existing.Name, item.DisplayName()),
				Icon:                cmp.Or(existing.Icon, domain.NormalizeBungieIconURL(base.IconPath())),
				BucketHash:          cmp.Or(existing.BucketHash, item.EffectiveBucketHash(), spec.bucketHash),
				ItemTypeDisplayName: cmp.Or(existing.ItemTypeDisplayName, strings.TrimSpace(base.ItemTypeDisplayName)),
				TierType:            cmp.Or(existing.TierType, item.InlineTierType()),
				IntrinsicFrame:      intrinsicFrame,
			}
		}
	}
	return enriched
}

func collectMissingManifestHashes(snaps map[string]Snapshot, weaponHints map[int64]weaponHint) []int64 {
	missing := set.New[int64]()

	for _, snap := range snaps {
		if len(snap.Loadout) == 0 {
			continue
		}
		for _, spec := range weaponSlotSpecs {
			item, ok := snap.Loadout[spec.bucketKey]
			if !ok {
				continue
			}
			hash := item.EffectiveItemHash()
			if hash == 0 {
				continue
			}
			if item.DisplayName() == "" ||
				item.Details.DisplayIcon() == "" ||
				strings.TrimSpace(item.Details.BaseInfo.ItemTypeDisplayName) == "" ||
				item.InlineTierType() == 0 {
				missing.Add(hash)
			}
		}

		if _, exotic, found := snap.Loadout.FindInlineExoticArmor(); found {
			hash := exotic.EffectiveItemHash()
			if hash != 0 && (exotic.DisplayName() == "" ||
				exotic.Details.DisplayIcon() == "" ||
				strings.TrimSpace(exotic.Details.BaseInfo.ItemTypeDisplayName) == "") {
				missing.Add(hash)
			}
		} else {
			for _, bucketKey := range inventory.ArmorBucketKeys() {
				armor, ok := snap.Loadout[bucketKey]
				if !ok {
					continue
				}
				hash := armor.EffectiveItemHash()
				if hash != 0 && armor.InlineTierType() == 0 {
					missing.Add(hash)
				}
			}
		}

		if sub, ok := snap.Loadout[inventory.SubClassKey]; ok {
			hash := sub.EffectiveItemHash()
			if hash != 0 && (sub.DisplayName() == "" || sub.Details.BaseInfo.IconPath() == "") {
				missing.Add(hash)
			}
		}
	}

	for hash, hint := range weaponHints {
		if hash == 0 {
			continue
		}
		if hint.Name == "" || hint.Icon == "" || hint.BucketHash == 0 || hint.ItemTypeDisplayName == "" || hint.TierType == 0 {
			missing.Add(hash)
		}
	}

	if missing.Size() == 0 {
		return nil
	}
	return slices.Sorted(missing.All())
}

func collectMissingIntrinsicFrameManifestHashes(
	snaps map[string]Snapshot,
	weaponHints map[int64]weaponHint,
	loadedDefs map[int64]domain.ItemManifest,
	attemptedHashes *set.Set[int64],
) []int64 {
	missing := set.New[int64]()
	addIfUnloaded := func(hash int64) {
		if hash == 0 {
			return
		}
		if attemptedHashes != nil && attemptedHashes.Contains(hash) {
			return
		}
		if _, loaded := loadedDefs[hash]; !loaded {
			missing.Add(hash)
		}
	}

	for _, snap := range snaps {
		if len(snap.Loadout) == 0 {
			continue
		}
		for _, spec := range weaponSlotSpecs {
			item, ok := snap.Loadout[spec.bucketKey]
			if !ok {
				continue
			}
			hash := item.EffectiveItemHash()
			if hash == 0 {
				continue
			}
			if _, ok := item.WeaponIntrinsicFrame(); ok {
				continue
			}
			if _, ok := item.ResolveWeaponIntrinsicFrameFromManifest(loadedDefs); ok {
				continue
			}
			addIfUnloaded(hash)
			for _, plugHash := range item.UntypedVisibleSocketPlugHashes() {
				addIfUnloaded(plugHash)
			}
		}
	}

	for hash, hint := range weaponHints {
		if hash == 0 || hint.IntrinsicFrame.IsValid() {
			continue
		}
		addIfUnloaded(hash)
	}

	if missing.Size() == 0 {
		return nil
	}
	return slices.Sorted(missing.All())
}

func mergeItemManifests(base, extra map[int64]domain.ItemManifest) map[int64]domain.ItemManifest {
	if len(extra) == 0 {
		return base
	}
	if len(base) == 0 {
		return maps.Clone(extra)
	}
	combined := make(map[int64]domain.ItemManifest, len(base)+len(extra))
	maps.Copy(combined, base)
	maps.Copy(combined, extra)
	return combined
}

func collectMissingIntrinsicPlugHashes(
	snaps map[string]Snapshot,
	weaponHints map[int64]weaponHint,
	defs map[int64]domain.ItemManifest,
) []int64 {
	if len(defs) == 0 {
		return nil
	}
	missing := set.New[int64]()
	addPlugHashes := func(weaponHash int64) {
		def, ok := defs[weaponHash]
		if !ok || len(def.IntrinsicSocketPlugHashes) == 0 {
			return
		}
		for _, plugHash := range def.IntrinsicSocketPlugHashes {
			if plugHash == 0 {
				continue
			}
			if _, loaded := defs[plugHash]; !loaded {
				missing.Add(plugHash)
			}
		}
	}

	for _, snap := range snaps {
		for _, spec := range weaponSlotSpecs {
			item, ok := snap.Loadout[spec.bucketKey]
			if !ok {
				continue
			}
			hash := item.EffectiveItemHash()
			if hash == 0 {
				continue
			}
			if _, ok := item.WeaponIntrinsicFrame(); ok {
				continue
			}
			if _, ok := item.ResolveWeaponIntrinsicFrameFromManifest(defs); ok {
				continue
			}
			addPlugHashes(hash)
		}
	}

	for hash, hint := range weaponHints {
		if hash == 0 || hint.IntrinsicFrame.IsValid() {
			continue
		}
		addPlugHashes(hash)
	}

	if missing.Size() == 0 {
		return nil
	}
	return slices.Sorted(missing.All())
}

func buildSnapshotSummaries(snaps map[string]Snapshot, defs map[int64]domain.ItemManifest) map[string]SnapshotSummary {
	summaries := make(map[string]SnapshotSummary, len(snaps))
	for id, snap := range snaps {
		summaries[id] = buildSnapshotSummary(snap, defs)
	}
	return summaries
}

func buildSnapshotSummary(snap Snapshot, defs map[int64]domain.ItemManifest) SnapshotSummary {
	return SnapshotSummary{
		ID:          snap.ID,
		Name:        snap.Name,
		IsFocused:   snap.IsActiveFocus(),
		FocusedAt:   snap.ActiveFocusedAt(),
		Kinetic:     projectSlotWeapon(snap.Loadout, inventory.KineticKey, inventory.Kinetic, defs),
		Energy:      projectSlotWeapon(snap.Loadout, inventory.EnergyKey, inventory.Energy, defs),
		Power:       projectSlotWeapon(snap.Loadout, inventory.PowerKey, inventory.Power, defs),
		ExoticArmor: projectExoticArmor(snap.Loadout, defs),
		Subclass:    projectSubclass(snap.Loadout, defs),
	}
}

func projectSlotWeapon(
	loadout domain.Loadout,
	bucketKey string,
	fallbackBucketHash int64,
	defs map[int64]domain.ItemManifest,
) *WeaponSummary {
	item, ok := loadout[bucketKey]
	if !ok {
		return nil
	}
	hash := item.EffectiveItemHash()
	def := defs[hash]
	name := cmp.Or(item.DisplayName(), strings.TrimSpace(def.Name))
	if hash == 0 && name == "" {
		return nil
	}
	tierType := cmp.Or(
		item.InlineTierType(),
		domain.ResolveTierType(def.TierType, def.TierTypeName, def.ItemTypeAndTierDisplayName),
	)
	return &WeaponSummary{
		ItemHash:            hash,
		Name:                cmp.Or(name, fallbackWeaponName),
		Icon:                domain.NormalizeBungieIconURL(cmp.Or(item.Details.DisplayIcon(), def.IconURL)),
		BucketHash:          cmp.Or(item.EffectiveBucketHash(), def.BucketHash, fallbackBucketHash),
		ItemTypeDisplayName: cmp.Or(strings.TrimSpace(item.Details.BaseInfo.ItemTypeDisplayName), strings.TrimSpace(def.ItemTypeDisplayName)),
		TierType:            tierType,
		InstanceID:          strings.TrimSpace(item.EffectiveInstanceID()),
		TraitPerks:          item.WeaponTraitPerks(),
		IntrinsicFrame:      resolveSnapshotWeaponIntrinsicFrame(item, def, defs),
	}
}

func resolveSnapshotWeaponIntrinsicFrame(
	item domain.ItemSnapshot,
	def domain.ItemManifest,
	defs map[int64]domain.ItemManifest,
) IntrinsicFrame {
	if frame, ok := item.WeaponIntrinsicFrame(); ok {
		return frame
	}
	if frame, ok := item.ResolveWeaponIntrinsicFrameFromManifest(defs); ok {
		return frame
	}
	if frame, ok := def.ResolveIntrinsicFrame(defs); ok {
		return frame
	}
	return IntrinsicFrame{}
}

func projectExoticArmor(loadout domain.Loadout, defs map[int64]domain.ItemManifest) *ExoticArmorSummary {
	var tierLookup func(int64) int32
	if len(defs) > 0 {
		tierLookup = func(hash int64) int32 {
			def, ok := defs[hash]
			if !ok {
				return 0
			}
			return domain.ResolveTierType(def.TierType, def.TierTypeName, def.ItemTypeAndTierDisplayName)
		}
	}
	bucketKey, item, found := loadout.FindExoticArmor(tierLookup)
	if !found {
		return nil
	}
	hash := item.EffectiveItemHash()
	def := defs[hash]
	bucketHash := cmp.Or(item.EffectiveBucketHash(), def.BucketHash, inventory.BucketHashForKey(bucketKey))
	var perkHashes []int64
	if bucketHash == inventory.ClassArmor {
		perkHashes = item.UniquePerkHashes()
	}
	return &ExoticArmorSummary{
		ItemHash:            hash,
		Name:                cmp.Or(item.DisplayName(), strings.TrimSpace(def.Name), fallbackExoticArmorName),
		Icon:                domain.NormalizeBungieIconURL(cmp.Or(item.Details.DisplayIcon(), def.IconURL)),
		BucketHash:          bucketHash,
		ItemTypeDisplayName: cmp.Or(strings.TrimSpace(item.Details.BaseInfo.ItemTypeDisplayName), strings.TrimSpace(def.ItemTypeDisplayName)),
		TierType:            domain.ExoticTierType,
		PerkHashes:          perkHashes,
	}
}

func projectSubclass(loadout domain.Loadout, defs map[int64]domain.ItemManifest) *SubclassSummary {
	item, ok := loadout[inventory.SubClassKey]
	if !ok {
		return nil
	}
	hash := item.EffectiveItemHash()
	def := defs[hash]
	name := cmp.Or(item.DisplayName(), strings.TrimSpace(def.Name))
	icon := domain.NormalizeBungieIconURL(cmp.Or(item.Details.BaseInfo.IconPath(), def.IconURL))
	if hash == 0 && name == "" && icon == "" {
		return nil
	}
	return &SubclassSummary{
		ItemHash: hash,
		Name:     cmp.Or(name, fallbackSubclassName),
		Icon:     icon,
	}
}

func collectObservedLegacyIntrinsicFrames(
	snaps map[string]Snapshot,
	hints map[int64]weaponHint,
	defs map[int64]domain.ItemManifest,
) map[int64]IntrinsicFrame {
	if len(hints) == 0 || len(snaps) == 0 || len(defs) == 0 {
		return nil
	}
	var frames map[int64]IntrinsicFrame
	for _, snapID := range slices.Sorted(maps.Keys(snaps)) {
		snap := snaps[snapID]
		for _, spec := range weaponSlotSpecs {
			item, ok := snap.Loadout[spec.bucketKey]
			if !ok {
				continue
			}
			hash := item.EffectiveItemHash()
			if hash == 0 {
				continue
			}
			hint, needed := hints[hash]
			if !needed || hint.IntrinsicFrame.IsValid() {
				continue
			}
			if _, exists := frames[hash]; exists {
				continue
			}
			frame, found := item.ResolveWeaponIntrinsicFrameFromManifest(defs)
			if !found {
				continue
			}
			if frames == nil {
				frames = make(map[int64]IntrinsicFrame, len(hints))
			}
			frames[hash] = frame
		}
	}
	return frames
}

func buildWeaponSummaries(
	hints map[int64]weaponHint,
	defs map[int64]domain.ItemManifest,
	observedLegacyFrames map[int64]IntrinsicFrame,
) map[int64]WeaponSummary {
	weapons := make(map[int64]WeaponSummary, len(hints))
	for hash, hint := range hints {
		if hash == 0 {
			continue
		}
		def := defs[hash]
		defTier := domain.ResolveTierType(def.TierType, def.TierTypeName, def.ItemTypeAndTierDisplayName)
		intrinsicFrame := hint.IntrinsicFrame
		if !intrinsicFrame.IsValid() {
			if legacyFrame, found := observedLegacyFrames[hash]; found && legacyFrame.IsValid() {
				intrinsicFrame = legacyFrame
			} else if manifestFrame, ok := def.ResolveIntrinsicFrame(defs); ok {
				intrinsicFrame = manifestFrame
			}
		}
		weapons[hash] = WeaponSummary{
			ItemHash:            hash,
			Name:                cmp.Or(strings.TrimSpace(def.Name), hint.Name, fallbackWeaponName),
			Icon:                cmp.Or(domain.NormalizeBungieIconURL(def.IconURL), hint.Icon),
			BucketHash:          cmp.Or(def.BucketHash, hint.BucketHash),
			ItemTypeDisplayName: cmp.Or(strings.TrimSpace(def.ItemTypeDisplayName), hint.ItemTypeDisplayName),
			TierType:            cmp.Or(defTier, hint.TierType),
			IntrinsicFrame:      intrinsicFrame,
		}
	}
	return weapons
}
