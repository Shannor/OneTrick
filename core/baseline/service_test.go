package baseline

import (
	"context"
	"errors"
	"fmt"
	"oneTrick/core/domain"
	"reflect"
	"slices"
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

type fakeBaselineGateway struct {
	*historyStub
	weaponCalls atomic.Int32
	weaponErr   error
}

func (g *fakeBaselineGateway) WeaponHistory(context.Context, Character) ([]WeaponHistory, error) {
	g.weaponCalls.Add(1)
	return []WeaponHistory{{Name: "Scout Rifle", Kills: 12, PrecisionRate: 0.5, HasPrecisionRate: true}}, g.weaponErr
}

type historyStub struct {
	matches []Match
	calls   atomic.Int32
}

func (p *historyStub) CrucibleHistory(_ context.Context, _ Character, count int) ([]Match, error) {
	p.calls.Add(1)
	if count != MatchLimit {
		return nil, fmt.Errorf("unexpected history limit %d", count)
	}
	return p.matches, nil
}

var testOwner = domain.User{
	ID: "owner", PrimaryMembershipID: "7378", CharacterIDs: []string{"123"},
	Memberships: []domain.Membership{{ID: "7378", Type: 3}},
}

func TestServiceCachesBaselineAndHonorsExplicitRefresh(t *testing.T) {
	now := time.Date(2026, time.December, 9, 16, 0, 0, 0, time.UTC)
	first := Match{ID: "one", PlayedAt: now.Add(-time.Hour), Outcome: Win, Kills: 10, Deaths: 5, Assists: 2}
	store := &memoryStore{reports: make(map[Key]Report)}
	gateway := &fakeBaselineGateway{historyStub: &historyStub{matches: []Match{first}}}
	svc := NewService(store, gateway, gateway)
	svc.now = func() time.Time { return now }

	firstReport, err := svc.Get(t.Context(), testOwner, "owner", "123", false)
	if err != nil {
		t.Fatal(err)
	}
	if firstReport.Overall.KD != 2 || firstReport.Overall.KDA != 2.2 || firstReport.Overall.WinRate != 1 ||
		!firstReport.RefreshAvailableAt.Equal(now.Add(refreshCooldown)) {
		t.Fatalf("unexpected baseline: %+v", firstReport)
	}

	reads := store.reads.Load()
	cooling, err := svc.Get(t.Context(), testOwner, "owner", "123", true)
	if err != nil || !reflect.DeepEqual(cooling, firstReport) || store.reads.Load() != reads+1 {
		t.Fatalf("refresh during cooldown should use one read of the cached report, got %+v, %v", cooling, err)
	}
	now = now.Add(refreshCooldown)
	cached, err := svc.Get(t.Context(), testOwner, "owner", "123", false)
	if err != nil || !reflect.DeepEqual(cached, firstReport) || gateway.calls.Load() != 1 ||
		gateway.weaponCalls.Load() != 1 || store.writes.Load() != 1 {
		t.Fatalf("repeat access should avoid upstream reads and writes, got %+v, %v", cached, err)
	}
	updated, err := svc.Get(t.Context(), testOwner, "owner", "123", true)
	if err != nil || !updated.ComputedAt.Equal(now) || store.writes.Load() != 2 {
		t.Fatalf("eligible refresh should compute and save again, got %+v, %v", updated, err)
	}
}

func TestServiceValidatesOwnerAndCharacterBeforeReading(t *testing.T) {
	store := &memoryStore{}
	svc := NewService(store, nil, nil)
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
	gateway := &fakeBaselineGateway{historyStub: &historyStub{}, weaponErr: upstream}
	svc := NewService(store, gateway, gateway)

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
	gateway := &fakeBaselineGateway{historyStub: &historyStub{}}
	svc := NewService(store, gateway, gateway)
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
	if gateway.calls.Load() != 1 || gateway.weaponCalls.Load() != 1 || store.writes.Load() != 1 {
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
	report := summarize(matches, nil, start, now)
	if report.Overall.MatchesPlayed != MatchLimit || !report.NewestMatchAt.Equal(now) ||
		!report.OldestMatchAt.Equal(matches[MatchLimit-1].PlayedAt) {
		t.Fatalf("unexpected report sample: %+v", report)
	}

	matches = []Match{
		{ID: "at-cutoff", PlayedAt: start},
		{ID: "too-old", PlayedAt: start.Add(-time.Second)},
	}
	report = summarize(matches, nil, start, now)
	if report.Overall.MatchesPlayed != 1 || !report.NewestMatchAt.Equal(start) || !report.OldestMatchAt.Equal(start) {
		t.Fatalf("unexpected report at the lookback boundary: %+v", report)
	}
}

func TestSummarizeMatchAndWeaponWindow(t *testing.T) {
	now := time.Now().UTC()
	start := now.Add(-lookback)
	wins := Match{PlayedAt: start, MapHash: 10, MapName: "Javelin-4", TeamSize: ThreePlayerTeam, Outcome: Win, Kills: 9, Deaths: 3, Assists: 2}
	loss := Match{PlayedAt: now, MapHash: 20, MapName: "Endless Vale", TeamSize: SixPlayerTeam, Outcome: Loss, Kills: 1, Deaths: 7, Assists: 2}
	var matches []Match
	for i := range 3 {
		wins.ID, loss.ID = fmt.Sprint("win", i), fmt.Sprint("loss", i)
		matches = append(matches, wins, loss)
	}
	matches = append(matches,
		wins,
		Match{ID: "undecided", PlayedAt: now, MapHash: 30},
		Match{ID: "old", PlayedAt: start.Add(-time.Second)},
		Match{ID: "future", PlayedAt: now.Add(time.Second)},
	)
	weapons := []WeaponHistory{
		{Name: "Sidearm", Kills: 20, PrecisionRate: 0.25, HasPrecisionRate: true},
		{Name: "Scout Rifle", Kills: 20, PrecisionRate: 0.75, HasPrecisionRate: true},
	}
	report := summarize(matches, weapons, start, now)
	if report.Overall.MatchesPlayed != 7 || report.Overall.WinRate != 0.5 || report.Overall.KD != 1 ||
		report.ThreeVsThree.Wins != 3 || report.SixVsSix.Losses != 3 || report.OtherMatches != 1 {
		t.Fatalf("unexpected match stats: %+v", report)
	}
	if len(report.StrongestMaps) != 1 || report.StrongestMaps[0].Hash != 10 ||
		len(report.ProblemMaps) != 1 || report.ProblemMaps[0].Hash != 20 {
		t.Fatalf("unexpected maps: strongest=%+v problem=%+v", report.StrongestMaps, report.ProblemMaps)
	}
	if report.TopWeaponTypes[0].Name != "Scout Rifle" || report.TopWeaponTypes[0].KillShare != 0.5 ||
		report.TopWeaponTypes[0].PrecisionRate != 0.75 || report.TopWeaponTypes[1].Name != "Sidearm" ||
		report.TopWeaponTypes[1].PrecisionRate != 0.25 {
		t.Fatalf("unexpected weapon ranks: %+v", report.TopWeaponTypes)
	}
	if len(report.StarterGoals) != 3 || !slices.ContainsFunc(report.StarterGoals, func(g Goal) bool {
		return g.Type == GoalRollingWinRate && g.MapHash == 20
	}) {
		t.Fatalf("unexpected starter goals: %+v", report.StarterGoals)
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
	svc := NewService(store, history, &fakeBaselineGateway{})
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
