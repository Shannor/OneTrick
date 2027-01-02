package httpadapter

import (
	"errors"
	"oneTrick/api"
	"oneTrick/core/activity"
	"oneTrick/core/domain"
	"testing"
	"time"
)

func TestToAPIActivityResponse(t *testing.T) {
	now := time.Date(2026, 11, 25, 20, 0, 0, 0, time.UTC)
	report := activity.MatchReport{
		Activity: activity.ActivityInfo{
			ReferenceID:       100,
			ActivityHash:      200,
			InstanceID:        "999",
			Location:          "Javelin-4",
			Activity:          "Control",
			Mode:              "Control",
			EstimatedGameMode: "quickplay",
			Period:            now,
			HasIsPrivate:      true,
			IsPrivate:         false,
		},
		Teams: []activity.Team{
			{ID: "16", Standing: "Victory", Score: "150", TeamName: "Alpha"},
		},
		Participants: []activity.Participant{
			{
				CharacterID:     "char-1",
				MembershipID:    "mem-1",
				MembershipType:  3,
				DisplayName:     "Weegee",
				DisplayNameCode: "1234",
				CharacterClass:  "Hunter",
				LightLevel:      2020,
				EmblemIconURL:   "https://www.bungie.net/img/e1.png",
				TeamID:          "16",
				Standing:        0,
				Score:           activity.StatValuePair{Value: 25, DisplayValue: "25", Present: true},
				Completed:       true,
				FireteamID:      "ft-1",
				UserID:          "u-1",
				SessionID:       "ses-1",
				SnapshotID:      "snap-1",
				ConfidenceLevel: activity.ConfidenceHigh,
				Performance: activity.Performance{
					PlayerStats: activity.PlayerStats{
						Kills: activity.StatValuePair{Value: 20, DisplayValue: "20", Present: true},
					},
					Weapons: map[string]activity.WeaponMetrics{
						"1001": {
							ReferenceID:         1001,
							HasDisplay:          true,
							Display:             activity.WeaponDisplay{Name: "Rose", Description: "Legendary Hand Cannon", Icon: "https://www.bungie.net/img/rose.png", HasIcon: true},
							BucketHash:          1498876634,
							ItemTypeDisplayName: "Hand Cannon",
							Properties: &activity.ItemProperties{
								BaseInfo: activity.BaseItemInfo{
									Name:     "Rose",
									ItemHash: 1001,
									State:    new(domain.ItemStateMasterwork | domain.ItemStateEnhanced),
									GearTier: new(int32(4)),
								},
							},
						},
					},
				},
			},
			{
				CharacterID:    "char-untracked",
				MembershipID:   "mem-2",
				MembershipType: 1,
				DisplayName:    "Opponent",
				CharacterClass: "Titan",
				LightLevel:     2000,
				Standing:       1,
				Completed:      false,
			},
		},
		Snapshots: map[string]activity.CharacterSnapshot{},
		Users: map[string]activity.User{
			"char-1": {ID: "u-1", DisplayName: "Weegee"},
		},
	}

	resp := ToAPIActivityResponse(report)
	if resp.Snapshots == nil || resp.Users == nil || resp.Teams == nil || resp.Participants == nil {
		t.Fatal("expected non-nil required collections on GetActivity200JSONResponse")
	}
	if len(resp.Participants) != 2 {
		t.Fatalf("expected 2 participants, got %d", len(resp.Participants))
	}
	p0 := resp.Participants[0]
	if p0.UserID == nil || *p0.UserID != "u-1" || p0.SnapshotID == nil || *p0.SnapshotID != "snap-1" || p0.ConfidenceLevel == nil || *p0.ConfidenceLevel != api.HighConfidenceLevel {
		t.Fatalf("unexpected mapped participant 0: %+v", p0)
	}
	rose := p0.Performance.Weapons["1001"]
	if rose.BucketHash == nil || *rose.BucketHash != 1498876634 || rose.ItemTypeDisplayName == nil || *rose.ItemTypeDisplayName != "Hand Cannon" {
		t.Fatalf("unexpected mapped weapon metadata: %+v", rose)
	}
	if rose.ItemProperties == nil ||
		rose.ItemProperties.BaseInfo.State == nil || *rose.ItemProperties.BaseInfo.State != (domain.ItemStateMasterwork|domain.ItemStateEnhanced) ||
		rose.ItemProperties.BaseInfo.IsMasterwork == nil || !*rose.ItemProperties.BaseInfo.IsMasterwork ||
		rose.ItemProperties.BaseInfo.IsEnhanced == nil || !*rose.ItemProperties.BaseInfo.IsEnhanced ||
		rose.ItemProperties.BaseInfo.IsCrafted == nil || *rose.ItemProperties.BaseInfo.IsCrafted ||
		rose.ItemProperties.BaseInfo.GearTier == nil || *rose.ItemProperties.BaseInfo.GearTier != 4 {
		t.Fatalf("unexpected mapped weapon BaseInfo item state/gearTier: %+v", rose.ItemProperties)
	}

	p1 := resp.Participants[1]
	if p1.UserID != nil || p1.SessionID != nil || p1.SnapshotID != nil || p1.ConfidenceLevel != nil || p1.TeamID != nil || p1.FireteamID != nil || p1.DisplayNameCode != nil {
		t.Fatalf("expected optional fields nil on untracked participant, got %+v", p1)
	}
}

func TestToAPIActivityError(t *testing.T) {
	if _, ok := ToAPIActivityError(activity.ErrInvalidActivityID).(api.GetActivity400JSONResponse); !ok {
		t.Fatalf("expected 400 response for ErrInvalidActivityID")
	}
	if _, ok := ToAPIActivityError(activity.ErrActivityNotFound).(api.GetActivity404JSONResponse); !ok {
		t.Fatalf("expected 404 response for ErrActivityNotFound")
	}
	res500, ok := ToAPIActivityError(activity.ErrDestinyUnavailable).(api.GetActivity500JSONResponse)
	if !ok || res500.Status != api.ErrDestinyServerDown {
		t.Fatalf("expected 500 with ErrDestinyServerDown, got %#v", res500)
	}
	resGeneric, ok := ToAPIActivityError(errors.New("boom")).(api.GetActivity500JSONResponse)
	if !ok || resGeneric.Status != api.ErrInternalSystemDown {
		t.Fatalf("expected 500 with ErrInternalSystemDown, got %#v", resGeneric)
	}
}

func TestGetActivitiesConverters(t *testing.T) {
	t.Run("ToActivityHistoryQuery maps modes and passes through unknown values", func(t *testing.T) {
		qDefault := ToActivityHistoryQuery(api.GetActivitiesRequestObject{
			Params: api.GetActivitiesParams{
				XUserID:       "user-1",
				XMembershipID: "123",
				CharacterID:   "456",
				Count:         20,
				Page:          1,
			},
		})
		if qDefault.UserID != "user-1" || qDefault.MembershipID != "123" || qDefault.CharacterID != "456" ||
			qDefault.Mode != "" || qDefault.Count != 20 || qDefault.Page != 1 {
			t.Fatalf("unexpected default query: %+v", qDefault)
		}

		for apiMode, want := range map[api.ActivityMode]activity.ActivityQueryMode{
			api.AllPvP:      "allPvP",
			api.Competitive: "competitive",
			api.Quickplay:   "quickplay",
			api.IronBanner:  "ironBanner",
			"custom":        "custom",
		} {
			mode := apiMode
			q := ToActivityHistoryQuery(api.GetActivitiesRequestObject{
				Params: api.GetActivitiesParams{Mode: &mode},
			})
			if q.Mode != want {
				t.Fatalf("mode %q: expected %q, got %q", apiMode, want, q.Mode)
			}
		}
	})

	t.Run("ToAPIActivitiesResponse maps history and preserves order", func(t *testing.T) {
		now := time.Date(2026, 11, 28, 19, 0, 0, 0, time.UTC)
		resp := ToAPIActivitiesResponse([]activity.ActivityInfo{
			{InstanceID: "act-1", Location: "Javelin-4", Mode: "Control", EstimatedGameMode: "quickplay", Period: now, HasIsPrivate: true},
			{InstanceID: "act-2", Location: "Burnout"},
		})
		if len(resp) != 2 {
			t.Fatalf("expected 2 activities, got %d", len(resp))
		}
		if resp[0].Activity.InstanceID != "act-1" || resp[0].Activity.EstimatedGameMode == nil || *resp[0].Activity.EstimatedGameMode != api.GameModeQuickPlay {
			t.Fatalf("unexpected first activity: %+v", resp[0].Activity)
		}
		if resp[1].Activity.InstanceID != "act-2" || resp[1].Activity.Location != "Burnout" {
			t.Fatalf("unexpected second activity: %+v", resp[1].Activity)
		}
	})

	t.Run("ToAPIActivitiesError maps domain sentinels to 400, 403, 404, 503, and 500", func(t *testing.T) {
		if _, ok := ToAPIActivitiesError(activity.ErrInvalidQuery).(api.GetActivities400JSONResponse); !ok {
			t.Fatalf("expected 400 for ErrInvalidQuery")
		}
		res403, ok := ToAPIActivitiesError(activity.ErrPrivateProfile).(api.GetActivities403JSONResponse)
		if !ok || res403.Status != api.ErrUnknownError {
			t.Fatalf("expected 403 with ErrUnknownError for ErrPrivateProfile, got %#v", res403)
		}
		if _, ok := ToAPIActivitiesError(activity.ErrUserNotFound).(api.GetActivities404JSONResponse); !ok {
			t.Fatalf("expected 404 for ErrUserNotFound")
		}
		res503, ok := ToAPIActivitiesError(activity.ErrDestinyUnavailable).(api.GetActivities503JSONResponse)
		if !ok || res503.Status != api.ErrDestinyServerDown {
			t.Fatalf("expected 503 with ErrDestinyServerDown, got %#v", res503)
		}
		resThrottled, ok := ToAPIActivitiesError(activity.ErrBungieThrottled).(api.GetActivities503JSONResponse)
		if !ok || resThrottled.Status != api.ErrDestinyServerDown {
			t.Fatalf("expected 503 with ErrDestinyServerDown for ErrBungieThrottled, got %#v", resThrottled)
		}
		res500, ok := ToAPIActivitiesError(errors.New("boom")).(api.GetActivities500JSONResponse)
		if !ok || res500.Status != api.ErrInternalSystemDown {
			t.Fatalf("expected 500 with ErrInternalSystemDown, got %#v", res500)
		}
	})
}
