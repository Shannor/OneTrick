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

	clog "github.com/Shannor/canonical-logger"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"
	"github.com/joho/godotenv"
	"github.com/oapi-codegen/gin-middleware"
)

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

	hc := http.Client{Timeout: bungiedriven.DefaultHTTPTimeout}
	tokenRefresher := bungiedriven.NewTokenRefresher(&hc, env.D2ClientID, env.D2ClientSecret)
	bungieClient, err := bungiedriven.NewClient(
		env.ApiKey,
		&hc,
		bungiedriven.WithOAuthRefresher(tokenRefresher),
	)
	if err != nil {
		slog.Error("failed to initialize bungie client", "error", err)
		os.Exit(1)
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

	manifestCache := cachedriven.NewManifestCache(firestoredriven.NewManifestStore(manifestDB))

	oauthGateway := bungiedriven.NewOAuthGateway(&hc, bungieClient, env.D2ClientID, env.D2ClientSecret)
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
		env.InternalAPIKey,
	)

	if envvars.IsProd(env) {
		gin.SetMode(gin.ReleaseMode)
	}

	r := gin.New()
	r.ContextWithFallback = true
	r.Use(logger.CanonicalLogger())
	r.Use(logger.SlogRecovery())
	r.Use(cors.Default())

	r.GET("/openapi", func(c *gin.Context) {
		c.Header("Content-Type", "application/json")
		c.File("./openapi.yaml")
	})

	// Load OpenAPI spec file
	swagger, err := api.GetSwagger()
	if err != nil {
		slog.Error("failed to load swagger spec file", "error", err)
		return
	}
	// Clear out the servers array in the swagger spec, that skips validating
	// that server names match. We don't know how this thing will be run.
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
	s := &http.Server{
		Handler: r,
		Addr:    "0.0.0.0:8080",
	}

	slog.Info("Starting HTTP server on port 8080")
	err = s.ListenAndServe()
	if err != nil {
		slog.Error("Server crashed", "error", err)
		os.Exit(1)
	}
}
