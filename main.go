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
	coresession "oneTrick/core/session"
	"oneTrick/core/snapshot"
	"oneTrick/core/telemetry"
	"oneTrick/core/user"
	"oneTrick/envvars"
	"oneTrick/logger"
	legacysession "oneTrick/services/session"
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

	slog.Info("Starting Up", "env", string(env.Environment))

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

	firestore := gcp.CreateFirestore(context.Background())
	defer firestore.Close()

	manifestCache := cachedriven.NewManifestCache(firestoredriven.NewManifestStore(firestore))

	oauthGateway := bungiedriven.NewOAuthGateway(&hc, bungieClient, env.D2ClientID, env.D2ClientSecret)
	partyGateway := bungiedriven.NewPartyGateway(bungieClient)
	compRankGateway := bungiedriven.NewCompRankGateway(bungieClient, manifestCache)
	carnageGateway := bungiedriven.NewCarnageGateway(bungieClient, manifestCache)
	characterGateway := bungiedriven.NewCharacterGateway(bungieClient, manifestCache)
	liveLoadoutGateway := bungiedriven.NewLiveLoadoutGateway(bungieClient, manifestCache)
	userSearchGateway := bungiedriven.NewUserSearchGateway(bungieClient)
	activityHistoryGateway := bungiedriven.NewActivityHistoryGateway(bungieClient, manifestCache)

	userStore := firestoredriven.NewUserStore(firestore)
	aggregateStore := firestoredriven.NewAggregateStore(firestore)
	snapshotStore := firestoredriven.NewSnapshotStore(firestore)
	sessionStore := firestoredriven.NewSessionStore(firestore)
	userService := user.NewService(userStore, characterGateway, userSearchGateway)
	aggregateService := aggregate.NewService(aggregateStore, aggregateStore, aggregateStore)
	snapshotService := snapshot.NewService(snapshotStore, userStore, liveLoadoutGateway, aggregateStore, manifestCache)
	sessionService := coresession.NewService(
		sessionStore,
		aggregateStore,
		snapshotStore,
		userStore,
		manifestCache,
	)
	sessionCompletionWorkflow := coresession.NewCompletionWorkflow(
		sessionStore,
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
	sessionTicker := legacysession.NewTicker(
		sessionStore,
		aggregateService,
		userStore,
		activityHistoryGateway,
		carnageGateway,
		snapshotService,
		sessionService,
		compFinalizationWorkflow,
		sessionMaintenanceWorkflow,
	)
	fireteamService := fireteam.NewService(
		userStore,
		partyGateway,
		sessionStore,
		compRankGateway,
	)
	statsStore := firestoredriven.NewStatsStore(firestore)
	statsService := stats.NewService(statsStore, aggregateStore, snapshotStore, userService, manifestCache)
	telemetryService := telemetry.NewService(
		userStore,
		snapshotStore,
		firestoredriven.NewTelemetryMatchStore(firestore),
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
		sessionCompletionWorkflow,
		compFinalizationWorkflow,
		sessionMaintenanceWorkflow,
		sessionTicker,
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
