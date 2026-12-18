package firestore

import (
	"context"
	"errors"
	"fmt"
	"oneTrick/core/domain"
	"oneTrick/utils"
	"os"
	"reflect"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"google.golang.org/api/option"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

func TestLegacyUnindexedUsersCache(t *testing.T) {
	t.Run("serializes concurrent cold-cache refreshes without stampede", func(t *testing.T) {
		var loadCalls atomic.Int32
		store := &UserStore{
			loadAllUsersFn: func(_ context.Context) ([]domain.User, error) {
				loadCalls.Add(1)
				time.Sleep(25 * time.Millisecond)
				return []domain.User{
					{ID: "legacy-1", DisplayName: "OldUser"},
					{ID: "indexed-1", DisplayName: "NewUser", DisplayNameLower: "newuser", UniqueName: "NewUser#1234", UniqueNameLower: "newuser#1234"},
				}, nil
			},
		}

		const workers = 10
		var wg sync.WaitGroup
		wg.Add(workers)
		for range workers {
			go func() {
				defer wg.Done()
				users, err := store.getLegacyUnindexedUsers(context.Background())
				if err != nil {
					t.Errorf("unexpected error: %v", err)
				}
				if len(users) != 1 || users[0].ID != "legacy-1" {
					t.Errorf("expected 1 legacy user legacy-1, got %+v", users)
				}
			}()
		}
		wg.Wait()

		if got := loadCalls.Load(); got != 1 {
			t.Fatalf("expected exactly 1 collection scan under concurrent cold requests, got %d", got)
		}
	})

	t.Run("short-circuits future scans once all users are indexed and evicts backfilled users in-place", func(t *testing.T) {
		var loadCalls atomic.Int32
		store := &UserStore{
			loadAllUsersFn: func(_ context.Context) ([]domain.User, error) {
				loadCalls.Add(1)
				return []domain.User{
					{ID: "legacy-1", DisplayName: "OldOne"},
					{ID: "legacy-2", DisplayName: "OldTwo"},
				}, nil
			},
		}

		users, err := store.getLegacyUnindexedUsers(context.Background())
		if err != nil || len(users) != 2 {
			t.Fatalf("expected 2 legacy users, got len=%d err=%v", len(users), err)
		}

		store.evictLegacyUser("legacy-1")
		users, err = store.getLegacyUnindexedUsers(context.Background())
		if err != nil || len(users) != 1 || users[0].ID != "legacy-2" {
			t.Fatalf("expected only legacy-2 after in-place eviction, got %+v (err=%v)", users, err)
		}
		if got := loadCalls.Load(); got != 1 {
			t.Fatalf("expected 1 total load call after in-place eviction, got %d", got)
		}

		store.evictLegacyUser("legacy-2")
		store.legacyMu.Lock()
		store.legacyExpiresAt = time.Now().Add(-time.Hour)
		store.legacyMu.Unlock()

		users, err = store.getLegacyUnindexedUsers(context.Background())
		if err != nil || len(users) != 0 {
			t.Fatalf("expected 0 legacy users after full backfill, got %+v (err=%v)", users, err)
		}
		if got := loadCalls.Load(); got != 1 {
			t.Fatalf("expected no rescan once legacyAllIndexed=true, got %d load calls", got)
		}
	})

	t.Run("caps legacy fallback matches at userPrefixLimit", func(t *testing.T) {
		legacy := make([]domain.User, 0, 40)
		for i := range 40 {
			legacy = append(legacy, domain.User{
				ID:          "u-" + strconv.Itoa(i),
				DisplayName: "Alpha" + strconv.Itoa(i),
			})
		}
		matched := matchLegacyUsers(legacy, "a", map[string]domain.User{"u-0": legacy[0]}, userPrefixLimit)
		if len(matched) != userPrefixLimit {
			t.Fatalf("expected legacy matches capped at %d, got %d", userPrefixLimit, len(matched))
		}
		for _, u := range matched {
			if u.ID == "u-0" {
				t.Fatalf("expected already-matched user u-0 to be skipped")
			}
		}
	})
}

func TestUserBatchChunkLimits(t *testing.T) {
	input := make([]string, 0, 70)
	for i := range 65 {
		input = append(input, "id-"+strconv.Itoa(i))
	}
	input = append(input, "", "   ", "id-0", "id-10", "id-64")

	unique := utils.UniqueTrimmedStrings(input)
	chunks := utils.Chunk(unique, userInBatchLimit)
	if len(chunks) != 3 {
		t.Fatalf("expected 3 chunks (30, 30, 5), got %d", len(chunks))
	}
	if len(chunks[0]) != 30 || len(chunks[1]) != 30 || len(chunks[2]) != 5 {
		t.Fatalf("unexpected chunk sizes: %d, %d, %d", len(chunks[0]), len(chunks[1]), len(chunks[2]))
	}

	orChunks := utils.Chunk(unique, userOrInBatchLimit)
	if len(orChunks) != 5 {
		t.Fatalf("expected 5 OrFilter chunks (15, 15, 15, 15, 5), got %d", len(orChunks))
	}
	if len(orChunks[0]) != 15 || len(orChunks[4]) != 5 {
		t.Fatalf("unexpected OrFilter chunk sizes: first=%d last=%d", len(orChunks[0]), len(orChunks[4]))
	}
}

func TestUserDocRoundTrip(t *testing.T) {
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	orig := domain.User{
		ID:                  "u-1",
		MemberID:            "bnet-1",
		PrimaryMembershipID: "pm-1",
		UniqueName:          "Guardian#1234",
		DisplayName:         "Guardian",
		DisplayNameLower:    "guardian",
		UniqueNameLower:     "guardian#1234",
		Memberships: []domain.Membership{
			{ID: "pm-1", Type: 3, DisplayName: "GuardianSteam"},
		},
		CreatedAt:    now,
		CharacterIDs: []string{"char-1"},
		Characters: []domain.Character{
			{
				ID:                  "char-1",
				Class:               "Hunter",
				Race:                "Exo",
				CurrentTitle:        "Flawless",
				Light:               2020,
				EmblemURL:           "/emblem.png",
				EmblemBackgroundURL: "/bg.png",
				EmblemColor:         domain.Color{Red: 10, Green: 20, Blue: 30, Alpha: 255},
				Stats: map[string]domain.ClassStat{
					"Mobility": {
						Name:            "Mobility",
						Description:     "Move speed",
						Icon:            "/mob.png",
						HasIcon:         true,
						StatCategory:    1,
						AggregationType: 2,
						Value:           100,
					},
				},
			},
		},
		LastUpdatedCharacters: now.Add(time.Hour),
	}

	doc := toUserDoc(orig)
	got := fromUserDoc(doc, "fallback-id")
	if !reflect.DeepEqual(got, orig) {
		t.Fatalf("round-trip mismatch:\ngot:  %+v\nwant: %+v", got, orig)
	}

	emptyIDDoc := doc
	emptyIDDoc.ID = ""
	if fallback := fromUserDoc(emptyIDDoc, "doc-ref-id"); fallback.ID != "doc-ref-id" {
		t.Fatalf("expected fallback doc ID doc-ref-id, got %q", fallback.ID)
	}
}

func TestMergeUsersByID(t *testing.T) {
	initial := map[string]domain.User{
		"u-1": {ID: "u-1", DisplayName: "Alpha"},
	}

	merged := mergeUsersByID(initial, []domain.User{
		{ID: "", DisplayName: "Ignored"},
		{ID: "u-2", DisplayName: "Beta"},
		{ID: "u-1", DisplayName: "AlphaUpdated"},
	})

	if len(initial) != 1 || initial["u-1"].DisplayName != "Alpha" {
		t.Fatalf("expected original map to remain unmodified, got %+v", initial)
	}
	if len(merged) != 2 || merged["u-1"].DisplayName != "AlphaUpdated" || merged["u-2"].DisplayName != "Beta" {
		t.Fatalf("unexpected merged map: %+v", merged)
	}
}

func TestDecodeUserDocsHandlesNilSnapshots(t *testing.T) {
	got, err := decodeUserDocs([]*firestore.DocumentSnapshot{nil})
	if err != nil {
		t.Fatalf("unexpected error for nil snapshot: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("expected 0 users, got %+v", got)
	}
}

func TestFirestoreEmulatorUserStoreWireCompatibility(t *testing.T) {
	if os.Getenv("FIRESTORE_EMULATOR_HOST") == "" {
		t.Skip("FIRESTORE_EMULATOR_HOST not set; skipping Firestore emulator integration test")
	}

	ctx := context.Background()
	db, err := firestore.NewClient(ctx, "gruntt-destiny-test")
	if err != nil {
		t.Fatalf("failed to create Firestore emulator client: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	store := NewUserStore(db)
	runID := fmt.Sprintf("%d", time.Now().UnixNano())
	now := time.Date(2026, 11, 20, 15, 0, 0, 0, time.UTC)

	legacyDocID := "emu-wire-legacy-" + runID
	createdID := ""
	t.Cleanup(func() {
		_, _ = db.Collection(usersCollection).Doc(legacyDocID).Delete(context.Background())
		if createdID != "" {
			_, _ = db.Collection(usersCollection).Doc(createdID).Delete(context.Background())
		}
	})

	// Seed a raw document matching the exact historical wire schema ("color" and capitalized "Stats").
	rawSeed := map[string]any{
		"id":                  legacyDocID,
		"memberId":            "bnet-legacy-" + runID,
		"primaryMembershipId": "pm-legacy-" + runID,
		"uniqueName":          "LegacyWire#4321",
		"displayName":         "LegacyWire",
		"memberships": []map[string]any{
			{"id": "pm-legacy-" + runID, "type": int64(3), "displayName": "LegacySteam"},
		},
		"createdAt":    now,
		"characterIds": []string{"char-legacy-" + runID},
		"characters": []map[string]any{
			{
				"id":                  "char-legacy-" + runID,
				"class":               "Warlock",
				"race":                "Awoken",
				"currentTitle":        "Glorious",
				"light":               int64(2015),
				"emblemURL":           "/e.png",
				"emblemBackgroundURL": "/b.png",
				"color": map[string]any{
					"red":   int64(11),
					"green": int64(22),
					"blue":  int64(33),
					"alpha": int64(255),
				},
				"Stats": map[string]any{
					"Recovery": map[string]any{
						"name":        "Recovery",
						"description": "Shield regen",
						"icon":        "/rec.png",
						"hasIcon":     true,
						"value":       int64(100),
					},
				},
			},
		},
		"lastUpdatedCharacters": now,
	}
	if _, err := db.Collection(usersCollection).Doc(legacyDocID).Set(ctx, rawSeed); err != nil {
		t.Fatalf("failed to seed raw legacy user doc: %v", err)
	}

	// Verify reading by id, memberId, and primaryMembershipId all decode color & Stats.
	for _, lookup := range []string{legacyDocID, "bnet-legacy-" + runID, "pm-legacy-" + runID} {
		got, err := store.GetUser(ctx, lookup)
		if err != nil {
			t.Fatalf("GetUser(%q) failed: %v", lookup, err)
		}
		if got.ID != legacyDocID {
			t.Fatalf("expected ID %s, got %s", legacyDocID, got.ID)
		}
		if len(got.Characters) != 1 {
			t.Fatalf("expected 1 character, got %d", len(got.Characters))
		}
		ch := got.Characters[0]
		if ch.EmblemColor != (domain.Color{Red: 11, Green: 22, Blue: 33, Alpha: 255}) {
			t.Fatalf("unexpected decoded EmblemColor: %+v", ch.EmblemColor)
		}
		rec, ok := ch.Stats["Recovery"]
		if !ok || rec.Value != 100 || rec.Description != "Shield regen" {
			t.Fatalf("unexpected decoded Stats: %+v", ch.Stats)
		}
	}

	lookups := []string{legacyDocID, "bnet-legacy-" + runID, "pm-legacy-" + runID}
	batchedLookups := []string{" " + legacyDocID + " "}
	for i := range userLookupInBatchLimit {
		batchedLookups = append(batchedLookups, fmt.Sprintf("nonexistent-%s-%d", runID, i))
	}
	batchedLookups = append(batchedLookups, lookups...)
	users, err := store.FindByLookupIDs(ctx, batchedLookups)
	if err != nil || len(users) != len(lookups) {
		t.Fatalf("FindByLookupIDs expected the three aliases, got %v, err=%v", users, err)
	}
	for _, lookup := range lookups {
		if users[lookup].ID != legacyDocID {
			t.Fatalf("FindByLookupIDs[%q] = %q, want %q", lookup, users[lookup].ID, legacyDocID)
		}
	}

	if _, err := store.GetUser(ctx, "nonexistent-"+runID); !errors.Is(err, domain.ErrUserNotFound) {
		t.Fatalf("expected domain.ErrUserNotFound, got %v", err)
	}

	// Verify Create + UpdateCharacters write the exact historical wire keys ("color" and "Stats").
	created, err := store.Create(ctx, domain.User{
		MemberID:            "999" + runID[len(runID)-6:],
		PrimaryMembershipID: "888" + runID[len(runID)-6:],
		UniqueName:          "FreshWire#1111",
		DisplayName:         "FreshWire",
		DisplayNameLower:    "freshwire",
		UniqueNameLower:     "freshwire#1111",
		Memberships:         []domain.Membership{{ID: "888" + runID[len(runID)-6:], Type: 3, DisplayName: "FreshSteam"}},
		CreatedAt:           now,
	})
	if err != nil {
		t.Fatalf("Create failed: %v", err)
	}
	createdID = created.ID
	if createdID == "" {
		t.Fatal("expected generated document ID from Create")
	}

	updatedChars := []domain.Character{
		{
			ID:                  "char-fresh-" + runID,
			Class:               "Titan",
			Race:                "Human",
			Light:               2020,
			EmblemURL:           "/titan.png",
			EmblemBackgroundURL: "/titan-bg.png",
			EmblemColor:         domain.Color{Red: 1, Green: 2, Blue: 3, Alpha: 255},
			Stats: map[string]domain.ClassStat{
				"Resilience": {Name: "Resilience", Description: "Damage resist", Value: 100},
			},
		},
	}
	if err := store.UpdateCharacters(ctx, createdID, updatedChars, []string{"char-fresh-" + runID}, now.Add(time.Minute)); err != nil {
		t.Fatalf("UpdateCharacters failed: %v", err)
	}

	// Verify conditional roster sync skips stale expectedUpdatedAt and older observedAt, and applies when unchanged.
	staleUpdated, err := store.UpdateCharactersIfUnchanged(ctx, createdID, now, []domain.Character{{ID: "char-stale-" + runID}}, []string{"char-stale-" + runID}, now.Add(2*time.Minute))
	if err != nil || staleUpdated {
		t.Fatalf("expected stale conditional update to be skipped, got updated=%v err=%v", staleUpdated, err)
	}
	olderObsUpdated, err := store.UpdateCharactersIfUnchanged(ctx, createdID, now.Add(time.Minute), []domain.Character{{ID: "char-older-" + runID}}, []string{"char-older-" + runID}, now.Add(30*time.Second))
	if err != nil || olderObsUpdated {
		t.Fatalf("expected older observation time to be skipped, got updated=%v err=%v", olderObsUpdated, err)
	}
	matchedUpdated, err := store.UpdateCharactersIfUnchanged(ctx, createdID, now.Add(time.Minute), updatedChars, []string{"char-fresh-" + runID}, now.Add(2*time.Minute))
	if err != nil || !matchedUpdated {
		t.Fatalf("expected matching conditional update to succeed, got updated=%v err=%v", matchedUpdated, err)
	}

	snap, err := db.Collection(usersCollection).Doc(createdID).Get(ctx)
	if err != nil {
		t.Fatalf("raw Get failed: %v", err)
	}
	rawMap := snap.Data()
	rawChars, ok := rawMap["characters"].([]any)
	if !ok || len(rawChars) != 1 {
		t.Fatalf("expected 1 raw character entry, got %#v", rawMap["characters"])
	}
	rawChar, ok := rawChars[0].(map[string]any)
	if !ok {
		t.Fatalf("expected character map, got %T", rawChars[0])
	}
	if _, hasColor := rawChar["color"]; !hasColor {
		t.Fatalf("expected wire field 'color' on characterDoc, got keys: %#v", rawChar)
	}
	if _, hasEmblemColor := rawChar["emblemColor"]; hasEmblemColor {
		t.Fatalf("unexpected wire field 'emblemColor' on characterDoc")
	}
	if _, hasStats := rawChar["Stats"]; !hasStats {
		t.Fatalf("expected capitalized wire field 'Stats' on characterDoc, got keys: %#v", rawChar)
	}

	// Verify trimmed GetUser, FindByCharacterIDs, GetByIDs, UpdateSearchFields, FindByPrefix, and Update NotFound guards.
	trimmedLookup, err := store.GetUser(ctx, "  "+legacyDocID+"  ")
	if err != nil || trimmedLookup.ID != legacyDocID {
		t.Fatalf("trimmed GetUser mismatch: id=%q err=%v", trimmedLookup.ID, err)
	}
	byChars, err := store.FindByCharacterIDs(ctx, []string{"char-fresh-" + runID, "char-legacy-" + runID})
	if err != nil || len(byChars) != 2 {
		t.Fatalf("FindByCharacterIDs expected 2 users, got len=%d err=%v", len(byChars), err)
	}
	byIDs, err := store.GetByIDs(ctx, []string{createdID, legacyDocID, "missing-" + runID})
	if err != nil || len(byIDs) != 2 {
		t.Fatalf("GetByIDs expected 2 users, got len=%d err=%v", len(byIDs), err)
	}
	if err := store.UpdateSearchFields(ctx, legacyDocID, "legacywire", "legacywire#4321"); err != nil {
		t.Fatalf("UpdateSearchFields failed: %v", err)
	}

	missingID := "missing-update-" + runID
	if err := store.UpdateCharacters(ctx, "", updatedChars, []string{"char-x"}, now); !errors.Is(err, domain.ErrUserNotFound) {
		t.Fatalf("expected ErrUserNotFound for empty userID in UpdateCharacters, got %v", err)
	}
	if err := store.UpdateCharacters(ctx, missingID, updatedChars, []string{"char-x"}, now); !errors.Is(err, domain.ErrUserNotFound) {
		t.Fatalf("expected ErrUserNotFound for missing userID in UpdateCharacters, got %v", err)
	}
	if err := store.UpdateSearchFields(ctx, "   ", "x", "x"); !errors.Is(err, domain.ErrUserNotFound) {
		t.Fatalf("expected ErrUserNotFound for blank userID in UpdateSearchFields, got %v", err)
	}
	if err := store.UpdateSearchFields(ctx, missingID, "x", "x"); !errors.Is(err, domain.ErrUserNotFound) {
		t.Fatalf("expected ErrUserNotFound for missing userID in UpdateSearchFields, got %v", err)
	}
	if snap, getErr := db.Collection(usersCollection).Doc(missingID).Get(ctx); getErr == nil && snap.Exists() {
		t.Fatalf("expected Update* on missing userID %q not to create a partial document", missingID)
	}

	prefixHits, err := store.FindByPrefix(ctx, "legacywire", "LegacyWire")
	if err != nil {
		t.Fatalf("FindByPrefix failed: %v", err)
	}
	matchedLegacy := false
	for _, u := range prefixHits {
		if u.ID == legacyDocID {
			matchedLegacy = true
		}
	}
	if !matchedLegacy {
		t.Fatalf("expected FindByPrefix to find backfilled user %s, got %+v", legacyDocID, prefixHits)
	}
}

func TestFirestoreEmulatorUserStoreFindByPartyMembershipIDs(t *testing.T) {
	if os.Getenv("FIRESTORE_EMULATOR_HOST") == "" {
		t.Skip("skipping Firestore emulator integration test; set FIRESTORE_EMULATOR_HOST to run")
	}

	ctx := context.Background()
	db, err := firestore.NewClient(ctx, "gruntt-destiny-test")
	if err != nil {
		t.Fatalf("failed to create Firestore emulator client: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	store := NewUserStore(db)
	runID := fmt.Sprintf("%d", time.Now().UnixNano())

	uPrimary := domain.User{
		ID:                  "emu-party-primary-" + runID,
		MemberID:            "bnet-primary-" + runID,
		PrimaryMembershipID: "pm-primary-" + runID,
		DisplayName:         "PrimaryMatch",
	}
	uMember := domain.User{
		ID:                  "emu-party-member-" + runID,
		MemberID:            "bnet-member-" + runID,
		PrimaryMembershipID: "pm-member-" + runID,
		DisplayName:         "MemberMatch",
	}
	uOther := domain.User{
		ID:                  "emu-party-other-" + runID,
		MemberID:            "bnet-other-" + runID,
		PrimaryMembershipID: "pm-other-" + runID,
		DisplayName:         "OtherUser",
	}

	seeded := []domain.User{uPrimary, uMember, uOther}
	for _, u := range seeded {
		if _, err := db.Collection(usersCollection).Doc(u.ID).Set(ctx, toUserDoc(u)); err != nil {
			t.Fatalf("failed to seed user %s: %v", u.ID, err)
		}
	}
	t.Cleanup(func() {
		for _, u := range seeded {
			_, _ = db.Collection(usersCollection).Doc(u.ID).Delete(ctx)
		}
	})

	lookupIDs := make([]string, 0, 20)
	lookupIDs = append(lookupIDs, uPrimary.PrimaryMembershipID, uPrimary.MemberID)
	for i := range 16 {
		lookupIDs = append(lookupIDs, fmt.Sprintf("unmatched-%s-%d", runID, i))
	}
	lookupIDs = append(lookupIDs, uMember.MemberID)

	got, err := store.FindByPartyMembershipIDs(ctx, lookupIDs)
	if err != nil {
		t.Fatalf("FindByPartyMembershipIDs failed: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 deduplicated matched users, got %d: %+v", len(got), got)
	}
	byID := make(map[string]domain.User, len(got))
	for _, u := range got {
		byID[u.ID] = u
	}
	if _, ok := byID[uPrimary.ID]; !ok {
		t.Fatalf("expected %s to match via primaryMembershipId/memberId", uPrimary.ID)
	}
	if _, ok := byID[uMember.ID]; !ok {
		t.Fatalf("expected %s to match via memberId in second chunk", uMember.ID)
	}
}

func TestFirestoreEmulatorUserLookupContinuesAfterFailedBatch(t *testing.T) {
	host := os.Getenv("FIRESTORE_EMULATOR_HOST")
	if host == "" {
		t.Skip("FIRESTORE_EMULATOR_HOST not set")
	}
	// Supply our own emulator connection so the interceptor can fail one query.
	t.Setenv("FIRESTORE_EMULATOR_HOST", "")
	queryFailure := errors.New("injected batch failure")
	var queryCalls atomic.Int32
	conn, err := grpc.NewClient(host,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithStreamInterceptor(func(ctx context.Context, desc *grpc.StreamDesc, conn *grpc.ClientConn,
			method string, streamer grpc.Streamer, opts ...grpc.CallOption) (grpc.ClientStream, error) {
			if method == "/google.firestore.v1.Firestore/RunQuery" && queryCalls.Add(1) == 1 {
				return nil, queryFailure
			}
			return streamer(ctx, desc, conn, method, opts...)
		}),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	db, err := firestore.NewClient(ctx, "gruntt-destiny-test", option.WithGRPCConn(conn))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	userID := fmt.Sprintf("lookup-batch-%d", time.Now().UnixNano())
	doc := db.Collection(usersCollection).Doc(userID)
	if _, err := doc.Set(ctx, userDoc{ID: userID}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = doc.Delete(context.Background()) })

	ids := make([]string, 0, userLookupInBatchLimit+1)
	for i := range userLookupInBatchLimit {
		ids = append(ids, fmt.Sprintf("%s-missing-%d", userID, i))
	}
	ids = append(ids, userID)
	users, err := NewUserStore(db).FindByLookupIDs(ctx, ids)
	if err == nil || users[userID].ID != userID || queryCalls.Load() != 2 {
		t.Fatalf("expected a batch error and the later user, got users=%v, err=%v, queries=%d", users, err, queryCalls.Load())
	}
}
