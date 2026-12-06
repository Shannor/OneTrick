package session

import (
	"context"
	"errors"
	"oneTrick/core/domain"
	"testing"
	"time"

	clog "github.com/Shannor/canonical-logger"
)

func TestCompFinalizationWorkflow(t *testing.T) {
	t0 := time.Date(2026, 6, 1, 18, 0, 0, 0, time.UTC)

	t.Run("FinalizeSession persists end rank and pointDelta and is idempotent on retry", func(t *testing.T) {
		store := newFakeSessionStore()
		completedAt := t0
		store.docs["ses-1"] = domain.Session{
			ID:          "ses-1",
			UserID:      "user-1",
			CharacterID: "char-1",
			Status:      domain.SessionStatusComplete,
			CompletedAt: &completedAt,
			CompTracking: &domain.CompTracking{
				Enabled: true,
				Start:   &domain.CompRankSnapshot{Points: 5000},
			},
		}
		users := &fakeUserReader{
			users: map[string]domain.User{
				"user-1": {
					ID:                  "user-1",
					PrimaryMembershipID: "12345",
					Memberships:         []domain.Membership{{ID: "12345", Type: 3}},
				},
			},
		}
		compRanks := &fakeCompRankReader{
			fn: func(_ context.Context, _, _ int64, _ string) (domain.CompRankSnapshot, bool, error) {
				return domain.CompRankSnapshot{Points: 5120, DivisionName: "Platinum II"}, true, nil
			},
		}

		wf := NewCompFinalizationWorkflow(store, users, compRanks)
		if err := wf.FinalizeSession(clog.NewContext(context.Background()), "ses-1"); err != nil {
			t.Fatalf("FinalizeSession failed: %v", err)
		}
		if compRanks.calls.Load() != 1 {
			t.Fatalf("expected 1 comp rank call, got %d", compRanks.calls.Load())
		}
		got := store.docs["ses-1"]
		if got.CompTracking.End == nil || got.CompTracking.End.Points != 5120 || got.CompTracking.PointDelta == nil || *got.CompTracking.PointDelta != 120 {
			t.Fatalf("unexpected persisted comp tracking: %+v", got.CompTracking)
		}

		// Idempotent second call skips Bungie fetch and store write.
		writesBefore := store.writes.Load()
		if err := wf.FinalizeSession(clog.NewContext(context.Background()), "ses-1"); err != nil {
			t.Fatalf("second FinalizeSession failed: %v", err)
		}
		if compRanks.calls.Load() != 1 || store.writes.Load() != writesBefore {
			t.Fatalf("expected idempotent retry to skip external calls and writes")
		}
	})

	t.Run("FinalizeSession rejects missing and pending sessions and skips non-comp sessions", func(t *testing.T) {
		store := newFakeSessionStore()
		completedAt := t0
		store.docs["ses-pending"] = domain.Session{
			ID:          "ses-pending",
			UserID:      "user-1",
			CharacterID: "char-1",
			Status:      domain.SessionStatusPending,
			CompTracking: &domain.CompTracking{
				Enabled: true,
			},
		}
		store.docs["ses-no-comp"] = domain.Session{
			ID:          "ses-no-comp",
			UserID:      "user-1",
			CharacterID: "char-1",
			Status:      domain.SessionStatusComplete,
			CompletedAt: &completedAt,
		}
		compRanks := &fakeCompRankReader{}
		wf := NewCompFinalizationWorkflow(store, &fakeUserReader{}, compRanks)

		if err := wf.FinalizeSession(clog.NewContext(context.Background()), "missing"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("expected ErrNotFound, got %v", err)
		}
		if err := wf.FinalizeSession(clog.NewContext(context.Background()), "ses-pending"); !errors.Is(err, ErrSessionNotCompleted) {
			t.Fatalf("expected ErrSessionNotCompleted, got %v", err)
		}
		if err := wf.FinalizeSession(clog.NewContext(context.Background()), "ses-no-comp"); err != nil {
			t.Fatalf("expected nil for non-comp session, got %v", err)
		}
		if compRanks.calls.Load() != 0 {
			t.Fatalf("expected 0 comp calls for non-comp session, got %d", compRanks.calls.Load())
		}
	})

	t.Run("FinalizeSessions validates input, deduplicates IDs, and returns first failure while processing remaining items", func(t *testing.T) {
		store := newFakeSessionStore()
		completedAt := t0
		store.docs["ses-ok"] = domain.Session{
			ID:          "ses-ok",
			UserID:      "user-1",
			CharacterID: "char-1",
			Status:      domain.SessionStatusComplete,
			CompletedAt: &completedAt,
			CompTracking: &domain.CompTracking{
				Enabled: true,
				Start:   &domain.CompRankSnapshot{Points: 4000},
			},
		}
		users := &fakeUserReader{
			users: map[string]domain.User{
				"user-1": {
					ID:                  "user-1",
					PrimaryMembershipID: "12345",
					Memberships:         []domain.Membership{{ID: "12345", Type: 3}},
				},
			},
		}
		compRanks := &fakeCompRankReader{
			fn: func(_ context.Context, _, _ int64, _ string) (domain.CompRankSnapshot, bool, error) {
				return domain.CompRankSnapshot{Points: 4080}, true, nil
			},
		}
		wf := NewCompFinalizationWorkflow(store, users, compRanks)

		if err := wf.FinalizeSessions(clog.NewContext(context.Background()), []string{" ", ""}); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("expected ErrInvalidRequest for empty IDs, got %v", err)
		}

		// Duplicate ses-ok + missing ses-missing: should still finalize ses-ok and return ErrNotFound.
		err := wf.FinalizeSessions(clog.NewContext(context.Background()), []string{"ses-missing", "ses-ok", "ses-ok"})
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("expected ErrNotFound from missing session, got %v", err)
		}
		if compRanks.calls.Load() != 1 {
			t.Fatalf("expected ses-ok finalized once despite duplicate and missing sibling, got %d", compRanks.calls.Load())
		}
		if store.docs["ses-ok"].CompTracking.End == nil || store.docs["ses-ok"].CompTracking.End.Points != 4080 {
			t.Fatalf("expected ses-ok end rank persisted, got %+v", store.docs["ses-ok"].CompTracking)
		}
	})
}
