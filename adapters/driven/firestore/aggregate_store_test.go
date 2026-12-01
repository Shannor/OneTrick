package firestore

import (
	"context"
	"errors"
	"fmt"
	"oneTrick/core/domain"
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

func TestAggregateDocRoundTrip(t *testing.T) {
	now := time.Date(2026, 3, 15, 14, 30, 0, 0, time.UTC)
	orig := sampleDomainAggregate("agg-1", "act-1", now)

	doc := toAggregateDoc(orig)
	got := fromAggregateDoc(doc)

	if !reflect.DeepEqual(got, orig) {
		t.Fatalf("round-trip mismatch:\ngot:  %+v\nwant: %+v", got, orig)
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

	bySnapControl, err := store.ListBySnapshotID(ctx, snap1, "control")
	if err != nil || len(bySnapControl) != 1 {
		t.Fatalf("ListBySnapshotID(control) expected 1, got %d err=%v", len(bySnapControl), err)
	}
	bySnapTrials, err := store.ListBySnapshotID(ctx, snap1, "trials")
	if err != nil || len(bySnapTrials) != 0 {
		t.Fatalf("ListBySnapshotID(trials) expected 0, got %d err=%v", len(bySnapTrials), err)
	}

	// 3. MergeSessionActivity adds second character and preserves first.
	if err := store.MergeSessionActivity(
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

	// 5. RebindSnapshotLink replaces snap1 with snapTarget and records originalSnapshotId.
	plan := stamped.RebindSnapshot("char-1", snap1, snapTarget)
	if err := store.RebindSnapshotLink(ctx, created.ID, "char-1", plan.SnapshotIDs, plan.UpdatedLink); err != nil {
		t.Fatalf("RebindSnapshotLink failed: %v", err)
	}
	rebound, _, err := store.GetByActivityID(ctx, act1)
	if err != nil {
		t.Fatalf("GetByActivityID after rebind failed: %v", err)
	}
	if !slices.Contains(rebound.SnapshotIDs, snapTarget) || slices.Contains(rebound.SnapshotIDs, snap1) {
		t.Fatalf("unexpected snapshotIds after rebind: %v", rebound.SnapshotIDs)
	}
	if rebound.SnapshotLinks["char-1"].SnapshotID != snapTarget || rebound.SnapshotLinks["char-1"].ConfidenceSource != domain.ConfidenceSourceUser {
		t.Fatalf("unexpected char-1 link after rebind: %+v", rebound.SnapshotLinks["char-1"])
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

	// 10. Delete removes document.
	if err := store.Delete(ctx, agg2.ID); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	_, stillFound, err := store.GetByActivityID(ctx, act2)
	if err != nil || stillFound {
		t.Fatalf("expected agg2 deleted, found=%v err=%v", stillFound, err)
	}
}
