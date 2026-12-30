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

	ornamentSocketType  = "ornament"
	superSocketType     = "super"
	aspectSocketType    = "aspect"
	fragmentSocketType  = "fragment"
	traitSocketType     = "trait"
	intrinsicSocketType = "intrinsic"
	armorModSocketType  = "mod"
	emptySocketKeyword  = "empty"
	emptySocketPrefix   = "empty "
	emptyArmorModSocket = "Empty Mod Socket"
	exoticTierName      = "exotic"
	legendaryTierName   = "legendary"
	exoticTierType      = ExoticTierType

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

type ArmorModPlug struct {
	Hash int64
	Name string
	Icon string
}

type WeaponIntrinsicFrame struct {
	Hash int64
	Name string
	Icon string
}

func (f WeaponIntrinsicFrame) IsValid() bool {
	return f.Hash != 0 && strings.TrimSpace(f.Name) != ""
}

// WeaponTierHasFrame identifies weapons whose intrinsic slot represents a frame.
// Exotic weapons use the same slot for weapon-specific perks. Unknown tiers
// need manifest metadata before the slot can be classified.
func WeaponTierHasFrame(tierType int32) bool {
	return tierType > 0 && tierType < ExoticTierType
}

func (f WeaponIntrinsicFrame) ForWeaponTier(tierType int32) WeaponIntrinsicFrame {
	if WeaponTierHasFrame(tierType) && f.IsValid() {
		return f
	}
	return WeaponIntrinsicFrame{}
}

// ResolveWeaponIntrinsic prefers the equipped intrinsic, including legacy sockets
// identified by the manifest, before falling back to the weapon's default plug.
func (i ItemSnapshot) ResolveWeaponIntrinsic(defs map[int64]ItemManifest) WeaponIntrinsicFrame {
	if intrinsic, ok := i.WeaponIntrinsicFrame(); ok {
		return intrinsic
	}
	if intrinsic, ok := i.ResolveWeaponIntrinsicFrameFromManifest(defs); ok {
		return intrinsic
	}
	intrinsic, _ := defs[i.EffectiveItemHash()].ResolveIntrinsicFrame(defs)
	return intrinsic
}

func normalizePlugHash(raw int) int64 {
	hash := int64(raw)
	if hash < 0 {
		return int64(uint32(raw))
	}
	return hash
}

func IsIntrinsicItemType(itemTypeDisplayName, itemTypeAndTierDisplayName string) bool {
	return matchesSocketItemType(itemTypeDisplayName, itemTypeAndTierDisplayName, intrinsicSocketType)
}

func IsWeaponTraitItemType(itemTypeDisplayName, itemTypeAndTierDisplayName string) bool {
	return matchesSocketItemType(itemTypeDisplayName, itemTypeAndTierDisplayName, traitSocketType)
}

func IsSuperItemType(itemTypeDisplayName, itemTypeAndTierDisplayName string) bool {
	return matchesSocketItemType(itemTypeDisplayName, itemTypeAndTierDisplayName, superSocketType)
}

func IsAspectItemType(itemTypeDisplayName, itemTypeAndTierDisplayName string) bool {
	return matchesSocketItemType(itemTypeDisplayName, itemTypeAndTierDisplayName, aspectSocketType)
}

func IsFragmentItemType(itemTypeDisplayName, itemTypeAndTierDisplayName string) bool {
	return matchesSocketItemType(itemTypeDisplayName, itemTypeAndTierDisplayName, fragmentSocketType)
}

func IsArmorModItemType(itemTypeDisplayName, itemTypeAndTierDisplayName string) bool {
	return matchesSocketItemType(itemTypeDisplayName, itemTypeAndTierDisplayName, armorModSocketType)
}

func matchesSocketItemType(itemTypeDisplayName, itemTypeAndTierDisplayName, keyword string) bool {
	kind := strings.ToLower(strings.TrimSpace(cmp.Or(itemTypeDisplayName, itemTypeAndTierDisplayName)))
	if kind == "" || strings.Contains(kind, emptySocketKeyword) {
		return false
	}
	return strings.Contains(kind, keyword)
}

type SubclassPlug struct {
	Hash int64
	Name string
	Icon string
}

type SubclassChoices struct {
	Available          bool
	SuperAvailable     bool
	AspectsAvailable   bool
	FragmentsAvailable bool
	Super              []SubclassPlug
	Aspects            []SubclassPlug
	Fragments          []SubclassPlug
}

// ResolveWeaponTraitPerks extracts active gameplay trait perks for a weapon from visible,
// enabled sockets, falling back to manifest plug definitions for legacy untyped sockets.
// The boolean reports whether socket metadata was sufficient to classify all active traits.
func (i ItemSnapshot) ResolveWeaponTraitPerks(defs map[int64]ItemManifest) ([]WeaponTraitPerk, bool) {
	if len(i.Details.Sockets) == 0 {
		return nil, false
	}
	var (
		out                   []WeaponTraitPerk
		seen                  *set.Set[int64]
		hasVisibleEnabledPlug bool
	)
	for _, socket := range i.Details.Sockets {
		if !socket.IsVisibleAndEnabled() || socket.PlugHash == 0 {
			continue
		}
		hasVisibleEnabledPlug = true
		hash := normalizePlugHash(socket.PlugHash)
		var (
			name string
			icon string
		)
		if socket.hasTypeMetadata() {
			if !socket.IsWeaponTrait() {
				continue
			}
			name = strings.TrimSpace(socket.Name)
			icon = NormalizeBungieIconURL(socket.Icon)
		} else {
			def, ok := defs[hash]
			if !ok {
				return nil, false
			}
			if !def.IsWeaponTraitPlug() {
				continue
			}
			name = cmp.Or(strings.TrimSpace(socket.Name), strings.TrimSpace(def.Name))
			if name == "" || strings.HasPrefix(strings.ToLower(name), emptySocketPrefix) {
				continue
			}
			icon = NormalizeBungieIconURL(cmp.Or(socket.IconPath(), def.IconURL))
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
			Name: name,
			Icon: icon,
		})
	}
	if !hasVisibleEnabledPlug {
		return nil, false
	}
	return out, true
}

// SubclassChoices extracts equipped Super, Aspect, and Fragment plugs from visible,
// enabled subclass sockets, falling back to manifest plug definitions for legacy untyped sockets.
func (i ItemSnapshot) SubclassChoices(defs map[int64]ItemManifest) SubclassChoices {
	if len(i.Details.Sockets) == 0 {
		return SubclassChoices{}
	}
	var (
		super         []SubclassPlug
		aspects       []SubclassPlug
		fragments     []SubclassPlug
		seenSuper     *set.Set[int64]
		seenAspects   *set.Set[int64]
		seenFragments *set.Set[int64]
	)
	appendUnique := func(dst []SubclassPlug, seen **set.Set[int64], plug SubclassPlug) []SubclassPlug {
		if *seen == nil {
			*seen = set.New[int64]()
		}
		if (*seen).Contains(plug.Hash) {
			return dst
		}
		(*seen).Add(plug.Hash)
		return append(dst, plug)
	}
	for _, socket := range i.Details.Sockets {
		if !socket.IsVisibleAndEnabled() || socket.PlugHash == 0 {
			continue
		}
		hash := normalizePlugHash(socket.PlugHash)
		var (
			kind string
			name string
			icon string
		)
		if socket.hasTypeMetadata() {
			switch {
			case socket.IsSuper():
				kind = superSocketType
			case socket.IsAspect():
				kind = aspectSocketType
			case socket.IsFragment():
				kind = fragmentSocketType
			default:
				continue
			}
			name = strings.TrimSpace(socket.Name)
			icon = NormalizeBungieIconURL(socket.Icon)
		} else {
			def, ok := defs[hash]
			if !ok {
				return SubclassChoices{}
			}
			switch {
			case def.IsSuperPlug():
				kind = superSocketType
			case def.IsAspectPlug():
				kind = aspectSocketType
			case def.IsFragmentPlug():
				kind = fragmentSocketType
			default:
				continue
			}
			name = cmp.Or(strings.TrimSpace(socket.Name), strings.TrimSpace(def.Name))
			icon = NormalizeBungieIconURL(cmp.Or(socket.IconPath(), def.IconURL))
		}
		lowerName := strings.ToLower(name)
		if name == "" || strings.HasPrefix(lowerName, emptySocketPrefix) {
			continue
		}
		plug := SubclassPlug{Hash: hash, Name: name, Icon: icon}
		switch kind {
		case superSocketType:
			super = appendUnique(super, &seenSuper, plug)
		case aspectSocketType:
			aspects = appendUnique(aspects, &seenAspects, plug)
		case fragmentSocketType:
			fragments = appendUnique(fragments, &seenFragments, plug)
		}
	}
	if len(super) == 0 && len(aspects) == 0 && len(fragments) == 0 {
		return SubclassChoices{}
	}
	sortPlug := func(a, b SubclassPlug) int {
		return cmp.Compare(a.Hash, b.Hash)
	}
	slices.SortFunc(super, sortPlug)
	slices.SortFunc(aspects, sortPlug)
	slices.SortFunc(fragments, sortPlug)
	superAvail := len(super) > 0
	return SubclassChoices{
		Available:          superAvail,
		SuperAvailable:     superAvail,
		AspectsAvailable:   true,
		FragmentsAvailable: true,
		Super:              super,
		Aspects:            aspects,
		Fragments:          fragments,
	}
}

// ResolveArmorMods extracts active armor mod plugs from visible, enabled sockets,
// preserving duplicate mods (for example stacked ammo or targeting mods) and falling back
// to manifest plug definitions for legacy untyped sockets.
// The boolean reports whether mod socket data was captured and all visible, enabled plugs could be classified.
func (i ItemSnapshot) ResolveArmorMods(defs map[int64]ItemManifest) ([]ArmorModPlug, bool) {
	var (
		out               []ArmorModPlug
		hasEmptyModSocket bool
	)
	for _, socket := range i.Details.Sockets {
		if !socket.IsVisibleAndEnabled() || socket.PlugHash == 0 {
			continue
		}
		hash := normalizePlugHash(socket.PlugHash)
		var (
			name string
			icon string
		)
		if socket.hasTypeMetadata() {
			name = strings.TrimSpace(socket.Name)
			if strings.EqualFold(name, emptyArmorModSocket) {
				hasEmptyModSocket = true
			}
			if !socket.IsArmorMod() {
				continue
			}
			icon = NormalizeBungieIconURL(socket.Icon)
		} else {
			def, ok := defs[hash]
			if !ok {
				return nil, false
			}
			defName := strings.TrimSpace(def.Name)
			if strings.EqualFold(defName, emptyArmorModSocket) {
				hasEmptyModSocket = true
			}
			if !def.IsArmorModPlug() {
				continue
			}
			name = cmp.Or(strings.TrimSpace(socket.Name), defName)
			if name == "" || strings.HasPrefix(strings.ToLower(name), emptySocketPrefix) {
				continue
			}
			icon = NormalizeBungieIconURL(cmp.Or(socket.IconPath(), def.IconURL))
		}
		if out == nil {
			out = make([]ArmorModPlug, 0, 5)
		}
		out = append(out, ArmorModPlug{
			Hash: hash,
			Name: name,
			Icon: icon,
		})
	}
	return out, len(out) > 0 || hasEmptyModSocket
}

// WeaponTraitPerks extracts active gameplay trait perks for an equipped weapon
// from visible, enabled trait sockets (major trait columns and origin traits).
// Returns nil when socket metadata is absent or contains no active trait plugs,
// avoiding unverified sandbox perks whose active status and plug hashes differ.
func (i ItemSnapshot) WeaponTraitPerks() []WeaponTraitPerk {
	if len(i.Details.Sockets) == 0 {
		return nil
	}
	var (
		out  []WeaponTraitPerk
		seen *set.Set[int64]
	)
	for _, socket := range i.Details.Sockets {
		if !socket.IsWeaponTrait() {
			continue
		}
		hash := normalizePlugHash(socket.PlugHash)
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

// WeaponIntrinsicFrame extracts the active intrinsic plug from visible, enabled
// sockets. An Exotic weapon's intrinsic can be a weapon-specific perk.
func (i ItemSnapshot) WeaponIntrinsicFrame() (WeaponIntrinsicFrame, bool) {
	if len(i.Details.Sockets) == 0 {
		return WeaponIntrinsicFrame{}, false
	}
	for _, socket := range i.Details.Sockets {
		if !socket.IsWeaponIntrinsic() {
			continue
		}
		return WeaponIntrinsicFrame{
			Hash: normalizePlugHash(socket.PlugHash),
			Name: strings.TrimSpace(socket.Name),
			Icon: NormalizeBungieIconURL(socket.Icon),
		}, true
	}
	return WeaponIntrinsicFrame{}, false
}

// UntypedVisibleSocketPlugHashes returns deduplicated plug hashes from visible, enabled sockets
// whose display type metadata was omitted on legacy snapshots.
func (i ItemSnapshot) UntypedVisibleSocketPlugHashes() []int64 {
	if len(i.Details.Sockets) == 0 {
		return nil
	}
	var (
		out  []int64
		seen *set.Set[int64]
	)
	for _, socket := range i.Details.Sockets {
		if !socket.IsVisibleAndEnabled() || socket.PlugHash == 0 {
			continue
		}
		if strings.TrimSpace(socket.ItemTypeDisplayName) != "" || strings.TrimSpace(socket.ItemTypeTieredDisplayName) != "" {
			continue
		}
		hash := normalizePlugHash(socket.PlugHash)
		if seen == nil {
			seen = set.New[int64]()
		}
		if seen.Contains(hash) {
			continue
		}
		seen.Add(hash)
		out = append(out, hash)
	}
	return out
}

// ResolveWeaponIntrinsicFrameFromManifest inspects untyped visible sockets on legacy snapshots
// against manifest plug definitions to identify the weapon's intrinsic frame.
func (i ItemSnapshot) ResolveWeaponIntrinsicFrameFromManifest(defs map[int64]ItemManifest) (WeaponIntrinsicFrame, bool) {
	if len(i.Details.Sockets) == 0 || len(defs) == 0 {
		return WeaponIntrinsicFrame{}, false
	}
	for _, socket := range i.Details.Sockets {
		if !socket.IsVisibleAndEnabled() || socket.PlugHash == 0 {
			continue
		}
		if strings.TrimSpace(socket.ItemTypeDisplayName) != "" || strings.TrimSpace(socket.ItemTypeTieredDisplayName) != "" {
			continue
		}
		hash := normalizePlugHash(socket.PlugHash)
		def, ok := defs[hash]
		if !ok || !def.IsIntrinsicPlug() {
			continue
		}
		name := cmp.Or(strings.TrimSpace(socket.Name), strings.TrimSpace(def.Name))
		if name == "" || strings.HasPrefix(strings.ToLower(name), emptySocketPrefix) {
			continue
		}
		return WeaponIntrinsicFrame{
			Hash: hash,
			Name: name,
			Icon: NormalizeBungieIconURL(cmp.Or(socket.IconPath(), def.IconURL)),
		}, true
	}
	return WeaponIntrinsicFrame{}, false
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

func (socket Socket) hasTypeMetadata() bool {
	return strings.TrimSpace(socket.ItemTypeDisplayName) != "" || strings.TrimSpace(socket.ItemTypeTieredDisplayName) != ""
}

func (socket Socket) IsSuper() bool {
	return IsSuperItemType(socket.ItemTypeDisplayName, socket.ItemTypeTieredDisplayName)
}

func (socket Socket) IsAspect() bool {
	return IsAspectItemType(socket.ItemTypeDisplayName, socket.ItemTypeTieredDisplayName)
}

func (socket Socket) IsFragment() bool {
	return IsFragmentItemType(socket.ItemTypeDisplayName, socket.ItemTypeTieredDisplayName)
}

func (socket Socket) IsWeaponTrait() bool {
	if !socket.IsVisibleAndEnabled() || socket.PlugHash == 0 {
		return false
	}
	name := strings.ToLower(strings.TrimSpace(socket.Name))
	if name == "" || strings.HasPrefix(name, emptySocketPrefix) {
		return false
	}
	return IsWeaponTraitItemType(socket.ItemTypeDisplayName, socket.ItemTypeTieredDisplayName)
}

func (socket Socket) IsWeaponIntrinsic() bool {
	if !socket.IsVisibleAndEnabled() || socket.PlugHash == 0 {
		return false
	}
	name := strings.ToLower(strings.TrimSpace(socket.Name))
	if name == "" || strings.HasPrefix(name, emptySocketPrefix) {
		return false
	}
	return IsIntrinsicItemType(socket.ItemTypeDisplayName, socket.ItemTypeTieredDisplayName)
}

func (socket Socket) IsArmorMod() bool {
	if !socket.IsVisibleAndEnabled() || socket.PlugHash == 0 {
		return false
	}
	name := strings.ToLower(strings.TrimSpace(socket.Name))
	if name == "" || strings.HasPrefix(name, emptySocketPrefix) {
		return false
	}
	return IsArmorModItemType(socket.ItemTypeDisplayName, socket.ItemTypeTieredDisplayName)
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
