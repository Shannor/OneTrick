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

func ToAPIAggregates(aggs []domain.Aggregate) []api.Aggregate {
	out := make([]api.Aggregate, 0, len(aggs))
	for _, agg := range aggs {
		out = append(out, ToAPIAggregate(agg))
	}
	return out
}

func ToAPIAggregate(agg domain.Aggregate) api.Aggregate {
	links := make(map[string]api.SnapshotLink, len(agg.SnapshotLinks))
	for charID, l := range agg.SnapshotLinks {
		links[charID] = api.SnapshotLink{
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

	perfs := make(map[string]api.InstancePerformance, len(agg.Performance))
	for charID, p := range agg.Performance {
		perfs[charID] = toAPIInstancePerformance(p)
	}

	sessionIDs := agg.SessionIDs
	if sessionIDs == nil {
		sessionIDs = make([]string, 0)
	}
	charIDs := agg.CharacterIDs
	if charIDs == nil {
		charIDs = make([]string, 0)
	}
	snapIDs := agg.SnapshotIDs
	if snapIDs == nil {
		snapIDs = make([]string, 0)
	}

	return api.Aggregate{
		ID:              agg.ID,
		ActivityID:      agg.ActivityID,
		SessionIds:      sessionIDs,
		CharacterIds:    charIDs,
		SnapshotIds:     snapIDs,
		ActivityDetails: toAPIActivityHistory(agg.ActivityDetails),
		SnapshotLinks:   links,
		Performance:     perfs,
		CreatedAt:       agg.CreatedAt,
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
			props := toAPIItemProperties(*w.Properties)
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
