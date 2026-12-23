package main

import (
	"oneTrick/api"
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
	"time"
)

var _ api.StrictServerInterface = (*Server)(nil)

type Server struct {
	AuthWorkflow               auth.LoginWorkflow
	UserService                user.Service
	SnapshotService            snapshot.Service
	AggregateService           aggregate.Service
	SessionService             coresession.Service
	SessionCompletionWorkflow  coresession.CompletionWorkflow
	SessionStartWorkflow       sessionstart.Workflow
	CompFinalizationWorkflow   coresession.CompFinalizationWorkflow
	SessionMaintenanceWorkflow coresession.MaintenanceWorkflow
	SessionTicker              ticker.Runner
	FireteamService            fireteam.Service
	StatsService               stats.Queries
	TelemetryService           telemetry.Service
	TelemetryCacheTTL          time.Duration
	ActivityService            activity.Service
	BaselineService            baseline.Queries
	GoalService                goal.Commands
	InternalAPIKey             string
}

func NewServer(
	authWorkflow auth.LoginWorkflow,
	userService user.Service,
	snapshotService snapshot.Service,
	aggregateService aggregate.Service,
	sessionService coresession.Service,
	sessionCompletionWorkflow coresession.CompletionWorkflow,
	sessionStartWorkflow sessionstart.Workflow,
	compFinalizationWorkflow coresession.CompFinalizationWorkflow,
	sessionMaintenanceWorkflow coresession.MaintenanceWorkflow,
	sessionTicker ticker.Runner,
	fireteamService fireteam.Service,
	statsService stats.Queries,
	telemetrySvc telemetry.Service,
	activitySvc activity.Service,
	baselineSvc baseline.Queries,
	goalSvc goal.Commands,
	internalAPIKey string,
) Server {
	return Server{
		AuthWorkflow:               authWorkflow,
		UserService:                userService,
		SnapshotService:            snapshotService,
		AggregateService:           aggregateService,
		SessionService:             sessionService,
		SessionCompletionWorkflow:  sessionCompletionWorkflow,
		SessionStartWorkflow:       sessionStartWorkflow,
		CompFinalizationWorkflow:   compFinalizationWorkflow,
		SessionMaintenanceWorkflow: sessionMaintenanceWorkflow,
		SessionTicker:              sessionTicker,
		FireteamService:            fireteamService,
		StatsService:               statsService,
		TelemetryService:           telemetrySvc,
		ActivityService:            activitySvc,
		BaselineService:            baselineSvc,
		GoalService:                goalSvc,
		InternalAPIKey:             internalAPIKey,
	}
}
