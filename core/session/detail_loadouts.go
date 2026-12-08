package session

import (
	"cmp"
	"maps"
	"oneTrick/core/domain"
	"oneTrick/core/inventory"
	"slices"
	"strings"
)

const (
	powerStatName        = "Power"
	fallbackSubclassName = "Subclass"
	fallbackWeaponName   = "Unknown Weapon"
	intrinsicSocketType  = "intrinsic"
	barrelSocketType     = "barrel"
	magazineSocketType   = "magazine"
	originSocketType     = "origin"
	traitSocketType      = "trait"
	shaderSocketType     = "shader"
	modSocketType        = "mod"
	mementoSocketType    = "memento"
)

var (
	weaponBuckets                = [...]string{inventory.KineticKey, inventory.EnergyKey, inventory.PowerKey}
	displayableWeaponSocketTypes = [...]string{
		intrinsicSocketType, barrelSocketType, magazineSocketType, originSocketType,
		traitSocketType, shaderSocketType, modSocketType, mementoSocketType,
	}
)

func projectOwnerLoadout(snap domain.CharacterSnapshot) SessionLoadout {
	out := SessionLoadout{
		ID:          snap.ID,
		Name:        snap.Name,
		CharacterID: snap.CharacterID,
		Weapons:     make([]SessionLoadoutWeapon, 0, len(weaponBuckets)),
		Stats:       make([]SessionClassStat, 0, len(snap.Stats)),
	}
	subclassItem := snap.Loadout[inventory.SubClassKey]
	if subclass, ok := projectSubclass(subclassItem); ok {
		subclass.Super = subclassItem.Details.SuperSocket()
		out.Subclass = new(subclass)
	}
	for _, bucket := range weaponBuckets {
		if item, ok := snap.Loadout[bucket]; ok {
			weapon := projectWeapon(item)
			weapon.Sockets = displayableWeaponSockets(item.Details.Sockets, item.Details.BaseInfo.IsExotic())
			out.Weapons = append(out.Weapons, weapon)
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
	if subclass, ok := projectSubclass(snap.Loadout[inventory.SubClassKey]); ok {
		out.Subclass = new(subclass.preview())
	}
	for _, bucket := range weaponBuckets {
		if item, ok := snap.Loadout[bucket]; ok {
			out.Weapons = append(out.Weapons, projectWeapon(item).preview())
		}
	}
	return out
}

func projectSubclass(item domain.ItemSnapshot) (SessionSubclass, bool) {
	hash := item.EffectiveItemHash()
	name := item.DisplayName()
	icon := item.Details.BaseInfo.IconPath()
	if name == "" && icon == "" && hash == 0 {
		return SessionSubclass{}, false
	}
	return SessionSubclass{ItemHash: hash, Name: cmp.Or(name, fallbackSubclassName), Icon: icon}, true
}

func projectWeapon(item domain.ItemSnapshot) SessionLoadoutWeapon {
	base := item.Details.BaseInfo
	return SessionLoadoutWeapon{
		BucketHash:          item.EffectiveBucketHash(),
		ItemHash:            item.EffectiveItemHash(),
		InstanceID:          item.EffectiveInstanceID(),
		Name:                cmp.Or(item.DisplayName(), fallbackWeaponName),
		Icon:                item.Details.DisplayIcon(),
		ItemTypeDisplayName: base.ItemTypeDisplayName,
		TierType:            base.TierType,
		TierTypeName:        base.TierTypeName,
		IsEnhanced:          item.IsEnhancedWeapon(),
		CatalystState:       item.CatalystState(),
	}
}

func displayableWeaponSockets(sockets []domain.Socket, exotic bool) []domain.Socket {
	out := make([]domain.Socket, 0, len(sockets))
	for _, socket := range sockets {
		if !socket.IsVisibleAndEnabled() {
			continue
		}
		kind := strings.ToLower(socket.ItemTypeDisplayName)
		displayable := slices.ContainsFunc(displayableWeaponSocketTypes[:], func(typeName string) bool {
			return strings.Contains(kind, typeName)
		})
		if displayable || (exotic && socket.CatalystState() == domain.CatalystStateActive) {
			socket.Icon = socket.IconPath()
			out = append(out, socket)
		}
	}
	return out
}
