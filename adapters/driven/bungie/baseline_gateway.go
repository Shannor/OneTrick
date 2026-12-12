package bungie

import (
	"context"
	"errors"
	"math"
	"oneTrick/clients/bungie"
	"oneTrick/core/baseline"
	"oneTrick/core/domain"
	"oneTrick/ptr"
	"slices"
)

type BaselineGateway struct {
	client bungie.ClientWithResponsesInterface
}

func NewBaselineGateway(client bungie.ClientWithResponsesInterface) *BaselineGateway {
	return &BaselineGateway{client: client}
}

func (g *BaselineGateway) CrucibleHistory(ctx context.Context, target baseline.Character, count int) ([]baseline.Match, error) {
	periods, err := fetchActivityHistory(ctx, g.client, target.MembershipID, target.MembershipType, target.ID, bungie.CurrentActivityModeTypeAllPvP, int64(count), 0)
	if err != nil {
		return nil, baselineLookupError(err)
	}

	periods = periods[:min(len(periods), count)]
	matches := make([]baseline.Match, 0, len(periods))
	for _, period := range periods {
		if match, ok := toBaselineMatch(period); ok {
			matches = append(matches, match)
		}
	}
	return matches, nil
}

func toBaselineMatch(period bungie.StatsPeriodGroup) (baseline.Match, bool) {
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
	match := baseline.Match{
		ID:       *d.InstanceId,
		PlayedAt: *period.Period,
		Kills:    int(*values["kills"].Basic.Value),
		Deaths:   int(*values["deaths"].Basic.Value),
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

func baselineLookupError(err error) error {
	if errors.Is(err, domain.ErrDestinyCharacterNotFound) {
		return baseline.ErrNotFound
	}
	return err
}
