package firestore

import (
	"context"
	"fmt"
	coreactivity "oneTrick/core/activity"
	"oneTrick/core/domain"
	coresnapshot "oneTrick/core/snapshot"
	coretelemetry "oneTrick/core/telemetry"
	"oneTrick/ptr"
	"oneTrick/set"
	"oneTrick/utils"
	"slices"
	"time"

	"cloud.google.com/go/firestore"
	clog "github.com/Shannor/canonical-logger"
	"google.golang.org/api/iterator"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	snapshotsCollection  = "snapshots"
	historiesCollection  = "histories"
	snapshotInBatchSize  = 30
	historyCopyBatchSize = 100
	deleteFenceTTL       = 2 * time.Minute
)

type SnapshotStore struct {
	db *firestore.Client
}

var (
	_ coresnapshot.Store           = (*SnapshotStore)(nil)
	_ coreactivity.SnapshotReader  = (*SnapshotStore)(nil)
	_ coretelemetry.SnapshotReader = (*SnapshotStore)(nil)
)

func NewSnapshotStore(db *firestore.Client) *SnapshotStore {
	return &SnapshotStore{db: db}
}

type snapshotDoc struct {
	ID              string                     `firestore:"id"`
	Name            string                     `firestore:"name"`
	Description     *string                    `firestore:"description"`
	UserID          string                     `firestore:"userId"`
	Hash            string                     `firestore:"hash"`
	CharacterID     string                     `firestore:"characterId"`
	CreatedAt       time.Time                  `firestore:"createdAt"`
	UpdatedAt       time.Time                  `firestore:"updatedAt"`
	Loadout         map[string]itemSnapshotDoc `firestore:"loadout"`
	Stats           *map[string]classStatDoc   `firestore:"stats"`
	MergedIntoID    *string                    `firestore:"mergedIntoId,omitempty"`
	MergedAt        *time.Time                 `firestore:"mergedAt,omitempty"`
	MergedFromIDs   *[]string                  `firestore:"mergedFromIds,omitempty"`
	ArmorSetBonuses *[]armorSetBonusDoc        `firestore:"armorSetBonuses,omitempty"`
	IsFocused       bool                       `firestore:"isFocused,omitempty"`
	FocusedAt       *time.Time                 `firestore:"focusedAt,omitempty"`
	DeletingUntil   *time.Time                 `firestore:"deletingUntil,omitempty"`

	PendingRebindSourceIDs []string `firestore:"pendingRebindSourceIds,omitempty"`
}

func (d snapshotDoc) isDeleteFenced(now time.Time) bool {
	return d.DeletingUntil != nil && d.DeletingUntil.After(now)
}

type itemSnapshotDoc struct {
	BucketHash     *int64            `firestore:"bucketHash"`
	ItemProperties itemPropertiesDoc `firestore:"itemProperties"`
	InstanceID     string            `firestore:"instanceId"`
	ItemHash       int64             `firestore:"itemHash"`
	Name           string            `firestore:"name"`
}

type armorSetBonusDoc struct {
	ActiveCount int                    `firestore:"activeCount"`
	ActivePerks []armorSetBonusPerkDoc `firestore:"activePerks"`
	SetHash     int64                  `firestore:"setHash"`
	SetName     string                 `firestore:"setName"`
}

type armorSetBonusPerkDoc struct {
	Description      *string `firestore:"description,omitempty"`
	Hash             int64   `firestore:"hash"`
	IconPath         *string `firestore:"iconPath,omitempty"`
	Name             string  `firestore:"name"`
	RequiredSetCount int     `firestore:"requiredSetCount"`
}

type historyDoc struct {
	ID          string         `firestore:"id"`
	UserID      string         `firestore:"userId"`
	CharacterID string         `firestore:"characterId"`
	ParentID    string         `firestore:"parentId"`
	Timestamp   time.Time      `firestore:"timestamp"`
	Meta        historyMetaDoc `firestore:"meta"`
}

type itemStateMetaDoc struct {
	State    *int32 `firestore:"state,omitempty"`
	GearTier *int32 `firestore:"gearTier,omitempty"`
}

type historyMetaDoc struct {
	KineticID string                      `firestore:"kineticId"`
	EnergyID  string                      `firestore:"energyId"`
	PowerID   string                      `firestore:"powerId"`
	Items     map[string]itemStateMetaDoc `firestore:"items,omitempty"`
}

func (s *SnapshotStore) Create(ctx context.Context, snap domain.CharacterSnapshot) (domain.CharacterSnapshot, error) {
	col := s.db.Collection(snapshotsCollection)
	ref := col.NewDoc()
	if snap.ID == "" {
		snap.ID = ref.ID
	} else {
		ref = col.Doc(snap.ID)
	}
	if _, err := ref.Set(ctx, toSnapshotDoc(snap)); err != nil {
		return domain.CharacterSnapshot{}, err
	}
	return snap, nil
}

func (s *SnapshotStore) GetByHashes(ctx context.Context, hashes []string) (*domain.CharacterSnapshot, error) {
	return getSnapshotByHashes(ctx, s.db.Collection(snapshotsCollection).Query, hashes)
}

func (s *SnapshotStore) GetByCharacterHashes(ctx context.Context, userID, characterID string, hashes []string) (*domain.CharacterSnapshot, error) {
	query := s.db.Collection(snapshotsCollection).
		Where("userId", "==", userID).
		Where("characterId", "==", characterID)
	return getSnapshotByHashes(ctx, query, hashes)
}

func getSnapshotByHashes(ctx context.Context, query firestore.Query, hashes []string) (*domain.CharacterSnapshot, error) {
	if len(hashes) == 0 {
		return nil, nil
	}
	clog.Group(ctx, "snapshotStore.getByHash").Set("hash", hashes[0])

	var (
		docs []*firestore.DocumentSnapshot
		err  error
	)
	if len(hashes) == 1 {
		docs, err = query.Where("hash", "==", hashes[0]).Limit(1).Documents(ctx).GetAll()
	} else {
		docs, err = query.Where("hash", "in", hashes).Documents(ctx).GetAll()
	}
	if err != nil {
		return nil, err
	}
	if len(docs) == 0 {
		clog.Group(ctx, "snapshotStore.getByHash").Set("found", false)
		return nil, nil
	}

	byHash := make(map[string]domain.CharacterSnapshot, len(docs))
	for _, doc := range docs {
		snap, err := decodeSnapshotDoc(doc)
		if err != nil {
			return nil, err
		}
		if _, exists := byHash[snap.Hash]; !exists {
			byHash[snap.Hash] = snap
		}
	}

	for _, h := range hashes {
		if snap, ok := byHash[h]; ok {
			clog.Group(ctx, "snapshotStore.getByHash").Fields(clog.Fields{
				"found":      true,
				"snapshotId": snap.ID,
			})
			return &snap, nil
		}
	}

	clog.Group(ctx, "snapshotStore.getByHash").Set("found", false)
	return nil, nil
}

func (s *SnapshotStore) Get(ctx context.Context, snapshotID string) (domain.CharacterSnapshot, error) {
	meta, err := s.GetWithMeta(ctx, snapshotID)
	if err != nil {
		return domain.CharacterSnapshot{}, err
	}
	return meta.Snapshot, nil
}

func (s *SnapshotStore) GetWithMeta(ctx context.Context, snapshotID string) (domain.SnapshotWithMeta, error) {
	if snapshotID == "" {
		return domain.SnapshotWithMeta{}, domain.ErrSnapshotNotFound
	}
	doc, err := s.db.Collection(snapshotsCollection).Doc(snapshotID).Get(ctx)
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return domain.SnapshotWithMeta{}, domain.ErrSnapshotNotFound
		}
		return domain.SnapshotWithMeta{}, err
	}
	return decodeSnapshotWithMeta(doc)
}

func (s *SnapshotStore) ListByCharacter(ctx context.Context, userID, characterID string) ([]domain.CharacterSnapshot, error) {
	metas, err := s.ListByCharacterWithMeta(ctx, userID, characterID)
	if err != nil {
		return nil, err
	}
	snapshots := make([]domain.CharacterSnapshot, 0, len(metas))
	for _, meta := range metas {
		snapshots = append(snapshots, meta.Snapshot)
	}
	return snapshots, nil
}

func (s *SnapshotStore) ListByCharacterWithMeta(ctx context.Context, userID, characterID string) ([]domain.SnapshotWithMeta, error) {
	docs, err := s.db.Collection(snapshotsCollection).
		Where("userId", "==", userID).
		Where("characterId", "==", characterID).
		Documents(ctx).GetAll()
	if err != nil {
		return nil, fmt.Errorf("failed to query snapshots: %w", err)
	}
	metas, err := decodeSnapshotDocsWithMeta(docs)
	if err != nil {
		return nil, fmt.Errorf("failed to parse snapshots: %w", err)
	}
	return metas, nil
}

func (s *SnapshotStore) ListMergedInto(ctx context.Context, snapshotIDs []string) ([]domain.CharacterSnapshot, error) {
	uniqueIDs := utils.UniqueNonZero(snapshotIDs)
	var snapshots []domain.CharacterSnapshot
	for _, ids := range utils.Chunk(uniqueIDs, snapshotInBatchSize) {
		docs, err := s.db.Collection(snapshotsCollection).
			Where("mergedIntoId", "in", ids).
			Documents(ctx).GetAll()
		if err != nil {
			return nil, fmt.Errorf("query merged source snapshots: %w", err)
		}
		children, err := decodeSnapshotDocs(docs)
		if err != nil {
			return nil, fmt.Errorf("decode merged source snapshots: %w", err)
		}
		snapshots = append(snapshots, children...)
	}
	return snapshots, nil
}

func (s *SnapshotStore) ListAll(ctx context.Context) ([]domain.CharacterSnapshot, error) {
	docs, err := s.db.Collection(snapshotsCollection).Documents(ctx).GetAll()
	if err != nil {
		return nil, err
	}
	return decodeSnapshotDocs(docs)
}

func (s *SnapshotStore) ListRecent(ctx context.Context, limit int) ([]domain.CharacterSnapshot, error) {
	if s.db == nil || limit <= 0 {
		return []domain.CharacterSnapshot{}, nil
	}
	docs, err := s.db.Collection(snapshotsCollection).
		OrderBy("createdAt", firestore.Desc).
		Limit(limit).
		Documents(ctx).GetAll()
	if err != nil {
		return nil, err
	}
	return decodeSnapshotDocs(docs)
}

func (s *SnapshotStore) GetByIDs(ctx context.Context, snapshotIDs []string) ([]domain.CharacterSnapshot, error) {
	metas, err := s.GetByIDsWithMeta(ctx, snapshotIDs)
	if err != nil {
		return nil, err
	}
	results := make([]domain.CharacterSnapshot, 0, len(metas))
	for _, meta := range metas {
		results = append(results, meta.Snapshot)
	}
	return results, nil
}

func (s *SnapshotStore) GetByIDsWithMeta(ctx context.Context, snapshotIDs []string) ([]domain.SnapshotWithMeta, error) {
	uniqueIDs := utils.UniqueNonZero(snapshotIDs)
	if s.db == nil || len(uniqueIDs) == 0 {
		return []domain.SnapshotWithMeta{}, nil
	}

	col := s.db.Collection(snapshotsCollection)
	results := make([]domain.SnapshotWithMeta, 0, len(uniqueIDs))
	foundIDs := set.New[string]()

	for _, chunk := range utils.Chunk(uniqueIDs, snapshotInBatchSize) {
		refs := make([]*firestore.DocumentRef, len(chunk))
		for i, id := range chunk {
			refs[i] = col.Doc(id)
		}
		docs, err := s.db.GetAll(ctx, refs)
		if err != nil {
			return nil, err
		}
		decoded, err := decodeSnapshotDocsWithMeta(docs)
		if err != nil {
			return nil, err
		}
		for _, meta := range decoded {
			foundIDs.Add(meta.Snapshot.ID)
			results = append(results, meta)
		}

		var missing []string
		for _, id := range chunk {
			if !foundIDs.Contains(id) {
				missing = append(missing, id)
			}
		}
		if len(missing) > 0 {
			fallbackDocs, err := col.Where("id", "in", missing).Documents(ctx).GetAll()
			if err != nil {
				return nil, err
			}
			fallbackDecoded, err := decodeSnapshotDocsWithMeta(fallbackDocs)
			if err != nil {
				return nil, err
			}
			for _, meta := range fallbackDecoded {
				if !foundIDs.Contains(meta.Snapshot.ID) {
					foundIDs.Add(meta.Snapshot.ID)
					results = append(results, meta)
				}
			}
		}
	}

	return results, nil
}

func getSnapshotDocTx(tx *firestore.Transaction, ref *firestore.DocumentRef, notFoundErr error) (snapshotDoc, error) {
	snap, err := tx.Get(ref)
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return snapshotDoc{}, notFoundErr
		}
		return snapshotDoc{}, err
	}
	var raw snapshotDoc
	if err := snap.DataTo(&raw); err != nil {
		return snapshotDoc{}, err
	}
	return raw, nil
}

func writeHistoryTx(tx *firestore.Transaction, parentRef, historyRef *firestore.DocumentRef, raw historyDoc, updatedAt time.Time) error {
	if err := tx.Update(parentRef, []firestore.Update{
		{Path: "updatedAt", Value: updatedAt},
	}); err != nil {
		if status.Code(err) == codes.NotFound {
			return domain.ErrSnapshotNotFound
		}
		return err
	}
	return tx.Set(historyRef, raw)
}

func (s *SnapshotStore) verifyArchivedForwardingTx(tx *firestore.Transaction, parentRaw snapshotDoc, expectedTargetID string) error {
	parentTarget := ptr.Deref(parentRaw.MergedIntoID)
	if parentTarget == "" {
		return domain.ErrSnapshotRevisionConflict
	}
	if parentTarget != expectedTargetID {
		// Allow an unflattened one-hop chain: A -> mid -> expectedTargetID.
		midRaw, err := getSnapshotDocTx(tx, s.db.Collection(snapshotsCollection).Doc(parentTarget), domain.ErrSnapshotRevisionConflict)
		if err != nil {
			return err
		}
		if ptr.Deref(midRaw.MergedIntoID) != expectedTargetID {
			return domain.ErrSnapshotRevisionConflict
		}
	}

	targetRaw, err := getSnapshotDocTx(tx, s.db.Collection(snapshotsCollection).Doc(expectedTargetID), domain.ErrSnapshotRevisionConflict)
	if err != nil {
		return err
	}
	if ptr.Deref(targetRaw.MergedIntoID) != "" {
		return domain.ErrSnapshotRevisionConflict
	}
	return nil
}

func (s *SnapshotStore) acquireDeleteFence(ctx context.Context, sourceRef *firestore.DocumentRef, now time.Time) (bool, error) {
	sourceMissing := false
	err := s.db.RunTransaction(ctx, func(_ context.Context, tx *firestore.Transaction) error {
		if _, err := tx.Get(sourceRef); err != nil {
			if status.Code(err) == codes.NotFound {
				sourceMissing = true
				return nil
			}
			return err
		}
		return tx.Update(sourceRef, []firestore.Update{
			{Path: "deletingUntil", Value: now.Add(deleteFenceTTL)},
		})
	})
	if err != nil {
		return false, fmt.Errorf("failed to mark source snapshot deleting: %w", err)
	}
	return sourceMissing, nil
}

func (s *SnapshotStore) CreateHistory(ctx context.Context, history domain.HistoryEntry, updatedAt time.Time) (string, error) {
	parentRef := s.db.Collection(snapshotsCollection).Doc(history.ParentID)
	ref := parentRef.Collection(historiesCollection).NewDoc()
	history.ID = ref.ID
	historyDoc := toHistoryDoc(history)
	err := s.db.RunTransaction(ctx, func(_ context.Context, tx *firestore.Transaction) error {
		parentRaw, err := getSnapshotDocTx(tx, parentRef, domain.ErrSnapshotNotFound)
		if err != nil {
			return err
		}
		if parentRaw.isDeleteFenced(updatedAt) {
			return domain.ErrSnapshotNotFound
		}
		return writeHistoryTx(tx, parentRef, ref, historyDoc, updatedAt)
	})
	if err != nil {
		return "", err
	}
	return history.ID, nil
}

func (s *SnapshotStore) CreateHistoryForArchived(ctx context.Context, history domain.HistoryEntry, expectedTargetID string, updatedAt time.Time) (string, error) {
	parentRef := s.db.Collection(snapshotsCollection).Doc(history.ParentID)
	ref := parentRef.Collection(historiesCollection).NewDoc()
	history.ID = ref.ID
	historyDoc := toHistoryDoc(history)

	err := s.db.RunTransaction(ctx, func(_ context.Context, tx *firestore.Transaction) error {
		parentRaw, err := getSnapshotDocTx(tx, parentRef, domain.ErrSnapshotNotFound)
		if err != nil {
			return err
		}
		if parentRaw.isDeleteFenced(updatedAt) {
			return domain.ErrSnapshotNotFound
		}
		if err := s.verifyArchivedForwardingTx(tx, parentRaw, expectedTargetID); err != nil {
			return err
		}
		return writeHistoryTx(tx, parentRef, ref, historyDoc, updatedAt)
	})
	if err != nil {
		return "", err
	}
	return history.ID, nil
}

func (s *SnapshotStore) CopyHistoryToTarget(ctx context.Context, sourceID, targetID string, since time.Time) (copied int, retErr error) {
	if sourceID == "" || targetID == "" || sourceID == targetID {
		return 0, nil
	}
	sourceRef := s.db.Collection(snapshotsCollection).Doc(sourceID)
	targetRef := s.db.Collection(snapshotsCollection).Doc(targetID)

	now := time.Now().UTC()
	sourceMissing, err := s.acquireDeleteFence(ctx, sourceRef, now)
	if err != nil {
		return 0, err
	}
	if sourceMissing {
		return 0, nil
	}
	defer func() {
		if retErr != nil {
			releaseCtx := context.WithoutCancel(ctx)
			_, _ = sourceRef.Update(releaseCtx, []firestore.Update{
				{Path: "deletingUntil", Value: firestore.Delete},
			})
		}
	}()

	targetSnap, err := targetRef.Get(ctx)
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return 0, nil
		}
		return 0, err
	}
	var targetRaw snapshotDoc
	if err := targetSnap.DataTo(&targetRaw); err != nil {
		return 0, err
	}
	if ptr.Deref(targetRaw.MergedIntoID) != "" || targetRaw.isDeleteFenced(now) {
		return 0, domain.ErrSnapshotRevisionConflict
	}

	query := sourceRef.Collection(historiesCollection).Query
	if !since.IsZero() {
		query = query.Where("timestamp", ">=", since)
	}
	iter := query.Documents(ctx)
	defer iter.Stop()

	totalCopied := 0
	var bw *firestore.BulkWriter
	jobs := make([]*firestore.BulkWriterJob, 0, historyCopyBatchSize)
	flush := func() error {
		if bw == nil {
			return nil
		}
		bw.End()
		for _, job := range jobs {
			if _, err := job.Results(); err != nil {
				return fmt.Errorf("failed to copy history to target %s: %w", targetID, err)
			}
		}
		totalCopied += len(jobs)
		bw = nil
		jobs = jobs[:0]
		return nil
	}

	for {
		hDoc, err := iter.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			_ = flush()
			return 0, fmt.Errorf("failed to read source histories: %w", err)
		}
		if !hDoc.Exists() {
			continue
		}
		var raw historyDoc
		if err := hDoc.DataTo(&raw); err != nil {
			_ = flush()
			return 0, fmt.Errorf("failed to decode source history %s: %w", hDoc.Ref.ID, err)
		}
		raw.ParentID = targetID
		if bw == nil {
			bw = s.db.BulkWriter(ctx)
		}
		job, err := bw.Set(targetRef.Collection(historiesCollection).Doc(hDoc.Ref.ID), raw)
		if err != nil {
			_ = flush()
			return 0, fmt.Errorf("failed to enqueue copied history %s: %w", hDoc.Ref.ID, err)
		}
		jobs = append(jobs, job)
		if len(jobs) >= historyCopyBatchSize {
			if err := flush(); err != nil {
				return 0, err
			}
		}
	}
	if err := flush(); err != nil {
		return 0, err
	}
	return totalCopied, nil
}

func (s *SnapshotStore) ListHistoriesInWindow(ctx context.Context, userID, characterID string, minTime, maxTime time.Time) ([]domain.HistoryEntry, error) {
	docs, err := s.db.CollectionGroup(historiesCollection).
		Where("userId", "==", userID).
		Where("characterId", "==", characterID).
		Where("timestamp", ">=", minTime).
		Where("timestamp", "<=", maxTime).
		OrderBy("timestamp", firestore.Desc).
		Documents(ctx).GetAll()
	if err != nil {
		return nil, err
	}
	if len(docs) == 0 {
		return nil, nil
	}
	results := make([]domain.HistoryEntry, 0, len(docs))
	for _, doc := range docs {
		if doc == nil || !doc.Exists() {
			continue
		}
		var raw historyDoc
		if err := doc.DataTo(&raw); err != nil {
			return nil, err
		}
		if raw.ID == "" && doc.Ref != nil {
			raw.ID = doc.Ref.ID
		}
		results = append(results, fromHistoryDoc(raw))
	}
	return results, nil
}

func (s *SnapshotStore) UpdateMetadata(ctx context.Context, snapshotID, name, description string, updatedAt time.Time) error {
	updates := []firestore.Update{
		{Path: "name", Value: name},
		{Path: "description", Value: ptr.NonEmpty(description)},
		{Path: "updatedAt", Value: updatedAt},
	}
	_, err := s.db.Collection(snapshotsCollection).Doc(snapshotID).Update(ctx, updates)
	if status.Code(err) == codes.NotFound {
		return domain.ErrSnapshotNotFound
	}
	return err
}

func (s *SnapshotStore) UpdateFocusIfUnchanged(
	ctx context.Context,
	write coresnapshot.FocusWrite,
	guard *coresnapshot.CharacterSnapshotSetGuard,
) error {
	if s.db == nil || write.SnapshotID == "" {
		return domain.ErrSnapshotNotFound
	}
	if write.Revision.IsZero() {
		return domain.ErrSnapshotRevisionConflict
	}

	col := s.db.Collection(snapshotsCollection)
	updates := focusUpdateFields(write.IsFocused, write.FocusedAt, write.UpdatedAt)
	if guard == nil {
		_, err := col.Doc(write.SnapshotID).Update(ctx, updates, firestore.LastUpdateTime(write.Revision))
		return mapSnapshotWriteError(err)
	}

	err := s.db.RunTransaction(ctx, func(_ context.Context, tx *firestore.Transaction) error {
		observed, err := txVerifyCharacterSnapshotSet(tx, col, *guard)
		if err != nil {
			return err
		}
		if err := txVerifyExpectedRevision(tx, col, observed, write.SnapshotID, write.Revision, domain.ErrSnapshotNotFound); err != nil {
			return err
		}
		return tx.Update(col.Doc(write.SnapshotID), updates)
	})
	return mapSnapshotWriteError(err)
}

func (s *SnapshotStore) UpdateLoadout(ctx context.Context, snapshotID string, loadout domain.Loadout, updatedAt time.Time) error {
	_, err := s.db.Collection(snapshotsCollection).Doc(snapshotID).Update(ctx, []firestore.Update{
		{Path: "loadout", Value: toLoadoutDoc(loadout)},
		{Path: "updatedAt", Value: updatedAt},
	})
	if status.Code(err) == codes.NotFound {
		return domain.ErrSnapshotNotFound
	}
	return err
}

func (s *SnapshotStore) UpdateArmorSetBonuses(ctx context.Context, snapshotID string, bonuses []domain.ArmorSetBonus, updatedAt time.Time) error {
	_, err := s.db.Collection(snapshotsCollection).Doc(snapshotID).Update(ctx, []firestore.Update{
		{Path: "armorSetBonuses", Value: toArmorSetBonusDocs(bonuses)},
		{Path: "updatedAt", Value: updatedAt},
	})
	if status.Code(err) == codes.NotFound {
		return domain.ErrSnapshotNotFound
	}
	return err
}

func (s *SnapshotStore) ApplyMergeBatch(
	ctx context.Context,
	batch coresnapshot.MergeBatchWrite,
	guard *coresnapshot.CharacterSnapshotSetGuard,
) error {
	if s.db == nil || batch.TargetID == "" {
		return domain.ErrSnapshotNotFound
	}
	if batch.TargetRevision.IsZero() {
		return domain.ErrSnapshotRevisionConflict
	}
	for _, src := range batch.Sources {
		if src.Revision.IsZero() {
			return domain.ErrSnapshotRevisionConflict
		}
	}
	for _, child := range batch.RepointChildren {
		if child.Revision.IsZero() {
			return domain.ErrSnapshotRevisionConflict
		}
	}

	col := s.db.Collection(snapshotsCollection)
	err := s.db.RunTransaction(ctx, func(_ context.Context, tx *firestore.Transaction) error {
		var observed map[string]time.Time
		if guard != nil {
			var err error
			observed, err = txVerifyCharacterSnapshotSet(tx, col, *guard)
			if err != nil {
				return err
			}
		}

		if err := txVerifyExpectedRevision(tx, col, observed, batch.TargetID, batch.TargetRevision, domain.ErrSnapshotNotFound); err != nil {
			return err
		}
		for _, src := range batch.Sources {
			if err := txVerifyExpectedRevision(tx, col, observed, src.ID, src.Revision, domain.ErrSnapshotNotFound); err != nil {
				return err
			}
		}
		for _, child := range batch.RepointChildren {
			if err := txVerifyExpectedRevision(tx, col, observed, child.ID, child.Revision, domain.ErrSnapshotRevisionConflict); err != nil {
				return err
			}
		}

		return txApplyMergeBatch(tx, col, batch)
	})
	return mapSnapshotWriteError(err)
}

func txVerifyCharacterSnapshotSet(
	tx *firestore.Transaction,
	col *firestore.CollectionRef,
	guard coresnapshot.CharacterSnapshotSetGuard,
) (map[string]time.Time, error) {
	iter := tx.Documents(
		col.Where("userId", "==", guard.UserID).
			Where("characterId", "==", guard.CharacterID),
	)
	defer iter.Stop()
	docs, err := iter.GetAll()
	if err != nil {
		return nil, err
	}
	if len(docs) != len(guard.ExpectedRevisions) {
		return nil, domain.ErrSnapshotRevisionConflict
	}
	observed := make(map[string]time.Time, len(docs))
	matched := set.New[string]()
	for _, doc := range docs {
		if doc == nil || !doc.Exists() || doc.Ref == nil {
			return nil, domain.ErrSnapshotRevisionConflict
		}
		key := doc.Ref.ID
		expectedRev, ok := guard.ExpectedRevisions[key]
		if !ok {
			rawID, err := doc.DataAt("id")
			if err != nil {
				return nil, domain.ErrSnapshotRevisionConflict
			}
			idStr, isStr := rawID.(string)
			if !isStr || idStr == "" {
				return nil, domain.ErrSnapshotRevisionConflict
			}
			key = idStr
			expectedRev, ok = guard.ExpectedRevisions[key]
		}
		if !ok || !doc.UpdateTime.Equal(expectedRev) || matched.Contains(key) {
			return nil, domain.ErrSnapshotRevisionConflict
		}
		matched.Add(key)
		observed[doc.Ref.ID] = doc.UpdateTime
	}
	return observed, nil
}

func txVerifyExpectedRevision(
	tx *firestore.Transaction,
	col *firestore.CollectionRef,
	observed map[string]time.Time,
	snapshotID string,
	expectedRevision time.Time,
	missingErr error,
) error {
	if expectedRevision.IsZero() {
		return domain.ErrSnapshotRevisionConflict
	}
	if observed != nil {
		if rev, ok := observed[snapshotID]; ok {
			if !rev.Equal(expectedRevision) {
				return domain.ErrSnapshotRevisionConflict
			}
			return nil
		}
	}
	doc, err := tx.Get(col.Doc(snapshotID))
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return missingErr
		}
		return err
	}
	if !doc.UpdateTime.Equal(expectedRevision) {
		return domain.ErrSnapshotRevisionConflict
	}
	return nil
}

func mapSnapshotWriteError(err error) error {
	if err == nil {
		return nil
	}
	switch status.Code(err) {
	case codes.NotFound:
		return domain.ErrSnapshotNotFound
	case codes.FailedPrecondition:
		return domain.ErrSnapshotRevisionConflict
	default:
		return err
	}
}

func focusUpdateFields(isFocused bool, focusedAt *time.Time, updatedAt time.Time) []firestore.Update {
	focusedAtVal := any(firestore.Delete)
	if isFocused && focusedAt != nil {
		focusedAtVal = *focusedAt
	}
	return []firestore.Update{
		{Path: "isFocused", Value: isFocused},
		{Path: "focusedAt", Value: focusedAtVal},
		{Path: "updatedAt", Value: updatedAt},
	}
}

func txApplyMergeBatch(
	tx *firestore.Transaction,
	col *firestore.CollectionRef,
	batch coresnapshot.MergeBatchWrite,
) error {
	for _, src := range batch.Sources {
		if err := tx.Update(col.Doc(src.ID), []firestore.Update{
			{Path: "mergedIntoId", Value: batch.TargetID},
			{Path: "mergedAt", Value: batch.MergedAt},
			{Path: "updatedAt", Value: batch.MergedAt},
			{Path: "mergedFromIds", Value: firestore.Delete},
			{Path: "isFocused", Value: false},
			{Path: "focusedAt", Value: firestore.Delete},
		}); err != nil {
			return err
		}
	}

	for _, child := range batch.RepointChildren {
		if err := tx.Update(col.Doc(child.ID), []firestore.Update{
			{Path: "mergedIntoId", Value: batch.TargetID},
			{Path: "updatedAt", Value: batch.MergedAt},
		}); err != nil {
			return err
		}
	}

	targetUpdates := []firestore.Update{
		{Path: "mergedFromIds", Value: batch.TargetMergedFromIDs},
		{Path: "updatedAt", Value: batch.MergedAt},
	}
	if len(batch.PendingRebindSourceIDs) > 0 {
		targetUpdates = append(targetUpdates, firestore.Update{Path: "pendingRebindSourceIds", Value: batch.PendingRebindSourceIDs})
	}
	if batch.TargetSetFocus && batch.TargetFocusedAt != nil {
		targetUpdates = append(targetUpdates,
			firestore.Update{Path: "isFocused", Value: true},
			firestore.Update{Path: "focusedAt", Value: *batch.TargetFocusedAt},
		)
	}
	return tx.Update(col.Doc(batch.TargetID), targetUpdates)
}

func (s *SnapshotStore) ClearPendingRebindsIfUnchanged(ctx context.Context, targetSnapshotID string, revision time.Time) error {
	if s.db == nil || targetSnapshotID == "" {
		return domain.ErrSnapshotNotFound
	}
	if revision.IsZero() {
		return domain.ErrSnapshotRevisionConflict
	}
	_, err := s.db.Collection(snapshotsCollection).Doc(targetSnapshotID).Update(ctx,
		[]firestore.Update{{Path: "pendingRebindSourceIds", Value: firestore.Delete}}, firestore.LastUpdateTime(revision))
	return mapSnapshotWriteError(err)
}

func (s *SnapshotStore) ApplyRestoreBatch(
	ctx context.Context,
	batch coresnapshot.RestoreBatchWrite,
) error {
	if s.db == nil {
		return domain.ErrSnapshotNotFound
	}
	if err := batch.Validate(); err != nil {
		return err
	}

	col := s.db.Collection(snapshotsCollection)
	err := s.db.RunTransaction(ctx, func(_ context.Context, tx *firestore.Transaction) error {
		srcSnap, err := tx.Get(col.Doc(batch.SourceID))
		if err != nil {
			if status.Code(err) == codes.NotFound {
				return domain.ErrSnapshotNotFound
			}
			return err
		}
		if !srcSnap.UpdateTime.Equal(batch.SourceRevision) {
			return domain.ErrSnapshotRevisionConflict
		}
		var srcRaw snapshotDoc
		if err := srcSnap.DataTo(&srcRaw); err != nil {
			return err
		}
		if err := batch.ValidateSource(srcRaw.isDeleteFenced(batch.UpdatedAt)); err != nil {
			return err
		}
		for _, target := range batch.Targets {
			if err := txVerifyExpectedRevision(tx, col, nil, target.ID, target.Revision, domain.ErrSnapshotRevisionConflict); err != nil {
				return err
			}
		}
		return txApplyRestoreBatch(tx, col, batch)
	})
	return mapSnapshotWriteError(err)
}

func txApplyRestoreBatch(
	tx *firestore.Transaction,
	col *firestore.CollectionRef,
	batch coresnapshot.RestoreBatchWrite,
) error {
	if err := tx.Update(col.Doc(batch.SourceID), []firestore.Update{
		{Path: "mergedIntoId", Value: firestore.Delete},
		{Path: "mergedAt", Value: firestore.Delete},
		{Path: "updatedAt", Value: batch.UpdatedAt},
	}); err != nil {
		return err
	}
	for _, target := range batch.Targets {
		mergedFromVal := any(firestore.Delete)
		if len(target.MergedFromIDs) > 0 {
			mergedFromVal = target.MergedFromIDs
		}
		if err := tx.Update(col.Doc(target.ID), []firestore.Update{
			{Path: "mergedFromIds", Value: mergedFromVal},
			{Path: "updatedAt", Value: batch.UpdatedAt},
		}); err != nil {
			return err
		}
	}
	return nil
}

func (s *SnapshotStore) ApplyMakePrimaryBatch(
	ctx context.Context,
	batch coresnapshot.MakePrimaryBatchWrite,
) error {
	if s.db == nil {
		return domain.ErrSnapshotNotFound
	}
	if err := batch.Validate(); err != nil {
		return err
	}

	col := s.db.Collection(snapshotsCollection)
	err := s.db.RunTransaction(ctx, func(_ context.Context, tx *firestore.Transaction) error {
		refs := make([]*firestore.DocumentRef, 0, 2+len(batch.Siblings))
		refs = append(refs, col.Doc(batch.NewPrimaryID), col.Doc(batch.OldPrimaryID))
		for _, sib := range batch.Siblings {
			refs = append(refs, col.Doc(sib.ID))
		}
		snaps, err := tx.GetAll(refs)
		if err != nil {
			return err
		}

		newSnap := snaps[0]
		if !newSnap.Exists() {
			return domain.ErrSnapshotNotFound
		}
		if !newSnap.UpdateTime.Equal(batch.NewPrimaryRevision) {
			return domain.ErrSnapshotRevisionConflict
		}
		var newRaw snapshotDoc
		if err := newSnap.DataTo(&newRaw); err != nil {
			return err
		}
		if err := batch.ValidateNewPrimary(newRaw.isDeleteFenced(batch.UpdatedAt)); err != nil {
			return err
		}
		if newRaw.MergedIntoID == nil || *newRaw.MergedIntoID != batch.OldPrimaryID {
			return domain.ErrSnapshotRevisionConflict
		}

		oldSnap := snaps[1]
		if !oldSnap.Exists() {
			return domain.ErrSnapshotNotFound
		}
		if !oldSnap.UpdateTime.Equal(batch.OldPrimaryRevision) {
			return domain.ErrSnapshotRevisionConflict
		}
		var oldRaw snapshotDoc
		if err := oldSnap.DataTo(&oldRaw); err != nil {
			return err
		}
		if oldRaw.isDeleteFenced(batch.UpdatedAt) {
			return domain.ErrSnapshotRevisionConflict
		}
		if oldRaw.MergedIntoID != nil && *oldRaw.MergedIntoID != "" {
			return domain.ErrSnapshotRevisionConflict
		}

		for i, sib := range batch.Siblings {
			sibSnap := snaps[2+i]
			if !sibSnap.Exists() {
				return domain.ErrSnapshotRevisionConflict
			}
			if !sibSnap.UpdateTime.Equal(sib.Revision) {
				return domain.ErrSnapshotRevisionConflict
			}
			var sibRaw snapshotDoc
			if err := sibSnap.DataTo(&sibRaw); err != nil {
				return err
			}
			if sibRaw.isDeleteFenced(batch.UpdatedAt) {
				return domain.ErrSnapshotRevisionConflict
			}
			if sibRaw.MergedIntoID == nil || *sibRaw.MergedIntoID != batch.OldPrimaryID {
				return domain.ErrSnapshotRevisionConflict
			}
		}

		return txApplyMakePrimaryBatch(tx, col, batch)
	})
	return mapSnapshotWriteError(err)
}

func txApplyMakePrimaryBatch(
	tx *firestore.Transaction,
	col *firestore.CollectionRef,
	batch coresnapshot.MakePrimaryBatchWrite,
) error {
	newUpdates := append(focusUpdateFields(batch.TransferFocus, batch.FocusedAt, batch.UpdatedAt),
		firestore.Update{Path: "mergedIntoId", Value: firestore.Delete},
		firestore.Update{Path: "mergedAt", Value: firestore.Delete},
		firestore.Update{Path: "mergedFromIds", Value: batch.MergedFromIDs},
	)
	if err := tx.Update(col.Doc(batch.NewPrimaryID), newUpdates); err != nil {
		return err
	}

	oldUpdates := []firestore.Update{
		{Path: "mergedIntoId", Value: batch.NewPrimaryID},
		{Path: "mergedAt", Value: batch.UpdatedAt},
		{Path: "mergedFromIds", Value: firestore.Delete},
		{Path: "isFocused", Value: false},
		{Path: "focusedAt", Value: firestore.Delete},
		{Path: "updatedAt", Value: batch.UpdatedAt},
	}
	if err := tx.Update(col.Doc(batch.OldPrimaryID), oldUpdates); err != nil {
		return err
	}

	for _, sib := range batch.Siblings {
		// Preserve each sibling's existing mergedAt timestamp on repoint.
		if err := tx.Update(col.Doc(sib.ID), []firestore.Update{
			{Path: "mergedIntoId", Value: batch.NewPrimaryID},
			{Path: "updatedAt", Value: batch.UpdatedAt},
		}); err != nil {
			return err
		}
	}
	return nil
}

func (s *SnapshotStore) ClearMergeArchiveFields(ctx context.Context, snapshotID string, updatedAt time.Time) error {
	_, err := s.db.Collection(snapshotsCollection).Doc(snapshotID).Update(ctx, []firestore.Update{
		{Path: "mergedIntoId", Value: firestore.Delete},
		{Path: "mergedAt", Value: firestore.Delete},
		{Path: "updatedAt", Value: updatedAt},
	})
	if status.Code(err) == codes.NotFound {
		return nil
	}
	return err
}

func (s *SnapshotStore) RemoveMergedFromID(ctx context.Context, targetID, sourceID string) error {
	_, err := s.db.Collection(snapshotsCollection).Doc(targetID).Update(ctx, []firestore.Update{
		{Path: "mergedFromIds", Value: firestore.ArrayRemove(sourceID)},
	})
	if status.Code(err) == codes.NotFound {
		return nil
	}
	return err
}

func (s *SnapshotStore) DeleteSnapshotAndHistory(ctx context.Context, snapshotID string) error {
	docRef := s.db.Collection(snapshotsCollection).Doc(snapshotID)
	log := clog.Group(ctx, "snapshotStore.delete")
	historyDocs, err := docRef.Collection(historiesCollection).Select().Documents(ctx).GetAll()
	if err != nil {
		log.Warning("snapshotHistoryUnavailable", nil)
	} else {
		deletedHistoryCount := 0
		failedHistoryCount := 0
		if len(historyDocs) > 0 {
			bw := s.db.BulkWriter(ctx)
			jobs := make([]*firestore.BulkWriterJob, 0, len(historyDocs))
			for _, hDoc := range historyDocs {
				job, err := bw.Delete(hDoc.Ref)
				if err != nil {
					failedHistoryCount++
					continue
				}
				jobs = append(jobs, job)
			}
			bw.End()
			for _, job := range jobs {
				if _, err := job.Results(); err != nil {
					failedHistoryCount++
				} else {
					deletedHistoryCount++
				}
			}
		}
		log.Fields(clog.Fields{
			"historyCount":        len(historyDocs),
			"deletedHistoryCount": deletedHistoryCount,
			"failedHistoryCount":  failedHistoryCount,
		})
	}

	if _, err := docRef.Delete(ctx); err != nil {
		return fmt.Errorf("failed to delete snapshot: %w", err)
	}
	return nil
}

func decodeSnapshotDocsWithMeta(docs []*firestore.DocumentSnapshot) ([]domain.SnapshotWithMeta, error) {
	results := make([]domain.SnapshotWithMeta, 0, len(docs))
	for _, doc := range docs {
		if doc == nil || !doc.Exists() {
			continue
		}
		meta, err := decodeSnapshotWithMeta(doc)
		if err != nil {
			return nil, err
		}
		results = append(results, meta)
	}
	return results, nil
}

func decodeSnapshotWithMeta(doc *firestore.DocumentSnapshot) (domain.SnapshotWithMeta, error) {
	snap, err := decodeSnapshotDoc(doc)
	if err != nil {
		return domain.SnapshotWithMeta{}, err
	}
	return domain.SnapshotWithMeta{
		Revision: doc.UpdateTime,
		Snapshot: snap,
	}, nil
}

func decodeSnapshotDocs(docs []*firestore.DocumentSnapshot) ([]domain.CharacterSnapshot, error) {
	results := make([]domain.CharacterSnapshot, 0, len(docs))
	for _, doc := range docs {
		if doc == nil || !doc.Exists() {
			continue
		}
		snap, err := decodeSnapshotDoc(doc)
		if err != nil {
			return nil, err
		}
		results = append(results, snap)
	}
	return results, nil
}

func decodeSnapshotDoc(doc *firestore.DocumentSnapshot) (domain.CharacterSnapshot, error) {
	var raw snapshotDoc
	if err := doc.DataTo(&raw); err != nil {
		return domain.CharacterSnapshot{}, err
	}
	if raw.ID == "" && doc.Ref != nil {
		raw.ID = doc.Ref.ID
	}
	return fromSnapshotDoc(raw), nil
}

func toSnapshotDoc(snap domain.CharacterSnapshot) snapshotDoc {
	doc := snapshotDoc{
		ID:           snap.ID,
		Name:         snap.Name,
		Description:  ptr.NonEmpty(snap.Description),
		UserID:       snap.UserID,
		Hash:         snap.Hash,
		CharacterID:  snap.CharacterID,
		CreatedAt:    snap.CreatedAt,
		UpdatedAt:    snap.UpdatedAt,
		Loadout:      toLoadoutDoc(snap.Loadout),
		MergedIntoID: ptr.NonEmpty(snap.MergedIntoID),
		MergedAt:     snap.MergedAt,
		IsFocused:    snap.IsActiveFocus(),
		FocusedAt:    snap.ActiveFocusedAt(),

		PendingRebindSourceIDs: slices.Clone(snap.PendingRebindSourceIDs),
	}
	if snap.Stats != nil {
		stats := make(map[string]classStatDoc, len(snap.Stats))
		for k, st := range snap.Stats {
			stats[k] = classStatDoc{
				Name:            st.Name,
				Description:     st.Description,
				Icon:            st.Icon,
				HasIcon:         st.HasIcon,
				StatCategory:    st.StatCategory,
				AggregationType: st.AggregationType,
				Value:           st.Value,
			}
		}
		doc.Stats = &stats
	}
	if len(snap.MergedFromIDs) > 0 {
		ids := make([]string, len(snap.MergedFromIDs))
		copy(ids, snap.MergedFromIDs)
		doc.MergedFromIDs = &ids
	}
	if len(snap.ArmorSetBonuses) > 0 {
		bonuses := toArmorSetBonusDocs(snap.ArmorSetBonuses)
		doc.ArmorSetBonuses = &bonuses
	}
	return doc
}

func fromSnapshotDoc(raw snapshotDoc) domain.CharacterSnapshot {
	snap := domain.CharacterSnapshot{
		ID:           raw.ID,
		Name:         raw.Name,
		Description:  ptr.Deref(raw.Description),
		UserID:       raw.UserID,
		Hash:         raw.Hash,
		CharacterID:  raw.CharacterID,
		CreatedAt:    raw.CreatedAt,
		UpdatedAt:    raw.UpdatedAt,
		Loadout:      fromLoadoutDoc(raw.Loadout),
		MergedIntoID: ptr.Deref(raw.MergedIntoID),
		MergedAt:     raw.MergedAt,
		IsFocused:    raw.IsFocused,

		PendingRebindSourceIDs: slices.Clone(raw.PendingRebindSourceIDs),
	}
	if raw.FocusedAt != nil {
		snap.FocusedAt = new(*raw.FocusedAt)
	}
	if raw.Stats != nil {
		stats := make(map[string]domain.ClassStat, len(*raw.Stats))
		for k, st := range *raw.Stats {
			stats[k] = domain.ClassStat{
				Name:            st.Name,
				Description:     st.Description,
				Icon:            st.Icon,
				HasIcon:         st.HasIcon,
				StatCategory:    st.StatCategory,
				AggregationType: st.AggregationType,
				Value:           st.Value,
			}
		}
		snap.Stats = stats
	}
	if raw.MergedFromIDs != nil && len(*raw.MergedFromIDs) > 0 {
		ids := make([]string, len(*raw.MergedFromIDs))
		copy(ids, *raw.MergedFromIDs)
		snap.MergedFromIDs = ids
	}
	if raw.ArmorSetBonuses != nil && len(*raw.ArmorSetBonuses) > 0 {
		snap.ArmorSetBonuses = fromArmorSetBonusDocs(*raw.ArmorSetBonuses)
	}
	return snap
}

func toLoadoutDoc(loadout domain.Loadout) map[string]itemSnapshotDoc {
	out := make(map[string]itemSnapshotDoc, len(loadout))
	for k, item := range loadout {
		var bucketHash *int64
		if item.BucketHash != nil {
			b := *item.BucketHash
			bucketHash = &b
		}
		out[k] = itemSnapshotDoc{
			BucketHash:     bucketHash,
			ItemProperties: toItemPropertiesDoc(item.Details),
			InstanceID:     item.InstanceID,
			ItemHash:       item.ItemHash,
			Name:           item.Name,
		}
	}
	return out
}

func fromLoadoutDoc(raw map[string]itemSnapshotDoc) domain.Loadout {
	out := make(domain.Loadout, len(raw))
	for k, item := range raw {
		var bucketHash *int64
		if item.BucketHash != nil {
			b := *item.BucketHash
			bucketHash = &b
		}
		out[k] = domain.ItemSnapshot{
			InstanceID: item.InstanceID,
			Name:       item.Name,
			ItemHash:   item.ItemHash,
			BucketHash: bucketHash,
			Details:    fromItemPropertiesDoc(item.ItemProperties),
		}
	}
	return out
}

func toArmorSetBonusDocs(bonuses []domain.ArmorSetBonus) []armorSetBonusDoc {
	out := make([]armorSetBonusDoc, 0, len(bonuses))
	for _, b := range bonuses {
		perks := make([]armorSetBonusPerkDoc, 0, len(b.ActivePerks))
		for _, p := range b.ActivePerks {
			perks = append(perks, armorSetBonusPerkDoc{
				Description:      ptr.NonEmpty(p.Description),
				Hash:             p.Hash,
				IconPath:         ptr.NonEmpty(p.IconPath),
				Name:             p.Name,
				RequiredSetCount: p.RequiredSetCount,
			})
		}
		out = append(out, armorSetBonusDoc{
			ActiveCount: b.ActiveCount,
			ActivePerks: perks,
			SetHash:     b.SetHash,
			SetName:     b.SetName,
		})
	}
	return out
}

func fromArmorSetBonusDocs(raw []armorSetBonusDoc) []domain.ArmorSetBonus {
	out := make([]domain.ArmorSetBonus, 0, len(raw))
	for _, b := range raw {
		perks := make([]domain.ArmorSetBonusPerk, 0, len(b.ActivePerks))
		for _, p := range b.ActivePerks {
			perks = append(perks, domain.ArmorSetBonusPerk{
				RequiredSetCount: p.RequiredSetCount,
				Hash:             p.Hash,
				Name:             p.Name,
				Description:      ptr.Deref(p.Description),
				IconPath:         ptr.Deref(p.IconPath),
			})
		}
		out = append(out, domain.ArmorSetBonus{
			SetHash:     b.SetHash,
			SetName:     b.SetName,
			ActiveCount: b.ActiveCount,
			ActivePerks: perks,
		})
	}
	return out
}

func toHistoryDoc(h domain.HistoryEntry) historyDoc {
	var items map[string]itemStateMetaDoc
	if len(h.Meta.Items) > 0 {
		items = make(map[string]itemStateMetaDoc, len(h.Meta.Items))
		for k, v := range h.Meta.Items {
			var doc itemStateMetaDoc
			if v.State != nil {
				doc.State = new(*v.State)
			}
			if v.GearTier != nil {
				doc.GearTier = new(*v.GearTier)
			}
			items[k] = doc
		}
	}
	return historyDoc{
		ID:          h.ID,
		UserID:      h.UserID,
		CharacterID: h.CharacterID,
		ParentID:    h.ParentID,
		Timestamp:   h.Timestamp,
		Meta: historyMetaDoc{
			KineticID: h.Meta.KineticID,
			EnergyID:  h.Meta.EnergyID,
			PowerID:   h.Meta.PowerID,
			Items:     items,
		},
	}
}

func fromHistoryDoc(raw historyDoc) domain.HistoryEntry {
	var items map[string]domain.ItemStateMeta
	if len(raw.Meta.Items) > 0 {
		items = make(map[string]domain.ItemStateMeta, len(raw.Meta.Items))
		for k, v := range raw.Meta.Items {
			var meta domain.ItemStateMeta
			if v.State != nil {
				meta.State = new(*v.State)
			}
			if v.GearTier != nil {
				meta.GearTier = new(*v.GearTier)
			}
			items[k] = meta
		}
	}
	return domain.HistoryEntry{
		ID:          raw.ID,
		UserID:      raw.UserID,
		CharacterID: raw.CharacterID,
		ParentID:    raw.ParentID,
		Timestamp:   raw.Timestamp,
		Meta: domain.HistoryMeta{
			KineticID: raw.Meta.KineticID,
			EnergyID:  raw.Meta.EnergyID,
			PowerID:   raw.Meta.PowerID,
			Items:     items,
		},
	}
}
