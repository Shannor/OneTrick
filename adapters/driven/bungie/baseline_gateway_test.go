package bungie

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"oneTrick/core/baseline"
	"oneTrick/core/domain"
	"slices"
	"strings"
	"testing"
)

type baselineManifestStub struct{}

func (baselineManifestStub) GetActivitiesByIDs(context.Context, []int64) (map[int64]domain.ActivityManifest, error) {
	return map[int64]domain.ActivityManifest{
		100: {Name: "Javelin-4"},
		200: {Name: "Mixed playlist", MaxParty: 3, MaxPlayers: 6},
	}, nil
}

func (baselineManifestStub) GetItemsByIDs(context.Context, []int64) (map[int64]domain.ItemManifest, error) {
	return map[int64]domain.ItemManifest{
		300: {Name: "Rose", IconURL: "/rose.png", ItemTypeDisplayName: "Hand Cannon", TierType: 5},
		400: {Name: "Nightstalker", IconURL: "/void.png"},
	}, nil
}

func (baselineManifestStub) GetProgression(context.Context, int64) (domain.ProgressionManifest, bool, error) {
	return domain.ProgressionManifest{Steps: []domain.ProgressionStep{
		{StepName: "Gold III", ProgressTotal: 4000},
		{StepName: "Gold II", ProgressTotal: 500},
	}}, true, nil
}

func TestBaselineGatewayReadsInlineHistoryWeaponsAndProfile(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if token := r.Header.Get("Authorization"); token != "Bearer test-token" {
			t.Errorf("Bungie authorization header=%q", token)
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/Destiny2/3/Account/1/Character/2/Stats/Activities/":
			q := r.URL.Query()
			if q.Get("mode") != "5" || q.Get("count") != "250" || q.Get("page") != "1" {
				t.Errorf("unexpected history query: %v", q)
			}
			_, _ = w.Write([]byte(`{"ErrorCode":1,"Response":{"activities":[
				{"period":"2026-12-08T12:00:00Z","activityDetails":{"instanceId":"123","referenceId":100,"directorActivityHash":200,"mode":12},"values":{
				 "kills":{"basic":{"value":15}},"deaths":{"basic":{"value":4}},"assists":{"basic":{"value":3}},"timePlayedSeconds":{"basic":{"value":500}},"standing":{"basic":{"value":0}}}},
				{"period":"2026-12-07T12:00:00Z","activityDetails":{"instanceId":"124","referenceId":102,"mode":48},"values":{"standing":{"basic":{}}}},
				{"period":"2026-12-06T12:00:00Z","activityDetails":{"instanceId":"125","referenceId":102,"mode":12,"isPrivate":true}}
			]}}`))
		case "/Destiny2/3/Account/1/Character/2/Stats/UniqueWeapons/":
			_, _ = w.Write([]byte(`{"ErrorCode":1,"Response":{"weapons":[
				{"referenceId":300,"values":{"uniqueWeaponKills":{"basic":{"value":120}},"uniqueWeaponPrecisionKills":{"basic":{"value":75}}}}
			]}}`))
		case "/Destiny2/3/Profile/1/":
			for _, component := range []string{"200", "202", "205", "1100"} {
				if !slices.Contains(strings.Split(r.URL.Query().Get("components"), ","), component) &&
					!slices.Contains(r.URL.Query()["components"], component) {
					t.Errorf("profile did not request component %s: %v", component, r.URL.Query())
				}
			}
			_, _ = w.Write([]byte(`{"ErrorCode":1,"Response":{
				"characters":{"data":{"2":{"characterId":"2"}}},
				"characterEquipment":{"data":{"2":{"items":[{"itemHash":300,"bucketHash":1498876634},{"itemHash":400,"bucketHash":3284755031}]}}},
				"characterProgressions":{"data":{"2":{"progressions":{"3696598664":{"currentProgress":3500,"stepIndex":0}}}}}
			}}`))
		default:
			t.Errorf("unexpected Bungie request %s", r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	client, err := NewClient("test-key", server.Client(), WithBaseURL(server.URL))
	if err != nil {
		t.Fatal(err)
	}
	gateway := NewBaselineGateway(client, baselineManifestStub{})
	ctx := WithAuthCredentials(t.Context(), AuthCredentials{AccessToken: "test-token"})
	target := baseline.Character{MembershipID: 1, MembershipType: 3, ID: 2}
	page, err := gateway.CrucibleHistory(ctx, target, 250, 1)
	if err != nil || page.Count != 3 || len(page.Matches) != 2 || page.Oldest.Day() != 6 {
		t.Fatalf("unexpected page: %+v, %v", page, err)
	}
	first, second := page.Matches[0], page.Matches[1]
	if first.TeamSize != 3 || first.MapName != "Javelin-4" || first.MapHash != 100 ||
		first.Kills != 15 || first.Deaths != 4 || first.Assists != 3 || first.SecondsPlayed != 500 || first.Outcome != baseline.Win {
		t.Fatalf("unexpected inline match: %+v", first)
	}
	if second.Outcome != baseline.Unknown || second.TeamSize != 0 || second.MapHash != 102 {
		t.Fatalf("unexpected match with missing metadata: %+v", second)
	}

	weapons, err := gateway.WeaponHistory(ctx, target)
	if err != nil || len(weapons) != 1 || weapons[0].Kills != 120 || weapons[0].PrecisionKills != 75 ||
		weapons[0].Item.WeaponType != "Hand Cannon" || weapons[0].Item.TierType != 5 || weapons[0].Item.IconURL != "https://www.bungie.net/rose.png" {
		t.Fatalf("unexpected weapon history: %+v, %v", weapons, err)
	}
	profile, err := gateway.BaselineProfile(ctx, target)
	if err != nil || !profile.HasCompRank || profile.CompRank.Points != 3500 || profile.NextRankPoints != 4000 ||
		profile.NextRankDivision != "Gold II" || len(profile.EquippedWeapons) != 1 || profile.Subclass.Name != "Nightstalker" {
		t.Fatalf("unexpected profile: %+v, %v", profile, err)
	}

	target.ID = 3
	if _, err := gateway.BaselineProfile(ctx, target); !errors.Is(err, baseline.ErrNotFound) {
		t.Fatalf("nonexistent character returned %v", err)
	}
}
