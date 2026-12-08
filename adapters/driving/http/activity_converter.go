package httpadapter

import (
	"errors"
	"oneTrick/api"
	"oneTrick/core/activity"
	"oneTrick/core/domain"
	"oneTrick/ptr"
)

func ToActivityHistoryQuery(req api.GetActivitiesRequestObject) activity.ActivityHistoryQuery {
	var mode activity.ActivityQueryMode
	if req.Params.Mode != nil {
		switch *req.Params.Mode {
		case api.Competitive:
			mode = domain.ActivityQueryCompetitive
		case api.Quickplay:
			mode = domain.ActivityQueryQuickplay
		case api.IronBanner:
			mode = domain.ActivityQueryIronBanner
		case api.AllPvP:
			mode = domain.ActivityQueryAllPvP
		default:
			mode = activity.ActivityQueryMode(*req.Params.Mode)
		}
	}
	return activity.ActivityHistoryQuery{
		UserID:       req.Params.XUserID,
		MembershipID: req.Params.XMembershipID,
		CharacterID:  req.Params.CharacterID,
		Mode:         mode,
		Count:        req.Params.Count,
		Page:         req.Params.Page,
	}
}

func ToAPIActivitiesResponse(items []activity.DetailedActivity) api.GetActivities200JSONResponse {
	result := make([]api.DetailActivity, 0, len(items))
	for _, item := range items {
		da := api.DetailActivity{
			Activity: toAPIActivityHistory(item.Activity),
		}
		if item.Aggregate != nil {
			agg := ToAPIAggregate(*item.Aggregate)
			da.Aggregate = &agg
		}
		result = append(result, da)
	}
	return api.GetActivities200JSONResponse(result)
}

func ToAPIActivitiesError(err error) api.GetActivitiesResponseObject {
	switch {
	case errors.Is(err, activity.ErrInvalidQuery):
		return api.GetActivities400JSONResponse{
			Message: err.Error(),
			Status:  api.ErrUnknownError,
		}
	case errors.Is(err, activity.ErrPrivateProfile):
		return api.GetActivities403JSONResponse{
			Message: "Destiny 2 activity history is private",
			Status:  api.ErrUnknownError,
		}
	case errors.Is(err, activity.ErrUserNotFound):
		return api.GetActivities404JSONResponse{
			Message: "user not found",
			Status:  api.ErrUnknownError,
		}
	case errors.Is(err, activity.ErrDestinyUnavailable), errors.Is(err, activity.ErrBungieThrottled):
		return api.GetActivities503JSONResponse{
			Message: "Destiny 2 servers are currently unavailable",
			Status:  api.ErrDestinyServerDown,
		}
	default:
		return api.GetActivities500JSONResponse{
			Message: err.Error(),
			Status:  api.ErrInternalSystemDown,
		}
	}
}

func ToAPIActivityResponse(report activity.MatchReport) api.GetActivity200JSONResponse {
	teams := make([]api.Team, 0, len(report.Teams))
	for _, t := range report.Teams {
		teams = append(teams, api.Team{
			ID:       t.ID,
			Standing: t.Standing,
			Score:    t.Score,
			TeamName: ptr.NonEmpty(t.TeamName),
		})
	}

	participants := make([]api.ActivityParticipant, 0, len(report.Participants))
	for _, p := range report.Participants {
		ap := api.ActivityParticipant{
			CharacterID:     p.CharacterID,
			MembershipID:    p.MembershipID,
			MembershipType:  p.MembershipType,
			DisplayName:     p.DisplayName,
			DisplayNameCode: ptr.NonEmpty(p.DisplayNameCode),
			CharacterClass:  p.CharacterClass,
			LightLevel:      p.LightLevel,
			EmblemIconURL:   ptr.NonEmpty(p.EmblemIconURL),
			TeamID:          ptr.NonEmpty(p.TeamID),
			Standing:        p.Standing,
			Score:           toAPIStatPairPtr(p.Score),
			Completed:       p.Completed,
			FireteamID:      ptr.NonEmpty(p.FireteamID),
			Performance:     toAPIInstancePerformance(p.Performance),
			UserID:          ptr.NonEmpty(p.UserID),
			SessionID:       ptr.NonEmpty(p.SessionID),
			SnapshotID:      ptr.NonEmpty(p.SnapshotID),
		}
		if p.ConfidenceLevel != "" {
			conf := api.ConfidenceLevel(p.ConfidenceLevel)
			ap.ConfidenceLevel = &conf
		}
		participants = append(participants, ap)
	}

	snapshots := make(map[string]api.CharacterSnapshot, len(report.Snapshots))
	for charID, snap := range report.Snapshots {
		snapshots[charID] = ToAPICharacterSnapshot(snap)
	}

	users := make(map[string]api.User, len(report.Users))
	for charID, u := range report.Users {
		users[charID] = toAPIUser(u)
	}

	var aggPtr *api.Aggregate
	if report.Aggregate != nil {
		agg := ToAPIAggregate(*report.Aggregate)
		aggPtr = &agg
	}

	var rawEntries *[]map[string]any
	if report.PostGameEntries != nil {
		entries := report.PostGameEntries
		rawEntries = &entries
	}

	return api.GetActivity200JSONResponse{
		Activity:        toAPIActivityHistory(report.Activity),
		Teams:           teams,
		Participants:    participants,
		Aggregate:       aggPtr,
		Snapshots:       snapshots,
		Users:           users,
		PostGameEntries: rawEntries,
	}
}

func ToAPIActivityError(err error) api.GetActivityResponseObject {
	switch {
	case errors.Is(err, activity.ErrInvalidActivityID):
		return api.GetActivity400JSONResponse{
			Message: err.Error(),
			Status:  api.ErrUnknownError,
		}
	case errors.Is(err, activity.ErrActivityNotFound):
		return api.GetActivity404JSONResponse{
			Message: "activity not found",
			Status:  api.ErrUnknownError,
		}
	case errors.Is(err, activity.ErrBungieThrottled):
		return api.GetActivity503JSONResponse{
			Message: "Destiny 2 servers are currently unavailable",
			Status:  api.ErrDestinyServerDown,
		}
	case errors.Is(err, activity.ErrDestinyUnavailable):
		return api.GetActivity500JSONResponse{
			Message: "Destiny 2 servers are currently unavailable",
			Status:  api.ErrDestinyServerDown,
		}
	default:
		return api.GetActivity500JSONResponse{
			Message: err.Error(),
			Status:  api.ErrInternalSystemDown,
		}
	}
}

func toAPIUser(u activity.User) api.User {
	memberships := make([]api.Membership, 0, len(u.Memberships))
	for _, m := range u.Memberships {
		memberships = append(memberships, api.Membership{
			ID:          m.ID,
			Type:        m.Type,
			DisplayName: m.DisplayName,
		})
	}
	charIDs := u.CharacterIDs
	if charIDs == nil {
		charIDs = make([]string, 0)
	}
	return api.User{
		ID:                  u.ID,
		MemberID:            u.MemberID,
		PrimaryMembershipID: u.PrimaryMembershipID,
		UniqueName:          u.UniqueName,
		DisplayName:         u.DisplayName,
		Memberships:         memberships,
		CreatedAt:           u.CreatedAt,
		CharacterIDs:        charIDs,
	}
}
