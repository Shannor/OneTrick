package session

import (
	"context"
	"fmt"
	"maps"
	"oneTrick/core/domain"
	"time"

	clog "github.com/Shannor/canonical-logger"
)

type summaryResolveOptions struct {
	requireWeaponLookup bool
	preResolvedMeta     map[string]domain.ParticipantMeta
	skipUserLookup      bool
}

func computeSummaryFromAggregates(
	ctx context.Context,
	ses domain.Session,
	aggregates []domain.Aggregate,
	users MaintenanceUserReader,
	manifests ManifestReader,
	opts summaryResolveOptions,
) (domain.SessionSummary, error) {
	if len(aggregates) == 0 {
		return domain.EmptySessionSummary(), nil
	}

	draft := domain.PrepareSessionSummary(ses, aggregates)

	extraModes := resolveMissingModes(ctx, manifests, draft.MissingModeHashes())

	var itemDefs map[int64]domain.ItemManifest
	if hashes := draft.WeaponHashes(); len(hashes) > 0 && manifests != nil {
		var err error
		itemDefs, err = manifests.GetItemsByIDs(ctx, hashes)
		if err != nil {
			if opts.requireWeaponLookup {
				return domain.SessionSummary{}, fmt.Errorf("failed to look up session weapons: %w", err)
			}
			itemDefs = nil
		}
	}

	participantMeta := opts.preResolvedMeta
	if !opts.skipUserLookup {
		if missing := draft.MissingCompanionCharIDs(participantMeta); len(missing) > 0 {
			participantMeta = resolveParticipantMetadata(ctx, users, participantMeta, missing, "sessionService.computeSummary")
		}
	}

	return draft.Build(domain.SessionSummaryLookups{
		ExtraModes:      extraModes,
		ItemDefs:        itemDefs,
		ParticipantMeta: participantMeta,
	}), nil
}

func resolveMissingModes(ctx context.Context, manifests ManifestReader, missingHashes []int64) []string {
	if len(missingHashes) == 0 || manifests == nil {
		return nil
	}
	actDefs, err := manifests.GetActivitiesByIDs(ctx, missingHashes)
	if err != nil || len(actDefs) == 0 {
		return nil
	}

	var modeIDs []int64
	for _, def := range actDefs {
		if def.DirectActivityModeHash != 0 {
			modeIDs = append(modeIDs, def.DirectActivityModeHash)
		}
		modeIDs = append(modeIDs, def.ActivityModeHashes...)
	}
	if len(modeIDs) == 0 {
		return nil
	}

	modeDefs, err := manifests.GetActivityModesByIDs(ctx, modeIDs)
	if err != nil || len(modeDefs) == 0 {
		return nil
	}
	names := make([]string, 0, len(modeDefs))
	for _, mDef := range modeDefs {
		if mDef.Name != "" {
			names = append(names, mDef.Name)
		}
	}
	return names
}

func resolveParticipantMetadata(
	ctx context.Context,
	users MaintenanceUserReader,
	base map[string]domain.ParticipantMeta,
	missingCharIDs []string,
	logGroup string,
) map[string]domain.ParticipantMeta {
	merged := make(map[string]domain.ParticipantMeta, len(base)+len(missingCharIDs))
	maps.Copy(merged, base)

	if len(missingCharIDs) == 0 || users == nil {
		return merged
	}
	resolved, err := users.FindByCharacterIDs(ctx, missingCharIDs)
	if err != nil {
		clog.WithGroupFields(ctx, logGroup, clog.Fields{
			"warning":              "failed to resolve legacy companion users",
			"companionLookupError": err.Error(),
		})
		return merged
	}
	for cid, incoming := range domain.IndexUserCharacterMeta(resolved) {
		merged[cid] = merged[cid].Merge(incoming)
	}
	return merged
}

func (s *service) ComputeSessionSummary(ctx context.Context, ses domain.Session) (domain.SessionSummary, error) {
	if len(ses.AggregateIDs) == 0 {
		return domain.EmptySessionSummary(), nil
	}
	if s.aggregates == nil {
		return domain.SessionSummary{}, fmt.Errorf("aggregate store is not configured")
	}

	aggregates, err := s.aggregates.ListByIDs(ctx, ses.AggregateIDs)
	if err != nil {
		return domain.SessionSummary{}, fmt.Errorf("failed to fetch aggregates for session %s: %w", ses.ID, err)
	}
	domain.SortAggregatesChronological(aggregates)

	summary, err := computeSummaryFromAggregates(ctx, ses, aggregates, s.users, s.manifests, summaryResolveOptions{})
	if err != nil {
		return domain.SessionSummary{}, err
	}
	clog.WithGroupFields(ctx, "sessionService.computeSummary", clog.Fields{
		"sessionId":      ses.ID,
		"totalMatches":   summary.TotalMatches,
		"wins":           summary.Wins,
		"losses":         summary.Losses,
		"companionCount": len(summary.Companions),
	})
	return summary, nil
}

func (s *service) UpdateSessionSummary(ctx context.Context, sessionID string, summary *domain.SessionSummary) error {
	clog.WithGroupField(ctx, "sessionService.updateSummary", "sessionId", sessionID)
	return s.store.UpdateSummary(ctx, sessionID, summary, time.Now())
}
