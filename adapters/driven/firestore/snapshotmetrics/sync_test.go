package snapshotmetrics

import (
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestSyncEpochReadErrors(t *testing.T) {
	if epoch, syncing, err := SyncEpoch(nil, status.Error(codes.NotFound, "missing marker")); err != nil || epoch != "" || syncing {
		t.Fatalf("absent marker = %q, %t, %v, want ordinary epoch", epoch, syncing, err)
	}
	if epoch, syncing, err := SyncEpoch(nil, status.Error(codes.Unavailable, "unreachable")); status.Code(err) != codes.Unavailable || epoch != "" || syncing {
		t.Fatalf("unavailable store = %q, %t, %v, want Unavailable error", epoch, syncing, err)
	}
}
