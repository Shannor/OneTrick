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
	TelemetryCacheTTL            = "TELEMETRY_CACHE_TTL"
	EnableSimilarityV2           = "ENABLE_SIMILARITY_V2"
	FireteamReadTimeout          = "FIRETEAM_READ_TIMEOUT"
	FireteamPartyTimeout         = "FIRETEAM_PARTY_TIMEOUT"
	FireteamStartResolveTimeout  = "FIRETEAM_START_RESOLVE_TIMEOUT"
	UserSearchTimeout            = "USER_SEARCH_TIMEOUT"
	UserBackgroundRefreshTimeout = "USER_BACKGROUND_REFRESH_TIMEOUT"
	AuthSearchBackfillTimeout    = "AUTH_SEARCH_BACKFILL_TIMEOUT"
	BaselineLoadTimeout          = "BASELINE_LOAD_TIMEOUT"
	SnapshotEquippedMatchTimeout = "SNAPSHOT_EQUIPPED_MATCH_TIMEOUT"
	SessionStartLoadoutTimeout   = "SESSION_START_LOADOUT_TIMEOUT"
	TickerAutoCompRankTimeout    = "TICKER_AUTO_COMP_RANK_TIMEOUT"

	DefaultGCPProjectID                 = "gruntt-destiny"
	DefaultFirestoreDatabaseID          = "(default)"
	DefaultTelemetryCacheTTL            = 60 * time.Second
	DefaultFireteamReadTimeout          = 6 * time.Second
	DefaultFireteamPartyTimeout         = 4 * time.Second
	DefaultFireteamStartResolveTimeout  = 8 * time.Second
	DefaultUserSearchTimeout            = 4 * time.Second
	DefaultUserBackgroundRefreshTimeout = 15 * time.Second
	DefaultAuthSearchBackfillTimeout    = 15 * time.Second
	DefaultBaselineLoadTimeout          = 15 * time.Second
	DefaultSnapshotEquippedMatchTimeout = 750 * time.Millisecond
	DefaultSessionStartLoadoutTimeout   = 5 * time.Second
	DefaultTickerAutoCompRankTimeout    = 4 * time.Second
)

type ServiceTimeouts struct {
	FireteamRead          time.Duration
	FireteamParty         time.Duration
	FireteamStartResolve  time.Duration
	UserSearch            time.Duration
	UserBackgroundRefresh time.Duration
	AuthSearchBackfill    time.Duration
	BaselineLoad          time.Duration
	SnapshotEquippedMatch time.Duration
	SessionStartLoadout   time.Duration
	TickerAutoCompRank    time.Duration
}

func DefaultServiceTimeouts() ServiceTimeouts {
	return ServiceTimeouts{
		FireteamRead:          DefaultFireteamReadTimeout,
		FireteamParty:         DefaultFireteamPartyTimeout,
		FireteamStartResolve:  DefaultFireteamStartResolveTimeout,
		UserSearch:            DefaultUserSearchTimeout,
		UserBackgroundRefresh: DefaultUserBackgroundRefreshTimeout,
		AuthSearchBackfill:    DefaultAuthSearchBackfillTimeout,
		BaselineLoad:          DefaultBaselineLoadTimeout,
		SnapshotEquippedMatch: DefaultSnapshotEquippedMatchTimeout,
		SessionStartLoadout:   DefaultSessionStartLoadoutTimeout,
		TickerAutoCompRank:    DefaultTickerAutoCompRankTimeout,
	}
}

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
	Timeouts            ServiceTimeouts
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
		Timeouts: ServiceTimeouts{
			FireteamRead:          parsePositiveDuration(FireteamReadTimeout, os.Getenv(FireteamReadTimeout), DefaultFireteamReadTimeout),
			FireteamParty:         parsePositiveDuration(FireteamPartyTimeout, os.Getenv(FireteamPartyTimeout), DefaultFireteamPartyTimeout),
			FireteamStartResolve:  parsePositiveDuration(FireteamStartResolveTimeout, os.Getenv(FireteamStartResolveTimeout), DefaultFireteamStartResolveTimeout),
			UserSearch:            parsePositiveDuration(UserSearchTimeout, os.Getenv(UserSearchTimeout), DefaultUserSearchTimeout),
			UserBackgroundRefresh: parsePositiveDuration(UserBackgroundRefreshTimeout, os.Getenv(UserBackgroundRefreshTimeout), DefaultUserBackgroundRefreshTimeout),
			AuthSearchBackfill:    parsePositiveDuration(AuthSearchBackfillTimeout, os.Getenv(AuthSearchBackfillTimeout), DefaultAuthSearchBackfillTimeout),
			BaselineLoad:          parsePositiveDuration(BaselineLoadTimeout, os.Getenv(BaselineLoadTimeout), DefaultBaselineLoadTimeout),
			SnapshotEquippedMatch: parsePositiveDuration(SnapshotEquippedMatchTimeout, os.Getenv(SnapshotEquippedMatchTimeout), DefaultSnapshotEquippedMatchTimeout),
			SessionStartLoadout:   parsePositiveDuration(SessionStartLoadoutTimeout, os.Getenv(SessionStartLoadoutTimeout), DefaultSessionStartLoadoutTimeout),
			TickerAutoCompRank:    parsePositiveDuration(TickerAutoCompRankTimeout, os.Getenv(TickerAutoCompRankTimeout), DefaultTickerAutoCompRankTimeout),
		},
	}
}

func parseTelemetryCacheTTL(raw string) time.Duration {
	return parseDuration(TelemetryCacheTTL, raw, DefaultTelemetryCacheTTL, true)
}

func parsePositiveDuration(envKey, raw string, defaultValue time.Duration) time.Duration {
	return parseDuration(envKey, raw, defaultValue, false)
}

func parseDuration(envKey, raw string, defaultValue time.Duration, allowZero bool) time.Duration {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return defaultValue
	}
	if trimmed == "0" {
		if allowZero {
			return 0
		}
		slog.Warn("Invalid "+envKey+", using default", "value", trimmed, "default", defaultValue.String())
		return defaultValue
	}
	d, err := time.ParseDuration(trimmed)
	if err != nil || d < 0 || (!allowZero && d == 0) {
		slog.Warn("Invalid "+envKey+", using default", "value", trimmed, "default", defaultValue.String())
		return defaultValue
	}
	return d
}

func IsProd(env Env) bool {
	return env.Environment == ProductionEnv
}

func IsDev(env Env) bool {
	return env.Environment == DevEnv
}
