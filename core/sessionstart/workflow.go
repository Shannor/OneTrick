package sessionstart

import (
	"context"
	"oneTrick/core/domain"
	"oneTrick/core/fireteam"
	"strconv"
	"time"

	clog "github.com/Shannor/canonical-logger"
)

const startingLoadoutTimeout = 5 * time.Second

type Workflow interface {
	Start(ctx context.Context, actorID string, target fireteam.StartSessionTarget, trackComp bool, verifiedOwner domain.User) (domain.Session, error)
}

type sessionStarter interface {
	StartSession(ctx context.Context, actorID string, target fireteam.StartSessionTarget, trackComp bool) (domain.Session, error)
}

type loadoutRecorder interface {
	SaveSessionCheckIn(ctx context.Context, userID, membershipID, characterID string, opts domain.SessionCheckInOptions) (domain.SessionCheckInResult, error)
}

type startingSnapshotStore interface {
	SetInitialSnapshot(ctx context.Context, sessionID string, snapshot domain.SessionCheckInResult) error
}

type startWorkflow struct {
	sessions sessionStarter
	loadouts loadoutRecorder
	store    startingSnapshotStore
}

func NewWorkflow(sessions sessionStarter, loadouts loadoutRecorder, store startingSnapshotStore) Workflow {
	return &startWorkflow{sessions: sessions, loadouts: loadouts, store: store}
}

func (w *startWorkflow) Start(ctx context.Context, actorID string, target fireteam.StartSessionTarget, trackComp bool, owner domain.User) (domain.Session, error) {
	started, err := w.sessions.StartSession(ctx, actorID, target, trackComp)
	if err != nil {
		return domain.Session{}, err
	}
	if owner.ID == "" || owner.ID != started.UserID || !owner.OwnsCharacter(started.CharacterID) {
		return started, nil
	}

	captureCtx, cancel := context.WithTimeout(ctx, startingLoadoutTimeout)
	defer cancel()
	if err := w.captureStartingLoadout(captureCtx, owner, started); err != nil {
		clog.WithGroupField(ctx, "sessionWorkflow.start", "loadoutCaptureError", err.Error())
	}
	return started, nil
}

func (w *startWorkflow) captureStartingLoadout(ctx context.Context, owner domain.User, started domain.Session) error {
	membershipID, membershipType, err := owner.PrimaryMembership()
	if err != nil {
		return err
	}
	captured, err := w.loadouts.SaveSessionCheckIn(ctx, owner.ID, strconv.FormatInt(membershipID, 10), started.CharacterID,
		domain.SessionCheckInOptions{MembershipType: membershipType, RequireEquippedGear: true})
	if err != nil || !captured.HistoryRecorded {
		return err
	}
	return w.store.SetInitialSnapshot(ctx, started.ID, captured)
}
