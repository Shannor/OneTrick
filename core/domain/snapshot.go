package domain

import (
	"cmp"
	"fmt"
	"maps"
	"oneTrick/core/inventory"
	"oneTrick/set"
	"oneTrick/utils"
	"slices"
	"strconv"
	"time"
)

type CharacterSnapshot struct {
	ID              string
	Name            string
	Description     string
	UserID          string
	Hash            string
	CharacterID     string
	CreatedAt       time.Time
	UpdatedAt       time.Time
	Loadout         Loadout
	Stats           map[string]ClassStat
	MergedIntoID    string
	MergedAt        *time.Time
	MergedFromIDs   []string
	ArmorSetBonuses []ArmorSetBonus
	IsFocused       bool
	FocusedAt       *time.Time

	// PendingRebindSourceIDs tracks aggregate link updates that follow a committed merge.
	PendingRebindSourceIDs []string
}

type Snapshot = CharacterSnapshot

// SnapshotWithMeta pairs a CharacterSnapshot with its persistence revision for
// optimistic concurrency checks without exposing storage metadata on public DTOs.
type SnapshotWithMeta struct {
	Revision time.Time
	Snapshot CharacterSnapshot
}

type ItemStateMeta struct {
	State    *int32
	GearTier *int32
}

type HistoryMeta struct {
	KineticID string
	EnergyID  string
	PowerID   string
	Items     map[string]ItemStateMeta
}

// MetadataHash returns a stable hash of captured weapon State and GearTier values,
// or an empty string when no weapon carries State or GearTier.
func (m HistoryMeta) MetadataHash() (string, error) {
	if len(m.Items) == 0 {
		return "", nil
	}
	keys := slices.Sorted(maps.Keys(m.Items))
	parts := make([]string, 0, len(keys))
	hasAny := false
	for _, key := range keys {
		item := m.Items[key]
		if item.State == nil && item.GearTier == nil {
			continue
		}
		hasAny = true
		state := "nil"
		if item.State != nil {
			state = strconv.FormatInt(int64(*item.State), 10)
		}
		gearTier := "nil"
		if item.GearTier != nil {
			gearTier = strconv.FormatInt(int64(*item.GearTier), 10)
		}
		parts = append(parts, fmt.Sprintf("%s:%s:%s", key, state, gearTier))
	}
	if !hasAny {
		return "", nil
	}
	return utils.HashMap(parts)
}

type HistoryEntry struct {
	ID          string
	UserID      string
	CharacterID string
	ParentID    string
	Timestamp   time.Time
	Meta        HistoryMeta
}

func (l LiveLoadout) ToSnapshot(userID, characterID string) CharacterSnapshot {
	loadout := make(Loadout, len(l.Loadout))
	for k, item := range l.Loadout {
		loadout[k] = cloneItemSnapshot(item)
	}
	var stats map[string]ClassStat
	if l.Stats != nil {
		stats = maps.Clone(l.Stats)
	}
	var bonuses []ArmorSetBonus
	if len(l.ArmorSetBonuses) > 0 {
		bonuses = make([]ArmorSetBonus, 0, len(l.ArmorSetBonuses))
		for _, b := range l.ArmorSetBonuses {
			bonuses = append(bonuses, ArmorSetBonus{
				SetHash:     b.SetHash,
				SetName:     b.SetName,
				ActiveCount: b.ActiveCount,
				ActivePerks: slices.Clone(b.ActivePerks),
			})
		}
	}
	return CharacterSnapshot{
		UserID:          userID,
		CharacterID:     characterID,
		Loadout:         loadout,
		Stats:           stats,
		ArmorSetBonuses: bonuses,
	}
}

func (s CharacterSnapshot) IsArchived() bool {
	return s.MergedIntoID != ""
}

// IsRestoreEligible reports whether a snapshot is active (unmerged) and not
// currently fenced for deletion.
func (s CharacterSnapshot) IsRestoreEligible(deleteFenced bool) bool {
	return !s.IsArchived() && !deleteFenced
}

// IsMakePrimaryEligible reports whether s is a direct merged child of
// activePrimaryID and not delete-fenced, regardless of revised similarity
// rules or legacy gear data. Nested A -> B -> C chains must promote B first.
func (s CharacterSnapshot) IsMakePrimaryEligible(activePrimaryID string, deleteFenced bool) bool {
	return activePrimaryID != "" && s.MergedIntoID == activePrimaryID && !deleteFenced
}

// MakePrimarySnapshotPlan describes the snapshot field updates required to
// promote an archived source snapshot over its current primary while keeping
// the merged group intact.
type MakePrimarySnapshotPlan struct {
	NewPrimary CharacterSnapshot
	OldPrimary CharacterSnapshot
	SiblingIDs []string
}

// PlanMakePrimary builds the snapshot transitions for promoting newPrimary
// over oldPrimary. Callers must supply every other snapshot directly merged
// into either primary with the same owner and character. An incomplete list can
// still produce a successful plan with missing entries in the new primary's
// MergedFromIDs. SiblingIDs contains only snapshots that need to be repointed
// from oldPrimary, keeping their original MergedAt timestamps.
func PlanMakePrimary(
	oldPrimary, newPrimary CharacterSnapshot,
	siblings []CharacterSnapshot,
	now time.Time,
) (MakePrimarySnapshotPlan, bool) {
	if oldPrimary.ID == "" || newPrimary.ID == "" || oldPrimary.ID == newPrimary.ID {
		return MakePrimarySnapshotPlan{}, false
	}
	if oldPrimary.IsArchived() || newPrimary.MergedIntoID != oldPrimary.ID {
		return MakePrimarySnapshotPlan{}, false
	}
	if newPrimary.UserID != oldPrimary.UserID || newPrimary.CharacterID != oldPrimary.CharacterID {
		return MakePrimarySnapshotPlan{}, false
	}

	seen := set.FromSlice([]string{oldPrimary.ID, newPrimary.ID})
	siblingIDs := make([]string, 0, len(siblings))
	mergedFrom := make([]string, 0, 1+len(siblings))
	mergedFrom = append(mergedFrom, oldPrimary.ID)
	for _, sib := range siblings {
		if sib.ID == "" || (sib.MergedIntoID != oldPrimary.ID && sib.MergedIntoID != newPrimary.ID) {
			continue
		}
		if sib.UserID != oldPrimary.UserID || sib.CharacterID != oldPrimary.CharacterID {
			continue
		}
		if seen.Contains(sib.ID) {
			continue
		}
		seen.Add(sib.ID)
		mergedFrom = append(mergedFrom, sib.ID)
		if sib.MergedIntoID == oldPrimary.ID {
			siblingIDs = append(siblingIDs, sib.ID)
		}
	}
	slices.Sort(siblingIDs)
	slices.Sort(mergedFrom[1:])

	updatedNew := newPrimary
	updatedNew.MergedIntoID = ""
	updatedNew.MergedAt = nil
	updatedNew.MergedFromIDs = mergedFrom
	updatedNew.IsFocused = oldPrimary.IsActiveFocus()
	updatedNew.FocusedAt = oldPrimary.ActiveFocusedAt()
	updatedNew.UpdatedAt = now

	updatedOld := oldPrimary
	updatedOld.MergedIntoID = newPrimary.ID
	updatedOld.MergedAt = new(now)
	updatedOld.MergedFromIDs = nil
	updatedOld.IsFocused = false
	updatedOld.FocusedAt = nil
	updatedOld.UpdatedAt = now

	return MakePrimarySnapshotPlan{
		NewPrimary: updatedNew,
		OldPrimary: updatedOld,
		SiblingIDs: siblingIDs,
	}, true
}

func (s CharacterSnapshot) BelongsTo(userID, characterID string) bool {
	return s.CharacterID == characterID && (s.UserID == "" || s.UserID == userID)
}

func (s CharacterSnapshot) IsActiveFor(userID, characterID string) bool {
	return s.BelongsTo(userID, characterID) && !s.IsArchived()
}

func (s CharacterSnapshot) IsActiveFocus() bool {
	return s.IsFocused && !s.IsArchived()
}

func (s CharacterSnapshot) ActiveFocusedAt() *time.Time {
	if !s.IsActiveFocus() || s.FocusedAt == nil {
		return nil
	}
	return new(*s.FocusedAt)
}

// EffectiveInstanceID returns the canonical Bungie item instance ID.
// Historical server-tick snapshots populated the 64-bit instance ID on Details.BaseInfo.InstanceID
// while setting top-level InstanceID to the itemHash string.
func (i ItemSnapshot) EffectiveInstanceID() string {
	hashStr := ""
	if i.ItemHash != 0 {
		hashStr = strconv.FormatInt(i.ItemHash, 10)
	}
	baseID := i.Details.BaseInfo.InstanceID
	topID := i.InstanceID

	if baseID != "" && baseID != hashStr {
		return baseID
	}
	if topID != "" && topID != hashStr {
		return topID
	}
	if baseID != "" {
		return baseID
	}
	return topID
}

// BaseIdentityKey returns "{kineticInstanceId}:{energyInstanceId}:{subclassItemHash}"
// when Kinetic, Energy, and Subclass slots are populated with valid identifiers.
func (s CharacterSnapshot) BaseIdentityKey() (string, bool) {
	if len(s.Loadout) == 0 {
		return "", false
	}
	kin, ok := s.Loadout[inventory.KineticKey]
	if !ok {
		return "", false
	}
	kinID := kin.EffectiveInstanceID()
	if kinID == "" {
		return "", false
	}

	en, ok := s.Loadout[inventory.EnergyKey]
	if !ok {
		return "", false
	}
	enID := en.EffectiveInstanceID()
	if enID == "" {
		return "", false
	}

	sub, ok := s.Loadout[inventory.SubClassKey]
	if !ok || sub.ItemHash == 0 {
		return "", false
	}

	return fmt.Sprintf("%s:%s:%d", kinID, enID, sub.ItemHash), true
}

func (s CharacterSnapshot) CanMerge(other CharacterSnapshot) bool {
	keyA, okA := s.BaseIdentityKey()
	if !okA {
		return false
	}
	keyB, okB := other.BaseIdentityKey()
	return okB && keyA == keyB
}

func (l Loadout) Hash() (string, error) {
	return l.hashWithOptions(func(item ItemSnapshot) string {
		return item.InstanceID
	}, true)
}

// PreTraitHash computes the previous canonical loadout hash before active weapon
// trait socket plugs were included in snapshot identity.
func (l Loadout) PreTraitHash() (string, error) {
	return l.hashWithOptions(func(item ItemSnapshot) string {
		return item.InstanceID
	}, false)
}

// LegacyHash computes the historical OneTrick-Scripts/server-tick hash where
// ItemSnapshot.InstanceID held the itemHash string rather than the 64-bit Bungie instance ID.
func (l Loadout) LegacyHash() (string, error) {
	return l.hashWithOptions(func(item ItemSnapshot) string {
		if item.ItemHash != 0 {
			return strconv.FormatInt(item.ItemHash, 10)
		}
		return item.InstanceID
	}, false)
}

// SameWeaponTraitPerks reports whether both loadouts carry identical sorted active
// weapon trait plug hashes across Kinetic, Energy, and Power slots.
func (l Loadout) SameWeaponTraitPerks(other Loadout) bool {
	for _, key := range [...]string{inventory.KineticKey, inventory.EnergyKey, inventory.PowerKey} {
		if !slices.Equal(sortedWeaponTraitHashes(l[key]), sortedWeaponTraitHashes(other[key])) {
			return false
		}
	}
	return true
}

func sortedWeaponTraitHashes(item ItemSnapshot) []int64 {
	traits := item.WeaponTraitPerks()
	if len(traits) == 0 {
		return nil
	}
	hashes := make([]int64, len(traits))
	for i, trait := range traits {
		hashes[i] = trait.Hash
	}
	slices.Sort(hashes)
	return hashes
}

func (l Loadout) hashWithOptions(perkPrefix func(ItemSnapshot) string, includeWeaponTraits bool) (string, error) {
	var hashing []string

	keys := make([]string, 0, len(l))
	for k := range l {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	for _, key := range keys {
		item := l[key]
		hashing = append(hashing, item.Details.BaseInfo.InstanceID)

		perks := slices.Clone(item.Details.Perks)
		slices.SortFunc(perks, func(a, b Perk) int {
			return cmp.Compare(a.Hash, b.Hash)
		})

		prefix := perkPrefix(item)
		for _, perk := range perks {
			hashing = append(hashing, fmt.Sprintf("%s-%d", prefix, perk.Hash))
		}

		if includeWeaponTraits && inventory.IsWeaponBucket(inventory.BucketHashForKey(key)) {
			for _, traitHash := range sortedWeaponTraitHashes(item) {
				hashing = append(hashing, fmt.Sprintf("%s-trait-%d", prefix, traitHash))
			}
		}
	}
	return utils.HashMap(hashing)
}

func (l Loadout) HistoryMeta() HistoryMeta {
	meta := HistoryMeta{
		KineticID: strconv.FormatInt(l[inventory.KineticKey].ItemHash, 10),
		EnergyID:  strconv.FormatInt(l[inventory.EnergyKey].ItemHash, 10),
		PowerID:   strconv.FormatInt(l[inventory.PowerKey].ItemHash, 10),
	}
	for _, key := range [...]string{inventory.KineticKey, inventory.EnergyKey, inventory.PowerKey} {
		item, ok := l[key]
		if !ok || item.ItemHash == 0 {
			continue
		}
		if meta.Items == nil {
			meta.Items = make(map[string]ItemStateMeta, 3)
		}
		meta.Items[strconv.FormatInt(item.ItemHash, 10)] = ItemStateMeta{
			State:    cloneInt32Ptr(item.Details.BaseInfo.State),
			GearTier: cloneInt32Ptr(item.Details.BaseInfo.GearTier),
		}
	}
	return meta
}

// WithHistoryMeta returns a copy of s with per-match weapon State and GearTier
// values from meta applied. Legacy history entries without Items leave s unchanged.
func (s CharacterSnapshot) WithHistoryMeta(meta HistoryMeta) CharacterSnapshot {
	if len(meta.Items) == 0 || len(s.Loadout) == 0 {
		return s
	}
	loadout := make(Loadout, len(s.Loadout))
	for k, item := range s.Loadout {
		cp := cloneItemSnapshot(item)
		if item.ItemHash != 0 {
			if itemMeta, ok := meta.Items[strconv.FormatInt(item.ItemHash, 10)]; ok {
				cp.Details.BaseInfo.State = cloneInt32Ptr(itemMeta.State)
				cp.Details.BaseInfo.GearTier = cloneInt32Ptr(itemMeta.GearTier)
			}
		}
		loadout[k] = cp
	}
	s.Loadout = loadout
	return s
}

func cloneInt32Ptr(p *int32) *int32 {
	if p == nil {
		return nil
	}
	return new(*p)
}

func (l Loadout) WithManifestInfo(lookup func(itemHash int64) (ItemManifest, bool)) (Loadout, int) {
	if l == nil {
		return nil, 0
	}
	updated := make(Loadout, len(l))
	failed := 0
	for key, item := range l {
		cp := cloneItemSnapshot(item)
		def, found := lookup(item.ItemHash)
		if !found {
			failed++
			updated[key] = cp
			continue
		}
		cp.Details.BaseInfo.ItemTypeAndTierDisplayName = def.ItemTypeAndTierDisplayName
		cp.Details.BaseInfo.ItemTypeDisplayName = def.ItemTypeDisplayName
		cp.Details.BaseInfo.TierType = def.TierType
		cp.Details.BaseInfo.TierTypeName = def.TierTypeName
		if def.EquipableItemSetHash != nil {
			h := *def.EquipableItemSetHash
			cp.Details.BaseInfo.EquipableItemSetHash = &h
		} else {
			cp.Details.BaseInfo.EquipableItemSetHash = nil
		}
		updated[key] = cp
	}
	return updated, failed
}

func (s CharacterSnapshot) EnrichPerformance(perf Performance) Performance {
	result := Performance{
		FireteamContext: perf.FireteamContext,
		PlayerStats:     perf.PlayerStats,
		Extra:           maps.Clone(perf.Extra),
		HasWeaponStats:  perf.HasWeaponStats,
	}
	if len(perf.Weapons) == 0 {
		if perf.Weapons != nil {
			result.Weapons = make(map[string]WeaponMetrics)
		}
		return result
	}
	if len(s.Loadout) == 0 {
		weapons := make(map[string]WeaponMetrics, len(perf.Weapons))
		for k, w := range perf.Weapons {
			cp := w
			cp.Stats = maps.Clone(w.Stats)
			if w.Properties != nil {
				props := cloneItemProperties(*w.Properties)
				cp.Properties = &props
			}
			weapons[k] = cp
		}
		result.Weapons = weapons
		return result
	}

	mapping := make(map[int64]ItemProperties, len(s.Loadout))
	for _, component := range s.Loadout {
		mapping[component.ItemHash] = component.Details
	}

	weapons := make(map[string]WeaponMetrics, len(perf.Weapons))
	for key, metric := range perf.Weapons {
		hash := metric.ItemHash(key)
		if hash != 0 {
			key = strconv.FormatInt(hash, 10)
		}
		itemMetric := metric
		itemMetric.Stats = maps.Clone(metric.Stats)
		if props, ok := mapping[hash]; hash != 0 && ok {
			cloned := cloneItemProperties(props)
			itemMetric.Properties = &cloned
		} else if metric.Properties != nil {
			cloned := cloneItemProperties(*metric.Properties)
			itemMetric.Properties = &cloned
		}
		weapons[key] = itemMetric
	}
	result.Weapons = weapons
	return result
}

func historyWeaponSet(weapons map[string]WeaponMetrics) map[string]bool {
	weaponSet := make(map[string]bool, len(weapons))
	for _, weapon := range weapons {
		if weapon.ReferenceID != 0 {
			weaponSet[strconv.FormatInt(weapon.ReferenceID, 10)] = true
		}
	}
	return weaponSet
}

func scoreHistoryWeapons(meta HistoryMeta, weaponSet map[string]bool) int {
	weight := 0
	if weaponSet[meta.KineticID] {
		weight += 2
	}
	if weaponSet[meta.EnergyID] {
		weight += 2
	}
	if weaponSet[meta.PowerID] {
		weight++
	}
	return weight
}

// MatchBestFitHistory scores candidate histories by weapon matches (Kinetic +2, Energy +2, Power +1),
// breaking ties by smallest absolute distance to activityPeriod.
func MatchBestFitHistory(
	histories []HistoryEntry,
	activityPeriod time.Time,
	weapons map[string]WeaponMetrics,
) (HistoryEntry, ConfidenceLevel, bool) {
	if len(histories) == 0 {
		return HistoryEntry{}, ConfidenceNotFound, false
	}

	weaponSet := historyWeaponSet(weapons)

	var (
		bestFit      HistoryEntry
		hasMatch     bool
		bestFitScore int
	)
	for _, h := range histories {
		weight := scoreHistoryWeapons(h.Meta, weaponSet)
		if weight == 0 {
			continue
		}
		if !hasMatch || weight > bestFitScore {
			bestFit = h
			bestFitScore = weight
			hasMatch = true
			continue
		}
		if weight == bestFitScore {
			bestFitDistance := activityPeriod.Sub(bestFit.Timestamp)
			currentDistance := activityPeriod.Sub(h.Timestamp)
			if currentDistance.Abs() < bestFitDistance.Abs() {
				bestFit = h
				bestFitScore = weight
			}
		}
	}

	if !hasMatch {
		return HistoryEntry{}, ConfidenceNoMatch, false
	}

	level := ConfidenceLow
	if bestFitScore >= 4 {
		level = ConfidenceHigh
	} else if bestFitScore >= 2 {
		level = ConfidenceMedium
	}
	return bestFit, level, true
}

// SelectHistoryMeta returns the metadata to apply for a matched history entry.
// When bestFit was captured after activityPeriod, it prefers the latest
// compatible capture from the same snapshot parent (same weapon match score and
// non-empty Items) recorded at or before activityPeriod so later upgrades do
// not leak into earlier matches without borrowing metadata from a different
// snapshot or weapon instance.
func SelectHistoryMeta(
	histories []HistoryEntry,
	bestFit HistoryEntry,
	activityPeriod time.Time,
	weapons map[string]WeaponMetrics,
) HistoryMeta {
	if bestFit.ParentID == "" || !bestFit.Timestamp.After(activityPeriod) {
		return bestFit.Meta
	}
	weaponSet := historyWeaponSet(weapons)
	bestScore := scoreHistoryWeapons(bestFit.Meta, weaponSet)
	if bestScore == 0 {
		return bestFit.Meta
	}

	var (
		selected    HistoryEntry
		hasSelected bool
	)
	for _, h := range histories {
		if h.ParentID != bestFit.ParentID {
			continue
		}
		if h.Timestamp.After(activityPeriod) || len(h.Meta.Items) == 0 {
			continue
		}
		if scoreHistoryWeapons(h.Meta, weaponSet) != bestScore {
			continue
		}
		if !hasSelected || h.Timestamp.After(selected.Timestamp) {
			selected = h
			hasSelected = true
		}
	}
	if !hasSelected {
		return bestFit.Meta
	}
	return selected.Meta
}

func cloneItemSnapshot(item ItemSnapshot) ItemSnapshot {
	cp := item
	if item.BucketHash != nil {
		b := *item.BucketHash
		cp.BucketHash = &b
	}
	cp.Details = cloneItemProperties(item.Details)
	return cp
}

func cloneItemProperties(p ItemProperties) ItemProperties {
	cp := p
	cp.BaseInfo = cloneBaseItemInfo(p.BaseInfo)
	cp.Perks = slices.Clone(p.Perks)
	cp.Stats = maps.Clone(p.Stats)
	cp.Sockets = slices.Clone(p.Sockets)
	return cp
}

func cloneBaseItemInfo(b BaseItemInfo) BaseItemInfo {
	cp := b
	if b.EquipableItemSetHash != nil {
		cp.EquipableItemSetHash = new(*b.EquipableItemSetHash)
	}
	if b.State != nil {
		cp.State = new(*b.State)
	}
	if b.GearTier != nil {
		cp.GearTier = new(*b.GearTier)
	}
	if b.Damage != nil {
		d := *b.Damage
		cp.Damage = &d
	}
	if b.StyleBasicInfo != nil {
		s := cloneBaseItemInfo(*b.StyleBasicInfo)
		cp.StyleBasicInfo = &s
	}
	return cp
}
