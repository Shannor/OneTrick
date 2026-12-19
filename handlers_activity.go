package main

import (
	"context"

	httpadapter "oneTrick/adapters/driving/http"
	"oneTrick/api"

	clog "github.com/Shannor/canonical-logger"
)

func (s Server) GetActivities(ctx context.Context, request api.GetActivitiesRequestObject) (api.GetActivitiesResponseObject, error) {
	params := request.Params
	clog.Group(ctx, "actor").Fields(clog.Fields{
		"userId":       params.XUserID,
		"membershipId": params.XMembershipID,
	})
	reqFields := clog.Fields{
		"characterId": params.CharacterID,
		"count":       params.Count,
		"page":        params.Page,
	}
	if params.Mode != nil {
		reqFields["mode"] = string(*params.Mode)
	}
	clog.Group(ctx, "request").Fields(reqFields)

	activities, err := s.ActivityService.GetActivities(ctx, httpadapter.ToActivityHistoryQuery(request))
	if err != nil {
		return httpadapter.ToAPIActivitiesError(err), nil
	}
	return httpadapter.ToAPIActivitiesResponse(activities), nil
}

func (s Server) GetActivity(ctx context.Context, request api.GetActivityRequestObject) (api.GetActivityResponseObject, error) {
	reqFields := clog.Fields{"activityId": request.ActivityID}
	if request.Params.CharacterID != nil && *request.Params.CharacterID != "" {
		reqFields["characterId"] = *request.Params.CharacterID
	}
	clog.Group(ctx, "request").Fields(reqFields)

	report, err := s.ActivityService.GetActivity(ctx, request.ActivityID)
	if err != nil {
		return httpadapter.ToAPIActivityError(err), nil
	}
	return httpadapter.ToAPIActivityResponse(report), nil
}
