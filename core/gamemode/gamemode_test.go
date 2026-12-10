package gamemode

import "testing"

func TestEstimateName(t *testing.T) {
	tests := []struct {
		name     string
		mode     string
		activity string
		want     string
	}{
		{name: "iron banner wins over quickplay mode", mode: "Control", activity: "Iron Banner: Eruption", want: "ironBanner"},
		{name: "iron banner fortress", mode: "", activity: "Fortress", want: "ironBanner"},
		{name: "trials of osiris", mode: "Trials of Osiris", activity: "Burnout", want: "trials"},
		{name: "trials survival case insensitive", mode: "  trials survival ", activity: "", want: "trials"},
		{name: "competitive survival", mode: "Survival", activity: "Javelin-4", want: "competitive"},
		{name: "competitive activity match", mode: "Clash", activity: "Competitive: Matchmade", want: "competitive"},
		{name: "competitive collision", mode: "Collision", activity: "Javelin-4", want: Competitive},
		{name: "competitive collision variant", mode: "", activity: "Collision Competitive", want: Competitive},
		{name: "iron banner takes precedence over collision", mode: "Collision", activity: "Iron Banner", want: IronBanner},
		{name: "quickplay control", mode: "Control", activity: "Midtown", want: "quickplay"},
		{name: "quickplay cutting edge zone control", mode: "", activity: "Cutting Edge: Zone Control: Matchmade", want: "quickplay"},
		{name: "unknown mode returns empty", mode: "Private Matches", activity: "Custom", want: ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := EstimateName(tc.mode, tc.activity); got != tc.want {
				t.Fatalf("EstimateName(%q, %q) = %q, want %q", tc.mode, tc.activity, got, tc.want)
			}
		})
	}
}

func TestNormalizeModeName(t *testing.T) {
	tests := []struct {
		name     string
		mode     string
		activity string
		want     string
	}{
		{name: "overrides Iron Banner Tribute", mode: "Supremacy", activity: "Iron Banner: Tribute", want: "Iron Banner Tribute"},
		{name: "case insensitive tribute match", mode: "Control", activity: "Event tribute playlist", want: "Iron Banner Tribute"},
		{name: "preserves non-tribute mode", mode: "Control", activity: "Javelin-4", want: "Control"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := NormalizeModeName(tc.mode, tc.activity); got != tc.want {
				t.Fatalf("NormalizeModeName(%q, %q) = %q, want %q", tc.mode, tc.activity, got, tc.want)
			}
		})
	}
}

func TestEstimateNameDisambiguatesModes(t *testing.T) {
	tests := []struct {
		mode     string
		activity string
		gameMode string
		want     bool
	}{
		{"Clash Quickplay", "Competitive: Matchmade", Competitive, true},
		{"Clash Quickplay", "Competitive: Matchmade", QuickPlay, false},
		{"Zone Control", "Competitive: Matchmade", Competitive, true},
		{"Zone Control", "Competitive: Matchmade", QuickPlay, false},
		{"Iron Banner Control", "Control: Matchmade", IronBanner, true},
		{"Iron Banner Control", "Control: Matchmade", QuickPlay, false},
		{"Control Quickplay", "Control: Matchmade", QuickPlay, true},
		{"Trials of Osiris", "Trials of Osiris: Matchmade", Trials, true},
	}

	for _, tt := range tests {
		if got := EstimateName(tt.mode, tt.activity) == tt.gameMode; got != tt.want {
			t.Errorf("EstimateName(%q, %q) == %q: got %v, want %v", tt.mode, tt.activity, tt.gameMode, got, tt.want)
		}
	}
}
