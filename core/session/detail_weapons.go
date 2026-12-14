package session

import (
	"cmp"
	"context"
	"oneTrick/core/domain"
	"slices"

	clog "github.com/Shannor/canonical-logger"
)

func projectMatchWeaponKills(weapons map[string]domain.WeaponMetrics) map[int64]domain.WeaponKillTally {
	out := make(map[int64]domain.WeaponKillTally, len(weapons))
	for key, weapon := range weapons {
		hash := weapon.ItemHash(key)
		if hash == 0 {
			continue
		}
		tally := out[hash]
		counts := weapon.KillTally()
		tally.Kills += counts.Kills
		tally.PrecisionKills += counts.PrecisionKills
		out[hash] = tally
	}
	return out
}

func (s *service) resolveSessionWeaponMetadata(ctx context.Context, aggregates []domain.Aggregate, ownerID, logGroup string) map[int64]SessionWeaponMetadata {
	metadata := make(map[int64]SessionWeaponMetadata)
	for _, agg := range aggregates {
		for key, weapon := range agg.Performance[ownerID].Weapons {
			hash := weapon.ItemHash(key)
			if hash == 0 {
				continue
			}
			var base domain.BaseItemInfo
			if weapon.Properties != nil {
				stored := weapon.Properties.BaseInfo
				if stored.ItemHash == 0 || stored.ItemHash == hash {
					base = stored
				}
			}
			m := metadata[hash]
			metadata[hash] = SessionWeaponMetadata{
				Name:                cmp.Or(m.Name, weapon.Display.Name, base.Name),
				Icon:                cmp.Or(m.Icon, weapon.Display.Icon, base.IconPath()),
				ItemTypeDisplayName: cmp.Or(m.ItemTypeDisplayName, weapon.ItemTypeDisplayName, base.ItemTypeDisplayName),
				TierType:            cmp.Or(m.TierType, base.TierType),
			}
		}
	}

	missing := make([]int64, 0, len(metadata))
	for hash, m := range metadata {
		if m.Name == "" || m.Icon == "" || m.ItemTypeDisplayName == "" || m.TierType == 0 {
			missing = append(missing, hash)
		}
	}
	var items map[int64]domain.ItemManifest
	if len(missing) > 0 && s.manifests != nil {
		slices.Sort(missing)
		var err error
		items, err = s.manifests.GetItemsByIDs(ctx, missing)
		if err != nil {
			clog.WithGroupField(ctx, logGroup, "weaponMetadataLookupError", err.Error())
		}
	}
	for hash, m := range metadata {
		def := items[hash]
		m.Name = cmp.Or(def.Name, m.Name, fallbackWeaponName)
		m.Icon = (domain.WeaponDisplay{Icon: cmp.Or(def.IconURL, m.Icon)}).IconURL()
		m.ItemTypeDisplayName = cmp.Or(def.ItemTypeDisplayName, m.ItemTypeDisplayName)
		m.TierType = cmp.Or(def.TierType, m.TierType)
		metadata[hash] = m
	}
	return metadata
}
