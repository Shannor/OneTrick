package cache

import (
	"context"
	"errors"
	"oneTrick/core/domain"
	coresession "oneTrick/core/session"
	"oneTrick/core/snapshot"
	"oneTrick/core/telemetry"
	"sync"
	"testing"
	"time"
)

type stubSnapshotStore struct {
	snapshot.Store
	snaps    map[string]domain.CharacterSnapshot
	writeErr error
}

func (s *stubSnapshotStore) Create(_ context.Context, snap domain.CharacterSnapshot) (domain.CharacterSnapshot, error) {
	if s.writeErr != nil {
		return domain.CharacterSnapshot{}, s.writeErr
	}
	s.snaps[snap.ID] = snap
	return snap, nil
}

func (s *stubSnapshotStore) Get(_ context.Context, snapshotID string) (domain.CharacterSnapshot, error) {
	snap, ok := s.snaps[snapshotID]
	if !ok {
		return domain.CharacterSnapshot{}, snapshot.ErrNotFound
	}
	return snap, nil
}

func (s *stubSnapshotStore) GetWithMeta(ctx context.Context, snapshotID string) (domain.SnapshotWithMeta, error) {
	snap, err := s.Get(ctx, snapshotID)
	if err != nil {
		return domain.SnapshotWithMeta{}, err
	}
	return domain.SnapshotWithMeta{Snapshot: snap}, nil
}

func (s *stubSnapshotStore) UpdateMetadata(_ context.Context, _, _, _ string, _ time.Time) error {
	return s.writeErr
}

func (s *stubSnapshotStore) UpdateFocusIfUnchanged(_ context.Context, _ snapshot.FocusWrite, _ *snapshot.CharacterSnapshotSetGuard) error {
	return s.writeErr
}

func (s *stubSnapshotStore) ApplyMergeBatch(_ context.Context, _ snapshot.MergeBatchWrite, _ *snapshot.CharacterSnapshotSetGuard) error {
	return s.writeErr
}

func (s *stubSnapshotStore) ApplyRestoreBatch(_ context.Context, _ snapshot.RestoreBatchWrite) error {
	return s.writeErr
}

func (s *stubSnapshotStore) ApplyMakePrimaryBatch(_ context.Context, _ snapshot.MakePrimaryBatchWrite) error {
	return s.writeErr
}

func (s *stubSnapshotStore) DeleteSnapshotAndHistory(_ context.Context, _ string) error {
	return s.writeErr
}

type stubAggregateLinkUpdater struct {
	err error
}

func TestMakePrimaryInvalidatorsRequireWrappedCapability(t *testing.T) {
	store := &invalidatingSnapshotStore{Store: &stubSnapshotStore{}}
	if err := store.ApplyMakePrimaryBatch(t.Context(), snapshot.MakePrimaryBatchWrite{}); !errors.Is(err, errors.ErrUnsupported) {
		t.Fatalf("ApplyMakePrimaryBatch error = %v, want unsupported", err)
	}

	updater := &invalidatingAggregateLinkUpdater{AggregateLinkUpdater: &stubAggregateLinkUpdater{}}
	updated, err := updater.RebindSnapshotLinksForMakePrimary(t.Context(), "c1", "old", "new")
	if updated != 0 || !errors.Is(err, errors.ErrUnsupported) {
		t.Fatalf("RebindSnapshotLinksForMakePrimary = (%d, %v), want zero updates and unsupported", updated, err)
	}
}

func (s *stubAggregateLinkUpdater) RebindSnapshotLinks(_ context.Context, _ string, _ []string, _ string) (int, error) {
	return 1, s.err
}

func (s *stubAggregateLinkUpdater) RestoreSnapshotLinks(_ context.Context, _, _ string) (int, error) {
	return 1, s.err
}

func (s *stubAggregateLinkUpdater) RebindSnapshotLinksForMakePrimary(_ context.Context, _, _, _ string) (int, error) {
	return 1, s.err
}

func (s *stubAggregateLinkUpdater) RemoveSnapshotLinks(_ context.Context, _ string) error {
	return s.err
}

type stubCompletionStore struct {
	coresession.CompletionStore
	sessions map[string]domain.Session
	err      error
}

func (s *stubCompletionStore) GetWithMeta(_ context.Context, sessionID string) (domain.SessionWithMeta, error) {
	ses, ok := s.sessions[sessionID]
	if !ok {
		return domain.SessionWithMeta{}, domain.ErrSessionNotFound
	}
	return domain.SessionWithMeta{Session: ses}, nil
}

func (s *stubCompletionStore) Complete(_ context.Context, _ string, _ time.Time) error {
	return s.err
}

type stubActivityLinker struct {
	agg domain.Aggregate
	err error
}

func (s *stubActivityLinker) UpsertSessionActivity(
	_ context.Context,
	_ string,
	_ domain.ActivityInfo,
	_ domain.SnapshotLink,
	_ domain.Performance,
) (domain.Aggregate, error) {
	if s.err != nil {
		return domain.Aggregate{}, s.err
	}
	return s.agg, nil
}

func seedTelemetryCache(t *testing.T, cache *TelemetryCache, charIDs ...string) {
	t.Helper()
	for _, charID := range charIDs {
		if _, err := cache.GetCharacterTelemetry(t.Context(), telemetry.Query{UserID: "u-" + charID, CharacterID: charID}); err != nil {
			t.Fatalf("seed %s failed: %v", charID, err)
		}
	}
}

func TestSnapshotTelemetryInvalidationWrappers(t *testing.T) {
	stub := &stubTelemetryService{result: telemetry.Result{TotalCount: 1}}
	cache := NewTelemetryCache(stub, 60*time.Second)

	store := &stubSnapshotStore{
		snaps: map[string]domain.CharacterSnapshot{
			"snap-1": {ID: "snap-1", CharacterID: "c1"},
		},
	}
	aggs := &stubAggregateLinkUpdater{}
	bundle := WrapSnapshotTelemetryInvalidation(cache, store, aggs)

	// Record snap-1 -> c1 on read.
	if _, err := bundle.Store.Get(t.Context(), "snap-1"); err != nil {
		t.Fatalf("Get failed: %v", err)
	}

	seedTelemetryCache(t, cache, "c1", "c2")
	if err := bundle.Store.UpdateMetadata(t.Context(), "snap-1", "Renamed", "", time.Now()); err != nil {
		t.Fatalf("UpdateMetadata failed: %v", err)
	}
	if cache.Len() != 1 {
		t.Fatalf("expected only c2 cached after UpdateMetadata, len=%d", cache.Len())
	}

	// Partial failure on RemoveSnapshotLinks invalidates all cached entries (shared across characters).
	seedTelemetryCache(t, cache, "c1", "c2")
	aggs.err = errors.New("partial remove failure")
	if err := bundle.Aggregates.RemoveSnapshotLinks(t.Context(), "snap-1"); err == nil {
		t.Fatal("expected RemoveSnapshotLinks error")
	}
	if cache.Len() != 0 {
		t.Fatalf("expected all entries invalidated on partial RemoveSnapshotLinks failure, len=%d", cache.Len())
	}

	// Unknown snapshotID falls back to InvalidateAll rather than leaving stale data.
	seedTelemetryCache(t, cache, "c1", "c2")
	if err := bundle.Store.DeleteSnapshotAndHistory(t.Context(), "snap-unknown"); err != nil {
		t.Fatalf("DeleteSnapshotAndHistory failed: %v", err)
	}
	if cache.Len() != 0 {
		t.Fatalf("expected InvalidateAll on unknown snapshotID, len=%d", cache.Len())
	}

	// RestoreSnapshotLinks invalidates the restored character's cache entries.
	seedTelemetryCache(t, cache, "c1", "c2")
	aggs.err = nil
	if _, err := bundle.Aggregates.RestoreSnapshotLinks(t.Context(), "c1", "snap-a"); err != nil {
		t.Fatalf("RestoreSnapshotLinks failed: %v", err)
	}
	if cache.Len() != 1 {
		t.Fatalf("expected only c2 cached after RestoreSnapshotLinks(c1), len=%d", cache.Len())
	}

	// RestoreSnapshotLinks with empty characterID or restoredSnapshotID does not invalidate unrelated entries.
	seedTelemetryCache(t, cache, "c1", "c2")
	if _, err := bundle.Aggregates.RestoreSnapshotLinks(t.Context(), "", "snap-1"); err != nil {
		t.Fatalf("RestoreSnapshotLinks empty characterID failed: %v", err)
	}
	if _, err := bundle.Aggregates.RestoreSnapshotLinks(t.Context(), "c1", ""); err != nil {
		t.Fatalf("RestoreSnapshotLinks empty snapshotID failed: %v", err)
	}
	if cache.Len() != 2 {
		t.Fatalf("expected cache untouched on empty RestoreSnapshotLinks args, len=%d", cache.Len())
	}

	// ApplyRestoreBatch invalidates every affected snapshot ID via batch.AffectedSnapshotIDs().
	store.snaps["snap-2"] = domain.CharacterSnapshot{ID: "snap-2", CharacterID: "c2"}
	if _, err := bundle.Store.Get(t.Context(), "snap-2"); err != nil {
		t.Fatalf("Get snap-2 failed: %v", err)
	}
	seedTelemetryCache(t, cache, "c1", "c2", "c3")
	if err := bundle.Store.ApplyRestoreBatch(t.Context(), snapshot.RestoreBatchWrite{
		SourceID: "snap-1",
		Targets:  []snapshot.RestoreTargetWrite{{ID: "snap-2"}},
	}); err != nil {
		t.Fatalf("ApplyRestoreBatch failed: %v", err)
	}
	if cache.Len() != 1 {
		t.Fatalf("expected only unrelated c3 cached after ApplyRestoreBatch, len=%d", cache.Len())
	}
	before := stub.callCount()
	if _, err := cache.GetCharacterTelemetry(t.Context(), telemetry.Query{UserID: "u-c3", CharacterID: "c3"}); err != nil {
		t.Fatalf("unexpected c3 cache lookup error: %v", err)
	}
	if stub.callCount() != before {
		t.Fatalf("expected c3 to remain cached after ApplyRestoreBatch")
	}

	// Give each affected snapshot a distinct cache entry to verify every ID is used.
	store.snaps["snap-3"] = domain.CharacterSnapshot{ID: "snap-3", CharacterID: "c3"}
	if _, err := bundle.Store.Get(t.Context(), "snap-3"); err != nil {
		t.Fatalf("Get snap-3 failed: %v", err)
	}
	seedTelemetryCache(t, cache, "c1", "c2", "c3", "c4")
	if err := bundle.Store.ApplyMakePrimaryBatch(t.Context(), snapshot.MakePrimaryBatchWrite{
		NewPrimaryID: "snap-1",
		OldPrimaryID: "snap-2",
		Siblings:     []snapshot.MakePrimarySiblingWrite{{ID: "snap-3"}},
	}); err != nil {
		t.Fatalf("ApplyMakePrimaryBatch failed: %v", err)
	}
	if cache.Len() != 1 {
		t.Fatalf("expected only c4 cached after ApplyMakePrimaryBatch, len=%d", cache.Len())
	}
	before = stub.callCount()
	seedTelemetryCache(t, cache, "c4")
	if stub.callCount() != before {
		t.Fatal("expected c4 to remain cached after ApplyMakePrimaryBatch")
	}

	seedTelemetryCache(t, cache, "c1")
	for _, tc := range []struct {
		name                                    string
		characterID, oldPrimaryID, newPrimaryID string
	}{
		{name: "empty character ID", oldPrimaryID: "snap-2", newPrimaryID: "snap-1"},
		{name: "empty old primary ID", characterID: "c1", newPrimaryID: "snap-1"},
		{name: "empty new primary ID", characterID: "c1", oldPrimaryID: "snap-2"},
	} {
		t.Run("make-primary rebind with "+tc.name, func(t *testing.T) {
			if _, err := bundle.Aggregates.RebindSnapshotLinksForMakePrimary(t.Context(), tc.characterID, tc.oldPrimaryID, tc.newPrimaryID); err != nil {
				t.Fatalf("RebindSnapshotLinksForMakePrimary failed: %v", err)
			}
			if cache.Len() != 2 {
				t.Fatalf("expected both characters to remain cached, len=%d", cache.Len())
			}
		})
	}
	if _, err := bundle.Aggregates.RebindSnapshotLinksForMakePrimary(t.Context(), "c1", "snap-2", "snap-1"); err != nil {
		t.Fatalf("RebindSnapshotLinksForMakePrimary failed: %v", err)
	}
	if cache.Len() != 1 {
		t.Fatalf("expected only c4 cached after RebindSnapshotLinksForMakePrimary, len=%d", cache.Len())
	}
	before = stub.callCount()
	seedTelemetryCache(t, cache, "c4")
	if stub.callCount() != before {
		t.Fatal("expected c4 to remain cached after RebindSnapshotLinksForMakePrimary")
	}
}

func TestCompletionStoreTelemetryInvalidationWrapper(t *testing.T) {
	stub := &stubTelemetryService{result: telemetry.Result{TotalCount: 1}}
	cache := NewTelemetryCache(stub, 60*time.Second)

	store := &stubCompletionStore{
		sessions: map[string]domain.Session{
			"ses-1": {ID: "ses-1", CharacterID: "c1"},
		},
	}
	wrapped := WrapCompletionStoreTelemetryInvalidation(cache, store)

	if _, err := wrapped.GetWithMeta(t.Context(), "ses-1"); err != nil {
		t.Fatalf("GetWithMeta failed: %v", err)
	}
	seedTelemetryCache(t, cache, "c1", "c2")

	if err := wrapped.Complete(t.Context(), "ses-1", time.Now()); err != nil {
		t.Fatalf("Complete failed: %v", err)
	}
	if cache.Len() != 1 {
		t.Fatalf("expected only c2 cached after Complete, len=%d", cache.Len())
	}
}

type stubSessionAggregateStore struct {
	coresession.AggregateStore
	err error
}

func (s *stubSessionAggregateStore) RemoveSessionLinks(_ context.Context, _ string) ([]string, error) {
	return nil, s.err
}

type stubUserRosterStore struct {
	UserRosterStore
	updated   bool
	updateErr error
}

func (s *stubUserRosterStore) UpdateCharacters(
	_ context.Context,
	_ string,
	_ []domain.Character,
	_ []string,
	_ time.Time,
) error {
	return s.updateErr
}

func (s *stubUserRosterStore) UpdateCharactersIfUnchanged(
	_ context.Context,
	_ string,
	_ time.Time,
	_ []domain.Character,
	_ []string,
	_ time.Time,
) (bool, error) {
	return s.updated, s.updateErr
}

func TestSessionAggregateStoreAndUserStoreInvalidationWrappers(t *testing.T) {
	stub := &stubTelemetryService{result: telemetry.Result{TotalCount: 1}}
	cache := NewTelemetryCache(stub, 60*time.Second)

	aggStore := WrapSessionAggregateStoreTelemetryInvalidation(cache, &stubSessionAggregateStore{
		err: errors.New("partial detach failure"),
	})
	seedTelemetryCache(t, cache, "c1", "c2")
	if _, err := aggStore.RemoveSessionLinks(t.Context(), "ses-1"); err == nil {
		t.Fatal("expected RemoveSessionLinks error")
	}
	if cache.Len() != 0 {
		t.Fatalf("expected all entries invalidated on RemoveSessionLinks failure, len=%d", cache.Len())
	}

	userStub := &stubUserRosterStore{updated: false}
	userStore := WrapUserStoreTelemetryInvalidation(cache, userStub)
	seedTelemetryCache(t, cache, "c1", "c2")
	if _, err := userStore.UpdateCharactersIfUnchanged(t.Context(), "u1", time.Now(), nil, nil, time.Now()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cache.Len() != 2 {
		t.Fatalf("expected cache preserved when roster unchanged, len=%d", cache.Len())
	}

	// Changed roster via UpdateCharactersIfUnchanged invalidates all entries.
	userStub.updated = true
	if _, err := userStore.UpdateCharactersIfUnchanged(t.Context(), "u1", time.Now(), nil, nil, time.Now()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cache.Len() != 0 {
		t.Fatalf("expected all entries invalidated when UpdateCharactersIfUnchanged commits, len=%d", cache.Len())
	}

	// UpdateCharacters error bypasses invalidation; success invalidates all entries.
	seedTelemetryCache(t, cache, "c1", "c2")
	userStub.updateErr = errors.New("firestore unavailable")
	if err := userStore.UpdateCharacters(t.Context(), "u1", nil, nil, time.Now()); err == nil {
		t.Fatal("expected UpdateCharacters error")
	}
	if cache.Len() != 2 {
		t.Fatalf("expected cache preserved on UpdateCharacters error, len=%d", cache.Len())
	}
	userStub.updateErr = nil
	if err := userStore.UpdateCharacters(t.Context(), "u1", nil, nil, time.Now()); err != nil {
		t.Fatalf("unexpected UpdateCharacters error: %v", err)
	}
	if cache.Len() != 0 {
		t.Fatalf("expected all entries invalidated when UpdateCharacters commits, len=%d", cache.Len())
	}
}

func TestUserStoreUpdateCharactersInvalidatesInFlightMiss(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var calls int
	var mu sync.Mutex
	stub := &stubTelemetryService{
		fn: func(_ context.Context, _ telemetry.Query) (telemetry.Result, error) {
			mu.Lock()
			calls++
			attempt := calls
			mu.Unlock()
			if attempt == 1 {
				close(started)
				<-release
				return telemetry.Result{TotalCount: 1}, nil
			}
			return telemetry.Result{}, telemetry.ErrNotFound
		},
	}
	cache := NewTelemetryCache(stub, 60*time.Second)
	userStore := WrapUserStoreTelemetryInvalidation(cache, &stubUserRosterStore{})

	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = cache.GetCharacterTelemetry(t.Context(), telemetry.Query{UserID: "u1", CharacterID: "c1"})
	}()

	<-started
	if err := userStore.UpdateCharacters(t.Context(), "u1", nil, nil, time.Now()); err != nil {
		t.Fatalf("UpdateCharacters failed: %v", err)
	}
	close(release)
	<-done

	if cache.Len() != 0 {
		t.Fatalf("expected stale in-flight read not to repopulate cache after InvalidateAll, len=%d", cache.Len())
	}
	if _, err := cache.GetCharacterTelemetry(t.Context(), telemetry.Query{UserID: "u1", CharacterID: "c1"}); !errors.Is(err, telemetry.ErrNotFound) {
		t.Fatalf("expected subsequent request to reload and return ErrNotFound, got %v", err)
	}
}

func TestActivityLinkerTelemetryInvalidationWrapper(t *testing.T) {
	stub := &stubTelemetryService{result: telemetry.Result{TotalCount: 1}}
	cache := NewTelemetryCache(stub, 60*time.Second)

	linker := WrapActivityLinkerTelemetryInvalidation(cache, &stubActivityLinker{
		agg: domain.Aggregate{
			ID:           "agg-1",
			CharacterIDs: []string{"c-unlinked"},
			SnapshotLinks: map[string]domain.SnapshotLink{
				"c-peer": {SessionID: "ses-peer"},
			},
		},
	})

	seedTelemetryCache(t, cache, "c-self", "c-peer", "c-unlinked", "c-other")
	if _, err := linker.UpsertSessionActivity(t.Context(), "c-self", domain.ActivityInfo{}, domain.SnapshotLink{}, domain.Performance{}); err != nil {
		t.Fatalf("UpsertSessionActivity failed: %v", err)
	}
	if cache.Len() != 1 {
		t.Fatalf("expected only c-other cached after UpsertSessionActivity, len=%d", cache.Len())
	}
	before := stub.callCount()
	if _, err := cache.GetCharacterTelemetry(t.Context(), telemetry.Query{UserID: "u-c-other", CharacterID: "c-other"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if stub.callCount() != before {
		t.Fatalf("expected c-other to remain cached")
	}
}
