package stats

import (
	"oneTrick/api"
	"oneTrick/core/domain"
	"oneTrick/ptr"
)

func filterActiveDomainSnapshots(snaps []domain.CharacterSnapshot) []domain.CharacterSnapshot {
	out := make([]domain.CharacterSnapshot, 0, len(snaps))
	for _, snap := range snaps {
		if !snap.IsArchived() {
			out = append(out, snap)
		}
	}
	return out
}

func toAPICharacterSnapshots(snaps []domain.CharacterSnapshot) []api.CharacterSnapshot {
	out := make([]api.CharacterSnapshot, len(snaps))
	for i, snap := range snaps {
		out[i] = toAPICharacterSnapshot(snap)
	}
	return out
}

func toAPICharacterSnapshot(snap domain.CharacterSnapshot) api.CharacterSnapshot {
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
			ItemProperties: toAPIItemProperties(item.Details),
		}
	}
	out.Loadout = loadout

	if len(snap.ArmorSetBonuses) > 0 {
		bonuses := make([]api.ArmorSetBonus, 0, len(snap.ArmorSetBonuses))
		for _, b := range snap.ArmorSetBonuses {
			perks := make([]api.ArmorSetBonusPerk, 0, len(b.ActivePerks))
			for _, p := range b.ActivePerks {
				perks = append(perks, api.ArmorSetBonusPerk{
					RequiredSetCount: p.RequiredSetCount,
					Hash:             p.Hash,
					Name:             p.Name,
					Description:      ptr.NonEmpty(p.Description),
					IconPath:         ptr.NonEmpty(p.IconPath),
				})
			}
			bonuses = append(bonuses, api.ArmorSetBonus{
				SetHash:     b.SetHash,
				SetName:     b.SetName,
				ActiveCount: b.ActiveCount,
				ActivePerks: perks,
			})
		}
		out.ArmorSetBonuses = &bonuses
	}

	return out
}

func toAPIItemProperties(p domain.ItemProperties) api.ItemProperties {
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
		BaseInfo:    toAPIBaseItemInfo(p.BaseInfo),
		Perks:       perks,
		Stats:       stats,
	}
	if p.HasSockets {
		sockets := make([]api.Socket, 0, len(p.Sockets))
		for _, sk := range p.Sockets {
			sockets = append(sockets, api.Socket{
				PlugHash:                  sk.PlugHash,
				IsEnabled:                 sk.IsEnabled,
				IsVisible:                 sk.IsVisible,
				Name:                      sk.Name,
				Description:               sk.Description,
				Icon:                      ptr.NonEmpty(sk.Icon),
				ItemTypeDisplayName:       ptr.NonEmpty(sk.ItemTypeDisplayName),
				ItemTypeTieredDisplayName: ptr.NonEmpty(sk.ItemTypeTieredDisplayName),
			})
		}
		out.Sockets = &sockets
	}
	return out
}

func toAPIBaseItemInfo(b domain.BaseItemInfo) api.BaseItemInfo {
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
	if b.StyleBasicInfo != nil {
		style := toAPIBaseItemInfo(*b.StyleBasicInfo)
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

func fromAPICharacterSnapshot(snap api.CharacterSnapshot) domain.CharacterSnapshot {
	out := domain.CharacterSnapshot{
		ID:           snap.ID,
		Name:         snap.Name,
		Description:  ptr.Deref(snap.Description),
		UserID:       snap.UserID,
		Hash:         snap.Hash,
		CharacterID:  snap.CharacterID,
		CreatedAt:    snap.CreatedAt,
		UpdatedAt:    snap.UpdatedAt,
		MergedIntoID: ptr.Deref(snap.MergedIntoID),
		MergedAt:     snap.MergedAt,
	}
	if snap.MergedFromIDs != nil {
		out.MergedFromIDs = append([]string(nil), (*snap.MergedFromIDs)...)
	}
	if snap.Stats != nil {
		stats := make(map[string]domain.ClassStat, len(*snap.Stats))
		for k, st := range *snap.Stats {
			stats[k] = domain.ClassStat{
				Name:            st.Name,
				Description:     st.Description,
				Icon:            st.Icon,
				HasIcon:         st.HasIcon,
				StatCategory:    st.StatCategory,
				AggregationType: st.AggregationType,
				Value:           st.Value,
			}
		}
		out.Stats = stats
	}
	if snap.Loadout != nil {
		loadout := make(domain.Loadout, len(snap.Loadout))
		for k, item := range snap.Loadout {
			loadout[k] = fromAPIItemSnapshot(item)
		}
		out.Loadout = loadout
	}
	if snap.ArmorSetBonuses != nil {
		bonuses := make([]domain.ArmorSetBonus, 0, len(*snap.ArmorSetBonuses))
		for _, b := range *snap.ArmorSetBonuses {
			perks := make([]domain.ArmorSetBonusPerk, 0, len(b.ActivePerks))
			for _, p := range b.ActivePerks {
				perks = append(perks, domain.ArmorSetBonusPerk{
					RequiredSetCount: p.RequiredSetCount,
					Hash:             p.Hash,
					Name:             p.Name,
					Description:      ptr.Deref(p.Description),
					IconPath:         ptr.Deref(p.IconPath),
				})
			}
			bonuses = append(bonuses, domain.ArmorSetBonus{
				SetHash:     b.SetHash,
				SetName:     b.SetName,
				ActiveCount: b.ActiveCount,
				ActivePerks: perks,
			})
		}
		out.ArmorSetBonuses = bonuses
	}
	return out
}

func fromAPIItemSnapshot(item api.ItemSnapshot) domain.ItemSnapshot {
	return domain.ItemSnapshot{
		InstanceID: item.InstanceID,
		Name:       item.Name,
		ItemHash:   item.ItemHash,
		BucketHash: item.BucketHash,
		Details:    fromAPIItemProperties(item.ItemProperties),
	}
}

func fromAPIItemProperties(p api.ItemProperties) domain.ItemProperties {
	perks := make([]domain.Perk, 0, len(p.Perks))
	for _, pk := range p.Perks {
		perks = append(perks, domain.Perk{
			Name:        pk.Name,
			Description: ptr.Deref(pk.Description),
			Hash:        pk.Hash,
			IconPath:    ptr.Deref(pk.IconPath),
		})
	}
	var stats map[string]domain.GunStat
	if p.Stats != nil {
		stats = make(map[string]domain.GunStat, len(p.Stats))
		for k, st := range p.Stats {
			stats[k] = domain.GunStat{
				Hash:        st.Hash,
				Value:       st.Value,
				Name:        st.Name,
				Description: st.Description,
			}
		}
	}
	out := domain.ItemProperties{
		CharacterID: ptr.Deref(p.CharacterId),
		BaseInfo:    fromAPIBaseItemInfo(p.BaseInfo),
		Perks:       perks,
		Stats:       stats,
	}
	if p.Sockets != nil {
		out.HasSockets = true
		sockets := make([]domain.Socket, 0, len(*p.Sockets))
		for _, sk := range *p.Sockets {
			sockets = append(sockets, domain.Socket{
				PlugHash:                  sk.PlugHash,
				IsEnabled:                 sk.IsEnabled,
				IsVisible:                 sk.IsVisible,
				Name:                      sk.Name,
				Description:               sk.Description,
				Icon:                      ptr.Deref(sk.Icon),
				ItemTypeDisplayName:       ptr.Deref(sk.ItemTypeDisplayName),
				ItemTypeTieredDisplayName: ptr.Deref(sk.ItemTypeTieredDisplayName),
			})
		}
		out.Sockets = sockets
	}
	return out
}

func fromAPIBaseItemInfo(b api.BaseItemInfo) domain.BaseItemInfo {
	out := domain.BaseItemInfo{
		Name:                       b.Name,
		Icon:                       ptr.Deref(b.Icon),
		ItemHash:                   b.ItemHash,
		InstanceID:                 b.InstanceId,
		BucketHash:                 b.BucketHash,
		ItemTypeAndTierDisplayName: b.ItemTypeAndTierDisplayName,
		ItemTypeDisplayName:        b.ItemTypeDisplayName,
		TierTypeName:               b.TierTypeName,
		TierType:                   b.TierType,
		EquipableItemSetHash:       b.EquipableItemSetHash,
	}
	if b.StyleBasicInfo != nil {
		style := fromAPIBaseItemInfo(*b.StyleBasicInfo)
		out.StyleBasicInfo = &style
	}
	if b.Damage != nil {
		out.Damage = &domain.DamageInfo{
			DamageType:      b.Damage.DamageType,
			DamageIcon:      b.Damage.DamageIcon,
			TransparentIcon: b.Damage.TransparentIcon,
			Color: domain.Color{
				Red:   b.Damage.Color.Red,
				Green: b.Damage.Color.Green,
				Blue:  b.Damage.Color.Blue,
				Alpha: b.Damage.Color.Alpha,
			},
		}
	}
	return out
}
