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
	"time"

	"cloud.google.com/go/firestore"
	clog "github.com/Shannor/canonical-logger"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	snapshotsCollection = "snapshots"
	historiesCollection = "histories"
	snapshotInBatchSize = 30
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

type historyMetaDoc struct {
	KineticID string `firestore:"kineticId"`
	EnergyID  string `firestore:"energyId"`
	PowerID   string `firestore:"powerId"`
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
	clog.WithGroupField(ctx, "snapshotStore.getByHash", "hash", hashes[0])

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
		clog.WithGroupField(ctx, "snapshotStore.getByHash", "found", false)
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
			clog.WithGroupFields(ctx, "snapshotStore.getByHash", clog.Fields{
				"found":      true,
				"snapshotId": snap.ID,
			})
			return &snap, nil
		}
	}

	clog.WithGroupField(ctx, "snapshotStore.getByHash", "found", false)
	return nil, nil
}

func (s *SnapshotStore) Get(ctx context.Context, snapshotID string) (domain.CharacterSnapshot, error) {
	if snapshotID == "" {
		return domain.CharacterSnapshot{}, domain.ErrSnapshotNotFound
	}
	doc, err := s.db.Collection(snapshotsCollection).Doc(snapshotID).Get(ctx)
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return domain.CharacterSnapshot{}, domain.ErrSnapshotNotFound
		}
		return domain.CharacterSnapshot{}, err
	}
	return decodeSnapshotDoc(doc)
}

func (s *SnapshotStore) ListByCharacter(ctx context.Context, userID, characterID string) ([]domain.CharacterSnapshot, error) {
	docs, err := s.db.Collection(snapshotsCollection).
		Where("userId", "==", userID).
		Where("characterId", "==", characterID).
		Documents(ctx).GetAll()
	if err != nil {
		return nil, fmt.Errorf("failed to query snapshots: %w", err)
	}
	snapshots, err := decodeSnapshotDocs(docs)
	if err != nil {
		return nil, fmt.Errorf("failed to parse snapshots: %w", err)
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
	uniqueIDs := utils.UniqueNonZero(snapshotIDs)
	if s.db == nil || len(uniqueIDs) == 0 {
		return []domain.CharacterSnapshot{}, nil
	}

	col := s.db.Collection(snapshotsCollection)
	results := make([]domain.CharacterSnapshot, 0, len(uniqueIDs))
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
		decoded, err := decodeSnapshotDocs(docs)
		if err != nil {
			return nil, err
		}
		for _, snap := range decoded {
			foundIDs.Add(snap.ID)
			results = append(results, snap)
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
			fallbackDecoded, err := decodeSnapshotDocs(fallbackDocs)
			if err != nil {
				return nil, err
			}
			for _, snap := range fallbackDecoded {
				if !foundIDs.Contains(snap.ID) {
					foundIDs.Add(snap.ID)
					results = append(results, snap)
				}
			}
		}
	}

	return results, nil
}

func (s *SnapshotStore) CreateHistory(ctx context.Context, history domain.HistoryEntry, updatedAt time.Time) (string, error) {
	parentRef := s.db.Collection(snapshotsCollection).Doc(history.ParentID)
	ref := parentRef.Collection(historiesCollection).NewDoc()
	history.ID = ref.ID
	historyDoc := toHistoryDoc(history)
	err := s.db.RunTransaction(ctx, func(_ context.Context, tx *firestore.Transaction) error {
		if _, err := tx.Get(parentRef); err != nil {
			if status.Code(err) == codes.NotFound {
				return domain.ErrSnapshotNotFound
			}
			return err
		}
		if err := tx.Update(parentRef, []firestore.Update{
			{Path: "updatedAt", Value: updatedAt},
		}); err != nil {
			if status.Code(err) == codes.NotFound {
				return domain.ErrSnapshotNotFound
			}
			return err
		}
		return tx.Set(ref, historyDoc)
	})
	if err != nil {
		return "", err
	}
	return history.ID, nil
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

func (s *SnapshotStore) SetFocus(
	ctx context.Context,
	userID, snapshotID string,
	isFocused bool,
	maxFocused int,
	now time.Time,
) (domain.CharacterSnapshot, error) {
	col := s.db.Collection(snapshotsCollection)

	var result domain.CharacterSnapshot
	err := s.db.RunTransaction(ctx, func(_ context.Context, tx *firestore.Transaction) error {
		snap, err := txGetSnapshot(tx, col, snapshotID)
		if err != nil {
			return err
		}

		var peers []domain.CharacterSnapshot
		if needsCharacterFocusCapCheck(snap, userID, isFocused) {
			peers, err = txListCharacterSnapshots(tx, col, userID, snap.CharacterID)
			if err != nil {
				return err
			}
		}

		updated, changed, err := coresnapshot.ResolveFocusUpdate(snap, peers, userID, isFocused, maxFocused, now)
		if err != nil {
			return err
		}
		result = updated
		if !changed {
			return nil
		}
		return tx.Update(col.Doc(snapshotID), focusUpdateFields(updated.IsFocused, updated.FocusedAt, updated.UpdatedAt))
	})
	if err != nil {
		return domain.CharacterSnapshot{}, err
	}
	return result, nil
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

func (s *SnapshotStore) CommitMerge(ctx context.Context, commit coresnapshot.MergeCommit) (domain.CharacterSnapshot, bool, error) {
	col := s.db.Collection(snapshotsCollection)

	var (
		mergedTarget     domain.CharacterSnapshot
		focusTransferred bool
	)
	err := s.db.RunTransaction(ctx, func(_ context.Context, tx *firestore.Transaction) error {
		target, err := txGetSnapshot(tx, col, commit.TargetSnapshotID)
		if err != nil {
			return err
		}

		sources, candidateChildren, anySourceFocused, err := txLoadMergeSources(tx, col, target.ID, commit.SourceSnapshotIDs)
		if err != nil {
			return err
		}

		existingChildren, err := txFilterExistingSnapshots(tx, col, candidateChildren)
		if err != nil {
			return err
		}

		var peers []domain.CharacterSnapshot
		if anySourceFocused && !target.IsFocused && target.UserID == commit.UserID && !target.IsArchived() {
			peers, err = txListCharacterSnapshots(tx, col, commit.UserID, target.CharacterID)
			if err != nil {
				return err
			}
		}

		plan, err := coresnapshot.ResolveMergeCommit(target, sources, peers, commit)
		if err != nil {
			return err
		}
		if err := txApplyMergePlan(tx, col, commit, plan, existingChildren); err != nil {
			return err
		}

		mergedTarget = plan.Target
		focusTransferred = plan.TransferFocus
		return nil
	})
	if err != nil {
		return domain.CharacterSnapshot{}, false, err
	}
	return mergedTarget, focusTransferred, nil
}

func needsCharacterFocusCapCheck(snap domain.CharacterSnapshot, userID string, isFocused bool) bool {
	return isFocused && snap.UserID == userID && !snap.IsArchived() && (!snap.IsFocused || snap.FocusedAt == nil)
}

func txGetSnapshot(tx *firestore.Transaction, col *firestore.CollectionRef, snapshotID string) (domain.CharacterSnapshot, error) {
	doc, err := tx.Get(col.Doc(snapshotID))
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return domain.CharacterSnapshot{}, domain.ErrSnapshotNotFound
		}
		return domain.CharacterSnapshot{}, err
	}
	return decodeSnapshotDoc(doc)
}

func txListCharacterSnapshots(tx *firestore.Transaction, col *firestore.CollectionRef, userID, characterID string) ([]domain.CharacterSnapshot, error) {
	iter := tx.Documents(
		col.Where("userId", "==", userID).
			Where("characterId", "==", characterID),
	)
	defer iter.Stop()
	docs, err := iter.GetAll()
	if err != nil {
		return nil, err
	}
	return decodeSnapshotDocs(docs)
}

func txLoadMergeSources(
	tx *firestore.Transaction,
	col *firestore.CollectionRef,
	targetID string,
	sourceIDs []string,
) ([]domain.CharacterSnapshot, []string, bool, error) {
	sources := make([]domain.CharacterSnapshot, 0, len(sourceIDs))
	var candidateChildren []string
	anySourceFocused := false

	for _, srcID := range sourceIDs {
		src, err := txGetSnapshot(tx, col, srcID)
		if err != nil {
			return nil, nil, false, err
		}
		if src.IsActiveFocus() {
			anySourceFocused = true
		}
		for _, childID := range src.MergedFromIDs {
			if childID != "" && childID != targetID {
				candidateChildren = append(candidateChildren, childID)
			}
		}
		sources = append(sources, src)
	}
	return sources, utils.UniqueNonZero(candidateChildren), anySourceFocused, nil
}

func txFilterExistingSnapshots(tx *firestore.Transaction, col *firestore.CollectionRef, ids []string) (*set.Set[string], error) {
	existing := set.New[string]()
	for _, id := range ids {
		if _, err := tx.Get(col.Doc(id)); err != nil {
			if status.Code(err) == codes.NotFound {
				continue
			}
			return nil, err
		}
		existing.Add(id)
	}
	return existing, nil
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

func txApplyMergePlan(
	tx *firestore.Transaction,
	col *firestore.CollectionRef,
	commit coresnapshot.MergeCommit,
	plan coresnapshot.MergeCommitPlan,
	existingChildren *set.Set[string],
) error {
	for _, srcID := range plan.SourceIDs {
		if err := tx.Update(col.Doc(srcID), []firestore.Update{
			{Path: "mergedIntoId", Value: commit.TargetSnapshotID},
			{Path: "mergedAt", Value: commit.MergedAt},
			{Path: "updatedAt", Value: commit.MergedAt},
			{Path: "mergedFromIds", Value: firestore.Delete},
			{Path: "isFocused", Value: false},
			{Path: "focusedAt", Value: firestore.Delete},
		}); err != nil {
			return err
		}
	}

	for _, childID := range plan.RepointChildIDs {
		if !existingChildren.Contains(childID) {
			continue
		}
		if err := tx.Update(col.Doc(childID), []firestore.Update{
			{Path: "mergedIntoId", Value: commit.TargetSnapshotID},
			{Path: "updatedAt", Value: commit.MergedAt},
		}); err != nil {
			return err
		}
	}

	targetUpdates := []firestore.Update{
		{Path: "mergedFromIds", Value: plan.MergedFromIDs},
		{Path: "updatedAt", Value: commit.MergedAt},
	}
	if plan.TransferFocus && plan.TransferFocusedAt != nil {
		targetUpdates = append(targetUpdates,
			firestore.Update{Path: "isFocused", Value: true},
			firestore.Update{Path: "focusedAt", Value: *plan.TransferFocusedAt},
		)
	}
	return tx.Update(col.Doc(commit.TargetSnapshotID), targetUpdates)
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
	historyDocs, err := docRef.Collection(historiesCollection).Select().Documents(ctx).GetAll()
	if err != nil {
		clog.WithGroupField(ctx, "snapshotStore.delete", "warning", "failed to fetch snapshot history subcollection")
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
		clog.WithGroupFields(ctx, "snapshotStore.delete", clog.Fields{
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
		},
	}
}

func fromHistoryDoc(raw historyDoc) domain.HistoryEntry {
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
		},
	}
}
