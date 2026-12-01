package session

import (
	"oneTrick/api"
	"oneTrick/core/domain"
	"oneTrick/ptr"
)

func toAPICompRankSnapshot(snap domain.CompRankSnapshot) *api.CompRankSnapshot {
	return &api.CompRankSnapshot{
		Points:       snap.Points,
		StepIndex:    snap.StepIndex,
		DivisionName: ptr.NonEmpty(snap.DivisionName),
		Icon:         ptr.NonEmpty(snap.Icon),
		RecordedAt:   snap.RecordedAt,
	}
}

func toAPIActivityHistories(infos []domain.ActivityInfo) []api.ActivityHistory {
	out := make([]api.ActivityHistory, 0, len(infos))
	for _, info := range infos {
		out = append(out, toAPIActivityHistory(info))
	}
	return out
}

func toAPIActivityHistory(info domain.ActivityInfo) api.ActivityHistory {
	item := api.ActivityHistory{
		ReferenceID:  info.ReferenceID,
		ActivityHash: info.ActivityHash,
		InstanceID:   info.InstanceID,
		Location:     info.Location,
		Description:  info.Description,
		Activity:     info.Activity,
		ImageURL:     info.ImageURL,
		ActivityIcon: info.ActivityIcon,
		Period:       info.Period,
		Mode:         ptr.NonEmpty(info.Mode),
	}
	if info.HasIsPrivate {
		item.IsPrivate = new(info.IsPrivate)
	}
	if info.EstimatedGameMode != "" {
		gm := api.GameMode(info.EstimatedGameMode)
		item.EstimatedGameMode = &gm
	}
	return item
}

func toAPIAggregates(aggs []domain.Aggregate) []api.Aggregate {
	out := make([]api.Aggregate, 0, len(aggs))
	for _, agg := range aggs {
		out = append(out, toAPIAggregate(agg))
	}
	return out
}

func toAPIAggregate(agg domain.Aggregate) api.Aggregate {
	links := make(map[string]api.SnapshotLink, len(agg.SnapshotLinks))
	for charID, l := range agg.SnapshotLinks {
		links[charID] = toAPISnapshotLink(l)
	}
	sessionIDs := agg.SessionIDs
	if sessionIDs == nil {
		sessionIDs = []string{}
	}
	characterIDs := agg.CharacterIDs
	if characterIDs == nil {
		characterIDs = []string{}
	}
	snapshotIDs := agg.SnapshotIDs
	if snapshotIDs == nil {
		snapshotIDs = []string{}
	}
	return api.Aggregate{
		ID:              agg.ID,
		ActivityID:      agg.ActivityID,
		SessionIds:      sessionIDs,
		CharacterIds:    characterIDs,
		SnapshotIds:     snapshotIDs,
		ActivityDetails: toAPIActivityHistory(agg.ActivityDetails),
		SnapshotLinks:   links,
		Performance:     toAPIInstancePerformances(agg.Performance),
		CreatedAt:       agg.CreatedAt,
	}
}

func toAPISnapshotLink(l domain.SnapshotLink) api.SnapshotLink {
	return api.SnapshotLink{
		CharacterID:        l.CharacterID,
		SnapshotID:         ptr.NonEmpty(l.SnapshotID),
		OriginalSnapshotID: ptr.NonEmpty(l.OriginalSnapshotID),
		SessionID:          ptr.NonEmpty(l.SessionID),
		ConfidenceLevel:    api.ConfidenceLevel(l.ConfidenceLevel),
		ConfidenceSource:   api.ConfidenceSource(l.ConfidenceSource),
		CreatedAt:          l.CreatedAt,
		UserID:             ptr.NonEmpty(l.UserID),
		DisplayName:        ptr.NonEmpty(l.DisplayName),
		CharacterClass:     ptr.NonEmpty(l.CharacterClass),
		EmblemURL:          ptr.NonEmpty(l.EmblemURL),
	}
}

func fromAPIAggregate(agg api.Aggregate) domain.Aggregate {
	links := make(map[string]domain.SnapshotLink, len(agg.SnapshotLinks))
	for charID, l := range agg.SnapshotLinks {
		links[charID] = fromAPISnapshotLink(l)
	}
	perfs := make(map[string]domain.Performance, len(agg.Performance))
	for charID, p := range agg.Performance {
		perfs[charID] = fromAPIInstancePerformance(p)
	}
	return domain.Aggregate{
		ID:              agg.ID,
		ActivityID:      agg.ActivityID,
		SessionIDs:      agg.SessionIds,
		CharacterIDs:    agg.CharacterIds,
		SnapshotIDs:     agg.SnapshotIds,
		ActivityDetails: fromAPIActivityHistory(agg.ActivityDetails),
		SnapshotLinks:   links,
		Performance:     perfs,
		CreatedAt:       agg.CreatedAt,
	}
}

func fromAPIActivityHistory(h api.ActivityHistory) domain.ActivityInfo {
	info := domain.ActivityInfo{
		ReferenceID:  h.ReferenceID,
		ActivityHash: h.ActivityHash,
		InstanceID:   h.InstanceID,
		Location:     h.Location,
		Description:  h.Description,
		Activity:     h.Activity,
		ImageURL:     h.ImageURL,
		ActivityIcon: h.ActivityIcon,
		Period:       h.Period,
		Mode:         ptr.Deref(h.Mode),
	}
	if h.IsPrivate != nil {
		info.IsPrivate = *h.IsPrivate
		info.HasIsPrivate = true
	}
	if h.EstimatedGameMode != nil {
		info.EstimatedGameMode = string(*h.EstimatedGameMode)
	}
	return info
}

func fromAPISnapshotLink(l api.SnapshotLink) domain.SnapshotLink {
	return domain.SnapshotLink{
		CharacterID:        l.CharacterID,
		SnapshotID:         ptr.Deref(l.SnapshotID),
		OriginalSnapshotID: ptr.Deref(l.OriginalSnapshotID),
		SessionID:          ptr.Deref(l.SessionID),
		ConfidenceLevel:    domain.ConfidenceLevel(l.ConfidenceLevel),
		ConfidenceSource:   domain.ConfidenceSource(l.ConfidenceSource),
		CreatedAt:          l.CreatedAt,
		UserID:             ptr.Deref(l.UserID),
		DisplayName:        ptr.Deref(l.DisplayName),
		CharacterClass:     ptr.Deref(l.CharacterClass),
		EmblemURL:          ptr.Deref(l.EmblemURL),
	}
}

func fromAPIInstancePerformance(p api.InstancePerformance) domain.Performance {
	weapons := make(map[string]domain.WeaponMetrics, len(p.Weapons))
	for k, w := range p.Weapons {
		wm := domain.WeaponMetrics{
			ReferenceID:         ptr.Deref(w.ReferenceID),
			BucketHash:          ptr.Deref(w.BucketHash),
			ItemTypeDisplayName: ptr.Deref(w.ItemTypeDisplayName),
		}
		if w.Display != nil {
			wm.HasDisplay = true
			wm.Display = domain.WeaponDisplay{
				Name:        w.Display.Name,
				Description: w.Display.Description,
				Icon:        ptr.Deref(w.Display.Icon),
				HasIcon:     w.Display.HasIcon,
			}
		}
		if w.ItemProperties != nil {
			props := fromAPIItemProperties(*w.ItemProperties)
			wm.Properties = &props
		}
		if w.Stats != nil {
			wm.Stats = fromAPIUniqueStatsMap(*w.Stats)
		}
		weapons[k] = wm
	}
	var extra map[string]domain.UniqueStatValue
	if p.Extra != nil {
		extra = fromAPIUniqueStatsMap(*p.Extra)
	}
	return domain.Performance{
		PlayerStats: domain.PlayerStats{
			Kills:      fromAPIStatPairPtr(p.PlayerStats.Kills),
			Assists:    fromAPIStatPairPtr(p.PlayerStats.Assists),
			Deaths:     fromAPIStatPairPtr(p.PlayerStats.Deaths),
			KD:         fromAPIStatPairPtr(p.PlayerStats.Kd),
			KDA:        fromAPIStatPairPtr(p.PlayerStats.Kda),
			Standing:   fromAPIStatPairPtr(p.PlayerStats.Standing),
			Team:       fromAPIStatPairPtr(p.PlayerStats.Team),
			FireteamID: fromAPIStatPairPtr(p.PlayerStats.FireTeamID),
			TimePlayed: fromAPIStatPairPtr(p.PlayerStats.TimePlayed),
		},
		Weapons: weapons,
		Extra:   extra,
	}
}

func fromAPIStatPairPtr(p *api.StatsValuePair) domain.StatValuePair {
	if p == nil || (p.Value == nil && p.DisplayValue == nil) {
		return domain.StatValuePair{}
	}
	return domain.StatValuePair{
		Value:        ptr.Deref(p.Value),
		DisplayValue: ptr.Deref(p.DisplayValue),
		Present:      true,
	}
}

func fromAPIUniqueStatsMap(vals map[string]api.UniqueStatValue) map[string]domain.UniqueStatValue {
	out := make(map[string]domain.UniqueStatValue, len(vals))
	for k, v := range vals {
		out[k] = domain.UniqueStatValue{
			Name:       ptr.Deref(v.Name),
			Basic:      fromAPIStatPairPtr(&v.Basic),
			PGA:        fromAPIStatPairPtr(v.Pga),
			Weighted:   fromAPIStatPairPtr(v.Weighted),
			ActivityID: v.ActivityID,
		}
	}
	return out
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
	stats := make(map[string]domain.GunStat, len(p.Stats))
	for k, st := range p.Stats {
		stats[k] = domain.GunStat{
			Hash:        st.Hash,
			Value:       st.Value,
			Name:        st.Name,
			Description: st.Description,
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

func toAPIInstancePerformances(perfs map[string]domain.Performance) map[string]api.InstancePerformance {
	out := make(map[string]api.InstancePerformance, len(perfs))
	for charID, perf := range perfs {
		out[charID] = toAPIInstancePerformance(perf)
	}
	return out
}

func toAPIInstancePerformance(perf domain.Performance) api.InstancePerformance {
	weapons := make(map[string]api.WeaponInstanceMetrics, len(perf.Weapons))
	for k, w := range perf.Weapons {
		wm := api.WeaponInstanceMetrics{
			ItemTypeDisplayName: ptr.NonEmpty(w.ItemTypeDisplayName),
			Stats:               toAPIUniqueStatsMap(w.Stats),
		}
		if w.ReferenceID != 0 {
			wm.ReferenceID = new(w.ReferenceID)
		}
		if w.BucketHash != 0 {
			wm.BucketHash = new(w.BucketHash)
		}
		if w.HasDisplay {
			wm.Display = &api.Display{
				Name:        w.Display.Name,
				Description: w.Display.Description,
				Icon:        ptr.NonEmpty(w.Display.Icon),
				HasIcon:     w.Display.HasIcon,
			}
		}
		if w.Properties != nil {
			props := toAPIItemProperties(*w.Properties)
			wm.ItemProperties = &props
		}
		weapons[k] = wm
	}

	return api.InstancePerformance{
		PlayerStats: api.PlayerStats{
			Kills:      toAPIStatPairPtr(perf.PlayerStats.Kills),
			Assists:    toAPIStatPairPtr(perf.PlayerStats.Assists),
			Deaths:     toAPIStatPairPtr(perf.PlayerStats.Deaths),
			Kd:         toAPIStatPairPtr(perf.PlayerStats.KD),
			Kda:        toAPIStatPairPtr(perf.PlayerStats.KDA),
			Standing:   toAPIStatPairPtr(perf.PlayerStats.Standing),
			Team:       toAPIStatPairPtr(perf.PlayerStats.Team),
			FireTeamID: toAPIStatPairPtr(perf.PlayerStats.FireteamID),
			TimePlayed: toAPIStatPairPtr(perf.PlayerStats.TimePlayed),
		},
		Weapons: weapons,
		Extra:   toAPIUniqueStatsMap(perf.Extra),
	}
}

func toAPIStatPairPtr(pair domain.StatValuePair) *api.StatsValuePair {
	if !pair.Present {
		return nil
	}
	return &api.StatsValuePair{
		Value:        new(pair.Value),
		DisplayValue: new(pair.DisplayValue),
	}
}

func toAPIStatPairValue(pair domain.StatValuePair) api.StatsValuePair {
	if !pair.Present {
		return api.StatsValuePair{}
	}
	return api.StatsValuePair{
		Value:        new(pair.Value),
		DisplayValue: new(pair.DisplayValue),
	}
}

func toAPIUniqueStatsMap(vals map[string]domain.UniqueStatValue) *map[string]api.UniqueStatValue {
	if vals == nil {
		return nil
	}
	out := make(map[string]api.UniqueStatValue, len(vals))
	for k, v := range vals {
		out[k] = api.UniqueStatValue{
			Name:       ptr.NonEmpty(v.Name),
			Basic:      toAPIStatPairValue(v.Basic),
			Pga:        toAPIStatPairPtr(v.PGA),
			Weighted:   toAPIStatPairPtr(v.Weighted),
			ActivityID: v.ActivityID,
		}
	}
	return &out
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

