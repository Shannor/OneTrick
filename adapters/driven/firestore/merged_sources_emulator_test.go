package firestore

import (
	"context"
	"fmt"
	"os"
	"slices"
	"testing"

	"cloud.google.com/go/firestore"
)

func TestFirestoreEmulatorListMergedInto(t *testing.T) {
	if os.Getenv("FIRESTORE_EMULATOR_HOST") == "" {
		t.Skip("FIRESTORE_EMULATOR_HOST is required")
	}
	ctx := t.Context()
	db, err := firestore.NewClient(ctx, "gruntt-destiny-test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	col := db.Collection(snapshotsCollection)
	primaryID := col.NewDoc().ID
	targetIDs := []string{primaryID}
	for i := 1; i <= snapshotInBatchSize; i++ {
		targetIDs = append(targetIDs, fmt.Sprintf("%s-%d", primaryID, i))
	}
	// The first and last targets fall in different Firestore query batches.
	firstTarget, lastTarget := targetIDs[0], targetIDs[len(targetIDs)-1]
	targetIDs = append(targetIDs, firstTarget, "")
	unrelatedTarget := col.NewDoc().ID
	wantByID := make(map[string]string, 2)
	for _, target := range []string{firstTarget, lastTarget, unrelatedTarget, ""} {
		ref := col.NewDoc()
		if _, err := ref.Set(ctx, map[string]any{"mergedIntoId": target}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = ref.Delete(context.Background()) })
		if target == firstTarget || target == lastTarget {
			wantByID[ref.ID] = target
		}
	}

	got, err := NewSnapshotStore(db).ListMergedInto(ctx, targetIDs)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(wantByID) {
		t.Fatalf("got %d sources, want %d", len(got), len(wantByID))
	}
	seenIDs := make([]string, 0, len(got))
	for _, source := range got {
		if target, ok := wantByID[source.ID]; !ok || target != source.MergedIntoID || slices.Contains(seenIDs, source.ID) {
			t.Fatalf("unexpected source %s merged into %s", source.ID, source.MergedIntoID)
		}
		seenIDs = append(seenIDs, source.ID)
	}
}
