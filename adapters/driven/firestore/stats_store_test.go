package firestore

import (
	"context"
	"fmt"
	"oneTrick/api"
	"oneTrick/core/domain"
	"oneTrick/core/stats"
	"os"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
)

func TestFirestoreEmulatorStatsStoreProjectionAndNilPlayerStats(t *testing.T) {
	if os.Getenv("FIRESTORE_EMULATOR_HOST") == "" {
		t.Skip("FIRESTORE_EMULATOR_HOST not set; skipping Firestore emulator integration test")
	}

	ctx := context.Background()
	db, err := firestore.NewClient(ctx, "gruntt-destiny-test")
	if err != nil {
		t.Fatalf("failed to create emulator firestore client: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	runID := fmt.Sprintf("stats-store-%d", time.Now().UnixNano())
	userID := "user-" + runID
	charID := "char-" + runID
	otherCharID := "other-char-" + runID
	snapGood := "snap-good-" + runID
	snapPartial := "snap-partial-" + runID
	now := time.Now().UTC().Truncate(time.Millisecond)

	snapStore := NewSnapshotStore(db)
	var snapIDs []string
	var aggIDs []string
	t.Cleanup(func() {
		for _, id := range snapIDs {
			_ = snapStore.DeleteSnapshotAndHistory(context.Background(), id)
		}
		for _, id := range aggIDs {
			_, _ = db.Collection("aggregates").Doc(id).Delete(context.Background())
		}
	})

	seedSnap := func(id, name string) {
		s := domain.CharacterSnapshot{
			ID:          id,
			UserID:      userID,
			CharacterID: charID,
			Name:        name,
			Hash:        "hash-" + id,
			CreatedAt:   now,
			UpdatedAt:   now,
			Loadout:     domain.Loadout{},
		}
		if _, err := snapStore.Create(ctx, s); err != nil {
			t.Fatalf("failed seeding snapshot %s: %v", id, err)
		}
		snapIDs = append(snapIDs, id)
	}

	seedSnap(snapGood, "Good Loadout")
	seedSnap(snapPartial, "Partial Stats Loadout")

	aggStore := NewAggregateStore(db)
	seedAgg := func(agg domain.Aggregate) {
		if _, err := aggStore.Create(ctx, agg); err != nil {
			t.Fatalf("failed seeding aggregate %s: %v", agg.ID, err)
		}
		aggIDs = append(aggIDs, agg.ID)
	}
	statVal := func(v float64) domain.StatValuePair {
		return domain.StatValuePair{Value: v, Present: true}
	}

	// 1. Full rich Trials match with multiple lobby players, weapons, and extra stats
	seedAgg(domain.Aggregate{
		ID:           runID + "-agg-trials-win",
		ActivityID:   "act-1",
		CharacterIDs: []string{charID, otherCharID},
		SnapshotIDs:  []string{snapGood},
		SessionIDs:   []string{"sess-1"},
		CreatedAt:    now,
		ActivityDetails: domain.ActivityInfo{
			InstanceID:        "act-1",
			Period:            now,
			Location:          "Javelin-4",
			Activity:          "Trials of Osiris",
			Mode:              "Trials of Osiris",
			EstimatedGameMode: string(api.GameModeTrials),
		},
		SnapshotLinks: map[string]domain.SnapshotLink{
			charID: {
				CharacterID:      charID,
				SnapshotID:       snapGood,
				SessionID:        "sess-1",
				ConfidenceLevel:  domain.ConfidenceHigh,
				ConfidenceSource: domain.ConfidenceSourceSystem,
				CreatedAt:        now,
			},
			otherCharID: {
				CharacterID:      otherCharID,
				SnapshotID:       "other-snap",
				ConfidenceLevel:  domain.ConfidenceHigh,
				ConfidenceSource: domain.ConfidenceSourceSystem,
				CreatedAt:        now,
			},
		},
		Performance: map[string]domain.Performance{
			charID: {
				PlayerStats: domain.PlayerStats{
					Kills:    statVal(15.0),
					Deaths:   statVal(5.0),
					Assists:  statVal(4.0),
					Standing: statVal(0.0),
				},
				Weapons: map[string]domain.WeaponMetrics{
					"111": {ReferenceID: 111},
				},
				Extra: map[string]domain.UniqueStatValue{
					"precisionKills": {Basic: statVal(9.0)},
				},
			},
			otherCharID: {
				PlayerStats: domain.PlayerStats{
					Kills:    statVal(99.0),
					Deaths:   statVal(1.0),
					Standing: statVal(1.0),
				},
			},
		},
	})

	// 2. Regression case for production 500 panic: QuickPlay match with nil Standing (and nil Deaths/Assists)
	seedAgg(domain.Aggregate{
		ID:           runID + "-agg-nil-standing",
		ActivityID:   "act-2",
		CharacterIDs: []string{charID},
		SnapshotIDs:  []string{snapPartial},
		CreatedAt:    now,
		ActivityDetails: domain.ActivityInfo{
			InstanceID:        "act-2",
			Period:            now,
			Activity:          "Control",
			EstimatedGameMode: string(api.GameModeQuickPlay),
		},
		SnapshotLinks: map[string]domain.SnapshotLink{
			charID: {
				CharacterID:      charID,
				SnapshotID:       snapPartial,
				ConfidenceLevel:  domain.ConfidenceHigh,
				ConfidenceSource: domain.ConfidenceSourceSystem,
				CreatedAt:        now,
			},
		},
		Performance: map[string]domain.Performance{
			charID: {
				PlayerStats: domain.PlayerStats{
					Kills: statVal(8.0),
				},
			},
		},
	})

	// 3. Partial PlayerStats where Kills/Deaths/Assists/Standing all exist with nil Value pointers
	nilValuesDocID := runID + "-agg-nil-values"
	if _, err := db.Collection("aggregates").Doc(nilValuesDocID).Set(ctx, map[string]any{
		"id":           nilValuesDocID,
		"activityId":   "act-3",
		"characterIds": []string{charID},
		"snapshotIds":  []string{snapPartial},
		"createdAt":    now,
		"activityHistory": map[string]any{
			"instanceId":        "act-3",
			"period":            now,
			"activity":          "Control",
			"estimatedGameMode": string(api.GameModeQuickPlay),
		},
		"snapshotLinks": map[string]any{
			charID: map[string]any{
				"characterId":      charID,
				"snapshotId":       snapPartial,
				"confidenceLevel":  string(domain.ConfidenceHigh),
				"confidenceSource": string(domain.ConfidenceSourceSystem),
				"createdAt":        now,
			},
		},
		"performance": map[string]any{
			charID: map[string]any{
				"playerStats": map[string]any{
					"kills":    map[string]any{"value": nil},
					"deaths":   map[string]any{"value": 4.0},
					"assists":  map[string]any{"value": nil},
					"standing": map[string]any{"value": nil},
				},
			},
		},
	}); err != nil {
		t.Fatalf("failed seeding nil-values aggregate: %v", err)
	}
	aggIDs = append(aggIDs, nilValuesDocID)

	// 4. Unlinked match (empty SnapshotID) -> must be skipped
	seedAgg(domain.Aggregate{
		ID:           runID + "-agg-unlinked",
		ActivityID:   "act-4",
		CharacterIDs: []string{charID},
		CreatedAt:    now,
		ActivityDetails: domain.ActivityInfo{
			InstanceID:        "act-4",
			Period:            now,
			EstimatedGameMode: string(api.GameModeQuickPlay),
		},
		SnapshotLinks: map[string]domain.SnapshotLink{
			charID: {
				CharacterID:      charID,
				ConfidenceLevel:  domain.ConfidenceNoMatch,
				ConfidenceSource: domain.ConfidenceSourceSystem,
				CreatedAt:        now,
			},
		},
		Performance: map[string]domain.Performance{
			charID: {
				PlayerStats: domain.PlayerStats{
					Kills: statVal(20.0),
				},
			},
		},
	})

	// 5. Missing performance entry for charID -> must be skipped
	seedAgg(domain.Aggregate{
		ID:           runID + "-agg-missing-perf",
		ActivityID:   "act-5",
		CharacterIDs: []string{charID},
		SnapshotIDs:  []string{snapGood},
		CreatedAt:    now,
		ActivityDetails: domain.ActivityInfo{
			InstanceID:        "act-5",
			Period:            now,
			EstimatedGameMode: string(api.GameModeTrials),
		},
		SnapshotLinks: map[string]domain.SnapshotLink{
			charID: {
				CharacterID:      charID,
				SnapshotID:       snapGood,
				ConfidenceLevel:  domain.ConfidenceHigh,
				ConfidenceSource: domain.ConfidenceSourceSystem,
				CreatedAt:        now,
			},
		},
		Performance: map[string]domain.Performance{
			otherCharID: {
				PlayerStats: domain.PlayerStats{Kills: statVal(10.0)},
			},
		},
	})

	// 6. Explicit performance.<charID>.playerStats: null -> must be treated as missing performance, not a 0/0/0 loss
	nullPlayerStatsDocID := runID + "-agg-null-player-stats"
	if _, err := db.Collection("aggregates").Doc(nullPlayerStatsDocID).Set(ctx, map[string]any{
		"id":           nullPlayerStatsDocID,
		"activityId":   "act-6",
		"characterIds": []string{charID},
		"snapshotIds":  []string{snapGood},
		"createdAt":    now,
		"activityHistory": map[string]any{
			"instanceId":        "act-6",
			"period":            now,
			"estimatedGameMode": string(api.GameModeTrials),
		},
		"snapshotLinks": map[string]any{
			charID: map[string]any{
				"characterId": charID,
				"snapshotId":  snapGood,
			},
		},
		"performance": map[string]any{
			charID: map[string]any{
				"playerStats": nil,
			},
		},
	}); err != nil {
		t.Fatalf("failed seeding null-playerStats aggregate: %v", err)
	}
	aggIDs = append(aggIDs, nullPlayerStatsDocID)

	store := NewStatsStore(db)

	// Verify SelectPaths actually omits unprojected fields from the wire DocumentSnapshot.
	projDocs, err := store.buildCharacterMatchStatsQuery(charID, string(api.GameModeTrials)).Documents(ctx).GetAll()
	if err != nil {
		t.Fatalf("projected query failed: %v", err)
	}
	foundRich := false
	for _, d := range projDocs {
		if d.Ref.ID != runID+"-agg-trials-win" {
			continue
		}
		foundRich = true
		raw := d.Data()
		if _, hasHistory := raw["activityHistory"]; hasHistory {
			t.Fatalf("expected activityHistory omitted by SelectPaths projection, got keys %v", raw)
		}
		if _, hasCharIDs := raw["characterIds"]; hasCharIDs {
			t.Fatalf("expected characterIds omitted by SelectPaths projection, got keys %v", raw)
		}
		perfMap, ok := raw["performance"].(map[string]any)
		if !ok {
			t.Fatalf("expected performance map in projected doc, got %T", raw["performance"])
		}
		if _, hasOther := perfMap[otherCharID]; hasOther {
			t.Fatalf("expected other character performance omitted by projection, got %+v", perfMap)
		}
		charPerf, ok := perfMap[charID].(map[string]any)
		if !ok {
			t.Fatalf("expected character performance map, got %T", perfMap[charID])
		}
		if _, hasWeapons := charPerf["weapons"]; hasWeapons {
			t.Fatalf("expected weapons omitted by SelectPaths projection, got %+v", charPerf)
		}
		if _, hasExtra := charPerf["extra"]; hasExtra {
			t.Fatalf("expected extra omitted by SelectPaths projection, got %+v", charPerf)
		}
		linksMap, ok := raw["snapshotLinks"].(map[string]any)
		if !ok {
			t.Fatalf("expected snapshotLinks map in projected doc, got %T", raw["snapshotLinks"])
		}
		if _, hasOtherLink := linksMap[otherCharID]; hasOtherLink {
			t.Fatalf("expected other character snapshotLink omitted by projection, got %+v", linksMap)
		}
		charLink, ok := linksMap[charID].(map[string]any)
		if !ok {
			t.Fatalf("expected character snapshotLink map, got %T", linksMap[charID])
		}
		if _, hasConf := charLink["confidenceLevel"]; hasConf {
			t.Fatalf("expected non-snapshotId link fields omitted by projection, got %+v", charLink)
		}
	}
	if !foundRich {
		t.Fatalf("expected to find seeded rich Trials doc in projected query")
	}

	// Verify ListCharacterMatchStats with empty mode returns 3 valid matches (skipping unlinked, missing perf, and explicit playerStats: null).
	allMatches, err := store.ListCharacterMatchStats(ctx, charID, "")
	if err != nil {
		t.Fatalf("ListCharacterMatchStats(\"\") failed: %v", err)
	}
	if len(allMatches) != 3 {
		t.Fatalf("expected 3 valid projected match stats, got %d: %+v", len(allMatches), allMatches)
	}

	// Verify Trials mode filter returns only the 1 valid Trials match (and skips explicit playerStats: null).
	trialsMatches, err := store.ListCharacterMatchStats(ctx, charID, string(api.GameModeTrials))
	if err != nil {
		t.Fatalf("ListCharacterMatchStats(trials) failed: %v", err)
	}
	if len(trialsMatches) != 1 || trialsMatches[0].SnapshotID != snapGood || trialsMatches[0].Kills != 15 || trialsMatches[0].Deaths != 5 || trialsMatches[0].Assists != 4 || !trialsMatches[0].Won {
		t.Fatalf("unexpected Trials match stats: %+v", trialsMatches)
	}

	// Verify end-to-end GetBestPerformingLoadouts handles nil PlayerStats without panicking and does NOT count nil Standing as a win.
	statsSvc := stats.NewService(store, aggStore, snapStore, nil, nil)

	loadouts, perfStats, counts, err := statsSvc.GetBestPerformingLoadouts(ctx, charID, string(api.GameModeAll), 5, 1)
	if err != nil {
		t.Fatalf("GetBestPerformingLoadouts failed: %v", err)
	}
	if len(loadouts) != 2 || loadouts[0].ID != snapGood || loadouts[1].ID != snapPartial {
		t.Fatalf("expected [snapGood (3.0 KD), snapPartial (2.0 KD)], got %+v", loadouts)
	}
	if counts[snapGood] != 1 {
		t.Fatalf("expected 1 counted game for snapGood (excluding null playerStats doc), got %d", counts[snapGood])
	}
	if counts[snapPartial] != 2 {
		t.Fatalf("expected 2 counted games for snapPartial, got %d", counts[snapPartial])
	}
	if perfStats[snapPartial].Kills.Value != 8 || perfStats[snapPartial].Deaths.Value != 4 || perfStats[snapPartial].KD.Value != 2.0 {
		t.Fatalf("unexpected snapPartial stats: %+v", perfStats[snapPartial])
	}
	if perfStats[snapPartial].Standing.Value != 0.0 {
		t.Fatalf("expected 0.0 win rate when Standing is nil, got %v", perfStats[snapPartial].Standing.Value)
	}
	if perfStats[snapGood].Standing.Value != 1.0 {
		t.Fatalf("expected 1.0 win rate for snapGood, got %v", perfStats[snapGood].Standing.Value)
	}

	// 7. Legacy aggregate with stale/missing snapshotIds must still be returned by StreamComparisonMatches.
	legacyDocID := runID + "-agg-legacy-stale-snapshot-ids"
	if _, err := db.Collection("aggregates").Doc(legacyDocID).Set(ctx, map[string]any{
		"id":           legacyDocID,
		"activityId":   "act-legacy",
		"characterIds": []string{charID},
		"snapshotIds":  []string{"stale-snapshot-id"},
		"createdAt":    now,
		"activityHistory": map[string]any{
			"instanceId":        "act-legacy",
			"period":            now,
			"location":          "Burnout",
			"estimatedGameMode": string(api.GameModeTrials),
		},
		"snapshotLinks": map[string]any{
			charID: map[string]any{
				"characterId": charID,
				"snapshotId":  snapGood,
			},
		},
		"performance": map[string]any{
			charID: map[string]any{
				"fireteamContext": string(domain.FireteamSolo),
				"playerStats": map[string]any{
					"kills":    map[string]any{"value": 10.0},
					"deaths":   map[string]any{"value": 2.0},
					"assists":  map[string]any{"value": 1.0},
					"standing": map[string]any{"value": 0.0},
				},
			},
		},
	}); err != nil {
		t.Fatalf("failed seeding legacy stale-snapshotIds aggregate: %v", err)
	}
	aggIDs = append(aggIDs, legacyDocID)

	var streamed []stats.ComparisonMatch
	if err := store.StreamComparisonMatches(ctx, charID, string(api.GameModeTrials), []string{snapGood}, func(match stats.ComparisonMatch) {
		streamed = append(streamed, match)
	}); err != nil {
		t.Fatalf("StreamComparisonMatches failed: %v", err)
	}
	if len(streamed) != 2 {
		t.Fatalf("expected 2 Trials comparison matches including legacy stale snapshotIds doc, got %d: %+v", len(streamed), streamed)
	}

	// 8. StreamMergedLoadoutMatches projects snapshotId, originalSnapshotId, and period (including legacy docs missing snapshotIds).
	mergedDocID := runID + "-agg-merged-source"
	mergedPeriod := now.Add(2 * time.Minute)
	if _, err := db.Collection("aggregates").Doc(mergedDocID).Set(ctx, map[string]any{
		"id":           mergedDocID,
		"activityId":   "act-merged",
		"characterIds": []string{charID},
		"createdAt":    mergedPeriod,
		"activityHistory": map[string]any{
			"instanceId": "act-merged",
			"period":     mergedPeriod,
		},
		"snapshotLinks": map[string]any{
			charID: map[string]any{
				"characterId":        charID,
				"snapshotId":         snapGood,
				"originalSnapshotId": snapPartial,
			},
		},
	}); err != nil {
		t.Fatalf("failed seeding merged source aggregate: %v", err)
	}
	aggIDs = append(aggIDs, mergedDocID)

	var mergedMatches []stats.MergedLoadoutMatch
	queryIDs := make([]string, 0, snapshotInBatchSize+2)
	// Place snapGood in both chunks to catch missing deduplication, and snapPartial only in chunk 2 to catch skipped batches.
	queryIDs = append(queryIDs, snapGood)
	for i := range snapshotInBatchSize - 1 {
		queryIDs = append(queryIDs, fmt.Sprintf("unused-snap-%d", i))
	}
	queryIDs = append(queryIDs, snapGood, snapPartial)
	if err := store.StreamMergedLoadoutMatches(ctx, charID, queryIDs, func(match stats.MergedLoadoutMatch) {
		mergedMatches = append(mergedMatches, match)
	}); err != nil {
		t.Fatalf("StreamMergedLoadoutMatches failed: %v", err)
	}
	foundMergedCount := 0
	foundGoodCount := 0
	foundPartialCount := 0
	for _, m := range mergedMatches {
		switch m.SnapshotID {
		case snapGood:
			foundGoodCount++
			if m.OriginalSnapshotID == snapPartial && m.Period.Equal(mergedPeriod) {
				foundMergedCount++
			}
		case snapPartial:
			foundPartialCount++
		}
	}
	if foundMergedCount != 1 || foundGoodCount != 5 || foundPartialCount != 2 {
		t.Fatalf("unexpected chunked match counts: merged=%d (want 1), good=%d (want 5), partial=%d (want 2); matches=%+v",
			foundMergedCount, foundGoodCount, foundPartialCount, mergedMatches)
	}
}
