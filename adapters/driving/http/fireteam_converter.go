package httpadapter

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"oneTrick/api"
	"oneTrick/core/domain"
	"oneTrick/core/fireteam"
	"strings"
)

const defaultFireteamRetryAfterSeconds = 10

func ToAPIGetFireteamError(ctx context.Context, err error) api.GetFireteamResponseObject {
	switch {
	case errors.Is(err, fireteam.ErrUnauthorized), errors.Is(err, domain.ErrInvalidCredentials):
		return api.GetFireteam401JSONResponse{Message: "unauthorized", Status: api.ErrUnknownError}
	case errors.Is(err, fireteam.ErrUserNotFound):
		return api.GetFireteam404JSONResponse{Message: "user not found", Status: api.ErrUnknownError}
	case errors.Is(err, domain.ErrPrivateProfile):
		return api.GetFireteam403JSONResponse{Message: "Destiny 2 fireteam is private", Status: api.ErrUnknownError}
	case errors.Is(err, fireteam.ErrDestinyUnavailable), errors.Is(err, domain.ErrBungieThrottled):
		return api.GetFireteam503JSONResponse{Message: "Destiny 2 servers are currently unavailable", Status: api.ErrDestinyServerDown}
	default:
		return api.GetFireteam500JSONResponse(ToAPIInternalError(ctx, err))
	}
}

func ToAPIFireteamMembers(members []fireteam.Member) []api.FireteamMember {
	out := make([]api.FireteamMember, 0, len(members))
	for _, m := range members {
		chars := make([]api.Character, 0, len(m.Characters))
		for _, c := range m.Characters {
			chars = append(chars, ToAPICharacter(c))
		}
		active := make([]api.FireteamActiveSession, 0, len(m.ActiveSessions))
		for _, ses := range m.ActiveSessions {
			active = append(active, api.FireteamActiveSession{
				SessionID:   ses.SessionID,
				CharacterID: ses.CharacterID,
				StartedAt:   ses.StartedAt,
				TrackComp:   new(ses.TrackComp),
			})
		}
		var currentCharacterID *string
		if m.CurrentCharacterID != "" {
			currentCharacterID = new(m.CurrentCharacterID)
		}
		out = append(out, api.FireteamMember{
			ID:                 m.ID,
			MembershipID:       m.MembershipID,
			DisplayName:        m.DisplayName,
			Characters:         chars,
			CurrentCharacterID: currentCharacterID,
			ActiveSessions:     new(active),
			Registered:         new(m.Registered),
		})
	}
	return out
}

func ToAPICharacter(c fireteam.Character) api.Character {
	var statsPtr *map[string]api.ClassStat
	if c.Stats != nil {
		stats := make(map[string]api.ClassStat, len(c.Stats))
		for k, st := range c.Stats {
			stats[k] = api.ClassStat{
				Name:            st.Name,
				Description:     st.Description,
				Icon:            st.Icon,
				HasIcon:         st.HasIcon,
				StatCategory:    st.StatCategory,
				AggregationType: st.AggregationType,
				Value:           st.Value,
			}
		}
		statsPtr = &stats
	}

	return api.Character{
		Id:                  c.ID,
		Class:               c.Class,
		Race:                c.Race,
		CurrentTitle:        c.CurrentTitle,
		Light:               c.Light,
		EmblemURL:           c.EmblemURL,
		EmblemBackgroundURL: c.EmblemBackgroundURL,
		EmblemColor: api.Color{
			Red:   c.EmblemColor.Red,
			Green: c.EmblemColor.Green,
			Blue:  c.EmblemColor.Blue,
			Alpha: c.EmblemColor.Alpha,
		},
		Stats: statsPtr,
	}
}

func ToStartSessionTargets(members []api.FireteamSessionMemberTarget) ([]fireteam.StartSessionTarget, error) {
	out := make([]fireteam.StartSessionTarget, 0, len(members))
	for _, m := range members {
		target := fireteam.StartSessionTarget{UserID: m.UserID}
		if m.CharacterID != nil {
			if strings.TrimSpace(*m.CharacterID) == "" {
				return nil, fmt.Errorf("%w: characterId cannot be blank", fireteam.ErrInvalidRequest)
			}
			target.CharacterID = *m.CharacterID
		}
		if m.ExpectedSessionID != nil {
			if strings.TrimSpace(*m.ExpectedSessionID) == "" {
				return nil, fmt.Errorf("%w: invalid expectedSessionId", fireteam.ErrInvalidRequest)
			}
			target.ExpectedSessionID = *m.ExpectedSessionID
		}
		out = append(out, target)
	}
	return out, nil
}

func ToAPIStartFireteamSessionsResponse(results []fireteam.StartSessionResult) api.StartFireteamSessions200JSONResponse {
	apiResults := make([]api.FireteamSessionResult, 0, len(results))
	for _, r := range results {
		var session *api.Session
		if r.Outcome != fireteam.StartSessionOutcomeStaleSession {
			session = new(ToAPISession(r.Session))
		}
		apiResults = append(apiResults, api.FireteamSessionResult{
			UserID:      r.UserID,
			CharacterID: r.CharacterID,
			Outcome:     api.FireteamSessionOutcome(r.Outcome),
			Session:     session,
		})
	}
	return api.StartFireteamSessions200JSONResponse{
		Results: apiResults,
	}
}

func classifyFireteamSessionError(err error) (int, api.OneTrickError) {
	switch {
	case errors.Is(err, fireteam.ErrInvalidRequest), errors.Is(err, fireteam.ErrAlreadyActive), errors.Is(err, fireteam.ErrSessionNotActive):
		return http.StatusBadRequest, api.OneTrickError{
			Message: err.Error(),
			Status:  api.ErrUnknownError,
		}
	case errors.Is(err, fireteam.ErrUnauthorized), errors.Is(err, domain.ErrInvalidCredentials):
		return http.StatusUnauthorized, api.OneTrickError{
			Message: "unauthorized",
			Status:  api.ErrUnknownError,
		}
	case errors.Is(err, fireteam.ErrNotInFireteam):
		return http.StatusForbidden, api.OneTrickError{
			Message: "target user is not in your current fireteam",
			Status:  api.ErrUnknownError,
		}
	case errors.Is(err, domain.ErrPrivateProfile):
		return http.StatusForbidden, api.OneTrickError{
			Message: "Destiny 2 fireteam is private",
			Status:  api.ErrUnknownError,
		}
	case errors.Is(err, fireteam.ErrSessionNotFound):
		return http.StatusNotFound, api.OneTrickError{
			Message: "session not found",
			Status:  api.ErrUnknownError,
		}
	case errors.Is(err, fireteam.ErrUserNotFound):
		return http.StatusNotFound, api.OneTrickError{
			Message: "user not found",
			Status:  api.ErrUnknownError,
		}
	case errors.Is(err, fireteam.ErrDestinyUnavailable), errors.Is(err, domain.ErrBungieThrottled):
		return http.StatusServiceUnavailable, api.OneTrickError{
			Message: "Destiny 2 servers are currently unavailable",
			Status:  api.ErrDestinyServerDown,
		}
	default:
		return http.StatusInternalServerError, api.OneTrickError{
			Message: err.Error(),
			Status:  api.ErrInternalSystemDown,
		}
	}
}

func ToAPIStartFireteamSessionsError(err error) api.StartFireteamSessionsResponseObject {
	code, body := classifyFireteamSessionError(err)
	switch code {
	case http.StatusBadRequest:
		return api.StartFireteamSessions400JSONResponse(body)
	case http.StatusUnauthorized:
		return api.StartFireteamSessions401JSONResponse(body)
	case http.StatusForbidden:
		return api.StartFireteamSessions403JSONResponse(body)
	case http.StatusNotFound:
		return api.StartFireteamSessions404JSONResponse(body)
	case http.StatusServiceUnavailable:
		retryAfter, _ := domain.RetryAfterSeconds(err)
		retryAfter = max(defaultFireteamRetryAfterSeconds, retryAfter)
		body.RetryAfterSeconds = new(retryAfter)
		return api.StartFireteamSessions503JSONResponse{
			Body: body,
			Headers: api.StartFireteamSessions503ResponseHeaders{
				RetryAfter: retryAfter,
			},
		}
	default:
		return api.StartFireteamSessions500JSONResponse(body)
	}
}

func ToAPIStartSessionError(err error) api.StartSessionResponseObject {
	code, body := classifyFireteamSessionError(err)
	switch code {
	case http.StatusBadRequest:
		return api.StartSession400JSONResponse{Message: body.Message}
	case http.StatusUnauthorized:
		return api.StartSession401JSONResponse(body)
	case http.StatusForbidden:
		return api.StartSession403JSONResponse(body)
	case http.StatusNotFound:
		return api.StartSession404JSONResponse(body)
	case http.StatusServiceUnavailable:
		return api.StartSession503JSONResponse(body)
	default:
		return api.StartSession500JSONResponse(body)
	}
}

func ToAPIStartUserSessionError(err error) api.StartUserSessionResponseObject {
	code, body := classifyFireteamSessionError(err)
	switch code {
	case http.StatusBadRequest:
		return api.StartUserSession400JSONResponse{Message: body.Message}
	case http.StatusUnauthorized:
		return api.StartUserSession401JSONResponse(body)
	case http.StatusForbidden:
		return api.StartUserSession403JSONResponse(body)
	case http.StatusNotFound:
		return api.StartUserSession404JSONResponse(body)
	case http.StatusServiceUnavailable:
		return api.StartUserSession503JSONResponse(body)
	default:
		return api.StartUserSession500JSONResponse(body)
	}
}

func ToAPIEnableCompTrackingError(ctx context.Context, err error) api.EnableSessionCompTrackingResponseObject {
	code, body := classifyFireteamSessionError(err)
	switch code {
	case http.StatusBadRequest:
		return api.EnableSessionCompTracking400JSONResponse(body)
	case http.StatusUnauthorized:
		return api.EnableSessionCompTracking401JSONResponse(body)
	case http.StatusForbidden:
		return api.EnableSessionCompTracking403JSONResponse(body)
	case http.StatusNotFound:
		return api.EnableSessionCompTracking404JSONResponse(body)
	case http.StatusServiceUnavailable:
		return api.EnableSessionCompTracking503JSONResponse(body)
	default:
		return api.EnableSessionCompTracking500JSONResponse(ToAPIInternalError(ctx, err))
	}
}
