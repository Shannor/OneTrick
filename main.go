package main

import (
	"context"
	"log/slog"
	"net/http"
	bungiedriven "oneTrick/adapters/driven/bungie"
	cachedriven "oneTrick/adapters/driven/cache"
	firestoredriven "oneTrick/adapters/driven/firestore"
	"oneTrick/api"
	"oneTrick/clients/gcp"
	"oneTrick/core/activity"
	"oneTrick/core/aggregate"
	"oneTrick/core/auth"
	"oneTrick/core/fireteam"
	"oneTrick/core/snapshot"
	"oneTrick/core/telemetry"
	"oneTrick/core/user"
	"oneTrick/envvars"
	"oneTrick/logger"
	"oneTrick/services/session"
	"oneTrick/services/stats"
	"oneTrick/validator"
	"os"

	"cloud.google.com/go/firestore"
	clog "github.com/Shannor/canonical-logger"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"
	"github.com/joho/godotenv"
	"github.com/oapi-codegen/gin-middleware"
)

type appConfig struct {
	appDB              *firestore.Client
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
	partyGateway := bungiedriven.NewPartyGateway(bungieClient)
	compRankGateway := bungiedriven.NewCompRankGateway(bungieClient, manifestCache)
	carnageGateway := bungiedriven.NewCarnageGateway(bungieClient, manifestCache)
	characterGateway := bungiedriven.NewCharacterGateway(bungieClient, manifestCache)
	liveLoadoutGateway := bungiedriven.NewLiveLoadoutGateway(bungieClient, manifestCache)
	userSearchGateway := bungiedriven.NewUserSearchGateway(bungieClient)
	activityHistoryGateway := bungiedriven.NewActivityHistoryGateway(bungieClient, manifestCache)

	userStore := firestoredriven.NewUserStore(appDB)
	aggregateStore := firestoredriven.NewAggregateStore(appDB)
	snapshotStore := firestoredriven.NewSnapshotStore(appDB)
	sessionStore := session.NewFirestoreStore(appDB)
	userService := user.NewService(userStore, characterGateway, userSearchGateway)
	aggregateService := aggregate.NewService(aggregateStore, aggregateStore, aggregateStore, aggregateStore)
	snapshotService := snapshot.NewService(snapshotStore, userStore, liveLoadoutGateway, aggregateStore, manifestCache)
	sessionService := session.NewService(
		sessionStore,
		aggregateService,
		userService,
		compRankGateway,
		activityHistoryGateway,
		carnageGateway,
		snapshotService,
		manifestCache,
	)
	fireteamService := fireteam.NewService(
		userStore,
		partyGateway,
		firestoredriven.NewFireteamSessionStore(appDB),
		compRankGateway,
	)
	statsStore := firestoredriven.NewStatsStore(appDB)
	statsService := stats.NewService(statsStore, aggregateStore, snapshotStore, userService, manifestCache)
	telemetryService := telemetry.NewService(
		userStore,
		snapshotStore,
		firestoredriven.NewTelemetryMatchStore(appDB),
	)
	activityService := activity.NewService(
		carnageGateway,
		activityHistoryGateway,
		manifestCache,
		aggregateStore,
		snapshotStore,
		userStore,
	)
	authWorkflow := auth.NewLoginWorkflow(oauthGateway, characterGateway, userService)
	server := NewServer(
		authWorkflow,
		userService,
		snapshotService,
		aggregateService,
		sessionService,
		fireteamService,
		statsService,
		telemetryService,
		activityService,
		cfg.internalAPIKey,
	)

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
		ErrorHandler: logger.GinValidationErrorHandler,
		Options: openapi3filter.Options{
			AuthenticationFunc: validator.Authenticate,
		},
	}))

	h := api.NewStrictHandler(server, []api.StrictMiddlewareFunc{
		logger.GinStrictMiddleware[api.StrictHandlerFunc],
	})
	api.RegisterHandlersWithOptions(r, h, api.GinServerOptions{
		ErrorHandler: logger.GinParamErrorHandler,
	})
	return r, nil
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
		manifestDB:         manifestDB,
		bungieAPIKey:       env.ApiKey,
		bungieClientID:     env.D2ClientID,
		bungieClientSecret: env.D2ClientSecret,
		internalAPIKey:     env.InternalAPIKey,
	})
	if err != nil {
		slog.Error("failed to initialize HTTP router", "error", err)
		os.Exit(1)
	}

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	s := &http.Server{
		Handler: r,
		Addr:    "0.0.0.0:" + port,
	}

	slog.Info("Starting HTTP server", "port", port)
	err = s.ListenAndServe()
	if err != nil {
		slog.Error("Server crashed", "error", err)
		os.Exit(1)
	}
}
