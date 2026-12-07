package stats

import (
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
	exoticTierType    int32 = 6
	legendaryTierType int32 = 5
	powerStatHash           = "1935470627"

	exoticTierName    = "exotic"
	legendaryTierName = "legendary"
	powerStatLabel    = "Power"
	legacyPowerLabel  = "Light"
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

type SimilarSnapshot struct {
	Snapshot           domain.CharacterSnapshot
	Tier               SimilarityTier
	ExoticArmorMatch   bool
	PowerWeaponMatch   bool
	ArmorSetBonusMatch bool
	StatDiffs          map[string]int
}

// CompareSimilarLoadout classifies a candidate snapshot against a target snapshot ('high' vs 'base')
// and computes Exotic armor match, Power weapon match, and non-zero ClassStat deltas (candidate - target).
// Individual Legendary armor buckets are intentionally ignored.
func CompareSimilarLoadout(target, candidate *domain.CharacterSnapshot, tierLookup func(int64) int32) SimilarSnapshot {
	var targetLoadout, candLoadout domain.Loadout
	if target != nil {
		targetLoadout = target.Loadout
	}
	if candidate != nil {
		candLoadout = candidate.Loadout
	}

	exoticMatch := exoticArmorMatches(targetLoadout, candLoadout, tierLookup)
	powerMatch := powerWeaponMatches(targetLoadout, candLoadout)
	armorSetBonusMatch := armorSetBonusesMatch(target, candidate)
	statDiffs := computeStatDiffs(target, candidate)

	tier := SimilarityBase
	if exoticMatch {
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
	}
}

func resolveInlineItemTierType(item domain.ItemSnapshot) int32 {
	if item.Details.BaseInfo.TierType != 0 {
		return item.Details.BaseInfo.TierType
	}
	tierName := strings.TrimSpace(item.Details.BaseInfo.TierTypeName)
	displayTypeAndTier := strings.ToLower(strings.TrimSpace(item.Details.BaseInfo.ItemTypeAndTierDisplayName))

	if strings.EqualFold(tierName, exoticTierName) || strings.HasPrefix(displayTypeAndTier, exoticTierName+" ") {
		return exoticTierType
	}
	if strings.EqualFold(tierName, legendaryTierName) || strings.HasPrefix(displayTypeAndTier, legendaryTierName+" ") {
		return legendaryTierType
	}
	return 0
}

func findInlineExoticArmor(loadout domain.Loadout) (string, domain.ItemSnapshot, bool) {
	for _, bucketKey := range inventory.ArmorBucketKeys() {
		item, ok := loadout[bucketKey]
		if !ok {
			continue
		}
		if resolveInlineItemTierType(item) == exoticTierType {
			return bucketKey, item, true
		}
	}
	return "", domain.ItemSnapshot{}, false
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
			if !ok || item.ItemHash == 0 {
				continue
			}
			if resolveInlineItemTierType(item) == 0 {
				if missing == nil {
					missing = set.NewOrdered[int64]()
				}
				missing.Add(item.ItemHash)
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
	if loadout == nil {
		return "", domain.ItemSnapshot{}, false
	}
	if bucketKey, item, ok := findInlineExoticArmor(loadout); ok {
		return bucketKey, item, true
	}
	if tierLookup == nil {
		return "", domain.ItemSnapshot{}, false
	}
	for _, bucketKey := range inventory.ArmorBucketKeys() {
		item, ok := loadout[bucketKey]
		if !ok || item.ItemHash == 0 {
			continue
		}
		if resolveInlineItemTierType(item) == 0 && tierLookup(item.ItemHash) == exoticTierType {
			return bucketKey, item, true
		}
	}
	return "", domain.ItemSnapshot{}, false
}

func exoticArmorMatches(target, candidate domain.Loadout, tierLookup func(int64) int32) bool {
	tBucket, tItem, tFound := findEquippedExoticArmor(target, tierLookup)
	cBucket, cItem, cFound := findEquippedExoticArmor(candidate, tierLookup)

	if !tFound && !cFound {
		return true
	}
	if tFound != cFound || tBucket != cBucket {
		return false
	}

	// Prismatic Exotic Class Items (Relativism, Stoicism, Solipsism) share a single ItemHash per class
	// while rolling random pairs of exotic perks, so require matching instance ID (or active perks fallback).
	if tBucket == inventory.ClassArmorKey {
		if tItem.ItemHash != 0 && cItem.ItemHash != 0 && tItem.ItemHash != cItem.ItemHash {
			return false
		}
		tInst := tItem.EffectiveInstanceID()
		cInst := cItem.EffectiveInstanceID()
		tHashStr := strconv.FormatInt(tItem.ItemHash, 10)
		cHashStr := strconv.FormatInt(cItem.ItemHash, 10)

		if tInst != "" && cInst != "" && tInst != tHashStr && cInst != cHashStr {
			return tInst == cInst
		}
		return tItem.ItemHash == cItem.ItemHash && equalPerkHashes(tItem.Details.Perks, cItem.Details.Perks)
	}

	return tItem.ItemHash != 0 && tItem.ItemHash == cItem.ItemHash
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
