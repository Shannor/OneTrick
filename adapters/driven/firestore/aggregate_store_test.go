package firestore

import (
	"context"
	"errors"
	"fmt"
	"oneTrick/core/domain"
	"oneTrick/core/gamemode"
	"os"
	"reflect"
	"slices"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
)

func sampleDomainAggregate(id, activityID string, createdAt time.Time) domain.Aggregate {
	setHash := int64(9001)
	actRef := int64(42)
	enabled := true
	visible := true
	return domain.Aggregate{
		ID:           id,
		ActivityID:   activityID,
		SessionIDs:   []string{"sess-1"},
		CharacterIDs: []string{"char-1"},
		SnapshotIDs:  []string{"snap-1"},
		CreatedAt:    createdAt,
		ActivityDetails: domain.ActivityInfo{
			ReferenceID:       1001,
			ActivityHash:      2002,
			InstanceID:        activityID,
			Location:          "Javelin-4",
			Description:       "Crucible Match",
			Activity:          "Control",
			ImageURL:          "/img/jav4.jpg",
			ActivityIcon:      "/img/control.png",
			Period:            createdAt.Add(-5 * time.Minute),
			IsPrivate:         false,
			HasIsPrivate:      true,
			Mode:              "Control",
			EstimatedGameMode: "control",
		},
		SnapshotLinks: map[string]domain.SnapshotLink{
			"char-1": {
				CharacterID:        "char-1",
				SnapshotID:         "snap-1",
				OriginalSnapshotID: "snap-orig",
				SessionID:          "sess-1",
				ConfidenceLevel:    domain.ConfidenceHigh,
				ConfidenceSource:   domain.ConfidenceSourceSystem,
				CreatedAt:          createdAt,
				UserID:             "user-1",
				DisplayName:        "Shannor#1234",
				CharacterClass:     "Hunter",
				EmblemURL:          "/img/emblem.jpg",
			},
		},
		Performance: map[string]domain.Performance{
			"char-1": {
				PlayerStats: domain.PlayerStats{
					Kills:      domain.StatValuePair{Value: 22, DisplayValue: "22", Present: true},
					Assists:    domain.StatValuePair{Value: 6, DisplayValue: "6", Present: true},
					Deaths:     domain.StatValuePair{Value: 10, DisplayValue: "10", Present: true},
					KD:         domain.StatValuePair{Value: 2.2, DisplayValue: "2.20", Present: true},
					KDA:        domain.StatValuePair{Value: 2.5, DisplayValue: "2.50", Present: true},
					Standing:   domain.StatValuePair{Value: 0, DisplayValue: "Victory", Present: true},
					Team:       domain.StatValuePair{Value: 18, DisplayValue: "Bravo", Present: true},
					FireteamID: domain.StatValuePair{Value: 999, DisplayValue: "999", Present: true},
					TimePlayed: domain.StatValuePair{Value: 480, DisplayValue: "8m 0s", Present: true},
				},
				Weapons: map[string]domain.WeaponMetrics{
					"347366834": {
						ReferenceID:         347366834,
						BucketHash:          1498876634,
						ItemTypeDisplayName: "Hand Cannon",
						HasDisplay:          true,
						Display: domain.WeaponDisplay{
							Name:        "Ace of Spades",
							Description: "Folding was never an option.",
							Icon:        "/img/ace.jpg",
							HasIcon:     true,
						},
						Properties: &domain.ItemProperties{
							CharacterID: "char-1",
							BaseInfo: domain.BaseItemInfo{
								Name:                       "Ace of Spades",
								Icon:                       "/img/ace.jpg",
								ItemHash:                   347366834,
								InstanceID:                 "inst-ace",
								BucketHash:                 1498876634,
								ItemTypeAndTierDisplayName: "Exotic Hand Cannon",
								ItemTypeDisplayName:        "Hand Cannon",
								TierTypeName:               "Exotic",
								TierType:                   6,
								EquipableItemSetHash:       &setHash,
								StyleBasicInfo: &domain.BaseItemInfo{
									Name:     "Last Hand",
									Icon:     "/img/lasthand.jpg",
									ItemHash: 77777,
								},
								Damage: &domain.DamageInfo{
									DamageType:      "Kinetic",
									DamageIcon:      "/img/kin.png",
									TransparentIcon: "/img/kin_t.png",
									Color:           domain.Color{Red: 255, Green: 255, Blue: 255, Alpha: 255},
								},
							},
							Perks: []domain.Perk{
								{Name: "Memento Mori", Description: "Reloading after a kill", Hash: 111, IconPath: "/img/mm.png"},
							},
							Stats: map[string]domain.GunStat{
								"Range": {Hash: 1240592695, Value: 75, Name: "Range", Description: "Effective range"},
							},
							HasSockets: true,
							Sockets: []domain.Socket{
								{
									PlugHash:                  555,
									IsEnabled:                 &enabled,
									IsVisible:                 &visible,
									Name:                      "Corkscrew Rifling",
									Description:               "Balanced barrel",
									Icon:                      "/img/cork.png",
									ItemTypeDisplayName:       "Barrel",
									ItemTypeTieredDisplayName: "Common Barrel",
								},
							},
						},
						Stats: map[string]domain.UniqueStatValue{
							"uniqueWeaponKills": {
								Name:       "uniqueWeaponKills",
								ActivityID: &actRef,
								Basic:      domain.StatValuePair{Value: 14, DisplayValue: "14", Present: true},
								PGA:        domain.StatValuePair{Value: 14, DisplayValue: "14", Present: true},
								Weighted:   domain.StatValuePair{Value: 14, DisplayValue: "14", Present: true},
							},
						},
					},
				},
				Extra: map[string]domain.UniqueStatValue{
					"opponentsDefeated": {
						Name:  "opponentsDefeated",
						Basic: domain.StatValuePair{Value: 28, DisplayValue: "28", Present: true},
					},
				},
			},
		},
	}
}

func TestInstancePerformanceWeaponStatsPresence(t *testing.T) {
	for _, hasStats := range []bool{false, true} {
		performance := domain.Performance{HasWeaponStats: hasStats}
		roundTrip := fromInstancePerformanceDoc(toInstancePerformanceDoc(performance))
		if roundTrip.HasWeaponStats != hasStats || len(roundTrip.Weapons) != 0 {
			t.Fatalf("could not distinguish missing and confirmed empty weapon stats: %+v", roundTrip)
		}
	}
}

func TestAggregateDocRoundTrip(t *testing.T) {
	now := time.Date(2026, 3, 15, 14, 30, 0, 0, time.UTC)
	orig := sampleDomainAggregate("agg-1", "act-1", now)

	doc := toAggregateDoc(orig)
	got := fromAggregateDoc(doc)

	if !reflect.DeepEqual(got, orig) {
		t.Fatalf("round-trip mismatch:\ngot:  %+v\nwant: %+v", got, orig)
	}
}

func TestBaseItemInfoDocStateAndGearTierRoundTrip(t *testing.T) {
	t.Run("preserves non-zero state and gearTier with independent pointers", func(t *testing.T) {
		orig := domain.BaseItemInfo{
			Name:     "Rose",
			State:    new(domain.ItemStateMasterwork | domain.ItemStateEnhanced),
			GearTier: new(int32(4)),
		}
		doc := toBaseItemInfoDoc(orig)
		if doc.State == orig.State || doc.GearTier == orig.GearTier {
			t.Fatal("expected copied pointers on baseItemInfoDoc")
		}
		got := fromBaseItemInfoDoc(doc)
		if got.State == nil || *got.State != *orig.State {
			t.Fatalf("expected State=%d, got %v", *orig.State, got.State)
		}
		if got.GearTier == nil || *got.GearTier != *orig.GearTier {
			t.Fatalf("expected GearTier=%d, got %v", *orig.GearTier, got.GearTier)
		}
	})

	t.Run("distinguishes explicit zero state from legacy nil state", func(t *testing.T) {
		zero := fromBaseItemInfoDoc(toBaseItemInfoDoc(domain.BaseItemInfo{State: new(domain.ItemStateNone)}))
		if zero.State == nil || *zero.State != 0 {
			t.Fatalf("expected explicit zero State preserved, got %v", zero.State)
		}
		legacy := fromBaseItemInfoDoc(baseItemInfoDoc{Name: "Legacy Weapon"})
		if legacy.State != nil || legacy.GearTier != nil {
			t.Fatalf("expected nil State and GearTier on legacy doc, got state=%v gearTier=%v", legacy.State, legacy.GearTier)
		}
	})
}

func TestFromStatValuePairDocPtrNullFields(t *testing.T) {
	zero := 0.0
	tests := []struct {
		name        string
		in          *statsValuePairDoc
		wantPresent bool
		wantValue   float64
	}{
		{name: "nil pointer", in: nil, wantPresent: false},
		{name: "empty struct from null value", in: &statsValuePairDoc{}, wantPresent: false},
		{name: "explicit zero value", in: &statsValuePairDoc{Value: &zero}, wantPresent: true, wantValue: 0},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := fromStatValuePairDocPtr(tc.in)
			if got.Present != tc.wantPresent || got.Value != tc.wantValue {
				t.Fatalf("got %+v, want Present=%v Value=%v", got, tc.wantPresent, tc.wantValue)
			}
		})
	}
}

func TestToAggregateDocNormalizesNilIDSlices(t *testing.T) {
	doc := toAggregateDoc(domain.Aggregate{ActivityID: "act-nil"})
	if doc.SessionIDs == nil || doc.CharacterIDs == nil || doc.SnapshotIDs == nil {
		t.Fatalf("expected non-nil empty ID slices, got session=%v char=%v snap=%v", doc.SessionIDs, doc.CharacterIDs, doc.SnapshotIDs)
	}
}

func TestFirestoreEmulatorAggregateStore(t *testing.T) {
	if os.Getenv("FIRESTORE_EMULATOR_HOST") == "" {
		t.Skip("FIRESTORE_EMULATOR_HOST not set; skipping Firestore emulator integration test")
	}

	ctx := context.Background()
	db, err := firestore.NewClient(ctx, "gruntt-destiny-test")
	if err != nil {
		t.Fatalf("failed to create emulator firestore client: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	store := NewAggregateStore(db)
	runID := fmt.Sprintf("aggstore-%d", time.Now().UnixNano())
	now := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
	act1 := "act-1-" + runID
	act2 := "act-2-" + runID
	sess1 := "sess-1-" + runID
	sess2 := "sess-2-" + runID
	snap1 := "snap-1-" + runID
	snap2 := "snap-2-" + runID
	snapTarget := "snap-target-" + runID

	var createdIDs []string
	t.Cleanup(func() {
		for _, id := range createdIDs {
			_, _ = db.Collection(aggregatesCollection).Doc(id).Delete(context.Background())
		}
	})

	// 1. Create and verify exact Firestore wire keys (activityHistory, stamped snapshotLinks, fireTeamId, itemProperties, baseItemInfo, damageInfo).
	seed := sampleDomainAggregate("", act1, now)
	seed.SessionIDs = []string{sess1}
	seed.SnapshotIDs = []string{snap1}
	link1 := seed.SnapshotLinks["char-1"]
	link1.SessionID = sess1
	link1.SnapshotID = snap1
	seed.SnapshotLinks["char-1"] = link1

	created, err := store.Create(ctx, seed)
	if err != nil {
		t.Fatalf("Create failed: %v", err)
	}
	if created.ID == "" {
		t.Fatalf("expected generated ID from Create")
	}
	createdIDs = append(createdIDs, created.ID)

	rawSnap, err := db.Collection(aggregatesCollection).Doc(created.ID).Get(ctx)
	if err != nil {
		t.Fatalf("raw Get failed: %v", err)
	}
	raw := rawSnap.Data()
	if _, ok := raw["activityHistory"]; !ok {
		t.Fatalf("expected Firestore wire field 'activityHistory', got keys: %v", raw)
	}
	if _, bad := raw["activityDetails"]; bad {
		t.Fatalf("unexpected Firestore wire field 'activityDetails' — must stay 'activityHistory'")
	}
	linksMap, ok := raw["snapshotLinks"].(map[string]any)
	if !ok {
		t.Fatalf("expected snapshotLinks map, got %T", raw["snapshotLinks"])
	}
	charLink, ok := linksMap["char-1"].(map[string]any)
	if !ok {
		t.Fatalf("expected char-1 link map, got %T", linksMap["char-1"])
	}
	for _, key := range []string{"userId", "displayName", "characterClass", "emblemUrl"} {
		if _, present := charLink[key]; !present {
			t.Fatalf("expected stamped wire key %q on snapshotLinks.char-1, got %v", key, charLink)
		}
	}
	perfMap := raw["performance"].(map[string]any)["char-1"].(map[string]any)
	psMap := perfMap["playerStats"].(map[string]any)
	if _, ok := psMap["fireTeamId"]; !ok {
		t.Fatalf("expected wire key 'fireTeamId', got %v", psMap)
	}
	weaponMap := perfMap["weapons"].(map[string]any)["347366834"].(map[string]any)
	propsMap := weaponMap["itemProperties"].(map[string]any)
	baseMap := propsMap["baseItemInfo"].(map[string]any)
	if _, ok := baseMap["damageInfo"]; !ok {
		t.Fatalf("expected wire key 'damageInfo' inside 'baseItemInfo', got %v", baseMap)
	}

	// 2. Round-trip read via GetByActivityID, GetByActivityIDs, ListByIDs, ListBySessionID, ListBySnapshotID, ListByGameMode.
	got, found, err := store.GetByActivityID(ctx, act1)
	if err != nil || !found {
		t.Fatalf("GetByActivityID failed: found=%v err=%v", found, err)
	}
	if got.ID != created.ID || got.ActivityDetails.EstimatedGameMode != "control" || got.SnapshotLinks["char-1"].DisplayName != "Shannor#1234" {
		t.Fatalf("unexpected decoded aggregate: %+v", got)
	}
	if got.Performance["char-1"].Weapons["347366834"].Properties.BaseInfo.Damage.DamageType != "Kinetic" {
		t.Fatalf("expected nested DamageType Kinetic, got %+v", got.Performance["char-1"].Weapons["347366834"].Properties)
	}

	byIDs, err := store.ListByIDs(ctx, []string{created.ID, "nonexistent-" + runID})
	if err != nil || len(byIDs) != 1 || byIDs[0].ID != created.ID {
		t.Fatalf("ListByIDs unexpected: len=%d err=%v", len(byIDs), err)
	}

	bySess, err := store.ListBySessionID(ctx, sess1)
	if err != nil || len(bySess) != 1 || bySess[0].ID != created.ID {
		t.Fatalf("ListBySessionID(sess1) unexpected: len=%d err=%v", len(bySess), err)
	}
	byMissingSess, err := store.ListBySessionID(ctx, "missing-sess-"+runID)
	if err != nil || len(byMissingSess) != 0 {
		t.Fatalf("ListBySessionID(missing) expected 0, got %d err=%v", len(byMissingSess), err)
	}

	bySnapControl, err := store.ListBySnapshotID(ctx, snap1, "control")
	if err != nil || len(bySnapControl) != 1 {
		t.Fatalf("ListBySnapshotID(control) expected 1, got %d err=%v", len(bySnapControl), err)
	}
	bySnapAll, err := store.ListBySnapshotID(ctx, snap1, gamemode.All)
	if err != nil || len(bySnapAll) != 1 {
		t.Fatalf("ListBySnapshotID(allGameModes) expected 1, got %d err=%v", len(bySnapAll), err)
	}
	bySnapTrials, err := store.ListBySnapshotID(ctx, snap1, gamemode.Trials)
	if err != nil || len(bySnapTrials) != 0 {
		t.Fatalf("ListBySnapshotID(trials) expected 0, got %d err=%v", len(bySnapTrials), err)
	}

	// 3. MergeSessionActivity adds second character and preserves first.
	if _, _, err := store.MergeSessionActivity(
		ctx,
		created.ID,
		"char-2",
		domain.SnapshotLink{
			CharacterID:      "char-2",
			SessionID:        sess2,
			SnapshotID:       snap2,
			ConfidenceLevel:  domain.ConfidenceMedium,
			ConfidenceSource: domain.ConfidenceSourceSystem,
			CreatedAt:        now,
		},
		domain.Performance{
			PlayerStats: domain.PlayerStats{Kills: domain.StatValuePair{Value: 10, DisplayValue: "10", Present: true}},
		},
		[]string{sess2},
		[]string{snap2},
		[]string{"char-2"},
		"",
	); err != nil {
		t.Fatalf("MergeSessionActivity failed: %v", err)
	}

	// 4. StampSnapshotLinkParticipants stamps char-2 without touching char-1 or snapshotId.
	if err := store.StampSnapshotLinkParticipants(ctx, created.ID, map[string]domain.SnapshotLinkParticipant{
		"char-2": {
			UserID:         "user-2",
			DisplayName:    "Teammate#5678",
			CharacterClass: "Warlock",
			EmblemURL:      "/img/warlock.jpg",
		},
	}); err != nil {
		t.Fatalf("StampSnapshotLinkParticipants failed: %v", err)
	}
	stamped, _, err := store.GetByActivityID(ctx, act1)
	if err != nil {
		t.Fatalf("GetByActivityID after stamp failed: %v", err)
	}
	if stamped.SnapshotLinks["char-2"].DisplayName != "Teammate#5678" || stamped.SnapshotLinks["char-2"].SnapshotID != snap2 {
		t.Fatalf("unexpected stamped char-2 link: %+v", stamped.SnapshotLinks["char-2"])
	}

	// 5. Transactional RebindSnapshotLink replaces snap1 with snapTarget, preserves char-2's snap2,
	// and returns changed=false when sourceSnapshotID does not match the character's current link.
	if _, err := db.Collection(snapshotsCollection).Doc(snap1).Set(ctx, toSnapshotDoc(domain.CharacterSnapshot{
		ID:           snap1,
		MergedIntoID: snapTarget,
	})); err != nil {
		t.Fatalf("seed snap1 merge target failed: %v", err)
	}
	t.Cleanup(func() {
		_, _ = db.Collection(snapshotsCollection).Doc(snap1).Delete(context.Background())
	})
	changed, err := store.RebindSnapshotLink(ctx, created.ID, "char-1", snap1, snapTarget)
	if err != nil || !changed {
		t.Fatalf("RebindSnapshotLink failed: changed=%v err=%v", changed, err)
	}
	rebound, _, err := store.GetByActivityID(ctx, act1)
	if err != nil {
		t.Fatalf("GetByActivityID after rebind failed: %v", err)
	}
	if !slices.Contains(rebound.SnapshotIDs, snapTarget) || slices.Contains(rebound.SnapshotIDs, snap1) || !slices.Contains(rebound.SnapshotIDs, snap2) {
		t.Fatalf("unexpected snapshotIds after rebind: %v", rebound.SnapshotIDs)
	}
	if rebound.SnapshotLinks["char-1"].SnapshotID != snapTarget || rebound.SnapshotLinks["char-1"].ConfidenceSource != domain.ConfidenceSourceUser {
		t.Fatalf("unexpected char-1 link after rebind: %+v", rebound.SnapshotLinks["char-1"])
	}
	changedAgain, err := store.RebindSnapshotLink(ctx, created.ID, "char-1", snap1, "snap-unrelated-"+runID)
	if err != nil || changedAgain {
		t.Fatalf("expected RebindSnapshotLink with stale sourceSnapshotID to be no-op, got changed=%v err=%v", changedAgain, err)
	}
	_, err = store.RebindSnapshotLink(ctx, "missing-doc-"+runID, "char-1", snap1, snapTarget)
	if !errors.Is(err, domain.ErrAggregateNotFound) {
		t.Fatalf("expected ErrAggregateNotFound on missing doc rebind, got %v", err)
	}

	// 6. DetachSnapshot clears snapshotId on char-1 while leaving char-2 intact.
	if err := store.DetachSnapshot(ctx, created.ID, snapTarget, []string{"char-1"}, nil); err != nil {
		t.Fatalf("DetachSnapshot failed: %v", err)
	}
	detachedSnap, _, err := store.GetByActivityID(ctx, act1)
	if err != nil {
		t.Fatalf("GetByActivityID after detach snapshot failed: %v", err)
	}
	if detachedSnap.SnapshotLinks["char-1"].SnapshotID != "" || slices.Contains(detachedSnap.SnapshotIDs, snapTarget) {
		t.Fatalf("expected snapTarget detached, got ids=%v link=%+v", detachedSnap.SnapshotIDs, detachedSnap.SnapshotLinks["char-1"])
	}

	// 7. DetachSession removes unlinked char-1 (now without snapshotId) and clears sessionId if snapshot-backed.
	if err := store.DetachSession(ctx, created.ID, sess1, nil, []string{"char-1"}); err != nil {
		t.Fatalf("DetachSession failed: %v", err)
	}
	afterDetach, _, err := store.GetByActivityID(ctx, act1)
	if err != nil {
		t.Fatalf("GetByActivityID after detach session failed: %v", err)
	}
	if _, exists := afterDetach.SnapshotLinks["char-1"]; exists {
		t.Fatalf("expected char-1 deleted from snapshotLinks")
	}
	if _, exists := afterDetach.Performance["char-1"]; exists {
		t.Fatalf("expected char-1 deleted from performance")
	}
	if _, exists := afterDetach.SnapshotLinks["char-2"]; !exists {
		t.Fatalf("expected char-2 preserved")
	}

	// 8. BackfillMembershipIDs & estimatedGameMode backfill on a second aggregate.
	agg2, err := store.Create(ctx, domain.Aggregate{
		ActivityID:      act2,
		ActivityDetails: domain.ActivityInfo{InstanceID: act2},
		SnapshotLinks: map[string]domain.SnapshotLink{
			"char-9": {CharacterID: "char-9", SessionID: sess2, SnapshotID: snap2},
		},
		CreatedAt: now,
	})
	if err != nil {
		t.Fatalf("Create agg2 failed: %v", err)
	}
	createdIDs = append(createdIDs, agg2.ID)
	if err := store.BackfillMembershipIDs(ctx, agg2.ID, []string{sess2}, []string{snap2}, []string{"char-9"}); err != nil {
		t.Fatalf("BackfillMembershipIDs failed: %v", err)
	}
	got2, _, err := store.GetByActivityID(ctx, act2)
	if err != nil {
		t.Fatalf("GetByActivityID agg2 failed: %v", err)
	}
	if !slices.Equal(got2.SessionIDs, []string{sess2}) || !slices.Equal(got2.SnapshotIDs, []string{snap2}) || !slices.Equal(got2.CharacterIDs, []string{"char-9"}) {
		t.Fatalf("unexpected backfilled memberships: %+v", got2)
	}

	// 9. NotFound translation on missing doc update.
	err = store.StampSnapshotLinkParticipants(ctx, "missing-doc-"+runID, map[string]domain.SnapshotLinkParticipant{
		"char-1": {UserID: "u1"},
	})
	if !errors.Is(err, domain.ErrAggregateNotFound) {
		t.Fatalf("expected ErrAggregateNotFound on missing doc, got %v", err)
	}

	// 10. Delete removes document, and BackfillMembershipIDs does not resurrect deleted docs.
	if err := store.Delete(ctx, agg2.ID); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	_, stillFound, err := store.GetByActivityID(ctx, act2)
	if err != nil || stillFound {
		t.Fatalf("expected agg2 deleted, found=%v err=%v", stillFound, err)
	}
	err = store.BackfillMembershipIDs(ctx, agg2.ID, []string{sess2}, []string{snap2}, []string{"char-9"})
	if !errors.Is(err, domain.ErrAggregateNotFound) {
		t.Fatalf("expected ErrAggregateNotFound when backfilling deleted doc, got %v", err)
	}
	deletedSnap, getErr := db.Collection(aggregatesCollection).Doc(agg2.ID).Get(ctx)
	if getErr == nil && deletedSnap.Exists() {
		t.Fatalf("BackfillMembershipIDs resurrected deleted document %s", agg2.ID)
	}

	// 11. GetByActivityIDs chunking across >30 IDs (> aggregateInBatchLimit) and ListByGameMode.
	uniqueMode := "mode-" + runID
	batchCount := aggregateInBatchLimit + 5
	batchActivityIDs := make([]string, 0, batchCount+1)
	bw := db.BulkWriter(ctx)
	for i := 0; i < batchCount; i++ {
		docID := fmt.Sprintf("chunk-agg-%02d-%s", i, runID)
		actID := fmt.Sprintf("chunk-act-%02d-%s", i, runID)
		createdIDs = append(createdIDs, docID)
		batchActivityIDs = append(batchActivityIDs, actID)
		doc := toAggregateDoc(domain.Aggregate{
			ID:         docID,
			ActivityID: actID,
			ActivityDetails: domain.ActivityInfo{
				InstanceID:        actID,
				EstimatedGameMode: uniqueMode,
			},
			CreatedAt: now,
		})
		if _, err := bw.Set(db.Collection(aggregatesCollection).Doc(docID), doc); err != nil {
			t.Fatalf("BulkWriter Set %s failed: %v", docID, err)
		}
	}
	bw.End()
	batchActivityIDs = append(batchActivityIDs, "missing-act-"+runID)

	chunked, err := store.GetByActivityIDs(ctx, batchActivityIDs)
	if err != nil {
		t.Fatalf("GetByActivityIDs(%d IDs) failed: %v", len(batchActivityIDs), err)
	}
	if len(chunked) != batchCount {
		t.Fatalf("GetByActivityIDs expected %d aggregates across chunks, got %d", batchCount, len(chunked))
	}

	byModeAll, err := store.ListByGameMode(ctx, uniqueMode, 0)
	if err != nil {
		t.Fatalf("ListByGameMode(%s, 0) failed: %v", uniqueMode, err)
	}
	if len(byModeAll) != batchCount {
		t.Fatalf("ListByGameMode(%s, 0) expected %d, got %d", uniqueMode, batchCount, len(byModeAll))
	}
	byModeLimited, err := store.ListByGameMode(ctx, uniqueMode, 3)
	if err != nil {
		t.Fatalf("ListByGameMode(%s, 3) failed: %v", uniqueMode, err)
	}
	if len(byModeLimited) != 3 {
		t.Fatalf("ListByGameMode(%s, 3) expected 3, got %d", uniqueMode, len(byModeLimited))
	}
	byModeUnfiltered, err := store.ListByGameMode(ctx, gamemode.All, 0)
	if err != nil {
		t.Fatalf("ListByGameMode(allGameModes, 0) failed: %v", err)
	}
	if !slices.ContainsFunc(byModeUnfiltered, func(a domain.Aggregate) bool { return a.ID == created.ID }) {
		t.Fatalf("expected ListByGameMode(allGameModes) to include %s", created.ID)
	}

	// 12. Raw Firestore doc with {"standing": {"value": null}} must decode Present: false (not a win).
	nullStatDocID := "null-stat-" + runID
	nullStatActID := "null-stat-act-" + runID
	createdIDs = append(createdIDs, nullStatDocID)
	if _, err := db.Collection(aggregatesCollection).Doc(nullStatDocID).Set(ctx, map[string]any{
		"activityId": nullStatActID,
		"performance": map[string]any{
			"char-null": map[string]any{
				"playerStats": map[string]any{
					"kills":    map[string]any{"value": 12.0, "displayValue": "12"},
					"standing": map[string]any{"value": nil},
				},
			},
		},
	}); err != nil {
		t.Fatalf("seeding raw null-stat doc failed: %v", err)
	}
	nullDecoded, found, err := store.GetByActivityID(ctx, nullStatActID)
	if err != nil || !found {
		t.Fatalf("GetByActivityID(null-stat) failed: found=%v err=%v", found, err)
	}
	ps := nullDecoded.Performance["char-null"].PlayerStats
	if !ps.Kills.Present || ps.Kills.Value != 12 {
		t.Fatalf("expected kills Present=true Value=12, got %+v", ps.Kills)
	}
	if ps.Standing.Present {
		t.Fatalf("expected standing with {value: null} to decode Present=false, got %+v", ps.Standing)
	}
}

func TestFirestoreEmulator_AggregateStore_SnapshotLinkLifecycle(t *testing.T) {
	if os.Getenv("FIRESTORE_EMULATOR_HOST") == "" {
		t.Skip("FIRESTORE_EMULATOR_HOST not set; skipping Firestore emulator integration test")
	}

	ctx := context.Background()
	db, err := firestore.NewClient(ctx, "gruntt-destiny-test")
	if err != nil {
		t.Fatalf("failed to create emulator firestore client: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	store := NewAggregateStore(db)
	runID := fmt.Sprintf("agglinks-%d", time.Now().UnixNano())
	now := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
	snapOld := "snap-old-" + runID
	snapTarget := "snap-target-" + runID
	snapKeep := "snap-keep-" + runID
	sessKeep := "sess-keep-" + runID

	orphanSeed := sampleDomainAggregate("", "act-orphan-"+runID, now)
	orphanSeed.SessionIDs = nil
	orphanSeed.SnapshotIDs = []string{snapOld}
	orphanSeed.SnapshotLinks = map[string]domain.SnapshotLink{
		"char-1": {
			CharacterID:      "char-1",
			SnapshotID:       snapOld,
			ConfidenceLevel:  domain.ConfidenceHigh,
			ConfidenceSource: domain.ConfidenceSourceSystem,
		},
	}

	survivingSeed := sampleDomainAggregate("", "act-survive-"+runID, now)
	survivingSeed.SessionIDs = []string{sessKeep}
	survivingSeed.CharacterIDs = []string{"char-1", "char-2", "char-3"}
	survivingSeed.SnapshotIDs = []string{snapOld, snapKeep}
	survivingSeed.SnapshotLinks = map[string]domain.SnapshotLink{
		"char-1": {
			CharacterID:      "char-1",
			SnapshotID:       snapOld,
			SessionID:        sessKeep,
			ConfidenceLevel:  domain.ConfidenceHigh,
			ConfidenceSource: domain.ConfidenceSourceSystem,
		},
		"char-2": {
			CharacterID: "char-2",
			SnapshotID:  snapKeep,
			SessionID:   sessKeep,
		},
		"char-3": {
			CharacterID: "char-3",
			SnapshotID:  snapOld,
			SessionID:   sessKeep,
		},
	}

	orphanCreated, err := store.Create(ctx, orphanSeed)
	if err != nil {
		t.Fatalf("Create(orphan) failed: %v", err)
	}
	survivingCreated, err := store.Create(ctx, survivingSeed)
	if err != nil {
		t.Fatalf("Create(surviving) failed: %v", err)
	}
	t.Cleanup(func() {
		_, _ = db.Collection(aggregatesCollection).Doc(orphanCreated.ID).Delete(context.Background())
		_, _ = db.Collection(aggregatesCollection).Doc(survivingCreated.ID).Delete(context.Background())
	})

	if _, err := db.Collection(snapshotsCollection).Doc(snapOld).Set(ctx, toSnapshotDoc(domain.CharacterSnapshot{
		ID:           snapOld,
		MergedIntoID: snapTarget,
	})); err != nil {
		t.Fatalf("seed snapOld merge target failed: %v", err)
	}
	t.Cleanup(func() {
		_, _ = db.Collection(snapshotsCollection).Doc(snapOld).Delete(context.Background())
	})
	updated, err := store.RebindSnapshotLinks(ctx, "char-1", []string{snapOld}, snapTarget)
	if err != nil {
		t.Fatalf("RebindSnapshotLinks failed: %v", err)
	}
	if updated != 2 {
		t.Fatalf("expected 2 rebound aggregates, got %d", updated)
	}

	if err := store.RemoveSnapshotLinks(ctx, snapTarget); err != nil {
		t.Fatalf("RemoveSnapshotLinks(%s) failed: %v", snapTarget, err)
	}
	if err := store.RemoveSnapshotLinks(ctx, snapOld); err != nil {
		t.Fatalf("RemoveSnapshotLinks(%s) failed: %v", snapOld, err)
	}

	_, orphanFound, err := store.GetByActivityID(ctx, orphanSeed.ActivityID)
	if err != nil {
		t.Fatalf("GetByActivityID(orphan) failed: %v", err)
	}
	if orphanFound {
		t.Fatalf("expected orphaned aggregate %s to be deleted", orphanCreated.ID)
	}

	survivingAfter, survFound, err := store.GetByActivityID(ctx, survivingSeed.ActivityID)
	if err != nil || !survFound {
		t.Fatalf("GetByActivityID(surviving) failed: found=%v err=%v", survFound, err)
	}
	if !slices.Equal(survivingAfter.SnapshotIDs, []string{snapKeep}) {
		t.Fatalf("expected surviving snapshotIds [%s], got %v", snapKeep, survivingAfter.SnapshotIDs)
	}
	if survivingAfter.SnapshotLinks["char-1"].SnapshotID != "" || survivingAfter.SnapshotLinks["char-1"].OriginalSnapshotID != "" {
		t.Fatalf("expected char-1 snapshotId and originalSnapshotId cleared, got %+v", survivingAfter.SnapshotLinks["char-1"])
	}
	if survivingAfter.SnapshotLinks["char-3"].SnapshotID != "" {
		t.Fatalf("expected char-3 snapshotId cleared, got %+v", survivingAfter.SnapshotLinks["char-3"])
	}
	if survivingAfter.SnapshotLinks["char-2"].SnapshotID != snapKeep {
		t.Fatalf("expected char-2 snapshotId preserved, got %+v", survivingAfter.SnapshotLinks["char-2"])
	}
}

func TestAggregateStoreRemoveSessionLinksEmptyInput(t *testing.T) {
	store := NewAggregateStore(nil)
	siblings, err := store.RemoveSessionLinks(context.Background(), "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(siblings) != 0 {
		t.Fatalf("expected no siblings, got %v", siblings)
	}
}

func TestFirestoreEmulatorAggregateStoreRemoveSessionLinks(t *testing.T) {
	if os.Getenv("FIRESTORE_EMULATOR_HOST") == "" {
		t.Skip("FIRESTORE_EMULATOR_HOST not set; skipping Firestore emulator integration test")
	}

	ctx := context.Background()
	db, err := firestore.NewClient(ctx, "gruntt-destiny-test")
	if err != nil {
		t.Fatalf("failed to create emulator firestore client: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	store := NewAggregateStore(db)
	runID := fmt.Sprintf("aggsess-%d", time.Now().UnixNano())
	now := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
	sessDel := "sess-del-" + runID
	sessSibling := "sess-sib-" + runID
	snapKeep := "snap-keep-" + runID

	orphanSeed := sampleDomainAggregate("", "act-sess-orphan-"+runID, now)
	orphanSeed.SessionIDs = []string{sessDel}
	orphanSeed.SnapshotIDs = nil
	orphanSeed.CharacterIDs = []string{"char-1"}
	orphanSeed.SnapshotLinks = map[string]domain.SnapshotLink{
		"char-1": {
			CharacterID: "char-1",
			SessionID:   sessDel,
		},
	}

	sharedSeed := sampleDomainAggregate("", "act-sess-shared-"+runID, now)
	sharedSeed.SessionIDs = []string{sessDel, sessSibling}
	sharedSeed.SnapshotIDs = []string{snapKeep}
	sharedSeed.CharacterIDs = []string{"char-1", "char-2"}
	sharedSeed.SnapshotLinks = map[string]domain.SnapshotLink{
		"char-1": {
			CharacterID: "char-1",
			SessionID:   sessDel,
		},
		"char-2": {
			CharacterID: "char-2",
			SessionID:   sessSibling,
			SnapshotID:  snapKeep,
		},
	}
	sharedSeed.Performance["char-2"] = sharedSeed.Performance["char-1"]

	orphanCreated, err := store.Create(ctx, orphanSeed)
	if err != nil {
		t.Fatalf("Create(orphan) failed: %v", err)
	}
	sharedCreated, err := store.Create(ctx, sharedSeed)
	if err != nil {
		t.Fatalf("Create(shared) failed: %v", err)
	}
	t.Cleanup(func() {
		_, _ = db.Collection(aggregatesCollection).Doc(orphanCreated.ID).Delete(context.Background())
		_, _ = db.Collection(aggregatesCollection).Doc(sharedCreated.ID).Delete(context.Background())
	})

	siblings, err := store.RemoveSessionLinks(ctx, sessDel)
	if err != nil {
		t.Fatalf("RemoveSessionLinks failed: %v", err)
	}
	if !slices.Equal(siblings, []string{sessSibling}) {
		t.Fatalf("expected surviving sibling [%s], got %v", sessSibling, siblings)
	}

	_, orphanFound, err := store.GetByActivityID(ctx, orphanSeed.ActivityID)
	if err != nil {
		t.Fatalf("GetByActivityID(orphan) failed: %v", err)
	}
	if orphanFound {
		t.Fatalf("expected orphaned aggregate to be deleted")
	}

	sharedAfter, sharedFound, err := store.GetByActivityID(ctx, sharedSeed.ActivityID)
	if err != nil || !sharedFound {
		t.Fatalf("GetByActivityID(shared) failed: found=%v err=%v", sharedFound, err)
	}
	if !slices.Equal(sharedAfter.SessionIDs, []string{sessSibling}) {
		t.Fatalf("expected sessionIds [%s], got %v", sessSibling, sharedAfter.SessionIDs)
	}
	if _, exists := sharedAfter.SnapshotLinks["char-1"]; exists {
		t.Fatalf("expected char-1 snapshotLink removed when snapshotId was empty")
	}
	if _, exists := sharedAfter.Performance["char-1"]; exists {
		t.Fatalf("expected char-1 performance removed")
	}
	if sharedAfter.SnapshotLinks["char-2"].SessionID != sessSibling {
		t.Fatalf("expected char-2 sibling link preserved, got %+v", sharedAfter.SnapshotLinks["char-2"])
	}
}
