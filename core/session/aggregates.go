package session

import (
	"context"
	"fmt"
	"oneTrick/core/domain"
	"oneTrick/set"

	clog "github.com/Shannor/canonical-logger"
)

func (s *service) GetSessionAggregates(ctx context.Context, sessionID string) (SessionAggregatesResult, error) {
	clog.WithGroupField(ctx, "sessionService.getSessionAggregates", "sessionId", sessionID)

	ses, err := s.store.Get(ctx, sessionID)
	if err != nil {
		return SessionAggregatesResult{}, err
	}
	if ses.ID == "" {
		ses.ID = sessionID
	}
	if len(ses.AggregateIDs) == 0 {
		clog.WithGroupFields(ctx, "sessionService.getSessionAggregates", clog.Fields{
			"aggregateCount":   0,
			"snapshotCount":    0,
			"participantCount": 0,
		})
		return SessionAggregatesResult{
			Aggregates:   []domain.Aggregate{},
			Snapshots:    map[string]domain.CharacterSnapshot{},
			Participants: map[string]SessionParticipant{},
		}, nil
	}
	if s.aggregates == nil {
		return SessionAggregatesResult{}, fmt.Errorf("aggregate store is not configured")
	}

	aggregates, err := s.aggregates.ListByIDs(ctx, ses.AggregateIDs)
	if err != nil {
		return SessionAggregatesResult{}, err
	}
	domain.SortAggregatesChronological(aggregates)

	snapshotIDs := set.NewOrdered[string]()
	companionChars := set.NewOrdered[string]()
	stampedMeta := make(map[string]domain.ParticipantMeta)
	companionSnapIDs := make(map[string][]string)

	for _, agg := range aggregates {
		if ownerLink, ok := agg.SnapshotLinks[ses.CharacterID]; ok && ownerLink.SnapshotID != "" {
			snapshotIDs.Add(ownerLink.SnapshotID)
		}

		ownerPerf, ok := agg.Performance[ses.CharacterID]
		if !ok {
			continue
		}
		for _, cl := range domain.VerifiedCompanionLinks(agg, ses, ownerPerf.PlayerStats) {
			companionChars.Add(cl.CharacterID)
			if cl.Meta.UserID != "" || cl.Meta.DisplayName != "" || cl.Meta.CharacterClass != "" || cl.Meta.EmblemURL != "" {
				stampedMeta[cl.CharacterID] = stampedMeta[cl.CharacterID].Merge(cl.Meta)
			}
			if cl.SnapshotID != "" {
				companionSnapIDs[cl.CharacterID] = append(companionSnapIDs[cl.CharacterID], cl.SnapshotID)
			}
		}
	}

	orderedCompanions := companionChars.ToSlice()
	missingCharIDs := make([]string, 0)
	for _, charID := range orderedCompanions {
		if meta, ok := stampedMeta[charID]; !ok || meta.UserID == "" {
			missingCharIDs = append(missingCharIDs, charID)
		}
	}

	metaByChar := resolveParticipantMetadata(ctx, s.users, stampedMeta, missingCharIDs, "sessionService.getSessionAggregates")

	participants := make(map[string]SessionParticipant, len(orderedCompanions))
	for _, charID := range orderedCompanions {
		meta := metaByChar[charID]
		if meta.UserID == "" || (ses.UserID != "" && meta.UserID == ses.UserID) {
			continue
		}
		participants[charID] = SessionParticipant{
			UserID:         meta.UserID,
			DisplayName:    meta.DisplayName,
			CharacterID:    charID,
			CharacterClass: meta.CharacterClass,
			EmblemURL:      meta.EmblemURL,
		}
		for _, snapID := range companionSnapIDs[charID] {
			snapshotIDs.Add(snapID)
		}
	}

	uniqueSnapshotIDs := snapshotIDs.ToSlice()
	snapshotByID := make(map[string]domain.CharacterSnapshot, len(uniqueSnapshotIDs))
	if len(uniqueSnapshotIDs) > 0 {
		if s.snapshots == nil {
			return SessionAggregatesResult{}, fmt.Errorf("snapshot reader is not configured")
		}
		snapshots, err := s.snapshots.GetByIDs(ctx, uniqueSnapshotIDs)
		if err != nil {
			return SessionAggregatesResult{}, err
		}
		for _, snap := range snapshots {
			snapshotByID[snap.ID] = snap
		}
	}

	clog.WithGroupFields(ctx, "sessionService.getSessionAggregates", clog.Fields{
		"aggregateCount":   len(aggregates),
		"snapshotCount":    len(snapshotByID),
		"participantCount": len(participants),
	})

	return SessionAggregatesResult{
		Aggregates:   aggregates,
		Snapshots:    snapshotByID,
		Participants: participants,
	}, nil
}
