package httpadapter

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"oneTrick/api"
	"oneTrick/services/session"
	"testing"
	"time"
)

func TestToAPISessionAggregatesResponse(t *testing.T) {
	t.Run("maps aggregates, snapshots, and participants with no-store when not cacheable", func(t *testing.T) {
		respObj, err := ToAPISessionAggregatesResponse(session.SessionAggregatesResult{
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
			Cacheable: false,
		}, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		resp, ok := respObj.(CachedSessionAggregates200JSONResponse)
		if !ok {
			t.Fatalf("expected CachedSessionAggregates200JSONResponse, got %T", respObj)
		}
		if resp.Headers.CacheControl != SessionUncacheableCacheControl || resp.Headers.ETag != "" {
			t.Fatalf("unexpected uncacheable headers: %+v", resp.Headers)
		}
		if len(resp.Body.Aggregates) != 1 || len(resp.Body.Snapshots) != 1 || len(resp.Body.Participants) != 2 {
			t.Fatalf("unexpected response sizes: %+v", resp.Body)
		}
		b := resp.Body.Participants["char-b"]
		if b.UserID != "user-b" || b.DisplayName != "Bravo#2222" || b.CharacterID != "char-b" ||
			b.Class == nil || *b.Class != "Hunter" || b.EmblemURL == nil || *b.EmblemURL != "https://www.bungie.net/emblem.jpg" {
			t.Fatalf("unexpected char-b participant DTO: %+v", b)
		}
		c := resp.Body.Participants["char-c"]
		if c.Class != nil || c.EmblemURL != nil {
			t.Fatalf("expected nil Class/EmblemURL when empty, got %+v", c)
		}

		// Verify Visit omits empty ETag header on wire.
		rec := httptest.NewRecorder()
		if err := resp.VisitGetSessionAggregatesResponse(rec); err != nil {
			t.Fatalf("visit failed: %v", err)
		}
		if rec.Header().Get("Cache-Control") != SessionUncacheableCacheControl {
			t.Fatalf("unexpected Cache-Control header: %q", rec.Header().Get("Cache-Control"))
		}
		if _, exists := rec.Header()["Etag"]; exists {
			t.Fatalf("expected ETag header omitted when uncacheable, got %q", rec.Header().Get("ETag"))
		}
	})

	t.Run("emits ETag and returns 304 on matching If-None-Match when cacheable", func(t *testing.T) {
		res := session.SessionAggregatesResult{
			Aggregates: []api.Aggregate{{ID: "agg-1"}},
			Cacheable:  true,
		}
		firstObj, err := ToAPISessionAggregatesResponse(res, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		first, ok := firstObj.(CachedSessionAggregates200JSONResponse)
		if !ok {
			t.Fatalf("expected 200 response, got %T", firstObj)
		}
		if first.Headers.ETag == "" || first.Headers.CacheControl != SessionCompletedCacheControl {
			t.Fatalf("expected ETag and completed Cache-Control, got %+v", first.Headers)
		}

		etag := first.Headers.ETag
		secondObj, err := ToAPISessionAggregatesResponse(res, &etag)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		notMod, ok := secondObj.(api.GetSessionAggregates304Response)
		if !ok {
			t.Fatalf("expected 304 response, got %T", secondObj)
		}
		if notMod.Headers.ETag != etag || notMod.Headers.CacheControl != SessionCompletedCacheControl {
			t.Fatalf("unexpected 304 headers: %+v", notMod.Headers)
		}
	})

	t.Run("normalizes nil collections to non-nil empty collections", func(t *testing.T) {
		respObj, err := ToAPISessionAggregatesResponse(session.SessionAggregatesResult{}, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		resp := respObj.(CachedSessionAggregates200JSONResponse)
		if resp.Body.Aggregates == nil || resp.Body.Snapshots == nil || resp.Body.Participants == nil {
			t.Fatalf("expected non-nil empty collections, got %+v", resp.Body)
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
		Cacheable: true,
	}

	t.Run("emits ETag + Cache-Control for cacheable completed session and 304 on match", func(t *testing.T) {
		respObj, err := ToAPISessionDetailResponse(sample, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		okResp, ok := respObj.(CachedSessionDetail200JSONResponse)
		if !ok {
			t.Fatalf("expected CachedSessionDetail200JSONResponse, got %T", respObj)
		}
		if okResp.Headers.CacheControl != SessionCompletedCacheControl || okResp.Headers.ETag == "" {
			t.Fatalf("unexpected headers: %+v", okResp.Headers)
		}
		if len(okResp.Body.Matches) != 1 || len(okResp.Body.Loadouts) != 1 || len(okResp.Body.CompanionLoadouts) != 1 {
			t.Fatalf("unexpected body sizes: %+v", okResp.Body)
		}

		// Verify wire output sets headers and status 200.
		rec := httptest.NewRecorder()
		if err := okResp.VisitGetSessionDetailResponse(rec); err != nil {
			t.Fatalf("visit 200 failed: %v", err)
		}
		if rec.Code != http.StatusOK || rec.Header().Get("ETag") != okResp.Headers.ETag {
			t.Fatalf("unexpected wire 200 response: code=%d etag=%q", rec.Code, rec.Header().Get("ETag"))
		}

		// Matching If-None-Match returns 304 with no body.
		etag := okResp.Headers.ETag
		notModObj, err := ToAPISessionDetailResponse(sample, &etag)
		if err != nil {
			t.Fatalf("unexpected error on conditional check: %v", err)
		}
		notMod, ok := notModObj.(api.GetSessionDetail304Response)
		if !ok {
			t.Fatalf("expected 304 response, got %T", notModObj)
		}
		rec304 := httptest.NewRecorder()
		if err := notMod.VisitGetSessionDetailResponse(rec304); err != nil {
			t.Fatalf("visit 304 failed: %v", err)
		}
		if rec304.Code != http.StatusNotModified || rec304.Body.Len() != 0 {
			t.Fatalf("unexpected wire 304: code=%d bodyLen=%d", rec304.Code, rec304.Body.Len())
		}
	})

	t.Run("never emits ETag or 304 when session is not cacheable", func(t *testing.T) {
		uncacheable := sample
		uncacheable.Cacheable = false
		wildcard := "*"

		respObj, err := ToAPISessionDetailResponse(uncacheable, &wildcard)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		okResp, ok := respObj.(CachedSessionDetail200JSONResponse)
		if !ok {
			t.Fatalf("expected 200 for uncacheable session even with If-None-Match: *, got %T", respObj)
		}
		if okResp.Headers.CacheControl != SessionUncacheableCacheControl || okResp.Headers.ETag != "" {
			t.Fatalf("unexpected headers for uncacheable session: %+v", okResp.Headers)
		}

		rec := httptest.NewRecorder()
		if err := okResp.VisitGetSessionDetailResponse(rec); err != nil {
			t.Fatalf("visit failed: %v", err)
		}
		if _, exists := rec.Header()["Etag"]; exists {
			t.Fatalf("expected ETag omitted on uncacheable session")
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
