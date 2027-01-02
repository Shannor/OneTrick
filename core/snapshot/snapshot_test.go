package snapshot_test

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"oneTrick/core/domain"
	"oneTrick/core/inventory"
	"oneTrick/core/snapshot"
	"reflect"
	"slices"
	"strconv"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

type memSnapshotStore struct {
	mu                        sync.Mutex
	docs                      map[string]domain.CharacterSnapshot
	revisions                 map[string]time.Time
	histories                 map[string][]domain.HistoryEntry
	deleting                  map[string]bool
	nextSeq                   int
	revClock                  time.Time
	lookupDelay               time.Duration
	characterLookupErr        error
	applyMergeErr             error
	updateFocusErr            error
	beforeFocusWrite          func(attempt int)
	beforeMergeWrite          func(attempt int)
	beforeMakePrimaryWrite    func()
	beforeApplyRestore        func()
	beforeArchiveHistoryWrite func()
	beforeCopyHistory         func(sourceID, targetID string)
	focusWriteAttempts        int
	mergeWriteAttempts        int
}

func newMemSnapshotStore(initial ...domain.CharacterSnapshot) *memSnapshotStore {
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	m := &memSnapshotStore{
		docs:      make(map[string]domain.CharacterSnapshot),
		revisions: make(map[string]time.Time),
		histories: make(map[string][]domain.HistoryEntry),
		revClock:  base,
	}
	for _, s := range initial {
		m.docs[s.ID] = cloneSnap(s)
		m.bumpRevisionLocked(s.ID)
	}
	return m
}

func (m *memSnapshotStore) bumpRevisionLocked(id string) time.Time {
	m.revClock = m.revClock.Add(time.Microsecond)
	m.revisions[id] = m.revClock
	return m.revClock
}

func (m *memSnapshotStore) metaLocked(id string) domain.SnapshotWithMeta {
	return domain.SnapshotWithMeta{
		Revision: m.revisions[id],
		Snapshot: cloneSnap(m.docs[id]),
	}
}

func cloneSnap(s domain.CharacterSnapshot) domain.CharacterSnapshot {
	cp := s
	if s.MergedAt != nil {
		t := *s.MergedAt
		cp.MergedAt = &t
	}
	if s.FocusedAt != nil {
		t := *s.FocusedAt
		cp.FocusedAt = &t
	}
	cp.MergedFromIDs = slices.Clone(s.MergedFromIDs)
	cp.PendingRebindSourceIDs = slices.Clone(s.PendingRebindSourceIDs)
	cp.Stats = maps.Clone(s.Stats)
	if s.Loadout != nil {
		cp.Loadout = maps.Clone(s.Loadout)
	}
	if s.ArmorSetBonuses != nil {
		bonuses := make([]domain.ArmorSetBonus, len(s.ArmorSetBonuses))
		for i, b := range s.ArmorSetBonuses {
			bCopy := b
			bCopy.ActivePerks = slices.Clone(b.ActivePerks)
			bonuses[i] = bCopy
		}
		cp.ArmorSetBonuses = bonuses
	}
	return cp
}

func (m *memSnapshotStore) Create(_ context.Context, snap domain.CharacterSnapshot) (domain.CharacterSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if snap.ID == "" {
		m.nextSeq++
		snap.ID = fmt.Sprintf("snap-gen-%d", m.nextSeq)
	}
	m.docs[snap.ID] = cloneSnap(snap)
	m.bumpRevisionLocked(snap.ID)
	return cloneSnap(snap), nil
}

func (m *memSnapshotStore) GetByHashes(_ context.Context, hashes []string) (*domain.CharacterSnapshot, error) {
	if m.lookupDelay > 0 {
		time.Sleep(m.lookupDelay)
	}
	for _, h := range hashes {
		for _, doc := range m.docs {
			if doc.Hash == h {
				cp := cloneSnap(doc)
				return &cp, nil
			}
		}
	}
	return nil, nil
}

func (m *memSnapshotStore) GetByCharacterHashes(_ context.Context, userID, characterID string, hashes []string) (*domain.CharacterSnapshot, error) {
	if m.characterLookupErr != nil {
		return nil, m.characterLookupErr
	}
	for _, hash := range hashes {
		for _, doc := range m.docs {
			if doc.UserID == userID && doc.CharacterID == characterID && doc.Hash == hash {
				return new(cloneSnap(doc)), nil
			}
		}
	}
	return nil, nil
}

func (m *memSnapshotStore) Get(_ context.Context, snapshotID string) (domain.CharacterSnapshot, error) {
	meta, err := m.GetWithMeta(context.Background(), snapshotID)
	if err != nil {
		return domain.CharacterSnapshot{}, err
	}
	return meta.Snapshot, nil
}

func (m *memSnapshotStore) GetWithMeta(_ context.Context, snapshotID string) (domain.SnapshotWithMeta, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.docs[snapshotID]; !ok {
		return domain.SnapshotWithMeta{}, snapshot.ErrNotFound
	}
	return m.metaLocked(snapshotID), nil
}

func (m *memSnapshotStore) ListByCharacter(_ context.Context, userID, characterID string) ([]domain.CharacterSnapshot, error) {
	metas, err := m.ListByCharacterWithMeta(context.Background(), userID, characterID)
	if err != nil {
		return nil, err
	}
	res := make([]domain.CharacterSnapshot, 0, len(metas))
	for _, meta := range metas {
		res = append(res, meta.Snapshot)
	}
	return res, nil
}

func (m *memSnapshotStore) ListByCharacterWithMeta(_ context.Context, userID, characterID string) ([]domain.SnapshotWithMeta, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var res []domain.SnapshotWithMeta
	for id, doc := range m.docs {
		if doc.UserID == userID && doc.CharacterID == characterID {
			res = append(res, m.metaLocked(id))
		}
	}
	return res, nil
}

func (m *memSnapshotStore) ListAll(_ context.Context) ([]domain.CharacterSnapshot, error) {
	res := make([]domain.CharacterSnapshot, 0, len(m.docs))
	for _, doc := range m.docs {
		res = append(res, cloneSnap(doc))
	}
	return res, nil
}

func (m *memSnapshotStore) ListRecent(_ context.Context, limit int) ([]domain.CharacterSnapshot, error) {
	res, _ := m.ListAll(context.Background())
	slices.SortFunc(res, func(a, b domain.CharacterSnapshot) int {
		return b.CreatedAt.Compare(a.CreatedAt)
	})
	if limit > 0 && len(res) > limit {
		res = res[:limit]
	}
	return res, nil
}

func (m *memSnapshotStore) GetByIDs(_ context.Context, snapshotIDs []string) ([]domain.CharacterSnapshot, error) {
	metas, err := m.GetByIDsWithMeta(context.Background(), snapshotIDs)
	if err != nil {
		return nil, err
	}
	res := make([]domain.CharacterSnapshot, 0, len(metas))
	for _, meta := range metas {
		res = append(res, meta.Snapshot)
	}
	return res, nil
}

func (m *memSnapshotStore) GetByIDsWithMeta(_ context.Context, snapshotIDs []string) ([]domain.SnapshotWithMeta, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var res []domain.SnapshotWithMeta
	for _, id := range snapshotIDs {
		if _, ok := m.docs[id]; ok {
			res = append(res, m.metaLocked(id))
		}
	}
	return res, nil
}

func (m *memSnapshotStore) CreateHistory(_ context.Context, history domain.HistoryEntry, updatedAt time.Time) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextSeq++
	history.ID = fmt.Sprintf("hist-%d", m.nextSeq)
	m.histories[history.ParentID] = append(m.histories[history.ParentID], history)
	if doc, ok := m.docs[history.ParentID]; ok {
		doc.UpdatedAt = updatedAt
		m.docs[history.ParentID] = doc
	}
	return history.ID, nil
}

func (m *memSnapshotStore) CreateHistoryForArchived(_ context.Context, history domain.HistoryEntry, expectedTargetID string, updatedAt time.Time) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if hook := m.beforeArchiveHistoryWrite; hook != nil {
		m.beforeArchiveHistoryWrite = nil
		m.mu.Unlock()
		hook()
		m.mu.Lock()
	}
	parent, ok := m.docs[history.ParentID]
	if !ok || m.deleting[history.ParentID] {
		return "", snapshot.ErrNotFound
	}
	if parent.MergedIntoID == "" {
		return "", snapshot.ErrRevisionConflict
	}
	if parent.MergedIntoID != expectedTargetID {
		mid, ok := m.docs[parent.MergedIntoID]
		if !ok || mid.MergedIntoID != expectedTargetID {
			return "", snapshot.ErrRevisionConflict
		}
	}
	target, ok := m.docs[expectedTargetID]
	if !ok || target.IsArchived() {
		return "", snapshot.ErrRevisionConflict
	}
	m.nextSeq++
	history.ID = fmt.Sprintf("hist-%d", m.nextSeq)
	m.histories[history.ParentID] = append(m.histories[history.ParentID], history)
	parent.UpdatedAt = updatedAt
	m.docs[history.ParentID] = parent
	return history.ID, nil
}

func (m *memSnapshotStore) CopyHistoryToTarget(_ context.Context, sourceID, targetID string, since time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if hook := m.beforeCopyHistory; hook != nil {
		m.beforeCopyHistory = nil
		m.mu.Unlock()
		hook(sourceID, targetID)
		m.mu.Lock()
	}
	if sourceID == "" || targetID == "" || sourceID == targetID {
		return 0, nil
	}
	if _, ok := m.docs[sourceID]; !ok {
		return 0, nil
	}
	if m.deleting == nil {
		m.deleting = make(map[string]bool)
	}
	m.deleting[sourceID] = true
	target, ok := m.docs[targetID]
	if !ok {
		return 0, nil
	}
	if target.IsArchived() {
		delete(m.deleting, sourceID)
		return 0, snapshot.ErrRevisionConflict
	}
	copied := 0
	for _, h := range m.histories[sourceID] {
		if !since.IsZero() && h.Timestamp.Before(since) {
			continue
		}
		h.ParentID = targetID
		m.histories[targetID] = append(m.histories[targetID], h)
		copied++
	}
	return copied, nil
}

func (m *memSnapshotStore) ListHistoriesInWindow(_ context.Context, userID, characterID string, minTime, maxTime time.Time) ([]domain.HistoryEntry, error) {
	var res []domain.HistoryEntry
	for _, list := range m.histories {
		for _, h := range list {
			if h.UserID != userID || h.CharacterID != characterID {
				continue
			}
			if h.Timestamp.Before(minTime) || h.Timestamp.After(maxTime) {
				continue
			}
			res = append(res, h)
		}
	}
	slices.SortFunc(res, func(a, b domain.HistoryEntry) int {
		return b.Timestamp.Compare(a.Timestamp)
	})
	return res, nil
}

func (m *memSnapshotStore) UpdateMetadata(_ context.Context, snapshotID, name, description string, updatedAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	doc, ok := m.docs[snapshotID]
	if !ok {
		return snapshot.ErrNotFound
	}
	doc.Name = name
	doc.Description = description
	doc.UpdatedAt = updatedAt
	m.docs[snapshotID] = doc
	m.bumpRevisionLocked(snapshotID)
	return nil
}

func (m *memSnapshotStore) verifyGuardLocked(guard *snapshot.CharacterSnapshotSetGuard) error {
	if guard == nil {
		return nil
	}
	count := 0
	for id, doc := range m.docs {
		if doc.UserID != guard.UserID || doc.CharacterID != guard.CharacterID {
			continue
		}
		count++
		expected, ok := guard.ExpectedRevisions[id]
		if !ok || !m.revisions[id].Equal(expected) {
			return snapshot.ErrRevisionConflict
		}
	}
	if count != len(guard.ExpectedRevisions) {
		return snapshot.ErrRevisionConflict
	}
	return nil
}

func (m *memSnapshotStore) verifyRevisionLocked(id string, expected time.Time, missingErr error) error {
	if expected.IsZero() {
		return snapshot.ErrRevisionConflict
	}
	if _, ok := m.docs[id]; !ok {
		return missingErr
	}
	if !m.revisions[id].Equal(expected) {
		return snapshot.ErrRevisionConflict
	}
	return nil
}

func (m *memSnapshotStore) UpdateFocusIfUnchanged(
	_ context.Context,
	write snapshot.FocusWrite,
	guard *snapshot.CharacterSnapshotSetGuard,
) error {
	m.mu.Lock()
	m.focusWriteAttempts++
	attempt := m.focusWriteAttempts
	hook := m.beforeFocusWrite
	m.mu.Unlock()

	if hook != nil {
		hook(attempt)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.updateFocusErr != nil {
		return m.updateFocusErr
	}
	if write.Revision.IsZero() {
		return snapshot.ErrRevisionConflict
	}
	if err := m.verifyGuardLocked(guard); err != nil {
		return err
	}
	if err := m.verifyRevisionLocked(write.SnapshotID, write.Revision, snapshot.ErrNotFound); err != nil {
		return err
	}
	doc := m.docs[write.SnapshotID]
	doc.IsFocused = write.IsFocused
	if write.IsFocused && write.FocusedAt != nil {
		doc.FocusedAt = new(*write.FocusedAt)
	} else {
		doc.FocusedAt = nil
	}
	doc.UpdatedAt = write.UpdatedAt
	m.docs[write.SnapshotID] = doc
	m.bumpRevisionLocked(write.SnapshotID)
	return nil
}

func (m *memSnapshotStore) UpdateLoadout(_ context.Context, snapshotID string, loadout domain.Loadout, updatedAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	doc, ok := m.docs[snapshotID]
	if !ok {
		return snapshot.ErrNotFound
	}
	doc.Loadout = maps.Clone(loadout)
	doc.UpdatedAt = updatedAt
	m.docs[snapshotID] = doc
	m.bumpRevisionLocked(snapshotID)
	return nil
}

func (m *memSnapshotStore) UpdateArmorSetBonuses(_ context.Context, snapshotID string, bonuses []domain.ArmorSetBonus, updatedAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	doc, ok := m.docs[snapshotID]
	if !ok {
		return snapshot.ErrNotFound
	}
	doc.ArmorSetBonuses = slices.Clone(bonuses)
	doc.UpdatedAt = updatedAt
	m.docs[snapshotID] = doc
	m.bumpRevisionLocked(snapshotID)
	return nil
}

func (m *memSnapshotStore) ApplyMergeBatch(
	_ context.Context,
	batch snapshot.MergeBatchWrite,
	guard *snapshot.CharacterSnapshotSetGuard,
) error {
	m.mu.Lock()
	m.mergeWriteAttempts++
	attempt := m.mergeWriteAttempts
	hook := m.beforeMergeWrite
	m.mu.Unlock()

	if hook != nil {
		hook(attempt)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.applyMergeErr != nil {
		return m.applyMergeErr
	}
	if err := m.verifyGuardLocked(guard); err != nil {
		return err
	}
	if err := m.verifyRevisionLocked(batch.TargetID, batch.TargetRevision, snapshot.ErrNotFound); err != nil {
		return err
	}
	for _, src := range batch.Sources {
		if err := m.verifyRevisionLocked(src.ID, src.Revision, snapshot.ErrNotFound); err != nil {
			return err
		}
	}
	for _, child := range batch.RepointChildren {
		if err := m.verifyRevisionLocked(child.ID, child.Revision, snapshot.ErrRevisionConflict); err != nil {
			return err
		}
	}

	for _, srcRev := range batch.Sources {
		src := m.docs[srcRev.ID]
		src.MergedIntoID = batch.TargetID
		src.MergedAt = new(batch.MergedAt)
		src.UpdatedAt = batch.MergedAt
		src.MergedFromIDs = nil
		src.IsFocused = false
		src.FocusedAt = nil
		m.docs[srcRev.ID] = src
		m.bumpRevisionLocked(srcRev.ID)
	}
	for _, childRev := range batch.RepointChildren {
		child := m.docs[childRev.ID]
		child.MergedIntoID = batch.TargetID
		child.UpdatedAt = batch.MergedAt
		m.docs[childRev.ID] = child
		m.bumpRevisionLocked(childRev.ID)
	}
	target := m.docs[batch.TargetID]
	target.MergedFromIDs = slices.Clone(batch.TargetMergedFromIDs)
	if len(batch.PendingRebindSourceIDs) > 0 {
		target.PendingRebindSourceIDs = slices.Clone(batch.PendingRebindSourceIDs)
	}
	target.UpdatedAt = batch.MergedAt
	if batch.TargetSetFocus && batch.TargetFocusedAt != nil {
		target.IsFocused = true
		target.FocusedAt = new(*batch.TargetFocusedAt)
	}
	m.docs[batch.TargetID] = target
	m.bumpRevisionLocked(batch.TargetID)
	return nil
}

func (m *memSnapshotStore) ClearPendingRebindsIfUnchanged(_ context.Context, targetSnapshotID string, revision time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.verifyRevisionLocked(targetSnapshotID, revision, snapshot.ErrNotFound); err != nil {
		return err
	}
	target := m.docs[targetSnapshotID]
	target.PendingRebindSourceIDs = nil
	m.docs[targetSnapshotID] = target
	m.bumpRevisionLocked(targetSnapshotID)
	return nil
}

func (m *memSnapshotStore) ApplyMakePrimaryBatch(_ context.Context, batch snapshot.MakePrimaryBatchWrite) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.beforeMakePrimaryWrite != nil {
		m.beforeMakePrimaryWrite()
	}
	if err := batch.Validate(); err != nil {
		return err
	}
	newSnap, ok := m.docs[batch.NewPrimaryID]
	if !ok {
		return snapshot.ErrNotFound
	}
	oldSnap, ok := m.docs[batch.OldPrimaryID]
	if !ok {
		return snapshot.ErrNotFound
	}
	if !m.revisions[batch.NewPrimaryID].Equal(batch.NewPrimaryRevision) ||
		!m.revisions[batch.OldPrimaryID].Equal(batch.OldPrimaryRevision) {
		return snapshot.ErrRevisionConflict
	}
	for _, sib := range batch.Siblings {
		if !m.revisions[sib.ID].Equal(sib.Revision) {
			return snapshot.ErrRevisionConflict
		}
	}
	newSnap.MergedIntoID = ""
	newSnap.MergedAt = nil
	newSnap.MergedFromIDs = batch.MergedFromIDs
	newSnap.UpdatedAt = batch.UpdatedAt
	if batch.TransferFocus {
		newSnap.IsFocused = true
		newSnap.FocusedAt = batch.FocusedAt
	}
	m.docs[batch.NewPrimaryID] = newSnap
	m.bumpRevisionLocked(batch.NewPrimaryID)

	oldSnap.MergedIntoID = batch.NewPrimaryID
	oldSnap.MergedAt = new(batch.UpdatedAt)
	oldSnap.MergedFromIDs = nil
	oldSnap.IsFocused = false
	oldSnap.FocusedAt = nil
	oldSnap.UpdatedAt = batch.UpdatedAt
	m.docs[batch.OldPrimaryID] = oldSnap
	m.bumpRevisionLocked(batch.OldPrimaryID)

	for _, sib := range batch.Siblings {
		sibSnap := m.docs[sib.ID]
		sibSnap.MergedIntoID = batch.NewPrimaryID
		sibSnap.UpdatedAt = batch.UpdatedAt
		m.docs[sib.ID] = sibSnap
		m.bumpRevisionLocked(sib.ID)
	}
	return nil
}

func (m *memSnapshotStore) ApplyRestoreBatch(_ context.Context, batch snapshot.RestoreBatchWrite) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.beforeApplyRestore != nil {
		m.beforeApplyRestore()
	}
	if err := m.verifyRevisionLocked(batch.SourceID, batch.SourceRevision, snapshot.ErrNotFound); err != nil {
		return err
	}
	for _, target := range batch.Targets {
		if err := m.verifyRevisionLocked(target.ID, target.Revision, snapshot.ErrRevisionConflict); err != nil {
			return err
		}
	}

	src := m.docs[batch.SourceID]
	src.MergedIntoID = ""
	src.MergedAt = nil
	src.UpdatedAt = batch.UpdatedAt
	m.docs[batch.SourceID] = src
	m.bumpRevisionLocked(batch.SourceID)

	for _, targetWrite := range batch.Targets {
		target := m.docs[targetWrite.ID]
		target.MergedFromIDs = slices.Clone(targetWrite.MergedFromIDs)
		target.UpdatedAt = batch.UpdatedAt
		m.docs[targetWrite.ID] = target
		m.bumpRevisionLocked(targetWrite.ID)
	}
	return nil
}

func (m *memSnapshotStore) ClearMergeArchiveFields(_ context.Context, snapshotID string, updatedAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	doc, ok := m.docs[snapshotID]
	if !ok {
		return nil
	}
	doc.MergedIntoID = ""
	doc.MergedAt = nil
	doc.UpdatedAt = updatedAt
	m.docs[snapshotID] = doc
	m.bumpRevisionLocked(snapshotID)
	return nil
}

func (m *memSnapshotStore) RemoveMergedFromID(_ context.Context, targetID, sourceID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	doc, ok := m.docs[targetID]
	if !ok || len(doc.MergedFromIDs) == 0 {
		return nil
	}
	doc.MergedFromIDs = slices.DeleteFunc(slices.Clone(doc.MergedFromIDs), func(id string) bool {
		return id == sourceID
	})
	m.docs[targetID] = doc
	m.bumpRevisionLocked(targetID)
	return nil
}

func (m *memSnapshotStore) DeleteSnapshotAndHistory(_ context.Context, snapshotID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.docs, snapshotID)
	delete(m.revisions, snapshotID)
	delete(m.histories, snapshotID)
	return nil
}

type fakeUserReader struct {
	membershipID   string
	membershipType int64
	calls          int
}

func (f *fakeUserReader) GetUser(_ context.Context, userID string) (domain.User, error) {
	f.calls++
	memID := f.membershipID
	if memID == "" {
		memID = "4611686018467484863"
	}
	return domain.User{
		ID: userID,
		Memberships: []domain.Membership{
			{ID: memID, Type: f.membershipType},
		},
	}, nil
}

type fakeLiveLoadoutReader struct {
	loadout              domain.Loadout
	stats                map[string]domain.ClassStat
	bonuses              []domain.ArmorSetBonus
	ts                   *time.Time
	lastMembershipType   int64
	missingEquippedPerks bool
	hydrateCalls         int
}

func (f *fakeLiveLoadoutReader) GetEquippedLoadout(context.Context, int64, int64, int64) (domain.Loadout, bool, error) {
	return f.loadout, !f.missingEquippedPerks, nil
}

func (f *fakeLiveLoadoutReader) GetLiveLoadout(_ context.Context, _ int64, membershipType int64, _ string) (domain.LiveLoadout, error) {
	f.lastMembershipType = membershipType
	return domain.LiveLoadout{
		Loadout:         f.loadout,
		Stats:           f.stats,
		ArmorSetBonuses: f.bonuses,
		MintedAt:        f.ts,
	}, nil
}

func (f *fakeLiveLoadoutReader) HydrateLiveLoadout(ctx context.Context, membershipID, membershipType int64, characterID string, profile domain.LiveProfile) (domain.LiveLoadout, error) {
	f.hydrateCalls++
	live, err := f.GetLiveLoadout(ctx, membershipID, membershipType, characterID)
	if err != nil {
		return domain.LiveLoadout{}, err
	}
	if profile.MintedAt != nil {
		live.MintedAt = profile.MintedAt
	}
	return live, nil
}

type mockAggregateLinkUpdater struct {
	aggs                    map[string]domain.Aggregate
	removedSnapshot         string
	rebindCalls             int
	restoreCalls            int
	beforeMakePrimaryRebind func() error
	beforeRebind            func() error
}

func newMockAggregateLinkUpdater() *mockAggregateLinkUpdater {
	return &mockAggregateLinkUpdater{
		aggs: make(map[string]domain.Aggregate),
	}
}

func (m *mockAggregateLinkUpdater) RebindSnapshotLinks(_ context.Context, characterID string, sourceSnapshotIDs []string, targetSnapshotID string) (int, error) {
	m.rebindCalls++
	if m.beforeRebind != nil {
		if err := m.beforeRebind(); err != nil {
			return 0, err
		}
	}
	updated := 0
	for id, agg := range m.aggs {
		for _, sourceSnapshotID := range sourceSnapshotIDs {
			if !slices.Contains(agg.SnapshotIDs, sourceSnapshotID) {
				continue
			}
			plan := agg.RebindSnapshot(characterID, sourceSnapshotID, targetSnapshotID)
			if !plan.Changed {
				continue
			}
			agg.SnapshotIDs = plan.SnapshotIDs
			if agg.SnapshotLinks == nil {
				agg.SnapshotLinks = make(map[string]domain.SnapshotLink)
			}
			agg.SnapshotLinks[characterID] = plan.UpdatedLink
			m.aggs[id] = agg
			updated++
			break
		}
	}
	return updated, nil
}

func (m *mockAggregateLinkUpdater) RebindSnapshotLinksForMakePrimary(_ context.Context, characterID, oldPrimaryID, newPrimaryID string) (int, error) {
	if m.beforeMakePrimaryRebind != nil {
		if err := m.beforeMakePrimaryRebind(); err != nil {
			return 0, err
		}
	}
	updated := 0
	for id, agg := range m.aggs {
		plan := agg.MakePrimarySnapshot(characterID, oldPrimaryID, newPrimaryID)
		if !plan.Changed {
			continue
		}
		agg.SnapshotIDs = plan.SnapshotIDs
		agg.SnapshotLinks[characterID] = plan.UpdatedLink
		m.aggs[id] = agg
		updated++
	}
	return updated, nil
}

func (m *mockAggregateLinkUpdater) RestoreSnapshotLinks(_ context.Context, characterID, restoredSnapshotID string) (int, error) {
	m.restoreCalls++
	updated := 0
	for id, agg := range m.aggs {
		targetID := agg.SnapshotLinks[characterID].SnapshotID
		if targetID == "" || !slices.Contains(agg.SnapshotIDs, targetID) {
			continue
		}
		plan := agg.RestoreSnapshot(characterID, targetID, restoredSnapshotID)
		if !plan.Changed {
			continue
		}
		agg.SnapshotIDs = plan.SnapshotIDs
		if agg.SnapshotLinks == nil {
			agg.SnapshotLinks = make(map[string]domain.SnapshotLink)
		}
		agg.SnapshotLinks[characterID] = plan.UpdatedLink
		m.aggs[id] = agg
		updated++
	}
	return updated, nil
}

func (m *mockAggregateLinkUpdater) RemoveSnapshotLinks(_ context.Context, snapshotID string) error {
	m.removedSnapshot = snapshotID
	return nil
}

type fakeItemManifestReader struct {
	items      map[int64]domain.ItemManifest
	batchCalls int
}

func (f *fakeItemManifestReader) GetItemsByIDs(_ context.Context, ids []int64) (map[int64]domain.ItemManifest, error) {
	f.batchCalls++
	res := make(map[int64]domain.ItemManifest, len(ids))
	for _, id := range ids {
		if item, ok := f.items[id]; ok {
			res[id] = item
		}
	}
	return res, nil
}

func makeLoadout(kinInst string, kinHash int64, enInst string, enHash int64, subHash int64, powInst string, powHash int64) domain.Loadout {
	loadout := make(domain.Loadout)
	if kinInst != "" || kinHash != 0 {
		loadout[inventory.KineticKey] = domain.ItemSnapshot{
			InstanceID: kinInst,
			ItemHash:   kinHash,
			Details: domain.ItemProperties{
				BaseInfo: domain.BaseItemInfo{InstanceID: kinInst, ItemHash: kinHash, BucketHash: inventory.Kinetic},
				Perks:    []domain.Perk{{Hash: 200}, {Hash: 100}},
			},
		}
	}
	if enInst != "" || enHash != 0 {
		loadout[inventory.EnergyKey] = domain.ItemSnapshot{
			InstanceID: enInst,
			ItemHash:   enHash,
			Details: domain.ItemProperties{
				BaseInfo: domain.BaseItemInfo{InstanceID: enInst, ItemHash: enHash, BucketHash: inventory.Energy},
				Perks:    []domain.Perk{{Hash: 400}, {Hash: 300}},
			},
		}
	}
	if subHash != 0 {
		loadout[inventory.SubClassKey] = domain.ItemSnapshot{
			InstanceID: "sub-inst-1",
			ItemHash:   subHash,
			Details: domain.ItemProperties{
				BaseInfo: domain.BaseItemInfo{InstanceID: "sub-inst-1", ItemHash: subHash, BucketHash: inventory.SubClass},
			},
		}
	}
	if powInst != "" || powHash != 0 {
		loadout[inventory.PowerKey] = domain.ItemSnapshot{
			InstanceID: powInst,
			ItemHash:   powHash,
			Details: domain.ItemProperties{
				BaseInfo: domain.BaseItemInfo{InstanceID: powInst, ItemHash: powHash, BucketHash: inventory.Power},
			},
		}
	}
	return loadout
}

func makeWeaponsMap(refs ...int64) map[string]domain.WeaponMetrics {
	m := make(map[string]domain.WeaponMetrics, len(refs))
	for _, r := range refs {
		m[strconv.FormatInt(r, 10)] = domain.WeaponMetrics{ReferenceID: r}
	}
	return m
}

func TestServiceMergeSoftArchiveFlattenAndAggregateDeduplication(t *testing.T) {
	ctx := context.Background()
	snapA := domain.CharacterSnapshot{
		ID:          "snap-a",
		UserID:      "user-1",
		CharacterID: "char-1",
		Loadout:     makeLoadout("kin-1", 111, "en-1", 222, 333, "pow-a", 401),
	}
	snapB := domain.CharacterSnapshot{
		ID:          "snap-b",
		UserID:      "user-1",
		CharacterID: "char-1",
		Loadout:     makeLoadout("kin-1", 111, "en-1", 222, 333, "pow-b", 402),
	}
	snapC := domain.CharacterSnapshot{
		ID:          "snap-c",
		UserID:      "user-1",
		CharacterID: "char-1",
		Loadout:     makeLoadout("kin-1", 111, "en-1", 222, 333, "pow-c", 403),
	}

	store := newMemSnapshotStore(snapA, snapB, snapC)
	aggMock := newMockAggregateLinkUpdater()
	aggMock.aggs["agg-1"] = domain.Aggregate{
		ID:          "agg-1",
		SnapshotIDs: []string{"snap-a", "snap-b"},
		SnapshotLinks: map[string]domain.SnapshotLink{
			"char-1": {CharacterID: "char-1", SnapshotID: "snap-a"},
		},
	}

	svc := snapshot.NewService(store, nil, nil, aggMock, nil)

	if _, err := svc.Merge(ctx, "intruder", "snap-b", []string{"snap-a"}); !errors.Is(err, snapshot.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized for intruder, got %v", err)
	}

	mergedB, err := svc.Merge(ctx, "user-1", "snap-b", []string{"snap-a"})
	if err != nil {
		t.Fatalf("Merge(A -> B) unexpected error: %v", err)
	}
	if !slices.Equal(mergedB.MergedFromIDs, []string{"snap-a"}) {
		t.Fatalf("expected B.MergedFromIDs=[snap-a], got %+v", mergedB.MergedFromIDs)
	}

	storedA, _ := svc.Get(ctx, "snap-a")
	if storedA.MergedIntoID != "snap-b" || storedA.MergedAt == nil {
		t.Fatalf("expected snap-a archived into snap-b, got %+v", storedA)
	}

	agg1AfterFirst := aggMock.aggs["agg-1"]
	if !slices.Equal(agg1AfterFirst.SnapshotIDs, []string{"snap-b"}) {
		t.Fatalf("expected deduplicated snapshotIds=[snap-b], got %v", agg1AfterFirst.SnapshotIDs)
	}
	linkAfterFirst := agg1AfterFirst.SnapshotLinks["char-1"]
	if linkAfterFirst.SnapshotID != "snap-b" || linkAfterFirst.OriginalSnapshotID != "snap-a" || linkAfterFirst.ConfidenceSource != domain.ConfidenceSourceUser {
		t.Fatalf("unexpected link after first merge: %+v", linkAfterFirst)
	}

	mergedC, err := svc.Merge(ctx, "user-1", "snap-c", []string{"snap-b"})
	if err != nil {
		t.Fatalf("Merge(B -> C) unexpected error: %v", err)
	}
	if !slices.Equal(mergedC.MergedFromIDs, []string{"snap-b", "snap-a"}) {
		t.Fatalf("expected C.MergedFromIDs=[snap-b snap-a], got %+v", mergedC.MergedFromIDs)
	}

	storedA, _ = svc.Get(ctx, "snap-a")
	storedB, _ := svc.Get(ctx, "snap-b")
	if storedA.MergedIntoID != "snap-c" {
		t.Fatalf("expected flattened child snap-a.MergedIntoID=snap-c, got %q", storedA.MergedIntoID)
	}
	if storedB.MergedIntoID != "snap-c" || len(storedB.MergedFromIDs) != 0 {
		t.Fatalf("expected snap-b archived into snap-c with cleared MergedFromIDs, got %+v", storedB)
	}

	active, err := svc.GetAllByCharacter(ctx, "user-1", "char-1", 0, 0)
	if err != nil {
		t.Fatalf("GetAllByCharacter error: %v", err)
	}
	if len(active) != 1 || active[0].ID != "snap-c" {
		t.Fatalf("expected only [snap-c] from GetAllByCharacter, got %+v", active)
	}
}

func TestSaveAutoForwardsArchivedHashAndDeletedTargetFallback(t *testing.T) {
	ctx := context.Background()
	loadoutA := makeLoadout("kin-1", 111, "en-1", 222, 333, "pow-a", 401)
	hashA, _ := loadoutA.Hash()
	loadoutB := makeLoadout("kin-1", 111, "en-1", 222, 333, "pow-b", 402)
	hashB, _ := loadoutB.Hash()
	now := time.Now()

	snapA := domain.CharacterSnapshot{
		ID:           "snap-a",
		UserID:       "user-1",
		CharacterID:  "char-1",
		Hash:         hashA,
		Loadout:      loadoutA,
		MergedIntoID: "snap-b",
		MergedAt:     &now,
	}
	snapB := domain.CharacterSnapshot{
		ID:            "snap-b",
		UserID:        "user-1",
		CharacterID:   "char-1",
		Hash:          hashB,
		Loadout:       loadoutB,
		MergedFromIDs: []string{"snap-a"},
	}

	store := newMemSnapshotStore(snapA, snapB)
	live := &fakeLiveLoadoutReader{loadout: loadoutA, ts: &now}
	svc := snapshot.NewService(store, &fakeUserReader{membershipType: 3}, live, newMockAggregateLinkUpdater(), nil)

	saved, err := svc.Save(ctx, "user-1", "4611686018467484863", "char-1")
	if err != nil {
		t.Fatalf("Save auto-forward unexpected error: %v", err)
	}
	if saved.ID != "snap-b" {
		t.Fatalf("expected Save to auto-forward to snap-b, got %q", saved.ID)
	}
	if len(store.histories["snap-a"]) != 1 || len(store.histories["snap-b"]) != 0 {
		t.Fatalf("expected history recorded under snap-a (1) and not snap-b (0), got %+v", store.histories)
	}
	if gotPower := store.histories["snap-a"][0].Meta.PowerID; gotPower != "401" {
		t.Fatalf("expected snap-a history meta PowerID=401, got %q", gotPower)
	}

	delete(store.docs, "snap-b")
	fallback, err := svc.Save(ctx, "user-1", "4611686018467484863", "char-1")
	if err != nil {
		t.Fatalf("Save fallback unexpected error: %v", err)
	}
	if fallback.ID != "snap-a" || fallback.IsArchived() {
		t.Fatalf("expected fallback to restored snap-a, got %+v", fallback)
	}
}

func TestDeleteCleansUpMergeRelationshipsAndEnforcesOwnership(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	snapA := domain.CharacterSnapshot{ID: "snap-a", UserID: "user-1", CharacterID: "char-1", MergedIntoID: "snap-c", MergedAt: &now}
	snapB := domain.CharacterSnapshot{ID: "snap-b", UserID: "user-1", CharacterID: "char-1", MergedIntoID: "snap-c", MergedAt: &now}
	snapC := domain.CharacterSnapshot{ID: "snap-c", UserID: "user-1", CharacterID: "char-1", MergedFromIDs: []string{"snap-a", "snap-b"}}

	legacyUnowned := domain.CharacterSnapshot{ID: "snap-legacy-unowned", UserID: "", CharacterID: "char-1"}
	store := newMemSnapshotStore(snapA, snapB, snapC, legacyUnowned)
	aggMock := newMockAggregateLinkUpdater()
	svc := snapshot.NewService(store, nil, nil, aggMock, nil)

	if err := svc.Delete(ctx, "snap-legacy-unowned", ""); !errors.Is(err, snapshot.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized for empty userID on legacy unowned snapshot, got %v", err)
	}
	if err := svc.Delete(ctx, "snap-legacy-unowned", "   "); !errors.Is(err, snapshot.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized for whitespace userID, got %v", err)
	}
	if _, err := svc.Get(ctx, "snap-legacy-unowned"); err != nil {
		t.Fatalf("expected legacy unowned snapshot to remain untouched, got %v", err)
	}

	if err := svc.Delete(ctx, "snap-a", "intruder"); !errors.Is(err, snapshot.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized, got %v", err)
	}
	if err := svc.Delete(ctx, "missing", "user-1"); !errors.Is(err, snapshot.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	if err := svc.Delete(ctx, "snap-a", "user-1"); err != nil {
		t.Fatalf("Delete(snap-a) error: %v", err)
	}
	afterSourceDel, _ := svc.Get(ctx, "snap-c")
	if !slices.Equal(afterSourceDel.MergedFromIDs, []string{"snap-b"}) {
		t.Fatalf("expected snap-c.MergedFromIDs=[snap-b], got %v", afterSourceDel.MergedFromIDs)
	}

	if err := svc.Delete(ctx, "snap-c", "user-1"); err != nil {
		t.Fatalf("Delete(snap-c) error: %v", err)
	}
	restoredB, err := svc.Get(ctx, "snap-b")
	if err != nil {
		t.Fatalf("Get(snap-b) error: %v", err)
	}
	if restoredB.IsArchived() || restoredB.MergedAt != nil {
		t.Fatalf("expected snap-b archive fields cleared after deleting target snap-c, got %+v", restoredB)
	}
}

func TestLegacyHashFallbackAndArmorSetBonusSelfHeal(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	loadout := makeLoadout("6917529027641081234", 123456789, "en-1", 222, 333, "pow-1", 444)
	legacyHash, _ := loadout.LegacyHash()
	canonicalHash, _ := loadout.Hash()

	t.Run("reuses legacy server-tick snapshot and backfills armorSetBonuses", func(t *testing.T) {
		store := newMemSnapshotStore(domain.CharacterSnapshot{
			ID:          "snap-legacy",
			UserID:      "u1",
			CharacterID: "c1",
			Hash:        legacyHash,
			Loadout:     loadout,
		})
		bonuses := []domain.ArmorSetBonus{{SetHash: 500001, SetName: "Techsec", ActiveCount: 2}}
		live := &fakeLiveLoadoutReader{loadout: loadout, bonuses: bonuses, ts: &now}
		svc := snapshot.NewService(store, &fakeUserReader{membershipType: 3}, live, nil, nil)

		saved, err := svc.Save(ctx, "u1", "4611686018467484863", "c1")
		if err != nil {
			t.Fatalf("Save failed: %v", err)
		}
		if saved.ID != "snap-legacy" || len(saved.ArmorSetBonuses) != 1 {
			t.Fatalf("expected reused snap-legacy with backfilled bonuses, got %+v", saved)
		}
		if len(store.docs) != 1 {
			t.Fatalf("expected 1 stored doc, got %d", len(store.docs))
		}
	})

	t.Run("prefers canonical hash snapshot when both canonical and legacy exist", func(t *testing.T) {
		store := newMemSnapshotStore(
			domain.CharacterSnapshot{ID: "snap-legacy", UserID: "u1", CharacterID: "c1", Hash: legacyHash, Loadout: loadout},
			domain.CharacterSnapshot{ID: "snap-canonical", UserID: "u1", CharacterID: "c1", Hash: canonicalHash, Loadout: loadout},
		)
		live := &fakeLiveLoadoutReader{loadout: loadout, ts: &now}
		svc := snapshot.NewService(store, &fakeUserReader{membershipType: 3}, live, nil, nil)

		saved, err := svc.Save(ctx, "u1", "4611686018467484863", "c1")
		if err != nil {
			t.Fatalf("Save failed: %v", err)
		}
		if saved.ID != "snap-canonical" {
			t.Fatalf("expected snap-canonical, got %q", saved.ID)
		}
	})
}

func TestFindBestFitAndAutoForward(t *testing.T) {
	ctx := context.Background()
	basePeriod := time.Date(2026, 4, 10, 18, 0, 0, 0, time.UTC)

	t.Run("notFound outside window and auto-forward on archived snapshot", func(t *testing.T) {
		store := newMemSnapshotStore(
			domain.CharacterSnapshot{ID: "snap-archived", UserID: "u1", CharacterID: "c1", MergedIntoID: "snap-target"},
			domain.CharacterSnapshot{ID: "snap-target", UserID: "u1", CharacterID: "c1"},
		)
		store.histories["snap-archived"] = []domain.HistoryEntry{
			{ID: "h-1", ParentID: "snap-archived", UserID: "u1", CharacterID: "c1", Timestamp: basePeriod, Meta: domain.HistoryMeta{KineticID: "100", EnergyID: "200"}},
		}
		svc := snapshot.NewService(store, nil, nil, nil, nil)

		snapMiss, linkMiss, err := svc.FindBestFit(ctx, "u1", "c1", basePeriod.Add(2*time.Hour), makeWeaponsMap(100))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if snapMiss != nil || linkMiss.ConfidenceLevel != domain.ConfidenceNotFound {
			t.Fatalf("expected ConfidenceNotFound, got snap=%+v link=%+v", snapMiss, linkMiss)
		}

		snapHit, linkHit, err := svc.FindBestFit(ctx, "u1", "c1", basePeriod, makeWeaponsMap(100, 200))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if snapHit == nil || snapHit.ID != "snap-archived" {
			t.Fatalf("expected archived snap-archived returned for enrichment, got %+v", snapHit)
		}
		if linkHit.SnapshotID != "snap-target" || linkHit.OriginalSnapshotID != "snap-archived" || linkHit.ConfidenceLevel != domain.ConfidenceHigh {
			t.Fatalf("unexpected forwarded link: %+v", linkHit)
		}
	})
}

func TestSaveSessionCheckInThrottlingAndHeartbeat(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		now := start
		loadoutA := makeLoadout("kin-inst-1", 1001, "en-inst-1", 2002, 3003, "pw-inst-1", 4004)
		loadoutB := makeLoadout("kin-inst-2", 1001, "en-inst-1", 2002, 3003, "pw-inst-1", 4004)

		store := newMemSnapshotStore()
		userFake := &fakeUserReader{membershipType: 3}
		liveFake := &fakeLiveLoadoutReader{loadout: loadoutA, ts: &now}
		svc := snapshot.NewService(store, userFake, liveFake, nil, nil)

		ctx := t.Context()
		opts := snapshot.SessionCheckInOptions{
			MembershipType:    3,
			HeartbeatInterval: 30 * time.Minute,
		}
		recorded := 0
		for step := 0; step <= 90; step += 5 {
			time.Sleep(time.Until(start.Add(time.Duration(step) * time.Minute)))
			now = time.Now()
			res, err := svc.SaveSessionCheckIn(ctx, "user-1", "4611686018467484863", "char-1", opts)
			if err != nil {
				t.Fatalf("step %dm failed: %v", step, err)
			}
			if res.HistoryRecorded != (step%30 == 0) {
				t.Fatalf("step %dm HistoryRecorded=%v, want %v", step, res.HistoryRecorded, step%30 == 0)
			}
			if res.HistoryRecorded {
				recorded++
				opts.LastSnapshotID = res.SnapshotID
				opts.LastSnapshotHash = res.SnapshotHash
				opts.LastSnapshotRecordedAt = res.RecordedAt
			}
		}
		if recorded != 4 {
			t.Fatalf("expected 4 heartbeat writes, got %d", recorded)
		}
		if userFake.calls != 0 {
			t.Fatalf("expected 0 UserReader calls when MembershipType provided, got %d", userFake.calls)
		}

		// A slow hash lookup must not shift the recorded timestamp.
		wantRecordedAt := start.Add(2 * time.Hour)
		time.Sleep(time.Until(wantRecordedAt))
		now = time.Now()
		store.lookupDelay = 200 * time.Millisecond
		liveFake.loadout = loadoutB
		resDrift, err := svc.SaveSessionCheckIn(ctx, "user-1", "4611686018467484863", "char-1", snapshot.SessionCheckInOptions{
			HeartbeatInterval: 30 * time.Minute,
		})
		if err != nil || !resDrift.RecordedAt.Equal(wantRecordedAt) {
			t.Fatalf("expected pre-write timestamp %v, got res=%+v err=%v", wantRecordedAt, resDrift, err)
		}
	})
}

func TestUpdateAndBackfillSnapshotInfo(t *testing.T) {
	ctx := context.Background()
	setHash := int64(500001)
	store := newMemSnapshotStore(
		domain.CharacterSnapshot{
			ID:          "snap-1",
			UserID:      "user-1",
			CharacterID: "char-1",
			Name:        "Old Name",
			Description: "Old Desc",
			Loadout: domain.Loadout{
				"3448274439": {
					ItemHash: 111222,
					Details:  domain.ItemProperties{BaseInfo: domain.BaseItemInfo{ItemHash: 111222}},
				},
			},
		},
		domain.CharacterSnapshot{
			ID:          "snap-2",
			UserID:      "user-1",
			CharacterID: "char-1",
			Loadout: domain.Loadout{
				"3448274439": {
					ItemHash: 111222,
					Details:  domain.ItemProperties{BaseInfo: domain.BaseItemInfo{ItemHash: 111222}},
				},
			},
		},
	)
	manifest := &fakeItemManifestReader{
		items: map[int64]domain.ItemManifest{
			111222: {
				Hash:                       111222,
				ItemTypeDisplayName:        "Helmet",
				ItemTypeAndTierDisplayName: "Legendary Helmet",
				TierType:                   5,
				TierTypeName:               "Legendary",
				EquipableItemSetHash:       &setHash,
			},
		},
	}
	svc := snapshot.NewService(store, nil, nil, nil, manifest)

	if _, err := svc.Update(ctx, "intruder", "snap-1", snapshot.UpdateInput{Name: "Hacked"}); !errors.Is(err, snapshot.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized, got %v", err)
	}
	if _, err := svc.Update(ctx, "user-1", "missing", snapshot.UpdateInput{Name: "New"}); !errors.Is(err, snapshot.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	updated, err := svc.Update(ctx, "user-1", "snap-1", snapshot.UpdateInput{
		Name:           "New Name",
		Description:    "Updated Desc",
		HasDescription: true,
	})
	if err != nil {
		t.Fatalf("Update failed: %v", err)
	}
	if updated.Name != "New Name" || updated.Description != "Updated Desc" {
		t.Fatalf("unexpected updated snapshot: %+v", updated)
	}

	preserved, err := svc.Update(ctx, "user-1", "snap-1", snapshot.UpdateInput{Name: "Renamed Only"})
	if err != nil {
		t.Fatalf("Update(preserve description) failed: %v", err)
	}
	if preserved.Name != "Renamed Only" || preserved.Description != "Updated Desc" {
		t.Fatalf("expected preserved description 'Updated Desc', got %+v", preserved)
	}

	cleared, err := svc.Update(ctx, "user-1", "snap-1", snapshot.UpdateInput{HasDescription: true, Description: ""})
	if err != nil {
		t.Fatalf("Update(clear description) failed: %v", err)
	}
	if cleared.Name != "Renamed Only" || cleared.Description != "" {
		t.Fatalf("expected cleared description '', got %+v", cleared)
	}

	res, err := svc.BackfillSnapshotInfo(ctx)
	if err != nil {
		t.Fatalf("BackfillSnapshotInfo failed: %v", err)
	}
	if res.Updated != 2 || res.Failed != 0 {
		t.Fatalf("expected Updated=2 Failed=0, got %+v", res)
	}
	if manifest.batchCalls != 1 {
		t.Fatalf("expected 1 batched GetItemsByIDs call, got %d", manifest.batchCalls)
	}
	after, _ := svc.Get(ctx, "snap-1")
	gotHash := after.Loadout["3448274439"].Details.BaseInfo.EquipableItemSetHash
	if gotHash == nil || *gotHash != setHash {
		t.Fatalf("expected backfilled EquipableItemSetHash=%d, got %v", setHash, gotHash)
	}
}

func TestSaveSessionCheckInPreservesToggledWeaponTraitsAndPreTraitGuard(t *testing.T) {
	ctx := t.Context()
	now := time.Now()

	makeSocketedRoseLoadout := func(traitHash int, traitName string) domain.Loadout {
		lo := makeLoadout("inst-rose-a", 1001, "inst-matador-1", 2002, 3003, "inst-heavy-1", 4004)
		kin := lo[inventory.KineticKey]
		kin.Details.HasSockets = true
		kin.Details.Sockets = []domain.Socket{
			{PlugHash: 11, Name: "Smallbore", ItemTypeDisplayName: "Barrel", IsEnabled: new(true), IsVisible: new(true)},
			{PlugHash: 201, Name: "Slideshot", ItemTypeDisplayName: "Trait", IsEnabled: new(true), IsVisible: new(true)},
			{PlugHash: traitHash, Name: traitName, ItemTypeDisplayName: "Enhanced Trait", IsEnabled: new(true), IsVisible: new(true)},
		}
		lo[inventory.KineticKey] = kin
		return lo
	}

	t.Run("SaveSessionCheckIn keeps toggled trait plugs separate before merging", func(t *testing.T) {
		kcLoadout := makeSocketedRoseLoadout(202, "Kill Clip")
		piLoadout := makeSocketedRoseLoadout(203, "Precision Instrument")

		store := newMemSnapshotStore()
		aggUpdater := newMockAggregateLinkUpdater()
		live := &fakeLiveLoadoutReader{loadout: kcLoadout, ts: &now}
		svc := snapshot.NewService(store, &fakeUserReader{membershipType: 3}, live, aggUpdater, nil)

		first, err := svc.SaveSessionCheckIn(ctx, "u1", "4611686018467484863", "c1", snapshot.SessionCheckInOptions{
			HeartbeatInterval:   30 * time.Minute,
			RequireEquippedGear: true,
		})
		if err != nil {
			t.Fatalf("first SaveSessionCheckIn failed: %v", err)
		}
		if !first.HistoryRecorded || first.SnapshotID == "" {
			t.Fatalf("expected first check-in recorded, got %+v", first)
		}

		// Toggle active trait plug on the same weapon instanceId with identical Details.Perks
		// inside the heartbeat window; check-in must NOT throttle or reuse the first snapshot.
		live.loadout = piLoadout
		second, err := svc.SaveSessionCheckIn(ctx, "u1", "4611686018467484863", "c1", snapshot.SessionCheckInOptions{
			HeartbeatInterval:      30 * time.Minute,
			LastSnapshotID:         first.SnapshotID,
			LastSnapshotHash:       first.SnapshotHash,
			LastSnapshotRecordedAt: first.RecordedAt,
			RequireEquippedGear:    true,
		})
		if err != nil {
			t.Fatalf("second SaveSessionCheckIn failed: %v", err)
		}
		if !second.HistoryRecorded {
			t.Fatalf("expected toggled weapon trait to bypass heartbeat throttle, got %+v", second)
		}
		if second.SnapshotID == first.SnapshotID || second.SnapshotHash == first.SnapshotHash {
			t.Fatalf("expected distinct snapshots for toggled weapon traits: first=%+v second=%+v", first, second)
		}
		if len(store.docs) != 2 {
			t.Fatalf("expected 2 stored snapshots before merge, got %d", len(store.docs))
		}

		// Seed an aggregate linked to the first (Kill Clip) snapshot, then merge first into second.
		aggUpdater.aggs["agg-1"] = domain.Aggregate{
			ID:          "agg-1",
			SnapshotIDs: []string{first.SnapshotID},
			SnapshotLinks: map[string]domain.SnapshotLink{
				"c1": {CharacterID: "c1", SnapshotID: first.SnapshotID, ConfidenceLevel: domain.ConfidenceHigh},
			},
		}

		merged, err := svc.Merge(ctx, "u1", second.SnapshotID, []string{first.SnapshotID})
		if err != nil {
			t.Fatalf("Merge of same-instance toggled trait snapshots failed: %v", err)
		}
		if merged.ID != second.SnapshotID {
			t.Fatalf("expected surviving target %q, got %q", second.SnapshotID, merged.ID)
		}
		reboundLink := aggUpdater.aggs["agg-1"].SnapshotLinks["c1"]
		if reboundLink.SnapshotID != second.SnapshotID || reboundLink.OriginalSnapshotID != first.SnapshotID {
			t.Fatalf("expected rebound link to preserve originalSnapshotId=%q, got %+v", first.SnapshotID, reboundLink)
		}
		origSnap, err := svc.Get(ctx, first.SnapshotID)
		if err != nil {
			t.Fatalf("Get(first) failed: %v", err)
		}
		origTraits := origSnap.Loadout[inventory.KineticKey].WeaponTraitPerks()
		targetTraits := merged.Loadout[inventory.KineticKey].WeaponTraitPerks()
		if len(origTraits) != 2 || origTraits[1].Name != "Kill Clip" || len(targetTraits) != 2 || targetTraits[1].Name != "Precision Instrument" {
			t.Fatalf("expected distinct preserved trait perks across merge: orig=%+v target=%+v", origTraits, targetTraits)
		}
	})

	t.Run("guards pre-trait and legacy hash reuse against mismatched weapon traits", func(t *testing.T) {
		kcLoadout := makeSocketedRoseLoadout(202, "Kill Clip")
		piLoadout := makeSocketedRoseLoadout(203, "Precision Instrument")
		preTraitHash, err := kcLoadout.PreTraitHash()
		if err != nil {
			t.Fatalf("PreTraitHash failed: %v", err)
		}

		store := newMemSnapshotStore(domain.CharacterSnapshot{
			ID:          "snap-pretrait-kc",
			UserID:      "u1",
			CharacterID: "c1",
			Hash:        preTraitHash,
			Loadout:     kcLoadout,
		})
		live := &fakeLiveLoadoutReader{loadout: kcLoadout, ts: &now}
		svc := snapshot.NewService(store, &fakeUserReader{membershipType: 3}, live, nil, nil)

		// Matching traits reuse the existing pre-trait snapshot without creating a duplicate.
		reused, err := svc.Save(ctx, "u1", "4611686018467484863", "c1")
		if err != nil {
			t.Fatalf("Save(matching traits) failed: %v", err)
		}
		if reused.ID != "snap-pretrait-kc" || len(store.docs) != 1 {
			t.Fatalf("expected pre-trait snapshot reuse for identical traits, got id=%q docs=%d", reused.ID, len(store.docs))
		}

		// Toggled traits with identical Details.Perks share the same PreTraitHash but must NOT
		// reuse snap-pretrait-kc; Save must create a distinct snapshot with canonical hash.
		live.loadout = piLoadout
		created, err := svc.Save(ctx, "u1", "4611686018467484863", "c1")
		if err != nil {
			t.Fatalf("Save(toggled traits) failed: %v", err)
		}
		if created.ID == "snap-pretrait-kc" || len(store.docs) != 2 {
			t.Fatalf("expected distinct snapshot when traits differ from pre-trait doc, got id=%q docs=%d", created.ID, len(store.docs))
		}
		wantHash, _ := piLoadout.Hash()
		if created.Hash != wantHash {
			t.Fatalf("expected new snapshot canonical hash %q, got %q", wantHash, created.Hash)
		}
	})
}

func TestSetFocusAndLifecycle(t *testing.T) {
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Second)

	makeSnap := func(id, userID, charID string, loadout domain.Loadout) domain.CharacterSnapshot {
		return domain.CharacterSnapshot{
			ID:          id,
			Name:        id,
			UserID:      userID,
			CharacterID: charID,
			CreatedAt:   now,
			UpdatedAt:   now,
			Loadout:     loadout,
		}
	}

	makeFocusLoadout := func(kinInst, enInst string, subHash int64, powInst string) domain.Loadout {
		return makeLoadout(kinInst, 1001, enInst, 2001, subHash, powInst, 3001)
	}

	t.Run("enforces ownership, active status, cap per character, and idempotency", func(t *testing.T) {
		store := newMemSnapshotStore(
			makeSnap("s1", "u1", "c1", makeFocusLoadout("k1", "e1", 100, "p1")),
			makeSnap("s2", "u1", "c1", makeFocusLoadout("k2", "e2", 100, "p1")),
			makeSnap("s3", "u1", "c1", makeFocusLoadout("k3", "e3", 100, "p1")),
			makeSnap("s4", "u1", "c1", makeFocusLoadout("k4", "e4", 100, "p1")),
			makeSnap("other-char", "u1", "c2", makeFocusLoadout("k5", "e5", 100, "p1")),
			domain.CharacterSnapshot{
				ID:           "archived",
				Name:         "archived",
				UserID:       "u1",
				CharacterID:  "c1",
				MergedIntoID: "s1",
				MergedAt:     new(now),
				CreatedAt:    now,
				UpdatedAt:    now,
			},
		)
		svc := snapshot.NewService(store, nil, nil, nil, nil)

		if _, err := svc.SetFocus(ctx, "", "s1", true); !errors.Is(err, snapshot.ErrUnauthorized) {
			t.Fatalf("expected ErrUnauthorized for empty user, got %v", err)
		}
		if _, err := svc.SetFocus(ctx, "u2", "s1", true); !errors.Is(err, snapshot.ErrUnauthorized) {
			t.Fatalf("expected ErrUnauthorized for non-owner, got %v", err)
		}
		if _, err := svc.SetFocus(ctx, "u1", "missing", true); !errors.Is(err, snapshot.ErrNotFound) {
			t.Fatalf("expected ErrNotFound for missing snapshot, got %v", err)
		}
		if _, err := svc.SetFocus(ctx, "u1", "archived", true); !errors.Is(err, snapshot.ErrInvalidFocus) || !errors.Is(err, snapshot.ErrSnapshotArchived) {
			t.Fatalf("expected ErrInvalidFocus/ErrSnapshotArchived for archived snapshot, got %v", err)
		}

		// Pin 3 snapshots on c1.
		focused1, err := svc.SetFocus(ctx, "u1", "s1", true)
		if err != nil {
			t.Fatalf("SetFocus(s1, true) failed: %v", err)
		}
		if !focused1.IsFocused || focused1.FocusedAt == nil {
			t.Fatalf("expected s1 focused with timestamp, got %+v", focused1)
		}
		if _, err := svc.SetFocus(ctx, "u1", "s2", true); err != nil {
			t.Fatalf("SetFocus(s2, true) failed: %v", err)
		}
		if _, err := svc.SetFocus(ctx, "u1", "s3", true); err != nil {
			t.Fatalf("SetFocus(s3, true) failed: %v", err)
		}

		// 4th active focus on same character must be rejected.
		if _, err := svc.SetFocus(ctx, "u1", "s4", true); !errors.Is(err, snapshot.ErrInvalidFocus) || !errors.Is(err, snapshot.ErrFocusLimitReached) {
			t.Fatalf("expected ErrInvalidFocus/ErrFocusLimitReached on 4th focus, got %v", err)
		}

		// Re-pinning an already focused snapshot at cap is idempotent and preserves FocusedAt.
		repinned, err := svc.SetFocus(ctx, "u1", "s1", true)
		if err != nil {
			t.Fatalf("idempotent SetFocus(s1, true) failed: %v", err)
		}
		if !repinned.IsFocused || repinned.FocusedAt == nil || !repinned.FocusedAt.Equal(*focused1.FocusedAt) {
			t.Fatalf("expected preserved FocusedAt %v, got %v", focused1.FocusedAt, repinned.FocusedAt)
		}

		// Different character for the same user has its own independent cap.
		otherCharFocused, err := svc.SetFocus(ctx, "u1", "other-char", true)
		if err != nil || !otherCharFocused.IsFocused {
			t.Fatalf("expected independent focus cap on c2, got snap=%+v err=%v", otherCharFocused, err)
		}

		// Unpinning s2 frees a slot on c1 so s4 can be pinned.
		unpinned, err := svc.SetFocus(ctx, "u1", "s2", false)
		if err != nil {
			t.Fatalf("SetFocus(s2, false) failed: %v", err)
		}
		if unpinned.IsFocused || unpinned.FocusedAt != nil {
			t.Fatalf("expected s2 unfocused with nil FocusedAt, got %+v", unpinned)
		}
		// Unpinning an already unfocused snapshot is idempotent.
		if again, err := svc.SetFocus(ctx, "u1", "s2", false); err != nil || again.IsFocused || again.FocusedAt != nil {
			t.Fatalf("expected idempotent unpin, got snap=%+v err=%v", again, err)
		}

		focused4, err := svc.SetFocus(ctx, "u1", "s4", true)
		if err != nil || !focused4.IsFocused || focused4.FocusedAt == nil {
			t.Fatalf("expected s4 focused after unpinning s2, got snap=%+v err=%v", focused4, err)
		}

		// Deleting a focused snapshot frees its slot.
		if err := svc.Delete(ctx, "s4", "u1"); err != nil {
			t.Fatalf("Delete(s4) failed: %v", err)
		}
		if _, err := svc.SetFocus(ctx, "u1", "s2", true); err != nil {
			t.Fatalf("expected s2 focusable after deleting focused s4, got %v", err)
		}
	})

	t.Run("merge clears archived source focus and transfers earliest focusedAt to unfocused target", func(t *testing.T) {
		earlier := now.Add(-2 * time.Hour)
		later := now.Add(-1 * time.Hour)
		src1 := makeSnap("src-1", "u1", "c1", makeFocusLoadout("k1", "e1", 100, "p1"))
		src1.IsFocused = true
		src1.FocusedAt = new(later)
		src2 := makeSnap("src-2", "u1", "c1", makeFocusLoadout("k1", "e1", 100, "p2"))
		src2.IsFocused = true
		src2.FocusedAt = new(earlier)
		target := makeSnap("target", "u1", "c1", makeFocusLoadout("k1", "e1", 100, "p3"))

		store := newMemSnapshotStore(src1, src2, target)
		svc := snapshot.NewService(store, nil, nil, nil, nil)

		merged, err := svc.Merge(ctx, "u1", "target", []string{"src-1", "src-2"})
		if err != nil {
			t.Fatalf("Merge failed: %v", err)
		}
		if !merged.IsFocused || merged.FocusedAt == nil || !merged.FocusedAt.Equal(earlier) {
			t.Fatalf("expected focus transferred with earliest focusedAt %v, got isFocused=%v focusedAt=%v", earlier, merged.IsFocused, merged.FocusedAt)
		}
		for _, id := range []string{"src-1", "src-2"} {
			archived, err := svc.Get(ctx, id)
			if err != nil {
				t.Fatalf("Get(%s) failed: %v", id, err)
			}
			if !archived.IsArchived() || archived.IsFocused || archived.FocusedAt != nil {
				t.Fatalf("expected archived source %s unfocused, got %+v", id, archived)
			}
		}
	})

	t.Run("merge into already-focused target clears source focus and keeps target focusedAt", func(t *testing.T) {
		targetFocusedAt := now.Add(-3 * time.Hour)
		src := makeSnap("src", "u1", "c1", makeFocusLoadout("k1", "e1", 100, "p1"))
		src.IsFocused = true
		src.FocusedAt = new(now.Add(-1 * time.Hour))
		target := makeSnap("target", "u1", "c1", makeFocusLoadout("k1", "e1", 100, "p2"))
		target.IsFocused = true
		target.FocusedAt = new(targetFocusedAt)

		store := newMemSnapshotStore(src, target)
		svc := snapshot.NewService(store, nil, nil, nil, nil)

		merged, err := svc.Merge(ctx, "u1", "target", []string{"src"})
		if err != nil {
			t.Fatalf("Merge failed: %v", err)
		}
		if !merged.IsFocused || merged.FocusedAt == nil || !merged.FocusedAt.Equal(targetFocusedAt) {
			t.Fatalf("expected target focus preserved at %v, got %+v", targetFocusedAt, merged)
		}
		archived, _ := svc.Get(ctx, "src")
		if archived.IsFocused || archived.FocusedAt != nil {
			t.Fatalf("expected archived source focus cleared, got %+v", archived)
		}
	})

	t.Run("merge respects per-character cap when three other snapshots are already focused", func(t *testing.T) {
		src := makeSnap("src", "u1", "c1", makeFocusLoadout("k1", "e1", 100, "p1"))
		src.IsFocused = true
		src.FocusedAt = new(now.Add(-1 * time.Hour))
		target := makeSnap("target", "u1", "c1", makeFocusLoadout("k1", "e1", 100, "p2"))

		other1 := makeSnap("o1", "u1", "c1", makeFocusLoadout("k2", "e2", 100, "p1"))
		other1.IsFocused = true
		other1.FocusedAt = new(now)
		other2 := makeSnap("o2", "u1", "c1", makeFocusLoadout("k3", "e3", 100, "p1"))
		other2.IsFocused = true
		other2.FocusedAt = new(now)
		other3 := makeSnap("o3", "u1", "c1", makeFocusLoadout("k4", "e4", 100, "p1"))
		other3.IsFocused = true
		other3.FocusedAt = new(now)

		store := newMemSnapshotStore(src, target, other1, other2, other3)
		svc := snapshot.NewService(store, nil, nil, nil, nil)

		merged, err := svc.Merge(ctx, "u1", "target", []string{"src"})
		if err != nil {
			t.Fatalf("Merge failed: %v", err)
		}
		if merged.IsFocused || merged.FocusedAt != nil {
			t.Fatalf("expected target to stay unfocused when 3 other focused snapshots exist, got %+v", merged)
		}
		archived, _ := svc.Get(ctx, "src")
		if archived.IsFocused || archived.FocusedAt != nil {
			t.Fatalf("expected archived source focus cleared, got %+v", archived)
		}
	})

	t.Run("transient ApplyMergeBatch failure leaves source active and focused so retry preserves pin", func(t *testing.T) {
		pinnedAt := now.Add(-45 * time.Minute)
		src := makeSnap("src", "u1", "c1", makeFocusLoadout("k1", "e1", 100, "p1"))
		src.IsFocused = true
		src.FocusedAt = new(pinnedAt)
		target := makeSnap("target", "u1", "c1", makeFocusLoadout("k1", "e1", 100, "p2"))

		store := newMemSnapshotStore(src, target)
		store.applyMergeErr = errors.New("transient transaction conflict")
		svc := snapshot.NewService(store, nil, nil, nil, nil)

		if _, err := svc.Merge(ctx, "u1", "target", []string{"src"}); err == nil {
			t.Fatal("expected initial Merge to fail on transient commit error")
		}
		afterFail, err := svc.Get(ctx, "src")
		if err != nil {
			t.Fatalf("Get(src) failed: %v", err)
		}
		if afterFail.IsArchived() || !afterFail.IsFocused || afterFail.FocusedAt == nil || !afterFail.FocusedAt.Equal(pinnedAt) {
			t.Fatalf("expected src unarchived and still focused after failed commit, got %+v", afterFail)
		}

		store.applyMergeErr = nil
		merged, err := svc.Merge(ctx, "u1", "target", []string{"src"})
		if err != nil {
			t.Fatalf("retry Merge failed: %v", err)
		}
		if !merged.IsFocused || merged.FocusedAt == nil || !merged.FocusedAt.Equal(pinnedAt) {
			t.Fatalf("expected retry Merge to transfer preserved focusedAt %v, got %+v", pinnedAt, merged)
		}
	})

	t.Run("SetFocus retries on concurrent peer focus and rejects once cap is reached", func(t *testing.T) {
		s1 := makeSnap("s1", "u1", "c1", makeFocusLoadout("k1", "e1", 100, "p1"))
		s1.IsFocused = true
		s1.FocusedAt = new(now)
		s2 := makeSnap("s2", "u1", "c1", makeFocusLoadout("k2", "e2", 100, "p1"))
		s2.IsFocused = true
		s2.FocusedAt = new(now)
		s3 := makeSnap("s3", "u1", "c1", makeFocusLoadout("k3", "e3", 100, "p1"))
		s4 := makeSnap("s4", "u1", "c1", makeFocusLoadout("k4", "e4", 100, "p1"))

		store := newMemSnapshotStore(s1, s2, s3, s4)
		store.beforeFocusWrite = func(attempt int) {
			if attempt != 1 {
				return
			}
			store.mu.Lock()
			defer store.mu.Unlock()
			doc := store.docs["s3"]
			doc.IsFocused = true
			doc.FocusedAt = new(now)
			store.docs["s3"] = doc
			store.bumpRevisionLocked("s3")
		}
		svc := snapshot.NewService(store, nil, nil, nil, nil)

		_, err := svc.SetFocus(ctx, "u1", "s4", true)
		if !errors.Is(err, snapshot.ErrInvalidFocus) || !errors.Is(err, snapshot.ErrFocusLimitReached) {
			t.Fatalf("expected ErrInvalidFocus/ErrFocusLimitReached after retry, got %v", err)
		}
		if store.focusWriteAttempts != 1 {
			t.Fatalf("expected 1 write attempt followed by fresh cap rejection, got %d", store.focusWriteAttempts)
		}
	})

	t.Run("SetFocus retries on concurrent peer update and succeeds", func(t *testing.T) {
		s1 := makeSnap("s1", "u1", "c1", makeFocusLoadout("k1", "e1", 100, "p1"))
		s1.IsFocused = true
		s1.FocusedAt = new(now)
		s2 := makeSnap("s2", "u1", "c1", makeFocusLoadout("k2", "e2", 100, "p1"))
		s2.IsFocused = true
		s2.FocusedAt = new(now)
		s3 := makeSnap("s3", "u1", "c1", makeFocusLoadout("k3", "e3", 100, "p1"))

		store := newMemSnapshotStore(s1, s2, s3)
		store.beforeFocusWrite = func(attempt int) {
			if attempt != 1 {
				return
			}
			store.mu.Lock()
			defer store.mu.Unlock()
			doc := store.docs["s1"]
			doc.Name = "Renamed concurrently"
			store.docs["s1"] = doc
			store.bumpRevisionLocked("s1")
		}
		svc := snapshot.NewService(store, nil, nil, nil, nil)

		focused, err := svc.SetFocus(ctx, "u1", "s3", true)
		if err != nil {
			t.Fatalf("expected SetFocus retry to succeed, got %v", err)
		}
		if !focused.IsFocused || focused.FocusedAt == nil {
			t.Fatalf("expected s3 focused, got %+v", focused)
		}
		if store.focusWriteAttempts != 2 {
			t.Fatalf("expected 2 write attempts after conflict, got %d", store.focusWriteAttempts)
		}
	})

	t.Run("SetFocus retries on concurrent archive and returns ErrSnapshotArchived", func(t *testing.T) {
		s1 := makeSnap("s1", "u1", "c1", makeFocusLoadout("k1", "e1", 100, "p1"))
		store := newMemSnapshotStore(s1)
		store.beforeFocusWrite = func(attempt int) {
			if attempt != 1 {
				return
			}
			store.mu.Lock()
			defer store.mu.Unlock()
			doc := store.docs["s1"]
			doc.MergedIntoID = "target-1"
			doc.MergedAt = new(now)
			store.docs["s1"] = doc
			store.bumpRevisionLocked("s1")
		}
		svc := snapshot.NewService(store, nil, nil, nil, nil)

		_, err := svc.SetFocus(ctx, "u1", "s1", true)
		if !errors.Is(err, snapshot.ErrInvalidFocus) || !errors.Is(err, snapshot.ErrSnapshotArchived) {
			t.Fatalf("expected ErrInvalidFocus/ErrSnapshotArchived after concurrent archive, got %v", err)
		}
	})

	t.Run("SetFocus returns ErrRevisionConflict when conflicts never resolve", func(t *testing.T) {
		s1 := makeSnap("s1", "u1", "c1", makeFocusLoadout("k1", "e1", 100, "p1"))
		store := newMemSnapshotStore(s1)
		store.beforeFocusWrite = func(_ int) {
			store.mu.Lock()
			defer store.mu.Unlock()
			store.bumpRevisionLocked("s1")
		}
		svc := snapshot.NewService(store, nil, nil, nil, nil)

		_, err := svc.SetFocus(ctx, "u1", "s1", true)
		if !errors.Is(err, snapshot.ErrRevisionConflict) {
			t.Fatalf("expected ErrRevisionConflict after retry exhaustion, got %v", err)
		}
	})

	t.Run("Merge retries when peer hits focus cap concurrently and skips focus transfer", func(t *testing.T) {
		src := makeSnap("src", "u1", "c1", makeFocusLoadout("k1", "e1", 100, "p1"))
		src.IsFocused = true
		src.FocusedAt = new(now.Add(-time.Hour))
		target := makeSnap("target", "u1", "c1", makeFocusLoadout("k1", "e1", 100, "p2"))
		o1 := makeSnap("o1", "u1", "c1", makeFocusLoadout("k2", "e2", 100, "p1"))
		o1.IsFocused = true
		o1.FocusedAt = new(now)
		o2 := makeSnap("o2", "u1", "c1", makeFocusLoadout("k3", "e3", 100, "p1"))
		o2.IsFocused = true
		o2.FocusedAt = new(now)
		o3 := makeSnap("o3", "u1", "c1", makeFocusLoadout("k4", "e4", 100, "p1"))

		store := newMemSnapshotStore(src, target, o1, o2, o3)
		store.beforeMergeWrite = func(attempt int) {
			if attempt != 1 {
				return
			}
			store.mu.Lock()
			defer store.mu.Unlock()
			doc := store.docs["o3"]
			doc.IsFocused = true
			doc.FocusedAt = new(now)
			store.docs["o3"] = doc
			store.bumpRevisionLocked("o3")
		}
		svc := snapshot.NewService(store, nil, nil, nil, nil)

		merged, err := svc.Merge(ctx, "u1", "target", []string{"src"})
		if err != nil {
			t.Fatalf("Merge failed on retry: %v", err)
		}
		if merged.IsFocused || merged.FocusedAt != nil {
			t.Fatalf("expected target to stay unfocused after concurrent cap fill, got %+v", merged)
		}
		if store.mergeWriteAttempts != 2 {
			t.Fatalf("expected 2 merge write attempts, got %d", store.mergeWriteAttempts)
		}
		archived, _ := svc.Get(ctx, "src")
		if !archived.IsArchived() || archived.IsFocused || archived.FocusedAt != nil {
			t.Fatalf("expected archived source unfocused, got %+v", archived)
		}
	})

	t.Run("Merge retries when source is concurrently archived and rejects without rebinding aggregates", func(t *testing.T) {
		src := makeSnap("src", "u1", "c1", makeFocusLoadout("k1", "e1", 100, "p1"))
		target := makeSnap("target", "u1", "c1", makeFocusLoadout("k1", "e1", 100, "p2"))

		store := newMemSnapshotStore(src, target)
		aggUpdater := newMockAggregateLinkUpdater()
		store.beforeMergeWrite = func(attempt int) {
			if attempt != 1 {
				return
			}
			store.mu.Lock()
			defer store.mu.Unlock()
			doc := store.docs["src"]
			doc.MergedIntoID = "other-target"
			doc.MergedAt = new(now)
			store.docs["src"] = doc
			store.bumpRevisionLocked("src")
		}
		svc := snapshot.NewService(store, nil, nil, aggUpdater, nil)

		_, err := svc.Merge(ctx, "u1", "target", []string{"src"})
		if !errors.Is(err, snapshot.ErrInvalidMerge) {
			t.Fatalf("expected ErrInvalidMerge after concurrent source archive, got %v", err)
		}
		if aggUpdater.rebindCalls != 0 {
			t.Fatalf("expected losing merge not to rebind aggregate links, got %d calls", aggUpdater.rebindCalls)
		}
	})

	t.Run("Merge retries when repoint child is concurrently deleted and repoints remaining child", func(t *testing.T) {
		childKeep := makeSnap("child-keep", "u1", "c1", makeFocusLoadout("k1", "e1", 100, "p0"))
		childKeep.MergedIntoID = "src"
		childDrop := makeSnap("child-drop", "u1", "c1", makeFocusLoadout("k1", "e1", 100, "p1"))
		childDrop.MergedIntoID = "src"
		src := makeSnap("src", "u1", "c1", makeFocusLoadout("k1", "e1", 100, "p2"))
		src.MergedFromIDs = []string{"child-keep", "child-drop"}
		target := makeSnap("target", "u1", "c1", makeFocusLoadout("k1", "e1", 100, "p3"))

		store := newMemSnapshotStore(childKeep, childDrop, src, target)
		store.beforeMergeWrite = func(attempt int) {
			if attempt != 1 {
				return
			}
			store.mu.Lock()
			defer store.mu.Unlock()
			delete(store.docs, "child-drop")
			delete(store.revisions, "child-drop")
		}
		svc := snapshot.NewService(store, nil, nil, nil, nil)

		merged, err := svc.Merge(ctx, "u1", "target", []string{"src"})
		if err != nil {
			t.Fatalf("expected Merge to succeed after concurrent child delete, got %v", err)
		}
		if store.mergeWriteAttempts != 2 {
			t.Fatalf("expected 2 merge write attempts, got %d", store.mergeWriteAttempts)
		}
		kept, err := svc.Get(ctx, "child-keep")
		if err != nil || kept.MergedIntoID != merged.ID {
			t.Fatalf("expected child-keep repointed to %s, got %+v err=%v", merged.ID, kept, err)
		}
	})
}

func TestSaveSessionCheckIn_PreloadedLiveProfileRejectsNilMintedAtBeforeHydrating(t *testing.T) {
	now := time.Now().UTC()
	store := newMemSnapshotStore()
	liveFake := &fakeLiveLoadoutReader{
		loadout: makeLoadout("kin-inst-1", 1001, "en-inst-1", 2002, 3003, "pw-inst-1", 4004),
		ts:      &now,
	}
	svc := snapshot.NewService(store, &fakeUserReader{membershipType: 3}, liveFake, nil, nil)

	_, err := svc.SaveSessionCheckIn(t.Context(), "user-1", "4611686018467484863", "char-1", snapshot.SessionCheckInOptions{
		MembershipType: 3,
		LiveProfile: &domain.LiveProfile{
			CurrentCharacterID: "char-1",
			MintedAt:           nil,
		},
	})
	if err == nil {
		t.Fatal("expected SaveSessionCheckIn to reject preloaded LiveProfile with nil MintedAt")
	}
	if liveFake.hydrateCalls != 0 {
		t.Fatalf("expected 0 HydrateLiveLoadout calls when MintedAt is nil, got %d", liveFake.hydrateCalls)
	}
}

func TestSaveSessionCheckInArchivedSnapshotPreservesHistoryAndThrottlesByHash(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := time.Now()
		loadoutA := makeLoadout("kin-1", 111, "en-1", 222, 333, "pow-a", 401)
		hashA, err := loadoutA.Hash()
		if err != nil {
			t.Fatalf("loadoutA.Hash: %v", err)
		}
		loadoutB := makeLoadout("kin-1", 111, "en-1", 222, 333, "pow-b", 402)
		hashB, err := loadoutB.Hash()
		if err != nil {
			t.Fatalf("loadoutB.Hash: %v", err)
		}

		snapA := domain.CharacterSnapshot{
			ID:           "snap-a",
			UserID:       "user-1",
			CharacterID:  "char-1",
			Hash:         hashA,
			Loadout:      loadoutA,
			MergedIntoID: "snap-b",
			MergedAt:     &now,
		}
		snapB := domain.CharacterSnapshot{
			ID:            "snap-b",
			UserID:        "user-1",
			CharacterID:   "char-1",
			Hash:          hashB,
			Loadout:       loadoutB,
			MergedFromIDs: []string{"snap-a"},
		}

		store := newMemSnapshotStore(snapA, snapB)
		live := &fakeLiveLoadoutReader{loadout: loadoutA, ts: &now}
		svc := snapshot.NewService(store, &fakeUserReader{membershipType: 3}, live, newMockAggregateLinkUpdater(), nil)

		opts := snapshot.SessionCheckInOptions{
			MembershipType:    3,
			HeartbeatInterval: 30 * time.Minute,
		}
		first, err := svc.SaveSessionCheckIn(t.Context(), "user-1", "4611686018467484863", "char-1", opts)
		if err != nil {
			t.Fatalf("first SaveSessionCheckIn failed: %v", err)
		}
		if !first.HistoryRecorded || first.SnapshotID != "snap-b" || first.SnapshotHash != hashA {
			t.Fatalf("unexpected first check-in result: %+v (want SnapshotID=snap-b Hash=%s)", first, hashA)
		}
		if len(store.histories["snap-a"]) != 1 || len(store.histories["snap-b"]) != 0 {
			t.Fatalf("expected history recorded under snap-a only, got %+v", store.histories)
		}
		if gotPower := store.histories["snap-a"][0].Meta.PowerID; gotPower != "401" {
			t.Fatalf("expected snap-a history meta PowerID=401, got %q", gotPower)
		}

		time.Sleep(5 * time.Minute)
		now = time.Now()
		opts.LastSnapshotID = first.SnapshotID
		opts.LastSnapshotHash = first.SnapshotHash
		opts.LastSnapshotRecordedAt = first.RecordedAt

		second, err := svc.SaveSessionCheckIn(t.Context(), "user-1", "4611686018467484863", "char-1", opts)
		if err != nil {
			t.Fatalf("second SaveSessionCheckIn failed: %v", err)
		}
		if second.HistoryRecorded || second.SnapshotID != "snap-b" || second.SnapshotHash != hashA {
			t.Fatalf("expected throttled check-in pointing at snap-b with hashA, got %+v", second)
		}
		if len(store.histories["snap-a"]) != 1 || len(store.histories["snap-b"]) != 0 {
			t.Fatalf("expected throttled check-in to skip history write, got %+v", store.histories)
		}
	})
}

func TestSaveArchivedReResolvesWhenTargetDeletedBeforeHistoryWrite(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	loadoutA := makeLoadout("kin-1", 111, "en-1", 222, 333, "pow-a", 401)
	hashA, _ := loadoutA.Hash()
	loadoutB := makeLoadout("kin-1", 111, "en-1", 222, 333, "pow-b", 402)
	hashB, _ := loadoutB.Hash()

	snapA := domain.CharacterSnapshot{
		ID:           "snap-a",
		UserID:       "user-1",
		CharacterID:  "char-1",
		Hash:         hashA,
		Loadout:      loadoutA,
		MergedIntoID: "snap-b",
		MergedAt:     &now,
	}
	snapB := domain.CharacterSnapshot{
		ID:            "snap-b",
		UserID:        "user-1",
		CharacterID:   "char-1",
		Hash:          hashB,
		Loadout:       loadoutB,
		MergedFromIDs: []string{"snap-a"},
	}

	store := newMemSnapshotStore(snapA, snapB)
	store.beforeArchiveHistoryWrite = func() {
		delete(store.docs, "snap-b")
	}
	live := &fakeLiveLoadoutReader{loadout: loadoutA, ts: &now}
	svc := snapshot.NewService(store, &fakeUserReader{membershipType: 3}, live, newMockAggregateLinkUpdater(), nil)

	saved, err := svc.Save(ctx, "user-1", "4611686018467484863", "char-1")
	if err != nil {
		t.Fatalf("expected Save to recover after concurrent delete of snap-b, got %v", err)
	}
	if saved.ID != "snap-a" || saved.IsArchived() {
		t.Fatalf("expected Save to fall back to restored snap-a, got %+v", saved)
	}
	if len(store.histories["snap-a"]) != 1 || store.histories["snap-a"][0].Meta.PowerID != "401" {
		t.Fatalf("expected history recorded under restored snap-a with PowerID=401, got %+v", store.histories["snap-a"])
	}
}

func TestDeleteArchivedPreservesHistoryForPrimary(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	loadoutA := makeLoadout("kin-1", 111, "en-1", 222, 333, "pow-a", 401)
	hashA, _ := loadoutA.Hash()
	loadoutB := makeLoadout("kin-1", 111, "en-1", 222, 333, "pow-b", 402)
	hashB, _ := loadoutB.Hash()

	snapA := domain.CharacterSnapshot{
		ID:           "snap-a",
		UserID:       "user-1",
		CharacterID:  "char-1",
		Hash:         hashA,
		Loadout:      loadoutA,
		MergedIntoID: "snap-b",
		MergedAt:     &now,
	}
	snapB := domain.CharacterSnapshot{
		ID:            "snap-b",
		UserID:        "user-1",
		CharacterID:   "char-1",
		Hash:          hashB,
		Loadout:       loadoutB,
		MergedFromIDs: []string{"snap-a"},
	}

	store := newMemSnapshotStore(snapA, snapB)
	live := &fakeLiveLoadoutReader{loadout: loadoutA, ts: &now}
	svc := snapshot.NewService(store, &fakeUserReader{membershipType: 3}, live, newMockAggregateLinkUpdater(), nil)

	if _, err := svc.Save(ctx, "user-1", "4611686018467484863", "char-1"); err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	if err := svc.Delete(ctx, "snap-a", "user-1"); err != nil {
		t.Fatalf("Delete(snap-a) failed: %v", err)
	}

	matched, link, err := svc.FindBestFit(ctx, "user-1", "char-1", time.Now().UTC(), makeWeaponsMap(111, 222, 401))
	if err != nil {
		t.Fatalf("FindBestFit failed: %v", err)
	}
	if matched == nil || matched.ID != "snap-b" {
		t.Fatalf("expected preserved history to match snap-b after deleting snap-a, got %+v", matched)
	}
	if link.SnapshotID != "snap-b" || link.ConfidenceLevel != domain.ConfidenceHigh {
		t.Fatalf("expected link crediting snap-b with high confidence, got %+v", link)
	}
}

func TestDeleteArchivedRetriesWhenTargetMergesIntoNewPrimary(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	loadoutA := makeLoadout("kin-1", 111, "en-1", 222, 333, "pow-a", 401)
	hashA, _ := loadoutA.Hash()
	loadoutB := makeLoadout("kin-1", 111, "en-1", 222, 333, "pow-b", 402)
	hashB, _ := loadoutB.Hash()
	loadoutC := makeLoadout("kin-1", 111, "en-1", 222, 333, "pow-c", 403)
	hashC, _ := loadoutC.Hash()

	snapA := domain.CharacterSnapshot{
		ID:           "snap-a",
		UserID:       "user-1",
		CharacterID:  "char-1",
		Hash:         hashA,
		Loadout:      loadoutA,
		MergedIntoID: "snap-b",
		MergedAt:     &now,
	}
	snapB := domain.CharacterSnapshot{
		ID:            "snap-b",
		UserID:        "user-1",
		CharacterID:   "char-1",
		Hash:          hashB,
		Loadout:       loadoutB,
		MergedFromIDs: []string{"snap-a"},
	}
	snapC := domain.CharacterSnapshot{
		ID:          "snap-c",
		UserID:      "user-1",
		CharacterID: "char-1",
		Hash:        hashC,
		Loadout:     loadoutC,
	}

	store := newMemSnapshotStore(snapA, snapB, snapC)
	live := &fakeLiveLoadoutReader{loadout: loadoutA, ts: &now}
	svc := snapshot.NewService(store, &fakeUserReader{membershipType: 3}, live, newMockAggregateLinkUpdater(), nil)

	if _, err := svc.Save(ctx, "user-1", "4611686018467484863", "char-1"); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	// Simulate B merging into C between Delete resolving B and CopyHistoryToTarget reading B.
	store.beforeCopyHistory = func(_, _ string) {
		b := store.docs["snap-b"]
		b.MergedIntoID = "snap-c"
		store.docs["snap-b"] = b
		a := store.docs["snap-a"]
		a.MergedIntoID = "snap-c"
		store.docs["snap-a"] = a
	}

	if err := svc.Delete(ctx, "snap-a", "user-1"); err != nil {
		t.Fatalf("Delete(snap-a) failed: %v", err)
	}
	if len(store.histories["snap-c"]) != 1 || store.histories["snap-c"][0].Meta.PowerID != "401" {
		t.Fatalf("expected preserved history to reach snap-c, got snap-b=%v snap-c=%v", store.histories["snap-b"], store.histories["snap-c"])
	}
	if store.deleting["snap-a"] {
		// snap-a is already deleted; verify it's gone from docs.
		if _, exists := store.docs["snap-a"]; exists {
			t.Fatal("expected snap-a deleted")
		}
	}
}

func TestSnapshotMakePrimary(t *testing.T) {
	ctx := t.Context()
	now := time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)
	focusedAt := now.Add(-time.Hour)
	sibMergedAt := now.Add(-2 * time.Hour)

	store := newMemSnapshotStore()
	store.docs["snap-b"] = domain.CharacterSnapshot{
		ID: "snap-b", UserID: "user-1", CharacterID: "char-1", Name: "Build B",
		MergedFromIDs: []string{"snap-a1", "snap-a2"}, IsFocused: true, FocusedAt: &focusedAt,
	}
	store.docs["snap-a1"] = domain.CharacterSnapshot{
		ID: "snap-a1", UserID: "user-1", CharacterID: "char-1", Name: "Build A1",
		MergedIntoID: "snap-b", MergedAt: &sibMergedAt,
	}
	store.docs["snap-a2"] = domain.CharacterSnapshot{
		ID: "snap-a2", UserID: "user-1", CharacterID: "char-1", Name: "Build A2",
		MergedIntoID: "snap-b", MergedAt: &sibMergedAt,
	}
	store.revisions["snap-b"] = now
	store.revisions["snap-a1"] = now
	store.revisions["snap-a2"] = now

	loadouts := []struct {
		id             string
		powerWeapon    int64
		wantOriginalID string
	}{
		{id: "snap-a1", powerWeapon: 401},
		{id: "snap-b", powerWeapon: 402, wantOriginalID: "snap-b"},
		{id: "snap-a2", powerWeapon: 403, wantOriginalID: "snap-a2"},
	}
	for _, worn := range loadouts {
		doc := store.docs[worn.id]
		doc.Loadout = makeLoadout("kin-1", 111, "en-1", 222, 333, "power-"+worn.id, worn.powerWeapon)
		hash, err := doc.Loadout.Hash()
		if err != nil {
			t.Fatalf("hash %s loadout: %v", worn.id, err)
		}
		doc.Hash = hash
		store.docs[worn.id] = doc
	}

	aggs := &mockAggregateLinkUpdater{
		aggs: map[string]domain.Aggregate{
			"agg-a1": {ID: "agg-a1", SnapshotIDs: []string{"snap-b"}, SnapshotLinks: map[string]domain.SnapshotLink{"char-1": {CharacterID: "char-1", SnapshotID: "snap-b", OriginalSnapshotID: "snap-a1"}}},
			"agg-b":  {ID: "agg-b", SnapshotIDs: []string{"snap-b"}, SnapshotLinks: map[string]domain.SnapshotLink{"char-1": {CharacterID: "char-1", SnapshotID: "snap-b"}}},
			"agg-a2": {ID: "agg-a2", SnapshotIDs: []string{"snap-b"}, SnapshotLinks: map[string]domain.SnapshotLink{"char-1": {CharacterID: "char-1", SnapshotID: "snap-b", OriginalSnapshotID: "snap-a2"}}},
		},
	}
	live := &fakeLiveLoadoutReader{}
	svc := snapshot.NewService(store, nil, live, aggs, nil)

	if _, err := svc.MakePrimary(ctx, "other-user", "snap-a1"); !errors.Is(err, snapshot.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized, got %v", err)
	}
	if _, err := svc.MakePrimary(ctx, "user-1", "snap-b"); !errors.Is(err, snapshot.ErrInvalidRestore) {
		t.Fatalf("expected ErrInvalidRestore for active snapshot, got %v", err)
	}

	attempts, rebinds := 0, 0
	store.beforeMakePrimaryWrite = func() {
		attempts++
		if attempts == 1 {
			// Stale every revision so a retry must reload both primaries and the sibling.
			for _, worn := range loadouts {
				store.bumpRevisionLocked(worn.id)
			}
		}
	}
	aggs.beforeMakePrimaryRebind = func() error {
		rebinds++
		if attempts != 2 || store.docs["snap-a1"].IsArchived() ||
			store.docs["snap-b"].MergedIntoID != "snap-a1" || store.docs["snap-a2"].MergedIntoID != "snap-a1" {
			t.Fatal("aggregate rebind ran before the retried swap committed")
		}
		return nil
	}
	promoted, err := svc.MakePrimary(ctx, "user-1", "snap-a1")
	if err != nil {
		t.Fatalf("MakePrimary(snap-a1) error = %v", err)
	}
	if attempts != 2 || rebinds != 1 {
		t.Fatalf("expected two swap attempts and one rebind, got %d attempts and %d rebinds", attempts, rebinds)
	}
	store.beforeMakePrimaryWrite = nil
	aggs.beforeMakePrimaryRebind = nil
	if promoted.MergedIntoID != "" || !promoted.IsFocused {
		t.Fatalf("unexpected promoted snapshot: %+v", promoted)
	}
	if store.docs["snap-b"].MergedIntoID != "snap-a1" || store.docs["snap-b"].IsFocused {
		t.Fatalf("unexpected archived old primary: %+v", store.docs["snap-b"])
	}
	if store.docs["snap-a2"].MergedIntoID != "snap-a1" || !store.docs["snap-a2"].MergedAt.Equal(sibMergedAt) {
		t.Fatalf("sibling mergedAt not preserved: %+v", store.docs["snap-a2"])
	}
	if aggs.aggs["agg-a1"].SnapshotLinks["char-1"].OriginalSnapshotID != "" {
		t.Fatalf("expected agg-a1 original cleared, got %+v", aggs.aggs["agg-a1"].SnapshotLinks["char-1"])
	}
	if aggs.aggs["agg-b"].SnapshotLinks["char-1"].OriginalSnapshotID != "snap-b" {
		t.Fatalf("expected agg-b original=snap-b, got %+v", aggs.aggs["agg-b"].SnapshotLinks["char-1"])
	}
	if aggs.aggs["agg-a2"].SnapshotLinks["char-1"].OriginalSnapshotID != "snap-a2" {
		t.Fatalf("expected agg-a2 original=snap-a2, got %+v", aggs.aggs["agg-a2"].SnapshotLinks["char-1"])
	}
	for _, worn := range loadouts {
		t.Run("check-in wearing "+worn.id, func(t *testing.T) {
			live.loadout = store.docs[worn.id].Loadout
			live.ts = new(time.Now())
			checkIn, err := svc.SaveSessionCheckIn(t.Context(), "user-1", "4611686018467484863", "char-1", snapshot.SessionCheckInOptions{MembershipType: 3})
			if err != nil {
				t.Fatalf("SaveSessionCheckIn: %v", err)
			}
			if !checkIn.HistoryRecorded || checkIn.SnapshotID != "snap-a1" {
				t.Fatalf("expected check-in to record history and credit snap-a1, got %+v", checkIn)
			}
			_, link, err := svc.FindBestFit(t.Context(), "user-1", "char-1", *live.ts, makeWeaponsMap(111, 222, worn.powerWeapon))
			if err != nil {
				t.Fatalf("FindBestFit: %v", err)
			}
			if link.SnapshotID != "snap-a1" || link.OriginalSnapshotID != worn.wantOriginalID {
				t.Fatalf("expected link to snap-a1 with original %q, got %+v", worn.wantOriginalID, link)
			}
		})
	}
	// Round-trip: make B primary again
	if _, err := svc.MakePrimary(ctx, "user-1", "snap-b"); err != nil {
		t.Fatalf("round-trip MakePrimary(snap-b) error = %v", err)
	}
	if aggs.aggs["agg-b"].SnapshotLinks["char-1"].SnapshotID != "snap-b" || aggs.aggs["agg-b"].SnapshotLinks["char-1"].OriginalSnapshotID != "" {
		t.Fatalf("expected agg-b restored to primary, got %+v", aggs.aggs["agg-b"].SnapshotLinks["char-1"])
	}
}

func TestSnapshotMakePrimaryReturnsRebindError(t *testing.T) {
	store := newMemSnapshotStore(
		domain.CharacterSnapshot{ID: "snap-a", UserID: "user-1", CharacterID: "char-1", MergedIntoID: "snap-b"},
		domain.CharacterSnapshot{ID: "snap-b", UserID: "user-1", CharacterID: "char-1", MergedFromIDs: []string{"snap-a"}},
	)
	rebindErr := errors.New("aggregate rebind failed")
	aggs := newMockAggregateLinkUpdater()
	aggs.beforeMakePrimaryRebind = func() error {
		return rebindErr
	}
	svc := snapshot.NewService(store, nil, nil, aggs, nil)

	promoted, err := svc.MakePrimary(t.Context(), "user-1", "snap-a")
	if !errors.Is(err, snapshot.ErrMakePrimaryRebindFailed) {
		t.Fatalf("MakePrimary error = %v, want ErrMakePrimaryRebindFailed", err)
	}
	if !errors.Is(err, rebindErr) {
		t.Fatalf("MakePrimary error = %v, want %v", err, rebindErr)
	}
	if promoted.ID != "snap-a" || promoted.IsArchived() {
		t.Fatalf("MakePrimary returned %+v, want active snap-a", promoted)
	}
	if store.docs["snap-a"].IsArchived() || store.docs["snap-b"].MergedIntoID != "snap-a" {
		t.Fatal("expected the swap to be committed when the aggregate rebind failed")
	}
}

func TestSnapshotMakePrimaryRetryFailures(t *testing.T) {
	for _, tc := range []struct {
		name           string
		restoreOnWrite bool
		wantErr        error
	}{
		{name: "retry exhaustion", wantErr: snapshot.ErrRevisionConflict},
		{name: "restored during retry", restoreOnWrite: true, wantErr: snapshot.ErrInvalidRestore},
	} {
		t.Run(tc.name, func(t *testing.T) {
			archived := domain.CharacterSnapshot{
				ID: "snap-a", UserID: "user-1", CharacterID: "char-1", MergedIntoID: "snap-b",
				MergedAt: new(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)),
			}
			primary := domain.CharacterSnapshot{
				ID: "snap-b", UserID: "user-1", CharacterID: "char-1", MergedFromIDs: []string{"snap-a", "snap-c"},
			}
			sibling := archived
			sibling.ID = "snap-c"
			store := newMemSnapshotStore(archived, primary, sibling)
			attempts := 0
			store.beforeMakePrimaryWrite = func() {
				attempts++
				store.bumpRevisionLocked(archived.ID)
				if tc.restoreOnWrite && attempts == 1 {
					restored := archived
					restored.MergedIntoID = ""
					restored.MergedAt = nil
					store.docs[restored.ID] = restored
					remainingPrimary := primary
					remainingPrimary.MergedFromIDs = []string{sibling.ID}
					store.docs[primary.ID] = remainingPrimary
					store.bumpRevisionLocked(primary.ID)
				}
			}
			aggs := newMockAggregateLinkUpdater()
			aggs.beforeMakePrimaryRebind = func() error {
				t.Fatal("aggregate rebind called without a committed promotion")
				return nil
			}
			svc := snapshot.NewService(store, nil, nil, aggs, nil)

			promoted, err := svc.MakePrimary(t.Context(), "user-1", archived.ID)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("MakePrimary error = %v, want %v", err, tc.wantErr)
			}
			if !reflect.DeepEqual(promoted, domain.CharacterSnapshot{}) {
				t.Fatalf("MakePrimary returned %+v, want empty snapshot", promoted)
			}
			if tc.restoreOnWrite {
				if attempts != 1 {
					t.Fatalf("batch attempts = %d, want 1 before retry rejects the restored snapshot", attempts)
				}
				return
			}
			if attempts < 2 {
				t.Fatalf("batch attempts = %d, want multiple attempts before exhaustion", attempts)
			}
			for _, want := range []domain.CharacterSnapshot{archived, primary, sibling} {
				if got := store.docs[want.ID]; !reflect.DeepEqual(got, want) {
					t.Errorf("snapshot %s changed after retry exhaustion: got %+v, want %+v", want.ID, got, want)
				}
			}
		})
	}
}

func TestSnapshotMakePrimaryPreconditions(t *testing.T) {
	for _, tc := range []struct {
		name       string
		userID     string
		snapshotID string
		wantErr    error
	}{
		{name: "empty user ID", snapshotID: "missing", wantErr: snapshot.ErrUnauthorized},
		{name: "empty snapshot ID", userID: "user-1", wantErr: snapshot.ErrInvalidRestore},
		{name: "missing snapshot", userID: "user-1", snapshotID: "missing", wantErr: snapshot.ErrNotFound},
		{name: "archived primary", userID: "user-1", snapshotID: "snap-a", wantErr: snapshot.ErrInvalidRestore},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := newMemSnapshotStore(
				domain.CharacterSnapshot{ID: "snap-a", UserID: "user-1", CharacterID: "char-1", MergedIntoID: "snap-b"},
				domain.CharacterSnapshot{ID: "snap-b", UserID: "user-1", CharacterID: "char-1", MergedIntoID: "snap-c", MergedFromIDs: []string{"snap-a"}},
				domain.CharacterSnapshot{ID: "snap-c", UserID: "user-1", CharacterID: "char-1", MergedFromIDs: []string{"snap-b"}},
			)
			store.beforeMakePrimaryWrite = func() {
				t.Fatal("batch write called after failing a MakePrimary precondition")
			}
			svc := snapshot.NewService(store, nil, nil, nil, nil)

			if _, err := svc.MakePrimary(t.Context(), tc.userID, tc.snapshotID); !errors.Is(err, tc.wantErr) {
				t.Fatalf("MakePrimary error = %v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestSnapshotRestore(t *testing.T) {
	ctx := t.Context()
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)

	t.Run("restores archived source while keeping sibling merged and rebinding pre- and post-merge matches", func(t *testing.T) {
		loadoutA := makeLoadout("kin-1", 111, "en-1", 222, 333, "pow-a", 401)
		loadoutA2 := makeLoadout("kin-1", 111, "en-1", 222, 333, "pow-a2", 402)
		loadoutB := makeLoadout("kin-1", 111, "en-1", 222, 333, "pow-b", 403)
		hashA, _ := loadoutA.Hash()
		hashA2, _ := loadoutA2.Hash()
		hashB, _ := loadoutB.Hash()

		snapA := domain.CharacterSnapshot{
			ID:           "snap-a",
			UserID:       "user-1",
			CharacterID:  "char-1",
			Hash:         hashA,
			Loadout:      loadoutA,
			MergedIntoID: "snap-b",
			MergedAt:     new(now.Add(-time.Hour)),
		}
		snapA2 := domain.CharacterSnapshot{
			ID:           "snap-a2",
			UserID:       "user-1",
			CharacterID:  "char-1",
			Hash:         hashA2,
			Loadout:      loadoutA2,
			MergedIntoID: "snap-b",
			MergedAt:     new(now.Add(-time.Hour)),
		}
		snapB := domain.CharacterSnapshot{
			ID:            "snap-b",
			UserID:        "user-1",
			CharacterID:   "char-1",
			Hash:          hashB,
			Loadout:       loadoutB,
			MergedFromIDs: []string{"snap-a", "snap-a2"},
		}

		store := newMemSnapshotStore(snapA, snapA2, snapB)
		aggs := newMockAggregateLinkUpdater()
		aggs.aggs["agg-pre-a"] = domain.Aggregate{
			ID:          "agg-pre-a",
			SnapshotIDs: []string{"snap-b"},
			SnapshotLinks: map[string]domain.SnapshotLink{
				"char-1": {CharacterID: "char-1", SnapshotID: "snap-b", OriginalSnapshotID: "snap-a", ConfidenceSource: domain.ConfidenceSourceUser},
			},
		}
		aggs.aggs["agg-post-a"] = domain.Aggregate{
			ID:          "agg-post-a",
			SnapshotIDs: []string{"snap-b"},
			SnapshotLinks: map[string]domain.SnapshotLink{
				"char-1": {CharacterID: "char-1", SnapshotID: "snap-b", OriginalSnapshotID: "snap-a", ConfidenceSource: domain.ConfidenceSourceSystem},
			},
		}
		aggs.aggs["agg-own-b"] = domain.Aggregate{
			ID:          "agg-own-b",
			SnapshotIDs: []string{"snap-b"},
			SnapshotLinks: map[string]domain.SnapshotLink{
				"char-1": {CharacterID: "char-1", SnapshotID: "snap-b", ConfidenceSource: domain.ConfidenceSourceSystem},
			},
		}
		aggs.aggs["agg-sib-a2"] = domain.Aggregate{
			ID:          "agg-sib-a2",
			SnapshotIDs: []string{"snap-b"},
			SnapshotLinks: map[string]domain.SnapshotLink{
				"char-1": {CharacterID: "char-1", SnapshotID: "snap-b", OriginalSnapshotID: "snap-a2", ConfidenceSource: domain.ConfidenceSourceUser},
			},
		}

		live := &fakeLiveLoadoutReader{loadout: loadoutA, ts: new(now)}
		svc := snapshot.NewService(store, &fakeUserReader{membershipType: 3}, live, aggs, nil)

		restored, err := svc.Restore(ctx, "user-1", "snap-a")
		if err != nil {
			t.Fatalf("Restore failed: %v", err)
		}
		if restored.IsArchived() || restored.MergedAt != nil {
			t.Fatalf("expected restored snapshot active with cleared archive fields, got %+v", restored)
		}
		if got := store.docs["snap-b"].MergedFromIDs; !slices.Equal(got, []string{"snap-a2"}) {
			t.Fatalf("expected B.MergedFromIDs=[snap-a2], got %v", got)
		}
		if !store.docs["snap-a2"].IsArchived() || store.docs["snap-a2"].MergedIntoID != "snap-b" {
			t.Fatalf("expected sibling snap-a2 still merged into snap-b, got %+v", store.docs["snap-a2"])
		}
		for _, id := range []string{"agg-pre-a", "agg-post-a"} {
			agg := aggs.aggs[id]
			link := agg.SnapshotLinks["char-1"]
			if !slices.Equal(agg.SnapshotIDs, []string{"snap-a"}) || link.SnapshotID != "snap-a" || link.OriginalSnapshotID != "" {
				t.Fatalf("%s: expected rebound to snap-a with cleared originalSnapshotId, got ids=%v link=%+v", id, agg.SnapshotIDs, link)
			}
		}
		if aggs.aggs["agg-own-b"].SnapshotLinks["char-1"].SnapshotID != "snap-b" {
			t.Fatalf("expected B's own match untouched on snap-b, got %+v", aggs.aggs["agg-own-b"])
		}
		if link := aggs.aggs["agg-sib-a2"].SnapshotLinks["char-1"]; link.SnapshotID != "snap-b" || link.OriginalSnapshotID != "snap-a2" {
			t.Fatalf("expected sibling A2 match untouched on snap-b, got %+v", link)
		}

		// Subsequent check-in wearing A attributes directly to A.
		checkIn, err := svc.SaveSessionCheckIn(ctx, "user-1", "4611686018467484863", "char-1", snapshot.SessionCheckInOptions{MembershipType: 3})
		if err != nil {
			t.Fatalf("SaveSessionCheckIn after restore failed: %v", err)
		}
		if checkIn.SnapshotID != "snap-a" {
			t.Fatalf("expected subsequent check-in to link directly to snap-a, got %s", checkIn.SnapshotID)
		}
	})

	t.Run("allows restoring legacy merged group with empty or incompatible gear", func(t *testing.T) {
		snapA := domain.CharacterSnapshot{
			ID:           "legacy-a",
			UserID:       "user-1",
			CharacterID:  "char-1",
			MergedIntoID: "legacy-b",
			MergedAt:     new(now.Add(-24 * time.Hour)),
		}
		snapB := domain.CharacterSnapshot{
			ID:            "legacy-b",
			UserID:        "user-1",
			CharacterID:   "char-1",
			Loadout:       makeLoadout("kin-diff", 999, "en-diff", 888, 777, "pow-diff", 666),
			MergedFromIDs: []string{"legacy-a"},
		}
		store := newMemSnapshotStore(snapA, snapB)
		svc := snapshot.NewService(store, nil, nil, newMockAggregateLinkUpdater(), nil)

		restored, err := svc.Restore(ctx, "user-1", "legacy-a")
		if err != nil {
			t.Fatalf("expected legacy restore to succeed, got %v", err)
		}
		if restored.IsArchived() || len(store.docs["legacy-b"].MergedFromIDs) != 0 {
			t.Fatalf("unexpected legacy restore state: restored=%+v target=%+v", restored, store.docs["legacy-b"])
		}
	})

	t.Run("retries on transient CAS revision conflict", func(t *testing.T) {
		snapA := domain.CharacterSnapshot{
			ID:           "cas-a",
			UserID:       "user-1",
			CharacterID:  "char-1",
			MergedIntoID: "cas-b",
			MergedAt:     new(now),
		}
		snapB := domain.CharacterSnapshot{
			ID:            "cas-b",
			UserID:        "user-1",
			CharacterID:   "char-1",
			MergedFromIDs: []string{"cas-a"},
		}
		store := newMemSnapshotStore(snapA, snapB)
		conflicts := 0
		store.beforeApplyRestore = func() {
			if conflicts == 0 {
				conflicts++
				store.bumpRevisionLocked("cas-b")
			}
		}
		svc := snapshot.NewService(store, nil, nil, newMockAggregateLinkUpdater(), nil)

		restored, err := svc.Restore(ctx, "user-1", "cas-a")
		if err != nil {
			t.Fatalf("expected retry to succeed after CAS conflict, got %v", err)
		}
		if conflicts != 1 || restored.IsArchived() {
			t.Fatalf("expected 1 conflict and active snapshot, conflicts=%d restored=%+v", conflicts, restored)
		}
	})

	t.Run("heals orphaned archived snapshot and rebinds surviving aggregate when merge target is missing", func(t *testing.T) {
		snapA := domain.CharacterSnapshot{
			ID:           "orphan-a",
			UserID:       "user-1",
			CharacterID:  "char-1",
			MergedIntoID: "missing-b",
			MergedAt:     new(now),
		}
		store := newMemSnapshotStore(snapA)
		aggs := newMockAggregateLinkUpdater()
		aggs.aggs["agg-orphan"] = domain.Aggregate{
			ID:          "agg-orphan",
			SnapshotIDs: []string{"missing-b"},
			SnapshotLinks: map[string]domain.SnapshotLink{
				"char-1": {CharacterID: "char-1", SnapshotID: "missing-b", OriginalSnapshotID: "orphan-a"},
			},
		}
		svc := snapshot.NewService(store, nil, nil, aggs, nil)

		restored, err := svc.Restore(ctx, "user-1", "orphan-a")
		if err != nil {
			t.Fatalf("expected orphan restore to succeed, got %v", err)
		}
		if restored.IsArchived() || restored.MergedAt != nil || aggs.restoreCalls != 1 {
			t.Fatalf("unexpected orphan restore result: restored=%+v restoreCalls=%d", restored, aggs.restoreCalls)
		}
		if link := aggs.aggs["agg-orphan"].SnapshotLinks["char-1"]; link.SnapshotID != "orphan-a" || link.OriginalSnapshotID != "" {
			t.Fatalf("expected surviving orphan aggregate rebound to orphan-a, got %+v", link)
		}
	})

	t.Run("restoring B in legacy A->B->C reconciles C reverse ref so merging C does not re-archive restored A", func(t *testing.T) {
		loadoutA := makeLoadout("kin-1", 111, "en-1", 222, 333, "pow-a", 401)
		loadoutB := makeLoadout("kin-1", 111, "en-1", 222, 333, "pow-b", 402)
		loadoutC := makeLoadout("kin-1", 111, "en-1", 222, 333, "pow-c", 403)
		loadoutD := makeLoadout("kin-1", 111, "en-1", 222, 333, "pow-d", 404)
		snapA := domain.CharacterSnapshot{ID: "ord-a", UserID: "user-1", CharacterID: "char-1", Loadout: loadoutA, MergedIntoID: "ord-b", MergedAt: new(now)}
		snapB := domain.CharacterSnapshot{ID: "ord-b", UserID: "user-1", CharacterID: "char-1", Loadout: loadoutB, MergedIntoID: "ord-c", MergedFromIDs: []string{"ord-a"}, MergedAt: new(now)}
		snapC := domain.CharacterSnapshot{ID: "ord-c", UserID: "user-1", CharacterID: "char-1", Loadout: loadoutC, MergedFromIDs: []string{"ord-b", "ord-a"}}
		snapD := domain.CharacterSnapshot{ID: "ord-d", UserID: "user-1", CharacterID: "char-1", Loadout: loadoutD}
		store := newMemSnapshotStore(snapA, snapB, snapC, snapD)
		svc := snapshot.NewService(store, nil, nil, newMockAggregateLinkUpdater(), nil)

		if _, err := svc.Restore(ctx, "user-1", "ord-b"); err != nil {
			t.Fatalf("Restore(B) failed: %v", err)
		}
		if len(store.docs["ord-c"].MergedFromIDs) != 0 {
			t.Fatalf("expected C.MergedFromIDs reconciled empty after restoring B, got %v", store.docs["ord-c"].MergedFromIDs)
		}
		if _, err := svc.Restore(ctx, "user-1", "ord-a"); err != nil {
			t.Fatalf("Restore(A) failed: %v", err)
		}
		if _, err := svc.Merge(ctx, "user-1", "ord-d", []string{"ord-c"}); err != nil {
			t.Fatalf("Merge(D, [C]) failed: %v", err)
		}
		if store.docs["ord-a"].IsArchived() {
			t.Fatalf("expected restored A to remain active after merging C into D, got %+v", store.docs["ord-a"])
		}
	})

	t.Run("checks ownership before archived status on legacy chain root", func(t *testing.T) {
		snapA := domain.CharacterSnapshot{ID: "own-a", UserID: "user-1", CharacterID: "char-1", MergedIntoID: "own-b", MergedAt: new(now)}
		snapB := domain.CharacterSnapshot{ID: "own-b", UserID: "user-1", CharacterID: "char-1", MergedIntoID: "own-c", MergedAt: new(now)}
		snapC := domain.CharacterSnapshot{ID: "own-c", UserID: "other-user", CharacterID: "char-1", MergedIntoID: "own-d", MergedAt: new(now)}
		store := newMemSnapshotStore(snapA, snapB, snapC)
		svc := snapshot.NewService(store, nil, nil, newMockAggregateLinkUpdater(), nil)

		if _, err := svc.Restore(ctx, "user-1", "own-a"); !errors.Is(err, snapshot.ErrUnauthorized) {
			t.Fatalf("expected ErrUnauthorized before archived check on chain root, got %v", err)
		}
	})

	t.Run("restores unflattened legacy one-hop chain across both B and C", func(t *testing.T) {
		snapA := domain.CharacterSnapshot{
			ID:           "chain-a",
			UserID:       "user-1",
			CharacterID:  "char-1",
			MergedIntoID: "chain-b",
			MergedAt:     new(now),
		}
		snapB := domain.CharacterSnapshot{
			ID:            "chain-b",
			UserID:        "user-1",
			CharacterID:   "char-1",
			MergedIntoID:  "chain-c",
			MergedFromIDs: []string{"chain-a"},
			MergedAt:      new(now),
		}
		snapC := domain.CharacterSnapshot{
			ID:            "chain-c",
			UserID:        "user-1",
			CharacterID:   "char-1",
			MergedFromIDs: []string{"chain-b", "chain-a"},
		}
		store := newMemSnapshotStore(snapA, snapB, snapC)
		aggs := newMockAggregateLinkUpdater()
		aggs.aggs["agg-chain-b"] = domain.Aggregate{
			ID:          "agg-chain-b",
			SnapshotIDs: []string{"chain-b"},
			SnapshotLinks: map[string]domain.SnapshotLink{
				"char-1": {CharacterID: "char-1", SnapshotID: "chain-b", OriginalSnapshotID: "chain-a"},
			},
		}
		aggs.aggs["agg-chain-c"] = domain.Aggregate{
			ID:          "agg-chain-c",
			SnapshotIDs: []string{"chain-c"},
			SnapshotLinks: map[string]domain.SnapshotLink{
				"char-1": {CharacterID: "char-1", SnapshotID: "chain-c", OriginalSnapshotID: "chain-a"},
			},
		}
		svc := snapshot.NewService(store, nil, nil, aggs, nil)

		restored, err := svc.Restore(ctx, "user-1", "chain-a")
		if err != nil {
			t.Fatalf("expected unflattened chain restore to succeed, got %v", err)
		}
		if restored.IsArchived() || len(store.docs["chain-b"].MergedFromIDs) != 0 || !slices.Equal(store.docs["chain-c"].MergedFromIDs, []string{"chain-b"}) {
			t.Fatalf("unexpected chain state: restored=%+v b=%+v c=%+v", restored, store.docs["chain-b"], store.docs["chain-c"])
		}
		for _, aggID := range []string{"agg-chain-b", "agg-chain-c"} {
			if link := aggs.aggs[aggID].SnapshotLinks["char-1"]; link.SnapshotID != "chain-a" || link.OriginalSnapshotID != "" {
				t.Fatalf("%s: expected aggregate rebound to chain-a, got %+v", aggID, link)
			}
		}
	})

	t.Run("rejects unauthorized, non-archived, missing, and empty inputs", func(t *testing.T) {
		active := domain.CharacterSnapshot{ID: "active-1", UserID: "user-1", CharacterID: "char-1"}
		archived := domain.CharacterSnapshot{ID: "arch-1", UserID: "user-1", CharacterID: "char-1", MergedIntoID: "active-1"}
		store := newMemSnapshotStore(active, archived)
		svc := snapshot.NewService(store, nil, nil, newMockAggregateLinkUpdater(), nil)

		if _, err := svc.Restore(ctx, "", "arch-1"); !errors.Is(err, snapshot.ErrUnauthorized) {
			t.Fatalf("expected ErrUnauthorized for empty user, got %v", err)
		}
		if _, err := svc.Restore(ctx, "user-1", ""); !errors.Is(err, snapshot.ErrInvalidRestore) {
			t.Fatalf("expected ErrInvalidRestore for empty snapshotID, got %v", err)
		}
		if _, err := svc.Restore(ctx, "other-user", "arch-1"); !errors.Is(err, snapshot.ErrUnauthorized) {
			t.Fatalf("expected ErrUnauthorized for non-owner, got %v", err)
		}
		if _, err := svc.Restore(ctx, "user-1", "active-1"); !errors.Is(err, snapshot.ErrInvalidRestore) {
			t.Fatalf("expected ErrInvalidRestore for non-archived snapshot, got %v", err)
		}
		if _, err := svc.Restore(ctx, "user-1", "missing"); !errors.Is(err, snapshot.ErrNotFound) {
			t.Fatalf("expected ErrNotFound for missing snapshot, got %v", err)
		}
	})
}

func TestSnapshotMergeRebindsRepointedChildren(t *testing.T) {
	ctx := t.Context()
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	loadoutA := makeLoadout("kin-1", 111, "en-1", 222, 333, "pow-a", 401)
	loadoutB := makeLoadout("kin-1", 111, "en-1", 222, 333, "pow-b", 402)
	loadoutC := makeLoadout("kin-1", 111, "en-1", 222, 333, "pow-c", 403)
	hashA, _ := loadoutA.Hash()
	hashB, _ := loadoutB.Hash()
	hashC, _ := loadoutC.Hash()

	// Simulate A->B having committed its snapshot batch and paused before rebinding A's match.
	snapA := domain.CharacterSnapshot{
		ID:           "snap-a",
		UserID:       "user-1",
		CharacterID:  "char-1",
		Hash:         hashA,
		Loadout:      loadoutA,
		MergedIntoID: "snap-b",
		MergedAt:     new(now),
	}
	snapB := domain.CharacterSnapshot{
		ID:            "snap-b",
		UserID:        "user-1",
		CharacterID:   "char-1",
		Hash:          hashB,
		Loadout:       loadoutB,
		MergedFromIDs: []string{"snap-a"},
	}
	snapC := domain.CharacterSnapshot{
		ID:          "snap-c",
		UserID:      "user-1",
		CharacterID: "char-1",
		Hash:        hashC,
		Loadout:     loadoutC,
	}

	store := newMemSnapshotStore(snapA, snapB, snapC)
	aggs := newMockAggregateLinkUpdater()
	aggs.aggs["agg-on-a"] = domain.Aggregate{
		ID:          "agg-on-a",
		SnapshotIDs: []string{"snap-a"},
		SnapshotLinks: map[string]domain.SnapshotLink{
			"char-1": {CharacterID: "char-1", SnapshotID: "snap-a"},
		},
	}
	svc := snapshot.NewService(store, nil, nil, aggs, nil)

	if _, err := svc.Merge(ctx, "user-1", "snap-c", []string{"snap-b"}); err != nil {
		t.Fatalf("Merge(C, [B]) failed: %v", err)
	}
	agg := aggs.aggs["agg-on-a"]
	if !slices.Equal(agg.SnapshotIDs, []string{"snap-c"}) || agg.SnapshotLinks["char-1"].SnapshotID != "snap-c" || agg.SnapshotLinks["char-1"].OriginalSnapshotID != "snap-a" {
		t.Fatalf("expected repointed child A's match rebound to C with originalSnapshotId=snap-a, got ids=%v link=%+v", agg.SnapshotIDs, agg.SnapshotLinks["char-1"])
	}
}

func TestRestoreBatchWritePreconditionsAndAffectedIDs(t *testing.T) {
	rev := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)

	t.Run("validates source and target preconditions", func(t *testing.T) {
		valid := snapshot.RestoreBatchWrite{
			SourceID:       "snap-a",
			SourceRevision: rev,
			Targets:        []snapshot.RestoreTargetWrite{{ID: "snap-b", Revision: rev}},
		}
		if err := valid.Validate(); err != nil {
			t.Fatalf("expected valid batch, got %v", err)
		}
		if err := (snapshot.RestoreBatchWrite{SourceRevision: rev}).Validate(); !errors.Is(err, snapshot.ErrNotFound) {
			t.Fatalf("expected ErrNotFound for empty SourceID, got %v", err)
		}
		if err := (snapshot.RestoreBatchWrite{SourceID: "snap-a"}).Validate(); !errors.Is(err, snapshot.ErrRevisionConflict) {
			t.Fatalf("expected ErrRevisionConflict for zero SourceRevision, got %v", err)
		}
		if err := (snapshot.RestoreBatchWrite{
			SourceID:       "snap-a",
			SourceRevision: rev,
			Targets:        []snapshot.RestoreTargetWrite{{ID: "", Revision: rev}},
		}).Validate(); !errors.Is(err, snapshot.ErrRevisionConflict) {
			t.Fatalf("expected ErrRevisionConflict for empty target ID, got %v", err)
		}
		if err := (snapshot.RestoreBatchWrite{
			SourceID:       "snap-a",
			SourceRevision: rev,
			Targets:        []snapshot.RestoreTargetWrite{{ID: "snap-b"}},
		}).Validate(); !errors.Is(err, snapshot.ErrRevisionConflict) {
			t.Fatalf("expected ErrRevisionConflict for zero target revision, got %v", err)
		}
	})

	t.Run("rejects delete-fenced source", func(t *testing.T) {
		batch := snapshot.RestoreBatchWrite{SourceID: "snap-a", SourceRevision: rev}
		if err := batch.ValidateSource(false); err != nil {
			t.Fatalf("expected nil for non-fenced source, got %v", err)
		}
		if err := batch.ValidateSource(true); !errors.Is(err, snapshot.ErrNotFound) {
			t.Fatalf("expected ErrNotFound for delete-fenced source, got %v", err)
		}
	})

	t.Run("returns source and non-empty target IDs", func(t *testing.T) {
		batch := snapshot.RestoreBatchWrite{
			SourceID: "snap-a",
			Targets: []snapshot.RestoreTargetWrite{
				{ID: "snap-b"},
				{ID: ""},
				{ID: "snap-c"},
			},
		}
		got := batch.AffectedSnapshotIDs()
		if !slices.Equal(got, []string{"snap-a", "snap-b", "snap-c"}) {
			t.Fatalf("AffectedSnapshotIDs() = %v, want [snap-a snap-b snap-c]", got)
		}
	})
}

func TestMakePrimaryBatchWriteValidate(t *testing.T) {
	rev := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name          string
		siblingIDs    []string
		mergedFromIDs []string
		wantErr       error
	}{
		{"valid", []string{"sibling"}, []string{"old", "sibling"}, nil},
		{"preserved descendant", []string{"sibling"}, []string{"old", "sibling", "descendant"}, nil},
		{"new primary as sibling", []string{"new"}, []string{"old", "new"}, snapshot.ErrRevisionConflict},
		{"old primary as sibling", []string{"old"}, []string{"old", "old"}, snapshot.ErrRevisionConflict},
		{"duplicate sibling", []string{"sibling", "sibling"}, []string{"old", "sibling", "sibling"}, snapshot.ErrRevisionConflict},
		{"missing merged source", []string{"sibling"}, []string{"old"}, snapshot.ErrRevisionConflict},
		{"duplicate merged source", []string{"sibling"}, []string{"old", "sibling", "old"}, snapshot.ErrRevisionConflict},
		{"new primary as merged source", []string{"sibling"}, []string{"old", "sibling", "new"}, snapshot.ErrRevisionConflict},
		{"empty merged source", []string{"sibling"}, []string{"old", "sibling", ""}, snapshot.ErrRevisionConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			batch := snapshot.MakePrimaryBatchWrite{
				NewPrimaryID: "new", NewPrimaryRevision: rev,
				OldPrimaryID: "old", OldPrimaryRevision: rev,
				MergedFromIDs: tc.mergedFromIDs,
			}
			for _, id := range tc.siblingIDs {
				batch.Siblings = append(batch.Siblings, snapshot.MakePrimarySiblingWrite{ID: id, Revision: rev})
			}
			if err := batch.Validate(); !errors.Is(err, tc.wantErr) {
				t.Fatalf("Validate() = %v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestRestoreAggregateLinksPolicy(t *testing.T) {
	makeAgg := func(id, snapID, origID string) domain.Aggregate {
		return domain.Aggregate{
			ID:          id,
			SnapshotIDs: []string{snapID},
			SnapshotLinks: map[string]domain.SnapshotLink{
				"char-1": {CharacterID: "char-1", SnapshotID: snapID, OriginalSnapshotID: origID},
			},
		}
	}

	t.Run("skips ineligible aggregates, continues on missing, stops on guard reject", func(t *testing.T) {
		aggs := []domain.Aggregate{
			makeAgg("agg-ineligible", "snap-b", "snap-other"),
			makeAgg("agg-missing", "snap-b", "snap-a"),
			makeAgg("agg-updated", "snap-b", "snap-a"),
			makeAgg("agg-rejected", "snap-b", "snap-a"),
			makeAgg("agg-after-reject", "snap-b", "snap-a"),
		}
		var seen []string
		updated, err := snapshot.RestoreAggregateLinks(aggs, "char-1", "snap-a", func(aggID string) (snapshot.RestoreLinkStepResult, error) {
			seen = append(seen, aggID)
			switch aggID {
			case "agg-missing":
				return snapshot.RestoreLinkAggregateMissing, nil
			case "agg-updated":
				return snapshot.RestoreLinkUpdated, nil
			case "agg-rejected":
				return snapshot.RestoreLinkGuardRejected, nil
			default:
				return snapshot.RestoreLinkUpdated, nil
			}
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if updated != 1 {
			t.Fatalf("updated = %d, want 1", updated)
		}
		wantSeen := []string{"agg-missing", "agg-updated", "agg-rejected"}
		if !slices.Equal(seen, wantSeen) {
			t.Fatalf("seen = %v, want %v", seen, wantSeen)
		}
	})

	t.Run("returns partial count and wrapped error on apply failure", func(t *testing.T) {
		aggs := []domain.Aggregate{
			makeAgg("agg-1", "snap-b", "snap-a"),
			makeAgg("agg-2", "snap-b", "snap-a"),
			makeAgg("agg-3", "snap-b", "snap-a"),
		}
		boom := errors.New("tx failed")
		updated, err := snapshot.RestoreAggregateLinks(aggs, "char-1", "snap-a", func(aggID string) (snapshot.RestoreLinkStepResult, error) {
			if aggID == "agg-2" {
				return snapshot.RestoreLinkUnchanged, boom
			}
			return snapshot.RestoreLinkUpdated, nil
		})
		if !errors.Is(err, boom) {
			t.Fatalf("expected wrapped boom error, got %v", err)
		}
		if updated != 1 {
			t.Fatalf("updated = %d, want 1", updated)
		}
	})

	t.Run("short-circuits empty characterID, restoredSnapshotID, or nil callback", func(t *testing.T) {
		aggs := []domain.Aggregate{makeAgg("agg-1", "snap-b", "snap-a")}
		called := false
		fn := func(string) (snapshot.RestoreLinkStepResult, error) {
			called = true
			return snapshot.RestoreLinkUpdated, nil
		}
		if n, err := snapshot.RestoreAggregateLinks(aggs, "", "snap-a", fn); err != nil || n != 0 || called {
			t.Fatalf("empty characterID: n=%d err=%v called=%v", n, err, called)
		}
		if n, err := snapshot.RestoreAggregateLinks(aggs, "char-1", "", fn); err != nil || n != 0 || called {
			t.Fatalf("empty restoredSnapshotID: n=%d err=%v called=%v", n, err, called)
		}
		if n, err := snapshot.RestoreAggregateLinks(aggs, "char-1", "snap-a", nil); err != nil || n != 0 {
			t.Fatalf("nil callback: n=%d err=%v", n, err)
		}
	})
}

func TestSaveSessionCheckInPreservesPerMatchItemStateAndGearTier(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		makeWithState := func(state, gearTier *int32) domain.Loadout {
			l := makeLoadout("kin-1", 111, "en-1", 222, 333, "pow-1", 401)
			kin := l[inventory.KineticKey]
			if state != nil {
				kin.Details.BaseInfo.State = new(*state)
			}
			if gearTier != nil {
				kin.Details.BaseInfo.GearTier = new(*gearTier)
			}
			l[inventory.KineticKey] = kin
			return l
		}

		t0 := time.Now()
		beforeLoadout := makeWithState(new(domain.ItemStateNone), new(int32(3)))
		afterLoadout := makeWithState(new(domain.ItemStateMasterwork|domain.ItemStateEnhanced), new(int32(5)))

		store := newMemSnapshotStore()
		live := &fakeLiveLoadoutReader{loadout: beforeLoadout, ts: &t0}
		svc := snapshot.NewService(store, &fakeUserReader{membershipType: 3}, live, newMockAggregateLinkUpdater(), nil)

		opts := snapshot.SessionCheckInOptions{
			MembershipType:    3,
			HeartbeatInterval: 30 * time.Minute,
		}
		first, err := svc.SaveSessionCheckIn(ctx, "user-1", "4611686018467484863", "char-1", opts)
		if err != nil {
			t.Fatalf("first SaveSessionCheckIn failed: %v", err)
		}
		if !first.HistoryRecorded || first.SnapshotID == "" || first.SnapshotMetaHash == "" {
			t.Fatalf("unexpected first check-in result: %+v", first)
		}

		time.Sleep(5 * time.Minute)
		t1 := time.Now()
		live.loadout = afterLoadout
		live.ts = &t1
		opts.LastSnapshotID = first.SnapshotID
		opts.LastSnapshotHash = first.SnapshotHash
		opts.LastSnapshotMetaHash = first.SnapshotMetaHash
		opts.LastSnapshotRecordedAt = first.RecordedAt

		second, err := svc.SaveSessionCheckIn(ctx, "user-1", "4611686018467484863", "char-1", opts)
		if err != nil {
			t.Fatalf("second SaveSessionCheckIn failed: %v", err)
		}
		if !second.HistoryRecorded {
			t.Fatalf("expected state/gearTier change to bypass heartbeat throttle, got %+v", second)
		}
		if second.SnapshotID != first.SnapshotID || second.SnapshotHash != first.SnapshotHash {
			t.Fatalf("expected single reused loadout snapshot: first=%+v second=%+v", first, second)
		}
		if second.SnapshotMetaHash == first.SnapshotMetaHash {
			t.Fatalf("expected distinct SnapshotMetaHash after state/gearTier change, got %q", second.SnapshotMetaHash)
		}
		if len(store.docs) != 1 {
			t.Fatalf("expected 1 snapshot document, got %d", len(store.docs))
		}
		if len(store.histories[first.SnapshotID]) != 2 {
			t.Fatalf("expected 2 history entries on reused snapshot, got %d", len(store.histories[first.SnapshotID]))
		}

		// A third capture with unchanged state/gearTier inside the heartbeat window is throttled.
		time.Sleep(5 * time.Minute)
		t2 := time.Now()
		live.ts = &t2
		opts.LastSnapshotID = second.SnapshotID
		opts.LastSnapshotHash = second.SnapshotHash
		opts.LastSnapshotMetaHash = second.SnapshotMetaHash
		opts.LastSnapshotRecordedAt = second.RecordedAt

		third, err := svc.SaveSessionCheckIn(ctx, "user-1", "4611686018467484863", "char-1", opts)
		if err != nil {
			t.Fatalf("third SaveSessionCheckIn failed: %v", err)
		}
		if third.HistoryRecorded {
			t.Fatalf("expected unchanged state/gearTier check-in to be throttled, got %+v", third)
		}

		// Earlier match sees pre-upgrade metadata; later match sees post-upgrade metadata.
		weapons := makeWeaponsMap(111, 222, 401)
		earlySnap, _, err := svc.FindBestFit(ctx, "user-1", "char-1", t0.Add(time.Minute), weapons)
		if err != nil || earlySnap == nil {
			t.Fatalf("early FindBestFit failed: snap=%v err=%v", earlySnap, err)
		}
		earlyPerf := earlySnap.EnrichPerformance(domain.Performance{Weapons: weapons})
		earlyBase := earlyPerf.Weapons["111"].Properties.BaseInfo
		if earlyBase.IsMasterwork() || earlyBase.IsEnhanced() || earlyBase.GearTier == nil || *earlyBase.GearTier != 3 {
			t.Fatalf("expected early match to preserve pre-upgrade metadata, got state=%v gearTier=%v", earlyBase.State, earlyBase.GearTier)
		}

		// A match played before the upgrade still sees pre-upgrade metadata even when the later capture is closer.
		preUpgradeCloserToPostSnap, _, err := svc.FindBestFit(ctx, "user-1", "char-1", t1.Add(-time.Minute), weapons)
		if err != nil || preUpgradeCloserToPostSnap == nil {
			t.Fatalf("pre-upgrade closer-to-post FindBestFit failed: snap=%v err=%v", preUpgradeCloserToPostSnap, err)
		}
		if preUpgradeCloserToPostSnap.ID != first.SnapshotID {
			t.Fatalf("expected snapshot attribution %q, got %q", first.SnapshotID, preUpgradeCloserToPostSnap.ID)
		}
		preUpgradeCloserToPostPerf := preUpgradeCloserToPostSnap.EnrichPerformance(domain.Performance{Weapons: weapons})
		preUpgradeBase := preUpgradeCloserToPostPerf.Weapons["111"].Properties.BaseInfo
		if preUpgradeBase.IsMasterwork() || preUpgradeBase.IsEnhanced() || preUpgradeBase.GearTier == nil || *preUpgradeBase.GearTier != 3 {
			t.Fatalf("expected match before upgrade (closer to later capture) to keep pre-upgrade metadata, got state=%v gearTier=%v", preUpgradeBase.State, preUpgradeBase.GearTier)
		}

		lateSnap, _, err := svc.FindBestFit(ctx, "user-1", "char-1", t1.Add(time.Minute), weapons)
		if err != nil || lateSnap == nil {
			t.Fatalf("late FindBestFit failed: snap=%v err=%v", lateSnap, err)
		}
		latePerf := lateSnap.EnrichPerformance(domain.Performance{Weapons: weapons})
		lateBase := latePerf.Weapons["111"].Properties.BaseInfo
		if !lateBase.IsMasterwork() || !lateBase.IsEnhanced() || lateBase.GearTier == nil || *lateBase.GearTier != 5 {
			t.Fatalf("expected late match to reflect upgraded metadata, got state=%v gearTier=%v", lateBase.State, lateBase.GearTier)
		}
	})
}

func TestFindBestFitDoesNotBorrowItemMetaAcrossDistinctInstances(t *testing.T) {
	ctx := t.Context()
	matchTime := time.Date(2026, 4, 10, 18, 10, 0, 0, time.UTC)

	makeSnap := func(id, kinInstanceID string, state, tier int32) domain.CharacterSnapshot {
		l := makeLoadout(kinInstanceID, 111, "en-1", 222, 333, "pow-1", 401)
		kin := l[inventory.KineticKey]
		kin.Details.BaseInfo.State = new(state)
		kin.Details.BaseInfo.GearTier = new(tier)
		l[inventory.KineticKey] = kin
		return domain.CharacterSnapshot{
			ID:          id,
			UserID:      "u1",
			CharacterID: "c1",
			Loadout:     l,
		}
	}

	copyA := makeSnap("snap-copy-a", "kin-instance-a", domain.ItemStateNone, 2)
	copyB := makeSnap("snap-copy-b", "kin-instance-b", domain.ItemStateMasterwork, 5)
	store := newMemSnapshotStore(copyA, copyB)
	store.histories["snap-copy-a"] = []domain.HistoryEntry{
		{
			ID:          "h-copy-a",
			ParentID:    "snap-copy-a",
			UserID:      "u1",
			CharacterID: "c1",
			Timestamp:   matchTime.Add(-5 * time.Minute),
			Meta:        copyA.Loadout.HistoryMeta(),
		},
	}
	store.histories["snap-copy-b"] = []domain.HistoryEntry{
		{
			ID:          "h-copy-b",
			ParentID:    "snap-copy-b",
			UserID:      "u1",
			CharacterID: "c1",
			Timestamp:   matchTime.Add(time.Minute),
			Meta:        copyB.Loadout.HistoryMeta(),
		},
	}

	svc := snapshot.NewService(store, nil, nil, nil, nil)
	weapons := makeWeaponsMap(111, 222, 401)

	gotSnap, link, err := svc.FindBestFit(ctx, "u1", "c1", matchTime, weapons)
	if err != nil || gotSnap == nil {
		t.Fatalf("FindBestFit failed: snap=%v err=%v", gotSnap, err)
	}
	if gotSnap.ID != "snap-copy-b" || link.SnapshotID != "snap-copy-b" || link.ConfidenceLevel != domain.ConfidenceHigh {
		t.Fatalf("expected bestFit snap-copy-b with High confidence, got snap=%q link=%+v", gotSnap.ID, link)
	}

	enriched := gotSnap.EnrichPerformance(domain.Performance{Weapons: weapons})
	base := enriched.Weapons["111"].Properties.BaseInfo
	if base.InstanceID != "kin-instance-b" {
		t.Fatalf("expected instance kin-instance-b, got %q", base.InstanceID)
	}
	if !base.IsMasterwork() || base.GearTier == nil || *base.GearTier != 5 {
		t.Fatalf("expected snap-copy-b metadata preserved without borrowing from snap-copy-a, got state=%v gearTier=%v", base.State, base.GearTier)
	}
}
