package firestore

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"oneTrick/adapters/driven/firestore/snapshotmetrics"
	"oneTrick/core/stats"

	"cloud.google.com/go/firestore"
	clog "github.com/Shannor/canonical-logger"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	// A shared match can update two leaves per character. Keep each leaf small
	// so an aggregate transaction has room for all participants and any splits.
	maxSnapshotMetricsBytes = 64 * 1024
	// Reserve the remaining 2 MiB of Firestore's request limit for the
	// aggregate document and its commit overhead.
	snapshotMetricsWriteBudget = 8 * 1024 * 1024
	// Increment whenever the encoded rollup payload changes so older docs
	// rebuild cleanly without requiring a manual epoch bump.
	snapshotMetricsSchemaVersion = 2
)

type SnapshotMetricsConfig struct {
	Epoch        string
	DisableReads bool
}

// NewSnapshotMetricsStores gives the reader and writer the same rollup epoch.
func NewSnapshotMetricsStores(db *firestore.Client, cfg SnapshotMetricsConfig) (*AggregateStore, *StatsStore) {
	return &AggregateStore{db: db, snapshotMetricsEpoch: cfg.Epoch}, &StatsStore{db: db, snapshotMetrics: cfg}
}

type snapshotMetricsDoc struct {
	Totals        []byte `firestore:"totals,omitempty"`
	Generation    string `firestore:"generation,omitempty"`
	Leaf          bool   `firestore:"leaf,omitempty"`
	SchemaVersion int    `firestore:"schemaVersion,omitempty"`
}

func (d snapshotMetricsDoc) isColdOrStale() bool {
	return (d.Generation == "" && len(d.Totals) == 0) || d.SchemaVersion < snapshotMetricsSchemaVersion
}

type snapshotMetricsEntry struct {
	Totals         stats.SnapshotMatchTotals `json:"t"`
	SessionMatches map[string]int            `json:"s,omitempty"`
}

func (e snapshotMetricsEntry) toMatchTotals() stats.SnapshotMatchTotals {
	total := e.Totals
	total.Sessions = len(e.SessionMatches)
	return total
}

// The empty mode includes all matches, including those with no recorded mode.
type snapshotTotalsByMode map[string]map[string]snapshotMetricsEntry

func (t snapshotTotalsByMode) snapshotTotals(gameMode string) map[string]stats.SnapshotMatchTotals {
	bySnapshot := t[gameMode]
	if len(bySnapshot) == 0 {
		return nil
	}
	out := make(map[string]stats.SnapshotMatchTotals, len(bySnapshot))
	for snapshotID, entry := range bySnapshot {
		out[snapshotID] = entry.toMatchTotals()
	}
	return out
}

func snapshotMetricsRef(db *firestore.Client, characterID string) *firestore.DocumentRef {
	return snapshotMetricsRefForEpoch(db, characterID, "")
}

func snapshotMetricsRefForEpoch(db *firestore.Client, characterID, epoch string) *firestore.DocumentRef {
	key := sha256.Sum256([]byte(cmp.Or(epoch, "v1") + "\x00" + characterID))
	return db.Collection(snapshotmetrics.Collection).Doc(hex.EncodeToString(key[:]))
}

func snapshotMetricsEpoch(epoch, syncEpoch string) string {
	epoch = cmp.Or(epoch, "v1")
	if syncEpoch != "" {
		epoch += "\x00" + syncEpoch
	}
	return epoch
}

func readSnapshotMetricsDoc(doc *firestore.DocumentSnapshot) (snapshotMetricsDoc, error) {
	var stored snapshotMetricsDoc
	if doc == nil || !doc.Exists() {
		return stored, nil
	}
	if err := doc.DataTo(&stored); err != nil {
		return snapshotMetricsDoc{}, fmt.Errorf("decode snapshot metrics document: %w", err)
	}
	return stored, nil
}

func (d snapshotMetricsDoc) decodeTotals() (snapshotTotalsByMode, error) {
	if len(d.Totals) == 0 {
		return nil, nil
	}
	var totals snapshotTotalsByMode
	if err := json.Unmarshal(d.Totals, &totals); err != nil {
		return nil, fmt.Errorf("decode snapshot match totals: %w", err)
	}
	return totals, nil
}

func encodeSnapshotMetrics(totals snapshotTotalsByMode) ([]byte, error) {
	payload, err := json.Marshal(totals)
	if err != nil {
		return nil, fmt.Errorf("encode snapshot match totals: %w", err)
	}
	return payload, nil
}

func (f *StatsStore) GetSnapshotMatchTotals(ctx context.Context, characterID, gameMode string) (map[string]stats.SnapshotMatchTotals, error) {
	if characterID == "" {
		return nil, fmt.Errorf("characterID is required")
	}
	if f == nil || f.db == nil {
		return nil, fmt.Errorf("stats store is not configured")
	}

	var syncEpoch string
	syncing := f.snapshotMetrics.DisableReads
	if !syncing {
		var err error
		syncEpoch, syncing, err = snapshotmetrics.SyncEpoch(snapshotmetrics.SyncRef(f.db).Get(ctx))
		if err != nil {
			return nil, err
		}
	}
	if syncing {
		totals := make(snapshotTotalsByMode)
		_, err := f.scanCharacterMatchStats(ctx, characterID, gameMode, func(match stats.CharacterMatchStat, _ string) {
			totals.applyMatchInMode(match, gameMode, true)
		})
		return totals.snapshotTotals(gameMode), err
	}

	ref := snapshotMetricsRefForEpoch(f.db, characterID, snapshotMetricsEpoch(f.snapshotMetrics.Epoch, syncEpoch))
	doc, err := ref.Get(ctx)
	if err != nil && status.Code(err) != codes.NotFound {
		return nil, fmt.Errorf("read snapshot metrics: %w", err)
	}
	stored, err := readSnapshotMetricsDoc(doc)
	if err != nil {
		return nil, err
	}
	if !stored.isColdOrStale() && stored.Generation != "" {
		clog.WithGroupField(ctx, "statsStore.getSnapshotMatchTotals", "cacheHit", true)
		return readShardedSnapshotMetrics(ctx, snapshotMetricsShards(ref, stored.Generation), gameMode)
	}
	if !stored.isColdOrStale() && len(stored.Totals) != 0 {
		totals, err := stored.decodeTotals()
		if err != nil {
			return nil, err
		}
		clog.WithGroupField(ctx, "statsStore.getSnapshotMatchTotals", "cacheHit", true)
		return totals.snapshotTotals(gameMode), nil
	}

	clog.WithGroupField(ctx, "statsStore.getSnapshotMatchTotals", "cacheHit", false)
	totals := make(snapshotTotalsByMode)
	scanned, err := f.scanCharacterMatchStats(ctx, characterID, "", func(match stats.CharacterMatchStat, mode string) {
		totals.applyMatch(snapshotMatchContribution{match, mode}, true)
	}, firestore.FieldPath{"activityHistory", "estimatedGameMode"})
	if err != nil {
		return nil, err
	}
	// A query for an unknown character should not create a cache document.
	if scanned == 0 && (doc == nil || !doc.Exists()) {
		return totals.snapshotTotals(gameMode), nil
	}

	if err := f.initializeSnapshotMetrics(ctx, ref, doc, totals); err != nil {
		clog.WithGroupField(ctx, "statsStore.getSnapshotMatchTotals", "initializationError", err.Error())
	}
	return totals.snapshotTotals(gameMode), nil
}

func readShardedSnapshotMetrics(ctx context.Context, shards *firestore.CollectionRef, gameMode string) (map[string]stats.SnapshotMatchTotals, error) {
	// Each split replaces a leaf and creates its children atomically. A single
	// query therefore sees either the old leaf or the new children.
	docs, err := shards.Where("leaf", "==", true).Documents(ctx).GetAll()
	if err != nil {
		return nil, fmt.Errorf("read snapshot metrics shards: %w", err)
	}
	result := make(map[string]stats.SnapshotMatchTotals)
	for _, doc := range docs {
		stored, err := readSnapshotMetricsDoc(doc)
		if err != nil {
			return nil, err
		}
		totals, err := stored.decodeTotals()
		if err != nil {
			return nil, err
		}
		for snapshotID, entry := range totals[gameMode] {
			result[snapshotID] = entry.toMatchTotals()
		}
	}
	return result, nil
}

func (f *StatsStore) initializeSnapshotMetrics(ctx context.Context, ref *firestore.DocumentRef, doc *firestore.DocumentSnapshot, totals snapshotTotalsByMode) error {
	writes, err := planSnapshotMetricsWrites(ref, nil, "", totals)
	if err != nil {
		return err
	}
	root := writes[0].data
	shards := writes[1:]
	if len(shards) > 0 {
		// The new generation is invisible until the root points to it. Bulk
		// writing also lets initialization exceed a single commit's size limit.
		if err := writeSnapshotMetricsShards(ctx, f.db, shards); err != nil {
			cleanupSnapshotMetricsShards(ctx, f.db, shards)
			return err
		}
	}

	// Aggregate writes advance this document's version. A precondition prevents
	// publishing results from an older view of the matches.
	if doc != nil && doc.Exists() {
		_, err = ref.Update(ctx, []firestore.Update{
			{Path: "totals", Value: root.Totals},
			{Path: "generation", Value: root.Generation},
			{Path: "schemaVersion", Value: root.SchemaVersion},
		}, firestore.LastUpdateTime(doc.UpdateTime))
	} else {
		_, err = ref.Create(ctx, root)
	}
	switch status.Code(err) {
	case codes.OK:
		return nil
	case codes.AlreadyExists, codes.FailedPrecondition, codes.NotFound:
		cleanupSnapshotMetricsShards(ctx, f.db, shards)
		return nil
	default:
		return fmt.Errorf("publish snapshot match totals: %w", err)
	}
}
