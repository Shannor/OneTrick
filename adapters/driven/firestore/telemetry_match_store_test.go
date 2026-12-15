package firestore

import (
	"context"
	"fmt"
	"oneTrick/core/domain"
	"oneTrick/core/gamemode"
	"oneTrick/core/inventory"
	coretelemetry "oneTrick/core/telemetry"
	"os"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
)

func TestExtractRawWeaponKills(t *testing.T) {
	weapons := map[string]projectedWeaponDoc{
		"1001": {
			ReferenceID:         new(int64(1001)),
			BucketHash:          new(int64(inventory.Kinetic)),
			ItemTypeDisplayName: new("Hand Cannon"),
			Display:             &projectedWeaponDisplayDoc{Name: "  ", Icon: new("https://www.bungie.net")},
			ItemProperties: &projectedWeaponPropsDoc{
				BaseItemInfo: projectedWeaponBaseInfoDoc{
					ItemHash:                   1001,
					Name:                       "Rose",
					Icon:                       new("/rose.png"),
					ItemTypeAndTierDisplayName: "Legendary Hand Cannon",
				},
			},
			Stats: map[string]projectedWeaponStatDoc{
				"uniqueWeaponKills":          {Basic: projectedStatValueDoc{Value: 8}},
				"uniqueWeaponPrecisionKills": {Basic: projectedStatValueDoc{Value: 5}},
			},
		},
		"2002": {
			Display: &projectedWeaponDisplayDoc{Name: "Fallback Key Shotgun"},
			ItemProperties: &projectedWeaponPropsDoc{
				BaseItemInfo: projectedWeaponBaseInfoDoc{
					ItemHash: 9999, // mismatched hash should be ignored
					Name:     "Wrong Weapon",
					TierType: 6,
				},
			},
			Stats: map[string]projectedWeaponStatDoc{
				"stat0": {Name: "uniqueWeaponKills", Basic: projectedStatValueDoc{Value: 3}},
				"stat1": {Name: "uniqueWeaponPrecisionKills", Basic: projectedStatValueDoc{Value: 2}},
			},
		},
		"3003": {
			ReferenceID: new(int64(3003)),
			Stats: map[string]projectedWeaponStatDoc{
				"uniqueWeaponKills": {Basic: projectedStatValueDoc{Value: 0}},
			},
		},
	}

	got := extractRawWeaponKills(weapons)
	if len(got) != 2 {
		t.Fatalf("expected 2 positive weapon kills, got %+v", got)
	}
	byHash := make(map[int64]coretelemetry.RawWeaponKill, len(got))
	for _, wk := range got {
		byHash[wk.ItemHash] = wk
	}
	w1 := byHash[1001]
	if w1.Kills != 8 || w1.PrecisionKills != 5 || w1.Name != "Rose" || w1.Icon != "https://www.bungie.net/rose.png" ||
		w1.BucketHash != inventory.Kinetic || w1.ItemTypeDisplayName != "Hand Cannon" ||
		w1.TierType != domain.LegendaryTierType {
		t.Fatalf("unexpected weapon 1001: %+v", w1)
	}
	w2 := byHash[2002]
	if w2.Kills != 3 || w2.PrecisionKills != 2 || w2.Name != "Fallback Key Shotgun" || w2.TierType != 0 {
		t.Fatalf("unexpected weapon 2002 (mismatched baseInfo should be ignored): %+v", w2)
	}
}

func TestFirestoreEmulatorTelemetryStoreAndService(t *testing.T) {
	if os.Getenv("FIRESTORE_EMULATOR_HOST") == "" {
		t.Skip("FIRESTORE_EMULATOR_HOST not set; skipping Firestore emulator integration test")
	}

	ctx := context.Background()
	db, err := firestore.NewClient(ctx, "gruntt-destiny-test")
	if err != nil {
		t.Fatalf("failed to create emulator firestore client: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	runID := fmt.Sprintf("tel-%d", time.Now().UnixNano())
	userID := "user-" + runID
	charID := "char-" + runID
	otherCharID := "other-char-" + runID
	snapActiveID := "snap-active-" + runID
	snapArchivedID := "snap-archived-" + runID
	snapTargetID := "snap-target-" + runID
	base := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)

	var aggIDs []string
	var snapIDs []string
	t.Cleanup(func() {
		_, _ = db.Collection("users").Doc(userID).Delete(context.Background())
		for _, id := range snapIDs {
			_, _ = db.Collection("snapshots").Doc(id).Delete(context.Background())
		}
		for _, id := range aggIDs {
			_, _ = db.Collection("aggregates").Doc(id).Delete(context.Background())
		}
	})

	_, err = db.Collection("users").Doc(userID).Set(ctx, toUserDoc(domain.User{
		ID:                  userID,
		MemberID:            "member-" + runID,
		PrimaryMembershipID: "primary-" + runID,
		DisplayName:         "TelemetryGuardian",
		CharacterIDs:        []string{charID},
		CreatedAt:           base,
	}))
	if err != nil {
		t.Fatalf("failed seeding user: %v", err)
	}

	snapStore := NewSnapshotStore(db)
	seedSnap := func(s domain.CharacterSnapshot) {
		if _, err := snapStore.Create(ctx, s); err != nil {
			t.Fatalf("failed seeding snapshot %s: %v", s.ID, err)
		}
		snapIDs = append(snapIDs, s.ID)
	}

	seedSnap(domain.CharacterSnapshot{
		ID:          snapActiveID,
		UserID:      userID,
		CharacterID: charID,
		Name:        "Solar Hand Cannon",
		Hash:        "hash-active-" + runID,
		CreatedAt:   base,
		UpdatedAt:   base,
		Loadout:     domain.Loadout{},
	})
	seedSnap(domain.CharacterSnapshot{
		ID:          snapTargetID,
		UserID:      userID,
		CharacterID: charID,
		Name:        "Void Pulse Target",
		Hash:        "hash-target-" + runID,
		CreatedAt:   base,
		UpdatedAt:   base,
		Loadout:     domain.Loadout{},
	})
	seedSnap(domain.CharacterSnapshot{
		ID:           snapArchivedID,
		UserID:       userID,
		CharacterID:  charID,
		Name:         "Archived Void Pulse",
		Hash:         "hash-archived-" + runID,
		CreatedAt:    base,
		UpdatedAt:    base,
		Loadout:      domain.Loadout{},
		MergedIntoID: snapTargetID,
	})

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

	seedAgg(domain.Aggregate{
		ID:           runID + "-agg-1",
		ActivityID:   "act-1",
		CharacterIDs: []string{charID, otherCharID},
		SnapshotIDs:  []string{snapActiveID},
		SessionIDs:   []string{"sess-1"},
		CreatedAt:    base.Add(40 * time.Minute),
		ActivityDetails: domain.ActivityInfo{
			InstanceID:        "act-1",
			Period:            base.Add(40 * time.Minute),
			Location:          "Javelin-4",
			Activity:          "Trials of Osiris",
			Mode:              "Trials of Osiris",
			EstimatedGameMode: gamemode.Trials,
		},
		Performance: map[string]domain.Performance{
			charID: {
				PlayerStats: domain.PlayerStats{
					Kills:      statVal(14.0),
					Deaths:     statVal(5.0),
					Assists:    statVal(6.0),
					Standing:   statVal(0.0),
					TimePlayed: statVal(512.0),
				},
				Weapons: map[string]domain.WeaponMetrics{
					"12345": {
						ReferenceID:         12345,
						BucketHash:          inventory.Kinetic,
						ItemTypeDisplayName: "Hand Cannon",
						Display: domain.WeaponDisplay{
							Name: "Ace of Spades",
							Icon: "/icons/ace.png",
						},
						Stats: map[string]domain.UniqueStatValue{
							"uniqueWeaponKills": {Basic: statVal(9.0)},
						},
					},
				},
				Extra: map[string]domain.UniqueStatValue{
					"precisionKills": {Basic: statVal(9.0)},
				},
			},
			otherCharID: {
				PlayerStats: domain.PlayerStats{
					Kills:    statVal(1.0),
					Deaths:   statVal(99.0),
					Standing: statVal(1.0),
				},
			},
		},
		SnapshotLinks: map[string]domain.SnapshotLink{
			charID: {
				CharacterID:      charID,
				SnapshotID:       snapActiveID,
				SessionID:        "sess-1",
				ConfidenceLevel:  domain.ConfidenceHigh,
				ConfidenceSource: domain.ConfidenceSourceSystem,
				CreatedAt:        base.Add(40 * time.Minute),
			},
			otherCharID: {
				CharacterID:      otherCharID,
				SnapshotID:       "other-snap",
				ConfidenceLevel:  domain.ConfidenceHigh,
				ConfidenceSource: domain.ConfidenceSourceSystem,
				CreatedAt:        base.Add(40 * time.Minute),
			},
		},
	})

	seedAgg(domain.Aggregate{
		ID:           runID + "-agg-2",
		ActivityID:   "act-2",
		CharacterIDs: []string{charID},
		SnapshotIDs:  []string{snapArchivedID},
		CreatedAt:    base.Add(30 * time.Minute),
		ActivityDetails: domain.ActivityInfo{
			InstanceID: "act-2",
			Period:     base.Add(30 * time.Minute),
			Location:   "Burnout",
			Activity:   "Trials of Osiris",
			Mode:       "Trials of Osiris",
		},
		Performance: map[string]domain.Performance{
			charID: {
				PlayerStats: domain.PlayerStats{
					Kills:    statVal(8.0),
					Deaths:   statVal(7.0),
					Assists:  statVal(3.0),
					Standing: statVal(1.0),
				},
			},
		},
		SnapshotLinks: map[string]domain.SnapshotLink{
			charID: {
				CharacterID:      charID,
				SnapshotID:       snapArchivedID,
				ConfidenceLevel:  domain.ConfidenceMedium,
				ConfidenceSource: domain.ConfidenceSourceSystem,
				CreatedAt:        base.Add(30 * time.Minute),
			},
		},
	})

	seedAgg(domain.Aggregate{
		ID:           runID + "-agg-3",
		ActivityID:   "act-3",
		CharacterIDs: []string{charID},
		CreatedAt:    base.Add(20 * time.Minute),
		ActivityDetails: domain.ActivityInfo{
			InstanceID:        "act-3",
			Period:            base.Add(20 * time.Minute),
			Location:          "Endless Vale",
			Activity:          "Control",
			EstimatedGameMode: gamemode.QuickPlay,
		},
		Performance: map[string]domain.Performance{
			charID: {
				PlayerStats: domain.PlayerStats{
					Kills:    statVal(22.0),
					Deaths:   statVal(11.0),
					Assists:  statVal(5.0),
					Standing: statVal(0.0),
				},
			},
		},
		SnapshotLinks: map[string]domain.SnapshotLink{
			charID: {
				CharacterID:      charID,
				ConfidenceLevel:  domain.ConfidenceNoMatch,
				ConfidenceSource: domain.ConfidenceSourceSystem,
				CreatedAt:        base.Add(20 * time.Minute),
			},
		},
	})

	seedAgg(domain.Aggregate{
		ID:           runID + "-agg-corrupt",
		ActivityID:   "act-corrupt",
		CharacterIDs: []string{charID},
		CreatedAt:    base.Add(10 * time.Minute),
		ActivityDetails: domain.ActivityInfo{
			InstanceID:        "act-corrupt",
			Period:            base.Add(10 * time.Minute),
			Location:          "Dead Cliffs",
			Activity:          "Control",
			EstimatedGameMode: gamemode.QuickPlay,
		},
		Performance: map[string]domain.Performance{
			otherCharID: {
				PlayerStats: domain.PlayerStats{Kills: statVal(5.0)},
			},
		},
		SnapshotLinks: map[string]domain.SnapshotLink{},
	})

	userStore := NewUserStore(db)
	store := NewTelemetryMatchStore(db)
	manifestStore := NewManifestStore(db)
	svc := coretelemetry.NewService(userStore, snapStore, store, manifestStore)

	t.Run("character-wide fast path non-truncated skips corrupt doc and normalizes archived snapshot", func(t *testing.T) {
		res, err := svc.GetCharacterTelemetry(ctx, coretelemetry.Query{
			UserID:      "primary-" + runID,
			CharacterID: charID,
			Limit:       10,
		})
		if err != nil {
			t.Fatalf("GetCharacterTelemetry failed: %v", err)
		}
		if res.TotalCount != 3 || res.Truncated {
			t.Fatalf("expected totalCount=3 truncated=false, got total=%d truncated=%v", res.TotalCount, res.Truncated)
		}
		if len(res.Matches) != 3 {
			t.Fatalf("expected 3 matches, got %d", len(res.Matches))
		}
		if res.Matches[0].ActivityID != "act-3" || res.Matches[1].ActivityID != "act-2" || res.Matches[2].ActivityID != "act-1" {
			t.Fatalf("unexpected ordering: %+v", res.Matches)
		}
		if res.Matches[0].SnapshotID != "" || res.Matches[0].SnapshotConfidence != coretelemetry.ConfidenceNoMatch || !res.Matches[0].Won {
			t.Fatalf("unexpected act-3: %+v", res.Matches[0])
		}
		if res.Matches[1].EstimatedGameMode != coretelemetry.GameModeTrials || res.Matches[1].SnapshotID != snapTargetID || res.Matches[1].OriginalSnapshotID != snapArchivedID || res.Matches[1].HasTimePlayedSeconds || res.Matches[1].Won {
			t.Fatalf("unexpected act-2: %+v", res.Matches[1])
		}
		if res.Matches[2].SnapshotID != snapActiveID || res.Matches[2].TimePlayedSeconds != 512 || !res.Matches[2].HasTimePlayedSeconds || res.Matches[2].SessionID != "sess-1" || !res.Matches[2].Won || res.Matches[2].WeaponKills[12345] != 9 {
			t.Fatalf("unexpected act-1: %+v", res.Matches[2])
		}
		if len(res.Snapshots) != 3 || res.Snapshots[snapActiveID].Name != "Solar Hand Cannon" || res.Snapshots[snapTargetID].Name != "Void Pulse Target" || res.Snapshots[snapArchivedID].Name != "Archived Void Pulse" {
			t.Fatalf("unexpected snapshots map: %+v", res.Snapshots)
		}
		if w, ok := res.Weapons[12345]; !ok || w.Name != "Ace of Spades" || w.BucketHash != inventory.Kinetic || w.ItemTypeDisplayName != "Hand Cannon" {
			t.Fatalf("unexpected weapons dictionary: %+v", res.Weapons)
		}
	})

	t.Run("character-wide fast path truncated triggers Firestore WithCount aggregation", func(t *testing.T) {
		res, err := svc.GetCharacterTelemetry(ctx, coretelemetry.Query{
			UserID:      userID,
			CharacterID: charID,
			Limit:       2,
		})
		if err != nil {
			t.Fatalf("GetCharacterTelemetry failed: %v", err)
		}
		if !res.Truncated || len(res.Matches) != 2 {
			t.Fatalf("expected truncated=true len=2, got truncated=%v len=%d", res.Truncated, len(res.Matches))
		}
		if res.TotalCount < 3 {
			t.Fatalf("expected totalCount >= 3, got %d", res.TotalCount)
		}
		if res.Matches[0].ActivityID != "act-2" || res.Matches[1].ActivityID != "act-1" {
			t.Fatalf("expected most recent 2 matches [act-2 act-1], got [%s %s]", res.Matches[0].ActivityID, res.Matches[1].ActivityID)
		}
	})

	t.Run("gameMode filter includes legacy aggregates and respects from/to inclusive bounds", func(t *testing.T) {
		res, err := svc.GetCharacterTelemetry(ctx, coretelemetry.Query{
			UserID:      userID,
			CharacterID: charID,
			GameMode:    coretelemetry.GameModeTrials,
			From:        base.Add(30 * time.Minute),
			To:          base.Add(40 * time.Minute),
		})
		if err != nil {
			t.Fatalf("GetCharacterTelemetry failed: %v", err)
		}
		if res.TotalCount != 2 || res.Truncated || len(res.Matches) != 2 {
			t.Fatalf("expected 2 Trials matches, got total=%d truncated=%v len=%d", res.TotalCount, res.Truncated, len(res.Matches))
		}
		if res.Matches[0].ActivityID != "act-2" || res.Matches[1].ActivityID != "act-1" {
			t.Fatalf("unexpected Trials matches: %+v", res.Matches)
		}
	})

	t.Run("single-loadout snapshotId query uses snapshotIds branch", func(t *testing.T) {
		res, err := svc.GetCharacterTelemetry(ctx, coretelemetry.Query{
			UserID:      userID,
			CharacterID: charID,
			SnapshotID:  snapActiveID,
		})
		if err != nil {
			t.Fatalf("GetCharacterTelemetry failed: %v", err)
		}
		if res.TotalCount != 1 || res.Truncated || len(res.Matches) != 1 || res.Matches[0].ActivityID != "act-1" {
			t.Fatalf("expected single match act-1, got total=%d truncated=%v matches=%+v", res.TotalCount, res.Truncated, res.Matches)
		}
		if len(res.Snapshots) != 1 || res.Snapshots[snapActiveID].Name != "Solar Hand Cannon" {
			t.Fatalf("unexpected snapshots map: %+v", res.Snapshots)
		}
	})
}

func TestFirestoreEmulatorListRecentUnfilteredCorruptDocsAndNullStats(t *testing.T) {
	if os.Getenv("FIRESTORE_EMULATOR_HOST") == "" {
		t.Skip("FIRESTORE_EMULATOR_HOST not set; skipping Firestore emulator integration test")
	}

	ctx := context.Background()
	db, err := firestore.NewClient(ctx, "gruntt-destiny-test")
	if err != nil {
		t.Fatalf("failed to create emulator firestore client: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	runID := fmt.Sprintf("tel-corrupt-%d", time.Now().UnixNano())
	base := time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)
	store := NewTelemetryMatchStore(db)

	var aggIDs []string
	t.Cleanup(func() {
		for _, id := range aggIDs {
			_, _ = db.Collection("aggregates").Doc(id).Delete(context.Background())
		}
	})

	aggStore := NewAggregateStore(db)
	statVal := func(v float64) domain.StatValuePair {
		return domain.StatValuePair{Value: v, Present: true}
	}

	seedValid := func(docID, charID, actID string, period time.Time) {
		t.Helper()
		agg := domain.Aggregate{
			ID:           docID,
			ActivityID:   actID,
			CharacterIDs: []string{charID},
			CreatedAt:    period,
			ActivityDetails: domain.ActivityInfo{
				InstanceID:        actID,
				Period:            period,
				Location:          "Javelin-4",
				Activity:          "Control",
				EstimatedGameMode: gamemode.QuickPlay,
			},
			Performance: map[string]domain.Performance{
				charID: {
					PlayerStats: domain.PlayerStats{
						Kills:    statVal(10.0),
						Deaths:   statVal(5.0),
						Assists:  statVal(3.0),
						Standing: statVal(0.0),
					},
				},
			},
			SnapshotLinks: map[string]domain.SnapshotLink{},
		}
		if _, err := aggStore.Create(ctx, agg); err != nil {
			t.Fatalf("failed seeding valid aggregate %s: %v", docID, err)
		}
		aggIDs = append(aggIDs, docID)
	}

	seedCorrupt := func(docID, charID, actID string, period time.Time) {
		t.Helper()
		agg := domain.Aggregate{
			ID:           docID,
			ActivityID:   actID,
			CharacterIDs: []string{charID},
			CreatedAt:    period,
			ActivityDetails: domain.ActivityInfo{
				InstanceID:        actID,
				Period:            period,
				Location:          "Dead Cliffs",
				Activity:          "Control",
				EstimatedGameMode: gamemode.QuickPlay,
			},
			Performance: map[string]domain.Performance{
				"other-char": {
					PlayerStats: domain.PlayerStats{Kills: statVal(1.0)},
				},
			},
			SnapshotLinks: map[string]domain.SnapshotLink{},
		}
		if _, err := aggStore.Create(ctx, agg); err != nil {
			t.Fatalf("failed seeding corrupt aggregate %s: %v", docID, err)
		}
		aggIDs = append(aggIDs, docID)
	}

	t.Run("leading corrupt docs still fill up to limit valid matches with exact count", func(t *testing.T) {
		charID := runID + "-leading"
		seedCorrupt(charID+"-c1", charID, "corrupt-1", base.Add(40*time.Minute))
		seedCorrupt(charID+"-c2", charID, "corrupt-2", base.Add(30*time.Minute))
		seedValid(charID+"-v1", charID, "valid-1", base.Add(20*time.Minute))
		seedValid(charID+"-v2", charID, "valid-2", base.Add(10*time.Minute))

		matches, total, truncated, err := store.ListRecentUnfiltered(ctx, charID, time.Time{}, time.Time{}, 2)
		if err != nil {
			t.Fatalf("ListRecentUnfiltered failed: %v", err)
		}
		if len(matches) != 2 || total != 2 || truncated {
			t.Fatalf("expected 2 matches total=2 truncated=false, got len=%d total=%d truncated=%v", len(matches), total, truncated)
		}
		if matches[0].ActivityID != "valid-1" || matches[1].ActivityID != "valid-2" {
			t.Fatalf("expected [valid-1 valid-2], got [%s %s]", matches[0].ActivityID, matches[1].ActivityID)
		}
	})

	t.Run("trailing corrupt doc at limit+1 does not falsely set truncated", func(t *testing.T) {
		charID := runID + "-trailing"
		seedValid(charID+"-v1", charID, "valid-1", base.Add(30*time.Minute))
		seedValid(charID+"-v2", charID, "valid-2", base.Add(20*time.Minute))
		seedCorrupt(charID+"-c1", charID, "corrupt-1", base.Add(10*time.Minute))

		matches, total, truncated, err := store.ListRecentUnfiltered(ctx, charID, time.Time{}, time.Time{}, 2)
		if err != nil {
			t.Fatalf("ListRecentUnfiltered failed: %v", err)
		}
		if len(matches) != 2 || total != 2 || truncated {
			t.Fatalf("expected 2 matches total=2 truncated=false, got len=%d total=%d truncated=%v", len(matches), total, truncated)
		}
		if matches[0].ActivityID != "valid-1" || matches[1].ActivityID != "valid-2" {
			t.Fatalf("expected [valid-1 valid-2], got [%s %s]", matches[0].ActivityID, matches[1].ActivityID)
		}
	})

	t.Run("interleaved corrupt docs with extra valid docs beyond limit+1 return exact total and truncated=true", func(t *testing.T) {
		charID := runID + "-interleaved"
		seedCorrupt(charID+"-c1", charID, "corrupt-1", base.Add(50*time.Minute))
		seedValid(charID+"-v1", charID, "valid-1", base.Add(40*time.Minute))
		seedValid(charID+"-v2", charID, "valid-2", base.Add(30*time.Minute))
		seedCorrupt(charID+"-c2", charID, "corrupt-2", base.Add(20*time.Minute))
		seedValid(charID+"-v3", charID, "valid-3", base.Add(10*time.Minute))

		matches, total, truncated, err := store.ListRecentUnfiltered(ctx, charID, time.Time{}, time.Time{}, 2)
		if err != nil {
			t.Fatalf("ListRecentUnfiltered failed: %v", err)
		}
		if len(matches) != 2 || total != 3 || !truncated {
			t.Fatalf("expected 2 matches total=3 truncated=true, got len=%d total=%d truncated=%v", len(matches), total, truncated)
		}
		if matches[0].ActivityID != "valid-1" || matches[1].ActivityID != "valid-2" {
			t.Fatalf("expected [valid-1 valid-2], got [%s %s]", matches[0].ActivityID, matches[1].ActivityID)
		}
	})

	t.Run("explicit null and missing stat fields decode cleanly with value structs", func(t *testing.T) {
		charID := runID + "-nullstats"
		docID := charID + "-doc"
		rawDoc := map[string]any{
			"id":           docID,
			"activityId":   "act-null-stats",
			"characterIds": []string{charID},
			"activityHistory": map[string]any{
				"instanceId": "act-null-stats",
				"period":     base,
				"location":   "Burnout",
				"activity":   "Control",
			},
			"performance": map[string]any{
				charID: map[string]any{
					"playerStats": map[string]any{
						"kills":      nil,
						"deaths":     map[string]any{"value": nil},
						"standing":   nil,
						"timePlayed": nil,
					},
				},
			},
			"snapshotLinks": map[string]any{},
		}
		if _, err := db.Collection("aggregates").Doc(docID).Set(ctx, rawDoc); err != nil {
			t.Fatalf("failed seeding raw null-stats doc: %v", err)
		}
		aggIDs = append(aggIDs, docID)

		matches, total, truncated, err := store.ListRecentUnfiltered(ctx, charID, time.Time{}, time.Time{}, 5)
		if err != nil {
			t.Fatalf("ListRecentUnfiltered failed on null stats doc: %v", err)
		}
		if len(matches) != 1 || total != 1 || truncated {
			t.Fatalf("expected 1 match total=1 truncated=false, got len=%d total=%d truncated=%v", len(matches), total, truncated)
		}
		m := matches[0]
		if m.Kills != 0 || m.Deaths != 0 || m.Assists != 0 || m.Won || m.HasTimePlayedSeconds || m.TimePlayedSeconds != 0 {
			t.Fatalf("unexpected decoded zero/null stats: %+v", m)
		}
	})
}
