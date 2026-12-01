// Package activity provides DRIVEN adapters (called by core/activity via its outbound ports).
//
// WARNING — TEMPORARY ANTI-CORRUPTION BRIDGE (INTENTIONAL TRANSITIONAL ANTI-PATTERN):
//
// In standard Hexagonal Architecture, driven adapters are organized by infrastructure
// (adapters/driven/firestore, adapters/driven/bungie, adapters/driven/cache) and talk
// directly to external systems rather than wrapping sibling application services.
//
// This package intentionally wraps legacy services/snapshot
// ONLY so core/activity can stay strictly isolated from api.*,
// clients/bungie.*, firestore, and legacy services/* while the rest of the codebase
// migrates incrementally.
//
// Migration & Removal Checklist (delete each adapter as its backing domain migrates):
//  1. [DONE in OT-24] CarnageReportGateway & ManifestLookup moved permanently into
//     adapters/driven/bungie and adapters/driven/cache.
//  2. [DONE in OT-28] AggregateReader moved permanently into adapters/driven/firestore.AggregateStore.
//  3. NewSnapshotReader: move into adapters/driven/firestore once services/snapshot migrates.
//  4. [DONE in OT-26] UserLookup moved permanently into adapters/driven/firestore.UserStore.
//  5. Delete this entire package once all backing domains have migrated.
package activity

import (
	"context"
	"oneTrick/api"
	coreactivity "oneTrick/core/activity"
	"oneTrick/ptr"
	"oneTrick/services/snapshot"
)

type snapshotReaderAdapter struct {
	svc snapshot.Service
}

func NewSnapshotReader(svc snapshot.Service) coreactivity.SnapshotReader {
	return snapshotReaderAdapter{svc: svc}
}

func (s snapshotReaderAdapter) GetByIDs(ctx context.Context, snapshotIDs []string) ([]coreactivity.CharacterSnapshot, error) {
	if len(snapshotIDs) == 0 {
		return []coreactivity.CharacterSnapshot{}, nil
	}
	snaps, err := s.svc.GetByIDs(ctx, snapshotIDs)
	if err != nil {
		return nil, err
	}
	out := make([]coreactivity.CharacterSnapshot, 0, len(snaps))
	for _, snap := range snaps {
		out = append(out, toCoreSnapshot(snap))
	}
	return out, nil
}

func toCoreSnapshot(snap api.CharacterSnapshot) coreactivity.CharacterSnapshot {
	out := coreactivity.CharacterSnapshot{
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
		out.MergedFromIDs = *snap.MergedFromIDs
	}
	if snap.Stats != nil {
		stats := make(map[string]coreactivity.ClassStat, len(*snap.Stats))
		for k, st := range *snap.Stats {
			stats[k] = coreactivity.ClassStat{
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
		loadout := make(map[string]coreactivity.ItemSnapshot, len(snap.Loadout))
		for k, item := range snap.Loadout {
			loadout[k] = coreactivity.ItemSnapshot{
				InstanceID: item.InstanceID,
				Name:       item.Name,
				ItemHash:   item.ItemHash,
				BucketHash: item.BucketHash,
				Details:    toCoreItemProperties(item.ItemProperties),
			}
		}
		out.Loadout = loadout
	}
	if snap.ArmorSetBonuses != nil {
		bonuses := make([]coreactivity.ArmorSetBonus, 0, len(*snap.ArmorSetBonuses))
		for _, b := range *snap.ArmorSetBonuses {
			perks := make([]coreactivity.ArmorSetBonusPerk, 0, len(b.ActivePerks))
			for _, p := range b.ActivePerks {
				perks = append(perks, coreactivity.ArmorSetBonusPerk{
					RequiredSetCount: p.RequiredSetCount,
					Hash:             p.Hash,
					Name:             p.Name,
					Description:      ptr.Deref(p.Description),
					IconPath:         ptr.Deref(p.IconPath),
				})
			}
			bonuses = append(bonuses, coreactivity.ArmorSetBonus{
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

func toCoreItemProperties(p api.ItemProperties) coreactivity.ItemProperties {
	perks := make([]coreactivity.Perk, 0, len(p.Perks))
	for _, pk := range p.Perks {
		perks = append(perks, coreactivity.Perk{
			Name:        pk.Name,
			Description: ptr.Deref(pk.Description),
			Hash:        pk.Hash,
			IconPath:    ptr.Deref(pk.IconPath),
		})
	}
	stats := make(map[string]coreactivity.GunStat, len(p.Stats))
	for k, st := range p.Stats {
		stats[k] = coreactivity.GunStat{
			Hash:        st.Hash,
			Value:       st.Value,
			Name:        st.Name,
			Description: st.Description,
		}
	}
	out := coreactivity.ItemProperties{
		CharacterID: ptr.Deref(p.CharacterId),
		BaseInfo:    toCoreBaseItemInfo(p.BaseInfo),
		Perks:       perks,
		Stats:       stats,
	}
	if p.Sockets != nil {
		out.HasSockets = true
		sockets := make([]coreactivity.Socket, 0, len(*p.Sockets))
		for _, sk := range *p.Sockets {
			sockets = append(sockets, coreactivity.Socket{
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

func toCoreBaseItemInfo(b api.BaseItemInfo) coreactivity.BaseItemInfo {
	out := coreactivity.BaseItemInfo{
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
		style := toCoreBaseItemInfo(*b.StyleBasicInfo)
		out.StyleBasicInfo = &style
	}
	if b.Damage != nil {
		out.Damage = &coreactivity.DamageInfo{
			DamageType:      b.Damage.DamageType,
			DamageIcon:      b.Damage.DamageIcon,
			TransparentIcon: b.Damage.TransparentIcon,
			Color: coreactivity.Color{
				Red:   b.Damage.Color.Red,
				Green: b.Damage.Color.Green,
				Blue:  b.Damage.Color.Blue,
				Alpha: b.Damage.Color.Alpha,
			},
		}
	}
	return out
}
