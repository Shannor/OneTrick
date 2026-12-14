package domain

import (
	"math"
	"strconv"
	"strings"
)

type FireteamContext string

const (
	FireteamUnknown FireteamContext = "unknown"
	FireteamSolo    FireteamContext = "solo"
	FireteamGrouped FireteamContext = "fireteam"
)

func (c FireteamContext) Known() bool {
	return c == FireteamSolo || c == FireteamGrouped
}

type rosterFireteam struct {
	team float64
	id   string
}

// ClassifyFireteams uses the complete post-game roster. A partial set of tracked
// participants cannot establish that an unmatched player queued alone.
func ClassifyFireteams(roster map[string]PlayerStats) map[string]FireteamContext {
	contexts := make(map[string]FireteamContext, len(roster))
	groups := make(map[rosterFireteam]int)
	incompleteTeams := make(map[float64]bool)
	incompleteRoster := false
	for _, stats := range roster {
		if !stats.Team.Present || stats.HasInvalidTeam() {
			incompleteRoster = true
			continue
		}
		id := fireteamIdentifier(stats.FireteamID)
		switch id {
		case "":
			incompleteTeams[stats.Team.Value] = true
		case "0":
		default:
			groups[rosterFireteam{team: stats.Team.Value, id: id}]++
		}
	}
	for characterID, stats := range roster {
		id := fireteamIdentifier(stats.FireteamID)
		switch {
		case id == "0":
			contexts[characterID] = FireteamSolo
		case id == "" || !stats.Team.Present || stats.HasInvalidTeam():
			contexts[characterID] = FireteamUnknown
		case groups[rosterFireteam{team: stats.Team.Value, id: id}] > 1:
			contexts[characterID] = FireteamGrouped
		case len(roster) > 1 && !incompleteRoster && !incompleteTeams[stats.Team.Value]:
			contexts[characterID] = FireteamSolo
		default:
			contexts[characterID] = FireteamUnknown
		}
	}
	return contexts
}

func fireteamIdentifier(id StatValuePair) string {
	if !id.Present || id.Value < 0 || math.IsNaN(id.Value) {
		return ""
	}
	display := strings.TrimSpace(id.DisplayValue)
	if parsed, err := strconv.ParseUint(display, 10, 64); err == nil && parsed != 0 {
		return strconv.FormatUint(parsed, 10)
	}
	const largestExactInteger = 1<<53 - 1
	if id.Value > largestExactInteger || math.Trunc(id.Value) != id.Value {
		return ""
	}
	return strconv.FormatInt(int64(id.Value), 10)
}
