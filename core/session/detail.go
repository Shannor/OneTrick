package session

import (
	"cmp"
	"context"
	"oneTrick/core/domain"
	"slices"
	"strings"
	"unicode/utf8"

	clog "github.com/Shannor/canonical-logger"
)

func (s *service) GetSessionDetail(ctx context.Context, sessionID string) (SessionDetailResult, error) {
	if !utf8.ValidString(sessionID) || strings.TrimSpace(sessionID) == "" || strings.ContainsRune(sessionID, '/') {
		return SessionDetailResult{}, ErrInvalidRequest
	}
	const logGroup = "sessionService.getSessionDetail"
	hydrated, err := s.loadSessionHydration(ctx, sessionID, logGroup)
	if err != nil {
		clog.WithGroupField(ctx, logGroup, "readError", err.Error())
		return SessionDetailResult{}, err
	}

	hydrated.session.AggregateIDs = hydrated.session.NormalizedAggregateIDs()
	result := SessionDetailResult{
		Session:           hydrated.session,
		Matches:           make([]SessionMatch, 0, len(hydrated.aggregates)),
		Loadouts:          make(map[string]SessionLoadout),
		CompanionLoadouts: make(map[string]SessionCompanionLoadout),
		Participants:      hydrated.participants,
		WeaponMetadata:    s.resolveSessionWeaponMetadata(ctx, hydrated.aggregates, hydrated.session.CharacterID, logGroup),
	}
	for i, agg := range hydrated.aggregates {
		match := projectSessionMatch(agg, hydrated.session.CharacterID, hydrated.verifiedByAggregate[i], hydrated.participants)
		result.Matches = append(result.Matches, match)
		if _, projected := result.Loadouts[match.SnapshotID]; !projected {
			if snap, ok := hydrated.snapshots[match.SnapshotID]; ok {
				result.Loadouts[match.SnapshotID] = projectOwnerLoadout(snap)
			}
		}
		for _, companion := range match.Companions {
			id := companion.SnapshotID
			if _, projected := result.CompanionLoadouts[id]; projected {
				continue
			}
			if snap, ok := hydrated.snapshots[id]; ok {
				result.CompanionLoadouts[id] = projectCompanionLoadout(snap)
			}
		}
	}
	slices.SortFunc(result.Matches, func(a, b SessionMatch) int {
		return cmp.Or(b.Period.Compare(a.Period), cmp.Compare(a.ID, b.ID))
	})
	return result, nil
}

func projectSessionMatch(agg domain.Aggregate, ownerID string, links []domain.VerifiedCompanionLink, participants map[string]SessionParticipant) SessionMatch {
	details := agg.ActivityDetails
	ownerLink := agg.SnapshotLinks[ownerID]
	performance, hasPerformance := agg.Performance[ownerID]
	stats := performance.PlayerStats
	weaponKills, unattributedWeaponKills := projectMatchWeaponKills(performance)
	match := SessionMatch{
		ID:                      agg.ID,
		ActivityID:              cmp.Or(agg.ActivityID, details.InstanceID),
		Period:                  details.Period,
		Location:                details.Location,
		Activity:                details.Activity,
		Mode:                    details.Mode,
		EstimatedGameMode:       details.EstimatedGameMode,
		ImageURL:                details.ImageURL,
		ActivityIcon:            details.ActivityIcon,
		IsPrivate:               details.IsPrivate,
		HasPerformance:          hasPerformance,
		Kills:                   stats.Kills.IntValue(),
		WeaponKills:             weaponKills,
		UnattributedWeaponKills: unattributedWeaponKills,
		Deaths:                  stats.Deaths.IntValue(),
		Assists:                 stats.Assists.IntValue(),
		Won:                     stats.IsWin(),
		SnapshotID:              ownerLink.SnapshotID,
		ConfidenceLevel:         ownerLink.ConfidenceLevel,
		Companions:              make([]SessionMatchCompanion, 0, len(links)),
	}
	for _, link := range links {
		if _, ok := participants[link.CharacterID]; !ok {
			continue
		}
		performance, hasPerformance := agg.Performance[link.CharacterID]
		stats := performance.PlayerStats
		match.Companions = append(match.Companions, SessionMatchCompanion{
			CharacterID:    link.CharacterID,
			SessionID:      link.SessionID,
			SnapshotID:     link.SnapshotID,
			HasPerformance: hasPerformance,
			Kills:          stats.Kills.IntValue(),
			Deaths:         stats.Deaths.IntValue(),
			Assists:        stats.Assists.IntValue(),
		})
	}
	return match
}
