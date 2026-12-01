package activity

import (
	"context"
	"oneTrick/api"
	"oneTrick/services/snapshot"
	"testing"
)

type stubSnapshotService struct {
	snapshot.Service
	snaps []api.CharacterSnapshot
	err   error
	calls int
}

func (s *stubSnapshotService) GetByIDs(_ context.Context, _ []string) ([]api.CharacterSnapshot, error) {
	s.calls++
	return s.snaps, s.err
}

func TestSnapshotReader_GetByIDs(t *testing.T) {
	stub := &stubSnapshotService{
		snaps: []api.CharacterSnapshot{
			{ID: "snap-1", Name: "Void Hunter", CharacterID: "char-1"},
		},
	}
	reader := NewSnapshotReader(stub)

	empty, err := reader.GetByIDs(context.Background(), nil)
	if err != nil || len(empty) != 0 || stub.calls != 0 {
		t.Fatalf("expected empty short-circuit without service call, got len=%d calls=%d err=%v", len(empty), stub.calls, err)
	}

	got, err := reader.GetByIDs(context.Background(), []string{"snap-1"})
	if err != nil || len(got) != 1 || got[0].ID != "snap-1" || got[0].Name != "Void Hunter" {
		t.Fatalf("unexpected snapshots: %+v, err=%v", got, err)
	}
}
