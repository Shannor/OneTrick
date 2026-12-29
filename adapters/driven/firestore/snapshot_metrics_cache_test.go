package firestore

import (
	"context"
	"crypto/sha256"
	"fmt"
	"maps"
	"oneTrick/adapters/driven/firestore/snapshotmetrics"
	"oneTrick/core/domain"
	"oneTrick/core/gamemode"
	"oneTrick/core/stats"
	"os"
	"strings"
	"testing"

	"cloud.google.com/go/firestore"
	"golang.org/x/sync/errgroup"
	"google.golang.org/api/option"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
)

func TestFirestoreEmulatorSnapshotMetricsAfterSync(t *testing.T) {
	if os.Getenv("FIRESTORE_EMULATOR_HOST") == "" {
		t.Skip("FIRESTORE_EMULATOR_HOST is required")
	}
	ctx := t.Context()
	db, err := firestore.NewClient(ctx, "ot41-sync-test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ref := db.Collection(aggregatesCollection).NewDoc()
	characterID := ref.ID
	root := snapshotMetricsRef(db, characterID)
	t.Cleanup(func() {
		cleanup := context.Background()
		if epoch, _, err := snapshotmetrics.SyncEpoch(snapshotmetrics.SyncRef(db).Get(cleanup)); err == nil {
			_, _ = snapshotMetricsRefForEpoch(db, characterID, snapshotMetricsEpoch("", epoch)).Delete(cleanup)
		}
		_, _ = snapshotmetrics.SyncRef(db).Delete(cleanup)
		_, _ = root.Delete(cleanup)
		_, _ = ref.Delete(cleanup)
	})
	// Simulate a root left behind by an earlier import without its shards.
	if _, err := root.Set(ctx, snapshotMetricsDoc{Generation: "missing"}); err != nil {
		t.Fatal(err)
	}
	if err := snapshotmetrics.SetSyncing(ctx, db, true); err != nil {
		t.Fatal(err)
	}
	agg := domain.Aggregate{
		ID: ref.ID, CharacterIDs: []string{characterID},
		SnapshotLinks: map[string]domain.SnapshotLink{characterID: {SnapshotID: "imported"}},
		Performance:   map[string]domain.Performance{characterID: {}},
	}
	if _, err := ref.Set(ctx, toAggregateDoc(agg)); err != nil {
		t.Fatal(err)
	}
	writer, reader := NewSnapshotMetricsStores(db, SnapshotMetricsConfig{})
	assertSnapshot := func(id string) {
		t.Helper()
		got, err := reader.GetSnapshotMatchTotals(ctx, characterID, "")
		if err != nil || !maps.Equal(got, map[string]stats.SnapshotMatchTotals{id: {Games: 1}}) {
			t.Fatalf("totals = %v, %v, want one game for %s", got, err, id)
		}
	}
	assertSnapshot("imported")
	agg.SnapshotLinks[characterID] = domain.SnapshotLink{SnapshotID: "during-sync"}
	if _, err := writer.Create(ctx, agg); err != nil {
		t.Fatal(err)
	}
	if err := snapshotmetrics.SetSyncing(ctx, db, false); err != nil {
		t.Fatal(err)
	}
	assertSnapshot("during-sync")
	agg.SnapshotLinks[characterID] = domain.SnapshotLink{SnapshotID: "after-sync"}
	if _, err := writer.Create(ctx, agg); err != nil {
		t.Fatal(err)
	}
	assertSnapshot("after-sync")
}

func TestFirestoreEmulatorSnapshotMetricsPublicationFailure(t *testing.T) {
	if os.Getenv("FIRESTORE_EMULATOR_HOST") == "" {
		t.Skip("FIRESTORE_EMULATOR_HOST is required")
	}
	ctx := t.Context()
	const project = "gruntt-destiny-test"
	db, err := firestore.NewClient(ctx, project)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ref := db.Collection(aggregatesCollection).NewDoc()
	root := snapshotMetricsRef(db, ref.ID)
	t.Cleanup(func() {
		_, _ = root.Delete(context.Background())
		_, _ = ref.Delete(context.Background())
	})
	if _, err := ref.Set(ctx, toAggregateDoc(domain.Aggregate{
		CharacterIDs:  []string{ref.ID},
		SnapshotLinks: map[string]domain.SnapshotLink{ref.ID: {SnapshotID: "legacy"}},
		Performance:   map[string]domain.Performance{ref.ID: {}},
	})); err != nil {
		t.Fatal(err)
	}
	conn, err := grpc.NewClient(os.Getenv("FIRESTORE_EMULATOR_HOST"),
		grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithUnaryInterceptor(
			func(ctx context.Context, method string, req, reply any, conn *grpc.ClientConn, invoke grpc.UnaryInvoker, opts ...grpc.CallOption) error {
				if strings.HasSuffix(method, "/Commit") {
					return status.Error(codes.PermissionDenied, "rollup write rejected by test")
				}
				return invoke(ctx, method, req, reply, conn, opts...)
			},
		))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	t.Setenv("FIRESTORE_EMULATOR_HOST", "")
	failingDB, err := firestore.NewClient(ctx, project, option.WithGRPCConn(conn))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = failingDB.Close() })
	want := map[string]stats.SnapshotMatchTotals{"legacy": {Games: 1}}
	got, err := NewStatsStore(failingDB).GetSnapshotMatchTotals(ctx, ref.ID, "")
	if err != nil || !maps.Equal(got, want) {
		t.Fatalf("totals after failed publication = %v, %v, want %v", got, err, want)
	}
	if _, err := root.Get(ctx); status.Code(err) != codes.NotFound {
		t.Fatalf("expected failed publication to leave the root absent, got %v", err)
	}
	if _, err := NewStatsStore(db).GetSnapshotMatchTotals(ctx, ref.ID, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Get(ctx); err != nil {
		t.Fatalf("later publication did not succeed: %v", err)
	}
}

func TestFirestoreEmulatorSnapshotMetricsShards(t *testing.T) {
	if os.Getenv("FIRESTORE_EMULATOR_HOST") == "" {
		t.Skip("FIRESTORE_EMULATOR_HOST is required")
	}
	ctx := t.Context()
	db, err := firestore.NewClient(ctx, "gruntt-destiny-test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	stat := stats.SnapshotMatchTotals{Games: 1}
	idPrefix := strings.Repeat("s", 512)
	sample, err := encodeSnapshotMetrics(snapshotTotalsByMode{"": {idPrefix + "000000": stat}})
	if err != nil {
		t.Fatal(err)
	}
	entryBytes := len(sample) - len(`{"":{}}`) + 1 // Include the comma between entries.
	entryCount := (maxSnapshotMetricsBytes - len(`{"":{}}`)) / entryBytes
	sourceID := strings.Repeat("a", 1000)
	targetID := strings.Repeat("b", 1000)
	for snapshotShardBit(sha256.Sum256([]byte(sourceID)), 0) == snapshotShardBit(sha256.Sum256([]byte(targetID)), 0) {
		targetID += "b"
	}
	match := stats.CharacterMatchStat{SnapshotID: sourceID, Kills: 3, Won: true}
	mode := gamemode.Trials
	want := stats.SnapshotMatchTotals{}.WithMatch(match)

	reader, writer := NewStatsStore(db), NewAggregateStore(db)
	for _, scenario := range []string{"initial setup", "inline growth", "shard growth"} {
		t.Run(scenario, func(t *testing.T) {
			base := snapshotTotalsByMode{"": make(map[string]stats.SnapshotMatchTotals, entryCount)}
			sourceBit := snapshotShardBit(sha256.Sum256([]byte(sourceID)), 0)
			for i := 0; len(base[""]) < entryCount; i++ {
				id := fmt.Sprintf("%s%06d", idPrefix, i)
				if scenario != "shard growth" || snapshotShardBit(sha256.Sum256([]byte(id)), 0) == sourceBit {
					base[""][id] = stat
				}
			}
			payload, err := encodeSnapshotMetrics(base)
			if err != nil {
				t.Fatal(err)
			}
			matchRef := db.Collection(aggregatesCollection).NewDoc()
			concurrentMatch := db.Collection(aggregatesCollection).NewDoc()
			unreadable := db.Collection(aggregatesCollection).NewDoc()
			characterID := "shards-" + matchRef.ID
			root := snapshotMetricsRef(db, characterID)
			t.Cleanup(func() {
				cleanup := context.Background()
				if doc, err := root.Get(cleanup); err == nil {
					if stored, err := readSnapshotMetricsDoc(doc); err == nil && stored.Generation != "" {
						if shards, err := snapshotMetricsShards(root, stored.Generation).Documents(cleanup).GetAll(); err == nil {
							for _, shard := range shards {
								_, _ = shard.Ref.Delete(cleanup)
							}
						}
					}
				}
				_, _ = root.Delete(cleanup)
				_, _ = matchRef.Delete(cleanup)
				_, _ = concurrentMatch.Delete(cleanup)
				_, _ = unreadable.Delete(cleanup)
			})

			agg := domain.Aggregate{
				ID:              matchRef.ID,
				CharacterIDs:    []string{characterID},
				SnapshotIDs:     []string{sourceID},
				ActivityDetails: domain.ActivityInfo{EstimatedGameMode: mode},
				SnapshotLinks:   map[string]domain.SnapshotLink{characterID: {SnapshotID: sourceID}},
				Performance: map[string]domain.Performance{characterID: {PlayerStats: domain.PlayerStats{
					Kills: domain.StatValuePair{Value: 3, Present: true}, Standing: domain.StatValuePair{Present: true},
				}}},
			}
			switch scenario {
			case "initial setup":
				// Supply the result of the initial history scan without seeding
				// thousands of otherwise identical aggregate documents.
				initial := snapshotTotalsByMode{"": maps.Clone(base[""])}
				initial.applyMatch(snapshotMatchContribution{match, mode}, true)
				if _, err := matchRef.Set(ctx, toAggregateDoc(agg)); err != nil {
					t.Fatal(err)
				}
				if _, err := root.Set(ctx, map[string]int{"version": 1}); err != nil {
					t.Fatal(err)
				}
				oldRoot, err := root.Get(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := root.Set(ctx, map[string]int{"version": 2}); err != nil {
					t.Fatal(err)
				}
				if err := reader.initializeSnapshotMetrics(ctx, root, oldRoot, initial); err != nil {
					t.Fatal(err)
				}
				current, err := root.Get(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if stored, err := readSnapshotMetricsDoc(current); err != nil || stored.Generation != "" {
					t.Fatalf("stale initialization was published, generation=%q, error=%v", stored.Generation, err)
				}
				if err := reader.initializeSnapshotMetrics(ctx, root, current, initial); err != nil {
					t.Fatal(err)
				}
			case "inline growth":
				if _, err := root.Set(ctx, snapshotMetricsDoc{Totals: payload}); err != nil {
					t.Fatal(err)
				}
				other := agg
				other.ID = concurrentMatch.ID
				runSnapshotMetricsOperations(t, func() error {
					_, err := writer.Create(ctx, agg)
					return err
				}, func() error {
					_, err := writer.Create(ctx, other)
					return err
				})
			case "shard growth":
				generation := root.Collection("generations").NewDoc().ID
				shards := snapshotMetricsShards(root, generation)
				for _, bit := range []byte{'0', '1'} {
					leaf := snapshotMetricsDoc{Totals: []byte("{}"), Leaf: true}
					if bit == sourceBit {
						leaf.Totals = payload
					}
					if _, err := shards.Doc(string(bit)).Set(ctx, leaf); err != nil {
						t.Fatal(err)
					}
				}
				if _, err := root.Set(ctx, snapshotMetricsDoc{Generation: generation}); err != nil {
					t.Fatal(err)
				}
				if _, err := writer.Create(ctx, agg); err != nil {
					t.Fatal(err)
				}
				doc, err := shards.Doc(string(sourceBit)).Get(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if stored, err := readSnapshotMetricsDoc(doc); err != nil || stored.Leaf {
					t.Fatalf("expected the oversized shard to split, leaf=%t, error=%v", stored.Leaf, err)
				}
			}
			doc, err := root.Get(ctx)
			if err != nil {
				t.Fatal(err)
			}
			stored, err := readSnapshotMetricsDoc(doc)
			if err != nil || stored.Generation == "" || len(stored.Totals) != 0 {
				t.Fatalf("expected sharded root, generation=%q, inline bytes=%d, error=%v", stored.Generation, len(stored.Totals), err)
			}
			assertTotals := func(mode string, want map[string]stats.SnapshotMatchTotals) {
				t.Helper()
				got, err := reader.GetSnapshotMatchTotals(ctx, characterID, mode)
				if err != nil || !maps.Equal(got, want) {
					t.Fatalf("GetSnapshotMatchTotals(%q) returned %d totals, %v, want %d totals", mode, len(got), err, len(want))
				}
			}

			if _, err := unreadable.Set(ctx, map[string]any{
				"characterIds":  []string{characterID},
				"snapshotLinks": map[string]any{characterID: "invalid"},
			}); err != nil {
				t.Fatal(err)
			}
			if scenario == "inline growth" {
				assertTotals(mode, map[string]stats.SnapshotMatchTotals{sourceID: want.WithMatch(match)})
				if err := writer.Delete(ctx, concurrentMatch.ID); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := db.Collection(snapshotsCollection).Doc(sourceID).Set(ctx, toSnapshotDoc(domain.CharacterSnapshot{
				ID:           sourceID,
				MergedIntoID: targetID,
			})); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				_, _ = db.Collection(snapshotsCollection).Doc(sourceID).Delete(context.Background())
			})
			assertTotals(mode, map[string]stats.SnapshotMatchTotals{sourceID: want})
			changed, err := writer.RebindSnapshotLink(ctx, matchRef.ID, characterID, sourceID, targetID)
			if !changed || err != nil {
				t.Fatalf("cross-shard rebind: changed=%t, error=%v", changed, err)
			}
			assertTotals(mode, map[string]stats.SnapshotMatchTotals{targetID: want})
			all := maps.Clone(base[""])
			all[targetID] = want
			assertTotals("", all)
			if err := writer.Delete(ctx, matchRef.ID); err != nil {
				t.Fatal(err)
			}
			assertTotals(mode, nil)
			assertTotals("", base[""])
		})
	}
}

func TestFirestoreEmulatorConcurrentSnapshotMetricsInitialization(t *testing.T) {
	if os.Getenv("FIRESTORE_EMULATOR_HOST") == "" {
		t.Skip("FIRESTORE_EMULATOR_HOST is required")
	}
	ctx := t.Context()
	db, err := firestore.NewClient(ctx, "gruntt-destiny-test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	initialRef := db.Collection(aggregatesCollection).NewDoc()
	lateRef := db.Collection(aggregatesCollection).NewDoc()
	characterID := "cold-race-" + initialRef.ID
	root := snapshotMetricsRef(db, characterID)
	t.Cleanup(func() {
		cleanup := context.Background()
		for _, ref := range []*firestore.DocumentRef{root, initialRef, lateRef} {
			_, _ = ref.Delete(cleanup)
		}
	})
	aggregate := func(id, snapshotID string) domain.Aggregate {
		return domain.Aggregate{
			ID: id, CharacterIDs: []string{characterID}, SnapshotIDs: []string{snapshotID},
			SnapshotLinks: map[string]domain.SnapshotLink{characterID: {SnapshotID: snapshotID}},
			Performance:   map[string]domain.Performance{characterID: {}},
		}
	}
	writer, reader := NewSnapshotMetricsStores(db, SnapshotMetricsConfig{})
	if _, err := writer.Create(ctx, aggregate(initialRef.ID, "initial")); err != nil {
		t.Fatal(err)
	}
	startingVersion, err := root.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	scanned := make(snapshotTotalsByMode)
	if _, err := reader.scanCharacterMatchStats(ctx, characterID, "", func(match stats.CharacterMatchStat, mode string) {
		scanned.applyMatch(snapshotMatchContribution{match, mode}, true)
	}, firestore.FieldPath{"activityHistory", "estimatedGameMode"}); err != nil {
		t.Fatal(err)
	}
	runSnapshotMetricsOperations(t, func() error {
		return reader.initializeSnapshotMetrics(ctx, root, startingVersion, scanned)
	}, func() error {
		_, err := writer.Create(ctx, aggregate(lateRef.ID, "late"))
		return err
	})
	// If the write won, the next read initializes from both matches. If the
	// publication won, the writer updates the initialized totals.
	want := map[string]stats.SnapshotMatchTotals{"initial": {Games: 1}, "late": {Games: 1}}
	got, err := reader.GetSnapshotMatchTotals(ctx, characterID, "")
	if err != nil || !maps.Equal(got, want) {
		t.Fatalf("totals after concurrent initialization = %v, %v, want %v", got, err, want)
	}
	if _, err := initialRef.Update(ctx, []firestore.Update{{Path: "snapshotLinks", Value: "invalid"}}); err != nil {
		t.Fatal(err)
	}
	got, err = reader.GetSnapshotMatchTotals(ctx, characterID, "")
	if err != nil || !maps.Equal(got, want) {
		t.Fatalf("warm totals after concurrent initialization = %v, %v, want %v", got, err, want)
	}
}

func runSnapshotMetricsOperations(t *testing.T, operations ...func() error) {
	t.Helper()
	start := make(chan struct{})
	var group errgroup.Group
	for _, operation := range operations {
		group.Go(func() error {
			<-start
			return operation()
		})
	}
	close(start)
	if err := group.Wait(); err != nil {
		t.Fatal(err)
	}
}

func TestFirestoreEmulatorSnapshotMetricsRolloutGate(t *testing.T) {
	if os.Getenv("FIRESTORE_EMULATOR_HOST") == "" {
		t.Skip("FIRESTORE_EMULATOR_HOST is required")
	}
	ctx := t.Context()
	db, err := firestore.NewClient(ctx, "gruntt-destiny-test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	match := db.Collection(aggregatesCollection).NewDoc()
	characterID := "rollout-" + match.ID
	const epoch = "rollout-test"
	root := snapshotMetricsRefForEpoch(db, characterID, epoch)
	t.Cleanup(func() {
		cleanup := context.Background()
		_, _ = root.Delete(cleanup)
		_, _ = match.Delete(cleanup)
	})
	aggregate := domain.Aggregate{
		ID: match.ID, CharacterIDs: []string{characterID},
		SnapshotLinks: map[string]domain.SnapshotLink{characterID: {SnapshotID: "old"}},
		Performance:   map[string]domain.Performance{characterID: {}},
	}
	writer, gated := NewSnapshotMetricsStores(db, SnapshotMetricsConfig{Epoch: epoch, DisableReads: true})
	if _, err := writer.Create(ctx, aggregate); err != nil {
		t.Fatal(err)
	}
	if totals, err := gated.GetSnapshotMatchTotals(ctx, characterID, ""); err != nil || totals["old"].Games != 1 {
		t.Fatalf("gated read of original snapshot = %v, %v", totals, err)
	}
	// An old revision updates the aggregate without advancing the rollup version.
	aggregate.SnapshotLinks[characterID] = domain.SnapshotLink{SnapshotID: "new"}
	if _, err := match.Set(ctx, toAggregateDoc(aggregate)); err != nil {
		t.Fatal(err)
	}
	if doc, err := root.Get(ctx); err != nil {
		t.Fatal(err)
	} else if stored, err := readSnapshotMetricsDoc(doc); err != nil || stored.Generation != "" || len(stored.Totals) != 0 {
		t.Fatalf("gated read initialized the rollup, generation=%q, inline bytes=%d, error=%v", stored.Generation, len(stored.Totals), err)
	}
	_, enabled := NewSnapshotMetricsStores(db, SnapshotMetricsConfig{Epoch: epoch})
	want := map[string]stats.SnapshotMatchTotals{"new": {Games: 1}}
	if totals, err := enabled.GetSnapshotMatchTotals(ctx, characterID, ""); err != nil || !maps.Equal(totals, want) {
		t.Fatalf("enabled read = %v, %v, want %v", totals, err, want)
	}
}

func TestSnapshotMetricsWriteBudget(t *testing.T) {
	// A 12-player match may touch two full leaves per character. Allow room
	// for each of those leaves to split into two children in the same commit.
	full := snapshotMetricsWrite{
		ref:  &firestore.DocumentRef{Path: strings.Repeat("x", 400)},
		data: snapshotMetricsDoc{Totals: make([]byte, maxSnapshotMetricsBytes)},
	}
	matchWrites := make([]snapshotMetricsWrite, 12*2*3)
	for i := range matchWrites {
		matchWrites[i] = full
	}
	if !snapshotMetricsWritesFit(matchWrites, nil) {
		t.Fatal("a shared match with multiple splits exceeded the commit budget")
	}
	if snapshotMetricsWritesFit(append(matchWrites, matchWrites...), nil) {
		t.Fatal("an oversized request passed the commit budget")
	}
}

func TestFirestoreEmulatorSnapshotMetricsCache(t *testing.T) {
	if os.Getenv("FIRESTORE_EMULATOR_HOST") == "" {
		t.Skip("FIRESTORE_EMULATOR_HOST is required")
	}
	ctx := t.Context()
	db, err := firestore.NewClient(ctx, "gruntt-destiny-test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	ref := db.Collection(aggregatesCollection).NewDoc()
	unreadable := db.Collection(aggregatesCollection).NewDoc()
	additional := db.Collection(aggregatesCollection).NewDoc()
	first, second, cold := "first-"+ref.ID, "second-"+ref.ID, "cold-"+ref.ID
	t.Cleanup(func() {
		cleanupCtx := context.Background()
		_, _ = ref.Delete(cleanupCtx)
		_, _ = unreadable.Delete(cleanupCtx)
		_, _ = additional.Delete(cleanupCtx)
		_, _ = snapshotMetricsRef(db, first).Delete(cleanupCtx)
		_, _ = snapshotMetricsRef(db, second).Delete(cleanupCtx)
		_, _ = snapshotMetricsRef(db, cold).Delete(cleanupCtx)
	})

	// Seed through the original Firestore representation so the first read
	// exercises the same cold path as data written before this cache existed.
	perf := func(kills float64) domain.Performance {
		return domain.Performance{PlayerStats: domain.PlayerStats{
			Kills:    domain.StatValuePair{Value: kills, Present: true},
			Deaths:   domain.StatValuePair{Value: 3, Present: true},
			Assists:  domain.StatValuePair{Value: 2, Present: true},
			Standing: domain.StatValuePair{Present: true},
		}}
	}
	if _, err := ref.Set(ctx, toAggregateDoc(domain.Aggregate{
		ID:              ref.ID,
		CharacterIDs:    []string{first, second},
		SnapshotIDs:     []string{"first-snapshot", "second-snapshot"},
		ActivityDetails: domain.ActivityInfo{EstimatedGameMode: gamemode.Trials},
		SnapshotLinks: map[string]domain.SnapshotLink{
			first:  {SnapshotID: "first-snapshot"},
			second: {SnapshotID: "second-snapshot"},
		},
		Performance: map[string]domain.Performance{first: perf(7), second: perf(8)},
	})); err != nil {
		t.Fatal(err)
	}

	cache := NewStatsStore(db)
	if _, err := cache.GetSnapshotMatchTotals(ctx, first, ""); err != nil {
		t.Fatalf("cold cache read: %v", err)
	}
	reader := NewStatsStore(db)
	assertTotals := func(characterID, mode string, want map[string]stats.SnapshotMatchTotals) {
		t.Helper()
		got, err := reader.GetSnapshotMatchTotals(ctx, characterID, mode)
		if err != nil || !maps.Equal(got, want) {
			t.Fatalf("GetSnapshotMatchTotals(%q, %q) = %v, %v, want %v", characterID, mode, got, err, want)
		}
	}
	unknown := "unknown-" + ref.ID
	assertTotals(unknown, "", nil)
	if _, err := snapshotMetricsRef(db, unknown).Get(ctx); status.Code(err) != codes.NotFound {
		t.Fatalf("expected no cache document for unknown character, got %v", err)
	}
	firstTotals := map[string]stats.SnapshotMatchTotals{
		"first-snapshot": {Games: 1, Kills: 7, Deaths: 3, Assists: 2, Wins: 1},
	}
	secondTotals := map[string]stats.SnapshotMatchTotals{
		"second-snapshot": {Games: 1, Kills: 8, Deaths: 3, Assists: 2, Wins: 1},
	}
	assertTotals(second, gamemode.Trials, secondTotals)
	// An unrelated document makes any history scan fail after initialization.
	// The writer and reader must only need the changed match and its rollups.
	if _, err := unreadable.Set(ctx, map[string]any{
		"characterIds":  []string{first, second},
		"snapshotLinks": map[string]any{first: "invalid", second: "invalid"},
	}); err != nil {
		t.Fatal(err)
	}
	assertTotals(first, "", firstTotals)
	assertTotals(first, gamemode.Trials, firstTotals)
	assertTotals(second, gamemode.Trials, secondTotals)

	writer := NewAggregateStore(db)
	if _, _, err := writer.MergeSessionActivity(ctx, ref.ID, first, domain.SnapshotLink{SnapshotID: "first-snapshot"}, perf(9), nil, nil, nil, gamemode.Competitive); err != nil {
		t.Fatal(err)
	}
	assertTotals(first, gamemode.Trials, nil)
	assertTotals(second, gamemode.Trials, nil)
	assertTotals(second, gamemode.Competitive, secondTotals)
	assertTotals(first, gamemode.Competitive, map[string]stats.SnapshotMatchTotals{
		"first-snapshot": {Games: 1, Kills: 9, Deaths: 3, Assists: 2, Wins: 1},
	})

	newMatch := domain.Aggregate{
		ID:              additional.ID,
		CharacterIDs:    []string{first, cold},
		SnapshotIDs:     []string{"first-snapshot", "cold-snapshot"},
		ActivityDetails: domain.ActivityInfo{EstimatedGameMode: gamemode.Competitive},
		SnapshotLinks: map[string]domain.SnapshotLink{
			first: {SnapshotID: "first-snapshot"},
			cold:  {SnapshotID: "cold-snapshot"},
		},
		Performance: map[string]domain.Performance{first: perf(4), cold: perf(5)},
	}
	// Replaying the write should not count the match twice.
	for range 2 {
		if _, err := writer.Create(ctx, newMatch); err != nil {
			t.Fatal(err)
		}
	}
	assertTotals(cold, "", map[string]stats.SnapshotMatchTotals{
		"cold-snapshot": {Games: 1, Kills: 5, Deaths: 3, Assists: 2, Wins: 1},
	})
	assertTotals(first, gamemode.Competitive, map[string]stats.SnapshotMatchTotals{
		"first-snapshot": {Games: 2, Kills: 13, Deaths: 6, Assists: 4, Wins: 2},
	})
	if _, err := db.Collection(snapshotsCollection).Doc("first-snapshot").Set(ctx, toSnapshotDoc(domain.CharacterSnapshot{
		ID:           "first-snapshot",
		MergedIntoID: "merged-snapshot",
	})); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = db.Collection(snapshotsCollection).Doc("first-snapshot").Delete(context.Background())
	})
	if changed, err := writer.RebindSnapshotLink(ctx, ref.ID, first, "first-snapshot", "merged-snapshot"); err != nil || !changed {
		t.Fatalf("rebind = %t, %v", changed, err)
	}
	assertTotals(first, "", map[string]stats.SnapshotMatchTotals{
		"first-snapshot":  {Games: 1, Kills: 4, Deaths: 3, Assists: 2, Wins: 1},
		"merged-snapshot": {Games: 1, Kills: 9, Deaths: 3, Assists: 2, Wins: 1},
	})
	if err := writer.DetachSnapshot(ctx, additional.ID, "first-snapshot", []string{first}, nil); err != nil {
		t.Fatal(err)
	}
	if err := writer.Delete(ctx, ref.ID); err != nil {
		t.Fatal(err)
	}
	assertTotals(first, "", nil)
	assertTotals(second, "", nil)
}
