package httpadapter

import (
	"context"
	"oneTrick/core/domain"
)

// ItemManifestLookup is a temporary driving-layer consumer port
// until BackfillSnapshotInfo moves into core/snapshot (OT-29).
type ItemManifestLookup interface {
	GetItem(ctx context.Context, id int64) (domain.ItemManifest, bool, error)
}
