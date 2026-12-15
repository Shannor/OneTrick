package domain

import (
	"cmp"
	"oneTrick/core/inventory"
	"oneTrick/ptr"
	"oneTrick/set"
	"regexp"
	"slices"
	"strings"
)

type CatalystState string

const (
	CatalystStateNone   CatalystState = "none"
	CatalystStateEmpty  CatalystState = "empty"
	CatalystStateActive CatalystState = "active"
)

const (
	ExoticTierType    int32 = 6
	LegendaryTierType int32 = 5

	ornamentSocketType = "ornament"
	superSocketType    = "super"
	traitSocketType    = "trait"
	emptySocketKeyword = "empty"
	emptySocketPrefix  = "empty "
	exoticTierName     = "exotic"
	legendaryTierName  = "legendary"
	exoticTierType     = ExoticTierType

	emptyEnhancementSocketHash     = 253922071
	emptyGearTierUpgradeSocketHash = 780815822
	emptyCatalystSocketHash        = 1498917124
	emptyCraftedCatalystSocketHash = 1649663920
	enhancement1PlugHash           = 2728416798
	enhancement2PlugHash           = 2728416797
	enhancement3PlugHash           = 2728416796
)

var (
	enhancedType         = regexp.MustCompile(`(?i)\benhanced\b`)
	enhancementLevelName = regexp.MustCompile(`(?i)^enhancement\s+[1-3]\b`)
	tierUpgradeName      = regexp.MustCompile(`(?i)^tier\s+[2-5]\s+upgrade\b`)
	emptyCatalystName    = regexp.MustCompile(`(?i)^empty\s+catalyst\b`)
	catalystName         = regexp.MustCompile(`(?i)\bcatalyst\b`)
	exoticRefitName      = regexp.MustCompile(`(?i)\brefit$`)
	exoticMasterworkName = regexp.MustCompile(`(?i)^(?:upgrade\s+|upgraded\s+|exotic\s+)?masterwork(?:ed)?$`)
)

func (i ItemSnapshot) DisplayName() string {
	return cmp.Or(strings.TrimSpace(i.Details.BaseInfo.Name), strings.TrimSpace(i.Name))
}

func (i ItemSnapshot) EffectiveItemHash() int64 {
	return cmp.Or(i.ItemHash, i.Details.BaseInfo.ItemHash)
}

func (i ItemSnapshot) EffectiveBucketHash() int64 {
	return cmp.Or(i.Details.BaseInfo.BucketHash, ptr.Deref(i.BucketHash))
}

// IsNonWeapon reports whether the item's recorded bucket identifies armor or a subclass.
func (i ItemSnapshot) IsNonWeapon() bool {
	bucket := i.EffectiveBucketHash()
	return bucket == inventory.SubClass || inventory.IsArmorBucket(bucket)
}

func (i ItemSnapshot) IsEnhancedWeapon() bool {
	return !i.IsNonWeapon() && slices.ContainsFunc(i.Details.Sockets, Socket.IsEnhancement)
}

func (i ItemSnapshot) CatalystState() CatalystState {
	if i.IsNonWeapon() || !i.Details.BaseInfo.IsExotic() {
		return CatalystStateNone
	}
	state := CatalystStateNone
	for _, socket := range i.Details.Sockets {
		switch socket.CatalystState() {
		case CatalystStateEmpty:
			state = CatalystStateEmpty
		case CatalystStateActive:
			return CatalystStateActive
		}
	}
	return state
}

func (info BaseItemInfo) IsExotic() bool {
	return info.TierType == ExoticTierType || strings.EqualFold(info.TierTypeName, exoticTierName)
}

func ResolveTierType(tierType int32, tierTypeName, itemTypeAndTierDisplayName string) int32 {
	if tierType != 0 {
		return tierType
	}
	trimmedName := strings.TrimSpace(tierTypeName)
	displayTypeAndTier := strings.ToLower(strings.TrimSpace(itemTypeAndTierDisplayName))

	if strings.EqualFold(trimmedName, exoticTierName) || strings.HasPrefix(displayTypeAndTier, exoticTierName+" ") {
		return ExoticTierType
	}
	if strings.EqualFold(trimmedName, legendaryTierName) || strings.HasPrefix(displayTypeAndTier, legendaryTierName+" ") {
		return LegendaryTierType
	}
	return 0
}

func (i ItemSnapshot) InlineTierType() int32 {
	base := i.Details.BaseInfo
	return ResolveTierType(base.TierType, base.TierTypeName, base.ItemTypeAndTierDisplayName)
}

// UniquePerkHashes returns sorted, deduplicated non-zero sandbox perk hashes for the item.
func (i ItemSnapshot) UniquePerkHashes() []int64 {
	if len(i.Details.Perks) == 0 {
		return nil
	}
	hashes := make([]int64, 0, len(i.Details.Perks))
	for _, perk := range i.Details.Perks {
		if perk.Hash != 0 {
			hashes = append(hashes, perk.Hash)
		}
	}
	if len(hashes) == 0 {
		return nil
	}
	slices.Sort(hashes)
	return slices.Clip(slices.Compact(hashes))
}

type WeaponTraitPerk struct {
	Hash int64
	Name string
	Icon string
}

// WeaponTraitPerks extracts active gameplay trait perks for an equipped weapon.
// Snapshots with populated sockets filter strictly to visible, enabled trait sockets
// (major trait columns and origin traits), while legacy snapshots without socket metadata
// fall back to Details.Perks.
func (i ItemSnapshot) WeaponTraitPerks() []WeaponTraitPerk {
	if len(i.Details.Sockets) > 0 || i.Details.HasSockets {
		var (
			out  []WeaponTraitPerk
			seen *set.Set[int64]
		)
		for _, socket := range i.Details.Sockets {
			if !socket.IsWeaponTrait() {
				continue
			}
			hash := int64(socket.PlugHash)
			if hash < 0 {
				hash = int64(uint32(socket.PlugHash))
			}
			if seen == nil {
				seen = set.New[int64]()
			}
			if seen.Contains(hash) {
				continue
			}
			seen.Add(hash)
			if out == nil {
				out = make([]WeaponTraitPerk, 0, 3)
			}
			out = append(out, WeaponTraitPerk{
				Hash: hash,
				Name: strings.TrimSpace(socket.Name),
				Icon: NormalizeBungieIconURL(socket.Icon),
			})
		}
		return out
	}

	if len(i.Details.Perks) == 0 {
		return nil
	}
	var (
		out  []WeaponTraitPerk
		seen *set.Set[int64]
	)
	for _, perk := range i.Details.Perks {
		name := strings.TrimSpace(perk.Name)
		if perk.Hash == 0 || name == "" {
			continue
		}
		if seen == nil {
			seen = set.New[int64]()
		}
		if seen.Contains(perk.Hash) {
			continue
		}
		seen.Add(perk.Hash)
		if out == nil {
			out = make([]WeaponTraitPerk, 0, len(i.Details.Perks))
		}
		out = append(out, WeaponTraitPerk{
			Hash: perk.Hash,
			Name: name,
			Icon: NormalizeBungieIconURL(perk.IconPath),
		})
	}
	return out
}

func (l Loadout) FindInlineExoticArmor() (string, ItemSnapshot, bool) {
	for _, bucketKey := range inventory.ArmorBucketKeys() {
		item, ok := l[bucketKey]
		if !ok {
			continue
		}
		if item.InlineTierType() == ExoticTierType {
			return bucketKey, item, true
		}
	}
	return "", ItemSnapshot{}, false
}

func (l Loadout) FindExoticArmor(tierLookup func(int64) int32) (string, ItemSnapshot, bool) {
	if l == nil {
		return "", ItemSnapshot{}, false
	}
	if bucketKey, item, ok := l.FindInlineExoticArmor(); ok {
		return bucketKey, item, true
	}
	if tierLookup == nil {
		return "", ItemSnapshot{}, false
	}
	for _, bucketKey := range inventory.ArmorBucketKeys() {
		item, ok := l[bucketKey]
		if !ok {
			continue
		}
		hash := item.EffectiveItemHash()
		if hash == 0 {
			continue
		}
		if item.InlineTierType() == 0 && tierLookup(hash) == ExoticTierType {
			return bucketKey, item, true
		}
	}
	return "", ItemSnapshot{}, false
}

func NormalizeBungieIconURL(raw string) string {
	path := cleanAssetPath(raw)
	if path == "" {
		return ""
	}
	if strings.HasPrefix(path, httpSchemePrefix) {
		return path
	}
	if strings.HasPrefix(path, "/") {
		return bungieAssetBaseURL + path
	}
	return bungieAssetBaseURL + "/" + path
}

func (info BaseItemInfo) IconPath() string {
	return cleanAssetPath(info.Icon)
}

func (props ItemProperties) DisplayIcon() string {
	base := props.BaseInfo
	if base.StyleBasicInfo != nil {
		if icon := base.StyleBasicInfo.IconPath(); icon != "" {
			return icon
		}
	}
	for _, socket := range props.Sockets {
		if socket.IsVisibleAndEnabled() && socket.IsOrnamentFor(base) {
			if icon := socket.IconPath(); icon != "" {
				return icon
			}
		}
	}
	return base.IconPath()
}

func (props ItemProperties) SuperSocket() *Socket {
	for _, socket := range props.Sockets {
		if socket.IsVisibleAndEnabled() && socket.IsSuper() {
			socket.Icon = socket.IconPath()
			return new(socket)
		}
	}
	return nil
}

func (socket Socket) IconPath() string {
	return cleanAssetPath(socket.Icon)
}

func cleanAssetPath(raw string) string {
	path := strings.TrimSpace(raw)
	if path == bungieAssetBaseURL {
		return ""
	}
	return path
}

func (socket Socket) IsVisibleAndEnabled() bool {
	return ptr.Deref(socket.IsEnabled) && ptr.Deref(socket.IsVisible)
}

// IsOrnamentFor also recognizes older ornaments stored under the base item's type.
func (socket Socket) IsOrnamentFor(base BaseItemInfo) bool {
	kind := socket.ItemTypeDisplayName
	return strings.Contains(strings.ToLower(kind), ornamentSocketType) ||
		(kind != "" && kind == base.ItemTypeDisplayName)
}

func (socket Socket) IsSuper() bool {
	return strings.Contains(strings.ToLower(socket.ItemTypeDisplayName), superSocketType)
}

func (socket Socket) IsWeaponTrait() bool {
	if !socket.IsVisibleAndEnabled() || socket.PlugHash == 0 {
		return false
	}
	name := strings.ToLower(strings.TrimSpace(socket.Name))
	if name == "" || strings.HasPrefix(name, emptySocketPrefix) {
		return false
	}
	kind := strings.ToLower(strings.TrimSpace(cmp.Or(socket.ItemTypeDisplayName, socket.ItemTypeTieredDisplayName)))
	if kind == "" || strings.Contains(kind, emptySocketKeyword) {
		return false
	}
	return strings.Contains(kind, traitSocketType)
}

func (socket Socket) IsEnhancement() bool {
	if !ptr.Deref(socket.IsEnabled) {
		return false
	}
	switch uint32(socket.PlugHash) {
	case emptyEnhancementSocketHash, emptyGearTierUpgradeSocketHash:
		return false
	case enhancement1PlugHash, enhancement2PlugHash, enhancement3PlugHash:
		return true
	}
	name := strings.TrimSpace(socket.Name)
	return enhancedType.MatchString(socket.ItemTypeDisplayName) ||
		enhancedType.MatchString(socket.ItemTypeTieredDisplayName) ||
		enhancementLevelName.MatchString(name) || tierUpgradeName.MatchString(name)
}

// CatalystState classifies a socket on an exotic weapon.
func (socket Socket) CatalystState() CatalystState {
	if !ptr.Deref(socket.IsEnabled) {
		return CatalystStateNone
	}
	name := strings.TrimSpace(socket.Name)
	if socket.PlugHash == emptyCatalystSocketHash || socket.PlugHash == emptyCraftedCatalystSocketHash ||
		emptyCatalystName.MatchString(name) {
		return CatalystStateEmpty
	}
	if catalystName.MatchString(socket.ItemTypeDisplayName) ||
		catalystName.MatchString(socket.ItemTypeTieredDisplayName) ||
		catalystName.MatchString(name) || exoticMasterworkName.MatchString(name) || exoticRefitName.MatchString(name) {
		return CatalystStateActive
	}
	return CatalystStateNone
}
