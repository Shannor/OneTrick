package main

import (
	"context"
	"log/slog"
	"net/http"
	bungiedriven "oneTrick/adapters/driven/bungie"
	cachedriven "oneTrick/adapters/driven/cache"
	firestoredriven "oneTrick/adapters/driven/firestore"
	httpadapter "oneTrick/adapters/driving/http"
	"oneTrick/api"
	"oneTrick/clients/gcp"
	"oneTrick/core/activity"
	"oneTrick/core/aggregate"
	"oneTrick/core/auth"
	"oneTrick/core/baseline"
	"oneTrick/core/fireteam"
	"oneTrick/core/goal"
	coresession "oneTrick/core/session"
	"oneTrick/core/sessionstart"
	"oneTrick/core/snapshot"
	"oneTrick/core/stats"
	"oneTrick/core/telemetry"
	"oneTrick/core/ticker"
	"oneTrick/core/user"
	"oneTrick/envvars"
	"oneTrick/logger"
	"oneTrick/validator"
	"os"
	"time"

	"cloud.google.com/go/firestore"
	clog "github.com/Shannor/canonical-logger"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"
	"github.com/joho/godotenv"
	"github.com/klauspost/compress/gzhttp"
	"github.com/oapi-codegen/gin-middleware"
)

type appConfig struct {
	appDB              *firestore.Client
	previewFixtures    bool
	manifestDB         *firestore.Client
	httpClient         *http.Client
	bungieAPIKey       string
	bungieClientID     string
	bungieClientSecret string
	bungieBaseURL      string
	bungieTokenURL     string
	disableBungieRetry bool
	internalAPIKey     string
	openAPIFilePath    string
	snapshotMetrics    envvars.SnapshotMetrics
	telemetryCacheTTL  time.Duration
	enableSimilarityV2 bool
	timeouts           envvars.ServiceTimeouts
}

func buildRouter(cfg appConfig) (*gin.Engine, error) {
	hc := cfg.httpClient
	if hc == nil {
		hc = &http.Client{Timeout: bungiedriven.DefaultHTTPTimeout}
	}

	var oauthOpts []bungiedriven.OAuthOption
	if cfg.bungieTokenURL != "" {
		oauthOpts = append(oauthOpts, bungiedriven.WithTokenEndpoint(cfg.bungieTokenURL))
	}
	tokenRefresher := bungiedriven.NewTokenRefresher(hc, cfg.bungieClientID, cfg.bungieClientSecret, oauthOpts...)

	clientOpts := []bungiedriven.ClientOption{
		bungiedriven.WithOAuthRefresher(tokenRefresher),
	}
	if cfg.bungieBaseURL != "" {
		clientOpts = append(clientOpts, bungiedriven.WithBaseURL(cfg.bungieBaseURL))
	}
	if cfg.disableBungieRetry {
		clientOpts = append(clientOpts, bungiedriven.WithThrottleRetry(0, 0))
	}
	bungieClient, err := bungiedriven.NewClient(cfg.bungieAPIKey, hc, clientOpts...)
	if err != nil {
		return nil, err
	}

	appDB := cfg.appDB
	manifestDB := cfg.manifestDB
	if manifestDB == nil {
		manifestDB = appDB
	}

	manifestCache := cachedriven.NewManifestCache(firestoredriven.NewManifestStore(manifestDB))

	oauthGateway := bungiedriven.NewOAuthGateway(hc, bungieClient, cfg.bungieClientID, cfg.bungieClientSecret, oauthOpts...)
	partyGateway := bungiedriven.NewPartyGateway(bungieClient, manifestCache)
	compRankGateway := bungiedriven.NewCompRankGateway(bungieClient, manifestCache)
	carnageGateway := bungiedriven.NewCarnageGateway(bungieClient, manifestCache)
	liveLoadoutGateway := bungiedriven.NewLiveLoadoutGateway(bungieClient, manifestCache)
	userSearchGateway := bungiedriven.NewUserSearchGateway(bungieClient)
	activityHistoryGateway := bungiedriven.NewActivityHistoryGateway(bungieClient, manifestCache)

	userStore := firestoredriven.NewUserStore(appDB)
	var characterGateway auth.CharacterGateway = bungiedriven.NewCharacterGateway(bungieClient, manifestCache)
	if cfg.previewFixtures {
		characterGateway = bungiedriven.NewPreviewCharacterGateway(characterGateway, userStore)
	}
	aggregateStore, statsStore := firestoredriven.NewSnapshotMetricsStores(appDB, firestoredriven.SnapshotMetricsConfig{
		Epoch:        cfg.snapshotMetrics.Epoch,
		DisableReads: cfg.snapshotMetrics.DisableReads,
	})
	snapshotStore := firestoredriven.NewSnapshotStore(appDB)
	sessionStore := firestoredriven.NewSessionStore(appDB)
	telemetryMatchStore := firestoredriven.NewTelemetryMatchStore(appDB)
	telemetryCache := cachedriven.NewTelemetryCache(
		telemetry.NewService(
			userStore,
			snapshotStore,
			telemetryMatchStore,
			manifestCache,
		),
		cfg.telemetryCacheTTL,
	)
	invalidatingUserStore := cachedriven.WrapUserStoreTelemetryInvalidation(telemetryCache, userStore)
	userService := user.NewService(
		invalidatingUserStore,
		characterGateway,
		userSearchGateway,
		user.WithTimeouts(user.Timeouts{
			SearchTimeout:            cfg.timeouts.UserSearch,
			BackgroundRefreshTimeout: cfg.timeouts.UserBackgroundRefresh,
		}),
	)
	aggregateService := aggregate.NewService(aggregateStore, aggregateStore, aggregateStore)
	wrappedSnapshot := cachedriven.WrapSnapshotTelemetryInvalidation(telemetryCache, snapshotStore, aggregateStore)
	snapshotService := snapshot.NewService(
		wrappedSnapshot.Store,
		userStore,
		liveLoadoutGateway,
		wrappedSnapshot.Aggregates,
		manifestCache,
		snapshot.WithEquippedMatchTimeout(cfg.timeouts.SnapshotEquippedMatch),
	)
	sessionService := coresession.NewService(
		sessionStore,
		cachedriven.WrapSessionAggregateStoreTelemetryInvalidation(telemetryCache, aggregateStore),
		snapshotStore,
		userStore,
		manifestCache,
	)
	sessionCompletionWorkflow := coresession.NewCompletionWorkflow(
		cachedriven.WrapCompletionStoreTelemetryInvalidation(telemetryCache, sessionStore),
		userStore,
		compRankGateway,
		snapshotService,
	)
	compFinalizationWorkflow := coresession.NewCompFinalizationWorkflow(
		sessionStore,
		userStore,
		compRankGateway,
	)
	sessionMaintenanceWorkflow := coresession.NewMaintenanceWorkflow(
		sessionStore,
		aggregateStore,
		userStore,
		manifestCache,
	)
	baselineStore := firestoredriven.NewBaselineStore(appDB)
	goalStore := firestoredriven.NewGoalStore(appDB)
	aggregateStore.EnableGoalCheckpoints(goalStore)
	goals := goal.NewService(goalStore, baselineStore, telemetryMatchStore)
	sessionTicker := ticker.NewTickWorkflow(
		sessionStore,
		sessionStore,
		aggregateStore,
		cachedriven.WrapActivityLinkerTelemetryInvalidation(telemetryCache, aggregateService),
		invalidatingUserStore,
		activityHistoryGateway,
		carnageGateway,
		snapshotService,
		sessionService,
		compRankGateway,
		compFinalizationWorkflow,
		sessionMaintenanceWorkflow,
		goals,
		liveLoadoutGateway,
		ticker.WithAutoCompRankTimeout(cfg.timeouts.TickerAutoCompRank),
	)
	fireteamService := fireteam.NewService(
		invalidatingUserStore,
		partyGateway,
		partyGateway,
		sessionStore,
		compRankGateway,
		fireteam.WithTimeouts(fireteam.Timeouts{
			ReadTimeout:         cfg.timeouts.FireteamRead,
			PartyTimeout:        cfg.timeouts.FireteamParty,
			StartResolveTimeout: cfg.timeouts.FireteamStartResolve,
		}),
	)
	statsService := stats.NewService(statsStore, aggregateStore, snapshotStore, userStore, manifestCache).
		WithSnapshotSessions(statsStore, sessionStore).
		WithMergedLoadoutMatches(statsStore).
		WithSimilarityV2(cfg.enableSimilarityV2).
		WithArmorSetManifest(manifestCache, manifestCache)
	var activityReports activity.CarnageReportGateway = carnageGateway
	if cfg.previewFixtures {
		activityReports = firestoredriven.NewPreviewCarnageGateway(appDB, carnageGateway)
	}
	activityService := activity.NewService(
		activityReports,
		activityHistoryGateway,
		manifestCache,
		aggregateStore,
		snapshotStore,
		userStore,
	)
	baselineGateway := bungiedriven.NewBaselineGateway(bungieClient)
	baselineService := baseline.NewService(baselineStore, baselineGateway, baseline.WithLoadTimeout(cfg.timeouts.BaselineLoad))
	authWorkflow := auth.NewLoginWorkflow(oauthGateway, characterGateway, userService, auth.WithSearchBackfillTimeout(cfg.timeouts.AuthSearchBackfill))
	server := NewServer(
		authWorkflow,
		userService,
		snapshotService,
		aggregateService,
		sessionService,
		sessionCompletionWorkflow,
		sessionstart.NewWorkflow(
			fireteamService,
			snapshotService,
			sessionStore,
			sessionstart.WithStartingLoadoutTimeout(cfg.timeouts.SessionStartLoadout),
		),
		compFinalizationWorkflow,
		sessionMaintenanceWorkflow,
		sessionTicker,
		fireteamService,
		statsService,
		telemetryCache,
		activityService,
		baselineService,
		goals,
		cfg.internalAPIKey,
	)
	server.TelemetryCacheTTL = cfg.telemetryCacheTTL

	r := gin.New()
	r.ContextWithFallback = true
	r.Use(logger.CanonicalLogger())
	r.Use(logger.SlogRecovery())
	r.Use(cors.Default())

	openAPIPath := cfg.openAPIFilePath
	if openAPIPath == "" {
		openAPIPath = "./openapi.yaml"
	}
	r.GET("/openapi", func(c *gin.Context) {
		c.Header("Content-Type", "application/json")
		c.File(openAPIPath)
	})

	swagger, err := api.GetSwagger()
	if err != nil {
		return nil, err
	}
	// Clear out the servers array in the swagger spec so host validation matches any bind address.
	swagger.Servers = nil
	r.Use(ginmiddleware.OapiRequestValidatorWithOptions(swagger, &ginmiddleware.Options{
		ErrorHandler: httpadapter.GinValidationErrorHandler,
		Options: openapi3filter.Options{
			AuthenticationFunc: validator.Authenticate,
		},
	}))

	h := api.NewStrictHandler(server, []api.StrictMiddlewareFunc{
		logger.GinStrictMiddleware[api.StrictHandlerFunc],
	})
	api.RegisterHandlersWithOptions(r, h, api.GinServerOptions{
		ErrorHandler: httpadapter.GinParamErrorHandler,
	})
	return r, nil
}

func compressHTTPHandler(handler http.Handler) (http.Handler, error) {
	const minCompressionSize = 1024
	wrap, err := gzhttp.NewWrapper(gzhttp.MinSize(minCompressionSize), gzhttp.EnableZstd(false))
	if err != nil {
		return nil, err
	}
	return wrap(handler), nil
}

func main() {
	_ = godotenv.Load()
	env := envvars.GetEvn()
	if envvars.IsDev(env) {
		slog.SetDefault(slog.New(clog.NewTreeHandler(os.Stdout, &clog.ConsoleHandlerOptions{
			Level: clog.LevelDebug,
		})))
	} else {
		slog.SetDefault(slog.New(logger.NewGCPHandler(clog.LevelInfo)))
	}

	slog.Info(
		"Starting Up",
		"env", string(env.Environment),
		"gcpProjectId", env.GCPProjectID,
		"firestoreDatabaseId", env.FirestoreDatabaseID,
		"manifestDatabaseId", env.ManifestDatabaseID,
	)

	if envvars.IsProd(env) {
		gin.SetMode(gin.ReleaseMode)
	}

	appDB, err := gcp.NewFirestoreClient(context.Background(), env.GCPProjectID, env.FirestoreDatabaseID)
	if err != nil {
		slog.Error("failed to initialize app firestore client", "projectId", env.GCPProjectID, "databaseId", env.FirestoreDatabaseID, "error", err)
		os.Exit(1)
	}
	defer appDB.Close()

	manifestDB := appDB
	if env.ManifestDatabaseID != env.FirestoreDatabaseID {
		manifestDB, err = gcp.NewFirestoreClient(context.Background(), env.GCPProjectID, env.ManifestDatabaseID)
		if err != nil {
			slog.Error("failed to initialize manifest firestore client", "projectId", env.GCPProjectID, "databaseId", env.ManifestDatabaseID, "error", err)
			os.Exit(1)
		}
		defer manifestDB.Close()
	}

	r, err := buildRouter(appConfig{
		appDB:              appDB,
		previewFixtures:    env.PreviewFixtures,
		manifestDB:         manifestDB,
		bungieAPIKey:       env.ApiKey,
		bungieClientID:     env.D2ClientID,
		bungieClientSecret: env.D2ClientSecret,
		internalAPIKey:     env.InternalAPIKey,
		snapshotMetrics:    env.SnapshotMetrics,
		telemetryCacheTTL:  env.TelemetryCacheTTL,
		enableSimilarityV2: env.EnableSimilarityV2,
		timeouts:           env.Timeouts,
	})
	if err != nil {
		slog.Error("failed to initialize HTTP router", "error", err)
		os.Exit(1)
	}

	handler, err := compressHTTPHandler(r)
	if err != nil {
		slog.Error("failed to initialize HTTP compression", "error", err)
		os.Exit(1)
	}

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	s := &http.Server{
		Handler: handler,
		Addr:    "0.0.0.0:" + port,
	}

	slog.Info("Starting HTTP server", "port", port)
	err = s.ListenAndServe()
	if err != nil {
		slog.Error("Server crashed", "error", err)
		os.Exit(1)
	}
}
