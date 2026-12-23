package httpadapter

import (
	"oneTrick/api"
	"oneTrick/core/domain"
	"oneTrick/core/fireteam"
	"testing"
	"time"
)

func TestToAPIFireteamMembers(t *testing.T) {
	startedAt := time.Date(2026, 5, 1, 20, 0, 0, 0, time.UTC)

	got := ToAPIFireteamMembers([]fireteam.Member{
		{
			ID:                 "u-1",
			MembershipID:       "4611686018467484863",
			DisplayName:        "GuardianOne",
			CurrentCharacterID: "char-1",
			Registered:         true,
			Characters: []fireteam.Character{
				{
					ID:                  "char-1",
					Class:               "Hunter",
					Race:                "Exo",
					CurrentTitle:        "Flawless",
					Light:               2010,
					EmblemURL:           "/emblem.png",
					EmblemBackgroundURL: "/bg.png",
					EmblemColor:         fireteam.Color{Red: 10, Green: 20, Blue: 30, Alpha: 255},
					Stats: map[string]fireteam.ClassStat{
						"mobility": {
							Name:            "Mobility",
							Description:     "Move speed",
							Icon:            "/icon.png",
							HasIcon:         true,
							StatCategory:    1,
							AggregationType: 2,
							Value:           100,
						},
					},
				},
			},
			ActiveSessions: []fireteam.ActiveSession{
				{
					SessionID:   "ses-1",
					UserID:      "u-1",
					CharacterID: "char-1",
					StartedAt:   startedAt,
					TrackComp:   true,
				},
			},
		},
		{
			ID:             "u-2",
			MembershipID:   "4611686018467484002",
			DisplayName:    "GuardianTwo",
			Characters:     nil,
			ActiveSessions: nil,
			Registered:     false,
		},
	})

	if len(got) != 2 {
		t.Fatalf("expected 2 members, got %d", len(got))
	}
	m0 := got[0]
	if m0.ID != "u-1" || len(m0.Characters) != 1 || m0.Characters[0].Id != "char-1" {
		t.Fatalf("unexpected first member: %+v", m0)
	}
	if m0.CurrentCharacterID == nil || *m0.CurrentCharacterID != "char-1" {
		t.Fatalf("expected CurrentCharacterID=char-1 on caller, got %v", m0.CurrentCharacterID)
	}
	if m0.Characters[0].EmblemColor.Red != 10 || m0.Characters[0].Stats == nil || (*m0.Characters[0].Stats)["mobility"].Value != 100 {
		t.Fatalf("unexpected character conversion: %+v", m0.Characters[0])
	}
	if m0.ActiveSessions == nil || len(*m0.ActiveSessions) != 1 {
		t.Fatalf("expected 1 active session, got %+v", m0.ActiveSessions)
	}
	s0 := (*m0.ActiveSessions)[0]
	if s0.SessionID != "ses-1" || s0.CharacterID != "char-1" || !s0.StartedAt.Equal(startedAt) || s0.TrackComp == nil || !*s0.TrackComp {
		t.Fatalf("unexpected active session conversion: %+v", s0)
	}

	m1 := got[1]
	if m1.Characters == nil || len(m1.Characters) != 0 {
		t.Fatalf("expected non-nil empty characters slice, got %#v", m1.Characters)
	}
	if m1.ActiveSessions == nil || len(*m1.ActiveSessions) != 0 {
		t.Fatalf("expected non-nil empty activeSessions slice, got %#v", m1.ActiveSessions)
	}
	if m0.Registered == nil || !*m0.Registered {
		t.Fatalf("expected Registered=true on registered member, got %v", m0.Registered)
	}
	if m1.Registered == nil || *m1.Registered {
		t.Fatalf("expected Registered=false on unregistered member, got %v", m1.Registered)
	}
	if m1.CurrentCharacterID != nil {
		t.Fatalf("expected nil CurrentCharacterID for teammate, got %v", *m1.CurrentCharacterID)
	}
}

func TestFireteamSessionConverters(t *testing.T) {
	startedAt := time.Date(2026, 5, 2, 18, 0, 0, 0, time.UTC)
	targets, err := ToStartSessionTargets([]api.FireteamSessionMemberTarget{
		{UserID: "u-1", CharacterID: new("c-1")},
		{UserID: "u-2", CharacterID: new("c-2"), ExpectedSessionID: new("ses-2")},
		{UserID: "u-3"},
	})
	if err != nil || len(targets) != 3 || targets[0].UserID != "u-1" || targets[0].ExpectedSessionID != "" ||
		targets[1].CharacterID != "c-2" || targets[1].ExpectedSessionID != "ses-2" ||
		targets[2].UserID != "u-3" || targets[2].CharacterID != "" {
		t.Fatalf("unexpected converted targets: %+v (err=%v)", targets, err)
	}

	resp := ToAPIStartFireteamSessionsResponse([]fireteam.StartSessionResult{
		{
			UserID:      "u-1",
			CharacterID: "c-1",
			Outcome:     fireteam.StartSessionOutcomeStarted,
			Session: fireteam.Session{
				ID:          "ses-1",
				UserID:      "u-1",
				CharacterID: "c-1",
				Name:        "Flawless' Goes Brrr",
				Status:      fireteam.SessionStatusPending,
				StartedAt:   startedAt,
				StartedBy:   &fireteam.AuditField{ID: "u-1", Username: "Leader"},
				CompTracking: &fireteam.CompTracking{
					Enabled: true,
					Start: &fireteam.CompRankSnapshot{
						Points:       5800,
						DivisionName: "Platinum III",
					},
				},
			},
		},
		{
			UserID:      "u-2",
			CharacterID: "c-2",
			Outcome:     fireteam.StartSessionOutcomeSkippedActive,
			Session: fireteam.Session{
				ID:           "ses-2",
				UserID:       "u-2",
				CharacterID:  "c-2",
				Status:       fireteam.SessionStatusPending,
				StartedAt:    startedAt,
				AggregateIDs: []string{"agg-1"},
				Summary: &fireteam.SessionSummary{
					TotalMatches: 1,
					Wins:         1,
					Companions: []fireteam.SessionCompanion{
						{
							UserID:        "u-1",
							DisplayName:   "Leader",
							SharedMatches: 1,
							Wins:          1,
							Losses:        0,
							Sessions: []fireteam.CompanionInstance{
								{
									SessionID:     "ses-1",
									CharacterID:   "c-1",
									Class:         "Hunter",
									EmblemURL:     "https://www.bungie.net/emblem.jpg",
									SharedMatches: 1,
								},
							},
						},
					},
				},
			},
		},
	})
	if len(resp.Results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(resp.Results))
	}
	r0 := resp.Results[0]
	if r0.Outcome != api.FireteamSessionOutcomeStarted || r0.Session.AggregateIDs == nil || r0.Session.Status == nil || *r0.Session.Status != api.SessionPending {
		t.Fatalf("unexpected first result: %+v", r0)
	}
	if r0.Session.StartedBy == nil || r0.Session.StartedBy.Username != "Leader" {
		t.Fatalf("unexpected startedBy: %+v", r0.Session.StartedBy)
	}
	if r0.Session.CompTracking == nil || !r0.Session.CompTracking.Enabled || r0.Session.CompTracking.Start == nil || r0.Session.CompTracking.Start.Points != 5800 {
		t.Fatalf("unexpected compTracking: %+v", r0.Session.CompTracking)
	}
	r1 := resp.Results[1]
	if r1.Outcome != api.FireteamSessionOutcomeSkippedActive || r1.Session.ID != "ses-2" {
		t.Fatalf("unexpected second result: %+v", r1)
	}
	if r1.Session.Summary == nil || r1.Session.Summary.Companions == nil || len(*r1.Session.Summary.Companions) != 1 {
		t.Fatalf("expected converted summary companions, got %+v", r1.Session.Summary)
	}
	comp := (*r1.Session.Summary.Companions)[0]
	if comp.UserID != "u-1" || comp.DisplayName != "Leader" || comp.SharedMatches != 1 || len(comp.Sessions) != 1 || comp.Sessions[0].Class == nil || *comp.Sessions[0].Class != "Hunter" {
		t.Fatalf("unexpected companion conversion: %+v", comp)
	}
}

func TestFireteamUpgradeConverters(t *testing.T) {
	_, err := ToStartSessionTargets([]api.FireteamSessionMemberTarget{
		{UserID: "u-1", CharacterID: new("c-1"), ExpectedSessionID: new(" ")},
	})
	if err == nil {
		t.Fatal("blank expectedSessionId was accepted")
	}
	_, err = ToStartSessionTargets([]api.FireteamSessionMemberTarget{
		{UserID: "u-1", CharacterID: new("   ")},
	})
	if err == nil {
		t.Fatal("blank characterId was accepted")
	}
	updated := fireteam.Session{ID: "ses-1", CompTracking: &fireteam.CompTracking{Enabled: true}}
	resp := ToAPIStartFireteamSessionsResponse([]fireteam.StartSessionResult{
		{Outcome: fireteam.StartSessionOutcomeCompTrackingEnabled, Session: updated},
		{Outcome: fireteam.StartSessionOutcomeCompTrackingAlreadyEnabled, Session: updated},
		{Outcome: fireteam.StartSessionOutcomeStaleSession},
	})
	for i, outcome := range []api.FireteamSessionOutcome{
		api.FireteamSessionOutcomeCompTrackingEnabled,
		api.FireteamSessionOutcomeCompTrackingAlreadyEnabled,
	} {
		got := resp.Results[i]
		if got.Outcome != outcome || got.Session == nil || got.Session.ID != updated.ID ||
			got.Session.CompTracking == nil || !got.Session.CompTracking.Enabled {
			t.Fatalf("upgrade response = %+v", got)
		}
	}
	if got := resp.Results[2]; got.Outcome != api.FireteamSessionOutcomeStaleSession || got.Session != nil {
		t.Fatalf("stale response = %+v", got)
	}
}

func TestFireteamSessionErrorConverters(t *testing.T) {
	if _, ok := ToAPIStartFireteamSessionsError(fireteam.ErrInvalidRequest).(api.StartFireteamSessions400JSONResponse); !ok {
		t.Fatalf("expected 400 for ErrInvalidRequest")
	}
	if _, ok := ToAPIStartFireteamSessionsError(fireteam.ErrUnauthorized).(api.StartFireteamSessions401JSONResponse); !ok {
		t.Fatalf("expected 401 for ErrUnauthorized")
	}
	if _, ok := ToAPIStartFireteamSessionsError(fireteam.ErrNotInFireteam).(api.StartFireteamSessions403JSONResponse); !ok {
		t.Fatalf("expected 403 for ErrNotInFireteam")
	}
	if _, ok := ToAPIStartFireteamSessionsError(fireteam.ErrUserNotFound).(api.StartFireteamSessions404JSONResponse); !ok {
		t.Fatalf("expected 404 for ErrUserNotFound")
	}
	resp503, ok := ToAPIStartFireteamSessionsError(fireteam.ErrDestinyUnavailable).(api.StartFireteamSessions503JSONResponse)
	if !ok {
		t.Fatalf("expected 503 for ErrDestinyUnavailable")
	}
	if resp503.Headers.RetryAfter != 10 || resp503.Body.RetryAfterSeconds == nil || *resp503.Body.RetryAfterSeconds != 10 {
		t.Fatalf("expected default 10s Retry-After floor, got header=%d body=%+v", resp503.Headers.RetryAfter, resp503.Body)
	}
	resp503Throttled, ok := ToAPIStartFireteamSessionsError(domain.WithRetryAfter(domain.ErrBungieThrottled, 25)).(api.StartFireteamSessions503JSONResponse)
	if !ok {
		t.Fatalf("expected 503 for throttled error")
	}
	if resp503Throttled.Headers.RetryAfter != 25 || resp503Throttled.Body.RetryAfterSeconds == nil || *resp503Throttled.Body.RetryAfterSeconds != 25 {
		t.Fatalf("expected upstream 25s Retry-After preserved, got header=%d body=%+v", resp503Throttled.Headers.RetryAfter, resp503Throttled.Body)
	}
	if _, ok := ToAPIStartSessionError(fireteam.ErrAlreadyActive).(api.StartSession400JSONResponse); !ok {
		t.Fatalf("expected 400 for StartSession ErrAlreadyActive")
	}
	if _, ok := ToAPIStartSessionError(fireteam.ErrNotInFireteam).(api.StartSession403JSONResponse); !ok {
		t.Fatalf("expected 403 for StartSession ErrNotInFireteam")
	}
	if _, ok := ToAPIStartUserSessionError(fireteam.ErrAlreadyActive).(api.StartUserSession400JSONResponse); !ok {
		t.Fatalf("expected 400 for StartUserSession ErrAlreadyActive")
	}
	if _, ok := ToAPIStartUserSessionError(fireteam.ErrDestinyUnavailable).(api.StartUserSession503JSONResponse); !ok {
		t.Fatalf("expected 503 for StartUserSession ErrDestinyUnavailable")
	}
}
