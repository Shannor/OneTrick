package stats

import (
	"cmp"
	"oneTrick/core/domain"
	"oneTrick/core/inventory"
	"oneTrick/set"
	"slices"
	"strconv"
	"strings"
)

type SimilarTierFilter string

const (
	SimilarTierAll  SimilarTierFilter = "all"
	SimilarTierHigh SimilarTierFilter = "high"
)

type SimilarSnapshotsParams struct {
	SnapshotID   string
	IncludeStats bool
	Tier         SimilarTierFilter
	GameMode     string
}

const (
	exoticTierType    int32 = domain.ExoticTierType
	legendaryTierType int32 = domain.LegendaryTierType
	powerStatHash           = "1935470627"

	powerStatLabel   = "Power"
	legacyPowerLabel = "Light"
)

// ComputeDomainSimilarCounts groups all active (non-archived) snapshots by their BaseIdentityKey
// ("{kineticInstanceId}:{energyInstanceId}:{subclassItemHash}") and returns a map of
// snapshot ID -> count of other active mergeable snapshots on the character (len(group)-1).
func ComputeDomainSimilarCounts(snapshots []domain.CharacterSnapshot) map[string]int {
	similarCounts := make(map[string]int)

	byKey := make(map[string][]string)
	seen := set.New[string]()

	for i := range snapshots {
		snap := snapshots[i]
		if snap.ID == "" || snap.IsArchived() {
			continue
		}
		if seen.Contains(snap.ID) {
			continue
		}
		seen.Add(snap.ID)

		key, ok := snap.BaseIdentityKey()
		if !ok {
			continue
		}
		byKey[key] = append(byKey[key], snap.ID)
	}

	for _, ids := range byKey {
		if len(ids) < 2 {
			continue
		}
		peerCount := len(ids) - 1
		for _, id := range ids {
			similarCounts[id] = peerCount
		}
	}

	return similarCounts
}

type SimilarityTier string

const (
	SimilarityBase SimilarityTier = "base"
	SimilarityHigh SimilarityTier = "high"
)

type PerkDiff struct {
	Hash int64
	Name string
	Icon string
}

type SlotComparison struct {
	Available bool
	Match     bool
	Target    []PerkDiff
	Candidate []PerkDiff
	Added     []PerkDiff
	Removed   []PerkDiff
}

type WeaponTraitComparison struct {
	Kinetic SlotComparison
	Energy  SlotComparison
}

type SubclassComparison struct {
	Super     SlotComparison
	Aspects   SlotComparison
	Fragments SlotComparison
}

type ArmorModComparison struct {
	Helmet    SlotComparison
	Gauntlets SlotComparison
	Chest     SlotComparison
	Legs      SlotComparison
	ClassItem SlotComparison
}

type ArmorSetBonusSummary struct {
	SetHash     int64
	SetName     string
	PieceCount  int
	ActivePerks []domain.ArmorSetBonusPerk
}

type ArmorSetComparison struct {
	Available     bool
	BonusMatch    bool
	PieceMatch    bool
	TargetSets    []ArmorSetBonusSummary
	CandidateSets []ArmorSetBonusSummary
}

type SimilarityOptions struct {
	EnableV2         bool
	IncludeArmorMods bool
	TierLookup       func(int64) int32
	ItemDefs         map[int64]domain.ItemManifest
	ItemSetIndex     domain.ItemSetIndex
	PerkDefs         map[int64]domain.PerkManifest
}

type SimilarSnapshot struct {
	Snapshot           domain.CharacterSnapshot
	Tier               SimilarityTier
	ExoticArmorMatch   bool
	PowerWeaponMatch   bool
	ArmorSetBonusMatch bool
	StatDiffs          map[string]int
	WeaponTraits       WeaponTraitComparison
	ArmorSets          ArmorSetComparison
	Subclass           SubclassComparison
	ArmorMods          ArmorModComparison
}

// CompareSimilarLoadout classifies a candidate snapshot against a target snapshot ('high' vs 'base')
// using legacy v1 rules (Exotic armor match only).
func CompareSimilarLoadout(target, candidate *domain.CharacterSnapshot, tierLookup func(int64) int32) SimilarSnapshot {
	return CompareSimilarLoadoutWithOptions(target, candidate, SimilarityOptions{
		TierLookup: tierLookup,
	})
}

// CompareSimilarLoadoutWithOptions classifies a candidate snapshot against a target snapshot and
// computes structured diffs for Kinetic/Energy active weapon traits, armor sets/bonuses, and
// Subclass Super/Aspects/Fragments. Armor mod diffs require IncludeArmorMods.
func CompareSimilarLoadoutWithOptions(target, candidate *domain.CharacterSnapshot, opts SimilarityOptions) SimilarSnapshot {
	var targetLoadout, candLoadout domain.Loadout
	if target != nil {
		targetLoadout = target.Loadout
	}
	if candidate != nil {
		candLoadout = candidate.Loadout
	}

	exoticMatch, exoticResolved := exoticArmorMatchesWithStatus(targetLoadout, candLoadout, opts.TierLookup)
	powerMatch := powerWeaponMatches(targetLoadout, candLoadout)
	armorSetBonusMatch := armorSetBonusesMatch(target, candidate)
	statDiffs := computeStatDiffs(target, candidate)

	weaponTraits := WeaponTraitComparison{
		Kinetic: compareWeaponTraits(targetLoadout[inventory.KineticKey], candLoadout[inventory.KineticKey], opts.ItemDefs),
		Energy:  compareWeaponTraits(targetLoadout[inventory.EnergyKey], candLoadout[inventory.EnergyKey], opts.ItemDefs),
	}
	armorSets := compareArmorSets(target, candidate, opts.ItemSetIndex, opts.ItemDefs, opts.PerkDefs)
	subclass := compareSubclass(targetLoadout[inventory.SubClassKey], candLoadout[inventory.SubClassKey], opts.ItemDefs)
	var armorMods ArmorModComparison
	if opts.IncludeArmorMods {
		armorMods = compareArmorMods(targetLoadout, candLoadout, opts.ItemDefs)
	}

	tier := SimilarityBase
	if opts.EnableV2 {
		if exoticResolved && exoticMatch &&
			weaponTraits.Kinetic.Available && weaponTraits.Kinetic.Match &&
			weaponTraits.Energy.Available && weaponTraits.Energy.Match &&
			armorSets.Available && armorSets.BonusMatch &&
			subclass.Super.Available && subclass.Super.Match &&
			subclass.Aspects.Available && subclass.Aspects.Match &&
			subclass.Fragments.Available && subclass.Fragments.Match {
			tier = SimilarityHigh
		}
	} else if exoticMatch {
		tier = SimilarityHigh
	}

	var candVal domain.CharacterSnapshot
	if candidate != nil {
		candVal = *candidate
	}

	return SimilarSnapshot{
		Snapshot:           candVal,
		Tier:               tier,
		ExoticArmorMatch:   exoticMatch,
		PowerWeaponMatch:   powerMatch,
		ArmorSetBonusMatch: armorSetBonusMatch,
		StatDiffs:          statDiffs,
		WeaponTraits:       weaponTraits,
		ArmorSets:          armorSets,
		Subclass:           subclass,
		ArmorMods:          armorMods,
	}
}

func resolveInlineItemTierType(item domain.ItemSnapshot) int32 {
	return item.InlineTierType()
}

func findInlineExoticArmor(loadout domain.Loadout) (string, domain.ItemSnapshot, bool) {
	return loadout.FindInlineExoticArmor()
}

func collectMissingArmorTierHashes(target *domain.CharacterSnapshot, candidates []domain.CharacterSnapshot) []int64 {
	var missing *set.OrderedSet[int64]
	collectFromLoadout := func(loadout domain.Loadout) {
		if loadout == nil {
			return
		}
		if _, _, ok := findInlineExoticArmor(loadout); ok {
			return
		}
		for _, bucketKey := range inventory.ArmorBucketKeys() {
			item, ok := loadout[bucketKey]
			if !ok {
				continue
			}
			hash := item.EffectiveItemHash()
			if hash == 0 {
				continue
			}
			if resolveInlineItemTierType(item) == 0 {
				if missing == nil {
					missing = set.NewOrdered[int64]()
				}
				missing.Add(hash)
			}
		}
	}

	if target != nil {
		collectFromLoadout(target.Loadout)
	}
	for i := range candidates {
		collectFromLoadout(candidates[i].Loadout)
	}
	if missing == nil || missing.Size() == 0 {
		return nil
	}
	return missing.ToSlice()
}

func findEquippedExoticArmor(loadout domain.Loadout, tierLookup func(int64) int32) (string, domain.ItemSnapshot, bool) {
	return loadout.FindExoticArmor(tierLookup)
}

func exoticArmorMatches(target, candidate domain.Loadout, tierLookup func(int64) int32) bool {
	match, _ := exoticArmorMatchesWithStatus(target, candidate, tierLookup)
	return match
}

func isExoticArmorResolved(loadout domain.Loadout, found bool, tierLookup func(int64) int32) bool {
	if found {
		return true
	}
	if !loadout.HasAllArmorSlots() {
		return false
	}
	for _, bucketKey := range inventory.ArmorBucketKeys() {
		item := loadout[bucketKey]
		hash := item.EffectiveItemHash()
		if item.InlineTierType() == 0 && (tierLookup == nil || tierLookup(hash) == 0) {
			return false
		}
	}
	return true
}

func exoticArmorMatchesWithStatus(target, candidate domain.Loadout, tierLookup func(int64) int32) (bool, bool) {
	tBucket, tItem, tFound := findEquippedExoticArmor(target, tierLookup)
	cBucket, cItem, cFound := findEquippedExoticArmor(candidate, tierLookup)

	tResolved := isExoticArmorResolved(target, tFound, tierLookup)
	cResolved := isExoticArmorResolved(candidate, cFound, tierLookup)
	resolved := tResolved && cResolved

	if !tFound && !cFound {
		return true, resolved
	}
	if tFound != cFound || tBucket != cBucket {
		return false, resolved
	}

	tHash := tItem.EffectiveItemHash()
	cHash := cItem.EffectiveItemHash()

	// Prismatic Exotic Class Items (Relativism, Stoicism, Solipsism) share a single ItemHash per class
	// while rolling random pairs of exotic perks, so require matching instance ID (or active perks fallback).
	if tBucket == inventory.ClassArmorKey {
		if tHash != 0 && cHash != 0 && tHash != cHash {
			return false, resolved
		}
		tInst := tItem.EffectiveInstanceID()
		cInst := cItem.EffectiveInstanceID()
		tHashStr := strconv.FormatInt(tHash, 10)
		cHashStr := strconv.FormatInt(cHash, 10)

		if tInst != "" && cInst != "" && tInst != tHashStr && cInst != cHashStr {
			return tInst == cInst, resolved
		}
		return tHash != 0 && tHash == cHash && equalPerkHashes(tItem.Details.Perks, cItem.Details.Perks), resolved
	}

	return tHash != 0 && tHash == cHash, resolved
}

func equalPerkHashes(a, b []domain.Perk) bool {
	if len(a) != len(b) {
		return false
	}
	if len(a) == 0 {
		return true
	}
	aHashes := make([]int64, len(a))
	bHashes := make([]int64, len(b))
	for i := range a {
		aHashes[i] = a[i].Hash
	}
	for i := range b {
		bHashes[i] = b[i].Hash
	}
	slices.Sort(aHashes)
	slices.Sort(bHashes)
	return slices.Equal(aHashes, bHashes)
}

func powerWeaponMatches(target, candidate domain.Loadout) bool {
	if target == nil && candidate == nil {
		return true
	}
	var tPow, cPow domain.ItemSnapshot
	var tOK, cOK bool
	if target != nil {
		tPow, tOK = target[inventory.PowerKey]
	}
	if candidate != nil {
		cPow, cOK = candidate[inventory.PowerKey]
	}
	if !tOK && !cOK {
		return true
	}
	if tOK != cOK {
		return false
	}

	tInst := tPow.EffectiveInstanceID()
	cInst := cPow.EffectiveInstanceID()
	tHashStr := strconv.FormatInt(tPow.ItemHash, 10)
	cHashStr := strconv.FormatInt(cPow.ItemHash, 10)

	if tInst != "" && cInst != "" && tInst != tHashStr && cInst != cHashStr {
		return tInst == cInst
	}
	return tPow.ItemHash != 0 && tPow.ItemHash == cPow.ItemHash
}

func computeStatDiffs(target, candidate *domain.CharacterSnapshot) map[string]int {
	if target == nil && candidate == nil {
		return nil
	}
	var tStats, cStats map[string]domain.ClassStat
	if target != nil && target.Stats != nil {
		tStats = target.Stats
	}
	if candidate != nil && candidate.Stats != nil {
		cStats = candidate.Stats
	}
	if len(tStats) == 0 && len(cStats) == 0 {
		return nil
	}

	keys := set.New[string]()
	for k := range tStats {
		keys.Add(k)
	}
	for k := range cStats {
		keys.Add(k)
	}

	diffs := make(map[string]int)
	for k := range keys.All() {
		if k == powerStatHash {
			continue
		}
		tStat, tOK := tStats[k]
		cStat, cOK := cStats[k]

		label := k
		if tOK && strings.TrimSpace(tStat.Name) != "" {
			label = strings.TrimSpace(tStat.Name)
		} else if cOK && strings.TrimSpace(cStat.Name) != "" {
			label = strings.TrimSpace(cStat.Name)
		}

		if strings.EqualFold(label, powerStatLabel) || strings.EqualFold(label, legacyPowerLabel) {
			continue
		}

		delta := int(cStat.Value) - int(tStat.Value)
		if delta != 0 {
			diffs[label] = delta
		}
	}

	if len(diffs) == 0 {
		return nil
	}
	return diffs
}

type unlockedSetPerkKey struct {
	setHash  int64
	perkHash int64
}

func unlockedArmorSetPerks(snap *domain.CharacterSnapshot) *set.Set[unlockedSetPerkKey] {
	var unlocked *set.Set[unlockedSetPerkKey]
	if snap == nil {
		return nil
	}
	for _, bonus := range snap.ArmorSetBonuses {
		for _, perk := range bonus.ActivePerks {
			if unlocked == nil {
				unlocked = set.New[unlockedSetPerkKey]()
			}
			unlocked.Add(unlockedSetPerkKey{setHash: bonus.SetHash, perkHash: perk.Hash})
		}
	}
	return unlocked
}

func armorSetBonusesMatch(target, candidate *domain.CharacterSnapshot) bool {
	tUnlocked := unlockedArmorSetPerks(target)
	cUnlocked := unlockedArmorSetPerks(candidate)
	if tUnlocked == nil || cUnlocked == nil {
		return tUnlocked == cUnlocked
	}
	if tUnlocked.Size() != cUnlocked.Size() {
		return false
	}
	for key := range tUnlocked.All() {
		if !cUnlocked.Contains(key) {
			return false
		}
	}
	return true
}

func compareWeaponTraits(targetItem, candidateItem domain.ItemSnapshot, defs map[int64]domain.ItemManifest) SlotComparison {
	tTraits, tAvail := targetItem.ResolveWeaponTraitPerks(defs)
	cTraits, cAvail := candidateItem.ResolveWeaponTraitPerks(defs)
	return comparePerkLists(toPerkDiffsFromTraits(tTraits), tAvail, toPerkDiffsFromTraits(cTraits), cAvail)
}

func compareSubclass(targetSub, candidateSub domain.ItemSnapshot, defs map[int64]domain.ItemManifest) SubclassComparison {
	tChoices := targetSub.SubclassChoices(defs)
	cChoices := candidateSub.SubclassChoices(defs)
	return SubclassComparison{
		Super:     comparePerkLists(toPerkDiffsFromSubclass(tChoices.Super), tChoices.SuperAvailable, toPerkDiffsFromSubclass(cChoices.Super), cChoices.SuperAvailable),
		Aspects:   comparePerkLists(toPerkDiffsFromSubclass(tChoices.Aspects), tChoices.AspectsAvailable, toPerkDiffsFromSubclass(cChoices.Aspects), cChoices.AspectsAvailable),
		Fragments: comparePerkLists(toPerkDiffsFromSubclass(tChoices.Fragments), tChoices.FragmentsAvailable, toPerkDiffsFromSubclass(cChoices.Fragments), cChoices.FragmentsAvailable),
	}
}

func compareArmorMods(targetLoadout, candidateLoadout domain.Loadout, defs map[int64]domain.ItemManifest) ArmorModComparison {
	compareSlot := func(bucketKey string) SlotComparison {
		tMods, tAvail := targetLoadout[bucketKey].ResolveArmorMods(defs)
		cMods, cAvail := candidateLoadout[bucketKey].ResolveArmorMods(defs)
		return comparePerkMultiset(toPerkDiffsFromArmorMods(tMods), tAvail, toPerkDiffsFromArmorMods(cMods), cAvail)
	}
	return ArmorModComparison{
		Helmet:    compareSlot(inventory.HelmetArmorKey),
		Gauntlets: compareSlot(inventory.GauntletsArmorKey),
		Chest:     compareSlot(inventory.ChestArmorKey),
		Legs:      compareSlot(inventory.LegArmorKey),
		ClassItem: compareSlot(inventory.ClassArmorKey),
	}
}

func toPerkDiffsFromArmorMods(mods []domain.ArmorModPlug) []PerkDiff {
	if len(mods) == 0 {
		return nil
	}
	out := make([]PerkDiff, len(mods))
	for i, mod := range mods {
		out[i] = PerkDiff{
			Hash: mod.Hash,
			Name: mod.Name,
			Icon: mod.Icon,
		}
	}
	slices.SortFunc(out, sortPerkDiff)
	return out
}

// comparePerkMultiset requires both slices to be sorted by Hash.
func comparePerkMultiset(target []PerkDiff, targetAvail bool, candidate []PerkDiff, candidateAvail bool) SlotComparison {
	if !targetAvail || !candidateAvail {
		return SlotComparison{
			Available: false,
			Target:    target,
			Candidate: candidate,
		}
	}

	var added, removed []PerkDiff
	i, j := 0, 0
	for i < len(target) && j < len(candidate) {
		switch cmp.Compare(target[i].Hash, candidate[j].Hash) {
		case -1:
			removed = append(removed, target[i])
			i++
		case 1:
			added = append(added, candidate[j])
			j++
		case 0:
			i++
			j++
		}
	}
	removed = append(removed, target[i:]...)
	added = append(added, candidate[j:]...)

	return SlotComparison{
		Available: true,
		Match:     len(added) == 0 && len(removed) == 0,
		Target:    target,
		Candidate: candidate,
		Added:     added,
		Removed:   removed,
	}
}

func toPerkDiffsFromTraits(traits []domain.WeaponTraitPerk) []PerkDiff {
	if len(traits) == 0 {
		return nil
	}
	out := make([]PerkDiff, len(traits))
	for i, trait := range traits {
		out[i] = PerkDiff{
			Hash: trait.Hash,
			Name: trait.Name,
			Icon: trait.Icon,
		}
	}
	slices.SortFunc(out, sortPerkDiff)
	return out
}

func toPerkDiffsFromSubclass(plugs []domain.SubclassPlug) []PerkDiff {
	if len(plugs) == 0 {
		return nil
	}
	out := make([]PerkDiff, len(plugs))
	for i, plug := range plugs {
		out[i] = PerkDiff{
			Hash: plug.Hash,
			Name: plug.Name,
			Icon: plug.Icon,
		}
	}
	slices.SortFunc(out, sortPerkDiff)
	return out
}

func sortPerkDiff(a, b PerkDiff) int {
	return cmp.Compare(a.Hash, b.Hash)
}

func comparePerkLists(target []PerkDiff, targetAvail bool, candidate []PerkDiff, candidateAvail bool) SlotComparison {
	if !targetAvail || !candidateAvail {
		return SlotComparison{
			Available: false,
			Target:    target,
			Candidate: candidate,
		}
	}

	targetSet := make(map[int64]PerkDiff, len(target))
	for _, p := range target {
		targetSet[p.Hash] = p
	}
	candSet := make(map[int64]PerkDiff, len(candidate))
	for _, p := range candidate {
		candSet[p.Hash] = p
	}

	var added, removed []PerkDiff
	for hash, p := range candSet {
		if _, ok := targetSet[hash]; !ok {
			added = append(added, p)
		}
	}
	for hash, p := range targetSet {
		if _, ok := candSet[hash]; !ok {
			removed = append(removed, p)
		}
	}
	slices.SortFunc(added, sortPerkDiff)
	slices.SortFunc(removed, sortPerkDiff)

	return SlotComparison{
		Available: true,
		Match:     len(added) == 0 && len(removed) == 0,
		Target:    target,
		Candidate: candidate,
		Added:     added,
		Removed:   removed,
	}
}

func compareArmorSets(
	target, candidate *domain.CharacterSnapshot,
	setIdx domain.ItemSetIndex,
	itemDefs map[int64]domain.ItemManifest,
	perkDefs map[int64]domain.PerkManifest,
) ArmorSetComparison {
	var (
		tSets  []domain.ArmorSetCount
		tAvail bool
		cSets  []domain.ArmorSetCount
		cAvail bool
	)
	if target != nil {
		tSets, tAvail = target.ResolveArmorSets(setIdx, itemDefs, perkDefs)
	}
	if candidate != nil {
		cSets, cAvail = candidate.ResolveArmorSets(setIdx, itemDefs, perkDefs)
	}

	targetSummaries := toArmorSetBonusSummaries(tSets)
	candSummaries := toArmorSetBonusSummaries(cSets)
	if !tAvail || !cAvail {
		return ArmorSetComparison{
			Available:     false,
			TargetSets:    targetSummaries,
			CandidateSets: candSummaries,
		}
	}

	return ArmorSetComparison{
		Available:     true,
		BonusMatch:    armorSetCountsBonusesEqual(tSets, cSets),
		PieceMatch:    armorSetCountsPiecesEqual(tSets, cSets),
		TargetSets:    targetSummaries,
		CandidateSets: candSummaries,
	}
}

func toArmorSetBonusSummaries(sets []domain.ArmorSetCount) []ArmorSetBonusSummary {
	if len(sets) == 0 {
		return nil
	}
	out := make([]ArmorSetBonusSummary, len(sets))
	for i, s := range sets {
		out[i] = ArmorSetBonusSummary{
			SetHash:     s.SetHash,
			SetName:     s.SetName,
			PieceCount:  s.PieceCount,
			ActivePerks: slices.Clone(s.ActivePerks),
		}
	}
	return out
}

func armorSetCountsBonusesEqual(a, b []domain.ArmorSetCount) bool {
	aUnlocked := set.New[unlockedSetPerkKey]()
	for _, s := range a {
		for _, p := range s.ActivePerks {
			aUnlocked.Add(unlockedSetPerkKey{setHash: s.SetHash, perkHash: p.Hash})
		}
	}
	bUnlocked := set.New[unlockedSetPerkKey]()
	for _, s := range b {
		for _, p := range s.ActivePerks {
			bUnlocked.Add(unlockedSetPerkKey{setHash: s.SetHash, perkHash: p.Hash})
		}
	}
	if aUnlocked.Size() != bUnlocked.Size() {
		return false
	}
	for key := range aUnlocked.All() {
		if !bUnlocked.Contains(key) {
			return false
		}
	}
	return true
}

func armorSetCountsPiecesEqual(a, b []domain.ArmorSetCount) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].SetHash != b[i].SetHash || a[i].PieceCount != b[i].PieceCount {
			return false
		}
	}
	return true
}

func needsArmorSetFallback(snap *domain.CharacterSnapshot) bool {
	return snap != nil && snap.Loadout.HasAllArmorSlots()
}

func collectEquippedArmorSetPerkIDs(
	target *domain.CharacterSnapshot,
	candidates []domain.CharacterSnapshot,
	setIdx domain.ItemSetIndex,
	itemDefs map[int64]domain.ItemManifest,
) []int64 {
	if len(setIdx.Sets) == 0 {
		return nil
	}
	perkIDs := set.NewOrdered[int64]()
	collectFromSnap := func(snap *domain.CharacterSnapshot) {
		if snap == nil || len(snap.ArmorSetBonuses) > 0 || !snap.Loadout.HasAllArmorSlots() {
			return
		}
		for _, bucketKey := range inventory.ArmorBucketKeys() {
			item := snap.Loadout[bucketKey]
			setHash, resolved := setIdx.ResolveItemSetHash(item, itemDefs)
			if !resolved || setHash == 0 {
				continue
			}
			for _, sp := range setIdx.Sets[setHash].SetPerks {
				if sp.SandboxPerkHash != 0 {
					perkIDs.Add(sp.SandboxPerkHash)
				}
			}
		}
	}
	collectFromSnap(target)
	for i := range candidates {
		collectFromSnap(&candidates[i])
	}
	if perkIDs.Size() == 0 {
		return nil
	}
	return perkIDs.ToSlice()
}

func collectSimilarityItemHashes(target *domain.CharacterSnapshot, candidates []domain.CharacterSnapshot, includeArmorModSockets bool) []int64 {
	hashes := set.NewOrdered[int64]()
	for _, h := range collectMissingArmorTierHashes(target, candidates) {
		hashes.Add(h)
	}
	collectFromSnap := func(snap *domain.CharacterSnapshot) {
		if snap == nil || len(snap.Loadout) == 0 {
			return
		}
		for _, bucketKey := range [...]string{inventory.KineticKey, inventory.EnergyKey, inventory.SubClassKey} {
			item, ok := snap.Loadout[bucketKey]
			if !ok {
				continue
			}
			for _, plugHash := range item.UntypedVisibleSocketPlugHashes() {
				hashes.Add(plugHash)
			}
		}
		if includeArmorModSockets {
			for _, bucketKey := range inventory.ArmorBucketKeys() {
				for _, plugHash := range snap.Loadout[bucketKey].UntypedVisibleSocketPlugHashes() {
					hashes.Add(plugHash)
				}
			}
		}
		if needsArmorSetFallback(snap) {
			for _, bucketKey := range inventory.ArmorBucketKeys() {
				item := snap.Loadout[bucketKey]
				if item.Details.BaseInfo.EquipableItemSetHash == nil {
					hashes.Add(item.EffectiveItemHash())
				}
			}
		}
	}
	collectFromSnap(target)
	for i := range candidates {
		collectFromSnap(&candidates[i])
	}
	if hashes.Size() == 0 {
		return nil
	}
	return hashes.ToSlice()
}

func anyNeedsArmorSetFallback(target *domain.CharacterSnapshot, candidates []domain.CharacterSnapshot) bool {
	if needsArmorSetFallback(target) {
		return true
	}
	for i := range candidates {
		if needsArmorSetFallback(&candidates[i]) {
			return true
		}
	}
	return false
}
