package httpadapter

import (
	"errors"
	"oneTrick/api"
	coresession "oneTrick/core/session"
	"oneTrick/ptr"
	"strconv"
)

func ToAPISessionDetailResponse(res coresession.SessionDetailResult) api.GetSessionDetail200JSONResponse {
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

	weaponMetadata := make(map[string]api.SessionWeaponMetadata, len(res.WeaponMetadata))
	for hash, m := range res.WeaponMetadata {
		weaponMetadata[strconv.FormatInt(hash, 10)] = api.SessionWeaponMetadata{
			Name:                m.Name,
			Icon:                ptr.NonEmpty(m.Icon),
			ItemTypeDisplayName: ptr.NonEmpty(m.ItemTypeDisplayName),
			TierType:            m.TierType,
		}
	}

	return api.GetSessionDetail200JSONResponse{
		Session:           ToAPISession(res.Session),
		Matches:           matches,
		Loadouts:          loadouts,
		CompanionLoadouts: companionLoadouts,
		Participants:      toAPISessionParticipants(res.Participants),
		WeaponMetadata:    weaponMetadata,
	}
}

func toAPISessionMatch(m coresession.SessionMatch) api.SessionMatch {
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
	if m.WeaponKills != nil {
		weaponKills := make(map[string]int, len(m.WeaponKills))
		precisionKills := make(map[string]int, len(m.WeaponKills))
		for hash, tally := range m.WeaponKills {
			key := strconv.FormatInt(hash, 10)
			weaponKills[key] = tally.Kills
			if tally.PrecisionKills != 0 {
				precisionKills[key] = tally.PrecisionKills
			}
		}
		out.WeaponKills = &weaponKills
		out.PrecisionKills = &precisionKills
		if m.UnattributedWeaponKills != 0 {
			out.UnattributedWeaponKills = new(m.UnattributedWeaponKills)
		}
	}
	if m.EstimatedGameMode != "" {
		out.EstimatedGameMode = new(api.GameMode(m.EstimatedGameMode))
	}
	if m.ConfidenceLevel != "" {
		out.ConfidenceLevel = new(api.ConfidenceLevel(m.ConfidenceLevel))
	}
	return out
}

func toAPISessionLoadout(l coresession.SessionLoadout) api.SessionLoadout {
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
			sub.Super = new(toAPISocket(*l.Subclass.Super))
		}
		out.Subclass = sub
	}
	return out
}

func toAPISessionCompanionLoadout(cl coresession.SessionCompanionLoadout) api.SessionCompanionLoadout {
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

func toAPISessionParticipants(in map[string]coresession.SessionParticipant) map[string]api.SessionParticipant {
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
	switch {
	case errors.Is(err, coresession.ErrInvalidRequest):
		return api.GetSessionDetail400JSONResponse{
			Message: "invalid session ID",
			Status:  api.ErrUnknownError,
		}
	case errors.Is(err, coresession.ErrNotFound):
		return api.GetSessionDetail404JSONResponse{
			Message: "session not found",
			Status:  api.ErrUnknownError,
		}
	default:
		return api.GetSessionDetail500JSONResponse{
			Message: "failed to load session detail",
			Status:  api.ErrInternalSystemDown,
		}
	}
}
