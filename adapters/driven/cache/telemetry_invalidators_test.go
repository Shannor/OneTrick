package cache

import (
	"context"
	"errors"
	"oneTrick/core/domain"
	coresession "oneTrick/core/session"
	"oneTrick/core/snapshot"
	"oneTrick/core/telemetry"
	"oneTrick/core/ticker"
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

func (s *stubSnapshotStore) DeleteSnapshotAndHistory(_ context.Context, _ string) error {
	return s.writeErr
}

type stubAggregateLinkUpdater struct {
	err error
}

func (s *stubAggregateLinkUpdater) RebindSnapshotLinks(_ context.Context, _, _, _ string) (int, error) {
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

type stubTickUserReader struct {
	ticker.UserReader
	updated bool
	err     error
}

func (s *stubTickUserReader) UpdateCharactersIfUnchanged(
	_ context.Context,
	_ string,
	_ time.Time,
	_ []domain.Character,
	_ []string,
	_ time.Time,
) (bool, error) {
	return s.updated, s.err
}

func TestSessionAggregateStoreAndTickUserReaderInvalidationWrappers(t *testing.T) {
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

	// Unchanged roster should preserve cached entries.
	userStub := &stubTickUserReader{updated: false}
	userReader := WrapTickUserReaderTelemetryInvalidation(cache, userStub)
	seedTelemetryCache(t, cache, "c1", "c2")
	if _, err := userReader.UpdateCharactersIfUnchanged(t.Context(), "u1", time.Now(), nil, nil, time.Now()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cache.Len() != 2 {
		t.Fatalf("expected cache preserved when roster unchanged, len=%d", cache.Len())
	}

	// Changed roster invalidates all entries across aliases.
	userStub.updated = true
	if _, err := userReader.UpdateCharactersIfUnchanged(t.Context(), "u1", time.Now(), nil, nil, time.Now()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cache.Len() != 0 {
		t.Fatalf("expected all entries invalidated when roster changes, len=%d", cache.Len())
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
