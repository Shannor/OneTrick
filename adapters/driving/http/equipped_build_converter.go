package httpadapter

import (
	"context"
	"errors"
	"oneTrick/api"
	"oneTrick/core/domain"
	"oneTrick/core/inventory"
	"oneTrick/core/snapshot"
	"oneTrick/ptr"
)

func ToAPIEquippedBuild(build snapshot.EquippedBuild) api.EquippedBuild {
	out := api.EquippedBuild{
		CheckedAt:         build.CheckedAt,
		MatchedSnapshotID: ptr.NonEmpty(build.MatchedSnapshotID),
		Weapons:           make([]api.EquippedBuildItem, 0, 3),
		ExoticArmor:       []api.EquippedBuildItem{},
	}
	if subclass, ok := build.Loadout[inventory.SubClassKey]; ok {
		out.Subclass = new(toAPIEquippedBuildItem(subclass))
	}
	for _, slot := range [...]string{inventory.KineticKey, inventory.EnergyKey, inventory.PowerKey} {
		if weapon, ok := build.Loadout[slot]; ok {
			out.Weapons = append(out.Weapons, toAPIEquippedBuildItem(weapon))
		}
	}
	for _, slot := range inventory.ArmorBucketKeys() {
		if armor, ok := build.Loadout[slot]; ok && armor.Details.BaseInfo.IsExotic() {
			out.ExoticArmor = append(out.ExoticArmor, toAPIEquippedBuildItem(armor))
		}
	}
	return out
}

func toAPIEquippedBuildItem(item domain.ItemSnapshot) api.EquippedBuildItem {
	return api.EquippedBuildItem{
		ItemHash:   item.EffectiveItemHash(),
		BucketHash: item.EffectiveBucketHash(),
		Name:       item.DisplayName(),
		IconURL:    ptr.NonEmpty(item.Details.DisplayIcon()),
		ItemType:   ptr.NonEmpty(item.Details.BaseInfo.ItemTypeDisplayName),
		IsExotic:   item.Details.BaseInfo.IsExotic(),
	}
}

func ToAPIEquippedBuildError(ctx context.Context, err error) api.GetEquippedBuildResponseObject {
	switch {
	case errors.Is(err, snapshot.ErrInvalidCharacterID):
		return api.GetEquippedBuild400JSONResponse{Message: "Invalid character ID", Status: api.ErrUnknownError}
	case errors.Is(err, domain.ErrInvalidCredentials):
		return api.GetEquippedBuild401JSONResponse{Message: "Authentication required", Status: api.ErrUnknownError}
	case errors.Is(err, snapshot.ErrUnauthorized):
		return api.GetEquippedBuild403JSONResponse{Message: "Only the profile owner can view the equipped build", Status: api.ErrUnknownError}
	case errors.Is(err, domain.ErrPrivateProfile):
		return api.GetEquippedBuild403JSONResponse{Message: "Bungie profile is private", Status: api.ErrUnknownError}
	case errors.Is(err, snapshot.ErrEquippedBuildNotFound), errors.Is(err, domain.ErrUserNotFound):
		return api.GetEquippedBuild404JSONResponse{Message: "Equipped build unavailable", Status: api.ErrUnknownError}
	case errors.Is(err, domain.ErrDestinyUnavailable), errors.Is(err, domain.ErrBungieThrottled):
		return api.GetEquippedBuild503JSONResponse{Message: "Bungie is temporarily unavailable", Status: api.ErrDestinyServerDown}
	default:
		return api.GetEquippedBuild500JSONResponse(ToAPIInternalError(ctx, err))
	}
}
