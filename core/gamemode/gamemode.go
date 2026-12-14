package gamemode

import "strings"

// Canonical game mode identifiers matching OpenAPI GameMode and Firestore
// activityHistory.estimatedGameMode values.
const (
	All         = "allGameModes"
	QuickPlay   = "quickplay"
	Competitive = "competitive"
	Trials      = "trials"
	IronBanner  = "ironBanner"
)

var quickplayModesAndActivities = []string{
	"Control Quickplay",
	"Control",
	"Zone Control",
	"Control: Matchmade",
	"Zone Control: Matchmade",
	"Cutting Edge: Zone Control: Matchmade",
	"Clash",
	"Clash Quickplay",
	"Clash 3v3: Matchmade",
}

// NormalizeModeName overrides Bungie's misclassified mode label for special playlists
// (e.g., Iron Banner: Tribute reported as Supremacy).
func NormalizeModeName(mode, activity string) string {
	if strings.Contains(strings.ToLower(activity), "tribute") {
		return "Iron Banner Tribute"
	}
	return mode
}

// Canonical returns stored when it is one of the canonical playlist game modes, and "" otherwise.
func Canonical(stored string) string {
	switch stored {
	case QuickPlay, Competitive, Trials, IronBanner:
		return stored
	default:
		return ""
	}
}

// ResolveName uses a stored canonical mode when available and classifies legacy activity labels otherwise.
func ResolveName(stored, mode, activity string) string {
	if canonical := Canonical(stored); canonical != "" {
		return canonical
	}
	return EstimateName(mode, activity)
}

// EstimateName classifies an activity into a canonical game mode string using the priority order:
// ironBanner -> trials -> competitive -> quickplay, returning "" if unclassifiable.
func EstimateName(mode, activity string) string {
	m := strings.TrimSpace(mode)
	act := strings.TrimSpace(activity)

	if isIronBannerActivity(m, act) {
		return IronBanner
	}
	if isTrialsActivity(m, act) {
		return Trials
	}
	if isCompetitiveActivity(m, act) {
		return Competitive
	}
	if isQuickplayActivity(m, act) {
		return QuickPlay
	}
	return ""
}

func isIronBannerActivity(mode, activity string) bool {
	for _, s := range []string{mode, activity} {
		lower := strings.ToLower(s)
		if strings.Contains(lower, "iron banner") ||
			strings.Contains(lower, "eruption") ||
			strings.Contains(lower, "fortress") ||
			strings.Contains(lower, "tribute") {
			return true
		}
	}
	return false
}

func isCompetitiveActivity(mode, activity string) bool {
	for _, name := range []string{mode, activity} {
		lower := strings.ToLower(name)
		if lower == "survival" || lower == "collision" || strings.Contains(lower, "competitive") {
			return true
		}
	}
	return false
}

func isTrialsActivity(mode, activity string) bool {
	for _, s := range []string{mode, activity} {
		lower := strings.ToLower(s)
		if strings.Contains(lower, "trials of osiris") ||
			strings.EqualFold(s, "Trials Survival") ||
			strings.EqualFold(s, "Trials Countdown") {
			return true
		}
	}
	return false
}

func isQuickplayActivity(mode, activity string) bool {
	for _, qp := range quickplayModesAndActivities {
		if strings.EqualFold(mode, qp) || strings.EqualFold(activity, qp) {
			return true
		}
	}
	return false
}
