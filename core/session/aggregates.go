package session

import (
	"context"
	"fmt"
	"oneTrick/core/domain"
	"oneTrick/set"

	clog "github.com/Shannor/canonical-logger"
)

type sessionHydration struct {
	session domain.Session
	SessionAggregatesResult
	verifiedByAggregate [][]domain.VerifiedCompanionLink
}

func (s *service) GetSessionAggregates(ctx context.Context, sessionID string) (SessionAggregatesResult, error) {
	hydrated, err := s.loadSessionHydration(ctx, sessionID, "sessionService.getSessionAggregates")
	return hydrated.SessionAggregatesResult, err
}

func (s *service) loadSessionHydration(ctx context.Context, sessionID, logGroup string) (sessionHydration, error) {
	clog.WithGroupField(ctx, logGroup, "sessionId", sessionID)

	ses, err := s.store.Get(ctx, sessionID)
	if err != nil {
		return sessionHydration{}, err
	}
	if ses.ID == "" {
		ses.ID = sessionID
	}
	if len(ses.AggregateIDs) == 0 {
		clog.WithGroupFields(ctx, logGroup, clog.Fields{
			"aggregateCount":   0,
			"snapshotCount":    0,
			"participantCount": 0,
		})
		return sessionHydration{
			session: ses,
			SessionAggregatesResult: SessionAggregatesResult{
				Aggregates:   []domain.Aggregate{},
				Snapshots:    map[string]domain.CharacterSnapshot{},
				Participants: map[string]SessionParticipant{},
			},
		}, nil
	}
	if s.aggregates == nil {
		return sessionHydration{}, fmt.Errorf("aggregate store is not configured")
	}

	aggregates, err := s.aggregates.ListByIDs(ctx, ses.AggregateIDs)
	if err != nil {
		return sessionHydration{}, err
	}
	domain.SortAggregatesChronological(aggregates)

	snapshotIDs := set.NewOrdered[string]()
	companionChars := set.NewOrdered[string]()
	stampedMeta := make(map[string]domain.ParticipantMeta)
	companionSnapIDs := make(map[string][]string)

	verifiedByAggregate := make([][]domain.VerifiedCompanionLink, len(aggregates))
	for i, agg := range aggregates {
		if ownerLink, ok := agg.SnapshotLinks[ses.CharacterID]; ok && ownerLink.SnapshotID != "" {
			snapshotIDs.Add(ownerLink.SnapshotID)
		}

		ownerPerf, ok := agg.Performance[ses.CharacterID]
		if !ok {
			continue
		}
		links := domain.VerifiedCompanionLinks(agg, ses, ownerPerf.PlayerStats)
		verifiedByAggregate[i] = links
		for _, cl := range links {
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

	metaByChar := resolveParticipantMetadata(ctx, s.users, stampedMeta, missingCharIDs, logGroup)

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
			return sessionHydration{}, fmt.Errorf("snapshot reader is not configured")
		}
		snapshots, err := s.snapshots.GetByIDs(ctx, uniqueSnapshotIDs)
		if err != nil {
			return sessionHydration{}, err
		}
		for _, snap := range snapshots {
			snapshotByID[snap.ID] = snap
		}
	}

	clog.WithGroupFields(ctx, logGroup, clog.Fields{
		"aggregateCount":   len(aggregates),
		"snapshotCount":    len(snapshotByID),
		"participantCount": len(participants),
	})

	return sessionHydration{
		session: ses,
		SessionAggregatesResult: SessionAggregatesResult{
			Aggregates:   aggregates,
			Snapshots:    snapshotByID,
			Participants: participants,
		},
		verifiedByAggregate: verifiedByAggregate,
	}, nil
}
