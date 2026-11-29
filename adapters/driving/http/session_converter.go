package httpadapter

import (
	"errors"
	"oneTrick/api"
	"oneTrick/ptr"
	"oneTrick/services/session"
)

func ToAPISessionDetailResponse(res session.SessionDetailResult) api.GetSessionDetail200JSONResponse {
	return api.GetSessionDetail200JSONResponse(toAPISessionDetailBody(res))
}

func toAPISessionDetailBody(res session.SessionDetailResult) api.SessionDetailResponse {
	matches := make([]api.SessionMatch, 0, len(res.Matches))
	for _, m := range res.Matches {
		matches = append(matches, toAPISessionMatch(m))
	}

	loadouts := make(map[string]api.SessionLoadout, len(res.Loadouts))
	for snapID, l := range res.Loadouts {
		loadouts[snapID] = toAPISessionLoadout(l)
	}

	companionLoadouts := make(map[string]api.SessionCompanionLoadout, len(res.CompanionLoadouts))
	for snapID, cl := range res.CompanionLoadouts {
		companionLoadouts[snapID] = toAPISessionCompanionLoadout(cl)
	}

	return api.SessionDetailResponse{
		Session:           res.Session,
		Matches:           matches,
		Loadouts:          loadouts,
		CompanionLoadouts: companionLoadouts,
		Participants:      toAPISessionParticipants(res.Participants),
	}
}

func toAPISessionMatch(m session.SessionMatch) api.SessionMatch {
	companions := make([]api.SessionMatchCompanion, 0, len(m.Companions))
	for _, c := range m.Companions {
		companions = append(companions, api.SessionMatchCompanion{
			CharacterID:    c.CharacterID,
			SessionID:      ptr.NonEmpty(c.SessionID),
			SnapshotID:     ptr.NonEmpty(c.SnapshotID),
			HasPerformance: c.HasPerformance,
			Kills:          c.Kills,
			Deaths:         c.Deaths,
			Assists:        c.Assists,
		})
	}

	out := api.SessionMatch{
		ID:             m.ID,
		ActivityID:     m.ActivityID,
		Period:         m.Period,
		Location:       m.Location,
		Activity:       m.Activity,
		Mode:           ptr.NonEmpty(m.Mode),
		ImageURL:       m.ImageURL,
		ActivityIcon:   m.ActivityIcon,
		IsPrivate:      m.IsPrivate,
		HasPerformance: m.HasPerformance,
		Kills:          m.Kills,
		Deaths:         m.Deaths,
		Assists:        m.Assists,
		Won:            m.Won,
		SnapshotID:     ptr.NonEmpty(m.SnapshotID),
		Companions:     companions,
	}
	if m.EstimatedGameMode != "" {
		gm := api.GameMode(m.EstimatedGameMode)
		out.EstimatedGameMode = &gm
	}
	if m.ConfidenceLevel != "" {
		cl := api.ConfidenceLevel(m.ConfidenceLevel)
		out.ConfidenceLevel = &cl
	}
	return out
}

func toAPISessionLoadout(l session.SessionLoadout) api.SessionLoadout {
	weapons := make([]api.SessionLoadoutWeapon, 0, len(l.Weapons))
	for _, w := range l.Weapons {
		sockets := make([]api.Socket, 0, len(w.Sockets))
		for _, sk := range w.Sockets {
			sockets = append(sockets, toAPISocket(sk))
		}
		weapons = append(weapons, api.SessionLoadoutWeapon{
			BucketHash:          w.BucketHash,
			ItemHash:            w.ItemHash,
			InstanceID:          w.InstanceID,
			Name:                w.Name,
			Icon:                ptr.NonEmpty(w.Icon),
			ItemTypeDisplayName: ptr.NonEmpty(w.ItemTypeDisplayName),
			TierType:            w.TierType,
			TierTypeName:        ptr.NonEmpty(w.TierTypeName),
			IsEnhanced:          w.IsEnhanced,
			CatalystState:       api.CatalystState(w.CatalystState),
			Sockets:             sockets,
		})
	}

	stats := make([]api.SessionClassStat, 0, len(l.Stats))
	for _, st := range l.Stats {
		stats = append(stats, api.SessionClassStat{
			Name:  st.Name,
			Value: st.Value,
		})
	}

	out := api.SessionLoadout{
		ID:          l.ID,
		Name:        l.Name,
		CharacterID: l.CharacterID,
		Weapons:     weapons,
		Stats:       stats,
	}
	if l.Subclass != nil {
		sub := &api.SessionSubclass{
			ItemHash: l.Subclass.ItemHash,
			Name:     l.Subclass.Name,
			Icon:     ptr.NonEmpty(l.Subclass.Icon),
		}
		if l.Subclass.Super != nil {
			super := toAPISocket(*l.Subclass.Super)
			sub.Super = &super
		}
		out.Subclass = sub
	}
	return out
}

func toAPISessionCompanionLoadout(cl session.SessionCompanionLoadout) api.SessionCompanionLoadout {
	weapons := make([]api.SessionWeaponPreview, 0, len(cl.Weapons))
	for _, w := range cl.Weapons {
		weapons = append(weapons, api.SessionWeaponPreview{
			ItemHash:          w.ItemHash,
			Name:              w.Name,
			Icon:              ptr.NonEmpty(w.Icon),
			IsEnhanced:        w.IsEnhanced,
			HasActiveCatalyst: w.HasActiveCatalyst,
		})
	}

	out := api.SessionCompanionLoadout{
		Weapons: weapons,
	}
	if cl.Subclass != nil {
		out.Subclass = &api.SessionSubclassPreview{
			Name: cl.Subclass.Name,
			Icon: ptr.NonEmpty(cl.Subclass.Icon),
		}
	}
	return out
}

func toAPISocket(sk session.SessionSocket) api.Socket {
	isEnabled := sk.IsEnabled
	isVisible := sk.IsVisible
	return api.Socket{
		PlugHash:                  sk.PlugHash,
		IsEnabled:                 &isEnabled,
		IsVisible:                 &isVisible,
		Name:                      sk.Name,
		Description:               sk.Description,
		Icon:                      ptr.NonEmpty(sk.Icon),
		ItemTypeDisplayName:       ptr.NonEmpty(sk.ItemTypeDisplayName),
		ItemTypeTieredDisplayName: ptr.NonEmpty(sk.ItemTypeTieredDisplayName),
	}
}

func toAPISessionParticipants(in map[string]session.SessionParticipant) map[string]api.SessionParticipant {
	participants := make(map[string]api.SessionParticipant, len(in))
	for charID, p := range in {
		participants[charID] = api.SessionParticipant{
			UserID:      p.UserID,
			DisplayName: p.DisplayName,
			CharacterID: p.CharacterID,
			Class:       ptr.NonEmpty(p.CharacterClass),
			EmblemURL:   ptr.NonEmpty(p.EmblemURL),
		}
	}
	return participants
}

func ToAPISessionDetailError(err error) api.GetSessionDetailResponseObject {
	if errors.Is(err, session.ErrNotFound) {
		return api.GetSessionDetail404JSONResponse{
			Message: "session not found",
			Status:  api.ErrUnknownError,
		}
	}
	return api.GetSessionDetail500JSONResponse{
		Message: err.Error(),
		Status:  api.ErrInternalSystemDown,
	}
}

func ToAPISessionAggregatesResponse(res session.SessionAggregatesResult) api.GetSessionAggregates200JSONResponse {
	aggs := res.Aggregates
	if aggs == nil {
		aggs = []api.Aggregate{}
	}
	snaps := res.Snapshots
	if snaps == nil {
		snaps = map[string]api.CharacterSnapshot{}
	}
	return api.GetSessionAggregates200JSONResponse{
		Aggregates:   aggs,
		Snapshots:    snaps,
		Participants: toAPISessionParticipants(res.Participants),
	}
}

func ToAPIGetSessionError(err error) api.GetSessionResponseObject {
	if errors.Is(err, session.ErrNotFound) {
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

func ToAPISessionAggregatesError(err error) api.GetSessionAggregatesResponseObject {
	if errors.Is(err, session.ErrNotFound) {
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

func ToAPIBackfillSessionSummariesResponse(res session.BackfillSessionSummariesResult) api.BackfillSessionSummaries200JSONResponse {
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
