package session

import (
	"cmp"
	"maps"
	"oneTrick/core/domain"
	"oneTrick/core/inventory"
	"oneTrick/ptr"
	"regexp"
	"slices"
	"strings"
)

const (
	bungieAssetBaseURL = "https://www.bungie.net"
	powerStatName      = "Power"
	ornamentType       = "ornament"
	superSocketType    = "super"
	exoticTierName     = "exotic"
	exoticTierType     = 6

	emptyEnhancementSocketHash     = 253922071
	emptyGearTierUpgradeSocketHash = 780815822
	emptyCatalystSocketHash        = 1498917124
	emptyCraftedCatalystSocketHash = 1649663920
	enhancement1PlugHash           = 2728416798
	enhancement2PlugHash           = 2728416797
	enhancement3PlugHash           = 2728416796
)

var (
	weaponBuckets                = [...]string{inventory.KineticKey, inventory.EnergyKey, inventory.PowerKey}
	displayableWeaponSocketTypes = [...]string{
		"intrinsic", "barrel", "magazine", "origin", "trait", "shader", "mod", "memento",
	}
	enhancedType         = regexp.MustCompile(`(?i)\benhanced\b`)
	enhancementLevelName = regexp.MustCompile(`(?i)^enhancement\s+[1-3]\b`)
	tierUpgradeName      = regexp.MustCompile(`(?i)^tier\s+[2-5]\s+upgrade\b`)
	emptyCatalystName    = regexp.MustCompile(`(?i)^empty\s+catalyst\b`)
	catalystName         = regexp.MustCompile(`(?i)\bcatalyst\b`)
	exoticRefitName      = regexp.MustCompile(`(?i)\brefit$`)
	exoticMasterworkName = regexp.MustCompile(`(?i)^(?:upgrade\s+|upgraded\s+|exotic\s+)?masterwork(?:ed)?$`)
)

func projectOwnerLoadout(snap domain.CharacterSnapshot) SessionLoadout {
	out := SessionLoadout{
		ID:          snap.ID,
		Name:        snap.Name,
		CharacterID: snap.CharacterID,
		Weapons:     make([]SessionLoadoutWeapon, 0, len(weaponBuckets)),
		Stats:       make([]SessionClassStat, 0, len(snap.Stats)),
	}
	if item, ok := snap.Loadout[inventory.SubClassKey]; ok {
		if preview := projectSubclassPreview(item); preview != nil {
			out.Subclass = &SessionSubclass{
				ItemHash: effectiveItemHash(item),
				Name:     preview.Name,
				Icon:     preview.Icon,
				Super:    findSuperSocket(item.Details.Sockets),
			}
		}
	}
	for _, bucket := range weaponBuckets {
		if item, ok := snap.Loadout[bucket]; ok {
			out.Weapons = append(out.Weapons, projectOwnerWeapon(item))
		}
	}
	for stat := range maps.Values(snap.Stats) {
		if stat.Name != "" && stat.Name != powerStatName {
			out.Stats = append(out.Stats, SessionClassStat{Name: stat.Name, Value: int(stat.Value)})
		}
	}
	slices.SortFunc(out.Stats, func(a, b SessionClassStat) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.Value, b.Value))
	})
	return out
}

func projectCompanionLoadout(snap domain.CharacterSnapshot) SessionCompanionLoadout {
	out := SessionCompanionLoadout{
		Weapons: make([]SessionWeaponPreview, 0, len(weaponBuckets)),
	}
	if item, ok := snap.Loadout[inventory.SubClassKey]; ok {
		out.Subclass = projectSubclassPreview(item)
	}
	for _, bucket := range weaponBuckets {
		if item, ok := snap.Loadout[bucket]; ok {
			out.Weapons = append(out.Weapons, SessionWeaponPreview{
				ItemHash:          effectiveItemHash(item),
				Name:              itemName(item, "Unknown Weapon"),
				Icon:              resolveItemIcon(item.Details),
				IsEnhanced:        isEnhancedWeapon(item),
				HasActiveCatalyst: resolveCatalystState(item) == CatalystStateActive,
			})
		}
	}
	return out
}

func projectSubclassPreview(item domain.ItemSnapshot) *SessionSubclassPreview {
	name := itemName(item, "")
	icon := cleanAssetPath(item.Details.BaseInfo.Icon)
	if name == "" && icon == "" && effectiveItemHash(item) == 0 {
		return nil
	}
	return &SessionSubclassPreview{Name: cmp.Or(name, "Subclass"), Icon: icon}
}

func projectOwnerWeapon(item domain.ItemSnapshot) SessionLoadoutWeapon {
	base := item.Details.BaseInfo
	return SessionLoadoutWeapon{
		BucketHash:          effectiveBucketHash(item),
		ItemHash:            effectiveItemHash(item),
		InstanceID:          item.EffectiveInstanceID(),
		Name:                itemName(item, "Unknown Weapon"),
		Icon:                resolveItemIcon(item.Details),
		ItemTypeDisplayName: base.ItemTypeDisplayName,
		TierType:            base.TierType,
		TierTypeName:        base.TierTypeName,
		IsEnhanced:          isEnhancedWeapon(item),
		CatalystState:       resolveCatalystState(item),
		Sockets:             displayableWeaponSockets(item.Details.Sockets, isExoticItem(base)),
	}
}

func itemName(item domain.ItemSnapshot, fallback string) string {
	return cmp.Or(strings.TrimSpace(item.Details.BaseInfo.Name), strings.TrimSpace(item.Name), fallback)
}

func effectiveItemHash(item domain.ItemSnapshot) int64 {
	return cmp.Or(item.ItemHash, item.Details.BaseInfo.ItemHash)
}

func effectiveBucketHash(item domain.ItemSnapshot) int64 {
	return cmp.Or(item.Details.BaseInfo.BucketHash, ptr.Deref(item.BucketHash))
}

func cleanAssetPath(raw string) string {
	path := strings.TrimSpace(raw)
	if path == bungieAssetBaseURL {
		return ""
	}
	return path
}

func resolveItemIcon(props domain.ItemProperties) string {
	base := props.BaseInfo
	if base.StyleBasicInfo != nil {
		if icon := cleanAssetPath(base.StyleBasicInfo.Icon); icon != "" {
			return icon
		}
	}
	for _, socket := range props.Sockets {
		if !isVisibleSocket(socket) {
			continue
		}
		kind := socket.ItemTypeDisplayName
		if strings.Contains(strings.ToLower(kind), ornamentType) || (kind != "" && kind == base.ItemTypeDisplayName) {
			if icon := cleanAssetPath(socket.Icon); icon != "" {
				return icon
			}
		}
	}
	return cleanAssetPath(base.Icon)
}

func isExoticItem(base domain.BaseItemInfo) bool {
	return base.TierType == exoticTierType || strings.EqualFold(base.TierTypeName, exoticTierName)
}

func isNonWeaponItem(item domain.ItemSnapshot) bool {
	bucket := effectiveBucketHash(item)
	return bucket == inventory.SubClass || inventory.IsArmorBucket(bucket)
}

func isEnhancedWeapon(item domain.ItemSnapshot) bool {
	if isNonWeaponItem(item) {
		return false
	}
	return slices.ContainsFunc(item.Details.Sockets, isEnhancedSocket)
}

func isEnhancedSocket(socket domain.Socket) bool {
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

func resolveCatalystState(item domain.ItemSnapshot) CatalystState {
	if isNonWeaponItem(item) || !isExoticItem(item.Details.BaseInfo) {
		return CatalystStateNone
	}
	state := CatalystStateNone
	for _, socket := range item.Details.Sockets {
		if !ptr.Deref(socket.IsEnabled) {
			continue
		}
		switch {
		case isEmptyCatalystSocket(socket):
			state = CatalystStateEmpty
		case isActiveCatalystSocket(socket):
			return CatalystStateActive
		}
	}
	return state
}

func isEmptyCatalystSocket(socket domain.Socket) bool {
	return socket.PlugHash == emptyCatalystSocketHash ||
		socket.PlugHash == emptyCraftedCatalystSocketHash ||
		emptyCatalystName.MatchString(strings.TrimSpace(socket.Name))
}

func isActiveCatalystSocket(socket domain.Socket) bool {
	name := strings.TrimSpace(socket.Name)
	return catalystName.MatchString(socket.ItemTypeDisplayName) ||
		catalystName.MatchString(socket.ItemTypeTieredDisplayName) ||
		catalystName.MatchString(name) || exoticMasterworkName.MatchString(name) || exoticRefitName.MatchString(name)
}

func isVisibleSocket(socket domain.Socket) bool {
	return ptr.Deref(socket.IsEnabled) && ptr.Deref(socket.IsVisible)
}

func findSuperSocket(sockets []domain.Socket) *domain.Socket {
	for _, socket := range sockets {
		if isVisibleSocket(socket) && strings.Contains(strings.ToLower(socket.ItemTypeDisplayName), superSocketType) {
			socket.Icon = cleanAssetPath(socket.Icon)
			return new(socket)
		}
	}
	return nil
}

func displayableWeaponSockets(sockets []domain.Socket, exotic bool) []domain.Socket {
	out := make([]domain.Socket, 0, len(sockets))
	for _, socket := range sockets {
		if !isVisibleSocket(socket) {
			continue
		}
		kind := strings.ToLower(socket.ItemTypeDisplayName)
		displayable := slices.ContainsFunc(displayableWeaponSocketTypes[:], func(typeName string) bool {
			return strings.Contains(kind, typeName)
		})
		if displayable || (exotic && !isEmptyCatalystSocket(socket) && isActiveCatalystSocket(socket)) {
			socket.Icon = cleanAssetPath(socket.Icon)
			out = append(out, socket)
		}
	}
	return out
}
