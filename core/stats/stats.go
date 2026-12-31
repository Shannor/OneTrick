package stats

import (
	"cmp"
	"context"
	"errors"
	"oneTrick/core/domain"
	"oneTrick/core/gamemode"
	"slices"
	"strconv"
	"strings"

	clog "github.com/Shannor/canonical-logger"
	"golang.org/x/sync/errgroup"
)

const (
	DefaultSnapshotPageSize = 10
	minimumRankedBatchSize  = 10
	ratioDisplayPrecision   = 2

	SortCreatedAt     = "created_at"
	SortDescending    = "desc"
	SortAscending     = "asc"
	sortWinRate       = "win_rate"
	sortKDRatio       = "kd_ratio"
	sortMatchesPlayed = "matches_played"
)

var (
	ErrCharacterIDRequired        = errors.New("characterID is required")
	ErrLibraryManifestUnavailable = errors.New("loadout gear metadata is temporarily unavailable")
	errStatsStoreMissing          = errors.New("stats store is not configured")
)

type SnapshotsWithMetricsParams struct {
	UserID                   string
	CharacterID              string
	GameMode                 string
	MinimumGames             int
	IncludeZeroMatchLoadouts bool
	SortBy                   string
	SortDir                  string
	Search                   string
	Gear                     SnapshotGearFilters
	IncludeStats             bool
	FocusedOnly              bool
	FocusedFirst             bool
	Count                    int
	Offset                   int
}

type SnapshotsWithMetricsResult struct {
	Items                []domain.CharacterSnapshot
	Stats                map[string]domain.PlayerStats
	Counts               map[string]int
	SimilarCounts        map[string]int
	TotalCount           int
	UnfilteredTotalCount int
	MergedGroupCount     int
	Facets               SnapshotLibraryFacets
}

// Queries is the driving port for snapshot and loadout statistics.
type Queries interface {
	GetBestPerformingLoadouts(ctx context.Context, characterID, gameMode string, limit, minimumGames int) ([]domain.CharacterSnapshot, map[string]domain.PlayerStats, map[string]int, error)
	GetFeaturedLoadouts(ctx context.Context, count int, gameMode string) ([]FeaturedLoadout, error)
	GetSnapshotsWithMetrics(ctx context.Context, params SnapshotsWithMetricsParams) (SnapshotsWithMetricsResult, error)
	GetSimilarSnapshots(ctx context.Context, params SimilarSnapshotsParams) (domain.CharacterSnapshot, []SimilarSnapshot, map[string]domain.PlayerStats, map[string]int, error)
	GetLoadoutComparison(ctx context.Context, owner domain.User, params LoadoutComparisonParams) (LoadoutComparison, error)
	GetMergedLoadouts(ctx context.Context, owner domain.User, params MergedLoadoutsParams) (MergedLoadoutsResult, error)
	GetMergedSources(ctx context.Context, owner domain.User, snapshotID string) (MergedLoadoutGroup, error)
	GetSnapshotSessions(ctx context.Context, params LoadoutSessionsParams) (LoadoutSessionsResult, error)
}

type ItemManifestReader interface {
	GetItemsByIDs(ctx context.Context, ids []int64) (map[int64]domain.ItemManifest, error)
}

type EquipableItemSetReader interface {
	GetEquipableItemSets(ctx context.Context) (map[int64]domain.EquipableItemSetManifest, error)
}

type PerkManifestReader interface {
	GetPerksByIDs(ctx context.Context, ids []int64) (map[int64]domain.PerkManifest, error)
}

type AggregateReader interface {
	ListByGameMode(ctx context.Context, gameMode string, limit int) ([]domain.Aggregate, error)
}

type SnapshotReader interface {
	Get(ctx context.Context, snapshotID string) (domain.CharacterSnapshot, error)
	GetByIDs(ctx context.Context, snapshotIDs []string) ([]domain.CharacterSnapshot, error)
	ListByCharacter(ctx context.Context, userID, characterID string) ([]domain.CharacterSnapshot, error)
	ListRecent(ctx context.Context, limit int) ([]domain.CharacterSnapshot, error)
	// ListMergedInto reads snapshots whose merge target is one of the supplied IDs.
	ListMergedInto(ctx context.Context, snapshotIDs []string) ([]domain.CharacterSnapshot, error)
}

type UserReader interface {
	FindByLookupIDs(ctx context.Context, lookupIDs []string) (map[string]domain.User, error)
}

type Service struct {
	store                Store
	aggregates           AggregateReader
	snapshots            SnapshotReader
	users                UserReader
	itemManifest         ItemManifestReader
	equipableItemSets    EquipableItemSetReader
	perkManifest         PerkManifestReader
	sessionMatches       SnapshotSessionMatchReader
	sessions             SessionBatchReader
	mergedLoadoutMatches MergedLoadoutMatchReader
	enableSimilarityV2   bool
}

func NewService(store Store, aggregates AggregateReader, snapshots SnapshotReader, users UserReader, itemManifest ItemManifestReader) *Service {
	return &Service{
		store:        store,
		aggregates:   aggregates,
		snapshots:    snapshots,
		users:        users,
		itemManifest: itemManifest,
	}
}

func (s *Service) WithSimilarityV2(enabled bool) *Service {
	s.enableSimilarityV2 = enabled
	return s
}

func (s *Service) WithArmorSetManifest(sets EquipableItemSetReader, perks PerkManifestReader) *Service {
	s.equipableItemSets = sets
	s.perkManifest = perks
	return s
}

type aggStatSummary struct {
	Kills   int
	Deaths  int
	Assists int
	Wins    int
}

func summarizeCharacterMatchStats(matches []CharacterMatchStat) (map[string]aggStatSummary, map[string]int) {
	stats := make(map[string]aggStatSummary)
	counts := make(map[string]int)
	for _, match := range matches {
		if match.SnapshotID == "" {
			continue
		}
		st := stats[match.SnapshotID]
		st.Kills += match.Kills
		st.Deaths += match.Deaths
		st.Assists += match.Assists
		if match.Won {
			st.Wins++
		}
		stats[match.SnapshotID] = st
		counts[match.SnapshotID]++
	}
	return stats, counts
}

func buildPlayerStats(st aggStatSummary, count int) domain.PlayerStats {
	countStat := func(value int) domain.StatValuePair {
		return domain.StatValuePair{Value: float64(value), DisplayValue: strconv.Itoa(value), Present: true}
	}
	ratioStat := func(value float64) domain.StatValuePair {
		return domain.StatValuePair{Value: value, DisplayValue: strconv.FormatFloat(value, 'f', ratioDisplayPrecision, 64), Present: true}
	}
	return domain.PlayerStats{
		Assists:  countStat(st.Assists),
		Deaths:   countStat(st.Deaths),
		Kills:    countStat(st.Kills),
		KD:       ratioStat(getKD(st.Kills, st.Deaths)),
		KDA:      ratioStat(getKDA(st.Kills, st.Deaths, st.Assists)),
		Standing: ratioStat(getKD(st.Wins, count)),
	}
}

func buildPageSimilarCounts(snapshots []domain.CharacterSnapshot, allSimilarCounts map[string]int) map[string]int {
	simMap := make(map[string]int)
	for _, snap := range snapshots {
		if c := allSimilarCounts[snap.ID]; c > 0 {
			simMap[snap.ID] = c
		}
	}
	return simMap
}

func normalizeGameMode(gameMode string) string {
	if gameMode == gamemode.All {
		return ""
	}
	return gameMode
}

func hasGameModeFilter(gameMode string) bool {
	return normalizeGameMode(gameMode) != ""
}

func filterActiveDomainSnapshots(snaps []domain.CharacterSnapshot) []domain.CharacterSnapshot {
	out := make([]domain.CharacterSnapshot, 0, len(snaps))
	for _, snap := range snaps {
		if !snap.IsArchived() {
			out = append(out, snap)
		}
	}
	return out
}

func filterSnapshotsByGameModeAndMinGames(allSnapshots []domain.CharacterSnapshot, counts map[string]int, gameMode string, minimumGames int) []domain.CharacterSnapshot {
	gameModeActive := hasGameModeFilter(gameMode)
	filtered := make([]domain.CharacterSnapshot, 0, len(allSnapshots))
	for _, snap := range allSnapshots {
		if snap.IsArchived() {
			continue
		}
		matchCount := counts[snap.ID]
		if gameModeActive && matchCount == 0 {
			continue
		}
		if minimumGames > 0 && matchCount < minimumGames {
			continue
		}
		filtered = append(filtered, snap)
	}
	return filtered
}

func paginateSlice[T any](snapshots []T, count int, offset int) []T {
	if offset > 0 {
		if offset >= len(snapshots) {
			return []T{}
		}
		snapshots = snapshots[offset:]
	}
	limit := DefaultSnapshotPageSize
	if count > 0 {
		limit = count
	}
	if limit < len(snapshots) {
		snapshots = snapshots[:limit]
	}
	return snapshots
}

func filterSnapshotsByFocus(snaps []domain.CharacterSnapshot, focusedOnly bool) []domain.CharacterSnapshot {
	if !focusedOnly {
		return snaps
	}
	filtered := make([]domain.CharacterSnapshot, 0, len(snaps))
	for _, snap := range snaps {
		if snap.IsActiveFocus() {
			filtered = append(filtered, snap)
		}
	}
	return filtered
}

func compareFocusOrder(a, b domain.CharacterSnapshot, focusedFirst bool) int {
	if !focusedFirst || a.IsActiveFocus() == b.IsActiveFocus() {
		return 0
	}
	if a.IsActiveFocus() {
		return -1
	}
	return 1
}

func (s *Service) GetSnapshotsWithMetrics(
	ctx context.Context,
	params SnapshotsWithMetricsParams,
) (SnapshotsWithMetricsResult, error) {
	if params.CharacterID == "" {
		return SnapshotsWithMetricsResult{}, ErrCharacterIDRequired
	}

	sortBy := cmp.Or(params.SortBy, SortCreatedAt)
	sortDir := cmp.Or(params.SortDir, SortDescending)
	withMetrics := params.IncludeStats || sortBy == sortWinRate || sortBy == sortKDRatio || sortBy == sortMatchesPlayed
	needsAggs := withMetrics || hasGameModeFilter(params.GameMode) || params.MinimumGames > 0
	log := clog.Group(ctx, "statsService.getSnapshotsWithMetrics")
	log.Fields(clog.Fields{
		"userId":       params.UserID,
		"characterId":  params.CharacterID,
		"minimumGames": params.MinimumGames,
		"sortBy":       sortBy,
		"sortDir":      sortDir,
		"includeStats": params.IncludeStats,
		"focusedOnly":  params.FocusedOnly,
		"focusedFirst": params.FocusedFirst,
		"count":        params.Count,
		"offset":       params.Offset,
		"fastPath":     !needsAggs,
	})
	if params.GameMode != "" {
		log.Set("gameMode", params.GameMode)
	}

	var snapshots []domain.CharacterSnapshot
	var totals map[string]SnapshotMatchTotals
	if needsAggs {
		if s.store == nil {
			return SnapshotsWithMetricsResult{}, errStatsStoreMissing
		}
		g, gctx := errgroup.WithContext(ctx)
		g.Go(func() error {
			var err error
			snapshots, err = s.snapshots.ListByCharacter(gctx, params.UserID, params.CharacterID)
			return err
		})
		g.Go(func() error {
			var err error
			totals, err = s.store.GetSnapshotMatchTotals(gctx, params.CharacterID, normalizeGameMode(params.GameMode))
			return err
		})
		if err := g.Wait(); err != nil {
			return SnapshotsWithMetricsResult{}, err
		}
	} else {
		var err error
		snapshots, err = s.snapshots.ListByCharacter(ctx, params.UserID, params.CharacterID)
		if err != nil {
			return SnapshotsWithMetricsResult{}, err
		}
	}

	active := filterActiveDomainSnapshots(snapshots)
	allSimilarCounts := ComputeDomainSimilarCounts(active)
	eligible := active
	if needsAggs {
		counts := make(map[string]int, len(totals))
		matchCount := 0
		for snapshotID, total := range totals {
			counts[snapshotID] = total.Games
			matchCount += total.Games
		}
		filterMode := params.GameMode
		if params.IncludeZeroMatchLoadouts {
			filterMode = ""
		}
		eligible = filterSnapshotsByGameModeAndMinGames(eligible, counts, filterMode, params.MinimumGames)
		log.Fields(clog.Fields{"numAggregates": matchCount, "uniqueSnapshotsWithAggMatches": len(counts)})
	}
	eligible = filterSnapshotsByFocus(eligible, params.FocusedOnly)
	defs, err := s.loadLibraryGearDefinitions(ctx, eligible, params.Gear, strings.TrimSpace(params.Search) != "")
	if err != nil {
		return SnapshotsWithMetricsResult{}, err
	}
	filtered, facets := filterSnapshotLibrary(eligible, params.Gear, params.Search, defs)

	slices.SortStableFunc(filtered, func(a, b domain.CharacterSnapshot) int {
		if focusCmp := compareFocusOrder(a, b, params.FocusedFirst); focusCmp != 0 {
			return focusCmp
		}
		ta, tb := totals[a.ID], totals[b.ID]
		var order int
		switch sortBy {
		case sortWinRate:
			order = cmp.Compare(getKD(ta.Wins, ta.Games), getKD(tb.Wins, tb.Games))
		case sortKDRatio:
			order = cmp.Compare(getKD(ta.Kills, ta.Deaths), getKD(tb.Kills, tb.Deaths))
		case sortMatchesPlayed:
			order = cmp.Compare(ta.Games, tb.Games)
		default:
			order = a.CreatedAt.Compare(b.CreatedAt)
		}
		if order == 0 {
			return b.CreatedAt.Compare(a.CreatedAt)
		}
		if sortDir == SortAscending {
			return order
		}
		return -order
	})

	page := paginateSlice(filtered, params.Count, params.Offset)
	result := SnapshotsWithMetricsResult{
		Items:                page,
		SimilarCounts:        buildPageSimilarCounts(page, allSimilarCounts),
		TotalCount:           len(filtered),
		UnfilteredTotalCount: len(active),
		MergedGroupCount:     countMergedGroups(snapshots),
		Facets:               facets,
	}
	log.Fields(clog.Fields{
		"totalSnapshotsInDb": len(active),
		"passedFilterCount":  result.TotalCount,
		"returnedCount":      len(page),
	})
	if withMetrics && (len(page) > 0 || params.Offset == 0) {
		result.Stats = make(map[string]domain.PlayerStats, len(page))
		result.Counts = make(map[string]int, len(page))
		for _, snap := range page {
			total := totals[snap.ID]
			result.Counts[snap.ID] = total.Games
			result.Stats[snap.ID] = buildPlayerStats(aggStatSummary{
				Kills: total.Kills, Deaths: total.Deaths, Assists: total.Assists, Wins: total.Wins,
			}, total.Games)
		}
	}
	return result, nil
}

func (s *Service) GetSimilarSnapshots(
	ctx context.Context,
	params SimilarSnapshotsParams,
) (domain.CharacterSnapshot, []SimilarSnapshot, map[string]domain.PlayerStats, map[string]int, error) {
	if params.SnapshotID == "" {
		return domain.CharacterSnapshot{}, nil, nil, nil, domain.ErrSnapshotNotFound
	}
	if params.IncludeStats && s.store == nil {
		return domain.CharacterSnapshot{}, nil, nil, nil, errStatsStoreMissing
	}

	gameMode := normalizeGameMode(params.GameMode)
	tier := cmp.Or(params.Tier, SimilarTierAll)

	clog.Group(ctx, "statsService.getSimilarSnapshots").Fields(clog.Fields{
		"snapshotId":   params.SnapshotID,
		"includeStats": params.IncludeStats,
		"tier":         string(tier),
	})
	if gameMode != "" {
		clog.Group(ctx, "statsService.getSimilarSnapshots").Set("gameMode", gameMode)
	}

	target, err := s.snapshots.Get(ctx, params.SnapshotID)
	if err != nil {
		return domain.CharacterSnapshot{}, nil, nil, nil, err
	}

	if target.IsArchived() {
		clog.Group(ctx, "statsService.getSimilarSnapshots").Fields(clog.Fields{
			"characterId":    target.CharacterID,
			"candidateCount": 0,
		})
		if !params.IncludeStats {
			return target, []SimilarSnapshot{}, nil, nil, nil
		}
		matchStats, err := s.store.ListCharacterMatchStats(ctx, target.CharacterID, gameMode)
		if err != nil {
			return domain.CharacterSnapshot{}, nil, nil, nil, err
		}
		aggStats, aggCounts := summarizeCharacterMatchStats(matchStats)
		cMap := map[string]int{target.ID: aggCounts[target.ID]}
		psMap := map[string]domain.PlayerStats{target.ID: buildPlayerStats(aggStats[target.ID], aggCounts[target.ID])}
		return target, []SimilarSnapshot{}, psMap, cMap, nil
	}

	var (
		aggStats           map[string]aggStatSummary
		aggCounts          map[string]int
		domainAllSnapshots []domain.CharacterSnapshot
	)

	if params.IncludeStats {
		g, gctx := errgroup.WithContext(ctx)
		g.Go(func() error {
			matchStats, err := s.store.ListCharacterMatchStats(gctx, target.CharacterID, gameMode)
			if err != nil {
				return err
			}
			aggStats, aggCounts = summarizeCharacterMatchStats(matchStats)
			return nil
		})
		g.Go(func() error {
			snaps, err := s.snapshots.ListByCharacter(gctx, target.UserID, target.CharacterID)
			if err != nil {
				return err
			}
			domainAllSnapshots = snaps
			return nil
		})
		if err := g.Wait(); err != nil {
			return domain.CharacterSnapshot{}, nil, nil, nil, err
		}
	} else {
		snaps, err := s.snapshots.ListByCharacter(ctx, target.UserID, target.CharacterID)
		if err != nil {
			return domain.CharacterSnapshot{}, nil, nil, nil, err
		}
		domainAllSnapshots = snaps
	}

	candidates := make([]domain.CharacterSnapshot, 0, len(domainAllSnapshots))
	for i := range domainAllSnapshots {
		cand := &domainAllSnapshots[i]
		if cand.ID == "" || cand.ID == target.ID || cand.IsArchived() {
			continue
		}
		if !target.CanMerge(*cand) {
			continue
		}
		candidates = append(candidates, *cand)
	}

	simOpts := s.resolveSimilarityOptions(ctx, &target, candidates, clog.Group(ctx, "statsService.getSimilarSnapshots"), true)

	items := make([]SimilarSnapshot, 0, len(candidates))
	for i := range candidates {
		item := CompareSimilarLoadoutWithOptions(&target, &candidates[i], simOpts)
		if tier == SimilarTierHigh && item.Tier != SimilarityHigh {
			continue
		}
		items = append(items, item)
	}

	slices.SortFunc(items, func(a, b SimilarSnapshot) int {
		if a.Tier != b.Tier {
			if a.Tier == SimilarityHigh {
				return -1
			}
			return 1
		}
		if params.IncludeStats {
			ca, cb := aggCounts[a.Snapshot.ID], aggCounts[b.Snapshot.ID]
			if ca != cb {
				return cb - ca
			}
		}
		if cmpTime := b.Snapshot.CreatedAt.Compare(a.Snapshot.CreatedAt); cmpTime != 0 {
			return cmpTime
		}
		return strings.Compare(a.Snapshot.ID, b.Snapshot.ID)
	})

	clog.Group(ctx, "statsService.getSimilarSnapshots").Fields(clog.Fields{
		"characterId":    target.CharacterID,
		"candidateCount": len(items),
	})

	if !params.IncludeStats {
		return target, items, nil, nil, nil
	}

	psMap := make(map[string]domain.PlayerStats, len(items)+1)
	cMap := make(map[string]int, len(items)+1)

	targetCount := aggCounts[target.ID]
	cMap[target.ID] = targetCount
	psMap[target.ID] = buildPlayerStats(aggStats[target.ID], targetCount)

	for _, item := range items {
		c := aggCounts[item.Snapshot.ID]
		cMap[item.Snapshot.ID] = c
		psMap[item.Snapshot.ID] = buildPlayerStats(aggStats[item.Snapshot.ID], c)
	}

	return target, items, psMap, cMap, nil
}

func (s *Service) resolveSimilarityOptions(
	ctx context.Context,
	target *domain.CharacterSnapshot,
	candidates []domain.CharacterSnapshot,
	log clog.GroupScope,
	includeArmorMods bool,
) SimilarityOptions {
	itemDefs := s.batchResolveItemDefs(ctx, target, candidates, log, includeArmorMods)
	var tierLookup func(int64) int32
	if len(itemDefs) > 0 {
		tierLookup = func(itemHash int64) int32 {
			return itemDefs[itemHash].TierType
		}
	}
	setIdx, perkDefs := s.batchResolveArmorSetManifest(ctx, target, candidates, itemDefs, log)
	return SimilarityOptions{
		EnableV2:         s.enableSimilarityV2,
		IncludeArmorMods: includeArmorMods,
		TierLookup:       tierLookup,
		ItemDefs:         itemDefs,
		ItemSetIndex:     setIdx,
		PerkDefs:         perkDefs,
	}
}

func (s *Service) batchResolveItemDefs(
	ctx context.Context,
	target *domain.CharacterSnapshot,
	candidates []domain.CharacterSnapshot,
	log clog.GroupScope,
	includeArmorMods bool,
) map[int64]domain.ItemManifest {
	if len(candidates) == 0 || s.itemManifest == nil {
		return nil
	}
	missingHashes := collectSimilarityItemHashes(target, candidates, includeArmorMods)
	if len(missingHashes) == 0 {
		return nil
	}
	defs, err := s.itemManifest.GetItemsByIDs(ctx, missingHashes)
	if err != nil {
		log.Warning("manifestLookupFailed", clog.Fields{
			"err": err.Error(),
		})
		tierHashes := collectMissingArmorTierHashes(target, candidates)
		similarityHashes := missingHashes
		if includeArmorMods {
			similarityHashes = collectSimilarityItemHashes(target, candidates, false)
		}
		// The batches are nested sets. Retry only distinct, nonempty batches.
		if len(tierHashes) < len(similarityHashes) && len(similarityHashes) < len(missingHashes) {
			fallbackDefs, fallbackErr := s.itemManifest.GetItemsByIDs(ctx, similarityHashes)
			if fallbackErr == nil {
				return fallbackDefs
			}
			log.Warning("manifestSimilarityFallbackFailed", clog.Fields{
				"err": fallbackErr.Error(),
			})
		}
		if len(tierHashes) == 0 || len(tierHashes) == len(missingHashes) {
			return nil
		}
		fallbackDefs, fallbackErr := s.itemManifest.GetItemsByIDs(ctx, tierHashes)
		if fallbackErr != nil {
			log.Warning("manifestTierFallbackFailed", clog.Fields{
				"err": fallbackErr.Error(),
			})
			return nil
		}
		return fallbackDefs
	}
	return defs
}

func (s *Service) batchResolveArmorSetManifest(
	ctx context.Context,
	target *domain.CharacterSnapshot,
	candidates []domain.CharacterSnapshot,
	itemDefs map[int64]domain.ItemManifest,
	log clog.GroupScope,
) (domain.ItemSetIndex, map[int64]domain.PerkManifest) {
	if len(candidates) == 0 || s.equipableItemSets == nil || !anyNeedsArmorSetFallback(target, candidates) {
		return domain.ItemSetIndex{}, nil
	}
	sets, err := s.equipableItemSets.GetEquipableItemSets(ctx)
	if err != nil {
		log.Warning("armorSetManifestFailed", clog.Fields{
			"err": err.Error(),
		})
		return domain.ItemSetIndex{}, nil
	}
	setIdx := domain.NewItemSetIndex(sets)
	if s.perkManifest == nil || len(sets) == 0 {
		return setIdx, nil
	}
	perkIDs := collectEquippedArmorSetPerkIDs(target, candidates, setIdx, itemDefs)
	if len(perkIDs) == 0 {
		return setIdx, nil
	}
	perkDefs, err := s.perkManifest.GetPerksByIDs(ctx, perkIDs)
	if err != nil {
		log.Warning("armorSetPerkManifestFailed", clog.Fields{
			"err": err.Error(),
		})
		return setIdx, nil
	}
	return setIdx, perkDefs
}

func (s *Service) GetBestPerformingLoadouts(ctx context.Context, characterID string, gameMode string, limit int, minimumGames int) ([]domain.CharacterSnapshot, map[string]domain.PlayerStats, map[string]int, error) {
	if characterID == "" {
		return nil, nil, nil, ErrCharacterIDRequired
	}
	if s.store == nil {
		return nil, nil, nil, errStatsStoreMissing
	}

	matchStats, err := s.store.ListCharacterMatchStats(ctx, characterID, normalizeGameMode(gameMode))
	if err != nil {
		return nil, nil, nil, err
	}

	stats, counts := summarizeCharacterMatchStats(matchStats)

	type pair struct {
		id     string
		stats  aggStatSummary
		counts int
	}
	pairs := make([]pair, 0, len(stats))
	skipped := 0
	for id, obj := range stats {
		if counts[id] < minimumGames {
			skipped++
			continue
		}
		pairs = append(pairs, pair{id: id, stats: obj, counts: counts[id]})
	}
	clog.Group(ctx, "statsService.getBestPerformingLoadouts").Fields(clog.Fields{
		"characterId":    characterID,
		"minimumGames":   minimumGames,
		"skippedCount":   skipped,
		"matchStatCount": len(matchStats),
	})
	if gameMode != "" {
		clog.Group(ctx, "statsService.getBestPerformingLoadouts").Set("gameMode", gameMode)
	}

	slices.SortFunc(pairs, func(a, b pair) int {
		kda := getKD(a.stats.Kills, a.stats.Deaths)
		kdb := getKD(b.stats.Kills, b.stats.Deaths)
		if kda != kdb {
			if kda < kdb {
				return 1
			}
			return -1
		}
		if a.counts != b.counts {
			return b.counts - a.counts
		}
		return strings.Compare(a.id, b.id)
	})

	if limit <= 0 || len(pairs) == 0 {
		clog.Group(ctx, "statsService.getBestPerformingLoadouts").Set("returnedCount", 0)
		return []domain.CharacterSnapshot{}, map[string]domain.PlayerStats{}, map[string]int{}, nil
	}

	capHint := min(limit, len(pairs))
	loadouts := make([]domain.CharacterSnapshot, 0, capHint)
	finalPlayerStats := make(map[string]domain.PlayerStats, capHint)
	finalCount := make(map[string]int, capHint)

	// Walk ranked candidates in batches so archived or deleted snapshots don't under-fill limit or orphan map keys.
	batchSize := max(limit, minimumRankedBatchSize)
	for start := 0; start < len(pairs) && len(loadouts) < limit; start += batchSize {
		end := min(start+batchSize, len(pairs))
		batch := pairs[start:end]

		batchIDs := make([]string, len(batch))
		for i, p := range batch {
			batchIDs[i] = p.id
		}

		fetched, err := s.snapshots.GetByIDs(ctx, batchIDs)
		if err != nil {
			return nil, nil, nil, err
		}

		activeByID := make(map[string]domain.CharacterSnapshot, len(fetched))
		for _, snap := range fetched {
			if snap.IsArchived() {
				continue
			}
			activeByID[snap.ID] = snap
		}

		for _, p := range batch {
			snap, ok := activeByID[p.id]
			if !ok {
				continue
			}
			loadouts = append(loadouts, snap)
			finalPlayerStats[p.id] = buildPlayerStats(p.stats, p.counts)
			finalCount[p.id] = p.counts
			if len(loadouts) == limit {
				break
			}
		}
	}

	clog.Group(ctx, "statsService.getBestPerformingLoadouts").Set("returnedCount", len(loadouts))
	return loadouts, finalPlayerStats, finalCount, nil
}

func getKD(kills int, deaths int) float64 {
	if deaths == 0 {
		return float64(kills)
	}
	return float64(kills) / float64(deaths)
}

func getKDA(kills int, deaths int, assists int) float64 {
	if deaths == 0 {
		return float64(kills) + float64(assists)
	}
	return (float64(kills) + float64(assists)) / float64(deaths)
}
