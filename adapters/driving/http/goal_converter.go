package httpadapter

import (
	"context"
	"errors"
	"net/http"
	"oneTrick/api"
	"oneTrick/core/domain"
	"oneTrick/core/goal"
	"oneTrick/ptr"
)

func ToAPIGoals(result goal.Overview) api.CharacterGoals {
	body := api.CharacterGoals{
		Goals:               make([]api.PlayerGoal, 0, len(result.Goals)),
		Suggestions:         make([]api.PlayerGoalSuggestion, 0, len(result.Suggestions)),
		NeedsTrackedMatches: result.NeedsTrackedMatches,
	}
	for _, item := range result.Goals {
		body.Goals = append(body.Goals, ToAPIGoal(item))
	}
	for _, option := range result.Suggestions {
		body.Suggestions = append(body.Suggestions, api.PlayerGoalSuggestion{
			Type: api.PlayerGoalType(option.Type), Target: option.Target,
			Window: option.Window, BaselineValue: option.BaselineValue,
		})
	}
	return body
}

func ToAPIGoal(item goal.Goal) api.PlayerGoal {
	dto := api.PlayerGoal{
		ID: item.ID, Type: api.PlayerGoalType(item.Type), Target: item.Target,
		Source: api.PlayerGoalSource(item.Source), Status: api.PlayerGoalStatus(item.Status),
		Window: item.Window, CreatedAt: item.CreatedAt, UpdatedAt: item.UpdatedAt,
	}
	if item.HasBaseline {
		dto.BaselineValue = new(item.BaselineValue)
	}
	if !item.CompletedAt.IsZero() {
		dto.CompletedAt = new(item.CompletedAt)
	}
	dto.Progress.MatchesPlayed = item.Progress.MatchesPlayed
	dto.Progress.DecidedMatches = item.Progress.DecidedMatches
	if item.Progress.HasValue {
		dto.Progress.Value = new(item.Progress.Value)
	}
	return dto
}

func FromAPIGoalCreate(body api.CreatePlayerGoal) goal.CreateInput {
	return goal.CreateInput{
		Type: goal.Type(body.Type), Target: ptr.Deref(body.Target), SetTarget: body.Target != nil,
		Window: ptr.Deref(body.Window), Source: goal.Source(ptr.Deref(body.Source)),
	}
}

func FromAPIGoalUpdate(body api.UpdatePlayerGoal) goal.UpdateInput {
	return goal.UpdateInput{
		Target: ptr.Deref(body.Target), SetTarget: body.Target != nil,
		Abandon: ptr.Deref(body.Status) == api.UpdatePlayerGoalStatus(goal.Abandoned),
	}
}

func GoalError(ctx context.Context, err error) (int, api.OneTrickError) {
	response := api.OneTrickError{Status: api.ErrUnknownError}
	switch {
	case errors.Is(err, goal.ErrInvalid):
		response.Message = err.Error()
		return http.StatusBadRequest, response
	case errors.Is(err, domain.ErrInvalidCredentials):
		response.Message = "Authentication required"
		return http.StatusUnauthorized, response
	case errors.Is(err, goal.ErrForbidden), errors.Is(err, domain.ErrPrivateProfile):
		response.Message = "Only the profile owner can manage goals"
		return http.StatusForbidden, response
	case errors.Is(err, goal.ErrNotFound), errors.Is(err, domain.ErrUserNotFound):
		response.Message = "User, character, or goal not found"
		return http.StatusNotFound, response
	case errors.Is(err, goal.ErrActiveLimit):
		response.Message = "This character already has three active goals"
		return http.StatusConflict, response
	case errors.Is(err, goal.ErrClosed):
		response.Message = "This goal is already closed"
		return http.StatusConflict, response
	default:
		return http.StatusInternalServerError, ToAPIInternalError(ctx, err)
	}
}
