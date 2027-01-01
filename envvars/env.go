package envvars

import (
	"cmp"
	"log"
	"log/slog"
	"os"
	"strings"
	"time"
)

const (
	D2ApiKey             = "D2_API_KEY"
	D2ClientID           = "D2_CLIENT_ID"
	D2ClientSecret       = "D2_CLIENT_SECRET"
	D2RedirectURI        = "D2_REDIRECT_URI"
	Environment          = "ENVIRONMENT"
	InternalAPIKey       = "INTERNAL_API_KEY"
	GCPProjectID         = "GCP_PROJECT_ID"
	FirestoreDatabaseID  = "FIRESTORE_DATABASE_ID"
	ManifestDatabaseID   = "MANIFEST_DATABASE_ID"
	SnapshotMetricsReads = "SNAPSHOT_METRICS_READS"
	SnapshotMetricsEpoch = "SNAPSHOT_METRICS_EPOCH"
	TelemetryCacheTTL    = "TELEMETRY_CACHE_TTL"
	EnableSimilarityV2   = "ENABLE_SIMILARITY_V2"

	DefaultGCPProjectID        = "gruntt-destiny"
	DefaultFirestoreDatabaseID = "(default)"
	DefaultTelemetryCacheTTL   = 60 * time.Second
)

type Env struct {
	ApiKey              string
	Environment         EnvironmentKey
	D2ClientID          string
	D2ClientSecret      string
	RedirectURI         string
	InternalAPIKey      string
	GCPProjectID        string
	FirestoreDatabaseID string
	ManifestDatabaseID  string
	PreviewFixtures     bool
	SnapshotMetrics     SnapshotMetrics
	TelemetryCacheTTL   time.Duration
	EnableSimilarityV2  bool
}

type SnapshotMetrics struct {
	Epoch        string
	DisableReads bool
}

type EnvironmentKey string

const (
	ProductionEnv EnvironmentKey = "production"
	DevEnv        EnvironmentKey = "dev"
)

func GetEvn() Env {
	apiKey, ok := os.LookupEnv(D2ApiKey)
	if !ok {
		log.Fatalf("%s required", D2ApiKey)
	}
	clientID, ok := os.LookupEnv(D2ClientID)
	if !ok {
		log.Fatalf("%s required", D2ClientID)
	}
	clientSecret, ok := os.LookupEnv(D2ClientSecret)
	if !ok {
		log.Fatalf("%s required", D2ClientSecret)
	}
	environment, ok := os.LookupEnv(Environment)
	if !ok {
		slog.Debug("Environment not set, defaulting to dev")
		environment = "dev"
	}

	internalAPIKey, ok := os.LookupEnv(InternalAPIKey)
	if !ok {
		slog.Debug("Missing Internal API key, internal endpoints disabled")
	}

	projectID := strings.TrimSpace(os.Getenv(GCPProjectID))
	if projectID == "" {
		projectID = DefaultGCPProjectID
	}

	firestoreDatabaseID := strings.TrimSpace(os.Getenv(FirestoreDatabaseID))
	if firestoreDatabaseID == "" {
		firestoreDatabaseID = DefaultFirestoreDatabaseID
	}

	manifestDatabaseID := strings.TrimSpace(os.Getenv(ManifestDatabaseID))
	if manifestDatabaseID == "" {
		manifestDatabaseID = DefaultFirestoreDatabaseID
	}

	// Cloud Run can serve old and new revisions concurrently. Rollup reads
	// require an explicit opt-in after the older writers have drained.
	hosted := EnvironmentKey(environment) == ProductionEnv || os.Getenv("K_SERVICE") != ""
	reads := os.Getenv(SnapshotMetricsReads)
	return Env{
		ApiKey:              apiKey,
		Environment:         EnvironmentKey(environment),
		D2ClientID:          clientID,
		D2ClientSecret:      clientSecret,
		InternalAPIKey:      internalAPIKey,
		GCPProjectID:        projectID,
		FirestoreDatabaseID: firestoreDatabaseID,
		ManifestDatabaseID:  manifestDatabaseID,
		PreviewFixtures:     EnvironmentKey(environment) == DevEnv && (firestoreDatabaseID == "sandbox" || strings.HasPrefix(firestoreDatabaseID, "sbx-")),
		SnapshotMetrics: SnapshotMetrics{
			Epoch:        strings.TrimSpace(os.Getenv(SnapshotMetricsEpoch)),
			DisableReads: reads != "true" && (hosted || reads != ""),
		},
		TelemetryCacheTTL:  parseTelemetryCacheTTL(os.Getenv(TelemetryCacheTTL)),
		EnableSimilarityV2: cmp.Or(strings.TrimSpace(os.Getenv(EnableSimilarityV2)), "true") == "true",
	}
}

func parseTelemetryCacheTTL(raw string) time.Duration {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return DefaultTelemetryCacheTTL
	}
	if trimmed == "0" {
		return 0
	}
	d, err := time.ParseDuration(trimmed)
	if err != nil || d < 0 {
		slog.Warn("Invalid TELEMETRY_CACHE_TTL, using default", "value", trimmed, "default", DefaultTelemetryCacheTTL.String())
		return DefaultTelemetryCacheTTL
	}
	return d
}

func IsProd(env Env) bool {
	return env.Environment == ProductionEnv
}

func IsDev(env Env) bool {
	return env.Environment == DevEnv
}
