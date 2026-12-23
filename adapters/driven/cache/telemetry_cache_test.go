package cache

import (
	"context"
	"errors"
	"oneTrick/core/telemetry"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	clog "github.com/Shannor/canonical-logger"
)

type stubTelemetryService struct {
	mu      sync.Mutex
	calls   int
	result  telemetry.Result
	err     error
	fn      func(ctx context.Context, q telemetry.Query) (telemetry.Result, error)
	queries []telemetry.Query
}

func (s *stubTelemetryService) GetCharacterTelemetry(ctx context.Context, q telemetry.Query) (telemetry.Result, error) {
	s.mu.Lock()
	s.calls++
	s.queries = append(s.queries, q)
	fn := s.fn
	res := s.result
	err := s.err
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, q)
	}
	return res, err
}

func (s *stubTelemetryService) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

func TestTelemetryCacheHitMissAndClog(t *testing.T) {
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	stub := &stubTelemetryService{
		result: telemetry.Result{TotalCount: 12},
	}
	c := NewTelemetryCache(stub, 60*time.Second, WithTelemetryCacheClock(func() time.Time { return now }))

	q := telemetry.Query{UserID: "u1", CharacterID: "c1"}

	ctx1 := clog.NewContext(t.Context())
	res1, err := c.GetCharacterTelemetry(ctx1, q)
	if err != nil {
		t.Fatalf("first call error: %v", err)
	}
	if res1.TotalCount != 12 || stub.callCount() != 1 {
		t.Fatalf("unexpected first result=%+v calls=%d", res1, stub.callCount())
	}
	if got := telemetryCacheLogBool(ctx1, "cached"); got != "false" {
		t.Fatalf("expected cached=false on miss, got %q", got)
	}

	ctx2 := clog.NewContext(t.Context())
	res2, err := c.GetCharacterTelemetry(ctx2, telemetry.Query{
		UserID:      " u1 ",
		CharacterID: " c1 ",
		GameMode:    telemetry.GameModeAll,
		Limit:       telemetry.DefaultLimit,
	})
	if err != nil {
		t.Fatalf("second call error: %v", err)
	}
	if res2.TotalCount != 12 || stub.callCount() != 1 {
		t.Fatalf("expected cache hit on normalized equivalent query, calls=%d", stub.callCount())
	}
	if got := telemetryCacheLogBool(ctx2, "cached"); got != "true" {
		t.Fatalf("expected cached=true on hit, got %q", got)
	}
}

func TestTelemetryCacheQueryKeyIsolation(t *testing.T) {
	baseFrom := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	baseTo := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	est := time.FixedZone("EST", -5*3600)

	stub := &stubTelemetryService{result: telemetry.Result{TotalCount: 1}}
	c := NewTelemetryCache(stub, 60*time.Second)

	queries := []telemetry.Query{
		{UserID: "u1", CharacterID: "c1"},
		{UserID: "u2", CharacterID: "c1"},
		{UserID: "u1", CharacterID: "c2"},
		{UserID: "u1", CharacterID: "c1", SnapshotID: "snap-1"},
		{UserID: "u1", CharacterID: "c1", GameMode: telemetry.GameModeTrials},
		{UserID: "u1", CharacterID: "c1", From: baseFrom},
		{UserID: "u1", CharacterID: "c1", To: baseTo},
		{UserID: "u1", CharacterID: "c1", Limit: 100},
	}
	for i, q := range queries {
		if _, err := c.GetCharacterTelemetry(t.Context(), q); err != nil {
			t.Fatalf("query %d failed: %v", i, err)
		}
	}
	if stub.callCount() != len(queries) {
		t.Fatalf("expected %d misses for distinct queries, got %d", len(queries), stub.callCount())
	}

	// Same instant in a different timezone should hit the existing From entry.
	if _, err := c.GetCharacterTelemetry(t.Context(), telemetry.Query{
		UserID:      "u1",
		CharacterID: "c1",
		From:        baseFrom.In(est),
	}); err != nil {
		t.Fatalf("timezone query failed: %v", err)
	}
	if stub.callCount() != len(queries) {
		t.Fatalf("expected timezone-equivalent instant to hit cache, calls=%d", stub.callCount())
	}

	// Timestamps outside time.Time.UnixNano()'s [1677, 2262] range must still stay isolated.
	farPastA := time.Date(1000, 1, 1, 0, 0, 0, 0, time.UTC)
	farPastB := time.Date(1001, 1, 1, 0, 0, 0, 0, time.UTC)
	farFutureA := time.Date(2500, 6, 15, 12, 0, 0, 1, time.UTC)
	farFutureB := time.Date(2500, 6, 15, 12, 0, 0, 2, time.UTC)
	farFutureC := time.Date(2600, 6, 15, 12, 0, 0, 1, time.UTC)
	// Differ by exactly 2^64 ns, which collided under UnixNano().
	wrapA := time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC)
	wrapB := time.Date(2554, 7, 21, 23, 34, 33, 709551616, time.UTC)

	beforeFar := stub.callCount()
	for i, q := range []telemetry.Query{
		{UserID: "u1", CharacterID: "c1", From: farPastA},
		{UserID: "u1", CharacterID: "c1", From: farPastB},
		{UserID: "u1", CharacterID: "c1", To: farFutureA},
		{UserID: "u1", CharacterID: "c1", To: farFutureB},
		{UserID: "u1", CharacterID: "c1", To: farFutureC},
		{UserID: "u1", CharacterID: "c1", From: wrapA},
		{UserID: "u1", CharacterID: "c1", From: wrapB},
	} {
		if _, err := c.GetCharacterTelemetry(t.Context(), q); err != nil {
			t.Fatalf("out-of-range query %d failed: %v", i, err)
		}
	}
	if stub.callCount() != beforeFar+7 {
		t.Fatalf("expected 7 distinct misses for out-of-UnixNano-range bounds, got %d", stub.callCount()-beforeFar)
	}
	if _, err := c.GetCharacterTelemetry(t.Context(), telemetry.Query{
		UserID:      "u1",
		CharacterID: "c1",
		To:          farFutureA.In(est),
	}); err != nil {
		t.Fatalf("far future timezone query failed: %v", err)
	}
	if stub.callCount() != beforeFar+7 {
		t.Fatalf("expected timezone-equivalent far-future instant to hit cache, calls=%d", stub.callCount())
	}
}

func TestTelemetryCacheTTLExpiryAndEviction(t *testing.T) {
	var now atomic.Pointer[time.Time]
	start := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	now.Store(&start)

	stub := &stubTelemetryService{result: telemetry.Result{TotalCount: 5}}
	c := NewTelemetryCache(
		stub,
		30*time.Second,
		WithTelemetryCacheMaxEntries(2),
		WithTelemetryCacheClock(func() time.Time { return *now.Load() }),
	)

	q1 := telemetry.Query{UserID: "u1", CharacterID: "c1"}
	q2 := telemetry.Query{UserID: "u1", CharacterID: "c2"}
	q3 := telemetry.Query{UserID: "u1", CharacterID: "c3"}

	_, _ = c.GetCharacterTelemetry(t.Context(), q1)
	_, _ = c.GetCharacterTelemetry(t.Context(), q2)
	// Touch q1 so q2 becomes least recently used.
	_, _ = c.GetCharacterTelemetry(t.Context(), q1)
	_, _ = c.GetCharacterTelemetry(t.Context(), q3)

	if c.Len() != 2 {
		t.Fatalf("expected cache bounded to 2 entries, got %d", c.Len())
	}
	// q1 should still be cached; q2 should have been evicted.
	before := stub.callCount()
	_, _ = c.GetCharacterTelemetry(t.Context(), q1)
	if stub.callCount() != before {
		t.Fatalf("expected q1 to remain cached after LRU eviction")
	}
	_, _ = c.GetCharacterTelemetry(t.Context(), q2)
	if stub.callCount() != before+1 {
		t.Fatalf("expected q2 to miss after LRU eviction")
	}

	expired := start.Add(31 * time.Second)
	now.Store(&expired)
	_, _ = c.GetCharacterTelemetry(t.Context(), q2)
	if stub.callCount() != before+2 {
		t.Fatalf("expected q2 to miss after TTL expiry")
	}
}

func TestTelemetryCacheErrorBypassAndDisabled(t *testing.T) {
	stub := &stubTelemetryService{err: errors.New("boom")}
	c := NewTelemetryCache(stub, 60*time.Second)

	if _, err := c.GetCharacterTelemetry(t.Context(), telemetry.Query{UserID: "u1", CharacterID: "c1"}); err == nil {
		t.Fatal("expected error")
	}
	if _, err := c.GetCharacterTelemetry(t.Context(), telemetry.Query{UserID: "u1", CharacterID: "c1"}); err == nil {
		t.Fatal("expected error on retry")
	}
	if stub.callCount() != 2 || c.Len() != 0 {
		t.Fatalf("expected errors to bypass cache, calls=%d len=%d", stub.callCount(), c.Len())
	}

	disabledStub := &stubTelemetryService{result: telemetry.Result{TotalCount: 3}}
	disabled := NewTelemetryCache(disabledStub, 0)
	_, _ = disabled.GetCharacterTelemetry(t.Context(), telemetry.Query{UserID: "u1", CharacterID: "c1"})
	_, _ = disabled.GetCharacterTelemetry(t.Context(), telemetry.Query{UserID: "u1", CharacterID: "c1"})
	if disabledStub.callCount() != 2 || disabled.Len() != 0 {
		t.Fatalf("expected disabled cache to pass through, calls=%d len=%d", disabledStub.callCount(), disabled.Len())
	}
}

func TestTelemetryCacheInvalidateCharacterAndInFlightRace(t *testing.T) {
	stub := &stubTelemetryService{result: telemetry.Result{TotalCount: 7}}
	c := NewTelemetryCache(stub, 60*time.Second)

	// Populate two aliases for c1 plus one entry for c2.
	_, _ = c.GetCharacterTelemetry(t.Context(), telemetry.Query{UserID: "u1", CharacterID: "c1"})
	_, _ = c.GetCharacterTelemetry(t.Context(), telemetry.Query{UserID: "bungie-1", CharacterID: "c1"})
	_, _ = c.GetCharacterTelemetry(t.Context(), telemetry.Query{UserID: "u2", CharacterID: "c2"})

	c.InvalidateCharacter("c1")
	if c.Len() != 1 {
		t.Fatalf("expected only c2 to remain after invalidating c1, len=%d", c.Len())
	}
	before := stub.callCount()
	_, _ = c.GetCharacterTelemetry(t.Context(), telemetry.Query{UserID: "u2", CharacterID: "c2"})
	if stub.callCount() != before {
		t.Fatalf("expected c2 to remain cached")
	}
	_, _ = c.GetCharacterTelemetry(t.Context(), telemetry.Query{UserID: "u1", CharacterID: "c1"})
	if stub.callCount() != before+1 {
		t.Fatalf("expected c1 to miss after invalidation")
	}

	// Verify an in-flight read invalidated before completion does not repopulate the cache.
	started := make(chan struct{})
	release := make(chan struct{})
	raceStub := &stubTelemetryService{
		fn: func(_ context.Context, _ telemetry.Query) (telemetry.Result, error) {
			close(started)
			<-release
			return telemetry.Result{TotalCount: 99}, nil
		},
	}
	raceCache := NewTelemetryCache(raceStub, 60*time.Second)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = raceCache.GetCharacterTelemetry(t.Context(), telemetry.Query{UserID: "u1", CharacterID: "c1"})
	}()

	<-started
	raceCache.InvalidateCharacter("c1")
	close(release)
	<-done

	if raceCache.Len() != 0 {
		t.Fatalf("expected stale in-flight result not to be stored, len=%d", raceCache.Len())
	}
}

func TestTelemetryCacheReleasesInFlightOnPanic(t *testing.T) {
	panicStub := &stubTelemetryService{
		fn: func(_ context.Context, _ telemetry.Query) (telemetry.Result, error) {
			panic("boom")
		},
	}
	c := NewTelemetryCache(panicStub, 60*time.Second)

	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Fatal("expected panic to propagate")
			}
		}()
		_, _ = c.GetCharacterTelemetry(t.Context(), telemetry.Query{UserID: "u1", CharacterID: "c1"})
	}()

	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.inFlight) != 0 || len(c.epochs) != 0 {
		t.Fatalf("expected inFlight/epochs cleaned up after panic, inFlight=%v epochs=%v", c.inFlight, c.epochs)
	}
}

func TestTelemetryCacheOverlappingPanicPreservesEpoch(t *testing.T) {
	panicStarted := make(chan struct{})
	releasePanic := make(chan struct{})
	survivorStarted := make(chan struct{})
	releaseSurvivor := make(chan struct{})

	stub := &stubTelemetryService{
		fn: func(_ context.Context, q telemetry.Query) (telemetry.Result, error) {
			if q.UserID == "panicker" {
				close(panicStarted)
				<-releasePanic
				panic("boom")
			}
			close(survivorStarted)
			<-releaseSurvivor
			return telemetry.Result{TotalCount: 42}, nil
		},
	}
	c := NewTelemetryCache(stub, 60*time.Second)

	var wg sync.WaitGroup
	wg.Go(func() {
		defer func() { _ = recover() }()
		_, _ = c.GetCharacterTelemetry(t.Context(), telemetry.Query{UserID: "panicker", CharacterID: "c1"})
	})
	wg.Go(func() {
		_, _ = c.GetCharacterTelemetry(t.Context(), telemetry.Query{UserID: "survivor", CharacterID: "c1"})
	})

	<-panicStarted
	<-survivorStarted
	c.InvalidateCharacter("c1")
	close(releasePanic)
	close(releaseSurvivor)
	wg.Wait()

	if c.Len() != 0 {
		t.Fatalf("expected surviving pre-invalidation read not to repopulate cache, len=%d", c.Len())
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.inFlight) != 0 || len(c.epochs) != 0 {
		t.Fatalf("expected inFlight/epochs empty after both reads finish, inFlight=%v epochs=%v", c.inFlight, c.epochs)
	}
}

func telemetryCacheLogBool(ctx context.Context, key string) string {
	for _, attr := range clog.BagFromContext(ctx).Attrs() {
		if attr.Key == "telemetryCache" {
			for _, sub := range attr.Value.Group() {
				if sub.Key == "getCharacterTelemetry" {
					for _, leaf := range sub.Value.Group() {
						if leaf.Key == key {
							return leaf.Value.String()
						}
					}
				}
			}
		}
	}
	return ""
}
