package bungie

import (
	"context"
	"errors"
	"fmt"
	"oneTrick/clients/bungie"
	"oneTrick/core/baseline"
	"oneTrick/core/domain"
	"oneTrick/core/gamemode"
	"oneTrick/core/inventory"
	"oneTrick/ptr"
	"oneTrick/utils"
	"slices"
	"strconv"
	"strings"
	"time"

	clog "github.com/Shannor/canonical-logger"
)

type BaselineManifestReader interface {
	ProgressionManifestReader
	GetActivitiesByIDs(ctx context.Context, ids []int64) (map[int64]domain.ActivityManifest, error)
	GetItemsByIDs(ctx context.Context, ids []int64) (map[int64]domain.ItemManifest, error)
}

type BaselineGateway struct {
	client   bungie.ClientWithResponsesInterface
	manifest BaselineManifestReader
}

func NewBaselineGateway(client bungie.ClientWithResponsesInterface, manifest BaselineManifestReader) *BaselineGateway {
	return &BaselineGateway{client: client, manifest: manifest}
}

func (g *BaselineGateway) CrucibleHistory(ctx context.Context, target baseline.Character, count, page int) (baseline.HistoryPage, error) {
	periods, err := fetchActivityHistory(ctx, g.client, target.MembershipID, target.MembershipType, target.ID, bungie.CurrentActivityModeTypeAllPvP, int64(count), int64(page))
	if err != nil {
		return baseline.HistoryPage{}, baselineLookupError(err)
	}

	periods = periods[:min(len(periods), count)]
	result := baseline.HistoryPage{Count: len(periods), Matches: make([]baseline.Match, 0, len(periods))}
	hashes := make([]int64, 0, len(periods)*2)
	for _, p := range periods {
		if p.Period != nil && (result.Oldest.IsZero() || p.Period.Before(result.Oldest)) {
			result.Oldest = *p.Period
		}
		if d := p.ActivityDetails; d != nil {
			hashes = append(hashes, int64(ptr.Deref(d.ReferenceId)), int64(ptr.Deref(d.DirectorActivityHash)))
		}
	}
	defs, err := g.manifest.GetActivitiesByIDs(ctx, utils.UniqueNonZero(hashes))
	if err != nil {
		return baseline.HistoryPage{}, fmt.Errorf("look up Crucible maps: %w", err)
	}
	for _, period := range periods {
		if match, ok := toBaselineMatch(period, defs); ok {
			result.Matches = append(result.Matches, match)
		}
	}
	return result, nil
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
	resp, err := g.client.Destiny2GetUniqueWeaponHistoryWithResponse(ctx, int32(target.MembershipType), target.MembershipID, target.ID)
	if err != nil {
		return nil, err
	}
	if resp == nil {
		return nil, errors.New("missing Bungie weapon history response")
	}
	const logGroup = "bungieBaseline.weaponHistory"
	var env bungieEnvelope
	if r := resp.JSON200; r != nil {
		env = bungieEnvelope{ErrorCode: r.ErrorCode, ThrottleSeconds: r.ThrottleSeconds, ErrorStatus: r.ErrorStatus, Message: r.Message}
	}
	if err := checkBungieResponse(ctx, logGroup, resp.StatusCode(), resp.Body, env); err != nil {
		return nil, baselineLookupError(err)
	}
	if resp.JSON200 == nil || resp.JSON200.HistoricalWeaponStatsData == nil {
		return nil, errors.New("missing Bungie weapon history data")
	}
	raw := ptr.Deref(resp.JSON200.HistoricalWeaponStatsData.Weapons)
	weapons := make([]baseline.WeaponHistory, 0, len(raw))
	hashes := make([]int64, 0, len(raw))
	for _, weapon := range raw {
		hash := int64(ptr.Deref(weapon.ReferenceId))
		if hash == 0 {
			continue
		}
		values := ptr.Deref(weapon.Values)
		kills := toDomainStatPair(values["uniqueWeaponKills"].Basic).IntValue()
		if kills <= 0 {
			continue
		}
		precision := toDomainStatPair(values["uniqueWeaponPrecisionKills"].Basic).IntValue()
		hashes = append(hashes, hash)
		weapons = append(weapons, baseline.WeaponHistory{
			Item: baseline.Item{Hash: hash}, Kills: kills, PrecisionKills: min(max(0, precision), kills),
		})
	}
	defs, err := g.manifest.GetItemsByIDs(ctx, utils.UniqueNonZero(hashes))
	if err != nil {
		return nil, fmt.Errorf("look up historical weapons: %w", err)
	}
	for i := range weapons {
		hash := weapons[i].Item.Hash
		weapons[i].Item = toBaselineItem(hash, defs[hash])
	}
	clog.WithGroupField(ctx, logGroup, "weaponCount", len(weapons))
	return weapons, nil
}

func (g *BaselineGateway) BaselineProfile(ctx context.Context, target baseline.Character) (baseline.Profile, error) {
	profile, err := fetchProfile(ctx, g.client, target.MembershipID, target.MembershipType, []int32{
		componentCharacters, componentCharacterProgressions, componentCharacterEquipment, componentMetrics,
	}, "bungieBaseline.profile")
	if err != nil {
		return baseline.Profile{}, baselineLookupError(err)
	}
	characterID := strconv.FormatInt(target.ID, 10)
	if profile.Characters == nil || profile.Characters.Data == nil {
		return baseline.Profile{}, domain.ErrPrivateProfile
	}
	if _, found := (*profile.Characters.Data)[characterID]; !found {
		return baseline.Profile{}, baseline.ErrNotFound
	}

	result := baseline.Profile{}
	progression := readCompProgression(ctx, g.manifest)
	result.CompRank, result.HasCompRank = extractCompetitiveRank(ctx, profile, characterID, progression, time.Now().UTC())
	if result.HasCompRank && progression != nil {
		result.NextRankPoints, result.NextRankDivision = progression.NextDivision(result.CompRank.Points, result.CompRank.DivisionName)
	}
	if profile.CharacterEquipment == nil || profile.CharacterEquipment.Data == nil {
		return result, nil
	}
	equipped := (*profile.CharacterEquipment.Data)[characterID]
	items := ptr.Deref(equipped.Items)
	hashes := make([]int64, 0, 4)
	for _, item := range items {
		if bucket := ptr.Deref(item.BucketHash); inventory.IsWeaponBucket(bucket) || bucket == inventory.SubClass {
			hashes = append(hashes, int64(ptr.Deref(item.ItemHash)))
		}
	}
	defs, err := g.manifest.GetItemsByIDs(ctx, utils.UniqueNonZero(hashes))
	if err != nil {
		return baseline.Profile{}, fmt.Errorf("look up equipped items: %w", err)
	}
	for _, item := range items {
		hash, bucket := int64(ptr.Deref(item.ItemHash)), ptr.Deref(item.BucketHash)
		if hash == 0 {
			continue
		}
		switch {
		case inventory.IsWeaponBucket(bucket):
			result.EquippedWeapons = append(result.EquippedWeapons, toBaselineItem(hash, defs[hash]))
		case bucket == inventory.SubClass:
			result.Subclass = toBaselineItem(hash, defs[hash])
		}
	}
	return result, nil
}

func toBaselineItem(hash int64, def domain.ItemManifest) baseline.Item {
	return baseline.Item{
		Hash: hash, Name: def.Name, IconURL: formatBungieURL(def.IconURL),
		WeaponType: def.ItemTypeDisplayName, TierType: int(def.TierType), RoundsPerMinute: def.RoundsPerMinute,
	}
}

func baselineLookupError(err error) error {
	if errors.Is(err, domain.ErrDestinyCharacterNotFound) {
		return baseline.ErrNotFound
	}
	return err
}
