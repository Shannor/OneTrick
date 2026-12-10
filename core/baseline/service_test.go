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
	*paginator
	weaponCalls  atomic.Int32
	profileCalls atomic.Int32
	weaponErr    error
	profile      Profile
}

func (g *fakeBaselineGateway) WeaponHistory(context.Context, Character) ([]WeaponHistory, error) {
	g.weaponCalls.Add(1)
	return []WeaponHistory{{Item: Item{Hash: 12, Name: "Scout", WeaponType: "Scout Rifle"}, Kills: 12, PrecisionKills: 6}}, g.weaponErr
}

func (g *fakeBaselineGateway) BaselineProfile(context.Context, Character) (Profile, error) {
	g.profileCalls.Add(1)
	return g.profile, nil
}

type paginator struct {
	pages []HistoryPage
	calls atomic.Int32
}

func (p *paginator) CrucibleHistory(_ context.Context, _ Character, count, page int) (HistoryPage, error) {
	p.calls.Add(1)
	if count != pageSize || page >= len(p.pages) {
		return HistoryPage{}, fmt.Errorf("unexpected page %d with size %d", page, count)
	}
	return p.pages[page], nil
}

var testOwner = domain.User{
	ID: "owner", PrimaryMembershipID: "7378", CharacterIDs: []string{"123"},
	Memberships: []domain.Membership{{ID: "7378", Type: 3}},
}

func TestServiceCachesBaselineAndHonorsExplicitRefresh(t *testing.T) {
	now := time.Date(2026, time.December, 9, 16, 0, 0, 0, time.UTC)
	first := Match{ID: "one", PlayedAt: now.Add(-time.Hour), Outcome: Win, Kills: 10, Deaths: 5, Assists: 2}
	store := &memoryStore{reports: make(map[Key]Report)}
	gateway := &fakeBaselineGateway{paginator: &paginator{pages: []HistoryPage{{Matches: []Match{first}, Count: 1, Oldest: first.PlayedAt}}}}
	svc := NewService(store, gateway, gateway, gateway)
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
		gateway.weaponCalls.Load() != 1 || gateway.profileCalls.Load() != 1 || store.writes.Load() != 1 {
		t.Fatalf("repeat access should avoid upstream reads and writes, got %+v, %v", cached, err)
	}
	updated, err := svc.Get(t.Context(), testOwner, "owner", "123", true)
	if err != nil || !updated.ComputedAt.Equal(now) || store.writes.Load() != 2 {
		t.Fatalf("eligible refresh should compute and save again, got %+v, %v", updated, err)
	}
}

func TestServiceValidatesOwnerAndCharacterBeforeReading(t *testing.T) {
	store := &memoryStore{}
	svc := NewService(store, nil, nil, nil)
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
	gateway := &fakeBaselineGateway{paginator: &paginator{pages: []HistoryPage{{}}}, weaponErr: upstream}
	svc := NewService(store, gateway, gateway, gateway)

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
	gateway := &fakeBaselineGateway{paginator: &paginator{pages: []HistoryPage{{}}}}
	svc := NewService(store, gateway, gateway, gateway)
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
	if gateway.calls.Load() != 1 || gateway.weaponCalls.Load() != 1 || gateway.profileCalls.Load() != 1 || store.writes.Load() != 1 {
		t.Fatal("concurrent reads performed redundant data fetches or writes")
	}
}

func TestHistoryPagesBoundedByCountAndDate(t *testing.T) {
	cutoff := time.Now().UTC().Add(-lookback)
	for _, tc := range []struct {
		name      string
		count     int
		oldest    time.Time
		wantCalls int32
	}{
		{"no history", 0, time.Time{}, 1},
		{"partial page", 249, cutoff.Add(time.Hour), 1},
		{"outside lookback", 250, cutoff.Add(-time.Second), 1},
		{"on cutoff", 250, cutoff, 2},
		{"inside lookback", 250, cutoff.Add(time.Hour), 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			history := &paginator{pages: []HistoryPage{
				{Count: tc.count, Oldest: tc.oldest, Matches: make([]Match, tc.count)},
				{Count: pageSize, Oldest: cutoff, Matches: make([]Match, pageSize+1)},
			}}
			svc := NewService(nil, history, nil, nil)
			matches, err := svc.readMatches(t.Context(), Character{}, cutoff)
			if err != nil || history.calls.Load() != tc.wantCalls || len(matches) > 2*pageSize {
				t.Fatalf("history calls=%d matches=%d err=%v", history.calls.Load(), len(matches), err)
			}
		})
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
		{Item: Item{Hash: 24, WeaponType: "Sidearm"}, Kills: 10, PrecisionKills: 5},
		{Item: Item{Hash: 12, WeaponType: "Sidearm"}, Kills: 10, PrecisionKills: 0},
		{Item: Item{Hash: 30, WeaponType: "Scout Rifle"}, Kills: 20, PrecisionKills: 15},
	}
	report := summarize(matches, weapons, Profile{HasCompRank: true, NextRankPoints: 200}, start, now)
	if report.Overall.MatchesPlayed != 7 || report.Overall.WinRate != 0.5 || report.Overall.KD != 1 ||
		report.ThreeVsThree.Wins != 3 || report.SixVsSix.Losses != 3 || report.OtherMatches != 1 {
		t.Fatalf("unexpected match stats: %+v", report)
	}
	if len(report.StrongestMaps) != 1 || report.StrongestMaps[0].Hash != 10 ||
		len(report.ProblemMaps) != 1 || report.ProblemMaps[0].Hash != 20 {
		t.Fatalf("unexpected maps: strongest=%+v problem=%+v", report.StrongestMaps, report.ProblemMaps)
	}
	if report.TopWeapons[0].Item.Hash != 30 || report.TopWeapons[1].Item.Hash != 12 ||
		report.TopWeapons[0].KillShare != 0.5 || report.TopWeapons[0].PrecisionRate != 0.75 ||
		report.TopWeaponTypes[1].Name != "Sidearm" || report.TopWeaponTypes[1].PrecisionRate != 0.25 {
		t.Fatalf("unexpected weapon ranks: %+v %+v", report.TopWeapons, report.TopWeaponTypes)
	}
	if len(report.StarterGoals) != 4 || !slices.ContainsFunc(report.StarterGoals, func(g Goal) bool {
		return g.Type == GoalRollingWinRate && g.MapHash == 20
	}) {
		t.Fatalf("unexpected starter goals: %+v", report.StarterGoals)
	}
}

func TestRankWeaponsSeparatesFiringRatesWithinAWeaponFamily(t *testing.T) {
	const handCannon = "Hand Cannon"
	_, archetypes := rankWeapons([]WeaponHistory{
		{Item: Item{Hash: 1, WeaponType: handCannon, RoundsPerMinute: 140}, Kills: 50, PrecisionKills: 25},
		{Item: Item{Hash: 2, WeaponType: handCannon, RoundsPerMinute: 120}, Kills: 25, PrecisionKills: 10},
		{Item: Item{Hash: 3, WeaponType: handCannon, RoundsPerMinute: 140}, Kills: 25, PrecisionKills: 15},
	})
	if len(archetypes) != 2 || archetypes[0].RoundsPerMinute != 140 || archetypes[0].Kills != 75 ||
		archetypes[0].PrecisionKills != 40 || archetypes[1].RoundsPerMinute != 120 || archetypes[1].KillShare != 0.25 {
		t.Fatalf("unexpected archetype breakdown: %+v", archetypes)
	}
}
