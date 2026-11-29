package session

import (
	"context"
	"oneTrick/api"
	"oneTrick/core/inventory"
	"oneTrick/ptr"
	"oneTrick/services/snapshot"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	exoticTierType = 6

	emptyEnhancementSocketHash     = 253922071
	emptyGearTierUpgradeSocketHash = 780815822
	emptyCatalystSocketHash        = 1498917124
	emptyCraftedCatalystSocketHash = 1649663920

	enhancement1PlugHash = 2728416798
	enhancement2PlugHash = 2728416797
	enhancement3PlugHash = 2728416796
)

var (
	enhancedTypeRe            = regexp.MustCompile(`(?i)\benhanced\b`)
	enhancementLevelNameRe    = regexp.MustCompile(`(?i)^enhancement\s+[1-3]\b`)
	tierUpgradeNameRe         = regexp.MustCompile(`(?i)^tier\s+[2-5]\s+upgrade\b`)
	emptyCatalystNameRe       = regexp.MustCompile(`(?i)^empty\s+catalyst\b`)
	catalystRe                = regexp.MustCompile(`(?i)\bcatalyst\b`)
	exoticRefitNameRe         = regexp.MustCompile(`(?i)\brefit$`)
	exoticCatalystMasterworkR = regexp.MustCompile(`(?i)^(?:upgrade\s+|upgraded\s+|exotic\s+)?masterwork(?:ed)?$`)
)

// IsSessionCacheable reports whether a session has settled enough for HTTP ETag / Cache-Control
// caching: it must be complete, have no pending comp finalization, and be past the post-completion
// grace period during which RunTick still polls for late activities and PGCR retries.
func IsSessionCacheable(ses api.Session, now time.Time) bool {
	if ses.Status == nil || *ses.Status != api.SessionComplete {
		return false
	}
	if ShouldFinalizeComp(ses) {
		return false
	}
	if ses.CompletedAt != nil && now.Sub(*ses.CompletedAt) < completedGracePeriod {
		return false
	}
	return true
}

func (s service) GetSessionDetail(ctx context.Context, sessionID string) (SessionDetailResult, error) {
	hydrated, err := s.loadSessionHydration(ctx, sessionID, "sessionService.getSessionDetail")
	if err != nil {
		return SessionDetailResult{}, err
	}

	matches := buildSessionMatches(hydrated.session, hydrated.aggregates, hydrated.participants, hydrated.verifiedByAgg)
	loadouts := buildSessionLoadouts(hydrated.ownerSnapIDs, hydrated.snapshots)
	companionLoadouts := buildSessionCompanionLoadouts(hydrated.companionSnapIDs, hydrated.snapshots)

	return SessionDetailResult{
		Session:           hydrated.session,
		Matches:           matches,
		Loadouts:          loadouts,
		CompanionLoadouts: companionLoadouts,
		Participants:      hydrated.participants,
		Cacheable:         hydrated.cacheable,
	}, nil
}

func buildSessionMatches(
	ses api.Session,
	aggregates []api.Aggregate,
	participants map[string]SessionParticipant,
	verifiedByAgg [][]verifiedCompanionLink,
) []SessionMatch {
	matches := make([]SessionMatch, 0, len(aggregates))
	for i, agg := range aggregates {
		details := agg.ActivityDetails
		match := SessionMatch{
			ID:           agg.ID,
			ActivityID:   agg.ActivityID,
			Period:       details.Period,
			Location:     details.Location,
			Activity:     details.Activity,
			Mode:         ptr.Deref(details.Mode),
			ImageURL:     details.ImageURL,
			ActivityIcon: details.ActivityIcon,
			IsPrivate:    ptr.Deref(details.IsPrivate),
			Companions:   []SessionMatchCompanion{},
		}
		if match.ActivityID == "" {
			match.ActivityID = details.InstanceID
		}
		if details.EstimatedGameMode != nil {
			match.EstimatedGameMode = string(*details.EstimatedGameMode)
		}

		if ownerLink, ok := agg.SnapshotLinks[ses.CharacterID]; ok {
			match.SnapshotID = ptr.Deref(ownerLink.SnapshotID)
			match.ConfidenceLevel = string(ownerLink.ConfidenceLevel)
		}

		if ownerPerf, ok := agg.Performance[ses.CharacterID]; ok {
			match.HasPerformance = true
			match.Kills = statInt(ownerPerf.PlayerStats.Kills)
			match.Deaths = statInt(ownerPerf.PlayerStats.Deaths)
			match.Assists = statInt(ownerPerf.PlayerStats.Assists)
			match.Won = isWin(ownerPerf.PlayerStats)
		}

		if i < len(verifiedByAgg) && len(verifiedByAgg[i]) > 0 {
			companions := make([]SessionMatchCompanion, 0, len(verifiedByAgg[i]))
			for _, cl := range verifiedByAgg[i] {
				if _, ok := participants[cl.characterID]; !ok {
					continue
				}
				comp := SessionMatchCompanion{
					CharacterID: cl.characterID,
					SessionID:   cl.sessionID,
					SnapshotID:  cl.snapshotID,
				}
				if perf, ok := agg.Performance[cl.characterID]; ok {
					comp.HasPerformance = true
					comp.Kills = statInt(perf.PlayerStats.Kills)
					comp.Deaths = statInt(perf.PlayerStats.Deaths)
					comp.Assists = statInt(perf.PlayerStats.Assists)
				}
				companions = append(companions, comp)
			}
			match.Companions = companions
		}

		matches = append(matches, match)
	}

	slices.SortFunc(matches, func(a, b SessionMatch) int {
		if cmp := b.Period.Compare(a.Period); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.ID, b.ID)
	})
	return matches
}

func buildSessionLoadouts(
	ownerSnapIDs []string,
	snapshots map[string]api.CharacterSnapshot,
) map[string]SessionLoadout {
	loadouts := make(map[string]SessionLoadout, len(ownerSnapIDs))
	for _, snapID := range ownerSnapIDs {
		snap, ok := snapshots[snapID]
		if !ok {
			continue
		}
		loadouts[snapID] = projectSessionLoadout(snap)
	}
	return loadouts
}

func buildSessionCompanionLoadouts(
	companionSnapIDs []string,
	snapshots map[string]api.CharacterSnapshot,
) map[string]SessionCompanionLoadout {
	loadouts := make(map[string]SessionCompanionLoadout, len(companionSnapIDs))
	for _, snapID := range companionSnapIDs {
		snap, ok := snapshots[snapID]
		if !ok {
			continue
		}
		loadouts[snapID] = projectCompanionLoadout(snap)
	}
	return loadouts
}

var weaponBucketOrder = [3]string{
	inventory.KineticKey,
	inventory.EnergyKey,
	inventory.PowerKey,
}

func projectSessionLoadout(snap api.CharacterSnapshot) SessionLoadout {
	out := SessionLoadout{
		ID:          snap.ID,
		Name:        snap.Name,
		CharacterID: snap.CharacterID,
		Weapons:     make([]SessionLoadoutWeapon, 0, len(weaponBucketOrder)),
		Stats:       extractClassStats(snap.Stats),
	}

	if snap.Loadout != nil {
		if sub, ok := snap.Loadout[inventory.SubClassKey]; ok {
			out.Subclass = projectSessionSubclass(sub)
		}

		for _, bucketKey := range weaponBucketOrder {
			item, ok := snap.Loadout[bucketKey]
			if !ok {
				continue
			}
			out.Weapons = append(out.Weapons, projectSessionLoadoutWeapon(item))
		}
	}

	return out
}

func projectCompanionLoadout(snap api.CharacterSnapshot) SessionCompanionLoadout {
	out := SessionCompanionLoadout{
		Weapons: make([]SessionWeaponPreview, 0, len(weaponBucketOrder)),
	}

	if snap.Loadout == nil {
		return out
	}

	if sub, ok := snap.Loadout[inventory.SubClassKey]; ok {
		name := firstNonEmpty(sub.ItemProperties.BaseInfo.Name, sub.Name)
		icon := cleanAssetPath(ptr.Deref(sub.ItemProperties.BaseInfo.Icon))
		if name != "" || icon != "" {
			if name == "" {
				name = "Subclass"
			}
			out.Subclass = &SessionSubclassPreview{
				Name: name,
				Icon: icon,
			}
		}
	}

	for _, bucketKey := range weaponBucketOrder {
		item, ok := snap.Loadout[bucketKey]
		if !ok {
			continue
		}
		name := firstNonEmpty(strings.TrimSpace(item.ItemProperties.BaseInfo.Name), firstNonEmpty(strings.TrimSpace(item.Name), "Unknown Weapon"))
		out.Weapons = append(out.Weapons, SessionWeaponPreview{
			ItemHash:          item.ItemHash,
			Name:              name,
			Icon:              resolveItemIcon(item.ItemProperties),
			IsEnhanced:        isEnhancedWeapon(item),
			HasActiveCatalyst: resolveCatalystState(item) == CatalystStateActive,
		})
	}

	return out
}

func projectSessionSubclass(item api.ItemSnapshot) *SessionSubclass {
	base := item.ItemProperties.BaseInfo
	name := firstNonEmpty(strings.TrimSpace(base.Name), strings.TrimSpace(item.Name))
	icon := cleanAssetPath(ptr.Deref(base.Icon))
	itemHash := item.ItemHash
	if itemHash == 0 {
		itemHash = base.ItemHash
	}
	if itemHash == 0 && name == "" && icon == "" {
		return nil
	}

	var superSocket *SessionSocket
	if item.ItemProperties.Sockets != nil {
		superSocket = findSuperSocket(*item.ItemProperties.Sockets)
	}

	return &SessionSubclass{
		ItemHash: itemHash,
		Name:     name,
		Icon:     icon,
		Super:    superSocket,
	}
}

func projectSessionLoadoutWeapon(item api.ItemSnapshot) SessionLoadoutWeapon {
	base := item.ItemProperties.BaseInfo
	bucketHash := base.BucketHash
	if bucketHash == 0 && item.BucketHash != nil {
		bucketHash = *item.BucketHash
	}
	itemHash := item.ItemHash
	if itemHash == 0 {
		itemHash = base.ItemHash
	}
	name := firstNonEmpty(strings.TrimSpace(base.Name), firstNonEmpty(strings.TrimSpace(item.Name), "Unknown Gun"))
	isExotic := isExoticBaseInfo(base)

	var sockets []SessionSocket
	if item.ItemProperties.Sockets != nil {
		sockets = filterDisplayableWeaponSockets(*item.ItemProperties.Sockets, isExotic)
	} else {
		sockets = []SessionSocket{}
	}

	return SessionLoadoutWeapon{
		BucketHash:          bucketHash,
		ItemHash:            itemHash,
		InstanceID:          snapshot.EffectiveInstanceID(item),
		Name:                name,
		Icon:                resolveItemIcon(item.ItemProperties),
		ItemTypeDisplayName: base.ItemTypeDisplayName,
		TierType:            base.TierType,
		TierTypeName:        base.TierTypeName,
		IsEnhanced:          isEnhancedWeapon(item),
		CatalystState:       resolveCatalystState(item),
		Sockets:             sockets,
	}
}

func extractClassStats(stats *map[string]api.ClassStat) []SessionClassStat {
	if stats == nil || len(*stats) == 0 {
		return []SessionClassStat{}
	}
	out := make([]SessionClassStat, 0, len(*stats))
	for _, st := range *stats {
		if st.Name == "" || st.Name == "Power" {
			continue
		}
		out = append(out, SessionClassStat{
			Name:  st.Name,
			Value: int(st.Value),
		})
	}
	slices.SortFunc(out, func(a, b SessionClassStat) int {
		return strings.Compare(a.Name, b.Name)
	})
	return out
}

func resolveItemIcon(props api.ItemProperties) string {
	base := props.BaseInfo
	if base.StyleBasicInfo != nil {
		if icon := cleanAssetPath(ptr.Deref(base.StyleBasicInfo.Icon)); icon != "" {
			return icon
		}
	}
	if props.Sockets != nil {
		for _, sk := range *props.Sockets {
			if !ptr.Deref(sk.IsEnabled) || !ptr.Deref(sk.IsVisible) {
				continue
			}
			icon := cleanAssetPath(ptr.Deref(sk.Icon))
			if icon == "" {
				continue
			}
			socketType := ptr.Deref(sk.ItemTypeDisplayName)
			if strings.Contains(strings.ToLower(socketType), "ornament") ||
				(base.ItemTypeDisplayName != "" && socketType == base.ItemTypeDisplayName) {
				return icon
			}
		}
	}
	return cleanAssetPath(ptr.Deref(base.Icon))
}

func cleanAssetPath(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == bungieAssetBaseURL {
		return ""
	}
	return trimmed
}

func isExoticBaseInfo(base api.BaseItemInfo) bool {
	return base.TierType == exoticTierType || strings.EqualFold(base.TierTypeName, "exotic")
}

func isNonWeaponItem(item api.ItemSnapshot) bool {
	bucketHash := item.ItemProperties.BaseInfo.BucketHash
	if bucketHash == 0 && item.BucketHash != nil {
		bucketHash = *item.BucketHash
	}
	if bucketHash == 0 {
		return false
	}
	return bucketHash == inventory.SubClass || inventory.IsArmorBucket(bucketHash)
}

func isEnhancedSocket(sk api.Socket) bool {
	if !ptr.Deref(sk.IsEnabled) {
		return false
	}
	if sk.PlugHash == emptyEnhancementSocketHash || sk.PlugHash == emptyGearTierUpgradeSocketHash {
		return false
	}
	if enhancedTypeRe.MatchString(ptr.Deref(sk.ItemTypeDisplayName)) ||
		enhancedTypeRe.MatchString(ptr.Deref(sk.ItemTypeTieredDisplayName)) {
		return true
	}
	if sk.PlugHash == enhancement1PlugHash || sk.PlugHash == enhancement2PlugHash || sk.PlugHash == enhancement3PlugHash {
		return true
	}
	name := strings.TrimSpace(sk.Name)
	if name == "" {
		return false
	}
	return enhancementLevelNameRe.MatchString(name) || tierUpgradeNameRe.MatchString(name)
}

func isEmptyCatalystSocket(sk api.Socket) bool {
	if !ptr.Deref(sk.IsEnabled) {
		return false
	}
	if sk.PlugHash == emptyCatalystSocketHash || sk.PlugHash == emptyCraftedCatalystSocketHash {
		return true
	}
	return emptyCatalystNameRe.MatchString(strings.TrimSpace(sk.Name))
}

func isExoticCatalystSocket(sk api.Socket, isExotic bool) bool {
	if !ptr.Deref(sk.IsEnabled) || isEmptyCatalystSocket(sk) {
		return false
	}
	if catalystRe.MatchString(ptr.Deref(sk.ItemTypeDisplayName)) ||
		catalystRe.MatchString(ptr.Deref(sk.ItemTypeTieredDisplayName)) {
		return true
	}
	name := strings.TrimSpace(sk.Name)
	if name == "" {
		return false
	}
	if catalystRe.MatchString(name) {
		return true
	}
	if !isExotic {
		return false
	}
	return exoticCatalystMasterworkR.MatchString(name) || exoticRefitNameRe.MatchString(name)
}

func isEnhancedWeapon(item api.ItemSnapshot) bool {
	if isNonWeaponItem(item) || item.ItemProperties.Sockets == nil {
		return false
	}
	for _, sk := range *item.ItemProperties.Sockets {
		if isEnhancedSocket(sk) {
			return true
		}
	}
	return false
}

func resolveCatalystState(item api.ItemSnapshot) CatalystState {
	if isNonWeaponItem(item) || !isExoticBaseInfo(item.ItemProperties.BaseInfo) || item.ItemProperties.Sockets == nil {
		return CatalystStateNone
	}
	sockets := *item.ItemProperties.Sockets
	hasEmpty := false
	for _, sk := range sockets {
		if isExoticCatalystSocket(sk, true) {
			return CatalystStateActive
		}
		if isEmptyCatalystSocket(sk) {
			hasEmpty = true
		}
	}
	if hasEmpty {
		return CatalystStateEmpty
	}
	return CatalystStateNone
}

func findSuperSocket(sockets []api.Socket) *SessionSocket {
	for _, sk := range sockets {
		if !ptr.Deref(sk.IsVisible) || !ptr.Deref(sk.IsEnabled) {
			continue
		}
		if strings.Contains(strings.ToLower(ptr.Deref(sk.ItemTypeDisplayName)), "super") {
			projected := toSessionSocket(sk)
			return &projected
		}
	}
	return nil
}

func filterDisplayableWeaponSockets(sockets []api.Socket, isExotic bool) []SessionSocket {
	out := make([]SessionSocket, 0, len(sockets))
	for _, sk := range sockets {
		if !ptr.Deref(sk.IsVisible) || !ptr.Deref(sk.IsEnabled) {
			continue
		}
		if isExotic && isExoticCatalystSocket(sk, true) {
			out = append(out, toSessionSocket(sk))
			continue
		}
		displayType := strings.ToLower(ptr.Deref(sk.ItemTypeDisplayName))
		if displayType == "" {
			continue
		}
		if isDisplayableWeaponSocketType(displayType) {
			out = append(out, toSessionSocket(sk))
		}
	}
	return out
}

func isDisplayableWeaponSocketType(lowerDisplayType string) bool {
	return strings.Contains(lowerDisplayType, "intrinsic") ||
		strings.Contains(lowerDisplayType, "barrel") ||
		strings.Contains(lowerDisplayType, "magazine") ||
		strings.Contains(lowerDisplayType, "origin") ||
		strings.Contains(lowerDisplayType, "trait") ||
		strings.Contains(lowerDisplayType, "shader") ||
		strings.Contains(lowerDisplayType, "mod") ||
		strings.Contains(lowerDisplayType, "memento")
}

func toSessionSocket(sk api.Socket) SessionSocket {
	return SessionSocket{
		PlugHash:                  sk.PlugHash,
		IsEnabled:                 ptr.Deref(sk.IsEnabled),
		IsVisible:                 ptr.Deref(sk.IsVisible),
		Name:                      sk.Name,
		Description:               sk.Description,
		Icon:                      cleanAssetPath(ptr.Deref(sk.Icon)),
		ItemTypeDisplayName:       ptr.Deref(sk.ItemTypeDisplayName),
		ItemTypeTieredDisplayName: ptr.Deref(sk.ItemTypeTieredDisplayName),
	}
}
