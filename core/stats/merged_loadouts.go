package stats

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"oneTrick/core/domain"
	"oneTrick/set"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	clog "github.com/Shannor/canonical-logger"
)

var (
	ErrMergedLoadoutsForbidden     = errors.New("only the profile owner can view merged loadouts")
	errMergedLoadoutMatchesMissing = errors.New("merged loadout match reader is not configured")
)

type MergedLoadoutMatch struct {
	SnapshotID         string
	OriginalSnapshotID string
	Period             time.Time
}

type MergedLoadoutMatchReader interface {
	StreamMergedLoadoutMatches(ctx context.Context, characterID string, snapshotIDs []string, visit func(MergedLoadoutMatch)) error
}

// MergedSourceReader reads snapshots whose merge target is one of the supplied IDs.
type MergedSourceReader interface {
	ListMergedInto(ctx context.Context, snapshotIDs []string) ([]domain.CharacterSnapshot, error)
}

type MergedLoadoutsParams struct {
	UserID      string
	CharacterID string
}

type MergedLoadoutSource struct {
	Snapshot                     domain.CharacterSnapshot
	MergedAt                     *time.Time
	SourcePostMergeMatches       int
	SourcePostMergeLastPlayedAt  *time.Time
	PrimaryPostMergeMatches      int
	PrimaryPostMergeLastPlayedAt *time.Time
	OutpacingPrimary             bool
	SourceLifetimeMatches        int
	PrimaryLifetimeMatches       int
	ExoticArmorMatch             bool
	PowerWeaponMatch             bool
	ArmorSetBonusMatch           bool
	StatDiffs                    map[string]int
	WeaponTraits                 WeaponTraitComparison
	ArmorSets                    ArmorSetComparison
	Subclass                     SubclassComparison
}

type MergedLoadoutGroup struct {
	Primary                domain.CharacterSnapshot
	PrimaryLifetimeMatches int
	TotalBoundMatches      int
	HasPostMergeActivity   bool
	HasOutpacingSource     bool
	Sources                []MergedLoadoutSource
}

type MergedLoadoutsResult struct {
	Groups []MergedLoadoutGroup
}

type mergedGroup struct {
	primary domain.CharacterSnapshot
	sources []domain.CharacterSnapshot
}

func (s *Service) WithMergedLoadoutMatches(reader MergedLoadoutMatchReader) *Service {
	s.mergedLoadoutMatches = reader
	return s
}

func (s *Service) WithMergedSourceSnapshots(reader MergedSourceReader) *Service {
	s.mergedSourceSnapshots = reader
	return s
}

func (s *Service) GetMergedSources(ctx context.Context, owner domain.User, snapshotID string) (MergedLoadoutGroup, error) {
	if owner.ID == "" {
		return MergedLoadoutGroup{}, domain.ErrInvalidCredentials
	}
	if strings.TrimSpace(snapshotID) == "" || strings.Contains(snapshotID, "/") {
		return MergedLoadoutGroup{}, domain.ErrSnapshotNotFound
	}
	primary, err := s.snapshots.Get(ctx, snapshotID)
	if err != nil {
		return MergedLoadoutGroup{}, fmt.Errorf("read primary snapshot: %w", err)
	}
	if primary.UserID != owner.ID {
		return MergedLoadoutGroup{}, ErrMergedLoadoutsForbidden
	}
	if primary.IsArchived() {
		return MergedLoadoutGroup{}, domain.ErrSnapshotNotFound
	}
	if !owner.OwnsCharacter(primary.CharacterID) {
		return MergedLoadoutGroup{}, domain.ErrDestinyCharacterNotFound
	}

	const logGroup = "statsService.getMergedSources"
	clog.Group(ctx, logGroup).Fields(clog.Fields{
		"userId": owner.ID, "characterId": primary.CharacterID, "snapshotId": snapshotID,
	})

	sources, err := s.readMergedSources(ctx, primary)
	if err != nil {
		return MergedLoadoutGroup{}, fmt.Errorf("read merged source snapshots: %w", err)
	}
	groups, err := s.buildMergedLoadoutGroups(ctx, primary.CharacterID, []mergedGroup{{primary: primary, sources: sources}}, logGroup)
	if err != nil {
		return MergedLoadoutGroup{}, err
	}
	return groups[0], nil
}

func (s *Service) readMergedSources(ctx context.Context, primary domain.CharacterSnapshot) ([]domain.CharacterSnapshot, error) {
	if s.mergedSourceSnapshots == nil {
		return nil, errors.New("merged source snapshot reader is not configured")
	}
	var sources []domain.CharacterSnapshot
	seen := set.FromSlice([]string{primary.ID})
	for targets := []string{primary.ID}; len(targets) > 0; {
		children, err := s.mergedSourceSnapshots.ListMergedInto(ctx, targets)
		if err != nil {
			return nil, err
		}
		targets = make([]string, 0, len(children))
		for _, child := range children {
			if child.ID == "" || seen.Contains(child.ID) || !child.IsArchived() ||
				child.UserID != primary.UserID || child.CharacterID != primary.CharacterID {
				continue
			}
			seen.Add(child.ID)
			sources = append(sources, child)
			targets = append(targets, child.ID)
		}
	}
	return sources, nil
}

func (s *Service) GetMergedLoadouts(
	ctx context.Context,
	owner domain.User,
	params MergedLoadoutsParams,
) (MergedLoadoutsResult, error) {
	if owner.ID == "" || owner.ID != params.UserID {
		return MergedLoadoutsResult{}, ErrMergedLoadoutsForbidden
	}
	characterID, err := strconv.ParseUint(params.CharacterID, 10, 64)
	if err != nil || characterID == 0 {
		return MergedLoadoutsResult{}, ErrCharacterIDRequired
	}
	if !owner.OwnsCharacter(params.CharacterID) {
		return MergedLoadoutsResult{}, domain.ErrDestinyCharacterNotFound
	}

	const logGroup = "statsService.getMergedLoadouts"
	log := clog.Group(ctx, logGroup)
	log.Fields(clog.Fields{
		"userId":      params.UserID,
		"characterId": params.CharacterID,
	})

	snapshots, err := s.snapshots.ListByCharacter(ctx, owner.ID, params.CharacterID)
	if err != nil {
		return MergedLoadoutsResult{}, fmt.Errorf("list character snapshots: %w", err)
	}

	resolved := resolveMergedGroups(snapshots)
	if len(resolved) == 0 {
		log.Fields(clog.Fields{"groupCount": 0, "sourceCount": 0})
		return MergedLoadoutsResult{Groups: []MergedLoadoutGroup{}}, nil
	}
	groups, err := s.buildMergedLoadoutGroups(ctx, params.CharacterID, resolved, logGroup)
	if err != nil {
		return MergedLoadoutsResult{}, err
	}
	return MergedLoadoutsResult{Groups: groups}, nil
}

func (s *Service) buildMergedLoadoutGroups(
	ctx context.Context, characterID string, resolved []mergedGroup, logGroup string,
) ([]MergedLoadoutGroup, error) {
	if s.mergedLoadoutMatches == nil {
		return nil, errMergedLoadoutMatchesMissing
	}

	relevantIDs := make([]string, 0, len(resolved)*2)
	allSnaps := make([]domain.CharacterSnapshot, 0, len(resolved)*2)
	for _, g := range resolved {
		relevantIDs = append(relevantIDs, g.primary.ID)
		allSnaps = append(allSnaps, g.primary)
		for _, src := range g.sources {
			relevantIDs = append(relevantIDs, src.ID)
			allSnaps = append(allSnaps, src)
		}
	}

	groups := make([]MergedLoadoutGroup, len(resolved))
	primaryIdxByID := make(map[string]int, len(resolved))
	type sourceLoc struct {
		groupIdx  int
		sourceIdx int
	}
	sourceLocByID := make(map[string]sourceLoc, len(allSnaps)-len(resolved))
	for gi, g := range resolved {
		primaryIdxByID[g.primary.ID] = gi
		sources := make([]MergedLoadoutSource, len(g.sources))
		for si, src := range g.sources {
			var mergedAt *time.Time
			if src.MergedAt != nil && !src.MergedAt.IsZero() {
				mergedAt = new(*src.MergedAt)
			}
			sources[si] = MergedLoadoutSource{
				Snapshot: src,
				MergedAt: mergedAt,
			}
			sourceLocByID[src.ID] = sourceLoc{groupIdx: gi, sourceIdx: si}
		}
		groups[gi] = MergedLoadoutGroup{
			Primary: g.primary,
			Sources: sources,
		}
	}

	type mergeCutoff struct {
		at        time.Time
		sourceIdx int
	}
	type groupDirectTracker struct {
		cutoffs      []mergeCutoff
		bucketCounts []int
		latestDirect time.Time
	}
	sourceLastPlayed := make([][]time.Time, len(groups))
	directTrackers := make([]groupDirectTracker, len(groups))
	for gi := range groups {
		sources := groups[gi].Sources
		sourceLastPlayed[gi] = make([]time.Time, len(sources))
		cutoffs := make([]mergeCutoff, 0, len(sources))
		for si := range sources {
			if sources[si].MergedAt != nil {
				cutoffs = append(cutoffs, mergeCutoff{at: *sources[si].MergedAt, sourceIdx: si})
			}
		}
		slices.SortFunc(cutoffs, func(a, b mergeCutoff) int {
			return a.at.Compare(b.at)
		})
		directTrackers[gi] = groupDirectTracker{
			cutoffs:      cutoffs,
			bucketCounts: make([]int, len(cutoffs)),
		}
	}

	matchedCount := 0
	err := s.mergedLoadoutMatches.StreamMergedLoadoutMatches(ctx, characterID, relevantIDs, func(match MergedLoadoutMatch) {
		if match.SnapshotID == "" {
			return
		}
		if gi, ok := primaryIdxByID[match.SnapshotID]; ok {
			matchedCount++
			group := &groups[gi]
			group.TotalBoundMatches++
			origID := match.OriginalSnapshotID
			if origID == "" || origID == group.Primary.ID {
				group.PrimaryLifetimeMatches++
				// Only matches with an empty originalSnapshotId count as direct post-merge primary plays.
				if origID == "" && !match.Period.IsZero() {
					tracker := &directTrackers[gi]
					if match.Period.After(tracker.latestDirect) {
						tracker.latestDirect = match.Period
					}
					idx := sort.Search(len(tracker.cutoffs), func(i int) bool {
						return tracker.cutoffs[i].at.After(match.Period)
					}) - 1
					if idx >= 0 {
						tracker.bucketCounts[idx]++
					}
				}
				return
			}
			if loc, isSource := sourceLocByID[origID]; isSource && loc.groupIdx == gi {
				src := &group.Sources[loc.sourceIdx]
				src.SourceLifetimeMatches++
				if src.MergedAt != nil && !match.Period.IsZero() && !match.Period.Before(*src.MergedAt) {
					src.SourcePostMergeMatches++
					if match.Period.After(sourceLastPlayed[gi][loc.sourceIdx]) {
						sourceLastPlayed[gi][loc.sourceIdx] = match.Period
					}
				}
			}
			return
		}
		if loc, isSource := sourceLocByID[match.SnapshotID]; isSource {
			if match.OriginalSnapshotID == "" || match.OriginalSnapshotID == match.SnapshotID {
				matchedCount++
				groups[loc.groupIdx].Sources[loc.sourceIdx].SourceLifetimeMatches++
			} else if origLoc, isOrigSource := sourceLocByID[match.OriginalSnapshotID]; isOrigSource && origLoc.groupIdx == loc.groupIdx {
				// Partial chained rebind (A -> B -> C where B -> C rebind hasn't landed): credit A's lifetime total only.
				matchedCount++
				groups[origLoc.groupIdx].Sources[origLoc.sourceIdx].SourceLifetimeMatches++
			}
		}
	})
	if err != nil {
		return nil, fmt.Errorf("read merged loadout matches: %w", err)
	}

	var simOpts SimilarityOptions
	if len(allSnaps) > len(resolved) {
		simOpts = s.resolveSimilarityOptions(ctx, &allSnaps[0], allSnaps[1:], logGroup, false)
	}

	totalSources := 0
	for gi := range groups {
		group := &groups[gi]
		tracker := directTrackers[gi]
		running := 0
		for k := len(tracker.cutoffs) - 1; k >= 0; k-- {
			running += tracker.bucketCounts[k]
			if running > 0 {
				si := tracker.cutoffs[k].sourceIdx
				group.Sources[si].PrimaryPostMergeMatches = running
				group.Sources[si].PrimaryPostMergeLastPlayedAt = new(tracker.latestDirect)
			}
		}
		for si := range group.Sources {
			totalSources++
			src := &group.Sources[si]
			src.PrimaryLifetimeMatches = group.PrimaryLifetimeMatches
			if !sourceLastPlayed[gi][si].IsZero() {
				src.SourcePostMergeLastPlayedAt = new(sourceLastPlayed[gi][si])
			}
			src.OutpacingPrimary = src.SourcePostMergeMatches > src.PrimaryPostMergeMatches && src.SourcePostMergeMatches > 0
			if src.SourcePostMergeMatches > 0 {
				group.HasPostMergeActivity = true
			}
			if src.OutpacingPrimary {
				group.HasOutpacingSource = true
			}

			cmpResult := CompareSimilarLoadoutWithOptions(&group.Primary, &src.Snapshot, simOpts)
			src.ExoticArmorMatch = cmpResult.ExoticArmorMatch
			src.PowerWeaponMatch = cmpResult.PowerWeaponMatch
			src.ArmorSetBonusMatch = cmpResult.ArmorSetBonusMatch
			src.StatDiffs = cmpResult.StatDiffs
			src.WeaponTraits = cmpResult.WeaponTraits
			src.ArmorSets = cmpResult.ArmorSets
			src.Subclass = cmpResult.Subclass
		}
		slices.SortFunc(group.Sources, compareMergedLoadoutSources)
	}

	slices.SortFunc(groups, compareMergedLoadoutGroups)
	clog.Group(ctx, logGroup).Fields(clog.Fields{
		"groupCount":   len(groups),
		"sourceCount":  totalSources,
		"matchedCount": matchedCount,
	})
	return groups, nil
}

func countMergedGroups(snapshots []domain.CharacterSnapshot) int {
	return len(resolveMergedGroups(snapshots))
}

func resolveMergedGroups(snapshots []domain.CharacterSnapshot) []mergedGroup {
	if len(snapshots) == 0 {
		return nil
	}
	byID := make(map[string]domain.CharacterSnapshot, len(snapshots))
	for _, snap := range snapshots {
		if snap.ID != "" {
			byID[snap.ID] = snap
		}
	}

	sourcesByPrimary := make(map[string]*set.OrderedSet[string])
	addSource := func(primaryID, sourceID string) {
		ordered := sourcesByPrimary[primaryID]
		if ordered == nil {
			ordered = set.NewOrdered[string]()
			sourcesByPrimary[primaryID] = ordered
		}
		ordered.Add(sourceID)
	}

	for _, snap := range snapshots {
		if snap.ID == "" || snap.IsArchived() {
			continue
		}
		for _, srcID := range snap.MergedFromIDs {
			src, ok := byID[srcID]
			if !ok || src.ID == snap.ID || !src.IsArchived() {
				continue
			}
			if resolveRootPrimaryID(src, byID) == snap.ID {
				addSource(snap.ID, src.ID)
			}
		}
	}

	for _, snap := range snapshots {
		if snap.ID == "" || !snap.IsArchived() {
			continue
		}
		rootID := resolveRootPrimaryID(snap, byID)
		if rootID == "" || rootID == snap.ID {
			continue
		}
		addSource(rootID, snap.ID)
	}

	if len(sourcesByPrimary) == 0 {
		return nil
	}

	groups := make([]mergedGroup, 0, len(sourcesByPrimary))
	for _, snap := range snapshots {
		if snap.ID == "" || snap.IsArchived() {
			continue
		}
		ordered := sourcesByPrimary[snap.ID]
		if ordered == nil || ordered.Size() == 0 {
			continue
		}
		sourceIDs := ordered.ToSlice()
		sources := make([]domain.CharacterSnapshot, 0, len(sourceIDs))
		for _, srcID := range sourceIDs {
			if src, ok := byID[srcID]; ok {
				sources = append(sources, src)
			}
		}
		if len(sources) == 0 {
			continue
		}
		groups = append(groups, mergedGroup{
			primary: snap,
			sources: sources,
		})
	}
	return groups
}

func resolveRootPrimaryID(snap domain.CharacterSnapshot, byID map[string]domain.CharacterSnapshot) string {
	current := snap
	visited := set.New[string]()
	for current.IsArchived() {
		if visited.Contains(current.ID) {
			return ""
		}
		visited.Add(current.ID)
		next, ok := byID[current.MergedIntoID]
		if !ok {
			return ""
		}
		current = next
	}
	return current.ID
}

func compareOptionalTimeDesc(a, b *time.Time) int {
	aValid := a != nil && !a.IsZero()
	bValid := b != nil && !b.IsZero()
	if aValid != bValid {
		if aValid {
			return -1
		}
		return 1
	}
	if !aValid {
		return 0
	}
	return b.Compare(*a)
}

func compareMergedLoadoutSources(a, b MergedLoadoutSource) int {
	if a.OutpacingPrimary != b.OutpacingPrimary {
		if a.OutpacingPrimary {
			return -1
		}
		return 1
	}
	if a.SourcePostMergeMatches != b.SourcePostMergeMatches {
		return cmp.Compare(b.SourcePostMergeMatches, a.SourcePostMergeMatches)
	}
	if cmpTime := compareOptionalTimeDesc(a.MergedAt, b.MergedAt); cmpTime != 0 {
		return cmpTime
	}
	if cmpCreated := b.Snapshot.CreatedAt.Compare(a.Snapshot.CreatedAt); cmpCreated != 0 {
		return cmpCreated
	}
	return strings.Compare(a.Snapshot.ID, b.Snapshot.ID)
}

func latestGroupActivity(g MergedLoadoutGroup) *time.Time {
	var latest *time.Time
	for i := range g.Sources {
		if t := g.Sources[i].SourcePostMergeLastPlayedAt; t != nil && !t.IsZero() {
			if latest == nil || t.After(*latest) {
				latest = t
			}
		}
	}
	if latest != nil {
		return latest
	}
	for i := range g.Sources {
		if t := g.Sources[i].MergedAt; t != nil && !t.IsZero() {
			if latest == nil || t.After(*latest) {
				latest = t
			}
		}
	}
	return latest
}

func compareMergedLoadoutGroups(a, b MergedLoadoutGroup) int {
	if a.HasOutpacingSource != b.HasOutpacingSource {
		if a.HasOutpacingSource {
			return -1
		}
		return 1
	}
	if a.HasPostMergeActivity != b.HasPostMergeActivity {
		if a.HasPostMergeActivity {
			return -1
		}
		return 1
	}
	if cmpTime := compareOptionalTimeDesc(latestGroupActivity(a), latestGroupActivity(b)); cmpTime != 0 {
		return cmpTime
	}
	if cmpCreated := b.Primary.CreatedAt.Compare(a.Primary.CreatedAt); cmpCreated != 0 {
		return cmpCreated
	}
	return strings.Compare(a.Primary.ID, b.Primary.ID)
}
