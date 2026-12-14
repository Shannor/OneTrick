package httpadapter

import (
	"errors"
	"oneTrick/api"
	"oneTrick/core/domain"
	coresession "oneTrick/core/session"
	"testing"
	"time"
)

func TestToAPISessionAndToAPISessions(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	delta := 45
	ses := domain.Session{
		ID:          "ses-1",
		UserID:      "user-1",
		CharacterID: "char-1",
		Name:        "Trials Card",
		Description: "Lighthouse push",
		Status:      domain.SessionStatusComplete,
		StartedAt:   now.Add(-time.Hour),
		CompletedAt: &now,
		StartedBy:   &domain.AuditField{ID: "user-1", Username: "Alpha#1111"},
		CompletedBy: &domain.AuditField{ID: "system", Username: "system"},
		CompTracking: &domain.CompTracking{
			Enabled:    true,
			Start:      &domain.CompRankSnapshot{Points: 5000, DivisionName: "Adept I"},
			End:        &domain.CompRankSnapshot{Points: 5045, DivisionName: "Adept I"},
			PointDelta: &delta,
		},
		Summary: &domain.SessionSummary{
			TotalMatches:   3,
			Wins:           2,
			Losses:         1,
			Kills:          30,
			HasWeaponKills: true,
			WeaponKills:    24,
			Deaths:         15,
			Assists:        9,
			WinRate:        66.7,
			KDRatio:        2.0,
			KDARatio:       2.6,
			ModesPlayed:    []string{"Trials of Osiris"},
			TopWeapons: []domain.SessionWeaponSummary{
				{Name: "Rose", Icon: "/rose.png", Kills: 18, PrecisionKills: 12, TierType: 5, TierTypeName: "Legendary"},
				{Name: "Unknown rarity", Kills: 3},
			},
			Companions: []domain.SessionCompanion{{
				UserID:        "user-2",
				DisplayName:   "Bravo#2222",
				SharedMatches: 3,
				Wins:          2,
				Losses:        1,
				Sessions: []domain.CompanionInstance{{
					SessionID:     "ses-2",
					CharacterID:   "char-2",
					Class:         "Titan",
					EmblemURL:     "/emblem.jpg",
					SharedMatches: 3,
				}},
			}},
		},
	}

	got := ToAPISession(ses)
	if got.ID != "ses-1" || got.Name == nil || *got.Name != "Trials Card" || got.Description == nil || *got.Description != "Lighthouse push" {
		t.Fatalf("unexpected basic session fields: %+v", got)
	}
	if got.AggregateIDs == nil {
		t.Fatal("expected nil AggregateIDs normalized to empty slice")
	}
	if got.Status == nil || *got.Status != api.SessionComplete {
		t.Fatalf("expected status complete, got %v", got.Status)
	}
	if got.CompTracking == nil || !got.CompTracking.Enabled || got.CompTracking.PointDelta == nil || *got.CompTracking.PointDelta != 45 {
		t.Fatalf("unexpected CompTracking: %+v", got.CompTracking)
	}
	if got.Summary == nil || got.Summary.Companions == nil || len(*got.Summary.Companions) != 1 {
		t.Fatalf("unexpected Summary: %+v", got.Summary)
	}

	if got.Summary.TopWeapons == nil || len(*got.Summary.TopWeapons) != 2 {
		t.Fatalf("unexpected TopWeapons: %+v", got.Summary.TopWeapons)
	}
	weapons := *got.Summary.TopWeapons
	if got.Summary.WeaponKills == nil || *got.Summary.WeaponKills != 24 ||
		weapons[0].PrecisionKills == nil || *weapons[0].PrecisionKills != 12 ||
		weapons[1].PrecisionKills == nil || *weapons[1].PrecisionKills != 0 {
		t.Fatalf("unexpected weapon totals: %+v, weapons=%+v", got.Summary, weapons)
	}
	if weapons[0].TierType == nil || *weapons[0].TierType != 5 ||
		weapons[0].TierTypeName == nil || *weapons[0].TierTypeName != "Legendary" {
		t.Fatalf("expected Legendary rarity, got %+v", weapons[0])
	}
	if weapons[1].TierType != nil || weapons[1].TierTypeName != nil {
		t.Fatalf("expected unknown rarity to be omitted, got %+v", weapons[1])
	}

	list := ToAPISessions([]domain.Session{ses})
	if len(list) != 1 || list[0].ID != "ses-1" {
		t.Fatalf("unexpected ToAPISessions result: %+v", list)
	}
	if empty := ToAPISessions(nil); empty == nil || len(empty) != 0 {
		t.Fatalf("expected non-nil empty slice for ToAPISessions(nil), got %#v", empty)
	}
}

func TestToAPISessionSummaryWeaponKillsPresence(t *testing.T) {
	legacy := toAPISessionSummary(&domain.SessionSummary{Kills: 10, TopWeapons: []domain.SessionWeaponSummary{{Kills: 3}}})
	if legacy.WeaponKills != nil || (*legacy.TopWeapons)[0].PrecisionKills != nil {
		t.Fatalf("expected legacy summary without new fields, got %+v", legacy)
	}
	abilitiesOnly := toAPISessionSummary(&domain.SessionSummary{Kills: 10, HasWeaponKills: true})
	if abilitiesOnly.WeaponKills == nil || *abilitiesOnly.WeaponKills != 0 {
		t.Fatalf("expected explicit zero weapon kills, got %+v", abilitiesOnly)
	}
}

func TestToAPIGetSessionError(t *testing.T) {
	notFound, ok := ToAPIGetSessionError(coresession.ErrNotFound).(api.GetSession404JSONResponse)
	if !ok {
		t.Fatalf("expected 404 response for coresession.ErrNotFound")
	}
	if notFound.Message != "session not found" || notFound.Status != api.ErrUnknownError {
		t.Fatalf("unexpected 404 payload: %+v", notFound)
	}

	serverErr, ok := ToAPIGetSessionError(errors.New("boom")).(api.GetSession500JSONResponse)
	if !ok {
		t.Fatalf("expected 500 response for generic error")
	}
	if serverErr.Message != "boom" || serverErr.Status != api.ErrInternalSystemDown {
		t.Fatalf("unexpected 500 payload: %+v", serverErr)
	}
}

func TestToAPIDeleteSessionError(t *testing.T) {
	if _, ok := ToAPIDeleteSessionError(coresession.ErrNotFound).(api.DeleteSession404JSONResponse); !ok {
		t.Fatalf("expected 404 for ErrNotFound")
	}
	if _, ok := ToAPIDeleteSessionError(coresession.ErrUnauthorized).(api.DeleteSession401JSONResponse); !ok {
		t.Fatalf("expected 401 for ErrUnauthorized")
	}
	if _, ok := ToAPIDeleteSessionError(errors.New("boom")).(api.DeleteSession500JSONResponse); !ok {
		t.Fatalf("expected 500 for generic error")
	}
}

func TestToAPIFinalizeSessionsCompError(t *testing.T) {
	if _, ok := ToAPIFinalizeSessionsCompError(coresession.ErrInvalidRequest).(api.FinalizeSessionsComp400JSONResponse); !ok {
		t.Fatalf("expected 400 for ErrInvalidRequest")
	}
	if _, ok := ToAPIFinalizeSessionsCompError(errors.New("boom")).(api.FinalizeSessionsComp500JSONResponse); !ok {
		t.Fatalf("expected 500 for generic error")
	}
}

func TestToAPIBackfillSessionSummariesResponse(t *testing.T) {
	resp := ToAPIBackfillSessionSummariesResponse(coresession.BackfillSessionSummariesResult{
		DryRun:            true,
		AggregatesScanned: 10,
		AggregatesUpdated: 4,
		AggregatesFailed:  1,
		SessionsScanned:   6,
		SessionsUpdated:   3,
		SessionsFailed:    2,
	})
	if !resp.DryRun || resp.AggregatesScanned != 10 || resp.AggregatesUpdated != 4 || resp.AggregatesFailed != 1 ||
		resp.SessionsScanned != 6 || resp.SessionsUpdated != 3 || resp.SessionsFailed != 2 {
		t.Fatalf("unexpected backfill DTO: %+v", resp)
	}
}

func TestToAPIBackfillSessionSummariesErrors(t *testing.T) {
	unauth, ok := ToAPIBackfillSessionSummariesUnauthorized().(api.BackfillSessionSummaries401JSONResponse)
	if !ok {
		t.Fatalf("expected 401 JSON response")
	}
	if unauth.Message != "unauthorized" || unauth.Status != api.ErrUnknownError {
		t.Fatalf("unexpected 401 payload: %+v", unauth)
	}

	serverErr, ok := ToAPIBackfillSessionSummariesError(errors.New("boom")).(api.BackfillSessionSummaries500JSONResponse)
	if !ok {
		t.Fatalf("expected 500 JSON response")
	}
	if serverErr.Message != "boom" || serverErr.Status != api.ErrInternalSystemDown {
		t.Fatalf("unexpected 500 payload: %+v", serverErr)
	}
}

func TestToUpdateSessionInput(t *testing.T) {
	omitted := ToUpdateSessionInput(api.UpdateSessionJSONRequestBody{Name: "Trials"})
	if omitted.Name != "Trials" || omitted.Description != "" || omitted.HasDescription {
		t.Fatalf("expected HasDescription=false when Description is nil, got %+v", omitted)
	}

	populated := ToUpdateSessionInput(api.UpdateSessionJSONRequestBody{Name: "Trials", Description: new("Flawless")})
	if populated.Name != "Trials" || populated.Description != "Flawless" || !populated.HasDescription {
		t.Fatalf("expected HasDescription=true with description, got %+v", populated)
	}

	cleared := ToUpdateSessionInput(api.UpdateSessionJSONRequestBody{Description: new("")})
	if cleared.Name != "" || cleared.Description != "" || !cleared.HasDescription {
		t.Fatalf("expected HasDescription=true with empty description, got %+v", cleared)
	}
}
