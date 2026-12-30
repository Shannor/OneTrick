package cache

import (
	"context"
	"errors"
	"fmt"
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
			Store: store,
			cache: cache,
			index: index,
		},
		Aggregates: &invalidatingAggregateLinkUpdater{
			AggregateLinkUpdater: aggregates,
			cache:                cache,
			index:                index,
		},
	}
}

type invalidatingSnapshotStore struct {
	snapshot.Store
	cache *TelemetryCache
	index *entityCharIndex
}

var _ snapshot.Store = (*invalidatingSnapshotStore)(nil)

func (s *invalidatingSnapshotStore) Create(ctx context.Context, snap domain.CharacterSnapshot) (domain.CharacterSnapshot, error) {
	created, err := s.Store.Create(ctx, snap)
	if err == nil {
		s.index.record(created.ID, created.CharacterID)
	}
	return created, err
}

func (s *invalidatingSnapshotStore) Get(ctx context.Context, snapshotID string) (domain.CharacterSnapshot, error) {
	snap, err := s.Store.Get(ctx, snapshotID)
	if err == nil {
		s.index.record(snap.ID, snap.CharacterID)
	}
	return snap, err
}

func (s *invalidatingSnapshotStore) GetWithMeta(ctx context.Context, snapshotID string) (domain.SnapshotWithMeta, error) {
	meta, err := s.Store.GetWithMeta(ctx, snapshotID)
	if err == nil {
		s.index.record(meta.Snapshot.ID, meta.Snapshot.CharacterID)
	}
	return meta, err
}

func (s *invalidatingSnapshotStore) ListByCharacter(ctx context.Context, userID, characterID string) ([]domain.CharacterSnapshot, error) {
	snaps, err := s.Store.ListByCharacter(ctx, userID, characterID)
	if err == nil {
		for _, snap := range snaps {
			s.index.record(snap.ID, snap.CharacterID)
		}
	}
	return snaps, err
}

func (s *invalidatingSnapshotStore) ListByCharacterWithMeta(ctx context.Context, userID, characterID string) ([]domain.SnapshotWithMeta, error) {
	metas, err := s.Store.ListByCharacterWithMeta(ctx, userID, characterID)
	if err == nil {
		for _, m := range metas {
			s.index.record(m.Snapshot.ID, m.Snapshot.CharacterID)
		}
	}
	return metas, err
}

func (s *invalidatingSnapshotStore) GetByIDs(ctx context.Context, snapshotIDs []string) ([]domain.CharacterSnapshot, error) {
	snaps, err := s.Store.GetByIDs(ctx, snapshotIDs)
	if err == nil {
		for _, snap := range snaps {
			s.index.record(snap.ID, snap.CharacterID)
		}
	}
	return snaps, err
}

func (s *invalidatingSnapshotStore) GetByIDsWithMeta(ctx context.Context, snapshotIDs []string) ([]domain.SnapshotWithMeta, error) {
	metas, err := s.Store.GetByIDsWithMeta(ctx, snapshotIDs)
	if err == nil {
		for _, m := range metas {
			s.index.record(m.Snapshot.ID, m.Snapshot.CharacterID)
		}
	}
	return metas, err
}

func (s *invalidatingSnapshotStore) UpdateMetadata(ctx context.Context, snapshotID, name, description string, updatedAt time.Time) error {
	err := s.Store.UpdateMetadata(ctx, snapshotID, name, description, updatedAt)
	if err == nil {
		invalidateEntityOrAll(s.cache, s.index, snapshotID)
	}
	return err
}

func (s *invalidatingSnapshotStore) UpdateFocusIfUnchanged(ctx context.Context, write snapshot.FocusWrite, guard *snapshot.CharacterSnapshotSetGuard) error {
	err := s.Store.UpdateFocusIfUnchanged(ctx, write, guard)
	if err == nil {
		if guard != nil && guard.CharacterID != "" {
			s.cache.InvalidateCharacter(guard.CharacterID)
		} else {
			invalidateEntityOrAll(s.cache, s.index, write.SnapshotID)
		}
	}
	return err
}

func (s *invalidatingSnapshotStore) ApplyMergeBatch(ctx context.Context, batch snapshot.MergeBatchWrite, guard *snapshot.CharacterSnapshotSetGuard) error {
	err := s.Store.ApplyMergeBatch(ctx, batch, guard)
	if err == nil {
		if guard != nil && guard.CharacterID != "" {
			s.cache.InvalidateCharacter(guard.CharacterID)
		} else {
			invalidateEntityOrAll(s.cache, s.index, batch.TargetID)
		}
	}
	return err
}

func (s *invalidatingSnapshotStore) ApplyRestoreBatch(ctx context.Context, batch snapshot.RestoreBatchWrite) error {
	err := s.Store.ApplyRestoreBatch(ctx, batch)
	if err == nil {
		for _, snapshotID := range batch.AffectedSnapshotIDs() {
			invalidateEntityOrAll(s.cache, s.index, snapshotID)
		}
	}
	return err
}

func (s *invalidatingSnapshotStore) ApplyMakePrimaryBatch(ctx context.Context, batch snapshot.MakePrimaryBatchWrite) error {
	type makePrimaryBatchStore interface {
		ApplyMakePrimaryBatch(ctx context.Context, batch snapshot.MakePrimaryBatchWrite) error
	}
	inner, ok := s.Store.(makePrimaryBatchStore)
	if !ok {
		return fmt.Errorf("apply make-primary snapshot batch: %w", errors.ErrUnsupported)
	}
	err := inner.ApplyMakePrimaryBatch(ctx, batch)
	if err == nil {
		for _, snapshotID := range batch.AffectedSnapshotIDs() {
			invalidateEntityOrAll(s.cache, s.index, snapshotID)
		}
	}
	return err
}

func (s *invalidatingSnapshotStore) DeleteSnapshotAndHistory(ctx context.Context, snapshotID string) error {
	defer func() {
		invalidateEntityOrAll(s.cache, s.index, snapshotID)
		s.index.remove(snapshotID)
	}()
	return s.Store.DeleteSnapshotAndHistory(ctx, snapshotID)
}

type invalidatingAggregateLinkUpdater struct {
	snapshot.AggregateLinkUpdater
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
	return a.AggregateLinkUpdater.RebindSnapshotLinks(ctx, characterID, sourceSnapshotIDs, targetSnapshotID)
}

func (a *invalidatingAggregateLinkUpdater) RestoreSnapshotLinks(ctx context.Context, characterID, restoredSnapshotID string) (int, error) {
	if characterID != "" && restoredSnapshotID != "" {
		defer a.cache.InvalidateCharacter(characterID)
	}
	return a.AggregateLinkUpdater.RestoreSnapshotLinks(ctx, characterID, restoredSnapshotID)
}

func (a *invalidatingAggregateLinkUpdater) RebindSnapshotLinksForMakePrimary(ctx context.Context, characterID, oldPrimaryID, newPrimaryID string) (int, error) {
	type makePrimaryLinkUpdater interface {
		RebindSnapshotLinksForMakePrimary(ctx context.Context, characterID, oldPrimaryID, newPrimaryID string) (int, error)
	}
	inner, ok := a.AggregateLinkUpdater.(makePrimaryLinkUpdater)
	if !ok {
		return 0, fmt.Errorf("rebind make-primary snapshot links: %w", errors.ErrUnsupported)
	}
	if characterID != "" && oldPrimaryID != "" && newPrimaryID != "" {
		defer a.cache.InvalidateCharacter(characterID)
	}
	return inner.RebindSnapshotLinksForMakePrimary(ctx, characterID, oldPrimaryID, newPrimaryID)
}

func (a *invalidatingAggregateLinkUpdater) RemoveSnapshotLinks(ctx context.Context, snapshotID string) error {
	// RemoveSnapshotLinks can clear links across multiple characters and delete shared aggregates.
	defer a.cache.InvalidateAll()
	return a.AggregateLinkUpdater.RemoveSnapshotLinks(ctx, snapshotID)
}

type invalidatingSessionAggregateStore struct {
	coresession.AggregateStore
	cache *TelemetryCache
}

var _ coresession.AggregateStore = (*invalidatingSessionAggregateStore)(nil)

func WrapSessionAggregateStoreTelemetryInvalidation(cache *TelemetryCache, store coresession.AggregateStore) coresession.AggregateStore {
	return &invalidatingSessionAggregateStore{
		AggregateStore: store,
		cache:          cache,
	}
}

func (a *invalidatingSessionAggregateStore) RemoveSessionLinks(ctx context.Context, sessionID string) ([]string, error) {
	// RemoveSessionLinks can detach or delete shared aggregates across multiple characters.
	defer a.cache.InvalidateAll()
	return a.AggregateStore.RemoveSessionLinks(ctx, sessionID)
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
	UserRosterStore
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
		UserRosterStore: inner,
		cache:           cache,
	}
}

func (u *invalidatingUserStore) UpdateCharacters(
	ctx context.Context,
	userID string,
	characters []domain.Character,
	characterIDs []string,
	updatedAt time.Time,
) error {
	err := u.UserRosterStore.UpdateCharacters(ctx, userID, characters, characterIDs, updatedAt)
	if err == nil {
		u.cache.InvalidateAll()
	}
	return err
}

func (u *invalidatingUserStore) UpdateCharactersIfUnchanged(
	ctx context.Context,
	userID string,
	expectedUpdatedAt time.Time,
	characters []domain.Character,
	characterIDs []string,
	observedAt time.Time,
) (bool, error) {
	updated, err := u.UserRosterStore.UpdateCharactersIfUnchanged(ctx, userID, expectedUpdatedAt, characters, characterIDs, observedAt)
	if updated {
		u.cache.InvalidateAll()
	}
	return updated, err
}

type invalidatingCompletionStore struct {
	coresession.CompletionStore
	cache *TelemetryCache
	index *entityCharIndex
}

var _ coresession.CompletionStore = (*invalidatingCompletionStore)(nil)

func WrapCompletionStoreTelemetryInvalidation(cache *TelemetryCache, store coresession.CompletionStore) coresession.CompletionStore {
	return &invalidatingCompletionStore{
		CompletionStore: store,
		cache:           cache,
		index:           newEntityCharIndex(defaultEntityCharIndexMaxEntries),
	}
}

func (s *invalidatingCompletionStore) GetWithMeta(ctx context.Context, sessionID string) (domain.SessionWithMeta, error) {
	meta, err := s.CompletionStore.GetWithMeta(ctx, sessionID)
	if err == nil {
		s.index.record(meta.Session.ID, meta.Session.CharacterID)
		s.index.record(sessionID, meta.Session.CharacterID)
	}
	return meta, err
}

func (s *invalidatingCompletionStore) Complete(ctx context.Context, sessionID string, completedAt time.Time) error {
	err := s.CompletionStore.Complete(ctx, sessionID, completedAt)
	if err == nil {
		invalidateEntityOrAll(s.cache, s.index, sessionID)
	}
	return err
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
