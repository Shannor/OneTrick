package httpadapter

import (
	"fmt"
	"oneTrick/api"
	"oneTrick/core/telemetry"
	"oneTrick/ptr"
	"slices"
	"strconv"
	"time"
)

func TelemetryCacheHeaders(ttl time.Duration) (cacheControl, cdnCacheControl string) {
	maxAge := int(ttl / time.Second)
	if maxAge <= 0 {
		return "no-store", "no-store"
	}
	header := fmt.Sprintf("public, max-age=%d", maxAge)
	return header, header
}

func ToTelemetryQuery(request api.GetCharacterTelemetryRequestObject) telemetry.Query {
	q := telemetry.Query{
		UserID:      request.UserID,
		CharacterID: request.CharacterID,
	}
	if request.Params.From != nil {
		q.From = *request.Params.From
	}
	if request.Params.To != nil {
		q.To = *request.Params.To
	}
	if request.Params.GameMode != nil {
		q.GameMode = telemetry.GameMode(*request.Params.GameMode)
	}
	if request.Params.SnapshotID != nil {
		q.SnapshotID = *request.Params.SnapshotID
	}
	if request.Params.Limit != nil {
		q.Limit = *request.Params.Limit
	}
	return q
}

func ToAPITelemetryResponse(res telemetry.Result, cacheTTL time.Duration) api.GetCharacterTelemetry200JSONResponse {
	matches := make([]api.TelemetryMatch, 0, len(res.Matches))
	for _, m := range res.Matches {
		item := api.TelemetryMatch{
			ActivityID:         m.ActivityID,
			Period:             m.Period,
			Location:           m.Location,
			Activity:           m.Activity,
			Kills:              m.Kills,
			Deaths:             m.Deaths,
			Assists:            m.Assists,
			Won:                m.Won,
			SessionID:          ptr.NonEmpty(m.SessionID),
			SnapshotID:         ptr.NonEmpty(m.SnapshotID),
			OriginalSnapshotID: ptr.NonEmpty(m.OriginalSnapshotID),
		}
		if m.EstimatedGameMode != "" {
			item.EstimatedGameMode = new(api.GameMode(m.EstimatedGameMode))
		}
		if m.HasTimePlayedSeconds {
			item.TimePlayedSeconds = new(m.TimePlayedSeconds)
		}
		if m.SnapshotConfidence != "" {
			item.SnapshotConfidence = new(api.ConfidenceLevel(m.SnapshotConfidence))
		}
		item.WeaponKills = toAPIWeaponStatMap(m.WeaponKills)
		item.WeaponPrecisionKills = toAPIWeaponStatMap(m.WeaponPrecisionKills)
		matches = append(matches, item)
	}

	snapshots := make(map[string]api.TelemetrySnapshotSummary, len(res.Snapshots))
	for id, summary := range res.Snapshots {
		dto := api.TelemetrySnapshotSummary{
			ID:        summary.ID,
			Name:      summary.Name,
			IsFocused: summary.IsFocused,
		}
		if summary.IsFocused && summary.FocusedAt != nil {
			dto.FocusedAt = new(*summary.FocusedAt)
		}
		if summary.Kinetic != nil {
			dto.Kinetic = new(toAPITelemetryWeaponSummary(*summary.Kinetic))
		}
		if summary.Energy != nil {
			dto.Energy = new(toAPITelemetryWeaponSummary(*summary.Energy))
		}
		if summary.Power != nil {
			dto.Power = new(toAPITelemetryWeaponSummary(*summary.Power))
		}
		if summary.ExoticArmor != nil {
			dto.ExoticArmor = new(toAPITelemetryExoticArmorSummary(*summary.ExoticArmor))
		}
		if summary.Subclass != nil {
			dto.Subclass = &api.TelemetrySubclassSummary{
				ItemHash: summary.Subclass.ItemHash,
				Name:     summary.Subclass.Name,
				Icon:     ptr.NonEmpty(summary.Subclass.Icon),
			}
		}
		snapshots[id] = dto
	}

	weapons := make(map[string]api.TelemetryWeaponSummary, len(res.Weapons))
	for hash, weapon := range res.Weapons {
		if hash == 0 {
			continue
		}
		weapons[strconv.FormatInt(hash, 10)] = toAPITelemetryWeaponSummary(weapon)
	}

	cacheControl, cdnCacheControl := TelemetryCacheHeaders(cacheTTL)
	return api.GetCharacterTelemetry200JSONResponse{
		Body: api.CharacterTelemetryResponse{
			Matches:    matches,
			Snapshots:  snapshots,
			Weapons:    weapons,
			TotalCount: res.TotalCount,
			Truncated:  res.Truncated,
		},
		Headers: api.GetCharacterTelemetry200ResponseHeaders{
			CacheControl:    cacheControl,
			CDNCacheControl: cdnCacheControl,
		},
	}
}

func toAPIWeaponStatMap(src map[int64]int) *map[string]int {
	if len(src) == 0 {
		return nil
	}
	out := make(map[string]int, len(src))
	for hash, count := range src {
		if hash == 0 || count <= 0 {
			continue
		}
		out[strconv.FormatInt(hash, 10)] = count
	}
	if len(out) == 0 {
		return nil
	}
	return &out
}

func toAPITelemetryWeaponSummary(w telemetry.WeaponSummary) api.TelemetryWeaponSummary {
	out := api.TelemetryWeaponSummary{
		ItemHash:            w.ItemHash,
		Name:                w.Name,
		Icon:                ptr.NonEmpty(w.Icon),
		ItemTypeDisplayName: ptr.NonEmpty(w.ItemTypeDisplayName),
		TierType:            w.TierType,
		InstanceID:          ptr.NonEmpty(w.InstanceID),
	}
	if w.BucketHash != 0 {
		out.BucketHash = new(w.BucketHash)
	}
	if len(w.TraitPerks) > 0 {
		perks := make([]api.TelemetryTraitPerk, 0, len(w.TraitPerks))
		for _, p := range w.TraitPerks {
			perks = append(perks, api.TelemetryTraitPerk{
				Hash: p.Hash,
				Name: p.Name,
				Icon: ptr.NonEmpty(p.Icon),
			})
		}
		out.TraitPerks = new(perks)
	}
	out.IntrinsicFrame = toAPITelemetryIntrinsic(w.IntrinsicFrame)
	out.WeaponFrame = toAPITelemetryIntrinsic(w.WeaponFrame)
	return out
}

func toAPITelemetryIntrinsic(frame telemetry.IntrinsicFrame) *api.TelemetryIntrinsicFrame {
	if !frame.IsValid() {
		return nil
	}
	return &api.TelemetryIntrinsicFrame{
		Hash: frame.Hash,
		Name: frame.Name,
		Icon: ptr.NonEmpty(frame.Icon),
	}
}

func toAPITelemetryExoticArmorSummary(a telemetry.ExoticArmorSummary) api.TelemetryExoticArmorSummary {
	out := api.TelemetryExoticArmorSummary{
		ItemHash:            a.ItemHash,
		Name:                a.Name,
		Icon:                ptr.NonEmpty(a.Icon),
		BucketHash:          a.BucketHash,
		ItemTypeDisplayName: ptr.NonEmpty(a.ItemTypeDisplayName),
		TierType:            a.TierType,
	}
	if len(a.PerkHashes) > 0 {
		out.PerkHashes = new(slices.Clone(a.PerkHashes))
	}
	return out
}
