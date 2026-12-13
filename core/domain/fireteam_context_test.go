package domain

import "testing"

func TestClassifyFireteams(t *testing.T) {
	entry := func(team float64, fireteam string) PlayerStats {
		return PlayerStats{
			Team:       StatValuePair{Value: team, Present: true},
			FireteamID: StatValuePair{Value: 5, DisplayValue: fireteam, Present: true},
		}
	}
	roster := map[string]PlayerStats{
		"one":   entry(0, "1152921504606846980"),
		"two":   entry(0, "1152921504606846980"),
		"solo":  entry(1, "1152921504606846980"),
		"other": entry(1, "1152921504606846981"),
	}
	contexts := ClassifyFireteams(roster)
	if contexts["one"] != FireteamGrouped || contexts["two"] != FireteamGrouped ||
		contexts["solo"] != FireteamSolo || contexts["other"] != FireteamSolo {
		t.Fatalf("unexpected classification: %v", contexts)
	}
	roster["other"] = PlayerStats{Team: roster["other"].Team}
	contexts = ClassifyFireteams(roster)
	if contexts["solo"] != FireteamUnknown || contexts["other"] != FireteamUnknown ||
		contexts["one"] != FireteamGrouped {
		t.Fatalf("unexpected partial roster classification: %v", contexts)
	}
	if got := ClassifyFireteams(map[string]PlayerStats{"solo": roster["solo"]}); got["solo"] != FireteamUnknown {
		t.Fatalf("partial roster classified as solo: %v", got)
	}
}
