package firestore

import (
	"fmt"
	"maps"
	"oneTrick/adapters/driven/firestore/snapshotmetrics"
	"oneTrick/core/stats"
	"oneTrick/ptr"
	"oneTrick/utils"
	"slices"

	"cloud.google.com/go/firestore"
)

type snapshotMatchContribution struct {
	match stats.CharacterMatchStat
	mode  string
}

func clearAllSnapshotMetricsLinks(p *projectedStatsAggregateDoc) {
	p.SnapshotLinks = nil
}

func clearSnapshotMetricsLinks(ids []string) func(*projectedStatsAggregateDoc) {
	if len(ids) == 0 {
		return nil
	}
	return func(p *projectedStatsAggregateDoc) {
		for _, id := range ids {
			delete(p.SnapshotLinks, id)
		}
	}
}

func updateSessionDetachMetricsLinks(clearSessionCharIDs, removeCharIDs []string) func(*projectedStatsAggregateDoc) {
	if len(clearSessionCharIDs) == 0 && len(removeCharIDs) == 0 {
		return nil
	}
	return func(p *projectedStatsAggregateDoc) {
		for _, id := range clearSessionCharIDs {
			link, ok := p.SnapshotLinks[id]
			if !ok {
				continue
			}
			link.SessionID = ""
			p.SnapshotLinks[id] = link
		}
		for _, id := range removeCharIDs {
			delete(p.SnapshotLinks, id)
		}
	}
}

func (p projectedStatsAggregateDoc) contributions() map[string]snapshotMatchContribution {
	matches := make(map[string]snapshotMatchContribution, len(p.CharacterIDs))
	for _, characterID := range p.CharacterIDs {
		if characterID == "" {
			continue
		}
		if match, status := p.matchStat(characterID); status == statsDecodeStatusOK {
			matches[characterID] = snapshotMatchContribution{match, p.Activity.EstimatedGameMode}
		}
	}
	return matches
}

func projectAggregateMetrics(raw aggregateDoc) projectedStatsAggregateDoc {
	p := projectedStatsAggregateDoc{
		CharacterIDs:  raw.CharacterIDs,
		Activity:      projectedStatsActivityDoc{EstimatedGameMode: ptr.Deref(raw.ActivityHistory.EstimatedGameMode)},
		SnapshotLinks: make(map[string]projectedStatsLinkDoc, len(raw.SnapshotLinks)),
		Performance:   make(map[string]projectedStatsPerfDoc, len(raw.Performance)),
	}
	for id, link := range raw.SnapshotLinks {
		p.SnapshotLinks[id] = projectedStatsLinkDoc{
			SnapshotID:      ptr.Deref(link.SnapshotID),
			SessionID:       ptr.Deref(link.SessionID),
			ConfidenceLevel: link.ConfidenceLevel,
		}
	}
	for id, perf := range raw.Performance {
		p.Performance[id] = projectMetricsPerformance(perf.PlayerStats)
	}
	return p
}

func projectMetricsPerformance(raw playerStatsDoc) projectedStatsPerfDoc {
	value := func(stat *statsValuePairDoc) *float64 {
		if stat == nil {
			return nil
		}
		return stat.Value
	}
	return projectedStatsPerfDoc{PlayerStats: &projectedStatsPlayerStatsDoc{
		Kills:    projectedStatValueDoc{Value: ptr.Deref(value(raw.Kills))},
		Deaths:   projectedStatValueDoc{Value: ptr.Deref(value(raw.Deaths))},
		Assists:  projectedStatValueDoc{Value: ptr.Deref(value(raw.Assists))},
		Standing: projectedOptionalStatValueDoc{Value: value(raw.Standing)},
	}}
}

func (s *AggregateStore) changeSnapshotMetrics(tx *firestore.Transaction, doc *firestore.DocumentSnapshot, change func(*projectedStatsAggregateDoc)) error {
	var p projectedStatsAggregateDoc
	if doc != nil && doc.Exists() {
		if err := doc.DataTo(&p); err != nil {
			return fmt.Errorf("decode aggregate snapshot metrics: %w", err)
		}
	}
	before := p.contributions()
	change(&p)
	after := p.contributions()
	return s.writeSnapshotMetricDeltas(tx, before, after)
}

func (s *AggregateStore) writeSnapshotMetricDeltas(tx *firestore.Transaction, before, after map[string]snapshotMatchContribution) error {
	ids := utils.UnionNonZero(slices.Collect(maps.Keys(before)), slices.Collect(maps.Keys(after)))
	slices.Sort(ids)
	changed := make([]string, 0, len(ids))
	for _, id := range ids {
		if before[id] != after[id] {
			changed = append(changed, id)
		}
	}
	if len(changed) == 0 {
		return nil
	}
	syncEpoch, syncing, err := snapshotmetrics.SyncEpoch(tx.Get(snapshotmetrics.SyncRef(s.db)))
	if err != nil || syncing {
		return err
	}
	epoch := snapshotMetricsEpoch(s.snapshotMetricsEpoch, syncEpoch)
	refs := make([]*firestore.DocumentRef, 0, len(changed))
	for _, id := range changed {
		refs = append(refs, snapshotMetricsRefForEpoch(s.db, id, epoch))
	}
	docs, err := tx.GetAll(refs)
	if err != nil {
		return fmt.Errorf("read snapshot metrics for update: %w", err)
	}
	var writes []snapshotMetricsWrite
	var cold []*firestore.DocumentRef
	for i, doc := range docs {
		stored, err := readSnapshotMetricsDoc(doc)
		if err != nil {
			return err
		}
		if stored.isColdOrStale() {
			cold = append(cold, doc.Ref)
			continue
		}
		deltaWrites, err := planSnapshotMetricDelta(tx, doc.Ref, stored, before[changed[i]], after[changed[i]])
		if err != nil {
			return err
		}
		writes = append(writes, deltaWrites...)
	}
	if !snapshotMetricsWritesFit(writes, cold) {
		return fmt.Errorf("aggregate snapshot metrics exceed the Firestore commit budget")
	}
	// Firestore transactions require every read to precede the first write.
	for _, write := range writes {
		if err := tx.Set(write.ref, write.data); err != nil {
			return err
		}
	}
	for _, ref := range cold {
		// Advance the version so an in-flight initialization cannot publish
		// totals scanned before this aggregate change.
		if err := tx.Set(ref, map[string]any{"updatedAt": firestore.ServerTimestamp}); err != nil {
			return err
		}
	}
	return nil
}

func planSnapshotMetricDelta(tx *firestore.Transaction, ref *firestore.DocumentRef, stored snapshotMetricsDoc, before, after snapshotMatchContribution) ([]snapshotMetricsWrite, error) {
	if stored.Generation == "" {
		totals, err := stored.decodeTotals()
		if err != nil {
			return nil, err
		}
		totals.applyMatch(before, false)
		totals.applyMatch(after, true)
		return planSnapshotMetricsWrites(ref, nil, "", totals)
	}

	shards := snapshotMetricsShards(ref, stored.Generation)
	reads := make(map[string]snapshotMetricsDoc)
	changed := make(map[string]snapshotTotalsByMode)
	for i, contribution := range [2]snapshotMatchContribution{before, after} {
		if contribution.match.SnapshotID == "" {
			continue
		}
		prefix, leaf, err := snapshotMetricsLeaf(tx, shards, contribution.match.SnapshotID, reads)
		if err != nil {
			return nil, err
		}
		totals := changed[prefix]
		if totals == nil {
			totals, err = leaf.decodeTotals()
			if err != nil {
				return nil, err
			}
			if totals == nil {
				return nil, fmt.Errorf("snapshot metrics shard %s is missing totals", prefix)
			}
			changed[prefix] = totals
		}
		totals.applyMatch(contribution, i == 1)
	}
	var writes []snapshotMetricsWrite
	for _, prefix := range slices.Sorted(maps.Keys(changed)) {
		planned, err := planSnapshotMetricsWrites(shards.Doc(prefix), shards, prefix, changed[prefix])
		if err != nil {
			return nil, err
		}
		writes = append(writes, planned...)
	}
	return writes, nil
}

func (t snapshotTotalsByMode) applyMatch(c snapshotMatchContribution, add bool) {
	if c.match.SnapshotID == "" {
		return
	}
	t.applyMatchInMode(c.match, "", add)
	if c.mode != "" {
		t.applyMatchInMode(c.match, c.mode, add)
	}
}

func (t snapshotTotalsByMode) applyMatchInMode(match stats.CharacterMatchStat, mode string, add bool) {
	snapshots := t[mode]
	if add {
		if snapshots == nil {
			snapshots = make(map[string]snapshotMetricsEntry)
			t[mode] = snapshots
		}
		entry := snapshots[match.SnapshotID]
		entry.Totals = entry.Totals.WithMatch(match)
		if match.SessionID != "" {
			if entry.SessionMatches == nil {
				entry.SessionMatches = make(map[string]int)
			}
			entry.SessionMatches[match.SessionID]++
		}
		snapshots[match.SnapshotID] = entry
		return
	}
	entry := snapshots[match.SnapshotID]
	entry.Totals = entry.Totals.WithoutMatch(match)
	if match.SessionID != "" && len(entry.SessionMatches) > 0 {
		if count := entry.SessionMatches[match.SessionID] - 1; count > 0 {
			entry.SessionMatches[match.SessionID] = count
		} else {
			delete(entry.SessionMatches, match.SessionID)
		}
		if len(entry.SessionMatches) == 0 {
			entry.SessionMatches = nil
		}
	}
	if entry.Totals.Games > 0 {
		snapshots[match.SnapshotID] = entry
	} else {
		delete(snapshots, match.SnapshotID)
		if len(snapshots) == 0 {
			delete(t, mode)
		}
	}
}
