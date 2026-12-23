package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	httpadapter "oneTrick/adapters/driving/http"
	"oneTrick/api"
	"oneTrick/core/telemetry"

	clog "github.com/Shannor/canonical-logger"
)

func (s Server) GetCharacterTelemetry(ctx context.Context, request api.GetCharacterTelemetryRequestObject) (api.GetCharacterTelemetryResponseObject, error) {
	reqFields := clog.Fields{
		"userId":      request.UserID,
		"characterId": request.CharacterID,
	}
	if request.Params.SnapshotID != nil && *request.Params.SnapshotID != "" {
		reqFields["snapshotId"] = *request.Params.SnapshotID
	}
	if request.Params.GameMode != nil && *request.Params.GameMode != "" {
		reqFields["gameMode"] = string(*request.Params.GameMode)
	}
	if request.Params.Limit != nil {
		reqFields["limit"] = *request.Params.Limit
	}
	if request.Params.From != nil {
		reqFields["from"] = request.Params.From.Format(time.RFC3339)
	}
	if request.Params.To != nil {
		reqFields["to"] = request.Params.To.Format(time.RFC3339)
	}
	clog.Group(ctx, "request").Fields(reqFields)

	if request.Params.Limit != nil && (*request.Params.Limit < 1 || *request.Params.Limit > telemetry.MaxLimit) {
		return api.GetCharacterTelemetry400JSONResponse{
			Body: api.OneTrickError{
				Message: fmt.Sprintf("limit must be between 1 and %d", telemetry.MaxLimit),
				Status:  api.ErrUnknownError,
			},
			Headers: api.GetCharacterTelemetry400ResponseHeaders{CacheControl: "no-store"},
		}, nil
	}

	result, err := s.TelemetryService.GetCharacterTelemetry(ctx, httpadapter.ToTelemetryQuery(request))
	if err != nil {
		if errors.Is(err, telemetry.ErrInvalidQuery) {
			return api.GetCharacterTelemetry400JSONResponse{
				Body: api.OneTrickError{
					Message: err.Error(),
					Status:  api.ErrUnknownError,
				},
				Headers: api.GetCharacterTelemetry400ResponseHeaders{CacheControl: "no-store"},
			}, nil
		}
		if errors.Is(err, telemetry.ErrNotFound) {
			return api.GetCharacterTelemetry404JSONResponse{
				Body: api.OneTrickError{
					Message: err.Error(),
					Status:  api.ErrUnknownError,
				},
				Headers: api.GetCharacterTelemetry404ResponseHeaders{CacheControl: "no-store"},
			}, nil
		}
		return api.GetCharacterTelemetry500JSONResponse{
			Body: api.OneTrickError{
				Message: err.Error(),
				Status:  api.ErrInternalSystemDown,
			},
			Headers: api.GetCharacterTelemetry500ResponseHeaders{CacheControl: "no-store"},
		}, nil
	}

	return httpadapter.ToAPITelemetryResponse(result, s.TelemetryCacheTTL), nil
}
