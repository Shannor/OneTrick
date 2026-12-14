package session

import (
	"cmp"
	"context"
	"oneTrick/core/domain"
	"slices"

	clog "github.com/Shannor/canonical-logger"
)

func projectMatchWeaponKills(perf domain.Performance) (map[int64]domain.WeaponKillTally, int) {
	if len(perf.Weapons) == 0 && !perf.HasWeaponStats {
		return nil, 0
	}
	out := make(map[int64]domain.WeaponKillTally, len(perf.Weapons))
	unattributed := 0
	for key, weapon := range perf.Weapons {
		counts, hasKills := weapon.KillTally()
		if !hasKills {
			return nil, 0
		}
		hash := weapon.ItemHash(key)
		if hash == 0 {
			unattributed += counts.Kills
			continue
		}
		tally := out[hash]
		tally.Kills += counts.Kills
		tally.PrecisionKills += counts.PrecisionKills
		out[hash] = tally
	}
	return out, unattributed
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
