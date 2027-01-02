package snapshot_test

import (
	"errors"
	"oneTrick/core/domain"
	"oneTrick/core/snapshot"
	"slices"
	"testing"
)

func TestRetryPendingRebindsAfterMerge(t *testing.T) {
	ctx := t.Context()
	store, aggs := newRebindFixture()
	transient := errors.New("temporarily unable to rebind")
	aggs.beforeRebind = func() error { return transient }
	svc := snapshot.NewService(store, nil, nil, aggs, nil)

	if _, err := svc.Merge(ctx, "user", "target", []string{"source"}); !errors.Is(err, transient) {
		t.Fatalf("Merge error = %v, want transient rebind error", err)
	}
	if source := store.docs["source"]; source.MergedIntoID != "target" {
		t.Fatalf("source merged into %q, want target", source.MergedIntoID)
	}
	if err := svc.RetryPendingRebinds(ctx, "target"); !errors.Is(err, transient) {
		t.Fatalf("RetryPendingRebinds error = %v, want transient rebind error", err)
	}
	if pending := store.docs["target"].PendingRebindSourceIDs; !slices.Equal(pending, []string{"source"}) {
		t.Fatalf("pending after failed rebind = %v, want [source]", pending)
	}

	aggs.beforeRebind = nil
	if err := svc.RetryPendingRebinds(ctx, "target"); err != nil {
		t.Fatal(err)
	}
	if link := aggs.aggs["source"].SnapshotLinks["char"]; link.SnapshotID != "target" || link.OriginalSnapshotID != "source" {
		t.Fatalf("aggregate link after retry = %+v", link)
	}
	if pending := store.docs["target"].PendingRebindSourceIDs; len(pending) != 0 {
		t.Fatalf("pending after retry = %v, want empty", pending)
	}
	if err := svc.RetryPendingRebinds(ctx, "target"); err != nil || aggs.rebindCalls != 3 {
		t.Fatalf("repeated retry = %v, rebind calls = %d, want 3", err, aggs.rebindCalls)
	}
}

func TestLosingMergeDoesNotPersistPendingRebinds(t *testing.T) {
	ctx := t.Context()
	store, _ := newRebindFixture()
	svc := snapshot.NewService(store, nil, nil, nil, nil)
	store.beforeMergeWrite = func(attempt int) {
		if attempt == 1 {
			if _, err := svc.Merge(ctx, "user", "other", []string{"source"}); err != nil {
				t.Fatalf("winning Merge failed: %v", err)
			}
		}
	}

	if _, err := svc.Merge(ctx, "user", "target", []string{"source"}); !errors.Is(err, snapshot.ErrInvalidMerge) {
		t.Fatalf("losing Merge error = %v, want ErrInvalidMerge", err)
	}
	if pending := store.docs["target"].PendingRebindSourceIDs; len(pending) != 0 {
		t.Fatalf("losing target pending = %v, want empty", pending)
	}
	if pending := store.docs["other"].PendingRebindSourceIDs; !slices.Equal(pending, []string{"source"}) {
		t.Fatalf("winning target pending = %v, want [source]", pending)
	}
}

func TestRetryPendingRebindsPreservesNewerMerge(t *testing.T) {
	ctx := t.Context()
	store, aggs := newRebindFixture()
	mergeOnly := snapshot.NewService(store, nil, nil, nil, nil)
	if _, err := mergeOnly.Merge(ctx, "user", "target", []string{"source"}); err != nil {
		t.Fatal(err)
	}
	aggs.beforeRebind = func() error {
		aggs.beforeRebind = nil
		_, err := mergeOnly.Merge(ctx, "user", "target", []string{"other"})
		if pending := store.docs["target"].PendingRebindSourceIDs; !slices.Equal(pending, []string{"source", "other"}) {
			t.Fatalf("pending after newer merge = %v, want [source other]", pending)
		}
		return err
	}

	svc := snapshot.NewService(store, nil, nil, aggs, nil)
	if err := svc.RetryPendingRebinds(ctx, "target"); err != nil {
		t.Fatal(err)
	}
	for _, source := range []string{"source", "other"} {
		if link := aggs.aggs[source].SnapshotLinks["char"]; link.SnapshotID != "target" || link.OriginalSnapshotID != source {
			t.Fatalf("aggregate link for %s = %+v", source, link)
		}
	}
	if pending := store.docs["target"].PendingRebindSourceIDs; len(pending) != 0 {
		t.Fatalf("pending after both rebinds = %v, want empty", pending)
	}
}

func newRebindFixture() (*memSnapshotStore, *mockAggregateLinkUpdater) {
	var snaps []domain.CharacterSnapshot
	for i, id := range []string{"source", "other", "target"} {
		snaps = append(snaps, domain.CharacterSnapshot{
			ID: id, UserID: "user", CharacterID: "char",
			Loadout: makeLoadout("k", 111, "e", 222, 333, id, 401+int64(i)),
		})
	}
	store := newMemSnapshotStore(snaps...)
	aggs := newMockAggregateLinkUpdater()
	for _, source := range []string{"source", "other"} {
		aggs.aggs[source] = domain.Aggregate{
			ID:          source,
			SnapshotIDs: []string{source},
			SnapshotLinks: map[string]domain.SnapshotLink{
				"char": {CharacterID: "char", SnapshotID: source},
			},
		}
	}
	return store, aggs
}
