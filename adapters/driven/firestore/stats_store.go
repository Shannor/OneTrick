package firestore

import (
	"context"
	"errors"
	"fmt"
	"oneTrick/core/domain"
	"oneTrick/core/gamemode"
	"oneTrick/core/stats"
	"oneTrick/set"
	"oneTrick/utils"
	"time"

	"cloud.google.com/go/firestore"
	clog "github.com/Shannor/canonical-logger"
	"google.golang.org/api/iterator"
)

type StatsStore struct {
	db              *firestore.Client
	snapshotMetrics SnapshotMetricsConfig
}

var (
	_ stats.Store                      = (*StatsStore)(nil)
	_ stats.SnapshotSessionMatchReader = (*StatsStore)(nil)
	_ stats.MergedLoadoutMatchReader   = (*StatsStore)(nil)
)

func NewStatsStore(db *firestore.Client) *StatsStore {
	return &StatsStore{db: db}
}

type projectedStatsAggregateDoc struct {
	CharacterIDs  []string                         `firestore:"characterIds"`
	SnapshotLinks map[string]projectedStatsLinkDoc `firestore:"snapshotLinks"`
	Performance   map[string]projectedStatsPerfDoc `firestore:"performance"`
	Activity      projectedStatsActivityDoc        `firestore:"activityHistory"`
}

type projectedStatsActivityDoc struct {
	Period            time.Time `firestore:"period"`
	Location          string    `firestore:"location"`
	EstimatedGameMode string    `firestore:"estimatedGameMode"`
	Mode              string    `firestore:"mode"`
	Activity          string    `firestore:"activity"`
}

type projectedStatsLinkDoc struct {
	SnapshotID         string `firestore:"snapshotId"`
	OriginalSnapshotID string `firestore:"originalSnapshotId"`
	SessionID          string `firestore:"sessionId"`
	ConfidenceLevel    string `firestore:"confidenceLevel"`
}

type projectedStatsPerfDoc struct {
	FireteamContext domain.FireteamContext        `firestore:"fireteamContext"`
	PlayerStats     *projectedStatsPlayerStatsDoc `firestore:"playerStats"`
}

type projectedStatsPlayerStatsDoc struct {
	Kills    projectedStatValueDoc         `firestore:"kills"`
	Deaths   projectedStatValueDoc         `firestore:"deaths"`
	Assists  projectedStatValueDoc         `firestore:"assists"`
	Standing projectedOptionalStatValueDoc `firestore:"standing"`
}

func (f *StatsStore) buildCharacterMatchStatsQuery(characterID, gameMode string, extraFields ...firestore.FieldPath) firestore.Query {
	q := f.db.Collection(aggregatesCollection).
		Where("characterIds", "array-contains", characterID)

	if gameMode != "" {
		q = q.Where("activityHistory.estimatedGameMode", "==", gameMode)
	}

	fields := []firestore.FieldPath{
		{"snapshotLinks", characterID, "snapshotId"},
		{"performance", characterID, "playerStats"},
	}
	return q.SelectPaths(append(fields, extraFields...)...)
}

func (f *StatsStore) ListCharacterMatchStats(ctx context.Context, characterID string, gameMode string) ([]stats.CharacterMatchStat, error) {
	results := make([]stats.CharacterMatchStat, 0, 64)
	_, err := f.scanCharacterMatchStats(ctx, characterID, gameMode, func(stat stats.CharacterMatchStat, _ string) {
		results = append(results, stat)
	})
	if err != nil {
		return nil, err
	}
	return results, nil
}

func (f *StatsStore) scanCharacterMatchStats(ctx context.Context, characterID, gameMode string, collect func(stats.CharacterMatchStat, string), extraFields ...firestore.FieldPath) (int, error) {
	if characterID == "" {
		return 0, fmt.Errorf("characterID is required")
	}
	if f == nil || f.db == nil {
		return 0, fmt.Errorf("stats store is not configured")
	}

	clog.Group(ctx, "statsStore.listCharacterMatchStats").Set("characterId", characterID)
	if gameMode != "" {
		clog.Group(ctx, "statsStore.listCharacterMatchStats").Set("gameMode", gameMode)
	}

	iter := f.buildCharacterMatchStatsQuery(characterID, gameMode, extraFields...).Documents(ctx)
	defer iter.Stop()

	scanned := 0
	returned := 0
	missingPerf := 0

	for {
		doc, err := iter.Next()
		if errors.Is(err, iterator.Done) {
			break
		}
		if err != nil {
			return scanned, fmt.Errorf("iterate projected character match stats: %w", err)
		}
		scanned++

		stat, mode, status, err := decodeProjectedCharacterMatchStat(doc, characterID)
		if err != nil {
			return scanned, err
		}
		switch status {
		case statsDecodeStatusOK:
			returned++
			collect(stat, mode)
		case statsDecodeStatusMissingPerformance:
			missingPerf++
		}
	}

	clog.Group(ctx, "statsStore.listCharacterMatchStats").Fields(clog.Fields{
		"scannedCount":            scanned,
		"returnedCount":           returned,
		"missingPerformanceCount": missingPerf,
	})
	return scanned, nil
}

type statsDecodeStatus uint8

const (
	statsDecodeStatusSkip statsDecodeStatus = iota
	statsDecodeStatusMissingPerformance
	statsDecodeStatusOK
)

func decodeProjectedCharacterMatchStat(doc *firestore.DocumentSnapshot, characterID string) (stats.CharacterMatchStat, string, statsDecodeStatus, error) {
	var p projectedStatsAggregateDoc
	if err := doc.DataTo(&p); err != nil {
		return stats.CharacterMatchStat{}, "", statsDecodeStatusSkip, fmt.Errorf("decode projected aggregate %s: %w", doc.Ref.ID, err)
	}
	match, status := p.matchStat(characterID)
	return match, p.Activity.EstimatedGameMode, status, nil
}

func (p projectedStatsAggregateDoc) matchStat(characterID string) (stats.CharacterMatchStat, statsDecodeStatus) {
	link, hasLink := p.SnapshotLinks[characterID]
	if !hasLink || link.SnapshotID == "" {
		return stats.CharacterMatchStat{}, statsDecodeStatusSkip
	}

	perf, hasPerf := p.Performance[characterID]
	if !hasPerf || perf.PlayerStats == nil {
		return stats.CharacterMatchStat{}, statsDecodeStatusMissingPerformance
	}

	ps := perf.PlayerStats
	// Standing == 0 denotes a win in Destiny 2; missing/nil standing must not count as a win.
	won := ps.Standing.Value != nil && *ps.Standing.Value == 0

	return stats.CharacterMatchStat{
		SnapshotID: link.SnapshotID,
		Kills:      int(ps.Kills.Value),
		Deaths:     int(ps.Deaths.Value),
		Assists:    int(ps.Assists.Value),
		Won:        won,
	}, statsDecodeStatusOK
}

func (f *StatsStore) StreamComparisonMatches(ctx context.Context, characterID, gameMode string, snapshotIDs []string, visit func(stats.ComparisonMatch)) error {
	if characterID == "" {
		return fmt.Errorf("characterID is required")
	}
	if f == nil || f.db == nil {
		return fmt.Errorf("stats store is not configured")
	}
	selected := set.FromSlice(snapshotIDs)
	if selected.Size() == 0 {
		return nil
	}

	query := f.buildCharacterMatchStatsQuery(
		characterID,
		gameMode,
		firestore.FieldPath{"performance", characterID, "fireteamContext"},
		firestore.FieldPath{"activityHistory", "location"},
		firestore.FieldPath{"activityHistory", "period"},
		firestore.FieldPath{"activityHistory", "estimatedGameMode"},
	)
	iter := query.Documents(ctx)
	defer iter.Stop()
	for {
		doc, err := iter.Next()
		if errors.Is(err, iterator.Done) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("scan loadout comparison matches: %w", err)
		}
		var aggregate projectedStatsAggregateDoc
		if err := doc.DataTo(&aggregate); err != nil {
			return fmt.Errorf("decode loadout comparison match %s: %w", doc.Ref.ID, err)
		}
		match, status := aggregate.matchStat(characterID)
		if status != statsDecodeStatusOK || !selected.Contains(match.SnapshotID) {
			continue
		}
		visit(stats.ComparisonMatch{
			CharacterMatchStat: match,
			Period:             aggregate.Activity.Period,
			ActivityID:         doc.Ref.ID,
			Map:                aggregate.Activity.Location,
			GameMode:           aggregate.Activity.EstimatedGameMode,
			FireteamContext:    aggregate.Performance[characterID].FireteamContext,
		})
	}
}

func (f *StatsStore) StreamMergedLoadoutMatches(ctx context.Context, characterID string, snapshotIDs []string, visit func(stats.MergedLoadoutMatch)) error {
	if characterID == "" {
		return fmt.Errorf("characterID is required")
	}
	if f == nil || f.db == nil {
		return fmt.Errorf("stats store is not configured")
	}
	uniqueIDs := utils.UniqueNonZero(snapshotIDs)
	if len(uniqueIDs) == 0 {
		return nil
	}

	col := f.db.Collection(aggregatesCollection)
	// Nested snapshotLinks.<characterId>.snapshotId is auto-indexed (empty fieldOverrides)
	// and still covers legacy docs missing the denormalized snapshotIds array.
	for _, chunk := range utils.Chunk(uniqueIDs, snapshotInBatchSize) {
		query := col.
			WherePath(firestore.FieldPath{"snapshotLinks", characterID, "snapshotId"}, "in", chunk).
			SelectPaths(
				firestore.FieldPath{"snapshotLinks", characterID, "snapshotId"},
				firestore.FieldPath{"snapshotLinks", characterID, "originalSnapshotId"},
				firestore.FieldPath{"activityHistory", "period"},
			)
		iter := query.Documents(ctx)
		for {
			doc, err := iter.Next()
			if errors.Is(err, iterator.Done) {
				break
			}
			if err != nil {
				iter.Stop()
				return fmt.Errorf("scan merged loadout matches: %w", err)
			}
			var aggregate projectedStatsAggregateDoc
			if err := doc.DataTo(&aggregate); err != nil {
				iter.Stop()
				return fmt.Errorf("decode merged loadout match %s: %w", doc.Ref.ID, err)
			}
			link, hasLink := aggregate.SnapshotLinks[characterID]
			if !hasLink || link.SnapshotID == "" {
				continue
			}
			visit(stats.MergedLoadoutMatch{
				SnapshotID:         link.SnapshotID,
				OriginalSnapshotID: link.OriginalSnapshotID,
				Period:             aggregate.Activity.Period,
			})
		}
		iter.Stop()
	}
	return nil
}

func (f *StatsStore) ListSnapshotSessionMatches(ctx context.Context, characterID, snapshotID, gameMode string) ([]stats.SnapshotSessionMatch, error) {
	if characterID == "" || snapshotID == "" {
		return nil, nil
	}
	if f == nil || f.db == nil {
		return nil, fmt.Errorf("stats store is not configured")
	}

	clog.Group(ctx, "statsStore.listSnapshotSessionMatches").Fields(clog.Fields{
		"characterId": characterID,
		"snapshotId":  snapshotID,
	})
	if gameMode != "" {
		clog.Group(ctx, "statsStore.listSnapshotSessionMatches").Set("gameMode", gameMode)
	}

	query := f.db.Collection(aggregatesCollection).
		Where("snapshotIds", "array-contains", snapshotID).
		SelectPaths(
			firestore.FieldPath{"snapshotLinks", characterID, "snapshotId"},
			firestore.FieldPath{"snapshotLinks", characterID, "sessionId"},
			firestore.FieldPath{"snapshotLinks", characterID, "confidenceLevel"},
			firestore.FieldPath{"activityHistory", "estimatedGameMode"},
			firestore.FieldPath{"activityHistory", "mode"},
			firestore.FieldPath{"activityHistory", "activity"},
			firestore.FieldPath{"performance", characterID, "playerStats"},
		)

	iter := query.Documents(ctx)
	defer iter.Stop()

	scanned := 0
	matches := make([]stats.SnapshotSessionMatch, 0, 16)
	for {
		doc, err := iter.Next()
		if errors.Is(err, iterator.Done) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("iterate snapshot session matches: %w", err)
		}
		scanned++

		var aggregate projectedStatsAggregateDoc
		if err := doc.DataTo(&aggregate); err != nil {
			return nil, fmt.Errorf("decode snapshot session aggregate %s: %w", doc.Ref.ID, err)
		}

		match, ok := aggregate.snapshotSessionMatch(characterID, snapshotID, gameMode)
		if !ok {
			continue
		}
		matches = append(matches, match)
	}

	clog.Group(ctx, "statsStore.listSnapshotSessionMatches").Fields(clog.Fields{
		"scannedCount":  scanned,
		"returnedCount": len(matches),
	})
	return matches, nil
}

func (p projectedStatsAggregateDoc) snapshotSessionMatch(characterID, snapshotID, gameMode string) (stats.SnapshotSessionMatch, bool) {
	link, hasLink := p.SnapshotLinks[characterID]
	if !hasLink {
		return stats.SnapshotSessionMatch{}, false
	}
	sessionID := domain.SnapshotLink{
		SnapshotID:      link.SnapshotID,
		SessionID:       link.SessionID,
		ConfidenceLevel: domain.ConfidenceLevel(link.ConfidenceLevel),
	}.SessionIDForSnapshot(snapshotID)
	if sessionID == "" {
		return stats.SnapshotSessionMatch{}, false
	}

	resolvedMode := gamemode.ResolveName(p.Activity.EstimatedGameMode, p.Activity.Mode, p.Activity.Activity)
	if gameMode != "" && resolvedMode != gameMode {
		return stats.SnapshotSessionMatch{}, false
	}

	match := stats.SnapshotSessionMatch{
		SessionID: sessionID,
		GameMode:  resolvedMode,
	}
	if perf, hasPerf := p.Performance[characterID]; hasPerf && perf.PlayerStats != nil {
		ps := perf.PlayerStats
		match.Kills = int(ps.Kills.Value)
		match.Deaths = int(ps.Deaths.Value)
		match.Assists = int(ps.Assists.Value)
		if ps.Standing.Value != nil {
			match.Won = *ps.Standing.Value == 0
			match.Lost = *ps.Standing.Value != 0
		}
	}
	return match, true
}
