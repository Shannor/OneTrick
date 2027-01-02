package cache

import (
	"context"
	"oneTrick/core/domain"
	"oneTrick/core/fireteam"
	coresession "oneTrick/core/session"
	"oneTrick/core/snapshot"
	"oneTrick/core/ticker"
	"oneTrick/core/user"
	"oneTrick/set"
	"sync"
	"time"
)

const defaultEntityCharIndexMaxEntries = 1024

// entityCharIndex is a bounded lookup remembering entityID -> characterID
// observed on reads so write methods that only accept an ID can invalidate the
// owning character without extra Firestore reads or coupling core packages to caching.
type entityCharIndex struct {
	mu      sync.Mutex
	maxSize int
	entries map[string]string
}

func newEntityCharIndex(maxSize int) *entityCharIndex {
	if maxSize <= 0 {
		maxSize = defaultEntityCharIndexMaxEntries
	}
	return &entityCharIndex{
		maxSize: maxSize,
		entries: make(map[string]string),
	}
}

func (idx *entityCharIndex) record(entityID, characterID string) {
	if idx == nil || entityID == "" || characterID == "" {
		return
	}
	idx.mu.Lock()
	defer idx.mu.Unlock()
	if _, exists := idx.entries[entityID]; !exists && len(idx.entries) >= idx.maxSize {
		clear(idx.entries)
	}
	idx.entries[entityID] = characterID
}

func (idx *entityCharIndex) lookup(entityID string) (string, bool) {
	if idx == nil || entityID == "" {
		return "", false
	}
	idx.mu.Lock()
	defer idx.mu.Unlock()
	charID, ok := idx.entries[entityID]
	return charID, ok
}

func (idx *entityCharIndex) remove(entityID string) {
	if idx == nil || entityID == "" {
		return
	}
	idx.mu.Lock()
	defer idx.mu.Unlock()
	delete(idx.entries, entityID)
}

func invalidateEntityOrAll(cache *TelemetryCache, index *entityCharIndex, entityID string) {
	if cache == nil {
		return
	}
	if charID, ok := index.lookup(entityID); ok {
		cache.InvalidateCharacter(charID)
		return
	}
	cache.InvalidateAll()
}

// SnapshotInvalidationBundle wraps snapshot.Store and snapshot.AggregateLinkUpdater
// with a shared snapshotID -> characterID index so telemetry cache invalidation stays
// strictly inside the driven adapter layer.
type SnapshotInvalidationBundle struct {
	Store      snapshot.Store
	Aggregates snapshot.AggregateLinkUpdater
}

func WrapSnapshotTelemetryInvalidation(
	cache *TelemetryCache,
	store snapshot.Store,
	aggregates snapshot.AggregateLinkUpdater,
) SnapshotInvalidationBundle {
	index := newEntityCharIndex(defaultEntityCharIndexMaxEntries)
	return SnapshotInvalidationBundle{
		Store: &invalidatingSnapshotStore{
			inner: store,
			cache: cache,
			index: index,
		},
		Aggregates: &invalidatingAggregateLinkUpdater{
			inner: aggregates,
			cache: cache,
			index: index,
		},
	}
}

type invalidatingSnapshotStore struct {
	inner snapshot.Store
	cache *TelemetryCache
	index *entityCharIndex
}

var _ snapshot.Store = (*invalidatingSnapshotStore)(nil)

func (s *invalidatingSnapshotStore) Create(ctx context.Context, snap domain.CharacterSnapshot) (domain.CharacterSnapshot, error) {
	created, err := s.inner.Create(ctx, snap)
	if err == nil {
		s.index.record(created.ID, created.CharacterID)
	}
	return created, err
}

func (s *invalidatingSnapshotStore) GetByHashes(ctx context.Context, hashes []string) (*domain.CharacterSnapshot, error) {
	return s.inner.GetByHashes(ctx, hashes)
}

func (s *invalidatingSnapshotStore) GetByCharacterHashes(ctx context.Context, userID, characterID string, hashes []string) (*domain.CharacterSnapshot, error) {
	return s.inner.GetByCharacterHashes(ctx, userID, characterID, hashes)
}

func (s *invalidatingSnapshotStore) Get(ctx context.Context, snapshotID string) (domain.CharacterSnapshot, error) {
	snap, err := s.inner.Get(ctx, snapshotID)
	if err == nil {
		s.index.record(snap.ID, snap.CharacterID)
	}
	return snap, err
}

func (s *invalidatingSnapshotStore) GetWithMeta(ctx context.Context, snapshotID string) (domain.SnapshotWithMeta, error) {
	meta, err := s.inner.GetWithMeta(ctx, snapshotID)
	if err == nil {
		s.index.record(meta.Snapshot.ID, meta.Snapshot.CharacterID)
	}
	return meta, err
}

func (s *invalidatingSnapshotStore) ListByCharacter(ctx context.Context, userID, characterID string) ([]domain.CharacterSnapshot, error) {
	snaps, err := s.inner.ListByCharacter(ctx, userID, characterID)
	if err == nil {
		for _, snap := range snaps {
			s.index.record(snap.ID, snap.CharacterID)
		}
	}
	return snaps, err
}

func (s *invalidatingSnapshotStore) ListByCharacterWithMeta(ctx context.Context, userID, characterID string) ([]domain.SnapshotWithMeta, error) {
	metas, err := s.inner.ListByCharacterWithMeta(ctx, userID, characterID)
	if err == nil {
		for _, m := range metas {
			s.index.record(m.Snapshot.ID, m.Snapshot.CharacterID)
		}
	}
	return metas, err
}

func (s *invalidatingSnapshotStore) ListAll(ctx context.Context) ([]domain.CharacterSnapshot, error) {
	return s.inner.ListAll(ctx)
}

func (s *invalidatingSnapshotStore) ListRecent(ctx context.Context, limit int) ([]domain.CharacterSnapshot, error) {
	return s.inner.ListRecent(ctx, limit)
}

func (s *invalidatingSnapshotStore) GetByIDs(ctx context.Context, snapshotIDs []string) ([]domain.CharacterSnapshot, error) {
	snaps, err := s.inner.GetByIDs(ctx, snapshotIDs)
	if err == nil {
		for _, snap := range snaps {
			s.index.record(snap.ID, snap.CharacterID)
		}
	}
	return snaps, err
}

func (s *invalidatingSnapshotStore) GetByIDsWithMeta(ctx context.Context, snapshotIDs []string) ([]domain.SnapshotWithMeta, error) {
	metas, err := s.inner.GetByIDsWithMeta(ctx, snapshotIDs)
	if err == nil {
		for _, m := range metas {
			s.index.record(m.Snapshot.ID, m.Snapshot.CharacterID)
		}
	}
	return metas, err
}

func (s *invalidatingSnapshotStore) CreateHistory(ctx context.Context, history domain.HistoryEntry, updatedAt time.Time) (string, error) {
	return s.inner.CreateHistory(ctx, history, updatedAt)
}

func (s *invalidatingSnapshotStore) CreateHistoryForArchived(ctx context.Context, history domain.HistoryEntry, expectedTargetID string, updatedAt time.Time) (string, error) {
	return s.inner.CreateHistoryForArchived(ctx, history, expectedTargetID, updatedAt)
}

func (s *invalidatingSnapshotStore) CopyHistoryToTarget(ctx context.Context, sourceID, targetID string, since time.Time) (int, error) {
	return s.inner.CopyHistoryToTarget(ctx, sourceID, targetID, since)
}

func (s *invalidatingSnapshotStore) ListHistoriesInWindow(ctx context.Context, userID, characterID string, minTime, maxTime time.Time) ([]domain.HistoryEntry, error) {
	return s.inner.ListHistoriesInWindow(ctx, userID, characterID, minTime, maxTime)
}

func (s *invalidatingSnapshotStore) UpdateMetadata(ctx context.Context, snapshotID, name, description string, updatedAt time.Time) error {
	err := s.inner.UpdateMetadata(ctx, snapshotID, name, description, updatedAt)
	if err == nil {
		invalidateEntityOrAll(s.cache, s.index, snapshotID)
	}
	return err
}

func (s *invalidatingSnapshotStore) UpdateFocusIfUnchanged(ctx context.Context, write snapshot.FocusWrite, guard *snapshot.CharacterSnapshotSetGuard) error {
	err := s.inner.UpdateFocusIfUnchanged(ctx, write, guard)
	if err == nil {
		if guard != nil && guard.CharacterID != "" {
			s.cache.InvalidateCharacter(guard.CharacterID)
		} else {
			invalidateEntityOrAll(s.cache, s.index, write.SnapshotID)
		}
	}
	return err
}

func (s *invalidatingSnapshotStore) UpdateLoadout(ctx context.Context, snapshotID string, loadout domain.Loadout, updatedAt time.Time) error {
	return s.inner.UpdateLoadout(ctx, snapshotID, loadout, updatedAt)
}

func (s *invalidatingSnapshotStore) UpdateArmorSetBonuses(ctx context.Context, snapshotID string, bonuses []domain.ArmorSetBonus, updatedAt time.Time) error {
	return s.inner.UpdateArmorSetBonuses(ctx, snapshotID, bonuses, updatedAt)
}

func (s *invalidatingSnapshotStore) ApplyMergeBatch(ctx context.Context, batch snapshot.MergeBatchWrite, guard *snapshot.CharacterSnapshotSetGuard) error {
	err := s.inner.ApplyMergeBatch(ctx, batch, guard)
	if err == nil {
		if guard != nil && guard.CharacterID != "" {
			s.cache.InvalidateCharacter(guard.CharacterID)
		} else {
			invalidateEntityOrAll(s.cache, s.index, batch.TargetID)
		}
	}
	return err
}

func (s *invalidatingSnapshotStore) ClearPendingRebindsIfUnchanged(ctx context.Context, targetSnapshotID string, revision time.Time) error {
	return s.inner.ClearPendingRebindsIfUnchanged(ctx, targetSnapshotID, revision)
}

func (s *invalidatingSnapshotStore) ApplyRestoreBatch(ctx context.Context, batch snapshot.RestoreBatchWrite) error {
	err := s.inner.ApplyRestoreBatch(ctx, batch)
	if err == nil {
		for _, snapshotID := range batch.AffectedSnapshotIDs() {
			invalidateEntityOrAll(s.cache, s.index, snapshotID)
		}
	}
	return err
}

func (s *invalidatingSnapshotStore) ApplyMakePrimaryBatch(ctx context.Context, batch snapshot.MakePrimaryBatchWrite) error {
	err := s.inner.ApplyMakePrimaryBatch(ctx, batch)
	if err == nil {
		for _, snapshotID := range batch.AffectedSnapshotIDs() {
			invalidateEntityOrAll(s.cache, s.index, snapshotID)
		}
	}
	return err
}

func (s *invalidatingSnapshotStore) ClearMergeArchiveFields(ctx context.Context, snapshotID string, updatedAt time.Time) error {
	return s.inner.ClearMergeArchiveFields(ctx, snapshotID, updatedAt)
}

func (s *invalidatingSnapshotStore) RemoveMergedFromID(ctx context.Context, targetID, sourceID string) error {
	return s.inner.RemoveMergedFromID(ctx, targetID, sourceID)
}

func (s *invalidatingSnapshotStore) DeleteSnapshotAndHistory(ctx context.Context, snapshotID string) error {
	defer func() {
		invalidateEntityOrAll(s.cache, s.index, snapshotID)
		s.index.remove(snapshotID)
	}()
	return s.inner.DeleteSnapshotAndHistory(ctx, snapshotID)
}

type invalidatingAggregateLinkUpdater struct {
	inner snapshot.AggregateLinkUpdater
	cache *TelemetryCache
	index *entityCharIndex
}

var _ snapshot.AggregateLinkUpdater = (*invalidatingAggregateLinkUpdater)(nil)

func (a *invalidatingAggregateLinkUpdater) RebindSnapshotLinks(ctx context.Context, characterID string, sourceSnapshotIDs []string, targetSnapshotID string) (int, error) {
	defer func() {
		if characterID != "" {
			a.cache.InvalidateCharacter(characterID)
		} else {
			invalidateEntityOrAll(a.cache, a.index, targetSnapshotID)
		}
	}()
	return a.inner.RebindSnapshotLinks(ctx, characterID, sourceSnapshotIDs, targetSnapshotID)
}

func (a *invalidatingAggregateLinkUpdater) RestoreSnapshotLinks(ctx context.Context, characterID, restoredSnapshotID string) (int, error) {
	if characterID != "" && restoredSnapshotID != "" {
		defer a.cache.InvalidateCharacter(characterID)
	}
	return a.inner.RestoreSnapshotLinks(ctx, characterID, restoredSnapshotID)
}

func (a *invalidatingAggregateLinkUpdater) RebindSnapshotLinksForMakePrimary(ctx context.Context, characterID, oldPrimaryID, newPrimaryID string) (int, error) {
	if characterID != "" && oldPrimaryID != "" && newPrimaryID != "" {
		defer a.cache.InvalidateCharacter(characterID)
	}
	return a.inner.RebindSnapshotLinksForMakePrimary(ctx, characterID, oldPrimaryID, newPrimaryID)
}

func (a *invalidatingAggregateLinkUpdater) RemoveSnapshotLinks(ctx context.Context, snapshotID string) error {
	// RemoveSnapshotLinks can clear links across multiple characters and delete shared aggregates.
	defer a.cache.InvalidateAll()
	return a.inner.RemoveSnapshotLinks(ctx, snapshotID)
}

type invalidatingSessionAggregateStore struct {
	inner coresession.AggregateStore
	cache *TelemetryCache
}

var _ coresession.AggregateStore = (*invalidatingSessionAggregateStore)(nil)

func WrapSessionAggregateStoreTelemetryInvalidation(cache *TelemetryCache, store coresession.AggregateStore) coresession.AggregateStore {
	return &invalidatingSessionAggregateStore{
		inner: store,
		cache: cache,
	}
}

func (a *invalidatingSessionAggregateStore) ListByIDs(ctx context.Context, ids []string) ([]domain.Aggregate, error) {
	return a.inner.ListByIDs(ctx, ids)
}

func (a *invalidatingSessionAggregateStore) RemoveSessionLinks(ctx context.Context, sessionID string) ([]string, error) {
	// RemoveSessionLinks can detach or delete shared aggregates across multiple characters.
	defer a.cache.InvalidateAll()
	return a.inner.RemoveSessionLinks(ctx, sessionID)
}

type UserRosterStore interface {
	user.Store
	FindByPartyMembershipIDs(ctx context.Context, membershipIDs []string) ([]domain.User, error)
	UpdateCharactersIfUnchanged(
		ctx context.Context,
		userID string,
		expectedUpdatedAt time.Time,
		characters []domain.Character,
		characterIDs []string,
		observedAt time.Time,
	) (bool, error)
}

type invalidatingUserStore struct {
	inner UserRosterStore
	cache *TelemetryCache
}

var (
	_ user.Store         = (*invalidatingUserStore)(nil)
	_ fireteam.UserStore = (*invalidatingUserStore)(nil)
	_ ticker.UserReader  = (*invalidatingUserStore)(nil)
)

// WrapUserStoreTelemetryInvalidation intercepts roster mutations across user,
// fireteam, and ticker consumers so removed characters cannot serve stale 200s.
func WrapUserStoreTelemetryInvalidation(cache *TelemetryCache, inner UserRosterStore) UserRosterStore {
	return &invalidatingUserStore{
		inner: inner,
		cache: cache,
	}
}

func (u *invalidatingUserStore) GetUser(ctx context.Context, lookupID string) (domain.User, error) {
	return u.inner.GetUser(ctx, lookupID)
}

func (u *invalidatingUserStore) GetAll(ctx context.Context) ([]domain.User, error) {
	return u.inner.GetAll(ctx)
}

func (u *invalidatingUserStore) FindByPrefix(ctx context.Context, queryLower string, rawTrimmed string) ([]domain.User, error) {
	return u.inner.FindByPrefix(ctx, queryLower, rawTrimmed)
}

func (u *invalidatingUserStore) FindByMembershipIDs(ctx context.Context, bungieNetIDs []string, primaryMembershipIDs []string) ([]domain.User, error) {
	return u.inner.FindByMembershipIDs(ctx, bungieNetIDs, primaryMembershipIDs)
}

func (u *invalidatingUserStore) FindByCharacterIDs(ctx context.Context, characterIDs []string) ([]domain.User, error) {
	return u.inner.FindByCharacterIDs(ctx, characterIDs)
}

func (u *invalidatingUserStore) FindByPartyMembershipIDs(ctx context.Context, membershipIDs []string) ([]domain.User, error) {
	return u.inner.FindByPartyMembershipIDs(ctx, membershipIDs)
}

func (u *invalidatingUserStore) Create(ctx context.Context, user domain.User) (domain.User, error) {
	return u.inner.Create(ctx, user)
}

func (u *invalidatingUserStore) UpdateCharacters(
	ctx context.Context,
	userID string,
	characters []domain.Character,
	characterIDs []string,
	updatedAt time.Time,
) error {
	err := u.inner.UpdateCharacters(ctx, userID, characters, characterIDs, updatedAt)
	if err == nil {
		u.cache.InvalidateAll()
	}
	return err
}

func (u *invalidatingUserStore) UpdateSearchFields(ctx context.Context, userID string, displayNameLower string, uniqueNameLower string) error {
	return u.inner.UpdateSearchFields(ctx, userID, displayNameLower, uniqueNameLower)
}

func (u *invalidatingUserStore) UpdateCharactersIfUnchanged(
	ctx context.Context,
	userID string,
	expectedUpdatedAt time.Time,
	characters []domain.Character,
	characterIDs []string,
	observedAt time.Time,
) (bool, error) {
	updated, err := u.inner.UpdateCharactersIfUnchanged(ctx, userID, expectedUpdatedAt, characters, characterIDs, observedAt)
	if updated {
		u.cache.InvalidateAll()
	}
	return updated, err
}

type invalidatingCompletionStore struct {
	inner coresession.CompletionStore
	cache *TelemetryCache
	index *entityCharIndex
}

var _ coresession.CompletionStore = (*invalidatingCompletionStore)(nil)

func WrapCompletionStoreTelemetryInvalidation(cache *TelemetryCache, store coresession.CompletionStore) coresession.CompletionStore {
	return &invalidatingCompletionStore{
		inner: store,
		cache: cache,
		index: newEntityCharIndex(defaultEntityCharIndexMaxEntries),
	}
}

func (s *invalidatingCompletionStore) GetWithMeta(ctx context.Context, sessionID string) (domain.SessionWithMeta, error) {
	meta, err := s.inner.GetWithMeta(ctx, sessionID)
	if err == nil {
		s.index.record(meta.Session.ID, meta.Session.CharacterID)
		s.index.record(sessionID, meta.Session.CharacterID)
	}
	return meta, err
}

func (s *invalidatingCompletionStore) Complete(ctx context.Context, sessionID string, completedAt time.Time) error {
	err := s.inner.Complete(ctx, sessionID, completedAt)
	if err == nil {
		invalidateEntityOrAll(s.cache, s.index, sessionID)
	}
	return err
}

func (s *invalidatingCompletionStore) UpdateCompTrackingEnd(ctx context.Context, sessionID string, end domain.CompRankSnapshot, pointDelta *int) error {
	return s.inner.UpdateCompTrackingEnd(ctx, sessionID, end, pointDelta)
}

func (s *invalidatingCompletionStore) SetLastSnapshot(ctx context.Context, sessionID string, capture domain.SessionCheckInResult) error {
	return s.inner.SetLastSnapshot(ctx, sessionID, capture)
}

type invalidatingActivityLinker struct {
	inner ticker.ActivityLinker
	cache *TelemetryCache
}

var _ ticker.ActivityLinker = (*invalidatingActivityLinker)(nil)

func WrapActivityLinkerTelemetryInvalidation(cache *TelemetryCache, inner ticker.ActivityLinker) ticker.ActivityLinker {
	return &invalidatingActivityLinker{
		inner: inner,
		cache: cache,
	}
}

func (l *invalidatingActivityLinker) UpsertSessionActivity(
	ctx context.Context,
	characterID string,
	history domain.ActivityInfo,
	link domain.SnapshotLink,
	perf domain.Performance,
) (domain.Aggregate, error) {
	domainAgg, err := l.inner.UpsertSessionActivity(ctx, characterID, history, link, perf)
	if err != nil {
		return domain.Aggregate{}, err
	}
	affectedChars := set.NewOrdered[string]()
	if characterID != "" {
		affectedChars.Add(characterID)
	}
	for charID := range domainAgg.SnapshotLinks {
		if charID != "" {
			affectedChars.Add(charID)
		}
	}
	for _, charID := range domainAgg.CharacterIDs {
		if charID != "" {
			affectedChars.Add(charID)
		}
	}
	for _, charID := range affectedChars.ToSlice() {
		l.cache.InvalidateCharacter(charID)
	}
	return domainAgg, nil
}
