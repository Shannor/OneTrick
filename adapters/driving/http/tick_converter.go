package httpadapter

import (
	"oneTrick/api"
	"oneTrick/core/ticker"
	"oneTrick/ptr"
)

func ToSessionTickOptions(body *api.RunSessionTickJSONRequestBody) ticker.Options {
	if body == nil {
		return ticker.Options{}
	}
	return ticker.Options{
		DryRun:   ptr.Deref(body.DryRun),
		SkipSave: ptr.Deref(body.SkipSave),
	}
}

func ToAPISessionTickResponse(result ticker.Result) api.RunSessionTick200JSONResponse {
	return api.RunSessionTick200JSONResponse{
		ActivitiesFoundTotal:    result.ActivitiesFoundTotal,
		AggregatesAddedTotal:    result.AggregatesAddedTotal,
		CompAutoTriggeredCount:  result.CompAutoTriggeredCount,
		CompFinalizedCount:      result.CompFinalizedCount,
		DryRun:                  result.DryRun,
		DurationMs:              result.DurationMs,
		EmptySessionsCleaned:    result.EmptySessionsCleaned,
		ErrorsTotal:             result.ErrorsTotal,
		LoadoutsFailed:          result.LoadoutsFailed,
		LoadoutsSaved:           result.LoadoutsSaved,
		SessionsErrored:         result.SessionsErrored,
		SessionsInactiveDeleted: result.SessionsInactiveDeleted,
		SessionsProcessed:       result.SessionsProcessed,
		SessionsSkipped:         result.SessionsSkipped,
		SessionsStaleDeleted:    result.SessionsStaleDeleted,
		SessionsStaleEnded:      result.SessionsStaleEnded,
		TotalSessions:           result.TotalSessions,
	}
}
