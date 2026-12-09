package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"oneTrick/adapters/driven/firestore/snapshotmetrics"
	"oneTrick/utils"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/joho/godotenv"
	"golang.org/x/sync/errgroup"
	"google.golang.org/api/iterator"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	protectedProdProjectID  = "gruntt-destiny"
	maxLoggedWriteErrors    = 10
	defaultConcurrency      = 50
	channelBufferMultiplier = 10
	minJobChannelBuffer     = 4096
)

var defaultCollections = []string{
	"users",
	"snapshots",
	"aggregates",
	"sessions",
	"configurations",
	"crucibleMaps",
	"d2Places",
	"d2Activities",
	"d2Classes",
	"d2InventoryBuckets",
	"d2Races",
	"d2ItemCategories",
	"d2DamageTypes",
	"d2ActivityModes",
	"d2StatDefinitions",
	"d2ItemDefinitions",
	"d2SandboxPerks",
	"d2RecordDefinitions",
	"d2ProgressionDefinitions",
	"d2EquipableItemSets",
}

type syncOptions struct {
	sourceProject    string
	sourceDB         string
	targetProject    string
	targetDB         string
	targetDBExplicit bool
	emulatorHost     string
	emulatorExplicit bool
}

type syncConfig struct {
	sourceProject  string
	sourceDB       string
	targetProject  string
	targetDB       string
	emulatorHost   string
	useCloudTarget bool
}

type seedMarker struct {
	ref           *firestore.DocumentRef
	sourceProject string
	sourceDB      string
	version       string
}

func resolveSyncConfig(opts syncOptions) (syncConfig, error) {
	sourceProject := strings.TrimSpace(opts.sourceProject)
	if sourceProject == "" {
		sourceProject = protectedProdProjectID
	}

	sourceDB := strings.TrimSpace(opts.sourceDB)
	if sourceDB == "" {
		sourceDB = firestore.DefaultDatabaseID
	}

	targetProject := strings.TrimSpace(opts.targetProject)
	if targetProject == "" {
		targetProject = sourceProject
	}

	targetDB := strings.TrimSpace(opts.targetDB)
	emulatorHost := strings.TrimSpace(opts.emulatorHost)

	if opts.targetDBExplicit || targetDB != "" {
		if opts.emulatorExplicit && emulatorHost != "" {
			return syncConfig{}, fmt.Errorf("-target-db and -emulator are mutually exclusive (omit -emulator or pass -emulator=\"\" when targeting a Cloud Firestore database)")
		}
		if targetDB == "" {
			return syncConfig{}, fmt.Errorf("-target-db cannot be empty")
		}
		if targetProject == protectedProdProjectID && strings.EqualFold(targetDB, firestore.DefaultDatabaseID) {
			return syncConfig{}, fmt.Errorf("refusing to overwrite protected database %q in project %q", firestore.DefaultDatabaseID, protectedProdProjectID)
		}
		if targetProject == sourceProject && strings.EqualFold(targetDB, sourceDB) {
			return syncConfig{}, fmt.Errorf("refusing to sync database %s/%s onto itself", targetProject, targetDB)
		}

		return syncConfig{
			sourceProject:  sourceProject,
			sourceDB:       sourceDB,
			targetProject:  targetProject,
			targetDB:       targetDB,
			useCloudTarget: true,
		}, nil
	}

	if emulatorHost == "" {
		return syncConfig{}, fmt.Errorf("either -emulator or -target-db must be provided")
	}

	return syncConfig{
		sourceProject:  sourceProject,
		sourceDB:       sourceDB,
		targetProject:  targetProject,
		emulatorHost:   emulatorHost,
		useCloudTarget: false,
	}, nil
}

func (c syncConfig) targetDescription() string {
	if c.useCloudTarget {
		return fmt.Sprintf("Cloud Firestore database %s/%s", c.targetProject, c.targetDB)
	}
	return fmt.Sprintf("local Firestore emulator (%s)", c.emulatorHost)
}

type docTask struct {
	dstRef *firestore.DocumentRef
	data   map[string]interface{}
}

type writeJob struct {
	path string
	job  *firestore.BulkWriterJob
}

func main() {
	_ = godotenv.Load()

	projectIDFlag := flag.String("project", protectedProdProjectID, "GCP Project ID for source Firestore")
	sourceDBFlag := flag.String("source-db", firestore.DefaultDatabaseID, "Source Cloud Firestore database ID")
	targetProjectFlag := flag.String("target-project", "", "GCP Project ID for target Cloud Firestore database (defaults to -project)")
	targetDBFlag := flag.String("target-db", "", "Target Cloud Firestore named database ID using ADC credentials (e.g. sandbox, sbx-ot-75)")
	emulatorHostFlag := flag.String("emulator", "localhost:8081", "Host:port of the local Firestore emulator")
	limitFlag := flag.Int("limit", 0, "Max documents to copy per collection (0 for unlimited)")
	collectionsFlag := flag.String("collections", "", "Comma-separated list of collections to copy (leave empty for all defaults)")
	skipManifestFlag := flag.Bool("skip-manifest", false, "Skip d2* manifest collections for super-fast sync of app data only")
	seedMarkerPathFlag := flag.String("seed-marker", "", "Write a completion marker after a successful Cloud Firestore seed (collection/document)")
	seedVersionFlag := flag.String("seed-version", "", "Immutable identifier for the curated seed data; required with -seed-marker")
	keepCompletedSeed := flag.Bool("keep-completed-seed", false, "Keep the target's completed seed even if the default source or version has changed")
	concurrencyFlag := flag.Int("concurrency", defaultConcurrency, "Number of concurrent workers for high-speed batching")
	flag.Parse()

	var emulatorExplicit, targetDBExplicit bool
	flag.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "emulator":
			emulatorExplicit = true
		case "target-db":
			targetDBExplicit = true
		}
	})

	cfg, err := resolveSyncConfig(syncOptions{
		sourceProject:    *projectIDFlag,
		sourceDB:         *sourceDBFlag,
		targetProject:    *targetProjectFlag,
		targetDB:         *targetDBFlag,
		targetDBExplicit: targetDBExplicit,
		emulatorHost:     *emulatorHostFlag,
		emulatorExplicit: emulatorExplicit,
	})
	if err != nil {
		log.Fatalf("Invalid sync configuration: %v", err)
	}
	if (*seedMarkerPathFlag == "") != (*seedVersionFlag == "") {
		log.Fatal("-seed-marker and -seed-version must be provided together")
	}
	if *keepCompletedSeed && *seedMarkerPathFlag == "" {
		log.Fatal("-keep-completed-seed requires -seed-marker")
	}
	if *seedMarkerPathFlag != "" && !cfg.useCloudTarget {
		log.Fatal("-seed-marker requires a Cloud Firestore target database")
	}

	ctx := context.Background()
	workers := *concurrencyFlag
	if workers < 1 {
		workers = 1
	}

	var dstClient *firestore.Client

	if cfg.useCloudTarget {
		if err := withEmulatorHost("", func() error {
			fmt.Printf("Connecting to target %s...\n", cfg.targetDescription())
			var dialErr error
			dstClient, dialErr = firestore.NewClientWithDatabase(ctx, cfg.targetProject, cfg.targetDB)
			return dialErr
		}); err != nil {
			log.Fatalf("Failed to connect to target Cloud Firestore database %s/%s: %v", cfg.targetProject, cfg.targetDB, err)
		}
	} else {
		if err := withEmulatorHost(cfg.emulatorHost, func() error {
			fmt.Printf("Connecting to %s...\n", cfg.targetDescription())
			var dialErr error
			dstClient, dialErr = firestore.NewClient(ctx, cfg.targetProject)
			if dialErr != nil {
				return fmt.Errorf("connect to Firestore emulator (%s): %w", cfg.emulatorHost, dialErr)
			}
			return nil
		}); err != nil {
			log.Fatalf("Failed to initialize emulator client: %v", err)
		}
	}
	defer dstClient.Close()

	var marker *seedMarker
	var claimSeed bool
	if *seedMarkerPathFlag != "" {
		marker, err = newSeedMarker(dstClient, *seedMarkerPathFlag, cfg.sourceProject, cfg.sourceDB, *seedVersionFlag)
		if err != nil {
			log.Fatalf("Invalid seed marker configuration: %v", err)
		}
		markerSnapshot, markerErr := marker.ref.Get(ctx)
		if markerErr == nil && markerSnapshot.Exists() {
			data := markerSnapshot.Data()
			state, err := marker.validate(data, *keepCompletedSeed)
			if err != nil {
				log.Fatalf("Existing seed marker does not match this seed: %v", err)
			}
			if state == "complete" {
				fmt.Printf("Seed %q from %s/%s is already complete. Reusing the sandbox.\n", data["version"], data["sourceProject"], data["sourceDatabase"])
				return
			}
		}
		if markerErr == nil && !markerSnapshot.Exists() {
			markerErr = status.Error(codes.NotFound, "seed marker does not exist")
		}
		if markerErr != nil && status.Code(markerErr) != codes.NotFound {
			log.Fatalf("Failed to check seed completion marker: %v", markerErr)
		}
		claimSeed = status.Code(markerErr) == codes.NotFound
	}

	// Use Cloud Firestore for the source even if .env configures an emulator.
	var prodClient *firestore.Client
	if err := withEmulatorHost("", func() error {
		fmt.Printf("Connecting to source GCP Firestore (%s/%s)...\n", cfg.sourceProject, cfg.sourceDB)
		var dialErr error
		prodClient, dialErr = firestore.NewClientWithDatabase(ctx, cfg.sourceProject, cfg.sourceDB)
		return dialErr
	}); err != nil {
		log.Fatalf("Failed to connect to source Firestore: %v", err)
	}
	defer prodClient.Close()

	if claimSeed {
		if err := ensureTargetCollectionsEmpty(ctx, dstClient); err != nil {
			log.Fatalf("Refusing to seed a non-empty target without a matching in-progress marker: %v", err)
		}
		if _, err := marker.ref.Create(ctx, marker.data("running")); err != nil {
			log.Fatalf("Failed to claim seed target: %v", err)
		}
	}

	var targetCollections []string
	if *collectionsFlag != "" {
		targetCollections = utils.UniqueTrimmedStrings(strings.Split(*collectionsFlag, ","))
	} else {
		fmt.Println("Discovering root collections from source Firestore...")
		colIter := prodClient.Collections(ctx)
		for {
			colRef, err := colIter.Next()
			if err == iterator.Done {
				break
			}
			if err != nil {
				log.Fatalf("Failed discovering root collections from %s/%s: %v", cfg.sourceProject, cfg.sourceDB, err)
			}
			targetCollections = append(targetCollections, colRef.ID)
		}
		if len(targetCollections) == 0 {
			targetCollections = defaultCollections
		}
	}

	if *skipManifestFlag {
		fmt.Println("Skipping d2* manifest collections (-skip-manifest enabled)...")
	}
	targetCollections = selectSyncCollections(targetCollections, *skipManifestFlag)
	syncsAggregates := slices.Contains(targetCollections, "aggregates")
	if syncsAggregates {
		if err := snapshotmetrics.SetSyncing(ctx, dstClient, true); err != nil {
			log.Fatalf("Failed to suspend destination snapshot rollups: %v", err)
		}
	}

	start := time.Now()
	fmt.Printf("Starting parallel data sync to %s (concurrency: %d, limit: %d per collection)...\n\n", cfg.targetDescription(), workers, *limitFlag)

	bw := dstClient.BulkWriter(ctx)

	var succeededDocs int64
	var failedDocs int64
	var readErrors int64
	taskBufSize := workers * channelBufferMultiplier
	taskChan := make(chan docTask, taskBufSize)
	jobBufSize := max(taskBufSize, minJobChannelBuffer)
	jobChan := make(chan writeJob, jobBufSize)

	var resultWg sync.WaitGroup
	resultWg.Go(func() {
		var loggedErrors int
		for item := range jobChan {
			if _, err := item.job.Results(); err != nil {
				atomic.AddInt64(&failedDocs, 1)
				if loggedErrors < maxLoggedWriteErrors {
					log.Printf("Error writing doc %s: %v", item.path, err)
					loggedErrors++
				}
			} else {
				atomic.AddInt64(&succeededDocs, 1)
			}
		}
	})

	// Single writer goroutine submitting jobs to BulkWriter (BulkWriter buffers & streams in parallel internally)
	var writerWg sync.WaitGroup
	writerWg.Go(func() {
		for task := range taskChan {
			job, err := bw.Set(task.dstRef, task.data)
			if err != nil {
				atomic.AddInt64(&failedDocs, 1)
				log.Printf("Error queuing doc %s: %v", task.dstRef.Path, err)
				continue
			}
			jobChan <- writeJob{path: task.dstRef.Path, job: job}
		}
	})

	var colWg sync.WaitGroup
	for _, colName := range targetCollections {
		collectionName := colName
		colWg.Go(func() {
			colStart := time.Now()
			count, err := copyCollection(ctx, prodClient.Collection(collectionName), dstClient.Collection(collectionName), *limitFlag, workers, taskChan)
			if err != nil {
				atomic.AddInt64(&readErrors, 1)
				log.Printf("Error syncing '%s' after %d document(s): %v", collectionName, count, err)
				return
			}
			fmt.Printf("  - Synced '%s': %d document(s) [%s]\n", collectionName, count, time.Since(colStart).Round(time.Millisecond))
		})
	}

	colWg.Wait()
	close(taskChan)
	writerWg.Wait()

	fmt.Printf("Flushing final writes to %s...\n", cfg.targetDescription())
	bw.End()
	close(jobChan)
	resultWg.Wait()

	// Even a partial sync can change aggregates, so rotate the destination
	// epoch after all writes finish and before reporting copy failures.
	if syncsAggregates {
		if err := snapshotmetrics.SetSyncing(ctx, dstClient, false); err != nil {
			log.Fatalf("Failed to invalidate destination snapshot rollups: %v", err)
		}
	}

	readsFailed := atomic.LoadInt64(&readErrors)
	writesFailed := atomic.LoadInt64(&failedDocs)
	succeeded := atomic.LoadInt64(&succeededDocs)
	if readsFailed > 0 || writesFailed > 0 {
		log.Fatalf("\nSync failed: %d source read error(s), %d document write failure(s) (%d succeeded) in %s.", readsFailed, writesFailed, succeeded, time.Since(start).Round(time.Millisecond))
	}
	if marker != nil {
		if _, err := marker.ref.Update(ctx, []firestore.Update{{Path: "state", Value: "complete"}, {Path: "completedAt", Value: firestore.ServerTimestamp}}); err != nil {
			log.Fatalf("Sync succeeded, but failed to write seed completion marker: %v", err)
		}
	}

	fmt.Printf("\nDone! Copied %d total document(s) to %s in %s.\n", succeeded, cfg.targetDescription(), time.Since(start).Round(time.Millisecond))
}

func selectSyncCollections(candidates []string, skipManifest bool) []string {
	collections := make([]string, 0, len(candidates))
	for _, name := range candidates {
		if name == snapshotmetrics.Collection || (skipManifest && strings.HasPrefix(name, "d2")) {
			continue
		}
		collections = append(collections, name)
	}
	return collections
}

func newSeedMarker(client *firestore.Client, path, sourceProject, sourceDB, version string) (*seedMarker, error) {
	parts := strings.Split(path, "/")
	if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
		return nil, fmt.Errorf("seed marker path must be collection/document")
	}
	if strings.TrimSpace(version) == "" {
		return nil, fmt.Errorf("seed version cannot be empty")
	}
	return &seedMarker{
		ref:           client.Collection(parts[0]).Doc(parts[1]),
		sourceProject: sourceProject,
		sourceDB:      sourceDB,
		version:       version,
	}, nil
}

func (m *seedMarker) data(state string) map[string]interface{} {
	return map[string]interface{}{
		"sourceProject":  m.sourceProject,
		"sourceDatabase": m.sourceDB,
		"version":        m.version,
		"state":          state,
	}
}

func (m *seedMarker) validate(data map[string]any, keepCompletedSeed bool) (string, error) {
	state, ok := data["state"].(string)
	if !ok || state != "running" && state != "complete" {
		return "", fmt.Errorf("marker state is %q, want running or complete", state)
	}
	for key, expected := range map[string]string{
		"sourceProject":  m.sourceProject,
		"sourceDatabase": m.sourceDB,
		"version":        m.version,
	} {
		actual, ok := data[key].(string)
		if !ok || strings.TrimSpace(actual) == "" {
			return "", fmt.Errorf("marker field %q must be a nonempty string", key)
		}
		if actual != expected && !(keepCompletedSeed && state == "complete") {
			return "", fmt.Errorf("marker field %q is %q, want %q", key, actual, expected)
		}
	}
	return state, nil
}

func ensureTargetCollectionsEmpty(ctx context.Context, client *firestore.Client) error {
	iter := client.Collections(ctx)
	collection, err := iter.Next()
	if err == iterator.Done {
		return nil
	}
	if err != nil {
		return fmt.Errorf("list target collections: %w", err)
	}
	return fmt.Errorf("collection %q already exists", collection.ID)
}

func withEmulatorHost(host string, fn func() error) error {
	orig, hadOrig := os.LookupEnv("FIRESTORE_EMULATOR_HOST")
	defer func() {
		if hadOrig {
			_ = os.Setenv("FIRESTORE_EMULATOR_HOST", orig)
		} else {
			_ = os.Unsetenv("FIRESTORE_EMULATOR_HOST")
		}
	}()

	if host == "" {
		if err := os.Unsetenv("FIRESTORE_EMULATOR_HOST"); err != nil {
			return err
		}
	} else {
		if err := os.Setenv("FIRESTORE_EMULATOR_HOST", host); err != nil {
			return err
		}
	}
	return fn()
}

func copyCollection(ctx context.Context, srcCol, dstCol *firestore.CollectionRef, limit, workers int, taskChan chan<- docTask) (int, error) {
	var query firestore.Query = srcCol.Query
	if limit > 0 {
		query = query.Limit(limit)
	}

	readCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var subGroup *errgroup.Group
	var subCount atomic.Int64
	if srcCol.ID == "snapshots" {
		subGroup, readCtx = errgroup.WithContext(readCtx)
		subGroup.SetLimit(max(workers, 1))
	}

	iter := query.Documents(readCtx)
	defer iter.Stop()

	count := 0
	var readErr error
	for {
		docSnap, err := iter.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			readErr = fmt.Errorf("fetch doc from %s: %w", srcCol.Path, err)
			cancel()
			break
		}

		data := docSnap.Data()
		dstRef := dstCol.Doc(docSnap.Ref.ID)

		select {
		case taskChan <- docTask{dstRef: dstRef, data: data}:
			count++
		case <-readCtx.Done():
			readErr = fmt.Errorf("queue doc from %s: %w", srcCol.Path, readCtx.Err())
		}
		if readErr != nil {
			break
		}

		// Directly sync known subcollections (e.g. "histories" under "snapshots")
		// instead of calling docSnap.Ref.Collections(ctx).GetAll() which makes thousands of network RPC calls to GCP
		if subGroup != nil {
			histSrc := srcCol.Doc(docSnap.Ref.ID).Collection("histories")
			histDst := dstRef.Collection("histories")
			subGroup.Go(func() error {
				n, subErr := copyCollection(readCtx, histSrc, histDst, limit, 1, taskChan)
				subCount.Add(int64(n))
				return subErr
			})
		}
	}

	if subGroup != nil {
		subErr := subGroup.Wait()
		count += int(subCount.Load())
		if subErr != nil && (readErr == nil || errors.Is(readErr, context.Canceled)) {
			return count, subErr
		}
	}
	if readErr != nil {
		return count, readErr
	}

	return count, nil
}
