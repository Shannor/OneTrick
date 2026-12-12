package bungie

import (
	"context"
	"errors"
	"fmt"
	"math"
	"oneTrick/clients/bungie"
	"oneTrick/core/baseline"
	"oneTrick/core/domain"
	"oneTrick/core/gamemode"
	"oneTrick/ptr"
	"oneTrick/utils"
	"slices"
	"strings"

	clog "github.com/Shannor/canonical-logger"
)

type BaselineManifestReader interface {
	GetActivitiesByIDs(ctx context.Context, ids []int64) (map[int64]domain.ActivityManifest, error)
}

type BaselineGateway struct {
	client   bungie.ClientWithResponsesInterface
	manifest BaselineManifestReader
}

func NewBaselineGateway(client bungie.ClientWithResponsesInterface, manifest BaselineManifestReader) *BaselineGateway {
	return &BaselineGateway{client: client, manifest: manifest}
}

func (g *BaselineGateway) CrucibleHistory(ctx context.Context, target baseline.Character, count int) ([]baseline.Match, error) {
	periods, err := fetchActivityHistory(ctx, g.client, target.MembershipID, target.MembershipType, target.ID, bungie.CurrentActivityModeTypeAllPvP, int64(count), 0)
	if err != nil {
		return nil, baselineLookupError(err)
	}

	periods = periods[:min(len(periods), count)]
	matches := make([]baseline.Match, 0, len(periods))
	hashes := make([]int64, 0, len(periods)*2)
	for _, p := range periods {
		if d := p.ActivityDetails; d != nil {
			hashes = append(hashes, int64(ptr.Deref(d.ReferenceId)), int64(ptr.Deref(d.DirectorActivityHash)))
		}
	}
	defs, err := g.manifest.GetActivitiesByIDs(ctx, utils.UniqueNonZero(hashes))
	if err != nil {
		return nil, fmt.Errorf("look up Crucible maps: %w", err)
	}
	for _, period := range periods {
		if match, ok := toBaselineMatch(period, defs); ok {
			matches = append(matches, match)
		}
	}
	return matches, nil
}

func toBaselineMatch(period bungie.StatsPeriodGroup, defs map[int64]domain.ActivityManifest) (baseline.Match, bool) {
	d := period.ActivityDetails
	if period.Period == nil || d == nil || ptr.Deref(d.InstanceId) == "" || ptr.Deref(d.IsPrivate) ||
		slices.Contains(ptr.Deref(d.Modes), int32(bungie.CurrentActivityModeTypePrivateMatchesAll)) {
		return baseline.Match{}, false
	}
	rawMode := bungie.CurrentActivityModeType(ptr.Deref(d.Mode))
	switch rawMode {
	case bungie.CurrentActivityModeTypePrivateMatchesAll, bungie.CurrentActivityModeTypePrivateMatchesClash,
		bungie.CurrentActivityModeTypePrivateMatchesControl, bungie.CurrentActivityModeTypePrivateMatchesSupremacy,
		bungie.CurrentActivityModeTypePrivateMatchesCountdown, bungie.CurrentActivityModeTypePrivateMatchesSurvival,
		bungie.CurrentActivityModeTypePrivateMatchesMayhem, bungie.CurrentActivityModeTypePrivateMatchesRumble:
		return baseline.Match{}, false
	}
	mapHash := int64(ptr.Deref(d.ReferenceId))
	director := defs[int64(ptr.Deref(d.DirectorActivityHash))]
	values := ptr.Deref(period.Values)
	for _, stat := range [...]string{"kills", "deaths", "assists"} {
		basic := values[stat].Basic
		if basic == nil || basic.Value == nil {
			return baseline.Match{}, false
		}
		count := *basic.Value
		if count < 0 || count > math.MaxInt32 || count != math.Trunc(count) {
			return baseline.Match{}, false
		}
	}
	stats := toDomainPlayerStats(values)
	match := baseline.Match{
		ID: *d.InstanceId, PlayedAt: *period.Period,
		MapHash: mapHash, MapName: defs[mapHash].Name,
		TeamSize: crucibleTeamSize(rawMode, ptr.Deref(d.Modes), director, defs[mapHash]),
		Kills:    stats.Kills.IntValue(), Deaths: stats.Deaths.IntValue(), Assists: stats.Assists.IntValue(),
		SecondsPlayed: stats.TimePlayed.IntValue(),
	}
	if standing := values["standing"].Basic; standing != nil && standing.Value != nil {
		switch *standing.Value {
		case 0:
			match.Outcome = baseline.Win
		case 1:
			match.Outcome = baseline.Loss
		}
	}
	return match, true
}

func crucibleTeamSize(mode bungie.CurrentActivityModeType, modes []int32, director, played domain.ActivityManifest) int {
	switch mode {
	case bungie.CurrentActivityModeTypeRumble, bungie.CurrentActivityModeTypeAllDoubles,
		bungie.CurrentActivityModeTypeCrimsonDoubles, bungie.CurrentActivityModeTypeDoubles,
		bungie.CurrentActivityModeTypeScorched:
		return 0
	}
	if strings.Contains(strings.ToLower(director.Name), "3v3") {
		return baseline.ThreePlayerTeam
	}
	for _, definition := range []domain.ActivityManifest{director, played} {
		switch {
		case definition.MaxPlayers == 6 && definition.MaxParty == baseline.ThreePlayerTeam:
			return baseline.ThreePlayerTeam
		case definition.MaxPlayers == 12 && definition.MaxParty == baseline.SixPlayerTeam:
			return baseline.SixPlayerTeam
		}
	}
	switch mode {
	case bungie.CurrentActivityModeTypePvPCompetitive, bungie.CurrentActivityModeTypeElimination,
		bungie.CurrentActivityModeTypeTrialsOfTheNine, bungie.CurrentActivityModeTypeShowdown:
		return baseline.ThreePlayerTeam
	case bungie.CurrentActivityModeTypePvPQuickplay, bungie.CurrentActivityModeTypeIronBanner:
		return baseline.SixPlayerTeam
	}
	if slices.Contains(modes, int32(bungie.CurrentActivityModeTypePvPCompetitive)) ||
		slices.Contains(modes, int32(bungie.CurrentActivityModeTypeTrialsOfOsiris)) {
		return baseline.ThreePlayerTeam
	}
	modeName := gamemode.NormalizeModeName(activityModeTypeToString(&mode), director.Name)
	switch gamemode.EstimateName(modeName, director.Name) {
	case gamemode.Competitive, gamemode.Trials:
		return baseline.ThreePlayerTeam
	case gamemode.IronBanner, gamemode.QuickPlay:
		return baseline.SixPlayerTeam
	}
	return 0
}

func (g *BaselineGateway) WeaponHistory(ctx context.Context, target baseline.Character) ([]baseline.WeaponHistory, error) {
	const (
		weaponsStatGroup int32 = 2
		allTimePeriod    int32 = 2
		logGroup               = "bungieBaseline.weaponHistory"
	)
	resp, err := g.client.Destiny2GetHistoricalStatsWithResponse(ctx, int32(target.MembershipType), target.MembershipID, target.ID,
		&bungie.Destiny2GetHistoricalStatsParams{
			Groups:     new([]int32{weaponsStatGroup}),
			Modes:      new([]int32{int32(bungie.CurrentActivityModeTypeAllPvP)}),
			PeriodType: new(allTimePeriod),
		})
	if err != nil {
		return nil, err
	}
	if resp == nil {
		return nil, errors.New("missing Bungie weapon history response")
	}
	var env bungieEnvelope
	if r := resp.JSON200; r != nil {
		env = bungieEnvelope{ErrorCode: r.ErrorCode, ThrottleSeconds: r.ThrottleSeconds, ErrorStatus: r.ErrorStatus, Message: r.Message}
	}
	if err := checkBungieResponse(ctx, logGroup, resp.StatusCode(), resp.Body, env); err != nil {
		return nil, baselineLookupError(err)
	}
	if resp.JSON200 == nil || resp.JSON200.Response == nil {
		return nil, errors.New("missing Bungie weapon history data")
	}

	stats := (*resp.JSON200.Response)["allPvP"]
	history := toPvPWeaponHistory(ptr.Deref(stats.AllTime))
	clog.WithGroupField(ctx, logGroup, "weaponFamilyCount", len(history))
	return history, nil
}

var pvpWeaponFamilies = []struct {
	statSuffix string
	name       string
}{
	{"AutoRifle", "Auto Rifle"},
	{"BeamRifle", "Beam Rifle"},
	{"Bow", "Combat Bow"},
	{"FusionRifle", "Fusion Rifle"},
	{"Glaive", "Glaive"},
	{"GrenadeLauncher", "Grenade Launcher"},
	{"HandCannon", "Hand Cannon"},
	{"LinearFusionRifle", "Linear Fusion Rifle"},
	{"MachineGun", "Machine Gun"},
	{"PulseRifle", "Pulse Rifle"},
	{"RocketLauncher", "Rocket Launcher"},
	{"ScoutRifle", "Scout Rifle"},
	{"Shotgun", "Shotgun"},
	{"SideArm", "Sidearm"},
	{"Sniper", "Sniper Rifle"},
	{"Submachinegun", "Submachine Gun"},
	{"Sword", "Sword"},
	{"TraceRifle", "Trace Rifle"},
}

func toPvPWeaponHistory(stats map[string]bungie.HistoricalStatsValue) []baseline.WeaponHistory {
	history := make([]baseline.WeaponHistory, 0, len(pvpWeaponFamilies))
	for _, family := range pvpWeaponFamilies {
		kills := toDomainStatPair(stats["weaponKills"+family.statSuffix].Basic).IntValue()
		if kills <= 0 {
			continue
		}
		weapon := baseline.WeaponHistory{Name: family.name, Kills: kills}
		// Bungie returns a fraction with a percentage display value for this stat.
		precision := stats["weaponKillsPrecisionKills"+family.statSuffix].Basic
		if precision != nil && precision.Value != nil && *precision.Value >= 0 && *precision.Value <= 1 {
			weapon.PrecisionRate = *precision.Value
			weapon.HasPrecisionRate = true
		}
		history = append(history, weapon)
	}
	return history
}

func baselineLookupError(err error) error {
	if errors.Is(err, domain.ErrDestinyCharacterNotFound) {
		return baseline.ErrNotFound
	}
	return err
}
