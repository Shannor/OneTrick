package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/joho/godotenv"
	"google.golang.org/api/iterator"
	"google.golang.org/api/option"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

const (
	protectedProdProjectID = "gruntt-destiny"
	maxLoggedWriteErrors   = 10
)

var defaultCollections = []string{
	"users",
	"snapshots",
	"aggregates",
	"sessions",
	"configurations",
	"fireteamSessions",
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
	concurrencyFlag := flag.Int("concurrency", 50, "Number of concurrent workers for high-speed batching")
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

	ctx := context.Background()
	workers := *concurrencyFlag
	if workers < 1 {
		workers = 1
	}

	// Ensure FIRESTORE_EMULATOR_HOST is unset while initializing Cloud Firestore clients
	// so ADC connects to GCP even if .env defines FIRESTORE_EMULATOR_HOST.
	origEmulatorHost := os.Getenv("FIRESTORE_EMULATOR_HOST")
	os.Unsetenv("FIRESTORE_EMULATOR_HOST")

	fmt.Printf("Connecting to source GCP Firestore (%s/%s)...\n", cfg.sourceProject, cfg.sourceDB)
	prodClient, err := firestore.NewClientWithDatabase(ctx, cfg.sourceProject, cfg.sourceDB)
	if err != nil {
		log.Fatalf("Failed to connect to source Firestore: %v", err)
	}
	defer prodClient.Close()

	var dstClient *firestore.Client
	if cfg.useCloudTarget {
		fmt.Printf("Connecting to target %s...\n", cfg.targetDescription())
		dstClient, err = firestore.NewClientWithDatabase(ctx, cfg.targetProject, cfg.targetDB)
		if err != nil {
			log.Fatalf("Failed to connect to target Cloud Firestore database %s/%s: %v", cfg.targetProject, cfg.targetDB, err)
		}
	}

	if origEmulatorHost != "" {
		os.Setenv("FIRESTORE_EMULATOR_HOST", origEmulatorHost)
	}

	if !cfg.useCloudTarget {
		fmt.Printf("Connecting to %s...\n", cfg.targetDescription())
		dstClient, err = firestore.NewClient(
			ctx,
			cfg.targetProject,
			option.WithEndpoint(cfg.emulatorHost),
			option.WithoutAuthentication(),
			option.WithGRPCDialOption(grpc.WithTransportCredentials(insecure.NewCredentials())),
		)
		if err != nil {
			log.Fatalf("Failed to connect to Firestore emulator: %v", err)
		}
	}
	defer dstClient.Close()

	var targetCollections []string
	if *collectionsFlag != "" {
		targetCollections = strings.Split(*collectionsFlag, ",")
		for i, c := range targetCollections {
			targetCollections[i] = strings.TrimSpace(c)
		}
	} else {
		fmt.Println("Discovering root collections from source Firestore...")
		colIter := prodClient.Collections(ctx)
		for {
			colRef, err := colIter.Next()
			if err == iterator.Done {
				break
			}
			if err != nil {
				fmt.Printf("Warning: failed discovering root collections: %v. Falling back to defaults.\n", err)
				targetCollections = defaultCollections
				break
			}
			targetCollections = append(targetCollections, colRef.ID)
		}
		if len(targetCollections) == 0 {
			targetCollections = defaultCollections
		}
	}

	if *skipManifestFlag {
		fmt.Println("Skipping d2* manifest collections (-skip-manifest enabled)...")
		filtered := make([]string, 0, len(targetCollections))
		for _, c := range targetCollections {
			if !strings.HasPrefix(c, "d2") {
				filtered = append(filtered, c)
			}
		}
		targetCollections = filtered
	}

	start := time.Now()
	fmt.Printf("Starting parallel data sync to %s (concurrency: %d, limit: %d per collection)...\n\n", cfg.targetDescription(), workers, *limitFlag)

	bw := dstClient.BulkWriter(ctx)

	var succeededDocs int64
	var failedDocs int64
	taskChan := make(chan docTask, workers*10)
	jobBufSize := workers * 10
	if jobBufSize < 4096 {
		jobBufSize = 4096
	}
	jobChan := make(chan writeJob, jobBufSize)

	var resultWg sync.WaitGroup
	resultWg.Add(1)
	go func() {
		defer resultWg.Done()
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
	}()

	// Single writer goroutine submitting jobs to BulkWriter (BulkWriter buffers & streams in parallel internally)
	var writerWg sync.WaitGroup
	writerWg.Add(1)
	go func() {
		defer writerWg.Done()
		for task := range taskChan {
			job, err := bw.Set(task.dstRef, task.data)
			if err != nil {
				atomic.AddInt64(&failedDocs, 1)
				log.Printf("Error queuing doc %s: %v", task.dstRef.Path, err)
				continue
			}
			jobChan <- writeJob{path: task.dstRef.Path, job: job}
		}
	}()

	var colWg sync.WaitGroup
	for _, colName := range targetCollections {
		colWg.Add(1)
		c := colName
		go func(collectionName string) {
			defer colWg.Done()
			colStart := time.Now()
			count := copyCollection(ctx, prodClient.Collection(collectionName), dstClient.Collection(collectionName), *limitFlag, taskChan)
			fmt.Printf("  - Synced '%s': %d document(s) [%s]\n", collectionName, count, time.Since(colStart).Round(time.Millisecond))
		}(c)
	}

	colWg.Wait()
	close(taskChan)
	writerWg.Wait()

	fmt.Printf("Flushing final writes to %s...\n", cfg.targetDescription())
	bw.End()
	close(jobChan)
	resultWg.Wait()

	failed := atomic.LoadInt64(&failedDocs)
	succeeded := atomic.LoadInt64(&succeededDocs)
	if failed > 0 {
		log.Fatalf("\nSync failed: %d document write(s) failed (%d succeeded) in %s.", failed, succeeded, time.Since(start).Round(time.Millisecond))
	}

	fmt.Printf("\nDone! Copied %d total document(s) to %s in %s.\n", succeeded, cfg.targetDescription(), time.Since(start).Round(time.Millisecond))
}

func copyCollection(ctx context.Context, srcCol *firestore.CollectionRef, dstCol *firestore.CollectionRef, limit int, taskChan chan<- docTask) int {
	var query firestore.Query = srcCol.Query
	if limit > 0 {
		query = query.Limit(limit)
	}

	iter := query.Documents(ctx)
	defer iter.Stop()

	count := 0
	for {
		docSnap, err := iter.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			log.Printf("Error fetching doc from %s: %v", srcCol.ID, err)
			break
		}

		data := docSnap.Data()
		dstRef := dstCol.Doc(docSnap.Ref.ID)

		taskChan <- docTask{
			dstRef: dstRef,
			data:   data,
		}
		count++

		// Directly sync known subcollections (e.g. "histories" under "snapshots")
		// instead of calling docSnap.Ref.Collections(ctx).GetAll() which makes thousands of network RPC calls to GCP
		if srcCol.ID == "snapshots" {
			histCol := srcCol.Doc(docSnap.Ref.ID).Collection("histories")
			subCount := copyCollection(ctx, histCol, dstRef.Collection("histories"), limit, taskChan)
			count += subCount
		}
	}

	return count
}
