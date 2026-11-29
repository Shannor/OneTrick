package httpadapter

import (
	"errors"
	"fmt"
	"oneTrick/api"
	"oneTrick/core/domain"
	coreuser "oneTrick/core/user"
	"testing"
)

func TestToAPIGetUserResponse(t *testing.T) {
	t.Run("converts user profile with non-nil empty characters slice", func(t *testing.T) {
		resp := ToAPIGetUserResponse(domain.User{
			ID:                  "u-1",
			PrimaryMembershipID: "pm-1",
			DisplayName:         "Guardian",
			UniqueName:          "Guardian#1234",
		})
		if resp.Id != "u-1" || resp.MembershipId != "pm-1" || resp.DisplayName != "Guardian" || resp.UniqueName != "Guardian#1234" {
			t.Fatalf("unexpected profile fields: %+v", resp)
		}
		if resp.Characters == nil || len(resp.Characters) != 0 {
			t.Fatalf("expected non-nil empty characters slice, got %#v", resp.Characters)
		}
	})

	t.Run("converts populated characters", func(t *testing.T) {
		resp := ToAPIGetUserResponse(domain.User{
			ID: "u-2",
			Characters: []domain.Character{
				{ID: "c-1", Class: "Hunter", Light: 2020},
			},
		})
		if len(resp.Characters) != 1 || resp.Characters[0].Id != "c-1" || resp.Characters[0].Class != "Hunter" {
			t.Fatalf("unexpected characters: %+v", resp.Characters)
		}
	})
}

func TestToAPIGetUserError(t *testing.T) {
	notFound := ToAPIGetUserError(fmt.Errorf("wrapped: %w", coreuser.ErrNotFound))
	if res404, ok := notFound.(api.GetUser404JSONResponse); !ok || res404.Status != api.ErrUnknownError {
		t.Fatalf("expected 404 response, got %T (%+v)", notFound, notFound)
	}

	unavail := ToAPIGetUserError(domain.ErrDestinyUnavailable)
	if res503, ok := unavail.(api.GetUser503JSONResponse); !ok || res503.Status != api.ErrDestinyServerDown {
		t.Fatalf("expected 503 response for ErrDestinyUnavailable, got %T (%+v)", unavail, unavail)
	}

	throttled := ToAPIGetUserError(domain.ErrBungieThrottled)
	if res503, ok := throttled.(api.GetUser503JSONResponse); !ok || res503.Status != api.ErrDestinyServerDown {
		t.Fatalf("expected 503 response for ErrBungieThrottled, got %T (%+v)", throttled, throttled)
	}

	generic := ToAPIGetUserError(errors.New("db down"))
	if res500, ok := generic.(api.GetUser500JSONResponse); !ok || res500.Status != api.ErrInternalSystemDown || res500.Message != "db down" {
		t.Fatalf("expected 500 response, got %T (%+v)", generic, generic)
	}
}

func TestToAPISearchResponse(t *testing.T) {
	resp := ToAPISearchResponse([]coreuser.SearchResult{
		{
			IsRecorded:            true,
			UserID:                "u-1",
			BungieNetMembershipID: "bnet-1",
			PrimaryMembershipID:   "pm-1",
			PrimaryMembershipType: 3,
			DisplayName:           "Recorded",
			UniqueName:            "Recorded#1234",
			IconPath:              "/icon.png",
			Characters:            []domain.Character{{ID: "c-1", Class: "Warlock"}},
		},
		{
			IsRecorded:          false,
			PrimaryMembershipID: "pm-2",
			DisplayName:         "Unrecorded",
			UniqueName:          "Unrecorded#5678",
		},
	}, true)

	if !resp.HasMore || len(resp.Results) != 2 {
		t.Fatalf("unexpected search response header: hasMore=%v len=%d", resp.HasMore, len(resp.Results))
	}

	r0 := resp.Results[0]
	if !r0.IsRecorded || r0.UserID == nil || *r0.UserID != "u-1" || r0.PrimaryMembershipType == nil || *r0.PrimaryMembershipType != 3 {
		t.Fatalf("unexpected recorded result: %+v", r0)
	}
	if r0.Characters == nil || len(*r0.Characters) != 1 || (*r0.Characters)[0].Id != "c-1" {
		t.Fatalf("expected non-nil Characters for recorded user, got %+v", r0.Characters)
	}
	if r0.AlternateNames == nil {
		t.Fatal("expected non-nil AlternateNames slice")
	}

	r1 := resp.Results[1]
	if r1.IsRecorded || r1.UserID != nil || r1.Characters != nil || r1.PrimaryMembershipType != nil || r1.IconPath != nil {
		t.Fatalf("expected nil optional pointers for unrecorded result, got %+v", r1)
	}
	if r1.AlternateNames == nil {
		t.Fatal("expected non-nil AlternateNames slice for unrecorded result")
	}
}

func TestToAPIBackfillAllUsersCharacterIDs(t *testing.T) {
	okResp := ToAPIBackfillAllUsersCharacterIDsResponse(coreuser.BackfillResult{Updated: 5, Failed: 2})
	if okResp.Updated != 5 || okResp.Failed != 2 {
		t.Fatalf("unexpected backfill response: %+v", okResp)
	}

	errResp := ToAPIBackfillAllUsersCharacterIDsError(errors.New("scan failed"))
	if res500, ok := errResp.(api.BackfillAllUsersCharacterIds500JSONResponse); !ok || res500.Status != api.ErrInternalSystemDown {
		t.Fatalf("expected 500 backfill error response, got %T (%+v)", errResp, errResp)
	}
}
