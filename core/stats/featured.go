package stats

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"oneTrick/core/domain"
	"oneTrick/core/inventory"
	"oneTrick/set"
	"slices"
	"strings"
	"time"

	clog "github.com/Shannor/canonical-logger"
)

const (
	DefaultFeaturedCount         = 5
	featuredAggregateLimit       = 500
	featuredActivityThreshold    = 5
	featuredRecentPoolMultiplier = 5
	featuredRecentUsageCount     = 1
	featuredRotationDaysPerYear  = 365

	featuredClassTitan   = "Titan"
	featuredClassHunter  = "Hunter"
	featuredClassWarlock = "Warlock"
	featuredClassOther   = "Other"

	featuredDefaultCategory = "PvP"
	featuredChoiceFormat    = "Featured %s Choice"
	featuredTopFormat       = "Top %s PvP Loadout of the Day"
	featuredActiveFormat    = "Most Active %s Community Loadout (>%d Games)"
)

var featuredClassRules = [...]struct {
	name           string
	characterToken string
	subclassTokens []string
}{
	{featuredClassTitan, "titan", []string{"striker", "sunbreaker", "sentinel", "behemoth", "berserker"}},
	{featuredClassHunter, "hunter", []string{"gunslinger", "nightstalker", "arcstrider", "revenant", "threadrunner"}},
	{featuredClassWarlock, "warlock", []string{"voidwalker", "dawnblade", "stormcaller", "shadebinder", "broodweaver"}},
}

type FeaturedLoadout struct {
	Snapshot       domain.CharacterSnapshot
	User           domain.User
	Stats          domain.PlayerStats
	UsageCount     int
	FeaturedReason string
}

type snapStats struct {
	aggStatSummary
	GamesCount int
}

func (s *Service) GetFeaturedLoadouts(ctx context.Context, count int, gameMode string) ([]FeaturedLoadout, error) {
	if count <= 0 {
		count = DefaultFeaturedCount
	}
	clog.WithGroupField(ctx, "statsService.getFeaturedLoadouts", "requestedCount", count)

	statsMap := make(map[string]snapStats)
	if s.aggregates != nil {
		aggs, err := s.aggregates.ListByGameMode(ctx, normalizeGameMode(gameMode), featuredAggregateLimit)
		if err != nil {
			clog.WithGroupField(ctx, "statsService.getFeaturedLoadouts", "warning", "failed fetching aggregates for featured loadouts")
		} else {
			for _, agg := range aggs {
				for charID, link := range agg.SnapshotLinks {
					if link.SnapshotID == "" {
						continue
					}
					st := statsMap[link.SnapshotID]
					st.GamesCount++
					if perf, ok := agg.Performance[charID]; ok && perf.PlayerStats.Kills.Present {
						st.Kills += perf.PlayerStats.Kills.IntValue()
						st.Deaths += perf.PlayerStats.Deaths.IntValue()
						st.Assists += perf.PlayerStats.Assists.IntValue()
						if perf.PlayerStats.IsWin() {
							st.Wins++
						}
					}
					statsMap[link.SnapshotID] = st
				}
			}
		}
	}

	type snapCandidate struct {
		stats snapStats
		snap  domain.CharacterSnapshot
		class string
	}

	var candidates []snapCandidate
	usersByID := make(map[string]domain.User)
	requestedUserIDs := set.New[string]()
	loadUsers := func(snaps []domain.CharacterSnapshot) {
		if s.users == nil {
			return
		}
		var ids []string
		for _, snap := range snaps {
			id := strings.TrimSpace(snap.UserID)
			if id != "" && !requestedUserIDs.Contains(id) {
				requestedUserIDs.Add(id)
				ids = append(ids, id)
			}
		}
		if len(ids) == 0 {
			return
		}
		users, err := s.users.FindByLookupIDs(ctx, ids)
		if err != nil {
			clog.WithGroupField(ctx, "statsService.getFeaturedLoadouts", "userLookupError", err.Error())
		}
		maps.Copy(usersByID, users)
	}

	if s.snapshots != nil && len(statsMap) > 0 {
		getActiveSnapshots := func(ids []string) []domain.CharacterSnapshot {
			if len(ids) == 0 {
				return nil
			}
			snaps, err := s.snapshots.GetByIDs(ctx, ids)
			if err != nil {
				return nil
			}
			return filterActiveDomainSnapshots(snaps)
		}

		var primaryIDs, fallbackIDs []string
		for id, st := range statsMap {
			if st.GamesCount > featuredActivityThreshold {
				primaryIDs = append(primaryIDs, id)
			} else {
				fallbackIDs = append(fallbackIDs, id)
			}
		}
		snaps := getActiveSnapshots(primaryIDs)
		if len(snaps) < count {
			snaps = append(snaps, getActiveSnapshots(fallbackIDs)...)
		}
		loadUsers(snaps)
		candidates = make([]snapCandidate, 0, len(snaps))
		for _, snap := range snaps {
			st, ok := statsMap[snap.ID]
			if !ok {
				continue
			}
			var charClass string
			for _, character := range usersByID[strings.TrimSpace(snap.UserID)].Characters {
				if character.ID == snap.CharacterID && character.Class != "" {
					charClass = character.Class
					break
				}
			}
			subclassName := snap.Loadout[inventory.SubClassKey].Details.BaseInfo.Name
			candidates = append(candidates, snapCandidate{
				stats: st,
				snap:  snap,
				class: determineClass(charClass, subclassName),
			})
		}
	}

	// Sort candidates by games count and KD
	slices.SortFunc(candidates, func(a, b snapCandidate) int {
		if a.stats.GamesCount != b.stats.GamesCount {
			return b.stats.GamesCount - a.stats.GamesCount
		}
		kda := getKD(a.stats.Kills, a.stats.Deaths)
		kdb := getKD(b.stats.Kills, b.stats.Deaths)
		if kda < kdb {
			return 1
		}
		if kda > kdb {
			return -1
		}
		return strings.Compare(a.snap.ID, b.snap.ID)
	})

	now := time.Now()
	daySeed := now.YearDay() + now.Year()*featuredRotationDaysPerYear

	// Partition candidates by class for mandatory class representation (Titan, Hunter, Warlock)
	classBuckets := make(map[string][]snapCandidate, len(featuredClassRules)+1)
	for _, c := range candidates {
		classBuckets[c.class] = append(classBuckets[c.class], c)
	}

	// Rotate each class bucket deterministically by daySeed
	rotateBucket := func(bucket []snapCandidate) []snapCandidate {
		if len(bucket) <= 1 {
			return bucket
		}
		offset := daySeed % len(bucket)
		rotated := make([]snapCandidate, len(bucket))
		for i := range rotated {
			rotated[i] = bucket[(i+offset)%len(bucket)]
		}
		return rotated
	}

	for class, bucket := range classBuckets {
		classBuckets[class] = rotateBucket(bucket)
	}

	var featured []FeaturedLoadout
	seenSnapIDs := set.New[string]()
	seenUserIDs := set.New[string]()

	addCandidate := func(cand snapCandidate) bool {
		if seenSnapIDs.Contains(cand.snap.ID) {
			return false
		}
		if cand.snap.UserID != "" && seenUserIDs.Contains(cand.snap.UserID) {
			return false
		}

		seenSnapIDs.Add(cand.snap.ID)
		if cand.snap.UserID != "" {
			seenUserIDs.Add(cand.snap.UserID)
		}

		featured = append(featured, FeaturedLoadout{
			Snapshot:   cand.snap,
			UsageCount: cand.stats.GamesCount,
			Stats:      buildPlayerStats(cand.stats.aggStatSummary, cand.stats.GamesCount),
		})
		return true
	}

	// Prefer one of each class when the requested count allows it.
	for _, rule := range featuredClassRules {
		if len(featured) >= count {
			break
		}
		for _, cand := range classBuckets[rule.name] {
			if addCandidate(cand) {
				break
			}
		}
	}

	// Fill remaining slots from all remaining candidates.
	remainingPool := make([]snapCandidate, 0, len(candidates))
	for _, rule := range featuredClassRules {
		remainingPool = append(remainingPool, classBuckets[rule.name]...)
	}
	remainingPool = append(remainingPool, classBuckets[featuredClassOther]...)
	remainingPool = rotateBucket(remainingPool)

	for _, cand := range remainingPool {
		if len(featured) >= count {
			break
		}
		addCandidate(cand)
	}

	if len(featured) < count && s.snapshots != nil {
		recentSnaps, err := s.snapshots.ListRecent(ctx, count*featuredRecentPoolMultiplier)
		if err == nil {
			if len(recentSnaps) > count {
				offset := daySeed % len(recentSnaps)
				rotated := make([]domain.CharacterSnapshot, len(recentSnaps))
				for i := range recentSnaps {
					rotated[i] = recentSnaps[(i+offset)%len(recentSnaps)]
				}
				recentSnaps = rotated
			}

			fallback := make([]domain.CharacterSnapshot, 0, min(count-len(featured), len(recentSnaps)))
			for _, domainSnap := range recentSnaps {
				if len(featured)+len(fallback) >= count {
					break
				}
				if domainSnap.IsArchived() {
					continue
				}
				if seenSnapIDs.Contains(domainSnap.ID) {
					continue
				}
				if domainSnap.UserID != "" && seenUserIDs.Contains(domainSnap.UserID) {
					continue
				}

				seenSnapIDs.Add(domainSnap.ID)
				if domainSnap.UserID != "" {
					seenUserIDs.Add(domainSnap.UserID)
				}

				fallback = append(fallback, domainSnap)
			}
			loadUsers(fallback)
			for _, snap := range fallback {
				featured = append(featured, FeaturedLoadout{Snapshot: snap, UsageCount: featuredRecentUsageCount})
			}
		}
	}

	// Assign detailed featured reasons
	for i := range featured {
		featured[i].User = usersByID[strings.TrimSpace(featured[i].Snapshot.UserID)]
		subclass := featured[i].Snapshot.Loadout[inventory.SubClassKey].Details.BaseInfo.Name
		classType := cmp.Or(subclass, featuredDefaultCategory)

		reason := fmt.Sprintf(featuredChoiceFormat, classType)
		if i == 0 {
			reason = fmt.Sprintf(featuredTopFormat, classType)
		} else if featured[i].UsageCount > featuredActivityThreshold {
			reason = fmt.Sprintf(featuredActiveFormat, classType, featuredActivityThreshold)
		}
		featured[i].FeaturedReason = reason
	}

	clog.WithGroupFields(ctx, "statsService.getFeaturedLoadouts", clog.Fields{
		"candidateCount": len(candidates),
		"returnedCount":  len(featured),
	})
	return featured, nil
}

func determineClass(charClass string, subclassName string) string {
	c := strings.ToLower(charClass)
	sub := strings.ToLower(subclassName)

	for _, rule := range featuredClassRules {
		if strings.Contains(c, rule.characterToken) {
			return rule.name
		}
		for _, token := range rule.subclassTokens {
			if strings.Contains(sub, token) {
				return rule.name
			}
		}
	}
	return featuredClassOther
}
