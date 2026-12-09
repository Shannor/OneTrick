package main

import (
	"fmt"
	bungiedriven "oneTrick/adapters/driven/bungie"
	firestoredriven "oneTrick/adapters/driven/firestore"
	"oneTrick/core/domain"
	"oneTrick/core/gamemode"
	"oneTrick/core/inventory"
	"strconv"
	"strings"
	"time"
)

const (
	guardianID = "preview-smoke-user"
	regularID  = "preview-regular"
	veteranID  = "preview-veteran"

	guardianHunter = "2305843009000000001"
	regularHunter  = "2305843009000000011"
	regularWarlock = "2305843009000000012"
	veteranHunter  = "2305843009000000021"
	veteranWarlock = "2305843009000000022"
	veteranTitan   = "2305843009000000023"

	matchInterval = 8 * time.Minute
)

var fixtureDate = time.Date(2026, time.December, 8, 12, 0, 0, 0, time.UTC)

type fixturePlayer struct {
	user      domain.User
	character domain.Character
	loadout   domain.CharacterSnapshot
}

type sessionPlayer struct {
	player fixturePlayer
	id     string
}

type matchSeries struct {
	name     string
	mode     string
	activity string
	maps     []string
	daysAgo  int
	count    int
	offset   int64
	players  []sessionPlayer
}

// Public map artwork from the Destiny 2 manifest.
var mapImages = map[string]string{
	"The Burnout":  "pvp_the_burnout.jpg",
	"Javelin-4":    "crucible_shaft.jpg",
	"Endless Vale": "crucible_grove.jpg",
}

var activityIcons = map[string]string{
	gamemode.Trials:      "DestinyActivityDefinition_b843fe750dcb70115d677e5bc1b7070c.png",
	gamemode.QuickPlay:   "47ef0cd932668fe44f23e8b1b659458f.png",
	gamemode.Competitive: "843744b6902d8672635e3232984cbe29.png",
	gamemode.IronBanner:  "0ee91b79ba1366243832cf810afc3b75.jpg",
}

func buildFixtures() (firestoredriven.PreviewFixtures, error) {
	guardian := user(guardianID, "Preview Guardian", bungiedriven.PreviewGuardianMembershipID, 0, []domain.Character{
		character(guardianHunter, "Hunter", "", 200, nil),
	})
	hunterStats := stats(92, 81, 70, 65, 48, 35)
	warlockStats := stats(80, 76, 98, 54, 63, 32)
	titanStats := stats(96, 92, 63, 48, 38, 71)
	regular := user(regularID, "Preview Regular", bungiedriven.PreviewRegularMembershipID, 23, []domain.Character{
		character(regularHunter, "Hunter", "", 420, stats(62, 53, 44, 35, 30, 24)),
		character(regularWarlock, "Warlock", "", 410, stats(49, 47, 67, 35, 32, 20)),
	})
	veteran := user(veteranID, "Preview Veteran", bungiedriven.PreviewVeteranMembershipID, 365, []domain.Character{
		character(veteranHunter, "Hunter", "Glorious", 550, hunterStats),
		character(veteranWarlock, "Warlock", "Iron Lord", 545, warlockStats),
		character(veteranTitan, "Titan", "Conqueror", 540, titanStats),
	})

	players := []fixturePlayer{
		player(regular, 0, "preview-regular-hunter-loadout", "First Crucible Loadout", hawkmoon, hunterSubclass, hunterArmor),
		player(regular, 1, "preview-regular-warlock-loadout", "Dawnblade Kit", ace, warlockSubclass, warlockArmor),
		player(veteran, 0, "preview-veteran-hunter-hawkmoon", "Hawkmoon Nightstalker", hawkmoon, hunterSubclass, hunterArmor),
		player(veteran, 0, "preview-veteran-hunter-ace", "Ace Nightstalker", ace, hunterSubclass, hunterArmor),
		player(veteran, 1, "preview-veteran-warlock-loadout", "Dawnblade Skirmisher", hawkmoon, warlockSubclass, warlockArmor),
		player(veteran, 2, "preview-veteran-titan-loadout", "Sentinel Anchor", ace, titanSubclass, titanArmor),
	}
	for i, p := range players {
		hash, err := p.loadout.Loadout.Hash()
		if err != nil {
			return firestoredriven.PreviewFixtures{}, fmt.Errorf("hash %s: %w", p.loadout.ID, err)
		}
		players[i].loadout.Hash = hash
	}

	regularHunterLoadout, regularWarlockLoadout := players[0], players[1]
	veteranHawkmoon, veteranAce := players[2], players[3]
	veteranWarlockLoadout, veteranTitanLoadout := players[4], players[5]
	// Seed enough games for the default Loadouts and character home filters.
	series := []matchSeries{
		{"First Crucible Night", gamemode.QuickPlay, "Control", []string{"Javelin-4", "The Burnout"}, 8, 10, 100, []sessionPlayer{
			{regularHunterLoadout, "preview-regular-first-session"},
		}},
		{"Trials Fireteam", gamemode.Trials, "Trials of Osiris", []string{"The Burnout"}, 2, 10, 200, []sessionPlayer{
			{veteranHawkmoon, "preview-veteran-trials"},
			{regularWarlockLoadout, "preview-regular-trials"},
		}},
		{"Competitive Climb", gamemode.Competitive, "Collision", []string{"Endless Vale", "Javelin-4"}, 5, 7, 300, []sessionPlayer{
			{veteranAce, "preview-veteran-competitive"},
		}},
		{"Hunter Control Night", gamemode.QuickPlay, "Control", []string{"Javelin-4", "Endless Vale", "The Burnout"}, 9, 6, 400, []sessionPlayer{
			{veteranHawkmoon, "preview-veteran-control"},
		}},
		{"Hunter Iron Banner", gamemode.IronBanner, "Iron Banner", []string{"The Burnout", "Endless Vale"}, 15, 6, 500, []sessionPlayer{
			{veteranAce, "preview-veteran-iron-banner"},
		}},
		{"Warlock Control Night", gamemode.QuickPlay, "Control", []string{"Endless Vale", "Javelin-4"}, 4, 10, 600, []sessionPlayer{
			{veteranWarlockLoadout, "preview-veteran-warlock-control"},
		}},
		{"Titan Iron Banner", gamemode.IronBanner, "Iron Banner", []string{"The Burnout", "Javelin-4"}, 6, 10, 700, []sessionPlayer{
			{veteranTitanLoadout, "preview-veteran-titan-iron-banner"},
		}},
	}
	fixtures := firestoredriven.PreviewFixtures{
		Users:     []domain.User{guardian, regular, veteran},
		Snapshots: make([]domain.CharacterSnapshot, 0, len(players)),
	}
	for _, p := range players {
		fixtures.Snapshots = append(fixtures.Snapshots, p.loadout)
	}
	for _, group := range series {
		matches, sessions, histories := buildSeries(group)
		for _, match := range matches {
			fixtures.Reports = append(fixtures.Reports, buildReport(group, match))
		}
		fixtures.Aggregates = append(fixtures.Aggregates, matches...)
		fixtures.Sessions = append(fixtures.Sessions, sessions...)
		fixtures.Histories = append(fixtures.Histories, histories...)
	}
	return fixtures, nil
}

func user(id, name string, membership int64, daysAgo int, characters []domain.Character) domain.User {
	membershipID := strconv.FormatInt(membership, 10)
	uniqueName := name + "#0000"
	return domain.User{
		ID: id, MemberID: membershipID, PrimaryMembershipID: membershipID,
		DisplayName: name, DisplayNameLower: strings.ToLower(name),
		UniqueName: uniqueName, UniqueNameLower: strings.ToLower(uniqueName),
		Memberships: []domain.Membership{{ID: membershipID, Type: bungiedriven.PreviewMembershipType, DisplayName: name}},
		CreatedAt:   fixtureDate.AddDate(0, 0, -daysAgo), LastUpdatedCharacters: fixtureDate,
		CharacterIDs: domain.CharacterIDsFrom(characters), Characters: characters,
	}
}

func character(id, class, title string, light int64, values map[string]domain.ClassStat) domain.Character {
	emblem := emblems[class]
	return domain.Character{
		ID: id, Class: class, Race: "Human", CurrentTitle: title, Light: light,
		EmblemURL: bungieIcons + emblem.icon, EmblemBackgroundURL: bungieIcons + emblem.background,
		EmblemColor: domain.Color{Red: 48, Green: 55, Blue: 72, Alpha: 255},
		Stats:       values,
	}
}

func stats(health, melee, grenade, super, class, weapons int32) map[string]domain.ClassStat {
	return map[string]domain.ClassStat{
		"Health":  {Name: "Health", Value: health},
		"Melee":   {Name: "Melee", Value: melee},
		"Grenade": {Name: "Grenade", Value: grenade},
		"Super":   {Name: "Super", Value: super},
		"Class":   {Name: "Class", Value: class},
		"Weapons": {Name: "Weapons", Value: weapons},
	}
}

func player(u domain.User, characterIndex int, snapshotID, name string, primary, subclass item, armor [5]item) fixturePlayer {
	c := u.Characters[characterIndex]
	savedAt := fixtureDate.AddDate(0, 0, -20)
	return fixturePlayer{user: u, character: c, loadout: domain.CharacterSnapshot{
		ID: snapshotID, Name: name, UserID: u.ID, CharacterID: c.ID,
		CreatedAt: savedAt, UpdatedAt: fixtureDate,
		Loadout: loadoutFor(c, primary, subclass, armor), Stats: c.Stats,
	}}
}

func buildSeries(series matchSeries) ([]domain.Aggregate, []domain.Session, []domain.HistoryEntry) {
	start := fixtureDate.AddDate(0, 0, -series.daysAgo)
	matches := make([]domain.Aggregate, 0, series.count)
	matchIDs := make([]string, 0, series.count)
	for i := range series.count {
		match := buildMatch(series, i, start.Add(time.Duration(i+1)*matchInterval))
		matches = append(matches, match)
		matchIDs = append(matchIDs, match.ID)
	}

	lastMatch := matches[len(matches)-1]
	completedAt := lastMatch.CreatedAt.Add(matchInterval)
	sessions := make([]domain.Session, 0, len(series.players))
	histories := make([]domain.HistoryEntry, 0, len(series.players))
	for _, entry := range series.players {
		p := entry.player
		actor := domain.AuditField{ID: p.user.ID, Username: p.user.DisplayName}
		session := domain.Session{
			ID: entry.id, UserID: p.user.ID, CharacterID: p.character.ID,
			Name: series.name, Description: "A recorded " + series.activity + " session for preview testing.", Status: domain.SessionStatusComplete,
			StartedAt: start, CompletedAt: new(completedAt), StartedBy: new(actor), CompletedBy: new(actor),
			AggregateIDs: matchIDs, LastSeenActivityID: lastMatch.ActivityID, LastSeenTimestamp: new(lastMatch.CreatedAt),
		}
		summary := domain.PrepareSessionSummary(session, matches).Build(domain.SessionSummaryLookups{})
		session.Summary = new(summary)
		if series.mode == gamemode.Competitive {
			session.CompTracking = &domain.CompTracking{
				Enabled: true, PointDelta: new(195),
				Start: &domain.CompRankSnapshot{Points: 5210, DivisionName: "Gold I", RecordedAt: new(start)},
				End:   &domain.CompRankSnapshot{Points: 5405, DivisionName: "Platinum III", RecordedAt: new(completedAt)},
			}
		}
		sessions = append(sessions, session)
		histories = append(histories, domain.HistoryEntry{
			ID: entry.id, UserID: p.user.ID, CharacterID: p.character.ID,
			ParentID: p.loadout.ID, Timestamp: start, Meta: p.loadout.Loadout.HistoryMeta(),
		})
	}
	return matches, sessions, histories
}

func buildMatch(series matchSeries, index int, playedAt time.Time) domain.Aggregate {
	instanceID := strconv.FormatInt(900000000000+series.offset+int64(index), 10)
	location := series.maps[index%len(series.maps)]
	agg := domain.Aggregate{
		ID: "preview-match-" + instanceID, ActivityID: instanceID, CreatedAt: playedAt,
		ActivityDetails: domain.ActivityInfo{
			InstanceID: instanceID, Period: playedAt, Activity: series.activity, Mode: series.activity,
			EstimatedGameMode: series.mode, Location: location, HasIsPrivate: true,
			ImageURL:     "https://www.bungie.net/img/destiny_content/pgcr/" + mapImages[location],
			ActivityIcon: bungieIcons + activityIcons[series.mode],
		},
		SnapshotLinks: make(map[string]domain.SnapshotLink, len(series.players)),
		Performance:   make(map[string]domain.Performance, len(series.players)),
	}
	for slot, entry := range series.players {
		p := entry.player
		agg.SnapshotLinks[p.character.ID] = domain.SnapshotLink{
			CharacterID: p.character.ID, UserID: p.user.ID, DisplayName: p.user.DisplayName,
			CharacterClass: p.character.Class, EmblemURL: p.character.EmblemURL,
			SessionID: entry.id, SnapshotID: p.loadout.ID, OriginalSnapshotID: p.loadout.ID,
			ConfidenceLevel: domain.ConfidenceHigh, ConfidenceSource: domain.ConfidenceSourceSystem, CreatedAt: playedAt,
		}
		agg.Performance[p.character.ID] = performance(p.loadout.Loadout, index, slot, len(series.players) > 1)
	}
	agg.SessionIDs, agg.SnapshotIDs, agg.CharacterIDs = agg.MembershipIDsFromLinks()
	return agg
}

func performance(loadout domain.Loadout, index, slot int, shared bool) domain.Performance {
	kills, deaths, assists := 9+index*2-slot*3, 6+index%4+slot, 3+index%3+slot
	standing := 0
	if index%3 == 1 {
		standing = 1
	}
	stats := domain.PlayerStats{
		Kills: stat(kills), Deaths: stat(deaths), Assists: stat(assists),
		KD: ratioStat(float64(kills) / float64(deaths)), KDA: ratioStat((float64(kills) + float64(assists)/2) / float64(deaths)),
		Standing: stat(standing), Team: stat(0), TimePlayed: stat(410 + index*5),
	}
	if shared {
		stats.FireteamID = stat(1)
	}
	weapon := loadout[inventory.KineticKey]
	base := weapon.Details.BaseInfo
	const weaponKills = "uniqueWeaponKills"
	const precisionKills = "uniqueWeaponPrecisionKills"
	return domain.Performance{
		PlayerStats: stats,
		Weapons: map[string]domain.WeaponMetrics{
			strconv.FormatInt(weapon.ItemHash, 10): {
				ReferenceID: weapon.ItemHash, BucketHash: inventory.Kinetic, ItemTypeDisplayName: base.ItemTypeDisplayName,
				Display: domain.WeaponDisplay{Name: base.Name, Icon: base.Icon, HasIcon: true}, HasDisplay: true,
				Stats: map[string]domain.UniqueStatValue{
					weaponKills:    {Name: weaponKills, Basic: stat(kills * 2 / 3)},
					precisionKills: {Name: precisionKills, Basic: stat(kills / 2)},
				},
			},
		},
	}
}

func stat(value int) domain.StatValuePair {
	return domain.StatValuePair{Present: true, Value: float64(value), DisplayValue: strconv.Itoa(value)}
}

func ratioStat(value float64) domain.StatValuePair {
	return domain.StatValuePair{Present: true, Value: value, DisplayValue: strconv.FormatFloat(value, 'f', 2, 64)}
}
