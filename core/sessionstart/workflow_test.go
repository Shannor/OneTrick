package sessionstart

import (
	"context"
	"oneTrick/core/domain"
	"oneTrick/core/fireteam"
	"testing"
	"time"
)

type stubStarter struct {
	session domain.Session
}

func (s stubStarter) StartSession(context.Context, string, fireteam.StartSessionTarget, bool) (domain.Session, error) {
	return s.session, nil
}

type deadlineLoadoutRecorder struct {
	remaining time.Duration
	hasLimit  bool
}

func (r *deadlineLoadoutRecorder) SaveSessionCheckIn(ctx context.Context, _, _, _ string, _ domain.SessionCheckInOptions) (domain.SessionCheckInResult, error) {
	deadline, ok := ctx.Deadline()
	r.hasLimit = ok
	if ok {
		r.remaining = time.Until(deadline)
	}
	return domain.SessionCheckInResult{}, nil
}

func TestWorkflowWithStartingLoadoutTimeout(t *testing.T) {
	owner := domain.User{
		ID:                  "owner",
		PrimaryMembershipID: "1234",
		Memberships:         []domain.Membership{{ID: "1234", Type: 3}},
		CharacterIDs:        []string{"char-1"},
	}
	recorder := &deadlineLoadoutRecorder{}
	const customTimeout = 2 * time.Second
	wf := NewWorkflow(
		stubStarter{session: domain.Session{ID: "ses-1", UserID: owner.ID, CharacterID: "char-1"}},
		recorder,
		nil,
		WithStartingLoadoutTimeout(customTimeout),
		WithStartingLoadoutTimeout(0),
	)

	if _, err := wf.Start(t.Context(), owner.ID, fireteam.StartSessionTarget{UserID: owner.ID, CharacterID: "char-1"}, false, owner); err != nil {
		t.Fatal(err)
	}
	if !recorder.hasLimit || recorder.remaining <= customTimeout-500*time.Millisecond || recorder.remaining > customTimeout {
		t.Fatalf("expected starting loadout deadline near %v, got hasLimit=%t remaining=%v", customTimeout, recorder.hasLimit, recorder.remaining)
	}
}
