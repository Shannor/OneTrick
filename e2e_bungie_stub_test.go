package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"oneTrick/core/inventory"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	e2eCompProgressionHash = 3696598664
	e2eHunterClassHash     = 671679327
	e2eTitanClassHash      = 3655393761
	e2eWarlockClassHash    = 2271682572
	e2eHumanRaceHash       = 3887404748
	e2eFlawlessRecordHash  = 3369119720
	e2eKineticDamageHash   = 3373582085
	e2eMobilityStatHash    = 2996146975
	e2eRecoveryStatHash    = 1943323491
	e2eRangeStatHash       = 1240592695
	e2eSlideshotPerkHash   = 3161816588
	e2eRoseItemHash        = 882778888
	e2eHawkmoonItemHash    = 3856705927
	e2eMatadorItemHash     = 2563012876
	e2eCataphractItemHash  = 2512266603
	e2eNightstalkerHash    = 2453351420
	e2eStompeesItemHash    = 193869520
	e2eJavelin4RefHash     = 3705495232
	e2eControlModeHash     = 1164760493
)

type fakeBungieActivity struct {
	ActivityID     string
	ReferenceHash  uint32
	Mode           int32
	Period         time.Time
	Standing       int32
	Kills          float64
	Deaths         float64
	Assists        float64
	TeamID         int32
	FireteamID     float64
	WeaponRefHash  uint32
	WeaponKills    float64
	CharacterID    string
	CharacterClass string
	MembershipID   string
	MembershipType int32
	DisplayName    string
	DisplayCode    int16
}

type fakeBungieEquippedItem struct {
	InstanceID string
	ItemHash   uint32
	BucketHash uint32
}

type fakeBungieCharacterState struct {
	CharacterID    string
	ClassHash      uint32
	Light          int
	DateLastPlayed time.Time
	Equipped       []fakeBungieEquippedItem
}

type fakeBungieServer struct {
	server *httptest.Server

	equippedCharacterCalls atomic.Int64
	profileCalls           atomic.Int64
	itemCalls              atomic.Int64

	mu              sync.RWMutex
	validAuthCode   string
	validRefresh    string
	accessToken     string
	refreshToken    string
	bungieMemberID  string
	destinyMemberID string
	membershipType  int32
	displayName     string
	uniqueName      string
	characterID     string
	compPoints      int32
	compStepIndex   int32
	partyMembers    []string
	equipped        []fakeBungieEquippedItem
	characters      []fakeBungieCharacterState
	activities      []fakeBungieActivity
	searchResults   []map[string]any
	requests        map[string]int
	itemRequests    []string
}

func newFakeBungieServer() *fakeBungieServer {
	fb := &fakeBungieServer{
		requests:        make(map[string]int),
		validAuthCode:   "valid-oauth-code",
		validRefresh:    "valid-refresh-token",
		accessToken:     "e2e-access-token-1",
		refreshToken:    "e2e-refresh-token-1",
		bungieMemberID:  "90000010",
		destinyMemberID: "4611686018499000010",
		membershipType:  3,
		displayName:     "E2EAuthUser",
		uniqueName:      "E2EAuthUser#4242",
		characterID:     "2305843009900000010",
		compPoints:      5800,
		compStepIndex:   2,
		equipped: []fakeBungieEquippedItem{
			{InstanceID: "6917529000000001001", ItemHash: e2eRoseItemHash, BucketHash: uint32(inventory.Kinetic)},
			{InstanceID: "6917529000000001002", ItemHash: e2eMatadorItemHash, BucketHash: uint32(inventory.Energy)},
			{InstanceID: "6917529000000001003", ItemHash: e2eCataphractItemHash, BucketHash: uint32(inventory.Power)},
			{InstanceID: "6917529000000001004", ItemHash: e2eNightstalkerHash, BucketHash: uint32(inventory.SubClass)},
			{InstanceID: "6917529000000001005", ItemHash: e2eStompeesItemHash, BucketHash: uint32(inventory.LegArmor)},
		},
	}
	fb.server = httptest.NewServer(http.HandlerFunc(fb.handle))
	return fb
}

func (fb *fakeBungieServer) Close() {
	fb.server.Close()
}

func (fb *fakeBungieServer) URL() string {
	return fb.server.URL
}

func (fb *fakeBungieServer) TokenURL() string {
	return fb.server.URL + "/App/OAuth/Token"
}

func (fb *fakeBungieServer) setActivities(activities []fakeBungieActivity) {
	fb.mu.Lock()
	defer fb.mu.Unlock()
	fb.activities = append([]fakeBungieActivity(nil), activities...)
}

func (fb *fakeBungieServer) setPartyMembers(members []string) {
	fb.mu.Lock()
	defer fb.mu.Unlock()
	fb.partyMembers = append([]string(nil), members...)
}

func (fb *fakeBungieServer) setCompRank(points, stepIndex int32) {
	fb.mu.Lock()
	defer fb.mu.Unlock()
	fb.compPoints = points
	fb.compStepIndex = stepIndex
}

func (fb *fakeBungieServer) setCharacters(chars []fakeBungieCharacterState) {
	fb.mu.Lock()
	defer fb.mu.Unlock()
	cloned := make([]fakeBungieCharacterState, len(chars))
	for i, ch := range chars {
		cp := ch
		cp.Equipped = append([]fakeBungieEquippedItem(nil), ch.Equipped...)
		cloned[i] = cp
	}
	fb.characters = cloned
}

func (fb *fakeBungieServer) resetItemRequests() {
	fb.mu.Lock()
	fb.itemRequests = nil
	fb.mu.Unlock()
	fb.itemCalls.Store(0)
}

func (fb *fakeBungieServer) requestedItems() []string {
	fb.mu.RLock()
	defer fb.mu.RUnlock()
	return append([]string(nil), fb.itemRequests...)
}

func (fb *fakeBungieServer) setSearchResults(results []map[string]any) {
	fb.mu.Lock()
	defer fb.mu.Unlock()
	fb.searchResults = append([]map[string]any(nil), results...)
}

func (fb *fakeBungieServer) handle(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	fb.mu.Lock()
	fb.requests[path]++
	fb.mu.Unlock()
	switch {
	case r.Method == http.MethodPost && path == "/App/OAuth/Token":
		fb.handleOAuthToken(w, r)
	case r.Method == http.MethodGet && path == "/User/GetMembershipsForCurrentUser/":
		fb.handleMembershipsForCurrentUser(w, r)
	case r.Method == http.MethodPost && strings.HasPrefix(path, "/User/Search/GlobalName/"):
		fb.handleGlobalSearch(w, r)
	case r.Method == http.MethodGet && strings.Contains(path, "/Stats/Activities/"):
		fb.handleActivityHistory(w, r)
	case r.Method == http.MethodGet && strings.HasPrefix(path, "/Destiny2/Stats/PostGameCarnageReport/"):
		fb.handlePGCR(w, r)
	case r.Method == http.MethodGet && strings.Contains(path, "/Item/"):
		fb.itemCalls.Add(1)
		fb.handleGetItem(w, r)
	case r.Method == http.MethodGet && strings.Contains(path, "/Profile/") && strings.Contains(path, "/Character/"):
		fb.equippedCharacterCalls.Add(1)
		fb.handleGetCharacter(w, r)
	case r.Method == http.MethodGet && strings.Contains(path, "/Profile/"):
		fb.profileCalls.Add(1)
		fb.handleGetProfile(w, r)
	default:
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ErrorCode": 5,
			"Message":   "unexpected fake Bungie path: " + path,
		})
	}
}

func (fb *fakeBungieServer) handleOAuthToken(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	grantType := r.FormValue("grant_type")

	fb.mu.RLock()
	validCode := fb.validAuthCode
	validRefresh := fb.validRefresh
	accessTok := fb.accessToken
	refreshTok := fb.refreshToken
	memberID := fb.bungieMemberID
	fb.mu.RUnlock()

	w.Header().Set("Content-Type", "application/json")
	switch grantType {
	case "authorization_code":
		if r.FormValue("code") != validCode {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error":             "invalid_grant",
				"error_description": "Authorization code is invalid or expired",
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":       accessTok,
			"token_type":         "Bearer",
			"expires_in":         3600,
			"refresh_token":      refreshTok,
			"refresh_expires_in": 7776000,
			"membership_id":      memberID,
		})
	case "refresh_token":
		if r.FormValue("refresh_token") != validRefresh && r.FormValue("refresh_token") != refreshTok {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error":             "invalid_grant",
				"error_description": "Refresh token is invalid or expired",
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":       accessTok + "-refreshed",
			"token_type":         "Bearer",
			"expires_in":         3600,
			"refresh_token":      refreshTok + "-rotated",
			"refresh_expires_in": 7776000,
			"membership_id":      memberID,
		})
	default:
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error":             "unsupported_grant_type",
			"error_description": "Unsupported grant_type",
		})
	}
}

func (fb *fakeBungieServer) handleMembershipsForCurrentUser(w http.ResponseWriter, r *http.Request) {
	fb.mu.RLock()
	defer fb.mu.RUnlock()

	w.Header().Set("Content-Type", "application/json")
	if r.Header.Get("Authorization") == "" {
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(map[string]any{"ErrorCode": 99, "Message": "WebAuthRequired"})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ErrorCode": 1,
		"Response": map[string]any{
			"primaryMembershipId": fb.destinyMemberID,
			"bungieNetUser": map[string]any{
				"membershipId": fb.bungieMemberID,
				"displayName":  fb.displayName,
				"uniqueName":   fb.uniqueName,
			},
			"destinyMemberships": []map[string]any{
				{
					"membershipId":   fb.destinyMemberID,
					"membershipType": fb.membershipType,
					"displayName":    fb.displayName,
				},
			},
		},
	})
}

func (fb *fakeBungieServer) handleGetProfile(w http.ResponseWriter, r *http.Request) {
	fb.mu.RLock()
	defer fb.mu.RUnlock()

	equipItems := make([]map[string]any, 0, len(fb.equipped))
	for _, item := range fb.equipped {
		equipItems = append(equipItems, item.component())
	}

	party := make([]map[string]any, 0, len(fb.partyMembers))
	for _, memID := range fb.partyMembers {
		party = append(party, map[string]any{"membershipId": memID})
	}

	charactersData := map[string]any{
		fb.characterID: map[string]any{
			"characterId":          fb.characterID,
			"light":                2020,
			"classHash":            e2eHunterClassHash,
			"raceHash":             e2eHumanRaceHash,
			"titleRecordHash":      e2eFlawlessRecordHash,
			"dateLastPlayed":       time.Now().UTC().Format(time.RFC3339),
			"emblemPath":           "/common/destiny2_content/icons/e2e_hunter.jpg",
			"emblemBackgroundPath": "/common/destiny2_content/icons/e2e_hunter_bg.jpg",
			"emblemColor":          map[string]any{"red": 25, "green": 55, "blue": 120, "alpha": 255},
			"stats": map[string]any{
				fmt.Sprintf("%d", e2eMobilityStatHash): 100,
				fmt.Sprintf("%d", e2eRecoveryStatHash): 100,
			},
		},
	}
	equipmentData := map[string]any{
		fb.characterID: map[string]any{
			"items": equipItems,
		},
	}
	progressionsData := map[string]any{
		fb.characterID: map[string]any{
			"progressions": map[string]any{
				fmt.Sprintf("%d", e2eCompProgressionHash): map[string]any{
					"currentProgress": fb.compPoints,
					"stepIndex":       fb.compStepIndex,
				},
			},
		},
	}

	if len(fb.characters) > 0 {
		charactersData = make(map[string]any, len(fb.characters))
		equipmentData = make(map[string]any, len(fb.characters))
		progressionsData = make(map[string]any, len(fb.characters))
		for _, ch := range fb.characters {
			light := ch.Light
			if light == 0 {
				light = 2020
			}
			classHash := ch.ClassHash
			if classHash == 0 {
				classHash = e2eHunterClassHash
			}
			playedAt := ch.DateLastPlayed
			if playedAt.IsZero() {
				playedAt = time.Now().UTC()
			}
			charactersData[ch.CharacterID] = map[string]any{
				"characterId":          ch.CharacterID,
				"light":                light,
				"classHash":            classHash,
				"raceHash":             e2eHumanRaceHash,
				"titleRecordHash":      e2eFlawlessRecordHash,
				"dateLastPlayed":       playedAt.UTC().Format(time.RFC3339),
				"emblemPath":           "/common/destiny2_content/icons/e2e_hunter.jpg",
				"emblemBackgroundPath": "/common/destiny2_content/icons/e2e_hunter_bg.jpg",
				"emblemColor":          map[string]any{"red": 25, "green": 55, "blue": 120, "alpha": 255},
				"stats": map[string]any{
					fmt.Sprintf("%d", e2eMobilityStatHash): 100,
					fmt.Sprintf("%d", e2eRecoveryStatHash): 100,
				},
			}
			chEquip := equipItems
			if len(ch.Equipped) > 0 {
				chEquip = make([]map[string]any, 0, len(ch.Equipped))
				for _, item := range ch.Equipped {
					chEquip = append(chEquip, item.component())
				}
			}
			equipmentData[ch.CharacterID] = map[string]any{"items": chEquip}
			progressionsData[ch.CharacterID] = map[string]any{
				"progressions": map[string]any{
					fmt.Sprintf("%d", e2eCompProgressionHash): map[string]any{
						"currentProgress": fb.compPoints,
						"stepIndex":       fb.compStepIndex,
					},
				},
			}
		}
	}

	resp := map[string]any{
		"responseMintedTimestamp": time.Now().UTC().Format(time.RFC3339),
		"characters": map[string]any{
			"data": charactersData,
		},
		"characterEquipment": map[string]any{
			"data": equipmentData,
		},
		"characterProgressions": map[string]any{
			"data": progressionsData,
		},
		"profileTransitoryData": map[string]any{
			"data": map[string]any{
				"partyMembers": party,
			},
		},
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ErrorCode": 1,
		"Response":  resp,
	})
}

func (fb *fakeBungieServer) handleGetCharacter(w http.ResponseWriter, r *http.Request) {
	fb.mu.RLock()
	defer fb.mu.RUnlock()

	if !strings.HasSuffix(r.URL.Path, "/Character/"+fb.characterID+"/") {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	items := make([]map[string]any, 0, len(fb.equipped))
	perks := make(map[string]any, len(fb.equipped))
	for _, item := range fb.equipped {
		items = append(items, item.component())
		perks[item.InstanceID] = fakeEquippedItemPerks()
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ErrorCode": 1,
		"Response": map[string]any{
			"equipment": map[string]any{"data": map[string]any{"items": items}},
			"itemComponents": map[string]any{
				"perks": map[string]any{"data": perks},
			},
		},
	})
}

func (item fakeBungieEquippedItem) component() map[string]any {
	return map[string]any{
		"itemHash": item.ItemHash, "itemInstanceId": item.InstanceID, "bucketHash": item.BucketHash,
	}
}

func fakeEquippedItemPerks() map[string]any {
	return map[string]any{
		"perks": []map[string]any{
			{"perkHash": e2eSlideshotPerkHash, "iconPath": "/icons/slideshot.png", "isActive": true, "visible": true},
		},
	}
}

func (fb *fakeBungieServer) handleGetItem(w http.ResponseWriter, r *http.Request) {
	trimmed := strings.TrimSuffix(r.URL.Path, "/")
	parts := strings.Split(trimmed, "/")
	instID := parts[len(parts)-1]

	fb.mu.Lock()
	fb.itemRequests = append(fb.itemRequests, instID)
	var found fakeBungieEquippedItem
	ownerCharID := fb.characterID
	for _, ch := range fb.characters {
		for _, it := range ch.Equipped {
			if it.InstanceID == instID {
				found = it
				ownerCharID = ch.CharacterID
				break
			}
		}
		if found.InstanceID != "" {
			break
		}
	}
	if found.InstanceID == "" {
		for _, it := range fb.equipped {
			if it.InstanceID == instID {
				found = it
				break
			}
		}
	}
	fb.mu.Unlock()

	if found.InstanceID == "" {
		w.WriteHeader(http.StatusNotFound)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ErrorCode": 1,
		"Response": map[string]any{
			"characterId": ownerCharID,
			"item":        map[string]any{"data": found.component()},
			"instance": map[string]any{
				"data": map[string]any{
					"damageTypeHash": e2eKineticDamageHash,
					"primaryStat":    map[string]any{"value": 2020},
				},
			},
			"perks": map[string]any{"data": fakeEquippedItemPerks()},
			"sockets": map[string]any{
				"data": map[string]any{
					"sockets": []map[string]any{},
				},
			},
			"stats": map[string]any{
				"data": map[string]any{
					"stats": map[string]any{
						fmt.Sprintf("%d", e2eRangeStatHash): map[string]any{
							"statHash": e2eRangeStatHash,
							"value":    78,
						},
					},
				},
			},
		},
	})
}

func (fb *fakeBungieServer) handleGlobalSearch(w http.ResponseWriter, _ *http.Request) {
	fb.mu.RLock()
	defer fb.mu.RUnlock()

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ErrorCode": 1,
		"Response": map[string]any{
			"searchResults": fb.searchResults,
			"page":          0,
			"hasMore":       false,
		},
	})
}

func (fb *fakeBungieServer) handleActivityHistory(w http.ResponseWriter, r *http.Request) {
	fb.mu.RLock()
	defer fb.mu.RUnlock()

	var requestedCharID string
	if _, after, ok := strings.Cut(r.URL.Path, "/Character/"); ok {
		requestedCharID, _, _ = strings.Cut(after, "/")
	}

	acts := make([]map[string]any, 0, len(fb.activities))
	for _, a := range fb.activities {
		if requestedCharID != "" && a.CharacterID != "" && a.CharacterID != requestedCharID {
			continue
		}
		acts = append(acts, map[string]any{
			"period": a.Period.UTC().Format(time.RFC3339),
			"activityDetails": map[string]any{
				"referenceId":          a.ReferenceHash,
				"directorActivityHash": a.ReferenceHash,
				"instanceId":           a.ActivityID,
				"mode":                 a.Mode,
				"modes":                []int32{5, a.Mode},
				"isPrivate":            false,
			},
			"values": map[string]any{
				"kills":             statJSON(a.Kills, fmt.Sprintf("%.0f", a.Kills)),
				"deaths":            statJSON(a.Deaths, fmt.Sprintf("%.0f", a.Deaths)),
				"assists":           statJSON(a.Assists, fmt.Sprintf("%.0f", a.Assists)),
				"standing":          statJSON(float64(a.Standing), standingText(float64(a.Standing))),
				"team":              statJSON(float64(a.TeamID), "Alpha"),
				"timePlayedSeconds": statJSON(480, "8m 0s"),
			},
		})
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ErrorCode": 1,
		"Response": map[string]any{
			"activities": acts,
		},
	})
}

func (fb *fakeBungieServer) handlePGCR(w http.ResponseWriter, r *http.Request) {
	fb.mu.RLock()
	defer fb.mu.RUnlock()

	trimmed := strings.TrimSuffix(r.URL.Path, "/")
	parts := strings.Split(trimmed, "/")
	actID := parts[len(parts)-1]

	var act *fakeBungieActivity
	for i := range fb.activities {
		if fb.activities[i].ActivityID == actID {
			act = &fb.activities[i]
			break
		}
	}
	if act == nil {
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{"ErrorCode": 1653, "Message": "PGCR not found"})
		return
	}

	kd := act.Kills
	kda := act.Kills + act.Assists/2
	if act.Deaths > 0 {
		kd = act.Kills / act.Deaths
		kda = (act.Kills + act.Assists/2) / act.Deaths
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ErrorCode": 1,
		"Response": map[string]any{
			"period": act.Period.UTC().Format(time.RFC3339),
			"activityDetails": map[string]any{
				"referenceId":          act.ReferenceHash,
				"directorActivityHash": act.ReferenceHash,
				"instanceId":           act.ActivityID,
				"mode":                 act.Mode,
				"modes":                []int32{5, act.Mode},
				"isPrivate":            false,
			},
			"teams": []map[string]any{
				{
					"teamId":   act.TeamID,
					"teamName": "Alpha",
					"standing": statJSON(float64(act.Standing), standingText(float64(act.Standing))),
					"score":    statJSON(150, "150"),
				},
			},
			"entries": []map[string]any{
				{
					"characterId": act.CharacterID,
					"standing":    act.Standing,
					"player": map[string]any{
						"characterClass": act.CharacterClass,
						"lightLevel":     2020,
						"destinyUserInfo": map[string]any{
							"membershipId":                act.MembershipID,
							"membershipType":              act.MembershipType,
							"bungieGlobalDisplayName":     act.DisplayName,
							"bungieGlobalDisplayNameCode": act.DisplayCode,
						},
					},
					"values": map[string]any{
						"kills":              statJSON(act.Kills, fmt.Sprintf("%.0f", act.Kills)),
						"deaths":             statJSON(act.Deaths, fmt.Sprintf("%.0f", act.Deaths)),
						"assists":            statJSON(act.Assists, fmt.Sprintf("%.0f", act.Assists)),
						"killsDeathsRatio":   statJSON(kd, fmt.Sprintf("%.2f", kd)),
						"killsDeathsAssists": statJSON(kda, fmt.Sprintf("%.2f", kda)),
						"standing":           statJSON(float64(act.Standing), standingText(float64(act.Standing))),
						"team":               statJSON(float64(act.TeamID), "Alpha"),
						"fireteamId":         statJSON(act.FireteamID, fmt.Sprintf("%.0f", act.FireteamID)),
						"timePlayedSeconds":  statJSON(480, "8m 0s"),
						"completed":          statJSON(1, "Yes"),
						"score":              statJSON(24, "24"),
					},
					"extended": map[string]any{
						"weapons": []map[string]any{
							{
								"referenceId": act.WeaponRefHash,
								"values": map[string]any{
									"uniqueWeaponKills":          statJSON(act.WeaponKills, fmt.Sprintf("%.0f", act.WeaponKills)),
									"uniqueWeaponPrecisionKills": statJSON(act.WeaponKills/2, fmt.Sprintf("%.0f", act.WeaponKills/2)),
								},
							},
						},
					},
				},
			},
		},
	})
}

func statJSON(val float64, disp string) map[string]any {
	return map[string]any{
		"basic": map[string]any{
			"value":        val,
			"displayValue": disp,
		},
	}
}

func standingText(standing float64) string {
	if standing == 0 {
		return "Victory"
	}
	return "Defeat"
}

func (e *e2eEnv) seedManifest() {
	e.t.Helper()

	mustSet := func(col, docID string, data map[string]any) {
		e.t.Helper()
		if err := e.setDocument(col, docID, data); err != nil {
			e.t.Fatalf("seed manifest %s/%s: %v", col, docID, err)
		}
	}

	for _, cls := range []struct {
		hash      int64
		classType int
		name      string
	}{
		{e2eHunterClassHash, 1, "Hunter"},
		{e2eTitanClassHash, 0, "Titan"},
		{e2eWarlockClassHash, 2, "Warlock"},
	} {
		mustSet("d2Classes", fmt.Sprintf("%d", cls.hash), map[string]any{
			"hash":      cls.hash,
			"classType": cls.classType,
			"displayProperties": map[string]any{
				"name":    cls.name,
				"hasIcon": false,
			},
		})
	}

	mustSet("d2Races", fmt.Sprintf("%d", e2eHumanRaceHash), map[string]any{
		"hash":     float64(e2eHumanRaceHash),
		"raceType": 0,
		"displayProperties": map[string]any{
			"name":    "Human",
			"hasIcon": false,
		},
	})

	mustSet("d2RecordDefinitions", fmt.Sprintf("%d", e2eFlawlessRecordHash), map[string]any{
		"hash": e2eFlawlessRecordHash,
		"displayProperties": map[string]any{
			"name":    "Flawless",
			"hasIcon": false,
		},
		"titleInfo": map[string]any{
			"hasTitle": true,
			"titlesByGender": map[string]any{
				"male":   "Flawless",
				"female": "Flawless",
			},
		},
	})

	mustSet("d2DamageTypes", fmt.Sprintf("%d", e2eKineticDamageHash), map[string]any{
		"hash": e2eKineticDamageHash,
		"displayProperties": map[string]any{
			"name":    "Kinetic",
			"icon":    "/icons/kinetic.png",
			"hasIcon": true,
		},
		"enumValue": 1,
	})

	for _, st := range []struct {
		hash int64
		name string
	}{
		{e2eMobilityStatHash, "Mobility"},
		{e2eRecoveryStatHash, "Recovery"},
		{e2eRangeStatHash, "Range"},
	} {
		mustSet("d2StatDefinitions", fmt.Sprintf("%d", st.hash), map[string]any{
			"hash": st.hash,
			"displayProperties": map[string]any{
				"name":    st.name,
				"hasIcon": false,
			},
		})
	}

	mustSet("d2SandboxPerks", fmt.Sprintf("%d", e2eSlideshotPerkHash), map[string]any{
		"hash":          e2eSlideshotPerkHash,
		"isDisplayable": true,
		"displayProperties": map[string]any{
			"name":        "Slideshot",
			"description": "Sliding partially reloads this weapon's magazine.",
			"icon":        "/icons/slideshot.png",
			"hasIcon":     true,
		},
	})

	for _, item := range []struct {
		hash       int64
		name       string
		bucketHash int64
		typeName   string
		tierName   string
		tierType   int
	}{
		{e2eRoseItemHash, "Rose", inventory.Kinetic, "Hand Cannon", "Legendary", 5},
		{e2eHawkmoonItemHash, "Hawkmoon", inventory.Kinetic, "Hand Cannon", "Exotic", 6},
		{e2eMatadorItemHash, "Matador 64", inventory.Energy, "Shotgun", "Legendary", 5},
		{e2eCataphractItemHash, "Cataphract GL3", inventory.Power, "Grenade Launcher", "Legendary", 5},
		{e2eNightstalkerHash, "Nightstalker", inventory.SubClass, "Void Subclass", "Common", 2},
		{e2eStompeesItemHash, "St0mp-EE5", inventory.LegArmor, "Leg Armor", "Exotic", 6},
	} {
		mustSet("d2ItemDefinitions", fmt.Sprintf("%d", item.hash), map[string]any{
			"hash": item.hash,
			"displayProperties": map[string]any{
				"name":    item.name,
				"icon":    fmt.Sprintf("/icons/%d.png", item.hash),
				"hasIcon": true,
			},
			"inventory": map[string]any{
				"bucketTypeHash": item.bucketHash,
				"tierTypeName":   item.tierName,
				"tierType":       item.tierType,
			},
			"itemTypeDisplayName":        item.typeName,
			"itemTypeAndTierDisplayName": fmt.Sprintf("%s %s", item.tierName, item.typeName),
		})
	}

	mustSet("d2Activities", fmt.Sprintf("%d", e2eJavelin4RefHash), map[string]any{
		"hash":                   e2eJavelin4RefHash,
		"pgcrImage":              "/img/javelin4.jpg",
		"directActivityModeHash": e2eControlModeHash,
		"directActivityModeType": 10,
		"activityModeHashes":     []int64{e2eControlModeHash},
		"isPvP":                  true,
		"displayProperties": map[string]any{
			"name":        "Javelin-4",
			"description": "Io Crucible Arena",
			"hasIcon":     false,
		},
	})

	mustSet("d2ActivityModes", fmt.Sprintf("%d", e2eControlModeHash), map[string]any{
		"hash":         e2eControlModeHash,
		"modeType":     10,
		"friendlyName": "Control",
		"isTeamBased":  true,
		"displayProperties": map[string]any{
			"name":    "Control",
			"hasIcon": false,
		},
	})

	mustSet("d2ProgressionDefinitions", fmt.Sprintf("%d", e2eCompProgressionHash), map[string]any{
		"hash": e2eCompProgressionHash,
		"displayProperties": map[string]any{
			"name":    "Competitive Division",
			"hasIcon": false,
		},
		"steps": []map[string]any{
			{"stepName": "Unranked", "progressTotal": 1, "icon": "/icons/unranked.png"},
			{"stepName": "Gold I", "progressTotal": 5000, "icon": "/icons/gold1.png"},
			{"stepName": "Platinum III", "progressTotal": 1000, "icon": "/icons/plat3.png"},
		},
	})
}
