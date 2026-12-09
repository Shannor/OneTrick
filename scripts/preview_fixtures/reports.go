package main

import (
	"maps"
	bungiedriven "oneTrick/adapters/driven/bungie"
	"oneTrick/core/activity"
	"oneTrick/core/domain"
	"oneTrick/core/gamemode"
	"slices"
	"strconv"
)

type guest struct {
	characterID  string
	membershipID int64
	name         string
	class        string
	kills        int
}

var allies = []guest{
	{"2305843009000000031", 4611686019000000031, "Copper Signal", "Titan", 11},
	{"2305843009000000032", 4611686019000000032, "North Relay", "Hunter", 9},
	{"2305843009000000033", 4611686019000000033, "Low Orbit", "Warlock", 8},
	{"2305843009000000034", 4611686019000000034, "Solar Dial", "Warlock", 10},
	{"2305843009000000035", 4611686019000000035, "Ash Circuit", "Titan", 12},
}

var opponents = []guest{
	{"2305843009000000041", 4611686019000000041, "Blue Meridian", "Warlock", 12},
	{"2305843009000000042", 4611686019000000042, "Stone Arc", "Titan", 9},
	{"2305843009000000043", 4611686019000000043, "Dusk Pilot", "Hunter", 14},
	{"2305843009000000044", 4611686019000000044, "Tidal Gate", "Titan", 8},
	{"2305843009000000045", 4611686019000000045, "Faint Comet", "Hunter", 11},
	{"2305843009000000046", 4611686019000000046, "Long Echo", "Warlock", 10},
}

func buildReport(series matchSeries, match domain.Aggregate) activity.CarnageReport {
	firstPlayer := series.players[0].player
	won := match.Performance[firstPlayer.character.ID].PlayerStats.IsWin()
	teamSize, winningScore, losingScore := 6, "150", "128"
	switch series.mode {
	case gamemode.Trials:
		teamSize, winningScore, losingScore = 3, "5", "3"
	case gamemode.Competitive:
		teamSize, winningScore, losingScore = 3, "100", "76"
	}
	teams := []activity.Team{
		{ID: "0", TeamName: "Alpha", Score: winningScore, Standing: "Victory"},
		{ID: "1", TeamName: "Bravo", Score: losingScore, Standing: "Defeat"},
	}
	if !won {
		teams[0].Standing, teams[1].Standing = teams[1].Standing, teams[0].Standing
		teams[0].Score, teams[1].Score = teams[1].Score, teams[0].Score
	}

	entries := make([]activity.CarnageEntry, 0, 2*teamSize)
	for _, slot := range series.players {
		p := slot.player
		perf := match.Performance[p.character.ID]
		weapons := make([]activity.CarnageWeapon, 0, len(perf.Weapons))
		for _, key := range slices.Sorted(maps.Keys(perf.Weapons)) {
			weapon := perf.Weapons[key]
			weapons = append(weapons, activity.CarnageWeapon{ReferenceID: weapon.ReferenceID, Stats: weapon.Stats})
		}
		entries = append(entries, activity.CarnageEntry{
			MembershipID: p.user.PrimaryMembershipID, MembershipType: int32(p.user.PrimaryMembershipType()),
			CharacterID: p.character.ID, DisplayName: p.user.DisplayName, CharacterClass: p.character.Class,
			LightLevel: int32(p.character.Light), EmblemIconURL: p.character.EmblemURL,
			Score: perf.PlayerStats.Kills, PlayerStats: perf.PlayerStats, Weapons: weapons,
		})
	}
	allyStanding := match.Performance[firstPlayer.character.ID].PlayerStats.Standing.IntValue()
	for _, player := range allies[:teamSize-len(series.players)] {
		entries = append(entries, player.entry(0, allyStanding))
	}
	for _, player := range opponents[:teamSize] {
		entries = append(entries, player.entry(1, 1-allyStanding))
	}

	return activity.CarnageReport{
		ActivityDetails: activity.CarnageActivityDetails{InstanceID: match.ActivityID},
		Teams:           teams, Entries: entries,
	}
}

func (g guest) entry(team, standing int) activity.CarnageEntry {
	const deaths, assists = 9, 4
	return activity.CarnageEntry{
		MembershipID: strconv.FormatInt(g.membershipID, 10), MembershipType: int32(bungiedriven.PreviewMembershipType),
		CharacterID: g.characterID, DisplayName: g.name, CharacterClass: g.class,
		LightLevel: 500, EmblemIconURL: bungieIcons + emblems[g.class].icon, Score: stat(g.kills),
		PlayerStats: domain.PlayerStats{
			Team: stat(team), Standing: stat(standing), Kills: stat(g.kills), Deaths: stat(deaths), Assists: stat(assists),
			KD: ratioStat(float64(g.kills) / deaths), KDA: ratioStat(float64(g.kills+assists/2) / deaths),
		},
	}
}
