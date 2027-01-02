package firestore

import (
	"context"
	"errors"
	"oneTrick/core/domain"
	coresnapshot "oneTrick/core/snapshot"
	"os"
	"slices"
	"testing"

	"cloud.google.com/go/firestore"
)

type failingMergeRebindStore struct {
	*AggregateStore
	err error
}

func (s failingMergeRebindStore) RebindSnapshotLinks(context.Context, string, []string, string) (int, error) {
	return 0, s.err
}

func TestFirestoreEmulatorRetryPendingRebinds(t *testing.T) {
	if os.Getenv("FIRESTORE_EMULATOR_HOST") == "" {
		t.Skip("set FIRESTORE_EMULATOR_HOST to run Firestore emulator integration tests")
	}
	ctx := t.Context()
	db, err := firestore.NewClient(ctx, "demo-onetrick")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	col := db.Collection(snapshotsCollection)
	source, target := col.NewDoc(), col.NewDoc()
	agg := db.Collection(aggregatesCollection).NewDoc()
	characterID := source.ID
	for _, ref := range []*firestore.DocumentRef{source, target, agg} {
		t.Cleanup(func() { _, _ = ref.Delete(context.Background()) })
	}
	for i, ref := range []*firestore.DocumentRef{source, target} {
		if _, err := ref.Set(ctx, toSnapshotDoc(domain.CharacterSnapshot{
			ID: ref.ID, UserID: "user", CharacterID: characterID,
			Loadout: makeStoreTestLoadout("k", 111, "e", 222, 333, ref.ID, 401+int64(i)),
		})); err != nil {
			t.Fatal(err)
		}
	}
	getDoc := func(ref *firestore.DocumentRef) *firestore.DocumentSnapshot {
		t.Helper()
		doc, err := ref.Get(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return doc
	}
	before := getDoc(target)
	if _, present := before.Data()["pendingRebindSourceIds"]; present {
		t.Fatal("empty pending rebind marker was written")
	}
	if _, err := agg.Set(ctx, toAggregateDoc(domain.Aggregate{
		ID: agg.ID, ActivityID: agg.ID,
		SnapshotIDs:  []string{source.ID},
		CharacterIDs: []string{characterID},
		SnapshotLinks: map[string]domain.SnapshotLink{
			characterID: {CharacterID: characterID, SnapshotID: source.ID},
		},
	})); err != nil {
		t.Fatal(err)
	}

	snapStore := NewSnapshotStore(db)
	aggStore := NewAggregateStore(db)
	transient := errors.New("injected rebind failure")
	merge := coresnapshot.NewService(snapStore, nil, nil, failingMergeRebindStore{AggregateStore: aggStore, err: transient}, nil)
	if _, err := merge.Merge(ctx, "user", target.ID, []string{source.ID}); !errors.Is(err, transient) {
		t.Fatalf("Merge error = %v, want injected rebind failure", err)
	}
	archived, queued := getDoc(source), getDoc(target)
	if archived.Data()["mergedIntoId"] != target.ID || !archived.UpdateTime.Equal(queued.UpdateTime) {
		t.Fatal("source and target were not updated together by the merge transaction")
	}
	persisted, err := snapStore.Get(ctx, target.ID)
	if err != nil || !slices.Equal(persisted.PendingRebindSourceIDs, []string{source.ID}) {
		t.Fatalf("pending after merge failure = %v, %v", persisted.PendingRebindSourceIDs, err)
	}
	if err := snapStore.ClearPendingRebindsIfUnchanged(ctx, target.ID, before.UpdateTime); !errors.Is(err, coresnapshot.ErrRevisionConflict) {
		t.Fatalf("stale clear error = %v, want revision conflict", err)
	}
	t.Log("Merge archived the source and recorded pending work in one transaction. A stale clear was rejected.")

	retry := coresnapshot.NewService(NewSnapshotStore(db), nil, nil, aggStore, nil)
	if err := retry.RetryPendingRebinds(ctx, target.ID); err != nil {
		t.Fatal(err)
	}
	rebound, ok, err := aggStore.GetByActivityID(ctx, agg.ID)
	if link := rebound.SnapshotLinks[characterID]; err != nil || !ok || link.SnapshotID != target.ID || link.OriginalSnapshotID != source.ID {
		t.Fatalf("unexpected aggregate link after retry: %+v, found=%t, err=%v", link, ok, err)
	}
	cleared, updatedAgg := getDoc(target), getDoc(agg)
	if _, exists := cleared.Data()["pendingRebindSourceIds"]; exists {
		t.Fatal("successful retry left the pending marker on the target")
	}
	if err := retry.RetryPendingRebinds(ctx, target.ID); err != nil {
		t.Fatal(err)
	}
	if !getDoc(target).UpdateTime.Equal(cleared.UpdateTime) || !getDoc(agg).UpdateTime.Equal(updatedAgg.UpdateTime) {
		t.Fatal("repeated retry wrote to Firestore after the marker was cleared")
	}
	t.Log("Retry rebound the aggregate and cleared the marker. A repeated retry made no writes.")
}
