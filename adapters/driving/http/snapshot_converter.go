package httpadapter

import (
	"context"
	"errors"
	"net/http"
	"oneTrick/api"
	"oneTrick/core/domain"
	"oneTrick/core/snapshot"
	"oneTrick/ptr"
	"oneTrick/set"
	"strings"
)

func ToAPICharacterSnapshots(snaps []domain.CharacterSnapshot) []api.CharacterSnapshot {
	out := make([]api.CharacterSnapshot, len(snaps))
	for i := range snaps {
		out[i] = ToAPICharacterSnapshot(snaps[i])
	}
	return out
}

func ToAPICharacterSnapshot(snap domain.CharacterSnapshot) api.CharacterSnapshot {
	out := api.CharacterSnapshot{
		ID:           snap.ID,
		Name:         snap.Name,
		Description:  ptr.NonEmpty(snap.Description),
		UserID:       snap.UserID,
		Hash:         snap.Hash,
		CharacterID:  snap.CharacterID,
		CreatedAt:    snap.CreatedAt,
		UpdatedAt:    snap.UpdatedAt,
		MergedIntoID: ptr.NonEmpty(snap.MergedIntoID),
		MergedAt:     snap.MergedAt,
		IsFocused:    snap.IsActiveFocus(),
		FocusedAt:    snap.ActiveFocusedAt(),
	}
	if len(snap.MergedFromIDs) > 0 {
		ids := append([]string(nil), snap.MergedFromIDs...)
		out.MergedFromIDs = &ids
	}
	if snap.Stats != nil {
		stats := make(map[string]api.ClassStat, len(snap.Stats))
		for k, st := range snap.Stats {
			stats[k] = api.ClassStat{
				Name:            st.Name,
				Description:     st.Description,
				Icon:            st.Icon,
				HasIcon:         st.HasIcon,
				StatCategory:    st.StatCategory,
				AggregationType: st.AggregationType,
				Value:           st.Value,
			}
		}
		out.Stats = &stats
	}

	loadout := make(api.Loadout, len(snap.Loadout))
	for k, item := range snap.Loadout {
		loadout[k] = api.ItemSnapshot{
			InstanceID:     item.InstanceID,
			Name:           item.Name,
			ItemHash:       item.ItemHash,
			BucketHash:     item.BucketHash,
			ItemProperties: ToAPIItemProperties(item.Details),
		}
	}
	out.Loadout = loadout

	if len(snap.ArmorSetBonuses) > 0 {
		bonuses := make([]api.ArmorSetBonus, 0, len(snap.ArmorSetBonuses))
		for _, b := range snap.ArmorSetBonuses {
			bonuses = append(bonuses, api.ArmorSetBonus{
				SetHash:     b.SetHash,
				SetName:     b.SetName,
				ActiveCount: b.ActiveCount,
				ActivePerks: toAPIArmorSetBonusPerks(b.ActivePerks),
			})
		}
		out.ArmorSetBonuses = &bonuses
	}

	return out
}

func toAPIArmorSetBonusPerks(activePerks []domain.ArmorSetBonusPerk) []api.ArmorSetBonusPerk {
	perks := make([]api.ArmorSetBonusPerk, 0, len(activePerks))
	for _, p := range activePerks {
		perks = append(perks, api.ArmorSetBonusPerk{
			RequiredSetCount: p.RequiredSetCount,
			Hash:             p.Hash,
			Name:             p.Name,
			Description:      ptr.NonEmpty(p.Description),
			IconPath:         ptr.NonEmpty(p.IconPath),
		})
	}
	return perks
}

func ToAPIItemProperties(p domain.ItemProperties) api.ItemProperties {
	perks := make([]api.Perk, 0, len(p.Perks))
	for _, pk := range p.Perks {
		perks = append(perks, api.Perk{
			Name:        pk.Name,
			Description: ptr.NonEmpty(pk.Description),
			Hash:        pk.Hash,
			IconPath:    ptr.NonEmpty(pk.IconPath),
		})
	}
	stats := make(api.Stats, len(p.Stats))
	for k, st := range p.Stats {
		stats[k] = api.GunStat{
			Hash:        st.Hash,
			Value:       st.Value,
			Name:        st.Name,
			Description: st.Description,
		}
	}
	out := api.ItemProperties{
		CharacterId: ptr.NonEmpty(p.CharacterID),
		BaseInfo:    ToAPIBaseItemInfo(p.BaseInfo),
		Perks:       perks,
		Stats:       stats,
	}
	if p.HasSockets {
		sockets := make([]api.Socket, 0, len(p.Sockets))
		for _, sk := range p.Sockets {
			sockets = append(sockets, toAPISocket(sk))
		}
		out.Sockets = &sockets
	}
	return out
}

func toAPISocket(sk domain.Socket) api.Socket {
	return api.Socket{
		PlugHash:                  sk.PlugHash,
		IsEnabled:                 sk.IsEnabled,
		IsVisible:                 sk.IsVisible,
		Name:                      sk.Name,
		Description:               sk.Description,
		Icon:                      ptr.NonEmpty(sk.Icon),
		ItemTypeDisplayName:       ptr.NonEmpty(sk.ItemTypeDisplayName),
		ItemTypeTieredDisplayName: ptr.NonEmpty(sk.ItemTypeTieredDisplayName),
	}
}

func ToAPIBaseItemInfo(b domain.BaseItemInfo) api.BaseItemInfo {
	out := api.BaseItemInfo{
		Name:                       b.Name,
		Icon:                       ptr.NonEmpty(b.Icon),
		ItemHash:                   b.ItemHash,
		InstanceId:                 b.InstanceID,
		BucketHash:                 b.BucketHash,
		ItemTypeAndTierDisplayName: b.ItemTypeAndTierDisplayName,
		ItemTypeDisplayName:        b.ItemTypeDisplayName,
		TierTypeName:               b.TierTypeName,
		TierType:                   b.TierType,
		EquipableItemSetHash:       b.EquipableItemSetHash,
	}
	if b.State != nil {
		out.State = new(*b.State)
		out.IsMasterwork = new(b.IsMasterwork())
		out.IsCrafted = new(b.IsCrafted())
		out.IsHighlightedObjective = new(b.IsHighlightedObjective())
		out.IsEnhanced = new(b.IsEnhanced())
	}
	if b.GearTier != nil {
		out.GearTier = new(*b.GearTier)
	}
	if b.StyleBasicInfo != nil {
		style := ToAPIBaseItemInfo(*b.StyleBasicInfo)
		out.StyleBasicInfo = &style
	}
	if b.Damage != nil {
		out.Damage = &api.DamageInfo{
			DamageType:      b.Damage.DamageType,
			DamageIcon:      b.Damage.DamageIcon,
			TransparentIcon: b.Damage.TransparentIcon,
			Color: api.Color{
				Red:   b.Damage.Color.Red,
				Green: b.Damage.Color.Green,
				Blue:  b.Damage.Color.Blue,
				Alpha: b.Damage.Color.Alpha,
			},
		}
	}
	return out
}

func ExtractMergeSourceIDs(body *api.MergeSnapshotsJSONRequestBody) []string {
	if body == nil {
		return nil
	}
	ordered := set.NewOrdered[string]()
	add := func(raw string) {
		trimmed := strings.TrimSpace(raw)
		if trimmed != "" {
			ordered.Add(trimmed)
		}
	}
	if body.SourceSnapshotID != nil {
		add(*body.SourceSnapshotID)
	}
	if body.SourceSnapshotIDs != nil {
		for _, id := range *body.SourceSnapshotIDs {
			add(id)
		}
	}
	return ordered.ToSlice()
}

func ToUpdateSnapshotInput(body api.UpdateSnapshotJSONRequestBody) snapshot.UpdateInput {
	input := snapshot.UpdateInput{
		Name: body.Name,
	}
	if body.Description != nil {
		input.Description = *body.Description
		input.HasDescription = true
	}
	return input
}

func ToAPIGetSnapshotError(ctx context.Context, err error) api.GetSnapshotResponseObject {
	if errors.Is(err, snapshot.ErrNotFound) {
		return api.GetSnapshot404JSONResponse{Message: "snapshot not found", Status: api.ErrUnknownError}
	}
	return api.GetSnapshot500JSONResponse(ToAPIInternalError(ctx, err))
}

func ToAPICreateSnapshotError(ctx context.Context, err error) api.CreateSnapshotResponseObject {
	switch {
	case errors.Is(err, snapshot.ErrInvalidMembershipID):
		return api.CreateSnapshot400JSONResponse{Message: "invalid membership id", Status: api.ErrUnknownError}
	case errors.Is(err, domain.ErrPrivateProfile):
		return api.CreateSnapshot403JSONResponse{Message: "Destiny 2 profile is private", Status: api.ErrUnknownError}
	case errors.Is(err, domain.ErrUserNotFound):
		return api.CreateSnapshot404JSONResponse{Message: "user not found", Status: api.ErrUnknownError}
	case errors.Is(err, domain.ErrDestinyUnavailable), errors.Is(err, domain.ErrBungieThrottled):
		return api.CreateSnapshot503JSONResponse{Message: "Destiny 2 API is temporarily unavailable", Status: api.ErrDestinyServerDown}
	default:
		return api.CreateSnapshot500JSONResponse(ToAPIInternalError(ctx, err))
	}
}

func ToAPIDeleteSnapshotError(err error) api.DeleteSnapshotResponseObject {
	switch {
	case errors.Is(err, snapshot.ErrNotFound):
		return api.DeleteSnapshot404JSONResponse{Message: "snapshot not found", Status: api.ErrUnknownError}
	case errors.Is(err, snapshot.ErrUnauthorized):
		return api.DeleteSnapshot401JSONResponse{Message: "unauthorized", Status: api.ErrUnknownError}
	default:
		return api.DeleteSnapshot500JSONResponse{Message: err.Error(), Status: api.ErrInternalSystemDown}
	}
}

func ToAPIMergeSnapshotsError(err error) api.MergeSnapshotsResponseObject {
	switch {
	case errors.Is(err, snapshot.ErrInvalidMerge):
		return api.MergeSnapshots400JSONResponse{Message: err.Error(), Status: api.ErrUnknownError}
	case errors.Is(err, snapshot.ErrUnauthorized):
		return api.MergeSnapshots401JSONResponse{Message: "unauthorized", Status: api.ErrUnknownError}
	case errors.Is(err, snapshot.ErrNotFound):
		return api.MergeSnapshots404JSONResponse{Message: "snapshot not found", Status: api.ErrUnknownError}
	default:
		return api.MergeSnapshots500JSONResponse{Message: err.Error(), Status: api.ErrInternalSystemDown}
	}
}

func ToAPIUpdateSnapshotError(err error) api.UpdateSnapshotResponseObject {
	switch {
	case errors.Is(err, snapshot.ErrNotFound):
		return api.UpdateSnapshot404JSONResponse{Message: "snapshot not found", Status: api.ErrUnknownError}
	case errors.Is(err, snapshot.ErrUnauthorized):
		return api.UpdateSnapshot401JSONResponse{Message: "unauthorized", Status: api.ErrUnknownError}
	default:
		return api.UpdateSnapshot500JSONResponse{Message: err.Error(), Status: api.ErrInternalSystemDown}
	}
}

func classifySnapshotOwnerError(ctx context.Context, err, invalidErr error, forbiddenMessage string) (int, api.OneTrickError) {
	switch {
	case errors.Is(err, invalidErr):
		return http.StatusBadRequest, api.OneTrickError{Message: err.Error(), Status: api.ErrUnknownError}
	case errors.Is(err, domain.ErrInvalidCredentials):
		return http.StatusUnauthorized, api.OneTrickError{Message: "Authentication required", Status: api.ErrUnknownError}
	case errors.Is(err, snapshot.ErrUnauthorized):
		return http.StatusForbidden, api.OneTrickError{Message: forbiddenMessage, Status: api.ErrUnknownError}
	case errors.Is(err, domain.ErrUserNotFound):
		return http.StatusNotFound, api.OneTrickError{Message: "user not found", Status: api.ErrUnknownError}
	case errors.Is(err, snapshot.ErrNotFound):
		return http.StatusNotFound, api.OneTrickError{Message: "snapshot not found", Status: api.ErrUnknownError}
	default:
		return http.StatusInternalServerError, ToAPIInternalError(ctx, err)
	}
}

func ToAPISetSnapshotFocusError(ctx context.Context, err error) api.SetSnapshotFocusResponseObject {
	code, body := classifySnapshotOwnerError(ctx, err, snapshot.ErrInvalidFocus, "Only the snapshot owner can manage Focus Loadouts")
	switch code {
	case http.StatusBadRequest:
		return api.SetSnapshotFocus400JSONResponse(body)
	case http.StatusUnauthorized:
		return api.SetSnapshotFocus401JSONResponse(body)
	case http.StatusForbidden:
		return api.SetSnapshotFocus403JSONResponse(body)
	case http.StatusNotFound:
		return api.SetSnapshotFocus404JSONResponse(body)
	default:
		return api.SetSnapshotFocus500JSONResponse(body)
	}
}

func ToAPIRestoreSnapshotError(ctx context.Context, err error) api.RestoreSnapshotResponseObject {
	code, body := classifySnapshotOwnerError(ctx, err, snapshot.ErrInvalidRestore, "Only the snapshot owner can restore a merged loadout")
	switch code {
	case http.StatusBadRequest:
		return api.RestoreSnapshot400JSONResponse(body)
	case http.StatusUnauthorized:
		return api.RestoreSnapshot401JSONResponse(body)
	case http.StatusForbidden:
		return api.RestoreSnapshot403JSONResponse(body)
	case http.StatusNotFound:
		return api.RestoreSnapshot404JSONResponse(body)
	default:
		return api.RestoreSnapshot500JSONResponse(body)
	}
}

func ToAPIMakePrimarySnapshotError(ctx context.Context, err error) api.MakePrimarySnapshotResponseObject {
	if errors.Is(err, snapshot.ErrRevisionConflict) {
		return api.MakePrimarySnapshot409JSONResponse(api.OneTrickError{
			Message: "Snapshot changed concurrently; refresh and try again",
			Status:  api.ErrUnknownError,
		})
	}
	code, body := classifySnapshotOwnerError(ctx, err, snapshot.ErrInvalidRestore, "Only the snapshot owner can promote a merged loadout")
	switch code {
	case http.StatusBadRequest:
		return api.MakePrimarySnapshot400JSONResponse(body)
	case http.StatusUnauthorized:
		return api.MakePrimarySnapshot401JSONResponse(body)
	case http.StatusForbidden:
		return api.MakePrimarySnapshot403JSONResponse(body)
	case http.StatusNotFound:
		return api.MakePrimarySnapshot404JSONResponse(body)
	default:
		return api.MakePrimarySnapshot500JSONResponse(body)
	}
}

func ToAPIBackfillSnapshotInfoResponse(res snapshot.BackfillResult) api.BackfillSnapshotInfo200JSONResponse {
	return api.BackfillSnapshotInfo200JSONResponse{
		Updated: int32(res.Updated),
		Failed:  int32(res.Failed),
	}
}
