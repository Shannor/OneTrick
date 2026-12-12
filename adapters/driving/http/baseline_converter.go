package httpadapter

import (
	"context"
	"errors"
	"oneTrick/api"
	"oneTrick/core/baseline"
	"oneTrick/core/domain"
)

func ToAPIBaseline(report baseline.Report) api.CharacterBaseline {
	out := api.CharacterBaseline{
		WindowStart: report.WindowStart, ComputedAt: report.ComputedAt, RefreshAvailableAt: report.RefreshAvailableAt,
		Overall: api.BaselineMatchStats{
			MatchesPlayed: report.Overall.MatchesPlayed,
			KD:            report.Overall.KD,
			WinRate:       report.Overall.WinRate,
		},
	}
	if !report.OldestMatchAt.IsZero() {
		out.OldestMatchAt = new(report.OldestMatchAt)
		out.NewestMatchAt = new(report.NewestMatchAt)
	}
	return out
}

func ToAPIBaselineError(ctx context.Context, err error) api.GetCharacterBaselineResponseObject {
	switch {
	case errors.Is(err, baseline.ErrInvalidCharacter):
		return api.GetCharacterBaseline400JSONResponse{Message: "Invalid character ID", Status: api.ErrUnknownError}
	case errors.Is(err, domain.ErrInvalidCredentials):
		return api.GetCharacterBaseline401JSONResponse{Message: "Authentication required", Status: api.ErrUnknownError}
	case errors.Is(err, baseline.ErrForbidden):
		return api.GetCharacterBaseline403JSONResponse{Message: "Only the profile owner can view the baseline", Status: api.ErrUnknownError}
	case errors.Is(err, domain.ErrPrivateProfile):
		return api.GetCharacterBaseline403JSONResponse{Message: "Bungie profile is private", Status: api.ErrUnknownError}
	case errors.Is(err, baseline.ErrNotFound), errors.Is(err, domain.ErrUserNotFound):
		return api.GetCharacterBaseline404JSONResponse{Message: "User or character not found", Status: api.ErrUnknownError}
	default:
		return api.GetCharacterBaseline500JSONResponse(ToAPIInternalError(ctx, err))
	}
}
