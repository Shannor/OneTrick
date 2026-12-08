// Package snapshotmetrics owns the Firestore sync marker shared by the
// aggregate import command and the snapshot metrics stores.
package snapshotmetrics

import (
	"context"
	"fmt"
	"time"

	"cloud.google.com/go/firestore"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const Collection = "characterSnapshotMetrics"

func SyncRef(db *firestore.Client) *firestore.DocumentRef {
	return db.Collection(Collection).Doc("_sync")
}

// SetSyncing suspends rollups during an import and rotates their epoch when
// the import finishes.
func SetSyncing(ctx context.Context, db *firestore.Client, syncing bool) error {
	_, err := SyncRef(db).Set(ctx, map[string]any{
		"syncing": syncing, "changedAt": firestore.ServerTimestamp,
	})
	return err
}

func SyncEpoch(doc *firestore.DocumentSnapshot, err error) (string, bool, error) {
	if status.Code(err) == codes.NotFound {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("read snapshot metrics sync state: %w", err)
	}
	var state struct {
		Syncing bool `firestore:"syncing"`
	}
	if err := doc.DataTo(&state); err != nil {
		return "", false, fmt.Errorf("decode snapshot metrics sync state: %w", err)
	}
	return doc.UpdateTime.UTC().Format(time.RFC3339Nano), state.Syncing, nil
}
