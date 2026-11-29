package session

import (
	"context"
	"fmt"
	"oneTrick/api"
	"oneTrick/set"

	clog "github.com/Shannor/canonical-logger"
)

type sessionHydration struct {
	session          api.Session
	aggregates       []api.Aggregate
	snapshots        map[string]api.CharacterSnapshot
	participants     map[string]SessionParticipant
	ownerSnapIDs     []string
	companionSnapIDs []string
	verifiedByAgg    [][]verifiedCompanionLink
	cacheable        bool
}

func (s service) loadSessionHydration(ctx context.Context, sessionID string, logGroup string) (sessionHydration, error) {
	clog.WithGroupField(ctx, logGroup, "sessionId", sessionID)

	ses, err := s.store.GetDoc(ctx, sessionID)
	if err != nil {
		return sessionHydration{}, err
	}
	if ses.ID == "" {
		ses.ID = sessionID
	}
	cacheable := IsSessionCacheable(*ses, s.now())

	if len(ses.AggregateIDs) == 0 {
		clog.WithGroupFields(ctx, logGroup, clog.Fields{
			"aggregateCount":   0,
			"snapshotCount":    0,
			"participantCount": 0,
			"cacheable":        cacheable,
		})
		return sessionHydration{
			session:      *ses,
			aggregates:   []api.Aggregate{},
			snapshots:    map[string]api.CharacterSnapshot{},
			participants: map[string]SessionParticipant{},
			cacheable:    cacheable,
		}, nil
	}
	if s.aggregateService == nil {
		return sessionHydration{}, fmt.Errorf("aggregate service is not configured")
	}

	aggregates, err := s.aggregateService.GetAggregates(ctx, ses.AggregateIDs)
	if err != nil {
		return sessionHydration{}, err
	}

	ownerSnapSet := set.NewOrdered[string]()
	companionSnapSet := set.NewOrdered[string]()
	allSnapSet := set.NewOrdered[string]()
	companionChars := set.NewOrdered[string]()
	stampedMeta := make(map[string]companionParticipantMeta)
	companionSnapsByChar := make(map[string][]string)
	verifiedByAgg := make([][]verifiedCompanionLink, len(aggregates))

	for i, agg := range aggregates {
		if ownerLink, ok := agg.SnapshotLinks[ses.CharacterID]; ok && ownerLink.SnapshotID != nil && *ownerLink.SnapshotID != "" {
			ownerSnapSet.Add(*ownerLink.SnapshotID)
			allSnapSet.Add(*ownerLink.SnapshotID)
		}

		ownerPerf, ok := agg.Performance[ses.CharacterID]
		if !ok {
			continue
		}
		links := verifiedCompanionLinks(agg, *ses, ownerPerf.PlayerStats)
		verifiedByAgg[i] = links
		for _, cl := range links {
			companionChars.Add(cl.characterID)
			if cl.meta.userID != "" || cl.meta.displayName != "" || cl.meta.characterClass != "" || cl.meta.emblemURL != "" {
				stampedMeta[cl.characterID] = mergeParticipantMeta(stampedMeta[cl.characterID], cl.meta)
			}
			if cl.snapshotID != "" {
				companionSnapsByChar[cl.characterID] = append(companionSnapsByChar[cl.characterID], cl.snapshotID)
			}
		}
	}

	orderedCompanions := companionChars.ToSlice()
	missingCharIDs := make([]string, 0)
	for _, charID := range orderedCompanions {
		if meta, ok := stampedMeta[charID]; !ok || meta.userID == "" {
			missingCharIDs = append(missingCharIDs, charID)
		}
	}

	metaByChar := s.resolveParticipantMetadata(ctx, stampedMeta, missingCharIDs, logGroup)

	participants := make(map[string]SessionParticipant, len(orderedCompanions))
	for _, charID := range orderedCompanions {
		meta := metaByChar[charID]
		if meta.userID == "" || (ses.UserID != "" && meta.userID == ses.UserID) {
			continue
		}
		participants[charID] = SessionParticipant{
			UserID:         meta.userID,
			DisplayName:    meta.displayName,
			CharacterID:    charID,
			CharacterClass: meta.characterClass,
			EmblemURL:      meta.emblemURL,
		}
		for _, snapID := range companionSnapsByChar[charID] {
			companionSnapSet.Add(snapID)
			allSnapSet.Add(snapID)
		}
	}

	uniqueSnapshotIDs := allSnapSet.ToSlice()
	snapshotByID := make(map[string]api.CharacterSnapshot, len(uniqueSnapshotIDs))
	if len(uniqueSnapshotIDs) > 0 {
		if s.snapshotService == nil {
			return sessionHydration{}, fmt.Errorf("snapshot service is not configured")
		}
		snapshots, err := s.snapshotService.GetByIDs(ctx, uniqueSnapshotIDs)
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
		"cacheable":        cacheable,
	})

	return sessionHydration{
		session:          *ses,
		aggregates:       aggregates,
		snapshots:        snapshotByID,
		participants:     participants,
		ownerSnapIDs:     ownerSnapSet.ToSlice(),
		companionSnapIDs: companionSnapSet.ToSlice(),
		verifiedByAgg:    verifiedByAgg,
		cacheable:        cacheable,
	}, nil
}

func (s service) GetSessionAggregates(ctx context.Context, sessionID string) (SessionAggregatesResult, error) {
	hydrated, err := s.loadSessionHydration(ctx, sessionID, "sessionService.getSessionAggregates")
	if err != nil {
		return SessionAggregatesResult{}, err
	}

	return SessionAggregatesResult{
		Aggregates:   hydrated.aggregates,
		Snapshots:    hydrated.snapshots,
		Participants: hydrated.participants,
		Cacheable:    hydrated.cacheable,
	}, nil
}
