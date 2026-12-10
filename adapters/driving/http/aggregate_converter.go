package httpadapter

import (
	"oneTrick/api"
	coreaggregate "oneTrick/core/aggregate"
	"oneTrick/core/domain"
	"oneTrick/ptr"
)

func ToAPIBackfillAggregateDataResponse(res coreaggregate.BackfillResult) api.BackfillAggregateData200JSONResponse {
	return api.BackfillAggregateData200JSONResponse{
		Updated: int32(res.Updated),
		Failed:  int32(res.Failed),
	}
}

func toAPIActivityHistory(info domain.ActivityInfo) api.ActivityHistory {
	out := api.ActivityHistory{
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
		out.IsPrivate = new(info.IsPrivate)
	}
	if info.EstimatedGameMode != "" {
		gm := api.GameMode(info.EstimatedGameMode)
		out.EstimatedGameMode = &gm
	}
	return out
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

func toAPIPlayerStats(ps domain.PlayerStats) api.PlayerStats {
	return api.PlayerStats{
		Kills:      toAPIStatPairPtr(ps.Kills),
		Assists:    toAPIStatPairPtr(ps.Assists),
		Deaths:     toAPIStatPairPtr(ps.Deaths),
		Kd:         toAPIStatPairPtr(ps.KD),
		Kda:        toAPIStatPairPtr(ps.KDA),
		Standing:   toAPIStatPairPtr(ps.Standing),
		Team:       toAPIStatPairPtr(ps.Team),
		FireTeamID: toAPIStatPairPtr(ps.FireteamID),
		TimePlayed: toAPIStatPairPtr(ps.TimePlayed),
	}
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
			props := ToAPIItemProperties(*w.Properties)
			wm.ItemProperties = &props
		}
		weapons[k] = wm
	}

	return api.InstancePerformance{
		PlayerStats: toAPIPlayerStats(perf.PlayerStats),
		Weapons:     weapons,
		Extra:       toAPIUniqueStatsMap(perf.Extra),
	}
}
