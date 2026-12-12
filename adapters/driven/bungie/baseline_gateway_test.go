package bungie

import (
	"context"
	"net/http"
	"net/http/httptest"
	"oneTrick/core/baseline"
	"oneTrick/core/domain"
	"testing"
)

type baselineManifestStub struct{}

func (baselineManifestStub) GetActivitiesByIDs(context.Context, []int64) (map[int64]domain.ActivityManifest, error) {
	return map[int64]domain.ActivityManifest{
		100: {Name: "Javelin-4"},
		200: {Name: "Mixed playlist", MaxParty: 3, MaxPlayers: 6},
	}, nil
}

func TestBaselineGatewayReadsInlineHistoryAndWeapons(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if token := r.Header.Get("Authorization"); token != "Bearer test-token" {
			t.Errorf("Bungie authorization header=%q", token)
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/Destiny2/3/Account/1/Character/2/Stats/Activities/":
			q := r.URL.Query()
			if q.Get("mode") != "5" || q.Get("count") != "50" || q.Get("page") != "0" {
				t.Errorf("unexpected history query: %v", q)
			}
			_, _ = w.Write([]byte(`{"ErrorCode":1,"Response":{"activities":[
				{"period":"2026-12-08T12:00:00Z","activityDetails":{"instanceId":"123","referenceId":100,"directorActivityHash":200,"mode":12},"values":{
				 "kills":{"basic":{"value":15}},"deaths":{"basic":{"value":4}},"assists":{"basic":{"value":3}},"timePlayedSeconds":{"basic":{"value":500}},"standing":{"basic":{"value":0}}}},
				{"period":"2026-12-07T12:00:00Z","activityDetails":{"instanceId":"124","referenceId":102,"mode":48},"values":{"kills":{"basic":{"value":0}},"deaths":{"basic":{"value":0}},"assists":{"basic":{"value":0}}}},
				{"period":"2026-12-06T14:00:00Z","activityDetails":{"instanceId":"126","referenceId":102,"mode":12},"values":{"standing":{"basic":{"value":0}}}},
				{"period":"2026-12-06T12:00:00Z","activityDetails":{"instanceId":"125","referenceId":102,"mode":12,"isPrivate":true}}
			]}}`))
		case "/Destiny2/3/Account/1/Character/2/Stats/":
			q := r.URL.Query()
			if q.Get("modes") != "5" || q.Get("groups") != "2" || q.Get("periodType") != "2" {
				t.Errorf("unexpected weapon stats query: %v", q)
			}
			_, _ = w.Write([]byte(`{"ErrorCode":1,"Response":{
				"allPvP":{"allTime":{
					"weaponKillsHandCannon":{"basic":{"value":120}},
					"weaponKillsPrecisionKillsHandCannon":{"basic":{"value":0.625}},
					"weaponKillsSuper":{"basic":{"value":20}}
				}},
				"allPvE":{"allTime":{"weaponKillsHandCannon":{"basic":{"value":9000}}}}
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
	matches, err := gateway.CrucibleHistory(ctx, target, baseline.MatchLimit)
	if err != nil || len(matches) != 2 {
		t.Fatalf("unexpected history: %+v, %v", matches, err)
	}
	first, second := matches[0], matches[1]
	if first.TeamSize != 3 || first.MapName != "Javelin-4" || first.MapHash != 100 ||
		first.Kills != 15 || first.Deaths != 4 || first.Assists != 3 || first.SecondsPlayed != 500 || first.Outcome != baseline.Win {
		t.Fatalf("unexpected inline match: %+v", first)
	}
	if second.Outcome != baseline.Unknown || second.TeamSize != 0 || second.MapHash != 102 {
		t.Fatalf("unexpected match with missing metadata: %+v", second)
	}

	weapons, err := gateway.WeaponHistory(ctx, target)
	if err != nil || len(weapons) != 1 || weapons[0].Kills != 120 || !weapons[0].HasPrecisionRate || weapons[0].PrecisionRate != 0.625 ||
		weapons[0].Name != "Hand Cannon" {
		t.Fatalf("unexpected weapon history: %+v, %v", weapons, err)
	}
}
