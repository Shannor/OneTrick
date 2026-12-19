package stats

import (
	"cmp"
	"context"
	"errors"
	"oneTrick/core/domain"
	"oneTrick/core/gamemode"
	"oneTrick/set"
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
	sortWinRate       = "win_rate"
	sortKDRatio       = "kd_ratio"
	sortMatchesPlayed = "matches_played"
)

var (
	ErrCharacterIDRequired = errors.New("characterID is required")
	errStatsStoreMissing   = errors.New("stats store is not configured")
)

type SnapshotsWithMetricsParams struct {
	UserID       string
	CharacterID  string
	GameMode     string
	MinimumGames int
	SortBy       string
	IncludeStats bool
	FocusedOnly  bool
	FocusedFirst bool
	Count        int
	Offset       int
}

type SnapshotsWithMetricsResult struct {
	Items         []domain.CharacterSnapshot
	Stats         map[string]domain.PlayerStats
	Counts        map[string]int
	SessionCounts map[string]int
	SimilarCounts map[string]int
}

type BestPerformingLoadoutsResult struct {
	Items         []domain.CharacterSnapshot
	Stats         map[string]domain.PlayerStats
	Counts        map[string]int
	SessionCounts map[string]int
}

// Queries is the driving port for snapshot and loadout statistics.
type Queries interface {
	GetBestPerformingLoadouts(ctx context.Context, characterID, gameMode string, limit, minimumGames int) (BestPerformingLoadoutsResult, error)
	GetFeaturedLoadouts(ctx context.Context, count int, gameMode string) ([]FeaturedLoadout, error)
	GetSnapshotsWithMetrics(ctx context.Context, params SnapshotsWithMetricsParams) (SnapshotsWithMetricsResult, error)
	GetSimilarSnapshots(ctx context.Context, params SimilarSnapshotsParams) (domain.CharacterSnapshot, []SimilarSnapshot, map[string]domain.PlayerStats, map[string]int, error)
	GetLoadoutComparison(ctx context.Context, owner domain.User, params LoadoutComparisonParams) (LoadoutComparison, error)
	GetSnapshotSessions(ctx context.Context, params LoadoutSessionsParams) (LoadoutSessionsResult, error)
}

type ItemManifestReader interface {
	GetItemsByIDs(ctx context.Context, ids []int64) (map[int64]domain.ItemManifest, error)
}

type AggregateReader interface {
	ListByGameMode(ctx context.Context, gameMode string, limit int) ([]domain.Aggregate, error)
}

type SnapshotReader interface {
	Get(ctx context.Context, snapshotID string) (domain.CharacterSnapshot, error)
	GetByIDs(ctx context.Context, snapshotIDs []string) ([]domain.CharacterSnapshot, error)
	ListByCharacter(ctx context.Context, userID, characterID string) ([]domain.CharacterSnapshot, error)
	ListRecent(ctx context.Context, limit int) ([]domain.CharacterSnapshot, error)
}

type UserReader interface {
	FindByLookupIDs(ctx context.Context, lookupIDs []string) (map[string]domain.User, error)
}

type Service struct {
	store          Store
	aggregates     AggregateReader
	snapshots      SnapshotReader
	users          UserReader
	itemManifest   ItemManifestReader
	sessionMatches SnapshotSessionMatchReader
	sessions       SessionBatchReader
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

type aggStatSummary struct {
	Kills   int
	Deaths  int
	Assists int
	Wins    int
}

func summarizeCharacterMatchStats(matches []CharacterMatchStat) (map[string]aggStatSummary, map[string]int, map[string]int) {
	stats := make(map[string]aggStatSummary)
	counts := make(map[string]int)
	sessionsBySnapshot := make(map[string]*set.Set[string])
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
		if sessionID := strings.TrimSpace(match.SessionID); sessionID != "" {
			sessions, ok := sessionsBySnapshot[match.SnapshotID]
			if !ok {
				sessions = set.New[string]()
				sessionsBySnapshot[match.SnapshotID] = sessions
			}
			sessions.Add(sessionID)
		}
	}
	sessionCounts := make(map[string]int, len(sessionsBySnapshot))
	for snapshotID, sessions := range sessionsBySnapshot {
		sessionCounts[snapshotID] = sessions.Size()
	}
	return stats, counts, sessionCounts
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
	gameModeActive := hasGameModeFilter(params.GameMode)
	withMetrics := params.IncludeStats || sortBy == sortWinRate || sortBy == sortKDRatio || sortBy == sortMatchesPlayed
	needsAggs := withMetrics || gameModeActive || params.MinimumGames > 0

	clog.WithGroupFields(ctx, "statsService.getSnapshotsWithMetrics", clog.Fields{
		"userId":       params.UserID,
		"characterId":  params.CharacterID,
		"minimumGames": params.MinimumGames,
		"sortBy":       sortBy,
		"includeStats": params.IncludeStats,
		"focusedOnly":  params.FocusedOnly,
		"focusedFirst": params.FocusedFirst,
		"count":        params.Count,
		"offset":       params.Offset,
		"fastPath":     !needsAggs && sortBy == SortCreatedAt,
	})
	if params.GameMode != "" {
		clog.WithGroupField(ctx, "statsService.getSnapshotsWithMetrics", "gameMode", params.GameMode)
	}

	// Always load all active character snapshots upfront so similarCounts is computed across
	// the full active character pool BEFORE applying minimumGames, gameMode, or focus filters.
	if !needsAggs && sortBy == SortCreatedAt {
		domainSnaps, err := s.snapshots.ListByCharacter(ctx, params.UserID, params.CharacterID)
		if err != nil {
			return SnapshotsWithMetricsResult{}, err
		}
		activeDomain := filterActiveDomainSnapshots(domainSnaps)
		allSimilarCounts := ComputeDomainSimilarCounts(activeDomain)
		filteredDomain := filterSnapshotsByFocus(activeDomain, params.FocusedOnly)
		slices.SortFunc(filteredDomain, func(a, b domain.CharacterSnapshot) int {
			if focusCmp := compareFocusOrder(a, b, params.FocusedFirst); focusCmp != 0 {
				return focusCmp
			}
			return b.CreatedAt.Compare(a.CreatedAt)
		})
		paged := paginateSlice(filteredDomain, params.Count, params.Offset)
		clog.WithGroupField(ctx, "statsService.getSnapshotsWithMetrics", "returnedCount", len(paged))
		return SnapshotsWithMetricsResult{
			Items:         paged,
			SimilarCounts: buildPageSimilarCounts(paged, allSimilarCounts),
		}, nil
	}

	if s.store == nil {
		return SnapshotsWithMetricsResult{}, errStatsStoreMissing
	}

	var (
		activeDomain     []domain.CharacterSnapshot
		allSimilarCounts map[string]int
		totals           map[string]SnapshotMatchTotals
		counts           map[string]int
	)

	g, gctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		domainSnaps, err := s.snapshots.ListByCharacter(gctx, params.UserID, params.CharacterID)
		if err != nil {
			return err
		}
		activeDomain = filterActiveDomainSnapshots(domainSnaps)
		allSimilarCounts = ComputeDomainSimilarCounts(activeDomain)
		return nil
	})
	g.Go(func() error {
		bySnapshot, err := s.store.GetSnapshotMatchTotals(gctx, params.CharacterID, normalizeGameMode(params.GameMode))
		if err != nil {
			return err
		}
		totals = bySnapshot
		return nil
	})
	if err := g.Wait(); err != nil {
		return SnapshotsWithMetricsResult{}, err
	}

	counts = make(map[string]int, len(totals))
	matchCount := 0
	for snapshotID, total := range totals {
		counts[snapshotID] = total.Games
		matchCount += total.Games
	}
	filteredDomain := filterSnapshotsByGameModeAndMinGames(activeDomain, counts, params.GameMode, params.MinimumGames)
	filteredDomain = filterSnapshotsByFocus(filteredDomain, params.FocusedOnly)
	passedFilterCount := len(filteredDomain)

	slices.SortFunc(filteredDomain, func(a, b domain.CharacterSnapshot) int {
		if focusCmp := compareFocusOrder(a, b, params.FocusedFirst); focusCmp != 0 {
			return focusCmp
		}
		switch sortBy {
		case sortWinRate:
			ca, cb := counts[a.ID], counts[b.ID]
			wra := getKD(totals[a.ID].Wins, ca)
			wrb := getKD(totals[b.ID].Wins, cb)
			if wra == wrb {
				return b.CreatedAt.Compare(a.CreatedAt)
			}
			if wra < wrb {
				return 1
			}
			return -1
		case sortKDRatio:
			sa, sb := totals[a.ID], totals[b.ID]
			kda := getKD(sa.Kills, sa.Deaths)
			kdb := getKD(sb.Kills, sb.Deaths)
			if kda == kdb {
				return b.CreatedAt.Compare(a.CreatedAt)
			}
			if kda < kdb {
				return 1
			}
			return -1
		case sortMatchesPlayed:
			ca, cb := counts[a.ID], counts[b.ID]
			if ca == cb {
				return b.CreatedAt.Compare(a.CreatedAt)
			}
			return cb - ca
		case SortCreatedAt:
			fallthrough
		default:
			return b.CreatedAt.Compare(a.CreatedAt)
		}
	})

	filteredSnapshots := paginateSlice(filteredDomain, params.Count, params.Offset)

	clog.WithGroupFields(ctx, "statsService.getSnapshotsWithMetrics", clog.Fields{
		"numAggregates":                 matchCount,
		"totalSnapshotsInDb":            len(activeDomain),
		"uniqueSnapshotsWithAggMatches": len(counts),
		"passedFilterCount":             passedFilterCount,
		"returnedCount":                 len(filteredSnapshots),
	})

	simMap := buildPageSimilarCounts(filteredSnapshots, allSimilarCounts)
	if len(filteredSnapshots) == 0 && params.Offset > 0 {
		return SnapshotsWithMetricsResult{
			Items:         []domain.CharacterSnapshot{},
			SimilarCounts: simMap,
		}, nil
	}

	var finalPlayerStats map[string]domain.PlayerStats
	var finalCounts map[string]int
	var finalSessionCounts map[string]int

	if withMetrics {
		psMap := make(map[string]domain.PlayerStats, len(filteredSnapshots))
		cMap := make(map[string]int, len(filteredSnapshots))
		scMap := make(map[string]int, len(filteredSnapshots))
		for _, snap := range filteredSnapshots {
			total := totals[snap.ID]
			cMap[snap.ID] = total.Games
			scMap[snap.ID] = total.Sessions
			psMap[snap.ID] = buildPlayerStats(aggStatSummary{
				Kills: total.Kills, Deaths: total.Deaths, Assists: total.Assists, Wins: total.Wins,
			}, total.Games)
		}
		finalPlayerStats = psMap
		finalCounts = cMap
		finalSessionCounts = scMap
	}

	return SnapshotsWithMetricsResult{
		Items:         filteredSnapshots,
		Stats:         finalPlayerStats,
		Counts:        finalCounts,
		SessionCounts: finalSessionCounts,
		SimilarCounts: simMap,
	}, nil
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

	clog.WithGroupFields(ctx, "statsService.getSimilarSnapshots", clog.Fields{
		"snapshotId":   params.SnapshotID,
		"includeStats": params.IncludeStats,
		"tier":         string(tier),
	})
	if gameMode != "" {
		clog.WithGroupField(ctx, "statsService.getSimilarSnapshots", "gameMode", gameMode)
	}

	target, err := s.snapshots.Get(ctx, params.SnapshotID)
	if err != nil {
		return domain.CharacterSnapshot{}, nil, nil, nil, err
	}

	if target.IsArchived() {
		clog.WithGroupFields(ctx, "statsService.getSimilarSnapshots", clog.Fields{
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
		aggStats, aggCounts, _ := summarizeCharacterMatchStats(matchStats)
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
			aggStats, aggCounts, _ = summarizeCharacterMatchStats(matchStats)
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

	tierByHash := s.batchResolveItemTiers(ctx, &target, candidates)
	var tierLookup func(int64) int32
	if len(tierByHash) > 0 {
		tierLookup = func(itemHash int64) int32 {
			return tierByHash[itemHash]
		}
	}

	items := make([]SimilarSnapshot, 0, len(candidates))
	for i := range candidates {
		item := CompareSimilarLoadout(&target, &candidates[i], tierLookup)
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

	clog.WithGroupFields(ctx, "statsService.getSimilarSnapshots", clog.Fields{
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

func (s *Service) batchResolveItemTiers(
	ctx context.Context,
	target *domain.CharacterSnapshot,
	candidates []domain.CharacterSnapshot,
) map[int64]int32 {
	if len(candidates) == 0 || s.itemManifest == nil {
		return nil
	}
	missingHashes := collectMissingArmorTierHashes(target, candidates)
	if len(missingHashes) == 0 {
		return nil
	}
	defs, err := s.itemManifest.GetItemsByIDs(ctx, missingHashes)
	if err != nil {
		clog.WithGroupField(ctx, "statsService.getSimilarSnapshots", "manifestLookupError", err.Error())
		return nil
	}
	tiers := make(map[int64]int32, len(defs))
	for hash, def := range defs {
		tiers[hash] = def.TierType
	}
	return tiers
}

func (s *Service) GetBestPerformingLoadouts(ctx context.Context, characterID string, gameMode string, limit int, minimumGames int) (BestPerformingLoadoutsResult, error) {
	if characterID == "" {
		return BestPerformingLoadoutsResult{}, ErrCharacterIDRequired
	}
	if s.store == nil {
		return BestPerformingLoadoutsResult{}, errStatsStoreMissing
	}

	matchStats, err := s.store.ListCharacterMatchStats(ctx, characterID, normalizeGameMode(gameMode))
	if err != nil {
		return BestPerformingLoadoutsResult{}, err
	}

	stats, counts, sessionCounts := summarizeCharacterMatchStats(matchStats)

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
	clog.WithGroupFields(ctx, "statsService.getBestPerformingLoadouts", clog.Fields{
		"characterId":    characterID,
		"minimumGames":   minimumGames,
		"skippedCount":   skipped,
		"matchStatCount": len(matchStats),
	})
	if gameMode != "" {
		clog.WithGroupField(ctx, "statsService.getBestPerformingLoadouts", "gameMode", gameMode)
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
		clog.WithGroupField(ctx, "statsService.getBestPerformingLoadouts", "returnedCount", 0)
		return BestPerformingLoadoutsResult{
			Items:         []domain.CharacterSnapshot{},
			Stats:         map[string]domain.PlayerStats{},
			Counts:        map[string]int{},
			SessionCounts: map[string]int{},
		}, nil
	}

	capHint := min(limit, len(pairs))
	loadouts := make([]domain.CharacterSnapshot, 0, capHint)
	finalPlayerStats := make(map[string]domain.PlayerStats, capHint)
	finalCount := make(map[string]int, capHint)
	finalSessionCount := make(map[string]int, capHint)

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
			return BestPerformingLoadoutsResult{}, err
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
			finalSessionCount[p.id] = sessionCounts[p.id]
			if len(loadouts) == limit {
				break
			}
		}
	}

	clog.WithGroupField(ctx, "statsService.getBestPerformingLoadouts", "returnedCount", len(loadouts))
	return BestPerformingLoadoutsResult{
		Items:         loadouts,
		Stats:         finalPlayerStats,
		Counts:        finalCount,
		SessionCounts: finalSessionCount,
	}, nil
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
