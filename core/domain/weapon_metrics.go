package domain

import "strconv"

const (
	uniqueWeaponKillsKey          = "uniqueWeaponKills"
	uniqueWeaponPrecisionKillsKey = "uniqueWeaponPrecisionKills"
)

type WeaponKillTally struct {
	Kills          int
	PrecisionKills int
}

// ItemHash falls back to the stored weapon map key for legacy records.
func (w WeaponMetrics) ItemHash(mapKey string) int64 {
	if w.ReferenceID != 0 {
		return w.ReferenceID
	}
	hash, err := strconv.ParseInt(mapKey, 10, 64)
	if err != nil {
		return 0
	}
	return hash
}

func (w WeaponMetrics) KillTally() (WeaponKillTally, bool) {
	var tally WeaponKillTally
	hasKills := false
	for key, stat := range w.Stats {
		switch {
		case key == uniqueWeaponKillsKey || stat.Name == uniqueWeaponKillsKey:
			tally.Kills += stat.Basic.IntValue()
			hasKills = hasKills || stat.Basic.Present
		case key == uniqueWeaponPrecisionKillsKey || stat.Name == uniqueWeaponPrecisionKillsKey:
			tally.PrecisionKills += stat.Basic.IntValue()
		}
	}
	return tally, hasKills
}

func (w WeaponDisplay) IconURL() string {
	return formatBungieIconURL(cleanAssetPath(w.Icon))
}
