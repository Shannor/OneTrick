package telemetry

import (
	"context"
	"errors"
	"oneTrick/api"
	coretelemetry "oneTrick/core/telemetry"
	"oneTrick/services/snapshot"
	"testing"
)

type stubSnapshotService struct {
	snapshot.Service
	snap  *api.CharacterSnapshot
	snaps []api.CharacterSnapshot
	err   error
}

func (s *stubSnapshotService) Get(_ context.Context, _ string) (*api.CharacterSnapshot, error) {
	return s.snap, s.err
}

func (s *stubSnapshotService) GetByIDs(_ context.Context, _ []string) ([]api.CharacterSnapshot, error) {
	return s.snaps, s.err
}

func TestSnapshotReaderAdapter(t *testing.T) {
	t.Run("translates snapshot.NotFound to coretelemetry.ErrNotFound", func(t *testing.T) {
		missing := NewSnapshotReader(&stubSnapshotService{err: snapshot.NotFound})
		if _, err := missing.GetSnapshot(context.Background(), "s1"); !errors.Is(err, coretelemetry.ErrNotFound) {
			t.Fatalf("expected ErrNotFound, got %v", err)
		}
	})

	t.Run("maps UserID, CharacterID, Name, and MergedIntoID", func(t *testing.T) {
		mergedTarget := "s2"
		okAdapter := NewSnapshotReader(&stubSnapshotService{
			snap: &api.CharacterSnapshot{
				ID:           "s1",
				UserID:       "u1",
				CharacterID:  "c1",
				Name:         "Void Hunter",
				MergedIntoID: &mergedTarget,
			},
		})
		snap, err := okAdapter.GetSnapshot(context.Background(), "s1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if snap.ID != "s1" || snap.UserID != "u1" || snap.CharacterID != "c1" || snap.Name != "Void Hunter" || snap.MergedIntoID != "s2" {
			t.Fatalf("unexpected snapshot: %+v", snap)
		}
	})
}
