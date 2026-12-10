package httpadapter

import (
	"context"
	"errors"
	"oneTrick/api"
	"oneTrick/core/baseline"
	"oneTrick/core/domain"
	"oneTrick/ptr"
)

func ToAPIBaseline(report baseline.Report) api.CharacterBaseline {
	out := api.CharacterBaseline{
		WindowStart: report.WindowStart, ComputedAt: report.ComputedAt, RefreshAvailableAt: report.RefreshAvailableAt,
		Overall: toAPIBaselineStats(report.Overall), ThreeVsThree: toAPIBaselineStats(report.ThreeVsThree),
		SixVsSix: toAPIBaselineStats(report.SixVsSix), OtherMatches: report.OtherMatches,
		StrongestMaps: toAPIBaselineMaps(report.StrongestMaps), ProblemMaps: toAPIBaselineMaps(report.ProblemMaps),
		WeaponHistoryScope: api.BungieUniqueWeaponHistory,
		TopWeapons:         make([]api.BaselineWeapon, 0, len(report.TopWeapons)),
		TopWeaponTypes:     make([]api.BaselineWeaponType, 0, len(report.TopWeaponTypes)),
		EquippedWeapons:    make([]api.BaselineItem, 0, len(report.Profile.EquippedWeapons)),
		StarterGoals:       make([]api.BaselineStarterGoal, 0, len(report.StarterGoals)),
	}
	if report.Profile.HasCompRank {
		out.CompRank = toAPICompRankSnapshot(&report.Profile.CompRank)
	}
	if report.Profile.Subclass.Hash != 0 {
		out.Subclass = new(toAPIBaselineItem(report.Profile.Subclass))
	}
	for _, item := range report.Profile.EquippedWeapons {
		out.EquippedWeapons = append(out.EquippedWeapons, toAPIBaselineItem(item))
	}
	for _, w := range report.TopWeapons {
		out.TopWeapons = append(out.TopWeapons, api.BaselineWeapon{
			Item: toAPIBaselineItem(w.Item), Kills: w.Kills, KillShare: w.KillShare,
			PrecisionKills: w.PrecisionKills, PrecisionRate: w.PrecisionRate,
		})
	}
	for _, w := range report.TopWeaponTypes {
		out.TopWeaponTypes = append(out.TopWeaponTypes, api.BaselineWeaponType{
			Name: w.Name, Kills: w.Kills, KillShare: w.KillShare,
			RoundsPerMinute: positiveRPM(w.RoundsPerMinute),
			PrecisionKills:  w.PrecisionKills, PrecisionRate: w.PrecisionRate,
		})
	}
	for _, goal := range report.StarterGoals {
		candidate := api.BaselineStarterGoal{
			Type: api.BaselineStarterGoalType(goal.Type), Target: goal.Target,
			Division: ptr.NonEmpty(goal.Division),
		}
		if goal.MapHash != 0 {
			candidate.MapHash = new(goal.MapHash)
		}
		if goal.MatchWindow != 0 {
			candidate.MatchWindow = new(goal.MatchWindow)
		}
		out.StarterGoals = append(out.StarterGoals, candidate)
	}
	return out
}

func toAPIBaselineStats(s baseline.Stats) api.BaselineMatchStats {
	return api.BaselineMatchStats{
		MatchesPlayed: s.MatchesPlayed, Wins: s.Wins, Losses: s.Losses,
		Kills: s.Kills, Deaths: s.Deaths, Assists: s.Assists, SecondsPlayed: s.SecondsPlayed,
		KD: s.KD, KDA: s.KDA, WinRate: s.WinRate,
	}
}

func toAPIBaselineMaps(maps []baseline.MapStats) []api.BaselineMap {
	out := make([]api.BaselineMap, 0, len(maps))
	for _, m := range maps {
		out = append(out, api.BaselineMap{Hash: m.Hash, Name: m.Name, Stats: toAPIBaselineStats(m.Stats)})
	}
	return out
}

func toAPIBaselineItem(i baseline.Item) api.BaselineItem {
	return api.BaselineItem{
		Hash: i.Hash, Name: i.Name, IconURL: i.IconURL, WeaponType: i.WeaponType, TierType: i.TierType,
		RoundsPerMinute: positiveRPM(i.RoundsPerMinute),
	}
}

func positiveRPM(rpm int) *int {
	if rpm <= 0 {
		return nil
	}
	return new(rpm)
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
