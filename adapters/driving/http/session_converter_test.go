package httpadapter

import (
	"errors"
	"oneTrick/api"
	"oneTrick/services/session"
	"testing"
	"time"
)

func TestToAPISessionAggregatesResponse(t *testing.T) {
	t.Run("maps aggregates, snapshots, and participants", func(t *testing.T) {
		resp := ToAPISessionAggregatesResponse(session.SessionAggregatesResult{
			Aggregates: []api.Aggregate{{ID: "agg-1"}},
			Snapshots:  map[string]api.CharacterSnapshot{"snap-1": {ID: "snap-1"}},
			Participants: map[string]session.SessionParticipant{
				"char-b": {
					UserID:         "user-b",
					DisplayName:    "Bravo#2222",
					CharacterID:    "char-b",
					CharacterClass: "Hunter",
					EmblemURL:      "https://www.bungie.net/emblem.jpg",
				},
				"char-c": {
					UserID:      "user-c",
					DisplayName: "Charlie#3333",
					CharacterID: "char-c",
				},
			},
		})
		if len(resp.Aggregates) != 1 || len(resp.Snapshots) != 1 || len(resp.Participants) != 2 {
			t.Fatalf("unexpected response sizes: %+v", resp)
		}
		b := resp.Participants["char-b"]
		if b.UserID != "user-b" || b.DisplayName != "Bravo#2222" || b.CharacterID != "char-b" ||
			b.Class == nil || *b.Class != "Hunter" || b.EmblemURL == nil || *b.EmblemURL != "https://www.bungie.net/emblem.jpg" {
			t.Fatalf("unexpected char-b participant DTO: %+v", b)
		}
		c := resp.Participants["char-c"]
		if c.Class != nil || c.EmblemURL != nil {
			t.Fatalf("expected nil Class/EmblemURL when empty, got %+v", c)
		}
	})

	t.Run("normalizes nil collections to non-nil empty collections", func(t *testing.T) {
		resp := ToAPISessionAggregatesResponse(session.SessionAggregatesResult{})
		if resp.Aggregates == nil || resp.Snapshots == nil || resp.Participants == nil {
			t.Fatalf("expected non-nil empty collections, got %+v", resp)
		}
	})
}

func TestToAPISessionDetailResponse(t *testing.T) {
	now := time.Date(2026, 11, 20, 18, 0, 0, 0, time.UTC)
	sample := session.SessionDetailResult{
		Session: api.Session{
			ID:          "ses-1",
			UserID:      "user-a",
			CharacterID: "char-a",
		},
		Matches: []session.SessionMatch{
			{
				ID:                "agg-1",
				ActivityID:        "act-1",
				Period:            now,
				Location:          "Javelin-4",
				Activity:          "Control",
				Mode:              "Control",
				EstimatedGameMode: "quickplay",
				ImageURL:          "/img/map.jpg",
				ActivityIcon:      "/img/icon.png",
				HasPerformance:    true,
				Kills:             22,
				Deaths:            11,
				Assists:           5,
				Won:               true,
				SnapshotID:        "snap-a",
				ConfidenceLevel:   "high",
				Companions: []session.SessionMatchCompanion{
					{
						CharacterID:    "char-b",
						SessionID:      "ses-b",
						SnapshotID:     "snap-b",
						HasPerformance: true,
						Kills:          18,
						Deaths:         10,
						Assists:        7,
					},
				},
			},
		},
		Loadouts: map[string]session.SessionLoadout{
			"snap-a": {
				ID:          "snap-a",
				Name:        "Solar Hunter",
				CharacterID: "char-a",
				Subclass: &session.SessionSubclass{
					ItemHash: 1001,
					Name:     "Gunslinger",
					Icon:     "/sub.png",
					Super: &session.SessionSocket{
						PlugHash:            2001,
						IsEnabled:           true,
						IsVisible:           true,
						Name:                "Golden Gun",
						Description:         "Summon a flaming pistol.",
						ItemTypeDisplayName: "Super Ability",
					},
				},
				Weapons: []session.SessionLoadoutWeapon{
					{
						BucketHash:          1498876634,
						ItemHash:            3001,
						InstanceID:          "inst-1",
						Name:                "Rose",
						Icon:                "/rose.png",
						ItemTypeDisplayName: "Hand Cannon",
						TierType:            5,
						TierTypeName:        "Legendary",
						IsEnhanced:          true,
						CatalystState:       session.CatalystStateNone,
						Sockets: []session.SessionSocket{
							{
								PlugHash:            4001,
								IsEnabled:           true,
								IsVisible:           true,
								Name:                "Slideshot",
								Description:         "Sliding reloads.",
								ItemTypeDisplayName: "Enhanced Trait",
							},
						},
					},
				},
				Stats: []session.SessionClassStat{
					{Name: "Mobility", Value: 100},
				},
			},
		},
		CompanionLoadouts: map[string]session.SessionCompanionLoadout{
			"snap-b": {
				Subclass: &session.SessionSubclassPreview{Name: "Dawnblade", Icon: "/dawn.png"},
				Weapons: []session.SessionWeaponPreview{
					{
						ItemHash:          5001,
						Name:              "Ace of Spades",
						Icon:              "/ace.png",
						IsEnhanced:        false,
						HasActiveCatalyst: true,
					},
				},
			},
		},
		Participants: map[string]session.SessionParticipant{
			"char-b": {
				UserID:         "user-b",
				DisplayName:    "Bravo#2222",
				CharacterID:    "char-b",
				CharacterClass: "Warlock",
			},
		},
	}

	t.Run("maps session, matches, owner loadouts, companion loadouts, and participants", func(t *testing.T) {
		resp := ToAPISessionDetailResponse(sample)
		if resp.Session.ID != "ses-1" || len(resp.Matches) != 1 || len(resp.Loadouts) != 1 || len(resp.CompanionLoadouts) != 1 || len(resp.Participants) != 1 {
			t.Fatalf("unexpected detail response sizes: %+v", resp)
		}
		m := resp.Matches[0]
		if m.ID != "agg-1" || m.EstimatedGameMode == nil || *m.EstimatedGameMode != api.GameModeQuickPlay || m.ConfidenceLevel == nil || *m.ConfidenceLevel != api.HighConfidenceLevel {
			t.Fatalf("unexpected match DTO: %+v", m)
		}
		l := resp.Loadouts["snap-a"]
		if l.Subclass == nil || l.Subclass.Super == nil || l.Subclass.Super.Name != "Golden Gun" || len(l.Weapons) != 1 || l.Weapons[0].CatalystState != api.CatalystStateNone {
			t.Fatalf("unexpected owner loadout DTO: %+v", l)
		}
		cl := resp.CompanionLoadouts["snap-b"]
		if cl.Subclass == nil || cl.Subclass.Name != "Dawnblade" || len(cl.Weapons) != 1 || !cl.Weapons[0].HasActiveCatalyst {
			t.Fatalf("unexpected companion loadout DTO: %+v", cl)
		}
	})

	t.Run("normalizes nil collections to non-nil empty collections", func(t *testing.T) {
		resp := ToAPISessionDetailResponse(session.SessionDetailResult{})
		if resp.Matches == nil || resp.Loadouts == nil || resp.CompanionLoadouts == nil || resp.Participants == nil {
			t.Fatalf("expected non-nil empty collections, got %+v", resp)
		}
	})
}

func TestToAPIGetSessionError(t *testing.T) {
	notFound, ok := ToAPIGetSessionError(session.ErrNotFound).(api.GetSession404JSONResponse)
	if !ok {
		t.Fatalf("expected 404 response for session.ErrNotFound")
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

func TestToAPISessionAggregatesError(t *testing.T) {
	if _, ok := ToAPISessionAggregatesError(session.ErrNotFound).(api.GetSessionAggregates404JSONResponse); !ok {
		t.Fatalf("expected 404 response for session.ErrNotFound")
	}
	if _, ok := ToAPISessionAggregatesError(errors.New("boom")).(api.GetSessionAggregates500JSONResponse); !ok {
		t.Fatalf("expected 500 response for generic error")
	}
}

func TestToAPISessionDetailError(t *testing.T) {
	if _, ok := ToAPISessionDetailError(session.ErrNotFound).(api.GetSessionDetail404JSONResponse); !ok {
		t.Fatalf("expected 404 response for session.ErrNotFound")
	}
	if _, ok := ToAPISessionDetailError(errors.New("boom")).(api.GetSessionDetail500JSONResponse); !ok {
		t.Fatalf("expected 500 response for generic error")
	}
}

func TestToAPIBackfillSessionSummariesResponse(t *testing.T) {
	resp := ToAPIBackfillSessionSummariesResponse(session.BackfillSessionSummariesResult{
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
