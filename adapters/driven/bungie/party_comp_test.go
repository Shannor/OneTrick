package bungie

import (
	"context"
	"errors"
	"net/http"
	"oneTrick/clients/bungie"
	"oneTrick/core/domain"
	"slices"
	"testing"
	"time"
)

type fakeProfileBungieClient struct {
	bungie.ClientWithResponsesInterface
	resp               *bungie.Destiny2GetProfileResponse
	err                error
	capturedMemType    int32
	capturedMemID      int64
	capturedComponents []int32
}

func (f *fakeProfileBungieClient) Destiny2GetProfileWithResponse(
	_ context.Context,
	membershipType int32,
	destinyMembershipID int64,
	params *bungie.Destiny2GetProfileParams,
	_ ...bungie.RequestEditorFn,
) (*bungie.Destiny2GetProfileResponse, error) {
	f.capturedMemType = membershipType
	f.capturedMemID = destinyMembershipID
	if params != nil && params.Components != nil {
		f.capturedComponents = slices.Clone(*params.Components)
	}
	return f.resp, f.err
}

type fakeProgressionManifest struct {
	def   domain.ProgressionManifest
	found bool
	err   error
}

func (f fakeProgressionManifest) GetProgression(_ context.Context, _ int64) (domain.ProgressionManifest, bool, error) {
	return f.def, f.found, f.err
}

func testCompProgressionManifest() domain.ProgressionManifest {
	return domain.ProgressionManifest{
		Hash: compProgressionHashInt64,
		Name: "Competitive Division",
		Steps: []domain.ProgressionStep{
			{StepName: "Unranked", ProgressTotal: 1, Icon: "/icons/unranked.png"},
			{StepName: "Copper III", ProgressTotal: 399, Icon: "/icons/copper3.png"},
			{StepName: "Copper II", ProgressTotal: 300, Icon: "/icons/copper2.png"},
			{StepName: "Copper I", ProgressTotal: 300, Icon: "/icons/copper1.png"},
			{StepName: "PROMOTION", ProgressTotal: 1, Icon: ""},
			{StepName: "RELEGATION", ProgressTotal: 1, Icon: ""},
			{StepName: "Bronze III", ProgressTotal: 498, Icon: "/icons/bronze3.png"},
			{StepName: "Bronze II", ProgressTotal: 500, Icon: "/icons/bronze2.png"},
			{StepName: "Bronze I", ProgressTotal: 500, Icon: "/icons/bronze1.png"},
			{StepName: "PROMOTION", ProgressTotal: 1, Icon: ""},
			{StepName: "RELEGATION", ProgressTotal: 1, Icon: ""},
			{StepName: "Silver III", ProgressTotal: 498, Icon: "/icons/silver3.png"},
			{StepName: "Silver II", ProgressTotal: 500, Icon: "/icons/silver2.png"},
			{StepName: "Silver I", ProgressTotal: 500, Icon: "/icons/silver1.png"},
			{StepName: "PROMOTION", ProgressTotal: 1, Icon: ""},
			{StepName: "RELEGATION", ProgressTotal: 1, Icon: ""},
			{StepName: "Gold III", ProgressTotal: 498, Icon: "/icons/gold3.png"},
			{StepName: "Gold II", ProgressTotal: 500, Icon: "/icons/gold2.png"},
			{StepName: "Gold I", ProgressTotal: 500, Icon: "/icons/gold1.png"},
			{StepName: "PROMOTION", ProgressTotal: 1, Icon: ""},
			{StepName: "RELEGATION", ProgressTotal: 1, Icon: ""},
			{StepName: "Platinum III", ProgressTotal: 498, Icon: "/icons/plat3.png"},
			{StepName: "Platinum II", ProgressTotal: 500, Icon: "/icons/plat2.png"},
			{StepName: "Platinum I", ProgressTotal: 500, Icon: "/icons/plat1.png"},
		},
	}
}

type fakeFireteamManifest struct {
	fakeProgressionManifest
	classes    map[int64]domain.ClassManifest
	races      map[int64]domain.RaceManifest
	records    map[int64]domain.RecordManifest
	classesErr error
}

func (f fakeFireteamManifest) GetClasses(_ context.Context) (map[int64]domain.ClassManifest, error) {
	if f.classesErr != nil {
		return nil, f.classesErr
	}
	return f.classes, nil
}

func (f fakeFireteamManifest) GetRaces(_ context.Context) (map[int64]domain.RaceManifest, error) {
	return f.races, nil
}

func (f fakeFireteamManifest) GetRecord(_ context.Context, hash int64) (domain.RecordManifest, bool, error) {
	rec, ok := f.records[hash]
	return rec, ok, nil
}

func testFireteamManifest() fakeFireteamManifest {
	return fakeFireteamManifest{
		fakeProgressionManifest: fakeProgressionManifest{def: testCompProgressionManifest(), found: true},
		classes: map[int64]domain.ClassManifest{
			671679327:  {Hash: 671679327, Name: "Hunter"},
			3655393761: {Hash: 3655393761, Name: "Titan"},
			2271682572: {Hash: 2271682572, Name: "Warlock"},
		},
		races: map[int64]domain.RaceManifest{
			3887404748: {Hash: 3887404748, Name: "Human"},
		},
	}
}

func TestPartyGateway(t *testing.T) {
	older := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	newer := time.Date(2026, 6, 1, 12, 30, 0, 0, time.UTC)

	t.Run("extracts party membership IDs, currentCharacterId, and hydrated characters in one [1000, 200] call", func(t *testing.T) {
		cli := &fakeProfileBungieClient{
			resp: &bungie.Destiny2GetProfileResponse{
				HTTPResponse: &http.Response{StatusCode: http.StatusOK},
				JSON200: &bungie.DestinyProfileResponse{
					ErrorCode: new(int32(1)),
					Response: &bungie.DestinyResponsesDestinyProfileResponse{
						ProfileTransitoryData: &bungie.SingleComponentResponseOfDestinyProfileTransitoryComponent{
							Data: &bungie.DestinyComponentsProfilesDestinyProfileTransitoryComponent{
								PartyMembers: &[]bungie.PartyMember{
									{MembershipId: new("m-1"), DisplayName: new("One")},
									{MembershipId: new("m-2"), DisplayName: new("Two")},
								},
							},
						},
						Characters: &bungie.DictionaryComponentResponseOfint64AndDestinyCharacterComponent{
							Data: &map[string]bungie.CharacterComponent{
								"char-old": {
									CharacterId:    new("char-old"),
									Light:          new(int32(2020)),
									ClassHash:      new(uint32(671679327)),
									RaceHash:       new(uint32(3887404748)),
									DateLastPlayed: new(older),
								},
								"char-active": {
									CharacterId:    new("char-active"),
									Light:          new(int32(2010)),
									ClassHash:      new(uint32(2271682572)),
									RaceHash:       new(uint32(3887404748)),
									DateLastPlayed: new(newer),
								},
							},
						},
					},
				},
			},
		}

		gw := NewPartyGateway(cli, testFireteamManifest())
		snap, err := gw.GetParty(t.Context(), 9001, 3)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !slices.Equal(cli.capturedComponents, []int32{componentTransitory, componentCharacters}) {
			t.Fatalf("expected components [1000, 200], got %v", cli.capturedComponents)
		}
		if !slices.Equal(snap.MembershipIDs, []string{"m-1", "m-2"}) {
			t.Fatalf("unexpected party IDs: %+v", snap.MembershipIDs)
		}
		if len(snap.PartyMembers) != 2 || snap.PartyMembers[0].MembershipID != "m-1" || snap.PartyMembers[0].DisplayName != "One" ||
			snap.PartyMembers[1].MembershipID != "m-2" || snap.PartyMembers[1].DisplayName != "Two" {
			t.Fatalf("unexpected party members: %+v", snap.PartyMembers)
		}
		if snap.CurrentCharacterID != "char-active" {
			t.Fatalf("expected CurrentCharacterID=char-active (max dateLastPlayed), got %q", snap.CurrentCharacterID)
		}
		if len(snap.Characters) != 2 || snap.Characters[0].ID != "char-old" || snap.Characters[1].Class != "Warlock" {
			t.Fatalf("unexpected hydrated characters: %+v", snap.Characters)
		}
	})

	t.Run("maps 503, Retry-After header, ThrottleSeconds, and ErrorCode 1665 to domain sentinels", func(t *testing.T) {
		downGW := NewPartyGateway(&fakeProfileBungieClient{
			resp: &bungie.Destiny2GetProfileResponse{
				HTTPResponse: &http.Response{
					StatusCode: http.StatusServiceUnavailable,
					Header:     http.Header{"Retry-After": []string{"22"}},
				},
			},
		}, nil)
		_, err := downGW.GetParty(t.Context(), 9001, 3)
		if !errors.Is(err, domain.ErrDestinyUnavailable) {
			t.Fatalf("expected ErrDestinyUnavailable, got %v", err)
		}
		if secs, ok := domain.RetryAfterSeconds(err); !ok || secs != 22 {
			t.Fatalf("expected RetryAfterSeconds=22 from header, got (%d, %v)", secs, ok)
		}

		privGW := NewPartyGateway(&fakeProfileBungieClient{
			resp: &bungie.Destiny2GetProfileResponse{
				HTTPResponse: &http.Response{StatusCode: http.StatusOK},
				JSON200: &bungie.DestinyProfileResponse{
					ErrorCode: new(int32(bungieErrorCodePrivacyRestriction)),
				},
			},
		}, nil)
		if _, err := privGW.GetParty(t.Context(), 9001, 3); !errors.Is(err, domain.ErrPrivateProfile) {
			t.Fatalf("expected ErrPrivateProfile, got %v", err)
		}
	})

	t.Run("ResolveCurrentCharacter requests [200] when includeCompRank is false", func(t *testing.T) {
		cli := &fakeProfileBungieClient{
			resp: &bungie.Destiny2GetProfileResponse{
				HTTPResponse: &http.Response{StatusCode: http.StatusOK},
				JSON200: &bungie.DestinyProfileResponse{
					ErrorCode: new(int32(1)),
					Response: &bungie.DestinyResponsesDestinyProfileResponse{
						Characters: &bungie.DictionaryComponentResponseOfint64AndDestinyCharacterComponent{
							Data: &map[string]bungie.CharacterComponent{
								"char-1": {
									CharacterId:    new("char-1"),
									Light:          new(int32(2020)),
									ClassHash:      new(uint32(671679327)),
									RaceHash:       new(uint32(3887404748)),
									DateLastPlayed: new(older),
								},
								"char-2": {
									CharacterId:    new("char-2"),
									Light:          new(int32(2005)),
									ClassHash:      new(uint32(3655393761)),
									RaceHash:       new(uint32(3887404748)),
									DateLastPlayed: new(newer),
								},
							},
						},
					},
				},
			},
		}

		gw := NewPartyGateway(cli, testFireteamManifest())
		got, err := gw.ResolveCurrentCharacter(t.Context(), 9001, 3, false)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !slices.Equal(cli.capturedComponents, []int32{componentCharacters}) {
			t.Fatalf("expected components [200], got %v", cli.capturedComponents)
		}
		if got.CurrentCharacterID != "char-2" || got.HasCompRank || len(got.Characters) != 2 {
			t.Fatalf("unexpected LiveCharacterProfile: %+v", got)
		}
	})

	t.Run("ResolveCurrentCharacter requests [200, 202, 1100] and extracts comp rank in one call when includeCompRank is true", func(t *testing.T) {
		cli := &fakeProfileBungieClient{
			resp: &bungie.Destiny2GetProfileResponse{
				HTTPResponse: &http.Response{StatusCode: http.StatusOK},
				JSON200: &bungie.DestinyProfileResponse{
					ErrorCode: new(int32(1)),
					Response: &bungie.DestinyResponsesDestinyProfileResponse{
						Characters: &bungie.DictionaryComponentResponseOfint64AndDestinyCharacterComponent{
							Data: &map[string]bungie.CharacterComponent{
								"char-1": {
									CharacterId:    new("char-1"),
									Light:          new(int32(2020)),
									ClassHash:      new(uint32(671679327)),
									RaceHash:       new(uint32(3887404748)),
									DateLastPlayed: new(older),
								},
								"char-2": {
									CharacterId:    new("char-2"),
									Light:          new(int32(2005)),
									ClassHash:      new(uint32(3655393761)),
									RaceHash:       new(uint32(3887404748)),
									DateLastPlayed: new(newer),
								},
							},
						},
						CharacterProgressions: &bungie.DictionaryComponentResponseOfint64AndDestinyCharacterProgressionComponent{
							Data: &map[string]bungie.DestinyEntitiesCharactersDestinyCharacterProgressionComponent{
								"char-2": {
									Progressions: &map[string]bungie.DestinyDestinyProgression{
										compProgressionHash: {
											CurrentProgress: new(int32(5800)),
											StepIndex:       new(int32(21)),
										},
									},
								},
							},
						},
					},
				},
			},
		}

		gw := NewPartyGateway(cli, testFireteamManifest())
		got, err := gw.ResolveCurrentCharacter(t.Context(), 9001, 3, true)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !slices.Equal(cli.capturedComponents, []int32{componentCharacters, componentCharacterProgressions, componentMetrics}) {
			t.Fatalf("expected components [200, 202, 1100], got %v", cli.capturedComponents)
		}
		if got.CurrentCharacterID != "char-2" || !got.HasCompRank || got.CompRank.Points != 5800 || got.CompRank.DivisionName != "Platinum III" {
			t.Fatalf("unexpected LiveCharacterProfile with comp rank: %+v", got)
		}
	})

	t.Run("ResolveCurrentCharacter returns ErrDestinyUnavailable when dateLastPlayed cannot be resolved", func(t *testing.T) {
		cli := &fakeProfileBungieClient{
			resp: &bungie.Destiny2GetProfileResponse{
				HTTPResponse: &http.Response{StatusCode: http.StatusOK},
				JSON200: &bungie.DestinyProfileResponse{
					ErrorCode: new(int32(1)),
					Response: &bungie.DestinyResponsesDestinyProfileResponse{
						Characters: &bungie.DictionaryComponentResponseOfint64AndDestinyCharacterComponent{
							Data: &map[string]bungie.CharacterComponent{
								"char-1": {CharacterId: new("char-1")},
							},
						},
					},
				},
			},
		}

		gw := NewPartyGateway(cli, nil)
		if _, err := gw.ResolveCurrentCharacter(t.Context(), 9001, 3, false); !errors.Is(err, domain.ErrDestinyUnavailable) {
			t.Fatalf("expected ErrDestinyUnavailable when dateLastPlayed missing, got %v", err)
		}
	})
}

func TestCompRankGateway(t *testing.T) {
	manifest := fakeProgressionManifest{def: testCompProgressionManifest(), found: true}

	t.Run("uses CharacterProgressions primary source when available", func(t *testing.T) {
		cli := &fakeProfileBungieClient{
			resp: &bungie.Destiny2GetProfileResponse{
				HTTPResponse: &http.Response{StatusCode: http.StatusOK},
				JSON200: &bungie.DestinyProfileResponse{
					Response: &bungie.DestinyResponsesDestinyProfileResponse{
						CharacterProgressions: &bungie.DictionaryComponentResponseOfint64AndDestinyCharacterProgressionComponent{
							Data: &map[string]bungie.DestinyEntitiesCharactersDestinyCharacterProgressionComponent{
								"char-1": {
									Progressions: &map[string]bungie.DestinyDestinyProgression{
										compProgressionHash: {
											CurrentProgress: new(int32(5800)),
											StepIndex:       new(int32(21)),
										},
									},
								},
							},
						},
					},
				},
			},
		}

		gw := NewCompRankGateway(cli, manifest)
		snap, ok, err := gw.GetCompetitiveRank(context.Background(), 12345, 3, "char-1")
		if err != nil || !ok {
			t.Fatalf("expected ok=true err=nil, got ok=%v err=%v", ok, err)
		}
		if !slices.Equal(cli.capturedComponents, []int32{componentCharacterProgressions, componentMetrics}) {
			t.Fatalf("expected components [202, 1100], got %v", cli.capturedComponents)
		}
		if snap.Points != 5800 || snap.DivisionName != "Platinum III" || snap.Icon != "/icons/plat3.png" || snap.StepIndex == nil || *snap.StepIndex != 21 {
			t.Fatalf("unexpected snapshot: %+v", snap)
		}
	})

	t.Run("falls back to Metrics component 1100 when CharacterProgressions omitted for privacy", func(t *testing.T) {
		cli := &fakeProfileBungieClient{
			resp: &bungie.Destiny2GetProfileResponse{
				HTTPResponse: &http.Response{StatusCode: http.StatusOK},
				JSON200: &bungie.DestinyProfileResponse{
					Response: &bungie.DestinyResponsesDestinyProfileResponse{
						CharacterProgressions: &bungie.DictionaryComponentResponseOfint64AndDestinyCharacterProgressionComponent{
							Privacy: new(int32(2)),
							Data:    nil,
						},
						Metrics: &bungie.SingleComponentResponseOfDestinyMetricsComponent{
							Data: &bungie.DestinyComponentsMetricsDestinyMetricsComponent{
								Metrics: &map[string]bungie.DestinyComponentsMetricsDestinyMetricComponent{
									compMetricHash: {
										ObjectiveProgress: &bungie.DestinyQuestsDestinyObjectiveProgress{
											Progress: new(int32(4500)),
										},
									},
								},
							},
						},
					},
				},
			},
		}

		gw := NewCompRankGateway(cli, manifest)
		snap, ok, err := gw.GetCompetitiveRank(context.Background(), 12345, 3, "char-1")
		if err != nil || !ok {
			t.Fatalf("expected metrics fallback ok=true, got ok=%v err=%v", ok, err)
		}
		if snap.Points != 4500 || snap.DivisionName != "Gold II" || snap.StepIndex != nil {
			t.Fatalf("unexpected metrics fallback snapshot: %+v", snap)
		}
	})

	t.Run("returns ok=false without error when neither progression nor metric exists", func(t *testing.T) {
		cli := &fakeProfileBungieClient{
			resp: &bungie.Destiny2GetProfileResponse{
				HTTPResponse: &http.Response{StatusCode: http.StatusOK},
				JSON200: &bungie.DestinyProfileResponse{
					Response: &bungie.DestinyResponsesDestinyProfileResponse{},
				},
			},
		}
		gw := NewCompRankGateway(cli, manifest)
		_, ok, err := gw.GetCompetitiveRank(context.Background(), 12345, 3, "char-1")
		if err != nil || ok {
			t.Fatalf("expected (zero, false, nil), got ok=%v err=%v", ok, err)
		}
	})

	t.Run("maps 503 and ErrorCode 1665 to domain sentinels", func(t *testing.T) {
		downGW := NewCompRankGateway(&fakeProfileBungieClient{
			resp: &bungie.Destiny2GetProfileResponse{
				HTTPResponse: &http.Response{StatusCode: http.StatusServiceUnavailable},
			},
		}, manifest)
		if _, _, err := downGW.GetCompetitiveRank(context.Background(), 123, 3, "char-1"); !errors.Is(err, domain.ErrDestinyUnavailable) {
			t.Fatalf("expected ErrDestinyUnavailable, got %v", err)
		}

		privGW := NewCompRankGateway(&fakeProfileBungieClient{
			resp: &bungie.Destiny2GetProfileResponse{
				HTTPResponse: &http.Response{StatusCode: http.StatusOK},
				JSON200: &bungie.DestinyProfileResponse{
					ErrorCode: new(int32(bungieErrorCodePrivacyRestriction)),
				},
			},
		}, manifest)
		if _, _, err := privGW.GetCompetitiveRank(context.Background(), 123, 3, "char-1"); !errors.Is(err, domain.ErrPrivateProfile) {
			t.Fatalf("expected ErrPrivateProfile, got %v", err)
		}
	})
}
