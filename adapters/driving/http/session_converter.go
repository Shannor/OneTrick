package httpadapter

import (
	"context"
	"errors"
	"slices"

	"oneTrick/api"
	"oneTrick/core/domain"
	coresession "oneTrick/core/session"
	"oneTrick/ptr"
)

func ToAPISession(ses domain.Session) api.Session {
	aggs := ses.AggregateIDs
	if aggs == nil {
		aggs = make([]string, 0)
	}
	out := api.Session{
		ID:                 ses.ID,
		UserID:             ses.UserID,
		CharacterID:        ses.CharacterID,
		Name:               ptr.NonEmpty(ses.Name),
		Description:        ptr.NonEmpty(ses.Description),
		StartedAt:          ses.StartedAt,
		CompletedAt:        ses.CompletedAt,
		StartedBy:          toAPIAuditField(ses.StartedBy),
		CompletedBy:        toAPIAuditField(ses.CompletedBy),
		AggregateIDs:       aggs,
		LastSeenActivityID: ptr.NonEmpty(ses.LastSeenActivityID),
		LastSeenTimestamp:  ses.LastSeenTimestamp,
		CompTracking:       toAPICompTracking(ses.CompTracking),
		Summary:            toAPISessionSummary(ses.Summary),
	}
	if ses.Status != "" {
		status := api.SessionStatus(ses.Status)
		out.Status = &status
	}
	return out
}

func ToAPISessions(sessions []domain.Session) []api.Session {
	out := make([]api.Session, 0, len(sessions))
	for _, ses := range sessions {
		out = append(out, ToAPISession(ses))
	}
	return out
}

func ToUpdateSessionInput(body api.UpdateSessionJSONRequestBody) coresession.UpdateInput {
	input := coresession.UpdateInput{
		Name: body.Name,
	}
	if body.Description != nil {
		input.Description = *body.Description
		input.HasDescription = true
	}
	return input
}

func toAPIAuditField(a *domain.AuditField) *api.AuditField {
	if a == nil {
		return nil
	}
	return &api.AuditField{
		ID:       a.ID,
		Username: a.Username,
	}
}

func toAPICompTracking(ct *domain.CompTracking) *api.CompTracking {
	if ct == nil {
		return nil
	}
	return &api.CompTracking{
		Enabled:    ct.Enabled,
		Start:      toAPICompRankSnapshot(ct.Start),
		End:        toAPICompRankSnapshot(ct.End),
		PointDelta: ct.PointDelta,
	}
}

func toAPICompRankSnapshot(snap *domain.CompRankSnapshot) *api.CompRankSnapshot {
	if snap == nil {
		return nil
	}
	return &api.CompRankSnapshot{
		Points:       snap.Points,
		StepIndex:    snap.StepIndex,
		DivisionName: ptr.NonEmpty(snap.DivisionName),
		Icon:         ptr.NonEmpty(snap.Icon),
		RecordedAt:   snap.RecordedAt,
	}
}

func toAPISessionSummary(sum *domain.SessionSummary) *api.SessionSummary {
	if sum == nil {
		return nil
	}
	modes := sum.ModesPlayed
	if modes == nil {
		modes = make([]string, 0)
	}
	weapons := make([]api.SessionWeaponSummary, 0, len(sum.TopWeapons))
	for _, w := range sum.TopWeapons {
		weapons = append(weapons, api.SessionWeaponSummary{
			Name:  ptr.NonEmpty(w.Name),
			Icon:  ptr.NonEmpty(w.Icon),
			Kills: new(w.Kills),
		})
	}
	companions := make([]api.SessionCompanion, 0, len(sum.Companions))
	for _, c := range sum.Companions {
		sessions := make([]api.CompanionInstance, 0, len(c.Sessions))
		for _, cs := range c.Sessions {
			sessions = append(sessions, api.CompanionInstance{
				SessionID:     cs.SessionID,
				CharacterID:   cs.CharacterID,
				Class:         ptr.NonEmpty(cs.Class),
				EmblemURL:     ptr.NonEmpty(cs.EmblemURL),
				SharedMatches: cs.SharedMatches,
			})
		}
		companions = append(companions, api.SessionCompanion{
			UserID:        c.UserID,
			DisplayName:   c.DisplayName,
			SharedMatches: c.SharedMatches,
			Wins:          c.Wins,
			Losses:        c.Losses,
			Sessions:      sessions,
		})
	}
	return &api.SessionSummary{
		TotalMatches: new(sum.TotalMatches),
		Wins:         new(sum.Wins),
		Losses:       new(sum.Losses),
		Kills:        new(sum.Kills),
		Deaths:       new(sum.Deaths),
		Assists:      new(sum.Assists),
		WinRate:      new(sum.WinRate),
		KDRatio:      new(sum.KDRatio),
		KDARatio:     new(sum.KDARatio),
		ModesPlayed:  &modes,
		TopWeapons:   &weapons,
		Companions:   &companions,
	}
}

func ToAPISessionAggregatesResponse(res coresession.SessionAggregatesResult) api.GetSessionAggregates200JSONResponse {
	aggs := ToAPIAggregates(res.Aggregates)
	snaps := make(map[string]api.CharacterSnapshot, len(res.Snapshots))
	for id, snap := range res.Snapshots {
		snaps[id] = ToAPICharacterSnapshot(snap)
	}
	participants := make(map[string]api.SessionParticipant, len(res.Participants))
	for charID, p := range res.Participants {
		participants[charID] = api.SessionParticipant{
			UserID:      p.UserID,
			DisplayName: p.DisplayName,
			CharacterID: p.CharacterID,
			Class:       ptr.NonEmpty(p.CharacterClass),
			EmblemURL:   ptr.NonEmpty(p.EmblemURL),
		}
	}
	return api.GetSessionAggregates200JSONResponse{
		Aggregates:   aggs,
		Snapshots:    snaps,
		Participants: participants,
	}
}

func ToAPIGetSessionError(err error) api.GetSessionResponseObject {
	if errors.Is(err, coresession.ErrNotFound) {
		return api.GetSession404JSONResponse{
			Message: "session not found",
			Status:  api.ErrUnknownError,
		}
	}
	return api.GetSession500JSONResponse{
		Message: err.Error(),
		Status:  api.ErrInternalSystemDown,
	}
}

func ToAPICompleteSessionError(ctx context.Context, err error) api.CompleteSessionResponseObject {
	if errors.Is(err, coresession.ErrNotFound) {
		return api.CompleteSession404JSONResponse{Message: "session not found", Status: api.ErrUnknownError}
	}
	return api.CompleteSession500JSONResponse(ToAPIInternalError(ctx, err))
}

func ToAPIUpdateSessionError(ctx context.Context, err error) api.UpdateSessionResponseObject {
	switch {
	case errors.Is(err, coresession.ErrInvalidRequest):
		return api.UpdateSession400JSONResponse{Message: err.Error(), Status: api.ErrUnknownError}
	case errors.Is(err, coresession.ErrNotFound):
		return api.UpdateSession404JSONResponse{Message: "session not found", Status: api.ErrUnknownError}
	default:
		return api.UpdateSession500JSONResponse(ToAPIInternalError(ctx, err))
	}
}

func ToAPISessionAggregatesError(err error) api.GetSessionAggregatesResponseObject {
	if errors.Is(err, coresession.ErrNotFound) {
		return api.GetSessionAggregates404JSONResponse{
			Message: "session not found",
			Status:  api.ErrUnknownError,
		}
	}
	return api.GetSessionAggregates500JSONResponse{
		Message: err.Error(),
		Status:  api.ErrInternalSystemDown,
	}
}

func ToAPIDeleteSessionError(err error) api.DeleteSessionResponseObject {
	switch {
	case errors.Is(err, coresession.ErrNotFound):
		return api.DeleteSession404JSONResponse{Message: "session not found", Status: api.ErrUnknownError}
	case errors.Is(err, coresession.ErrUnauthorized):
		return api.DeleteSession401JSONResponse{Message: "unauthorized", Status: api.ErrUnknownError}
	default:
		return api.DeleteSession500JSONResponse{Message: err.Error(), Status: api.ErrInternalSystemDown}
	}
}

func ToAPIFinalizeSessionsCompError(err error) api.FinalizeSessionsCompResponseObject {
	switch {
	case allFinalizationErrorsMatch(err, coresession.ErrNotFound):
		return api.FinalizeSessionsComp404JSONResponse{Message: "session not found", Status: api.ErrUnknownError}
	case allFinalizationErrorsMatch(err, coresession.ErrNotFound, coresession.ErrSessionNotCompleted, coresession.ErrInvalidRequest):
		return api.FinalizeSessionsComp400JSONResponse{Message: err.Error(), Status: api.ErrUnknownError}
	default:
		return api.FinalizeSessionsComp500JSONResponse{
			Message: "failed to finalize one or more sessions",
			Status:  api.ErrInternalSystemDown,
		}
	}
}

// Comp finalization joins failures from each session in the batch.
func allFinalizationErrorsMatch(err error, targets ...error) bool {
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		for _, cause := range joined.Unwrap() {
			if !allFinalizationErrorsMatch(cause, targets...) {
				return false
			}
		}
		return true
	}
	return slices.ContainsFunc(targets, func(target error) bool {
		return errors.Is(err, target)
	})
}

func ToAPIBackfillSessionSummariesResponse(res coresession.BackfillSessionSummariesResult) api.BackfillSessionSummaries200JSONResponse {
	return api.BackfillSessionSummaries200JSONResponse{
		DryRun:            res.DryRun,
		AggregatesScanned: int32(res.AggregatesScanned),
		AggregatesUpdated: int32(res.AggregatesUpdated),
		AggregatesFailed:  int32(res.AggregatesFailed),
		SessionsScanned:   int32(res.SessionsScanned),
		SessionsUpdated:   int32(res.SessionsUpdated),
		SessionsFailed:    int32(res.SessionsFailed),
	}
}

func ToAPIBackfillSessionSummariesUnauthorized() api.BackfillSessionSummariesResponseObject {
	return api.BackfillSessionSummaries401JSONResponse{
		Message: "unauthorized",
		Status:  api.ErrUnknownError,
	}
}

func ToAPIBackfillSessionSummariesError(err error) api.BackfillSessionSummariesResponseObject {
	return api.BackfillSessionSummaries500JSONResponse{
		Message: err.Error(),
		Status:  api.ErrInternalSystemDown,
	}
}
