package ticker

// Result reports the outcomes and duration of a session tick.
type Result struct {
	ActivitiesFoundTotal    int
	AggregatesAddedTotal    int
	CompAutoTriggeredCount  int
	CompFinalizedCount      int
	DryRun                  bool
	DurationMs              int64
	EmptySessionsCleaned    int
	ErrorsTotal             int
	LoadoutsFailed          int
	LoadoutsSaved           int
	SessionsErrored         int
	SessionsInactiveDeleted int
	SessionsProcessed       int
	SessionsSkipped         int
	SessionsStaleDeleted    int
	SessionsStaleEnded      int
	TotalSessions           int
}
