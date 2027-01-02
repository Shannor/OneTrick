package baseline

import (
	"context"
	"errors"
	"fmt"
	"oneTrick/core/domain"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type memoryStore struct {
	mu      sync.Mutex
	reports map[Key]Report
	reads   atomic.Int32
	writes  atomic.Int32
}

func (s *memoryStore) Get(_ context.Context, key Key) (Report, error) {
	s.reads.Add(1)
	s.mu.Lock()
	defer s.mu.Unlock()
	if r, ok := s.reports[key]; ok {
		return r, nil
	}
	return Report{}, ErrNotFound
}

func (s *memoryStore) Save(_ context.Context, key Key, r Report) (Report, error) {
	s.writes.Add(1)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reports[key] = r
	return r, nil
}

type historyStub struct {
	matches []Match
	err     error
	calls   atomic.Int32
}

func (p *historyStub) CrucibleHistory(_ context.Context, _ Character, count int) ([]Match, error) {
	p.calls.Add(1)
	if count != MatchLimit {
		return nil, fmt.Errorf("unexpected history limit %d", count)
	}
	return p.matches, p.err
}

var testOwner = domain.User{
	ID: "owner", PrimaryMembershipID: "7378", CharacterIDs: []string{"123"},
	Memberships: []domain.Membership{{ID: "7378", Type: 3}},
}

func TestServiceCachesBaselineAndHonorsExplicitRefresh(t *testing.T) {
	now := time.Date(2026, time.December, 9, 16, 0, 0, 0, time.UTC)
	first := Match{ID: "one", PlayedAt: now.Add(-time.Hour), Outcome: Win, Kills: 10, Deaths: 5}
	store := &memoryStore{reports: make(map[Key]Report)}
	gateway := &historyStub{matches: []Match{first}}
	svc := NewService(store, gateway)
	svc.now = func() time.Time { return now }

	firstReport, err := svc.Get(t.Context(), testOwner, "owner", "123", false)
	if err != nil {
		t.Fatal(err)
	}
	if firstReport.Overall.KD != 2 || firstReport.Overall.WinRate != 1 ||
		!firstReport.RefreshAvailableAt.Equal(now.Add(refreshCooldown)) {
		t.Fatalf("unexpected baseline: %+v", firstReport)
	}

	reads := store.reads.Load()
	cooling, err := svc.Get(t.Context(), testOwner, "owner", "123", true)
	if err != nil || cooling != firstReport || store.reads.Load() != reads+1 {
		t.Fatalf("refresh during cooldown should use one read of the cached report, got %+v, %v", cooling, err)
	}
	now = now.Add(refreshCooldown)
	cached, err := svc.Get(t.Context(), testOwner, "owner", "123", false)
	if err != nil || cached != firstReport || gateway.calls.Load() != 1 || store.writes.Load() != 1 {
		t.Fatalf("repeat access should avoid upstream reads and writes, got %+v, %v", cached, err)
	}
	updated, err := svc.Get(t.Context(), testOwner, "owner", "123", true)
	if err != nil || !updated.ComputedAt.Equal(now) || store.writes.Load() != 2 {
		t.Fatalf("eligible refresh should compute and save again, got %+v, %v", updated, err)
	}
}

func TestServiceValidatesOwnerAndCharacterBeforeReading(t *testing.T) {
	store := &memoryStore{}
	svc := NewService(store, nil)
	for _, tc := range []struct {
		userID      string
		characterID string
		err         error
	}{
		{"another-owner", "123", ErrForbidden},
		{"owner", "abc", ErrInvalidCharacter},
		{"owner", "999", ErrNotFound},
	} {
		_, err := svc.Get(t.Context(), testOwner, tc.userID, tc.characterID, false)
		if !errors.Is(err, tc.err) {
			t.Errorf("request for %s/%s: got %v, want %v", tc.userID, tc.characterID, err, tc.err)
		}
	}
	if store.reads.Load() != 0 {
		t.Fatal("invalid or unauthorized requests reached the store")
	}
}

func TestServiceFailedRefreshLeavesCachedBaseline(t *testing.T) {
	now := time.Now().UTC()
	key := Key{UserID: testOwner.ID, MembershipID: testOwner.PrimaryMembershipID, CharacterID: "123"}
	cached := Report{ComputedAt: now.Add(-2 * refreshCooldown), RefreshAvailableAt: now.Add(-refreshCooldown)}
	store := &memoryStore{reports: map[Key]Report{key: cached}}
	upstream := errors.New("history unavailable")
	gateway := &historyStub{err: upstream}
	svc := NewService(store, gateway)

	if _, err := svc.Get(t.Context(), testOwner, "owner", "123", true); !errors.Is(err, upstream) {
		t.Fatalf("failed refresh returned %v, want %v", err, upstream)
	}
	if r, err := svc.Get(t.Context(), testOwner, "owner", "123", false); err != nil || r.ComputedAt != cached.ComputedAt ||
		store.writes.Load() != 0 {
		t.Fatalf("failed refresh changed cached report: %+v, %v", r, err)
	}
}

func TestServiceCoalescesConcurrentColdReads(t *testing.T) {
	store := &memoryStore{reports: make(map[Key]Report)}
	gateway := &historyStub{}
	svc := NewService(store, gateway)
	start := make(chan struct{})
	var requests sync.WaitGroup
	for range 20 {
		requests.Go(func() {
			<-start
			if _, err := svc.Get(t.Context(), testOwner, "owner", "123", false); err != nil {
				t.Errorf("read baseline: %v", err)
			}
		})
	}
	close(start)
	requests.Wait()
	if gateway.calls.Load() != 1 || store.writes.Load() != 1 {
		t.Fatal("concurrent reads performed redundant data fetches or writes")
	}
}

func TestBaselineSampleCapsMatchCountAndReportsIncludedDates(t *testing.T) {
	now := time.Now().UTC()
	start := now.Add(-lookback)
	matches := make([]Match, MatchLimit+1)
	for i := range matches {
		matches[i] = Match{ID: fmt.Sprint(i), PlayedAt: now.Add(-time.Duration(i) * time.Hour)}
	}
	report := summarize(matches, start, now)
	if report.Overall.MatchesPlayed != MatchLimit || !report.NewestMatchAt.Equal(now) ||
		!report.OldestMatchAt.Equal(matches[MatchLimit-1].PlayedAt) {
		t.Fatalf("unexpected report sample: %+v", report)
	}

	matches = []Match{
		{ID: "at-cutoff", PlayedAt: start},
		{ID: "too-old", PlayedAt: start.Add(-time.Second)},
	}
	report = summarize(matches, start, now)
	if report.Overall.MatchesPlayed != 1 || !report.NewestMatchAt.Equal(start) || !report.OldestMatchAt.Equal(start) {
		t.Fatalf("unexpected report at the lookback boundary: %+v", report)
	}
}

func TestSummarizeCountsUniqueRecentMatchesAndUsesDecidedMatchesForWinRate(t *testing.T) {
	now := time.Now().UTC()
	start := now.Add(-lookback)
	win := Match{ID: "win", PlayedAt: start, Outcome: Win, Kills: 9, Deaths: 3}
	matches := []Match{
		win,
		{ID: "loss", PlayedAt: now, Outcome: Loss, Kills: 1, Deaths: 7},
		win,
		{ID: "undecided", PlayedAt: now},
		{ID: "old", PlayedAt: start.Add(-time.Second)},
		{ID: "future", PlayedAt: now.Add(time.Second)},
		{PlayedAt: now},
	}
	report := summarize(matches, start, now)
	if report.Overall != (Stats{MatchesPlayed: 3, KD: 1, WinRate: 0.5}) {
		t.Fatalf("unexpected match stats: %+v", report)
	}
}

type gatedHistory struct {
	entered chan struct{}
	release chan struct{}
}

func (history gatedHistory) CrucibleHistory(ctx context.Context, _ Character, _ int) ([]Match, error) {
	select {
	case history.entered <- struct{}{}:
	default:
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-history.release:
		return nil, nil
	}
}

type waitingContext struct {
	context.Context
	waiting chan struct{}
}

func (ctx waitingContext) Done() <-chan struct{} {
	select {
	case ctx.waiting <- struct{}{}:
	default:
	}
	return ctx.Context.Done()
}

func TestServiceCanceledCallerDoesNotFailSharedLoad(t *testing.T) {
	store := &memoryStore{reports: make(map[Key]Report)}
	history := gatedHistory{entered: make(chan struct{}, 1), release: make(chan struct{}, 1)}
	svc := NewService(store, history)
	firstCtx, cancelFirst := context.WithCancel(t.Context())
	defer cancelFirst()
	firstDone := make(chan error, 1)
	go func() {
		_, err := svc.Get(firstCtx, testOwner, "owner", "123", false)
		firstDone <- err
	}()
	select {
	case <-history.entered:
	case <-time.After(time.Second):
		t.Fatal("first caller did not enter shared history load")
	}
	secondDone := make(chan error, 1)
	go func() {
		_, err := svc.Get(t.Context(), testOwner, "owner", "123", false)
		secondDone <- err
	}()
	deadline := time.Now().Add(time.Second)
	for store.reads.Load() < 3 {
		if time.Now().After(deadline) {
			t.Fatal("second caller did not read the cache")
		}
		time.Sleep(time.Millisecond)
	}
	time.Sleep(25 * time.Millisecond)
	cancelFirst()
	<-firstDone
	select {
	case err := <-secondDone:
		t.Fatalf("second caller failed before shared input was released: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(history.release)
	if err := <-secondDone; err != nil {
		t.Fatal(err)
	}
}

type deadlineHistoryStub struct {
	remaining time.Duration
	hasLimit  bool
}

func (s *deadlineHistoryStub) CrucibleHistory(ctx context.Context, _ Character, _ int) ([]Match, error) {
	deadline, ok := ctx.Deadline()
	s.hasLimit = ok
	if ok {
		s.remaining = time.Until(deadline)
	}
	return nil, nil
}

func TestServiceWithLoadTimeout(t *testing.T) {
	store := &memoryStore{reports: make(map[Key]Report)}
	history := &deadlineHistoryStub{}
	const customTimeout = 2 * time.Second
	svc := NewService(store, history, WithLoadTimeout(customTimeout), WithLoadTimeout(0))

	if _, err := svc.Get(t.Context(), testOwner, "owner", "123", false); err != nil {
		t.Fatal(err)
	}
	if !history.hasLimit || history.remaining <= customTimeout-500*time.Millisecond || history.remaining > customTimeout {
		t.Fatalf("expected load deadline near %v, got hasLimit=%t remaining=%v", customTimeout, history.hasLimit, history.remaining)
	}
}
