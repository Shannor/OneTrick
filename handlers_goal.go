package main

import (
	"context"
	"net/http"
	httpadapter "oneTrick/adapters/driving/http"
	"oneTrick/api"
	"oneTrick/core/domain"
	"oneTrick/core/goal"
	"oneTrick/validator"

	clog "github.com/Shannor/canonical-logger"
)

func (s Server) goalOwner(ctx context.Context, key goal.Key, id string) (domain.User, error) {
	clog.WithGroupFields(ctx, "request", clog.Fields{
		"userId": key.UserID, "characterId": key.CharacterID,
	})
	if id != "" {
		clog.WithGroupField(ctx, "request", "goalId", id)
	}
	access, ok := validator.FromContext(ctx)
	if !ok {
		return domain.User{}, domain.ErrInvalidCredentials
	}
	owner, err := s.AuthWorkflow.VerifyPrincipal(ctx, access.AccessToken)
	if err == nil {
		clog.WithGroupField(ctx, "actor", "userId", owner.ID)
	}
	return owner, err
}

func (s Server) ListCharacterGoals(ctx context.Context, request api.ListCharacterGoalsRequestObject) (api.ListCharacterGoalsResponseObject, error) {
	key := goal.Key{UserID: request.UserID, CharacterID: request.CharacterID}
	owner, err := s.goalOwner(ctx, key, "")
	var result goal.Overview
	if err == nil {
		result, err = s.GoalService.List(ctx, owner, key)
	}
	if err == nil {
		return api.ListCharacterGoals200JSONResponse{
			Body:    httpadapter.ToAPIGoals(result),
			Headers: api.ListCharacterGoals200ResponseHeaders{CacheControl: "private, no-store"},
		}, nil
	}

	code, body := httpadapter.GoalError(ctx, err)
	switch code {
	case http.StatusBadRequest:
		return api.ListCharacterGoals400JSONResponse(body), nil
	case http.StatusUnauthorized:
		return api.ListCharacterGoals401JSONResponse(body), nil
	case http.StatusForbidden:
		return api.ListCharacterGoals403JSONResponse(body), nil
	case http.StatusNotFound:
		return api.ListCharacterGoals404JSONResponse(body), nil
	default:
		return api.ListCharacterGoals500JSONResponse(body), nil
	}
}

func (s Server) CreateCharacterGoal(ctx context.Context, request api.CreateCharacterGoalRequestObject) (api.CreateCharacterGoalResponseObject, error) {
	key := goal.Key{UserID: request.UserID, CharacterID: request.CharacterID}
	owner, err := s.goalOwner(ctx, key, "")
	var result goal.Goal
	if err == nil {
		if request.Body == nil {
			err = goal.ErrInvalid
		} else {
			result, err = s.GoalService.Create(ctx, owner, key, httpadapter.FromAPIGoalCreate(*request.Body))
		}
	}
	if err == nil {
		return api.CreateCharacterGoal201JSONResponse(httpadapter.ToAPIGoal(result)), nil
	}

	code, body := httpadapter.GoalError(ctx, err)
	switch code {
	case http.StatusBadRequest:
		return api.CreateCharacterGoal400JSONResponse(body), nil
	case http.StatusUnauthorized:
		return api.CreateCharacterGoal401JSONResponse(body), nil
	case http.StatusForbidden:
		return api.CreateCharacterGoal403JSONResponse(body), nil
	case http.StatusNotFound:
		return api.CreateCharacterGoal404JSONResponse(body), nil
	case http.StatusConflict:
		return api.CreateCharacterGoal409JSONResponse(body), nil
	default:
		return api.CreateCharacterGoal500JSONResponse(body), nil
	}
}

func (s Server) UpdateCharacterGoal(ctx context.Context, request api.UpdateCharacterGoalRequestObject) (api.UpdateCharacterGoalResponseObject, error) {
	key := goal.Key{UserID: request.UserID, CharacterID: request.CharacterID}
	owner, err := s.goalOwner(ctx, key, request.GoalID)
	if err == nil {
		if request.Body == nil {
			err = goal.ErrInvalid
		} else {
			err = s.GoalService.Update(ctx, owner, key, request.GoalID, httpadapter.FromAPIGoalUpdate(*request.Body))
		}
	}
	if err == nil {
		return api.UpdateCharacterGoal204Response{}, nil
	}

	code, body := httpadapter.GoalError(ctx, err)
	switch code {
	case http.StatusBadRequest:
		return api.UpdateCharacterGoal400JSONResponse(body), nil
	case http.StatusUnauthorized:
		return api.UpdateCharacterGoal401JSONResponse(body), nil
	case http.StatusForbidden:
		return api.UpdateCharacterGoal403JSONResponse(body), nil
	case http.StatusNotFound:
		return api.UpdateCharacterGoal404JSONResponse(body), nil
	case http.StatusConflict:
		return api.UpdateCharacterGoal409JSONResponse(body), nil
	default:
		return api.UpdateCharacterGoal500JSONResponse(body), nil
	}
}

func (s Server) DeleteCharacterGoal(ctx context.Context, request api.DeleteCharacterGoalRequestObject) (api.DeleteCharacterGoalResponseObject, error) {
	key := goal.Key{UserID: request.UserID, CharacterID: request.CharacterID}
	owner, err := s.goalOwner(ctx, key, request.GoalID)
	if err == nil {
		err = s.GoalService.Delete(ctx, owner, key, request.GoalID)
	}
	if err == nil {
		return api.DeleteCharacterGoal204Response{}, nil
	}

	code, body := httpadapter.GoalError(ctx, err)
	switch code {
	case http.StatusBadRequest:
		return api.DeleteCharacterGoal400JSONResponse(body), nil
	case http.StatusUnauthorized:
		return api.DeleteCharacterGoal401JSONResponse(body), nil
	case http.StatusForbidden:
		return api.DeleteCharacterGoal403JSONResponse(body), nil
	case http.StatusNotFound:
		return api.DeleteCharacterGoal404JSONResponse(body), nil
	default:
		return api.DeleteCharacterGoal500JSONResponse(body), nil
	}
}
