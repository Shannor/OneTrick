package ticker

import (
	"context"
	"errors"
	"oneTrick/core/domain"
	"oneTrick/core/gamemode"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	clog "github.com/Shannor/canonical-logger"
)

type fakeLiveProfileReader struct {
	mu       sync.Mutex
	calls    atomic.Int32
	byMemID  map[int64]domain.LiveProfile
	fn       func(ctx context.Context, membershipID, membershipType int64) (domain.LiveProfile, error)
}

func (f *fakeLiveProfileReader) GetLiveProfile(ctx context.Context, membershipID, membershipType int64) (domain.LiveProfile, error) {
	f.calls.Add(1)
	if f.fn != nil {
		return f.fn(ctx, membershipID, membershipType)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if prof, ok := f.byMemID[membershipID]; ok {
		return prof, nil
	}
	return domain.LiveProfile{}, errors.New("live profile not configured")
}

func (f *fakeLiveProfileReader) setProfile(membershipID int64, prof domain.LiveProfile) {
	f.mu.Lock()
	if f.byMemID == nil {
		f.byMemID = make(map[int64]domain.LiveProfile)
	}
	f.byMemID[membershipID] = prof
	f.mu.Unlock()
}

func handoverMatchPerf(kills, deaths, assists, standing float64, weaponHash int64) domain.Performance {
	return domain.Performance{
		PlayerStats: domain.PlayerStats{
			Kills:    statVal(kills),
			Deaths:   statVal(deaths),
			Assists:  statVal(assists),
			Standing: statVal(standing),
			Team:     statVal(16),
		},
		HasWeaponStats: true,
		Weapons: map[string]domain.WeaponMetrics{
			"w1": weaponMetrics(weaponHash, kills, "Rose", "/icons/rose.png"),
		},
	}
}

func TestTickWorkflow_SessionHandoverScenarios(t *testing.T) {
	const (
		userID        = "user-handover-1"
		membershipID  = int64(4611686018467000125)
		membershipStr = "4611686018467000125"
		charA         = "char-hunter-a"
		charB         = "char-warlock-b"
		charC         = "char-titan-c"
		roseHash      = int64(882778888)
	)

	type tickStep struct {
		advance           time.Duration
		currentCharID     string
		currentLastPlayed func(startedAt, stepNow time.Time) time.Time
		liveCharacters    []domain.Character
		activitiesByChar  func(startedAt, stepNow time.Time) map[string][]domain.ActivityInfo
		perfsByAct        map[string]map[string]domain.Performance
		check             func(t *testing.T, startedAt, stepNow time.Time, res Result, store *memorySessionStore, agg *fakeSessionAggregateService, users *fakeSessionUserService, checkInChars []string)
	}

	startedByLeader := &domain.AuditField{ID: "user-leader", Username: "FireteamLeader"}

	tests := []struct {
		name            string
		initialUser     domain.User
		initialSessions func(startedAt time.Time) []domain.Session
		seedAggregates  func(startedAt time.Time) []domain.Aggregate
		steps           []tickStep
	}{
		{
			name: "1-match session on A stages B pre-match gear without ghost session then completes S1 and opens S2 on B first PvP match",
			initialUser: domain.User{
				ID:                  userID,
				PrimaryMembershipID: membershipStr,
				DisplayName:         "GuardianOne",
				Memberships:         []domain.Membership{{ID: membershipStr, Type: 3}},
				CharacterIDs:        []string{charA, charB},
				Characters: []domain.Character{
					{ID: charA, Class: "Hunter", Light: 2020},
					{ID: charB, Class: "Warlock", Light: 2018},
				},
			},
			initialSessions: func(startedAt time.Time) []domain.Session {
				return []domain.Session{
					{
						ID:                 "ses-s1",
						UserID:             userID,
						CharacterID:        charA,
						Name:               "Original Hunter Run",
						Status:             domain.SessionStatusPending,
						StartedAt:          startedAt,
						StartedBy:          startedByLeader,
						AggregateIDs:       []string{"agg-a1"},
						LastSeenActivityID: "act-a1",
					},
				}
			},
			seedAggregates: func(startedAt time.Time) []domain.Aggregate {
				return []domain.Aggregate{
					{
						ID:         "agg-a1",
						ActivityID: "act-a1",
						ActivityDetails: domain.ActivityInfo{
							InstanceID:        "act-a1",
							Period:            startedAt.Add(3 * time.Minute),
							Mode:              "Control",
							EstimatedGameMode: "Control",
						},
						CharacterIDs: []string{charA},
						SessionIDs:   []string{"ses-s1"},
						SnapshotLinks: map[string]domain.SnapshotLink{
							charA: {CharacterID: charA, SessionID: "ses-s1", SnapshotID: "snap-" + charA, UserID: userID},
						},
						Performance: map[string]domain.Performance{
							charA: handoverMatchPerf(20, 10, 5, 0, roseHash),
						},
					},
				}
			},
			steps: []tickStep{
				{
					// Step 1: Player switches to Warlock B in Orbit/matchmaking before any match completes on B.
					advance:       10 * time.Minute,
					currentCharID: charB,
					currentLastPlayed: func(startedAt, _ time.Time) time.Time {
						return startedAt.Add(9 * time.Minute)
					},
					activitiesByChar: func(startedAt, _ time.Time) map[string][]domain.ActivityInfo {
						return map[string][]domain.ActivityInfo{
							charA: {{InstanceID: "act-a1", Period: startedAt.Add(3 * time.Minute), Mode: "Control"}},
							charB: nil,
						}
					},
					check: func(t *testing.T, _, stepNow time.Time, res Result, store *memorySessionStore, _ *fakeSessionAggregateService, _ *fakeSessionUserService, checkInChars []string) {
						if !slices.Equal(checkInChars, []string{charB}) {
							t.Fatalf("expected check-in ONLY on staged character %s (skipping inactive %s), got %v", charB, charA, checkInChars)
						}
						if res.LoadoutsSaved != 1 || res.SessionsSkipped != 1 {
							t.Fatalf("unexpected staging tick result: %+v", res)
						}
						if len(store.docs) != 1 {
							t.Fatalf("expected zero ghost sessions while staged (1 session total), got %d", len(store.docs))
						}
						meta, err := store.GetWithMeta(t.Context(), "ses-s1")
						if err != nil {
							t.Fatalf("GetWithMeta(ses-s1): %v", err)
						}
						if !meta.Session.IsPending() {
							t.Fatalf("expected ses-s1 still pending before B completes a match, got %+v", meta.Session)
						}
						if meta.StagedHandover == nil || meta.StagedHandover.CharacterID != charB || meta.StagedHandover.LastSnapshotID != "snap-"+charB || !meta.StagedHandover.DetectedAt.Equal(stepNow) {
							t.Fatalf("unexpected StagedHandover metadata on ses-s1: %+v", meta.StagedHandover)
						}
					},
				},
				{
					// Step 2: Qualifying Crucible match completes on Warlock B (Period after DetectedAt).
					advance:       8 * time.Minute,
					currentCharID: charB,
					currentLastPlayed: func(startedAt, _ time.Time) time.Time {
						return startedAt.Add(9 * time.Minute)
					},
					activitiesByChar: func(startedAt, _ time.Time) map[string][]domain.ActivityInfo {
						return map[string][]domain.ActivityInfo{
							charA: {{InstanceID: "act-a1", Period: startedAt.Add(3 * time.Minute), Mode: "Control"}},
							charB: {{InstanceID: "act-b1", Period: startedAt.Add(12 * time.Minute), Mode: "Control", EstimatedGameMode: "Control"}},
						}
					},
					perfsByAct: map[string]map[string]domain.Performance{
						"act-b1": {charB: handoverMatchPerf(25, 5, 4, 0, roseHash)},
					},
					check: func(t *testing.T, startedAt, _ time.Time, res Result, store *memorySessionStore, agg *fakeSessionAggregateService, _ *fakeSessionUserService, checkInChars []string) {
						if !slices.Equal(checkInChars, []string{charB}) {
							t.Fatalf("expected check-in only on %s, got %v", charB, checkInChars)
						}
						if res.AggregatesAddedTotal != 1 || res.SessionsProcessed != 1 || res.ErrorsTotal != 0 {
							t.Fatalf("unexpected handover commit tick result: %+v", res)
						}
						if len(store.docs) != 2 {
							t.Fatalf("expected completed S1 + new active S2 (2 sessions), got %d", len(store.docs))
						}
						s1Meta, err := store.GetWithMeta(t.Context(), "ses-s1")
						if err != nil {
							t.Fatalf("GetWithMeta(ses-s1): %v", err)
						}
						s1 := s1Meta.Session
						if !s1.IsCompleted() || s1.CompletedBy == nil || s1.CompletedBy.ID != "system" || s1.CompletedBy.Username != "system" {
							t.Fatalf("expected S1 completed by system, got %+v", s1)
						}
						if s1Meta.StagedHandover != nil {
							t.Fatalf("expected S1 StagedHandover cleared on completion, got %+v", s1Meta.StagedHandover)
						}
						if s1.Summary == nil || s1.Summary.TotalMatches != 1 || s1.Summary.Kills != 20 {
							t.Fatalf("expected recomputed summary on completed S1, got %+v", s1.Summary)
						}

						s2Meta, err := store.GetWithMeta(t.Context(), "ses-handover-1")
						if err != nil {
							t.Fatalf("GetWithMeta(ses-handover-1): %v", err)
						}
						s2 := s2Meta.Session
						if !s2.IsPending() || s2.UserID != userID || s2.CharacterID != charB {
							t.Fatalf("expected pending S2 on (%s, %s), got %+v", userID, charB, s2)
						}
						if s2.StartedBy == nil || *s2.StartedBy != *startedByLeader {
							t.Fatalf("expected S2 to inherit StartedBy=%+v, got %+v", startedByLeader, s2.StartedBy)
						}
						if s2.Name == "" || s2.Name == s1.Name {
							t.Fatalf("expected fresh generated session name on S2 distinct from %q, got %q", s1.Name, s2.Name)
						}
						expectedS2Start := startedAt.Add(10 * time.Minute) // min(DetectedAt=T+10m, firstBMatch.Period=T+12m)
						if !s2.StartedAt.Equal(expectedS2Start) {
							t.Fatalf("expected S2.StartedAt=%v, got %v", expectedS2Start, s2.StartedAt)
						}
						if s1.CompletedAt == nil || s1.CompletedAt.After(s2.StartedAt) || s1.CompletedAt.Before(s1.StartedAt) {
							t.Fatalf("expected non-overlapping S1.CompletedAt in [%v, %v], got %v", s1.StartedAt, s2.StartedAt, s1.CompletedAt)
						}
						if len(s2.AggregateIDs) != 1 || s2Meta.LastSnapshotID != "snap-"+charB {
							t.Fatalf("expected B match and pre-match snapshot linked to S2, got aggs=%v lastSnap=%q", s2.AggregateIDs, s2Meta.LastSnapshotID)
						}
						if s2.Summary == nil || s2.Summary.TotalMatches != 1 || s2.Summary.Kills != 25 {
							t.Fatalf("expected computed summary on S2, got %+v", s2.Summary)
						}
						linkedAgg := agg.byActivity["act-b1"]
						if linkedAgg == nil || linkedAgg.SnapshotLinks[charB].SessionID != s2.ID || linkedAgg.SnapshotLinks[charB].SnapshotID != "snap-"+charB {
							t.Fatalf("expected act-b1 linked to S2 and snap-%s, got %+v", charB, linkedAgg)
						}
					},
				},
			},
		},
		{
			name: "0-match wrong-character start self-heals on first B match by deleting S1 and syncing new Guardian roster",
			initialUser: domain.User{
				ID:                  userID,
				PrimaryMembershipID: membershipStr,
				DisplayName:         "GuardianOne",
				Memberships:         []domain.Membership{{ID: membershipStr, Type: 3}},
				CharacterIDs:        []string{charA},
				Characters:          []domain.Character{{ID: charA, Class: "Hunter", Light: 2020}},
			},
			initialSessions: func(startedAt time.Time) []domain.Session {
				return []domain.Session{
					{
						ID:           "ses-wrong-char",
						UserID:       userID,
						CharacterID:  charA,
						Name:         "Accidental Hunter Start",
						Status:       domain.SessionStatusPending,
						StartedAt:    startedAt,
						StartedBy:    startedByLeader,
						AggregateIDs: []string{},
					},
				}
			},
			steps: []tickStep{
				{
					advance:       5 * time.Minute,
					currentCharID: charB,
					currentLastPlayed: func(startedAt, _ time.Time) time.Time {
						return startedAt.Add(time.Minute)
					},
					liveCharacters: []domain.Character{
						{ID: charA, Class: "Hunter", Light: 2020},
						{ID: charB, Class: "Warlock", Light: 2022, EmblemURL: "https://www.bungie.net/warlock.jpg"},
					},
					activitiesByChar: func(startedAt, _ time.Time) map[string][]domain.ActivityInfo {
						return map[string][]domain.ActivityInfo{
							// Match on B launched 2 minutes before S1 started (within 15m grace) and just completed!
							charB: {{InstanceID: "act-b-heal", Period: startedAt.Add(-2 * time.Minute), Mode: "Control", EstimatedGameMode: "Control"}},
						}
					},
					perfsByAct: map[string]map[string]domain.Performance{
						"act-b-heal": {charB: handoverMatchPerf(18, 9, 3, 0, roseHash)},
					},
					check: func(t *testing.T, startedAt, _ time.Time, res Result, store *memorySessionStore, agg *fakeSessionAggregateService, users *fakeSessionUserService, _ []string) {
						if res.AggregatesAddedTotal != 1 || res.ErrorsTotal != 0 {
							t.Fatalf("unexpected self-heal tick result: %+v", res)
						}
						if _, err := store.Get(t.Context(), "ses-wrong-char"); !errors.Is(err, domain.ErrSessionNotFound) {
							t.Fatalf("expected 0-match wrong-character S1 deleted, got err=%v", err)
						}
						if len(store.docs) != 1 {
							t.Fatalf("expected only new S2 remaining, got %d docs", len(store.docs))
						}
						s2, err := store.Get(t.Context(), "ses-handover-1")
						if err != nil {
							t.Fatalf("expected ses-handover-1 created: %v", err)
						}
						// min(DetectedAt=T+5m, firstBMatch.Period=T-2m) == T-2m
						if !s2.StartedAt.Equal(startedAt.Add(-2 * time.Minute)) {
							t.Fatalf("expected S2.StartedAt=min(DetectedAt, firstBMatch.Period)=%v, got %v", startedAt.Add(-2*time.Minute), s2.StartedAt)
						}
						if s2.StartedBy == nil || *s2.StartedBy != *startedByLeader {
							t.Fatalf("expected S2 to inherit StartedBy, got %+v", s2.StartedBy)
						}
						refreshedUser, err := users.GetUser(t.Context(), userID)
						if err != nil || !slices.Equal(refreshedUser.CharacterIDs, []string{charA, charB}) {
							t.Fatalf("expected opportunistic roster sync to persist Warlock %s on User, got %+v err=%v", charB, refreshedUser.CharacterIDs, err)
						}
						linked := agg.byActivity["act-b-heal"]
						if linked == nil || linked.SnapshotLinks[charB].CharacterClass != "Warlock" {
							t.Fatalf("expected newly synced Warlock class stamped onto SnapshotLinkParticipant, got %+v", linked)
						}
					},
				},
			},
		},
		{
			name: "trailing match on A discovered on same tick as B handover match completes S1 instead of deleting it",
			initialUser: domain.User{
				ID:                  userID,
				PrimaryMembershipID: membershipStr,
				DisplayName:         "GuardianOne",
				Memberships:         []domain.Membership{{ID: membershipStr, Type: 3}},
				CharacterIDs:        []string{charA, charB},
				Characters: []domain.Character{
					{ID: charA, Class: "Hunter"},
					{ID: charB, Class: "Warlock"},
				},
			},
			initialSessions: func(startedAt time.Time) []domain.Session {
				return []domain.Session{
					{
						ID:           "ses-trailing-a",
						UserID:       userID,
						CharacterID:  charA,
						Status:       domain.SessionStatusPending,
						StartedAt:    startedAt,
						StartedBy:    startedByLeader,
						AggregateIDs: []string{},
					},
				}
			},
			steps: []tickStep{
				{
					advance:       15 * time.Minute,
					currentCharID: charB,
					currentLastPlayed: func(startedAt, _ time.Time) time.Time {
						return startedAt.Add(8 * time.Minute)
					},
					activitiesByChar: func(startedAt, _ time.Time) map[string][]domain.ActivityInfo {
						return map[string][]domain.ActivityInfo{
							charA: {{InstanceID: "act-a-last", Period: startedAt.Add(2 * time.Minute), Mode: "Control", EstimatedGameMode: "Control"}},
							charB: {{InstanceID: "act-b-first", Period: startedAt.Add(10 * time.Minute), Mode: "Control", EstimatedGameMode: "Control"}},
						}
					},
					perfsByAct: map[string]map[string]domain.Performance{
						"act-a-last":  {charA: handoverMatchPerf(15, 10, 2, 0, roseHash)},
						"act-b-first": {charB: handoverMatchPerf(22, 8, 5, 0, roseHash)},
					},
					check: func(t *testing.T, _, _ time.Time, res Result, store *memorySessionStore, _ *fakeSessionAggregateService, _ *fakeSessionUserService, _ []string) {
						if res.AggregatesAddedTotal != 2 || res.SessionsProcessed != 1 {
							t.Fatalf("expected both trailing A match and first B match linked (2 aggregates, 1 candidate processed), got %+v", res)
						}
						s1, err := store.Get(t.Context(), "ses-trailing-a")
						if err != nil {
							t.Fatalf("expected S1 completed rather than deleted after linking trailing A match: %v", err)
						}
						if !s1.IsCompleted() || len(s1.AggregateIDs) != 1 || s1.CompletedBy == nil || s1.CompletedBy.ID != "system" {
							t.Fatalf("unexpected S1 state after trailing match + handover: %+v", s1)
						}
						s2, err := store.Get(t.Context(), "ses-handover-1")
						if err != nil || !s2.IsPending() || len(s2.AggregateIDs) != 1 {
							t.Fatalf("unexpected S2 state: %+v err=%v", s2, err)
						}
					},
				},
			},
		},
		{
			name: "non-PvP errand A -> B (0 matches) -> A clears StagedHandover and creates zero empty sessions",
			initialUser: domain.User{
				ID:                  userID,
				PrimaryMembershipID: membershipStr,
				DisplayName:         "GuardianOne",
				Memberships:         []domain.Membership{{ID: membershipStr, Type: 3}},
				CharacterIDs:        []string{charA, charB},
				Characters: []domain.Character{
					{ID: charA, Class: "Hunter"},
					{ID: charB, Class: "Warlock"},
				},
			},
			initialSessions: func(startedAt time.Time) []domain.Session {
				return []domain.Session{
					{
						ID:           "ses-tower-hop",
						UserID:       userID,
						CharacterID:  charA,
						Status:       domain.SessionStatusPending,
						StartedAt:    startedAt,
						AggregateIDs: []string{},
					},
				}
			},
			steps: []tickStep{
				{
					// Visit Xur on B (B also has an old match from 40m ago that must NOT trigger handover).
					advance:       10 * time.Minute,
					currentCharID: charB,
					currentLastPlayed: func(startedAt, _ time.Time) time.Time {
						return startedAt.Add(9 * time.Minute)
					},
					activitiesByChar: func(startedAt, _ time.Time) map[string][]domain.ActivityInfo {
						return map[string][]domain.ActivityInfo{
							charB: {{InstanceID: "act-b-ancient", Period: startedAt.Add(-40 * time.Minute), Mode: "Control"}},
						}
					},
					check: func(t *testing.T, _, _ time.Time, _ Result, store *memorySessionStore, _ *fakeSessionAggregateService, _ *fakeSessionUserService, _ []string) {
						meta, err := store.GetWithMeta(t.Context(), "ses-tower-hop")
						if err != nil || meta.StagedHandover == nil || meta.StagedHandover.CharacterID != charB {
							t.Fatalf("expected B staged during errand, got %+v err=%v", meta, err)
						}
						if len(store.docs) != 1 {
							t.Fatalf("expected 1 session during errand, got %d", len(store.docs))
						}
					},
				},
				{
					// Return to A with 0 PvP matches played on B.
					advance:       3 * time.Minute,
					currentCharID: charA,
					currentLastPlayed: func(startedAt, _ time.Time) time.Time {
						return startedAt.Add(12 * time.Minute)
					},
					check: func(t *testing.T, _, _ time.Time, _ Result, store *memorySessionStore, _ *fakeSessionAggregateService, _ *fakeSessionUserService, checkInChars []string) {
						if !slices.Equal(checkInChars, []string{charA}) {
							t.Fatalf("expected check-in resumed on %s after return, got %v", charA, checkInChars)
						}
						meta, err := store.GetWithMeta(t.Context(), "ses-tower-hop")
						if err != nil || !meta.Session.IsPending() || meta.StagedHandover != nil {
							t.Fatalf("expected StagedHandover cleared and S1 still pending, got %+v err=%v", meta, err)
						}
						if len(store.docs) != 1 {
							t.Fatalf("expected zero ghost sessions created, got %d docs", len(store.docs))
						}
					},
				},
			},
		},
		{
			name: "multi-hop A -> B (0 matches) -> C overwrites StagedHandover and hands over directly from A to C",
			initialUser: domain.User{
				ID:                  userID,
				PrimaryMembershipID: membershipStr,
				DisplayName:         "GuardianOne",
				Memberships:         []domain.Membership{{ID: membershipStr, Type: 3}},
				CharacterIDs:        []string{charA, charB, charC},
				Characters: []domain.Character{
					{ID: charA, Class: "Hunter"},
					{ID: charB, Class: "Warlock"},
					{ID: charC, Class: "Titan"},
				},
			},
			initialSessions: func(startedAt time.Time) []domain.Session {
				return []domain.Session{
					{
						ID:           "ses-multihop",
						UserID:       userID,
						CharacterID:  charA,
						Status:       domain.SessionStatusPending,
						StartedAt:    startedAt,
						StartedBy:    startedByLeader,
						AggregateIDs: []string{},
					},
				}
			},
			steps: []tickStep{
				{
					advance:       4 * time.Minute,
					currentCharID: charB,
					currentLastPlayed: func(startedAt, _ time.Time) time.Time {
						return startedAt.Add(3 * time.Minute)
					},
					check: func(t *testing.T, _, _ time.Time, _ Result, store *memorySessionStore, _ *fakeSessionAggregateService, _ *fakeSessionUserService, checkInChars []string) {
						meta, _ := store.GetWithMeta(t.Context(), "ses-multihop")
						if meta.StagedHandover == nil || meta.StagedHandover.CharacterID != charB || !slices.Equal(checkInChars, []string{charB}) {
							t.Fatalf("expected B staged first, got staged=%+v checkIns=%v", meta.StagedHandover, checkInChars)
						}
					},
				},
				{
					advance:       4 * time.Minute,
					currentCharID: charC,
					currentLastPlayed: func(startedAt, _ time.Time) time.Time {
						return startedAt.Add(7 * time.Minute)
					},
					check: func(t *testing.T, _, stepNow time.Time, _ Result, store *memorySessionStore, _ *fakeSessionAggregateService, _ *fakeSessionUserService, checkInChars []string) {
						meta, _ := store.GetWithMeta(t.Context(), "ses-multihop")
						if meta.StagedHandover == nil ||
							meta.StagedHandover.CharacterID != charC ||
							meta.StagedHandover.LastSnapshotID != "snap-"+charC ||
							!meta.StagedHandover.DetectedAt.Equal(stepNow) ||
							!slices.Equal(checkInChars, []string{charC}) {
							t.Fatalf("expected single StagedHandover overwritten for C, got staged=%+v checkIns=%v", meta.StagedHandover, checkInChars)
						}
						if len(store.docs) != 1 {
							t.Fatalf("expected still 1 session before C completes a match, got %d", len(store.docs))
						}
					},
				},
				{
					advance:       8 * time.Minute,
					currentCharID: charC,
					currentLastPlayed: func(startedAt, _ time.Time) time.Time {
						return startedAt.Add(7 * time.Minute)
					},
					activitiesByChar: func(startedAt, _ time.Time) map[string][]domain.ActivityInfo {
						return map[string][]domain.ActivityInfo{
							charC: {{InstanceID: "act-c1", Period: startedAt.Add(10 * time.Minute), Mode: "Control", EstimatedGameMode: "Control"}},
						}
					},
					perfsByAct: map[string]map[string]domain.Performance{
						"act-c1": {charC: handoverMatchPerf(19, 7, 6, 0, roseHash)},
					},
					check: func(t *testing.T, startedAt, _ time.Time, _ Result, store *memorySessionStore, _ *fakeSessionAggregateService, _ *fakeSessionUserService, _ []string) {
						if _, err := store.Get(t.Context(), "ses-multihop"); !errors.Is(err, domain.ErrSessionNotFound) {
							t.Fatalf("expected 0-match A session deleted on A -> C handover, got err=%v", err)
						}
						s2Meta, err := store.GetWithMeta(t.Context(), "ses-handover-1")
						if err != nil || s2Meta.Session.CharacterID != charC || s2Meta.LastSnapshotID != "snap-"+charC {
							t.Fatalf("expected S2 created directly on Titan C with C's snapshot, got %+v err=%v", s2Meta, err)
						}
						// DetectedAt for C was startedAt + 8m (4m + 4m), match period was startedAt + 10m -> min == startedAt + 8m.
						if !s2Meta.Session.StartedAt.Equal(startedAt.Add(8 * time.Minute)) {
							t.Fatalf("expected S2.StartedAt=%v (C's DetectedAt), got %v", startedAt.Add(8*time.Minute), s2Meta.Session.StartedAt)
						}
					},
				},
			},
		},
		{
			name: "offline B timestamp at or before S1.StartedAt does not stage handover and checks in A normally",
			initialUser: domain.User{
				ID:                  userID,
				PrimaryMembershipID: membershipStr,
				DisplayName:         "GuardianOne",
				Memberships:         []domain.Membership{{ID: membershipStr, Type: 3}},
				CharacterIDs:        []string{charA, charB},
				Characters: []domain.Character{
					{ID: charA, Class: "Hunter"},
					{ID: charB, Class: "Warlock"},
				},
			},
			initialSessions: func(startedAt time.Time) []domain.Session {
				return []domain.Session{
					{
						ID:           "ses-offline-b",
						UserID:       userID,
						CharacterID:  charA,
						Status:       domain.SessionStatusPending,
						StartedAt:    startedAt,
						AggregateIDs: []string{},
					},
				}
			},
			steps: []tickStep{
				{
					advance:       3 * time.Minute,
					currentCharID: charB,
					currentLastPlayed: func(startedAt, _ time.Time) time.Time {
						return startedAt // <= S1.StartedAt
					},
					check: func(t *testing.T, _, _ time.Time, res Result, store *memorySessionStore, _ *fakeSessionAggregateService, _ *fakeSessionUserService, checkInChars []string) {
						if !slices.Equal(checkInChars, []string{charA}) {
							t.Fatalf("expected normal check-in on %s when B.dateLastPlayed <= StartedAt, got %v", charA, checkInChars)
						}
						meta, err := store.GetWithMeta(t.Context(), "ses-offline-b")
						if err != nil || meta.StagedHandover != nil || meta.LastSnapshotID != "snap-"+charA || res.LoadoutsSaved != 1 {
							t.Fatalf("expected no StagedHandover and normal A snapshot metadata, got meta=%+v res=%+v err=%v", meta, res, err)
						}
					},
				},
			},
		},
		{
			name: "handover is skipped and StagedHandover cleared whenever User already has Active Session on destination B",
			initialUser: domain.User{
				ID:                  userID,
				PrimaryMembershipID: membershipStr,
				DisplayName:         "GuardianOne",
				Memberships:         []domain.Membership{{ID: membershipStr, Type: 3}},
				CharacterIDs:        []string{charA, charB},
				Characters: []domain.Character{
					{ID: charA, Class: "Hunter"},
					{ID: charB, Class: "Warlock"},
				},
			},
			initialSessions: func(startedAt time.Time) []domain.Session {
				return []domain.Session{
					{
						ID:           "ses-a-open",
						UserID:       userID,
						CharacterID:  charA,
						Status:       domain.SessionStatusPending,
						StartedAt:    startedAt,
						AggregateIDs: []string{},
					},
					{
						ID:           "ses-b-already-open",
						UserID:       userID,
						CharacterID:  charB,
						Status:       domain.SessionStatusPending,
						StartedAt:    startedAt.Add(time.Minute),
						AggregateIDs: []string{},
					},
				}
			},
			steps: []tickStep{
				{
					advance:       6 * time.Minute,
					currentCharID: charB,
					currentLastPlayed: func(startedAt, _ time.Time) time.Time {
						return startedAt.Add(5 * time.Minute)
					},
					activitiesByChar: func(startedAt, _ time.Time) map[string][]domain.ActivityInfo {
						return map[string][]domain.ActivityInfo{
							charB: {{InstanceID: "act-b-existing", Period: startedAt.Add(3 * time.Minute), Mode: "Control", EstimatedGameMode: "Control"}},
						}
					},
					perfsByAct: map[string]map[string]domain.Performance{
						"act-b-existing": {charB: handoverMatchPerf(16, 8, 4, 0, roseHash)},
					},
					check: func(t *testing.T, _, _ time.Time, _ Result, store *memorySessionStore, _ *fakeSessionAggregateService, _ *fakeSessionUserService, checkInChars []string) {
						if !slices.Equal(checkInChars, []string{charB}) {
							t.Fatalf("expected only active B session to check in B's gear (skipping inactive A), got %v", checkInChars)
						}
						if len(store.docs) != 2 {
							t.Fatalf("expected no third duplicate session created on B, got %d docs", len(store.docs))
						}
						aMeta, err := store.GetWithMeta(t.Context(), "ses-a-open")
						if err != nil || !aMeta.Session.IsPending() || aMeta.StagedHandover != nil {
							t.Fatalf("expected ses-a-open untouched with nil StagedHandover, got %+v err=%v", aMeta, err)
						}
						bSes, err := store.Get(t.Context(), "ses-b-already-open")
						if err != nil || len(bSes.AggregateIDs) != 1 {
							t.Fatalf("expected existing ses-b-already-open to ingest B's match, got %+v err=%v", bSes, err)
						}
					},
				},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				startedAt := time.Now().UTC()
				store := newMemorySessionStore()
				for _, ses := range tc.initialSessions(startedAt) {
					cp := ses
					store.docs[cp.ID] = &cp
				}
				if tc.name == "handover is skipped and StagedHandover cleared whenever User already has Active Session on destination B" {
					// Pre-seed a stale StagedHandover slot on ses-a-open to prove it gets cleared.
					_ = store.SetStagedHandover(t.Context(), "ses-a-open", &domain.StagedHandover{
						CharacterID: charB,
						DetectedAt:  startedAt.Add(2 * time.Minute),
					})
				}

				aggSvc := newFakeSessionAggregateService()
				if tc.seedAggregates != nil {
					for _, agg := range tc.seedAggregates(startedAt) {
						aggSvc.seed(agg)
					}
				}

				uCopy := tc.initialUser
				userSvc := &fakeSessionUserService{u: &uCopy}
				d2Svc := &fakeSessionD2Service{}
				liveReader := &fakeLiveProfileReader{}

				var (
					checkInMu    sync.Mutex
					checkInChars []string
				)
				snapSvc := &fakeSessionSnapshotService{
					checkInFn: func(_ string, _ string, characterID string, opts domain.SessionCheckInOptions) (domain.SessionCheckInResult, error) {
						if opts.LiveProfile == nil {
							return domain.SessionCheckInResult{}, errors.New("expected preloaded LiveProfile on tick check-in")
						}
						checkInMu.Lock()
						checkInChars = append(checkInChars, characterID)
						checkInMu.Unlock()

						hash := "hash-" + characterID
						now := time.Now()
						if opts.LastSnapshotID != "" && opts.LastSnapshotHash == hash && opts.HeartbeatInterval > 0 && now.Sub(opts.LastSnapshotRecordedAt) < opts.HeartbeatInterval {
							return domain.SessionCheckInResult{
								SnapshotID:      opts.LastSnapshotID,
								SnapshotHash:    hash,
								HistoryRecorded: false,
								RecordedAt:      opts.LastSnapshotRecordedAt,
							}, nil
						}
						return domain.SessionCheckInResult{
							SnapshotID:      "snap-" + characterID,
							SnapshotHash:    hash,
							HistoryRecorded: true,
							RecordedAt:      now,
						}, nil
					},
				}

				svc := &service{
					store:            store,
					aggregateService: aggSvc,
					userService:      userSvc,
					activityHistory:  d2Svc,
					performances:     d2Svc,
					snapshotService:  snapSvc,
					liveProfiles:     liveReader,
				}

				for _, step := range tc.steps {
					if step.advance > 0 {
						time.Sleep(step.advance)
					}
					stepNow := time.Now().UTC()
					checkInMu.Lock()
					checkInChars = nil
					checkInMu.Unlock()

					chars := step.liveCharacters
					if len(chars) == 0 {
						curUser, _ := userSvc.GetUser(t.Context(), userID)
						chars = curUser.Characters
					}
					liveReader.setProfile(membershipID, domain.LiveProfile{
						CurrentCharacterID:         step.currentCharID,
						CurrentCharacterLastPlayed: step.currentLastPlayed(startedAt, stepNow),
						Characters:                 chars,
						MintedAt:                   new(stepNow),
						ObservedAt:                 stepNow,
					})

					if step.activitiesByChar != nil {
						d2Svc.activitiesByChr = step.activitiesByChar(startedAt, stepNow)
					} else {
						d2Svc.activitiesByChr = nil
					}
					d2Svc.perfsByAct = step.perfsByAct

					res, err := svc.Run(clog.NewContext(t.Context()), Options{MaxConcurrency: 1})
					if err != nil {
						t.Fatalf("svc.Run failed at %v: %v", stepNow, err)
					}
					step.check(t, startedAt, stepNow, res, store, aggSvc, userSvc, checkInChars)
				}
			})
		})
	}
}

func TestTickWorkflow_PerUserLiveProfileSingleflightAndHeartbeatThrottling(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const (
			userID        = "user-sf-1"
			membershipID  = int64(4611686018467999001)
			membershipStr = "4611686018467999001"
			charA         = "char-sf-a"
			charB         = "char-sf-b"
			charC         = "char-sf-c"
		)

		startedAt := time.Now().UTC()
		store := newMemorySessionStore()
		// Two concurrent active sessions belonging to the SAME User (e.g. manually started on A and C),
		// while the User switched to B. Both workers run concurrently and must deduplicate GetLiveProfile.
		store.docs["ses-1"] = &domain.Session{
			ID:           "ses-1",
			UserID:       userID,
			CharacterID:  charA,
			Status:       domain.SessionStatusPending,
			StartedAt:    startedAt,
			AggregateIDs: []string{},
		}
		store.docs["ses-2"] = &domain.Session{
			ID:           "ses-2",
			UserID:       userID,
			CharacterID:  charC,
			Status:       domain.SessionStatusPending,
			StartedAt:    startedAt,
			AggregateIDs: []string{},
		}

		userSvc := &fakeSessionUserService{
			u: &domain.User{
				ID:                  userID,
				PrimaryMembershipID: membershipStr,
				DisplayName:         "SingleflightGuardian",
				Memberships:         []domain.Membership{{ID: membershipStr, Type: 3}},
				CharacterIDs:        []string{charA, charB, charC},
				Characters: []domain.Character{
					{ID: charA, Class: "Hunter"},
					{ID: charB, Class: "Warlock"},
					{ID: charC, Class: "Titan"},
				},
			},
		}

		time.Sleep(2 * time.Minute)
		var profileCalls atomic.Int32
		liveReader := &fakeLiveProfileReader{
			fn: func(_ context.Context, _ int64, _ int64) (domain.LiveProfile, error) {
				profileCalls.Add(1)
				// Yield inside synctest bubble so concurrent worker goroutine joins singleflight.
				time.Sleep(25 * time.Millisecond)
				now := time.Now().UTC()
				return domain.LiveProfile{
					CurrentCharacterID:         charB,
					CurrentCharacterLastPlayed: startedAt.Add(time.Minute),
					MintedAt:                   &now,
					ObservedAt:                 now,
				}, nil
			},
		}

		snapSvc := &fakeSessionSnapshotService{
			checkInFn: func(_ string, _ string, characterID string, opts domain.SessionCheckInOptions) (domain.SessionCheckInResult, error) {
				if characterID != charB {
					return domain.SessionCheckInResult{}, errors.New("unexpected check-in on inactive character " + characterID)
				}
				hash := "hash-" + characterID
				now := time.Now()
				if opts.LastSnapshotID != "" && opts.LastSnapshotHash == hash && opts.HeartbeatInterval > 0 && now.Sub(opts.LastSnapshotRecordedAt) < opts.HeartbeatInterval {
					return domain.SessionCheckInResult{
						SnapshotID:      opts.LastSnapshotID,
						SnapshotHash:    hash,
						HistoryRecorded: false,
						RecordedAt:      opts.LastSnapshotRecordedAt,
					}, nil
				}
				return domain.SessionCheckInResult{
					SnapshotID:      "snap-" + characterID,
					SnapshotHash:    hash,
					HistoryRecorded: true,
					RecordedAt:      now,
				}, nil
			},
		}

		svc := &service{
			store:            store,
			aggregateService: newFakeSessionAggregateService(),
			userService:      userSvc,
			activityHistory:  &fakeSessionD2Service{},
			performances:     &fakeSessionD2Service{},
			snapshotService:  snapSvc,
			liveProfiles:     liveReader,
		}

		res1, err := svc.Run(clog.NewContext(t.Context()), Options{MaxConcurrency: 4})
		if err != nil {
			t.Fatalf("first tick failed: %v", err)
		}
		if profileCalls.Load() != 1 {
			t.Fatalf("expected singleflight to deduplicate GetLiveProfile to 1 call for 2 concurrent sessions of same User, got %d", profileCalls.Load())
		}
		if res1.LoadoutsSaved != 2 {
			t.Fatalf("expected initial staging to record staged snapshot on both open sessions, got %+v", res1)
		}

		// Second tick 1 minute later (within snapshotHeartbeatPeriod) must throttle B's check-in
		// and still make only 1 GetLiveProfile call for the User.
		time.Sleep(time.Minute)
		writesBefore := store.writes.Load()
		res2, err := svc.Run(clog.NewContext(t.Context()), Options{MaxConcurrency: 4})
		if err != nil {
			t.Fatalf("second tick failed: %v", err)
		}
		if profileCalls.Load() != 2 {
			t.Fatalf("expected 1 GetLiveProfile call on second tick (total 2), got %d", profileCalls.Load())
		}
		if res2.LoadoutsSaved != 0 {
			t.Fatalf("expected 0 loadouts saved within heartbeat window, got %+v", res2)
		}
		if store.writes.Load() != writesBefore {
			t.Fatalf("expected 0 redundant staged-handover session writes while throttled, got %d new writes", store.writes.Load()-writesBefore)
		}
	})
}

func TestTickWorkflow_HandoverInterruptedRetryResumesTargetSession(t *testing.T) {
	const (
		userID        = "user-retry-1"
		membershipID  = int64(4611686018467999101)
		membershipStr = "4611686018467999101"
		charA         = "char-retry-a"
		charB         = "char-retry-b"
		roseHash      = int64(882778888)
	)

	newBaseUser := func() *domain.User {
		return &domain.User{
			ID:                  userID,
			PrimaryMembershipID: membershipStr,
			DisplayName:         "RetryGuardian",
			Memberships:         []domain.Membership{{ID: membershipStr, Type: 3}},
			CharacterIDs:        []string{charA, charB},
			Characters: []domain.Character{
				{ID: charA, Class: "Hunter"},
				{ID: charB, Class: "Warlock"},
			},
		}
	}

	t.Run("per-activity link failure after S2 creation keeps S1 alive and resumes TargetSessionID on retry", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			startedAt := time.Now().UTC()
			store := newMemorySessionStore()
			store.docs["ses-s1"] = &domain.Session{
				ID:           "ses-s1",
				UserID:       userID,
				CharacterID:  charA,
				Status:       domain.SessionStatusPending,
				StartedAt:    startedAt,
				AggregateIDs: []string{"agg-a1"},
			}
			aggSvc := newFakeSessionAggregateService()
			aggSvc.seed(domain.Aggregate{
				ID:         "agg-a1",
				ActivityID: "act-a1",
				ActivityDetails: domain.ActivityInfo{
					InstanceID: "act-a1",
					Period:     startedAt.Add(2 * time.Minute),
					Mode:       "Control",
				},
				CharacterIDs:  []string{charA},
				SessionIDs:    []string{"ses-s1"},
				SnapshotLinks: map[string]domain.SnapshotLink{charA: {CharacterID: charA, SessionID: "ses-s1"}},
				Performance:   map[string]domain.Performance{charA: handoverMatchPerf(15, 8, 4, 0, roseHash)},
			})
			store.docs["ses-s1"].LastSeenActivityID = "act-a1"

			time.Sleep(10 * time.Minute)
			now := time.Now().UTC()
			liveReader := &fakeLiveProfileReader{}
			liveReader.setProfile(membershipID, domain.LiveProfile{
				CurrentCharacterID:         charB,
				CurrentCharacterLastPlayed: startedAt.Add(6 * time.Minute),
				MintedAt:                   &now,
				ObservedAt:                 now,
			})

			d2Svc := &fakeSessionD2Service{
				activitiesByChr: map[string][]domain.ActivityInfo{
					charA: {{InstanceID: "act-a1", Period: startedAt.Add(2 * time.Minute), Mode: "Control"}},
					charB: {{InstanceID: "act-b1", Period: startedAt.Add(8 * time.Minute), Mode: "Control", EstimatedGameMode: "Control"}},
				},
				perfsByAct: map[string]map[string]domain.Performance{
					"act-b1": {charB: handoverMatchPerf(20, 6, 3, 0, roseHash)},
				},
			}

			failBestFit := true
			snapSvc := &fakeSessionSnapshotService{
				findBestFitFn: func(_, characterID string, _ time.Time, _ map[string]domain.WeaponMetrics) (*domain.CharacterSnapshot, domain.SnapshotLink, error) {
					if characterID == charB && failBestFit {
						return nil, domain.SnapshotLink{}, errors.New("transient snapshot lookup timeout")
					}
					return nil, domain.SnapshotLink{CharacterID: characterID, SnapshotID: "snap-" + characterID}, nil
				},
			}

			svc := &service{
				store:            store,
				aggregateService: aggSvc,
				userService:      &fakeSessionUserService{u: newBaseUser()},
				activityHistory:  d2Svc,
				performances:     d2Svc,
				snapshotService:  snapSvc,
				liveProfiles:     liveReader,
			}

			// Tick 1 creates S2, fails linking act-b1, and must NOT finalize S1 while S2 has 0 matches.
			_, _ = svc.Run(clog.NewContext(t.Context()), Options{MaxConcurrency: 1})

			s1Meta, err := store.GetWithMeta(t.Context(), "ses-s1")
			if err != nil {
				t.Fatalf("expected ses-s1 preserved when S2 linked 0 matches, got err=%v", err)
			}
			if !s1Meta.Session.IsPending() {
				t.Fatalf("expected ses-s1 still pending after failed B link, got %+v", s1Meta.Session)
			}
			if s1Meta.StagedHandover == nil || s1Meta.StagedHandover.TargetSessionID == "" {
				t.Fatalf("expected TargetSessionID persisted on ses-s1, got %+v", s1Meta.StagedHandover)
			}
			targetID := s1Meta.StagedHandover.TargetSessionID

			// Tick 2 succeeds linking act-b1, resumes TargetSessionID, and completes S1.
			failBestFit = false
			time.Sleep(time.Minute)
			res2, err := svc.Run(clog.NewContext(t.Context()), Options{MaxConcurrency: 2})
			if err != nil {
				t.Fatalf("retry tick failed: %v", err)
			}
			if res2.ErrorsTotal != 0 {
				t.Fatalf("expected 0 errors on retry tick, got %+v", res2)
			}

			s1After, err := store.GetWithMeta(t.Context(), "ses-s1")
			if err != nil || !s1After.Session.IsCompleted() || s1After.StagedHandover != nil {
				t.Fatalf("expected ses-s1 completed with StagedHandover cleared after retry, got %+v err=%v", s1After, err)
			}
			s2After, err := store.Get(t.Context(), targetID)
			if err != nil || !s2After.IsPending() || len(s2After.AggregateIDs) != 1 {
				t.Fatalf("expected resumed S2 (%s) pending with 1 linked match, got %+v err=%v", targetID, s2After, err)
			}
			if len(store.docs) != 2 {
				t.Fatalf("expected exactly 2 sessions (completed S1 + resumed S2), got %d", len(store.docs))
			}
		})
	})

	t.Run("FinalizeHandoverSource failure after S2 links match resumes and finalizes 0-match S1 on next tick", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			startedAt := time.Now().UTC()
			store := newMemorySessionStore()
			store.docs["ses-zero"] = &domain.Session{
				ID:           "ses-zero",
				UserID:       userID,
				CharacterID:  charA,
				Status:       domain.SessionStatusPending,
				StartedAt:    startedAt,
				AggregateIDs: []string{},
			}
			store.finalizeWriteErr = errors.New("transient firestore commit failure")

			time.Sleep(10 * time.Minute)
			now := time.Now().UTC()
			liveReader := &fakeLiveProfileReader{}
			liveReader.setProfile(membershipID, domain.LiveProfile{
				CurrentCharacterID:         charB,
				CurrentCharacterLastPlayed: startedAt.Add(5 * time.Minute),
				MintedAt:                   &now,
				ObservedAt:                 now,
			})
			d2Svc := &fakeSessionD2Service{
				activitiesByChr: map[string][]domain.ActivityInfo{
					charA: nil,
					charB: {{InstanceID: "act-b1", Period: startedAt.Add(7 * time.Minute), Mode: "Control", EstimatedGameMode: "Control"}},
				},
				perfsByAct: map[string]map[string]domain.Performance{
					"act-b1": {charB: handoverMatchPerf(18, 9, 2, 0, roseHash)},
				},
			}

			svc := &service{
				store:            store,
				aggregateService: newFakeSessionAggregateService(),
				userService:      &fakeSessionUserService{u: newBaseUser()},
				activityHistory:  d2Svc,
				performances:     d2Svc,
				snapshotService:  &fakeSessionSnapshotService{},
				liveProfiles:     liveReader,
			}

			_, _ = svc.Run(clog.NewContext(t.Context()), Options{MaxConcurrency: 1})

			s1Meta, err := store.GetWithMeta(t.Context(), "ses-zero")
			if err != nil || s1Meta.StagedHandover == nil || s1Meta.StagedHandover.TargetSessionID == "" {
				t.Fatalf("expected ses-zero still present with TargetSessionID after FinalizeHandoverSource error, got %+v err=%v", s1Meta, err)
			}
			targetID := s1Meta.StagedHandover.TargetSessionID
			s2Mid, err := store.Get(t.Context(), targetID)
			if err != nil || len(s2Mid.AggregateIDs) != 1 {
				t.Fatalf("expected S2 already linked with 1 match before retry, got %+v err=%v", s2Mid, err)
			}

			// Clear error; even if player returned to A before Tick 2, S1 must finalize and delete itself rather than leaving two active sessions.
			store.finalizeWriteErr = nil
			time.Sleep(time.Minute)
			now2 := time.Now().UTC()
			liveReader.setProfile(membershipID, domain.LiveProfile{
				CurrentCharacterID:         charA,
				CurrentCharacterLastPlayed: now2,
				MintedAt:                   &now2,
				ObservedAt:                 now2,
			})

			res2, err := svc.Run(clog.NewContext(t.Context()), Options{MaxConcurrency: 2})
			if err != nil || res2.ErrorsTotal != 0 {
				t.Fatalf("retry tick failed: res=%+v err=%v", res2, err)
			}
			if _, err := store.Get(t.Context(), "ses-zero"); !errors.Is(err, domain.ErrSessionNotFound) {
				t.Fatalf("expected 0-match ses-zero deleted on resumed handover finalization, got err=%v", err)
			}
			s2Final, err := store.Get(t.Context(), targetID)
			if err != nil || !s2Final.IsPending() || len(s2Final.AggregateIDs) != 1 {
				t.Fatalf("expected S2 active with 1 match, got %+v err=%v", s2Final, err)
			}
		})
	})
}

func TestTickWorkflow_HandoverConcurrentUserStopPreservesManualCompletion(t *testing.T) {
	const (
		userID        = "user-stop-race"
		membershipID  = int64(4611686018467999202)
		membershipStr = "4611686018467999202"
		charA         = "char-stop-a"
		charB         = "char-stop-b"
		roseHash      = int64(882778888)
	)

	newHarness := func(startedAt time.Time) (*memorySessionStore, *service) {
		store := newMemorySessionStore()
		store.docs["ses-s1"] = &domain.Session{
			ID:                 "ses-s1",
			UserID:             userID,
			CharacterID:        charA,
			Status:             domain.SessionStatusPending,
			StartedAt:          startedAt,
			AggregateIDs:       []string{"agg-a1"},
			LastSeenActivityID: "act-a1",
		}
		aggSvc := newFakeSessionAggregateService()
		aggSvc.seed(domain.Aggregate{
			ID:         "agg-a1",
			ActivityID: "act-a1",
			ActivityDetails: domain.ActivityInfo{
				InstanceID: "act-a1",
				Period:     startedAt.Add(2 * time.Minute),
				Mode:       "Control",
			},
			CharacterIDs:  []string{charA},
			SessionIDs:    []string{"ses-s1"},
			SnapshotLinks: map[string]domain.SnapshotLink{charA: {CharacterID: charA, SessionID: "ses-s1"}},
			Performance:   map[string]domain.Performance{charA: handoverMatchPerf(12, 6, 3, 0, roseHash)},
		})

		now := startedAt.Add(10 * time.Minute)
		liveReader := &fakeLiveProfileReader{}
		liveReader.setProfile(membershipID, domain.LiveProfile{
			CurrentCharacterID:         charB,
			CurrentCharacterLastPlayed: startedAt.Add(6 * time.Minute),
			MintedAt:                   &now,
			ObservedAt:                 now,
		})
		d2Svc := &fakeSessionD2Service{
			activitiesByChr: map[string][]domain.ActivityInfo{
				charA: {{InstanceID: "act-a1", Period: startedAt.Add(2 * time.Minute), Mode: "Control"}},
				charB: {{InstanceID: "act-b1", Period: startedAt.Add(8 * time.Minute), Mode: "Control", EstimatedGameMode: "Control"}},
			},
			perfsByAct: map[string]map[string]domain.Performance{
				"act-b1": {charB: handoverMatchPerf(22, 7, 5, 0, roseHash)},
			},
		}
		userSvc := &fakeSessionUserService{
			u: &domain.User{
				ID:                  userID,
				PrimaryMembershipID: membershipStr,
				DisplayName:         "ManualStopper",
				Memberships:         []domain.Membership{{ID: membershipStr, Type: 3}},
				CharacterIDs:        []string{charA, charB},
				Characters:          []domain.Character{{ID: charA, Class: "Hunter"}, {ID: charB, Class: "Warlock"}},
			},
		}
		return store, &service{
			store:            store,
			aggregateService: aggSvc,
			userService:      userSvc,
			activityHistory:  d2Svc,
			performances:     d2Svc,
			snapshotService:  &fakeSessionSnapshotService{},
			liveProfiles:     liveReader,
		}
	}

	t.Run("user stops S1 before PrepareHandoverTarget prevents creating S2", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			startedAt := time.Now().UTC()
			time.Sleep(10 * time.Minute)
			store, svc := newHarness(startedAt)
			userStopAt := startedAt.Add(9 * time.Minute)
			var stopOnce sync.Once
			store.beforeCreateHandover = func(sourceSessionID string) {
				stopOnce.Do(func() {
					_ = store.EndSession(
						t.Context(),
						sourceSessionID,
						domain.AuditField{ID: userID, Username: "ManualStopper"},
						userStopAt,
						&domain.SessionSummary{TotalMatches: 1, Wins: 1},
					)
				})
			}

			res, err := svc.Run(clog.NewContext(t.Context()), Options{MaxConcurrency: 1})
			if err != nil || res.ErrorsTotal != 0 {
				t.Fatalf("unexpected tick error: res=%+v err=%v", res, err)
			}
			if len(store.docs) != 1 {
				t.Fatalf("expected no handover session S2 created after user stopped S1, got %d docs", len(store.docs))
			}
			s1, err := store.GetWithMeta(t.Context(), "ses-s1")
			if err != nil || s1.Session.CompletedBy == nil || s1.Session.CompletedBy.ID != userID || !s1.Session.CompletedAt.Equal(userStopAt) || s1.StagedHandover != nil {
				t.Fatalf("expected user completion preserved and StagedHandover cleared, got %+v err=%v", s1, err)
			}
		})
	})

	t.Run("user stops S1 before FinalizeHandoverSource preserves user CompletedBy and CompletedAt", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			startedAt := time.Now().UTC()
			time.Sleep(10 * time.Minute)
			store, svc := newHarness(startedAt)
			userStopAt := startedAt.Add(9 * time.Minute)
			var stopOnce sync.Once
			store.beforeFinalizeWrite = func(sourceSessionID string) {
				stopOnce.Do(func() {
					_ = store.EndSession(
						t.Context(),
						sourceSessionID,
						domain.AuditField{ID: userID, Username: "ManualStopper"},
						userStopAt,
						&domain.SessionSummary{TotalMatches: 1, Wins: 1},
					)
				})
			}

			res, err := svc.Run(clog.NewContext(t.Context()), Options{MaxConcurrency: 1})
			if err != nil || res.ErrorsTotal != 0 {
				t.Fatalf("unexpected tick error: res=%+v err=%v", res, err)
			}
			s1, err := store.GetWithMeta(t.Context(), "ses-s1")
			if err != nil || s1.Session.CompletedBy == nil || s1.Session.CompletedBy.ID != userID || !s1.Session.CompletedAt.Equal(userStopAt) {
				t.Fatalf("expected user CompletedBy/CompletedAt preserved over system handover, got %+v err=%v", s1, err)
			}
		})
	})
}

func TestTickWorkflow_HandoverDefersWhileSourceHasUnlinkedTrailingMatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const (
			userID        = "user-trailing-a"
			membershipID  = int64(4611686018467999303)
			membershipStr = "4611686018467999303"
			charA         = "char-trail-a"
			charB         = "char-trail-b"
			roseHash      = int64(882778888)
		)

		startedAt := time.Now().UTC()
		store := newMemorySessionStore()
		// 0-match S1 on A: if handover did NOT defer for act-a1's missing PGCR, S1 would be deleted as a 0-match start!
		store.docs["ses-s1"] = &domain.Session{
			ID:           "ses-s1",
			UserID:       userID,
			CharacterID:  charA,
			Status:       domain.SessionStatusPending,
			StartedAt:    startedAt,
			AggregateIDs: []string{},
		}

		time.Sleep(12 * time.Minute)
		now := time.Now().UTC()
		liveReader := &fakeLiveProfileReader{}
		liveReader.setProfile(membershipID, domain.LiveProfile{
			CurrentCharacterID:         charB,
			CurrentCharacterLastPlayed: startedAt.Add(7 * time.Minute),
			MintedAt:                   &now,
			ObservedAt:                 now,
		})

		d2Svc := &fakeSessionD2Service{
			activitiesByChr: map[string][]domain.ActivityInfo{
				charA: {{InstanceID: "act-a1", Period: startedAt.Add(3 * time.Minute), Mode: "Control", EstimatedGameMode: "Control"}},
				charB: {{InstanceID: "act-b1", Period: startedAt.Add(9 * time.Minute), Mode: "Control", EstimatedGameMode: "Control"}},
			},
			// Tick 1: act-b1 PGCR is ready, but trailing act-a1 PGCR has NOT indexed charA yet!
			perfsByAct: map[string]map[string]domain.Performance{
				"act-a1": {},
				"act-b1": {charB: handoverMatchPerf(21, 8, 4, 0, roseHash)},
			},
		}

		svc := &service{
			store:            store,
			aggregateService: newFakeSessionAggregateService(),
			userService: &fakeSessionUserService{
				u: &domain.User{
					ID:                  userID,
					PrimaryMembershipID: membershipStr,
					DisplayName:         "TrailingPGCRGuardian",
					Memberships:         []domain.Membership{{ID: membershipStr, Type: 3}},
					CharacterIDs:        []string{charA, charB},
					Characters:          []domain.Character{{ID: charA, Class: "Hunter"}, {ID: charB, Class: "Warlock"}},
				},
			},
			activityHistory: d2Svc,
			performances:    d2Svc,
			snapshotService: &fakeSessionSnapshotService{},
			liveProfiles:    liveReader,
		}

		res1, err := svc.Run(clog.NewContext(t.Context()), Options{MaxConcurrency: 1})
		if err != nil {
			t.Fatalf("tick 1 failed: %v", err)
		}
		if len(store.docs) != 1 {
			t.Fatalf("expected handover deferred while act-a1 PGCR is pending (1 session), got %d (res=%+v)", len(store.docs), res1)
		}
		s1Mid, err := store.GetWithMeta(t.Context(), "ses-s1")
		if err != nil || !s1Mid.Session.IsPending() || s1Mid.StagedHandover == nil || s1Mid.StagedHandover.CharacterID != charB {
			t.Fatalf("expected ses-s1 still pending with StagedHandover(%s), got %+v err=%v", charB, s1Mid, err)
		}

		// Tick 2: act-a1 PGCR arrives -> S1 links act-a1, completes with 1 match (NOT deleted!), and hands over to S2 on B.
		d2Svc.perfsByAct["act-a1"] = map[string]domain.Performance{
			charA: handoverMatchPerf(16, 10, 5, 0, roseHash),
		}
		time.Sleep(time.Minute)
		res2, err := svc.Run(clog.NewContext(t.Context()), Options{MaxConcurrency: 1})
		if err != nil || res2.ErrorsTotal != 0 {
			t.Fatalf("tick 2 failed: res=%+v err=%v", res2, err)
		}
		if len(store.docs) != 2 {
			t.Fatalf("expected completed S1 + new S2 on tick 2, got %d sessions", len(store.docs))
		}
		s1Final, err := store.GetWithMeta(t.Context(), "ses-s1")
		if err != nil || !s1Final.Session.IsCompleted() || len(s1Final.Session.AggregateIDs) != 1 {
			t.Fatalf("expected ses-s1 completed with trailing act-a1 linked, got %+v err=%v", s1Final, err)
		}
	})
}

func TestTickWorkflow_HandoverPollsPriorStagedCharacterBeforeClearingOrSwitching(t *testing.T) {
	const (
		userID        = "user-hop-1"
		membershipID  = int64(4611686018467999404)
		membershipStr = "4611686018467999404"
		charA         = "char-hop-a"
		charB         = "char-hop-b"
		charC         = "char-hop-c"
		roseHash      = int64(882778888)
	)

	newUser := func() *domain.User {
		return &domain.User{
			ID:                  userID,
			PrimaryMembershipID: membershipStr,
			DisplayName:         "HopGuardian",
			Memberships:         []domain.Membership{{ID: membershipStr, Type: 3}},
			CharacterIDs:        []string{charA, charB, charC},
			Characters: []domain.Character{
				{ID: charA, Class: "Hunter"},
				{ID: charB, Class: "Warlock"},
				{ID: charC, Class: "Titan"},
			},
		}
	}

	t.Run("match finished on staged B followed by return to A between ticks still commits B handover", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			startedAt := time.Now().UTC()
			store := newMemorySessionStore()
			store.docs["ses-s1"] = &domain.Session{
				ID:                 "ses-s1",
				UserID:             userID,
				CharacterID:        charA,
				Status:             domain.SessionStatusPending,
				StartedAt:          startedAt,
				AggregateIDs:       []string{"agg-a1"},
				LastSeenActivityID: "act-a1",
			}
			_ = store.SetStagedHandover(t.Context(), "ses-s1", &domain.StagedHandover{
				CharacterID:            charB,
				DetectedAt:             startedAt.Add(5 * time.Minute),
				LastSnapshotID:         "snap-" + charB,
				LastSnapshotHash:       "hash-" + charB,
				LastSnapshotRecordedAt: startedAt.Add(5 * time.Minute),
			})
			aggSvc := newFakeSessionAggregateService()
			aggSvc.seed(domain.Aggregate{
				ID:         "agg-a1",
				ActivityID: "act-a1",
				ActivityDetails: domain.ActivityInfo{
					InstanceID: "act-a1",
					Period:     startedAt.Add(2 * time.Minute),
					Mode:       "Control",
				},
				CharacterIDs:  []string{charA},
				SessionIDs:    []string{"ses-s1"},
				SnapshotLinks: map[string]domain.SnapshotLink{charA: {CharacterID: charA, SessionID: "ses-s1"}},
				Performance:   map[string]domain.Performance{charA: handoverMatchPerf(14, 7, 2, 0, roseHash)},
			})

			// Player played act-b1 at t+8m and switched back to A at t+11m before the tick ran at t+12m.
			time.Sleep(12 * time.Minute)
			now := time.Now().UTC()
			liveReader := &fakeLiveProfileReader{}
			liveReader.setProfile(membershipID, domain.LiveProfile{
				CurrentCharacterID:         charA,
				CurrentCharacterLastPlayed: startedAt.Add(11 * time.Minute),
				MintedAt:                   &now,
				ObservedAt:                 now,
			})
			d2Svc := &fakeSessionD2Service{
				activitiesByChr: map[string][]domain.ActivityInfo{
					charA: {{InstanceID: "act-a1", Period: startedAt.Add(2 * time.Minute), Mode: "Control"}},
					charB: {{InstanceID: "act-b1", Period: startedAt.Add(8 * time.Minute), Mode: "Control", EstimatedGameMode: "Control"}},
				},
				perfsByAct: map[string]map[string]domain.Performance{
					"act-b1": {charB: handoverMatchPerf(24, 6, 4, 0, roseHash)},
				},
			}

			svc := &service{
				store:            store,
				aggregateService: aggSvc,
				userService:      &fakeSessionUserService{u: newUser()},
				activityHistory:  d2Svc,
				performances:     d2Svc,
				snapshotService:  &fakeSessionSnapshotService{},
				liveProfiles:     liveReader,
			}

			res, err := svc.Run(clog.NewContext(t.Context()), Options{MaxConcurrency: 1})
			if err != nil || res.ErrorsTotal != 0 {
				t.Fatalf("tick failed: res=%+v err=%v", res, err)
			}
			s1, err := store.GetWithMeta(t.Context(), "ses-s1")
			if err != nil || !s1.Session.IsCompleted() {
				t.Fatalf("expected ses-s1 completed via B handover even though player returned to A, got %+v err=%v", s1, err)
			}
			var s2 *domain.Session
			for id, doc := range store.docs {
				if id != "ses-s1" {
					cp := cloneSession(doc)
					s2 = &cp
				}
			}
			if s2 == nil || s2.CharacterID != charB || len(s2.AggregateIDs) != 1 {
				t.Fatalf("expected handover session S2 on %s with 1 linked match, got %+v", charB, s2)
			}
		})
	})

	t.Run("delayed PGCR on staged B while player is back on A preserves StagedHandover until PGCR arrives", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			startedAt := time.Now().UTC()
			store := newMemorySessionStore()
			store.docs["ses-s1"] = &domain.Session{
				ID:           "ses-s1",
				UserID:       userID,
				CharacterID:  charA,
				Status:       domain.SessionStatusPending,
				StartedAt:    startedAt,
				AggregateIDs: []string{},
			}
			_ = store.SetStagedHandover(t.Context(), "ses-s1", &domain.StagedHandover{
				CharacterID: charB,
				DetectedAt:  startedAt.Add(4 * time.Minute),
			})

			time.Sleep(10 * time.Minute)
			now := time.Now().UTC()
			liveReader := &fakeLiveProfileReader{}
			liveReader.setProfile(membershipID, domain.LiveProfile{
				CurrentCharacterID:         charA,
				CurrentCharacterLastPlayed: startedAt.Add(9 * time.Minute),
				MintedAt:                   &now,
				ObservedAt:                 now,
			})
			d2Svc := &fakeSessionD2Service{
				activitiesByChr: map[string][]domain.ActivityInfo{
					charA: nil,
					charB: {{InstanceID: "act-b1", Period: startedAt.Add(7 * time.Minute), Mode: "Control", EstimatedGameMode: "Control"}},
				},
				perfsByAct: map[string]map[string]domain.Performance{
					"act-b1": {},
				},
			}

			svc := &service{
				store:            store,
				aggregateService: newFakeSessionAggregateService(),
				userService:      &fakeSessionUserService{u: newUser()},
				activityHistory:  d2Svc,
				performances:     d2Svc,
				snapshotService:  &fakeSessionSnapshotService{},
				liveProfiles:     liveReader,
			}

			if _, err := svc.Run(clog.NewContext(t.Context()), Options{MaxConcurrency: 1}); err != nil {
				t.Fatalf("tick 1 failed: %v", err)
			}
			s1Mid, err := store.GetWithMeta(t.Context(), "ses-s1")
			if err != nil || s1Mid.StagedHandover == nil || s1Mid.StagedHandover.CharacterID != charB {
				t.Fatalf("expected StagedHandover(%s) preserved while act-b1 PGCR is unindexed, got %+v err=%v", charB, s1Mid, err)
			}

			d2Svc.perfsByAct["act-b1"] = map[string]domain.Performance{
				charB: handoverMatchPerf(19, 8, 3, 0, roseHash),
			}
			time.Sleep(time.Minute)
			if _, err := svc.Run(clog.NewContext(t.Context()), Options{MaxConcurrency: 1}); err != nil {
				t.Fatalf("tick 2 failed: %v", err)
			}
			if _, err := store.Get(t.Context(), "ses-s1"); !errors.Is(err, domain.ErrSessionNotFound) {
				t.Fatalf("expected 0-match ses-s1 deleted once act-b1 PGCR arrived, got err=%v", err)
			}
			if len(store.docs) != 1 {
				t.Fatalf("expected 1 active session on B, got %d", len(store.docs))
			}
		})
	})

	t.Run("match finished on staged B followed by hop to C commits B handover rather than overwriting with C", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			startedAt := time.Now().UTC()
			store := newMemorySessionStore()
			store.docs["ses-s1"] = &domain.Session{
				ID:           "ses-s1",
				UserID:       userID,
				CharacterID:  charA,
				Status:       domain.SessionStatusPending,
				StartedAt:    startedAt,
				AggregateIDs: []string{},
			}
			_ = store.SetStagedHandover(t.Context(), "ses-s1", &domain.StagedHandover{
				CharacterID: charB,
				DetectedAt:  startedAt.Add(4 * time.Minute),
			})

			time.Sleep(12 * time.Minute)
			now := time.Now().UTC()
			liveReader := &fakeLiveProfileReader{}
			liveReader.setProfile(membershipID, domain.LiveProfile{
				CurrentCharacterID:         charC,
				CurrentCharacterLastPlayed: startedAt.Add(11 * time.Minute),
				MintedAt:                   &now,
				ObservedAt:                 now,
			})
			d2Svc := &fakeSessionD2Service{
				activitiesByChr: map[string][]domain.ActivityInfo{
					charA: nil,
					charB: {{InstanceID: "act-b1", Period: startedAt.Add(7 * time.Minute), Mode: "Control", EstimatedGameMode: "Control"}},
					charC: nil,
				},
				perfsByAct: map[string]map[string]domain.Performance{
					"act-b1": {charB: handoverMatchPerf(23, 5, 6, 0, roseHash)},
				},
			}

			svc := &service{
				store:            store,
				aggregateService: newFakeSessionAggregateService(),
				userService:      &fakeSessionUserService{u: newUser()},
				activityHistory:  d2Svc,
				performances:     d2Svc,
				snapshotService:  &fakeSessionSnapshotService{},
				liveProfiles:     liveReader,
			}

			res, err := svc.Run(clog.NewContext(t.Context()), Options{MaxConcurrency: 1})
			if err != nil || res.ErrorsTotal != 0 {
				t.Fatalf("tick failed: res=%+v err=%v", res, err)
			}
			if _, err := store.Get(t.Context(), "ses-s1"); !errors.Is(err, domain.ErrSessionNotFound) {
				t.Fatalf("expected 0-match ses-s1 deleted on handover to B, got err=%v", err)
			}
			var remaining domain.Session
			for _, doc := range store.docs {
				remaining = cloneSession(doc)
			}
			if remaining.CharacterID != charB || len(remaining.AggregateIDs) != 1 {
				t.Fatalf("expected handover session created on %s with act-b1, got %+v", charB, remaining)
			}
		})
	})

	t.Run("0 matches on staged B followed by hop to C with match transitions stage to C and commits C handover", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			startedAt := time.Now().UTC()
			store := newMemorySessionStore()
			store.docs["ses-s1"] = &domain.Session{
				ID:           "ses-s1",
				UserID:       userID,
				CharacterID:  charA,
				Status:       domain.SessionStatusPending,
				StartedAt:    startedAt,
				AggregateIDs: []string{},
			}
			_ = store.SetStagedHandover(t.Context(), "ses-s1", &domain.StagedHandover{
				CharacterID: charB,
				DetectedAt:  startedAt.Add(3 * time.Minute),
			})

			time.Sleep(12 * time.Minute)
			now := time.Now().UTC()
			liveReader := &fakeLiveProfileReader{}
			liveReader.setProfile(membershipID, domain.LiveProfile{
				CurrentCharacterID:         charC,
				CurrentCharacterLastPlayed: startedAt.Add(8 * time.Minute),
				MintedAt:                   &now,
				ObservedAt:                 now,
			})
			d2Svc := &fakeSessionD2Service{
				activitiesByChr: map[string][]domain.ActivityInfo{
					charA: nil,
					charB: nil,
					charC: {{InstanceID: "act-c1", Period: startedAt.Add(10 * time.Minute), Mode: "Control", EstimatedGameMode: "Control"}},
				},
				perfsByAct: map[string]map[string]domain.Performance{
					"act-c1": {charC: handoverMatchPerf(20, 10, 4, 0, roseHash)},
				},
			}

			svc := &service{
				store:            store,
				aggregateService: newFakeSessionAggregateService(),
				userService:      &fakeSessionUserService{u: newUser()},
				activityHistory:  d2Svc,
				performances:     d2Svc,
				snapshotService:  &fakeSessionSnapshotService{},
				liveProfiles:     liveReader,
			}

			res, err := svc.Run(clog.NewContext(t.Context()), Options{MaxConcurrency: 1})
			if err != nil || res.ErrorsTotal != 0 {
				t.Fatalf("tick failed: res=%+v err=%v", res, err)
			}
			if _, err := store.Get(t.Context(), "ses-s1"); !errors.Is(err, domain.ErrSessionNotFound) {
				t.Fatalf("expected 0-match ses-s1 deleted on handover to C, got err=%v", err)
			}
			var remaining domain.Session
			for _, doc := range store.docs {
				remaining = cloneSession(doc)
			}
			if remaining.CharacterID != charC || len(remaining.AggregateIDs) != 1 {
				t.Fatalf("expected handover session created on %s with act-c1, got %+v", charC, remaining)
			}
			metaC, err := store.GetWithMeta(t.Context(), remaining.ID)
			if err != nil || metaC.LastSnapshotID != "snap-"+charC {
				t.Fatalf("expected C handover session seeded with C check-in snapshot, got %+v err=%v", metaC, err)
			}
		})
	})
}

func TestTickWorkflow_PGCRSingleflightCoalescedUncoveredCharacterRefetches(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const (
			activityID = "act-shared-pgcr"
			charX      = "char-initial-x"
			charB      = "char-discovered-b"
			roseHash   = int64(882778888)
		)

		var fetchCount atomic.Int32
		firstCallEntered := make(chan struct{})
		releaseFirstCall := make(chan struct{})

		d2Svc := &fakeSessionD2Service{
			getPerformancesFn: func(_ context.Context, actID string, characterIDs []string) (map[string]domain.Performance, error) {
				callNum := fetchCount.Add(1)
				if callNum == 1 {
					close(firstCallEntered)
					<-releaseFirstCall
				}
				all := map[string]domain.Performance{
					charX: handoverMatchPerf(15, 5, 2, 0, roseHash),
					charB: handoverMatchPerf(22, 8, 3, 0, roseHash),
				}
				out := make(map[string]domain.Performance, len(characterIDs))
				for _, id := range characterIDs {
					if perf, ok := all[id]; ok {
						out[id] = perf
					}
				}
				if actID != activityID {
					return nil, errors.New("unexpected activity id " + actID)
				}
				return out, nil
			},
		}

		wf := NewTickWorkflow(
			newMemorySessionStore(),
			nil,
			newFakeSessionAggregateService(),
			newFakeSessionAggregateService(),
			&fakeSessionUserService{},
			d2Svc,
			d2Svc,
			&fakeSessionSnapshotService{},
			nil,
			nil,
			nil,
			nil,
			nil,
			nil,
		)
		runner := newTickRunner(wf, Options{})
		runner.trackCharacterIDs(charX)

		tickCtx := clog.NewContext(t.Context())
		var (
			wg       sync.WaitGroup
			perfsX   map[string]domain.Performance
			perfsB   map[string]domain.Performance
			errX     error
			errB     error
			bWaiting atomic.Bool
		)

		wg.Go(func() {
			perfsX, errX = runner.getPerformances(tickCtx, activityID, charX)
		})

		<-firstCallEntered
		runner.trackCharacterIDs(charB)

		wg.Go(func() {
			bWaiting.Store(true)
			perfsB, errB = runner.getPerformances(tickCtx, activityID, charB)
		})

		// Wait inside synctest bubble until Caller 2 parks on pgcrFlight.Do before releasing Caller 1.
		synctest.Wait()
		if !bWaiting.Load() {
			t.Fatal("expected second caller to be in flight")
		}
		close(releaseFirstCall)
		wg.Wait()

		if errX != nil || errB != nil {
			t.Fatalf("unexpected getPerformances errors: errX=%v errB=%v", errX, errB)
		}
		if _, ok := perfsX[charX]; !ok {
			t.Fatalf("expected charX in perfsX, got %+v", perfsX)
		}
		if _, ok := perfsB[charB]; !ok {
			t.Fatalf("expected coalesced uncovered charB caller to refetch and return charB performance, got %+v", perfsB)
		}
		if fetchCount.Load() != 2 {
			t.Fatalf("expected 2 PGCR fetches (initial charX + follow-up covering charB), got %d", fetchCount.Load())
		}
		if runner.pgcrCacheHits.Load() != 0 {
			t.Fatalf("expected 0 false cache hits when both callers triggered fetches, got %d", runner.pgcrCacheHits.Load())
		}
	})
}

func TestTickWorkflow_HandoverClampsCompletionToSourceLastMatchPeriod(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const (
			userID        = "user-clamp-1"
			membershipID  = int64(4611686018467999505)
			membershipStr = "4611686018467999505"
			charA         = "char-clamp-a"
			charB         = "char-clamp-b"
			roseHash      = int64(882778888)
		)

		startedAt := time.Now().UTC()
		detectedAt := startedAt.Add(5 * time.Minute)
		trailingAPeriod := startedAt.Add(12 * time.Minute)
		firstBPeriod := startedAt.Add(18 * time.Minute)

		store := newMemorySessionStore()
		store.docs["ses-s1"] = &domain.Session{
			ID:           "ses-s1",
			UserID:       userID,
			CharacterID:  charA,
			Status:       domain.SessionStatusPending,
			StartedAt:    startedAt,
			AggregateIDs: []string{},
		}
		// B was staged at t+5m, then between ticks player dipped back to A for a match at t+12m, then played B at t+18m.
		_ = store.SetStagedHandover(t.Context(), "ses-s1", &domain.StagedHandover{
			CharacterID: charB,
			DetectedAt:  detectedAt,
		})

		time.Sleep(20 * time.Minute)
		now := time.Now().UTC()
		liveReader := &fakeLiveProfileReader{}
		liveReader.setProfile(membershipID, domain.LiveProfile{
			CurrentCharacterID:         charB,
			CurrentCharacterLastPlayed: startedAt.Add(15 * time.Minute),
			MintedAt:                   &now,
			ObservedAt:                 now,
		})
		d2Svc := &fakeSessionD2Service{
			activitiesByChr: map[string][]domain.ActivityInfo{
				charA: {{InstanceID: "act-a2", Period: trailingAPeriod, Mode: "Control", EstimatedGameMode: "Control"}},
				charB: {{InstanceID: "act-b1", Period: firstBPeriod, Mode: "Control", EstimatedGameMode: "Control"}},
			},
			perfsByAct: map[string]map[string]domain.Performance{
				"act-a2": {charA: handoverMatchPerf(18, 9, 3, 0, roseHash)},
				"act-b1": {charB: handoverMatchPerf(24, 6, 4, 0, roseHash)},
			},
		}

		svc := &service{
			store:            store,
			aggregateService: newFakeSessionAggregateService(),
			userService: &fakeSessionUserService{
				u: &domain.User{
					ID:                  userID,
					PrimaryMembershipID: membershipStr,
					DisplayName:         "ClampGuardian",
					Memberships:         []domain.Membership{{ID: membershipStr, Type: 3}},
					CharacterIDs:        []string{charA, charB},
					Characters:          []domain.Character{{ID: charA, Class: "Hunter"}, {ID: charB, Class: "Warlock"}},
				},
			},
			activityHistory: d2Svc,
			performances:    d2Svc,
			snapshotService: &fakeSessionSnapshotService{},
			liveProfiles:    liveReader,
		}

		res, err := svc.Run(clog.NewContext(t.Context()), Options{MaxConcurrency: 1})
		if err != nil || res.ErrorsTotal != 0 {
			t.Fatalf("tick failed: res=%+v err=%v", res, err)
		}

		s1, err := store.Get(t.Context(), "ses-s1")
		if err != nil || !s1.IsCompleted() || s1.CompletedAt == nil {
			t.Fatalf("expected ses-s1 completed, got %+v err=%v", s1, err)
		}
		if s1.CompletedAt.Before(trailingAPeriod) || !s1.IncludesActivityAt(trailingAPeriod) {
			t.Fatalf("expected S1.CompletedAt (%v) >= trailingAPeriod (%v) so S1 includes its trailing match", *s1.CompletedAt, trailingAPeriod)
		}

		var s2 domain.Session
		for id, doc := range store.docs {
			if id != "ses-s1" {
				s2 = cloneSession(doc)
			}
		}
		if s2.ID == "" || s2.StartedAt.Before(*s1.CompletedAt) || s2.StartedAt.After(firstBPeriod) {
			t.Fatalf("expected S2.StartedAt (%v) in [%v, %v]", s2.StartedAt, *s1.CompletedAt, firstBPeriod)
		}
	})
}

func TestTickWorkflow_SessionHandoverCompetitiveStitching(t *testing.T) {
	const (
		userID        = "user-comp-handover-1"
		membershipID  = int64(4611686018467000126)
		membershipStr = "4611686018467000126"
		charA         = "char-hunter-a"
		charB         = "char-warlock-b"
		charC         = "char-titan-c"
		roseHash      = int64(882778888)
	)

	newUser := func() *domain.User {
		return &domain.User{
			ID:                  userID,
			PrimaryMembershipID: membershipStr,
			DisplayName:         "CompGuardian",
			Memberships:         []domain.Membership{{ID: membershipStr, Type: 3}},
			CharacterIDs:        []string{charA, charB, charC},
			Characters: []domain.Character{
				{ID: charA, Class: "Hunter", Light: 2020},
				{ID: charB, Class: "Warlock", Light: 2018},
				{ID: charC, Class: "Titan", Light: 2019},
			},
		}
	}

	seedAggA := func(startedAt time.Time) domain.Aggregate {
		return domain.Aggregate{
			ID:         "agg-a1",
			ActivityID: "act-a1",
			ActivityDetails: domain.ActivityInfo{
				InstanceID:        "act-a1",
				Period:            startedAt.Add(3 * time.Minute),
				Mode:              "Competitive",
				EstimatedGameMode: gamemode.Competitive,
			},
			CharacterIDs: []string{charA},
			SessionIDs:   []string{"ses-s1"},
			SnapshotLinks: map[string]domain.SnapshotLink{
				charA: {CharacterID: charA, SessionID: "ses-s1", SnapshotID: "snap-" + charA, UserID: userID},
			},
			Performance: map[string]domain.Performance{
				charA: handoverMatchPerf(20, 10, 5, 0, roseHash),
			},
		}
	}

	singleTargetSession := func(t *testing.T, store *memorySessionStore, excludeID string) domain.Session {
		t.Helper()
		var matches []domain.Session
		for id, doc := range store.docs {
			if id != excludeID {
				matches = append(matches, cloneSession(doc))
			}
		}
		if len(matches) != 1 {
			t.Fatalf("expected 1 target session besides %s, got %d (%+v)", excludeID, len(matches), matches)
		}
		return matches[0]
	}

	t.Run("comp-tracked S1 with matches captures CompRankAtSwap once, finalizes S1 without live call, and seeds S2", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			startedAt := time.Now().UTC()
			store := newMemorySessionStore()
			store.docs["ses-s1"] = &domain.Session{
				ID:                 "ses-s1",
				UserID:             userID,
				CharacterID:        charA,
				Status:             domain.SessionStatusPending,
				StartedAt:          startedAt,
				AggregateIDs:       []string{"agg-a1"},
				LastSeenActivityID: "act-a1",
				CompTracking: &domain.CompTracking{
					Enabled: true,
					Start:   &domain.CompRankSnapshot{Points: 3000, DivisionName: "Gold I"},
				},
			}
			aggSvc := newFakeSessionAggregateService()
			aggSvc.seed(seedAggA(startedAt))

			liveReader := &fakeLiveProfileReader{}
			var currentRank atomic.Int32
			currentRank.Store(3100)
			d2Svc := &fakeSessionD2Service{
				getCompRankFn: func(_ context.Context, _ int64, _ int64, _ string) (*domain.CompRankSnapshot, error) {
					pts := int(currentRank.Load())
					return &domain.CompRankSnapshot{Points: pts, DivisionName: "Gold II"}, nil
				},
				activitiesByChr: map[string][]domain.ActivityInfo{
					charA: {{InstanceID: "act-a1", Period: startedAt.Add(3 * time.Minute), Mode: "Competitive", EstimatedGameMode: gamemode.Competitive}},
				},
			}
			svc := &service{
				store:            store,
				aggregateService: aggSvc,
				userService:      &fakeSessionUserService{u: newUser()},
				activityHistory:  d2Svc,
				performances:     d2Svc,
				snapshotService:  &fakeSessionSnapshotService{},
				compRanks:        d2Svc,
				liveProfiles:     liveReader,
			}

			// Tick 1: switch to B in Orbit -> captures CompRankAtSwap = 3100.
			time.Sleep(10 * time.Minute)
			now1 := time.Now().UTC()
			liveReader.setProfile(membershipID, domain.LiveProfile{
				CurrentCharacterID:         charB,
				CurrentCharacterLastPlayed: startedAt.Add(9 * time.Minute),
				MintedAt:                   &now1,
				ObservedAt:                 now1,
			})
			res1, err := svc.Run(clog.NewContext(t.Context()), Options{MaxConcurrency: 1})
			if err != nil || res1.ErrorsTotal != 0 {
				t.Fatalf("tick 1 failed: res=%+v err=%v", res1, err)
			}
			meta1, err := store.GetWithMeta(t.Context(), "ses-s1")
			if err != nil || meta1.StagedHandover == nil || meta1.StagedHandover.CompRankAtSwap == nil || meta1.StagedHandover.CompRankAtSwap.Points != 3100 {
				t.Fatalf("expected CompRankAtSwap=3100 staged on ses-s1, got %+v err=%v", meta1.StagedHandover, err)
			}
			if d2Svc.calls.Load() != 1 {
				t.Fatalf("expected 1 GetCompetitiveRank call on tick 1, got %d", d2Svc.calls.Load())
			}

			// Tick 2: still on B with no match -> must NOT re-fetch GetCompetitiveRank even if account rank changed.
			currentRank.Store(3120)
			time.Sleep(2 * time.Minute)
			now2 := time.Now().UTC()
			liveReader.setProfile(membershipID, domain.LiveProfile{
				CurrentCharacterID:         charB,
				CurrentCharacterLastPlayed: now2.Add(-30 * time.Second),
				MintedAt:                   &now2,
				ObservedAt:                 now2,
			})
			res2, err := svc.Run(clog.NewContext(t.Context()), Options{MaxConcurrency: 1})
			if err != nil || res2.ErrorsTotal != 0 {
				t.Fatalf("tick 2 failed: res=%+v err=%v", res2, err)
			}
			if d2Svc.calls.Load() != 1 {
				t.Fatalf("expected CompRankAtSwap captured once per staged character (1 call), got %d", d2Svc.calls.Load())
			}

			// Tick 3: B finishes a Competitive match moving account rank to 3140.
			// S1 must finalize directly from CompRankAtSwap=3100 (+100) with zero live finalization call,
			// and S2 must start enabled with Start=3100.
			currentRank.Store(3140)
			time.Sleep(6 * time.Minute)
			now3 := time.Now().UTC()
			bPeriod := now3.Add(-time.Minute)
			liveReader.setProfile(membershipID, domain.LiveProfile{
				CurrentCharacterID:         charB,
				CurrentCharacterLastPlayed: bPeriod,
				MintedAt:                   &now3,
				ObservedAt:                 now3,
			})
			d2Svc.activitiesByChr[charB] = []domain.ActivityInfo{
				{InstanceID: "act-b1", Period: bPeriod, Mode: "Competitive", EstimatedGameMode: gamemode.Competitive},
			}
			d2Svc.perfsByAct = map[string]map[string]domain.Performance{
				"act-b1": {charB: handoverMatchPerf(22, 8, 4, 0, roseHash)},
			}

			res3, err := svc.Run(clog.NewContext(t.Context()), Options{MaxConcurrency: 1})
			if err != nil || res3.ErrorsTotal != 0 {
				t.Fatalf("tick 3 failed: res=%+v err=%v", res3, err)
			}
			if res3.CompFinalizedCount != 0 || d2Svc.calls.Load() != 1 {
				t.Fatalf("expected no live comp finalization when CompRankAtSwap was captured, got finalized=%d rankCalls=%d", res3.CompFinalizedCount, d2Svc.calls.Load())
			}

			s1, err := store.Get(t.Context(), "ses-s1")
			if err != nil || !s1.IsCompleted() || s1.CompTracking == nil || s1.CompTracking.End == nil {
				t.Fatalf("expected completed ses-s1 with comp end, got %+v err=%v", s1, err)
			}
			if s1.CompTracking.End.Points != 3100 || s1.CompTracking.PointDelta == nil || *s1.CompTracking.PointDelta != 100 {
				t.Fatalf("expected S1 End=3100 PointDelta=+100, got end=%+v delta=%v", s1.CompTracking.End, s1.CompTracking.PointDelta)
			}

			s2 := singleTargetSession(t, store, "ses-s1")
			if !s2.TracksComp() || s2.CompTracking.Start == nil || s2.CompTracking.Start.Points != 3100 {
				t.Fatalf("expected S2 enabled with Start=3100, got %+v", s2.CompTracking)
			}
			if s2.CompTracking.AutoTriggered {
				t.Fatalf("expected S2 AutoTriggered=false when inherited from S1, got %+v", s2.CompTracking)
			}
		})
	})

	t.Run("A -> B -> C refreshes CompRankAtSwap and A -> B -> A clears it", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			startedAt := time.Now().UTC()
			store := newMemorySessionStore()
			store.docs["ses-s1"] = &domain.Session{
				ID:           "ses-s1",
				UserID:       userID,
				CharacterID:  charA,
				Status:       domain.SessionStatusPending,
				StartedAt:    startedAt,
				AggregateIDs: []string{"agg-a1"},
				CompTracking: &domain.CompTracking{
					Enabled: true,
					Start:   &domain.CompRankSnapshot{Points: 3000},
				},
			}
			aggSvc := newFakeSessionAggregateService()
			aggSvc.seed(seedAggA(startedAt))

			liveReader := &fakeLiveProfileReader{}
			var currentRank atomic.Int32
			currentRank.Store(3010)
			d2Svc := &fakeSessionD2Service{
				getCompRankFn: func(_ context.Context, _ int64, _ int64, _ string) (*domain.CompRankSnapshot, error) {
					return &domain.CompRankSnapshot{Points: int(currentRank.Load())}, nil
				},
				activitiesByChr: map[string][]domain.ActivityInfo{},
			}
			svc := &service{
				store:            store,
				aggregateService: aggSvc,
				userService:      &fakeSessionUserService{u: newUser()},
				activityHistory:  d2Svc,
				performances:     d2Svc,
				snapshotService:  &fakeSessionSnapshotService{},
				compRanks:        d2Svc,
				liveProfiles:     liveReader,
			}

			// Stage B -> 3010.
			time.Sleep(5 * time.Minute)
			now1 := time.Now().UTC()
			liveReader.setProfile(membershipID, domain.LiveProfile{
				CurrentCharacterID:         charB,
				CurrentCharacterLastPlayed: now1.Add(-time.Minute),
				MintedAt:                   &now1,
				ObservedAt:                 now1,
			})
			if _, err := svc.Run(clog.NewContext(t.Context()), Options{MaxConcurrency: 1}); err != nil {
				t.Fatalf("stage B failed: %v", err)
			}
			metaB, _ := store.GetWithMeta(t.Context(), "ses-s1")
			if metaB.StagedHandover == nil || metaB.StagedHandover.CompRankAtSwap == nil || metaB.StagedHandover.CompRankAtSwap.Points != 3010 {
				t.Fatalf("expected B staged with CompRankAtSwap=3010, got %+v", metaB.StagedHandover)
			}

			// Overwrite B -> C -> refreshed to 3055.
			currentRank.Store(3055)
			time.Sleep(2 * time.Minute)
			now2 := time.Now().UTC()
			liveReader.setProfile(membershipID, domain.LiveProfile{
				CurrentCharacterID:         charC,
				CurrentCharacterLastPlayed: now2.Add(-30 * time.Second),
				MintedAt:                   &now2,
				ObservedAt:                 now2,
			})
			if _, err := svc.Run(clog.NewContext(t.Context()), Options{MaxConcurrency: 1}); err != nil {
				t.Fatalf("stage C failed: %v", err)
			}
			metaC, _ := store.GetWithMeta(t.Context(), "ses-s1")
			if metaC.StagedHandover == nil || metaC.StagedHandover.CharacterID != charC || metaC.StagedHandover.CompRankAtSwap == nil || metaC.StagedHandover.CompRankAtSwap.Points != 3055 {
				t.Fatalf("expected C staged with refreshed CompRankAtSwap=3055, got %+v", metaC.StagedHandover)
			}

			// Return to A with 0 PvP matches on C -> clears StagedHandover (including CompRankAtSwap).
			time.Sleep(2 * time.Minute)
			now3 := time.Now().UTC()
			liveReader.setProfile(membershipID, domain.LiveProfile{
				CurrentCharacterID:         charA,
				CurrentCharacterLastPlayed: now3.Add(-15 * time.Second),
				MintedAt:                   &now3,
				ObservedAt:                 now3,
			})
			if _, err := svc.Run(clog.NewContext(t.Context()), Options{MaxConcurrency: 1}); err != nil {
				t.Fatalf("return to A failed: %v", err)
			}
			metaA, _ := store.GetWithMeta(t.Context(), "ses-s1")
			if metaA.StagedHandover != nil {
				t.Fatalf("expected StagedHandover cleared after returning to A, got %+v", metaA.StagedHandover)
			}
		})
	})

	t.Run("transient GetCompetitiveRank error retries on next tick while still staged", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			startedAt := time.Now().UTC()
			store := newMemorySessionStore()
			store.docs["ses-s1"] = &domain.Session{
				ID:           "ses-s1",
				UserID:       userID,
				CharacterID:  charA,
				Status:       domain.SessionStatusPending,
				StartedAt:    startedAt,
				AggregateIDs: []string{"agg-a1"},
				CompTracking: &domain.CompTracking{
					Enabled: true,
					Start:   &domain.CompRankSnapshot{Points: 3000},
				},
			}
			aggSvc := newFakeSessionAggregateService()
			aggSvc.seed(seedAggA(startedAt))

			liveReader := &fakeLiveProfileReader{}
			var failFirst atomic.Bool
			failFirst.Store(true)
			d2Svc := &fakeSessionD2Service{
				getCompRankFn: func(_ context.Context, _ int64, _ int64, _ string) (*domain.CompRankSnapshot, error) {
					if failFirst.Swap(false) {
						return nil, errors.New("temporary bungie error")
					}
					return &domain.CompRankSnapshot{Points: 3030}, nil
				},
			}
			snapSvc := &fakeSessionSnapshotService{}
			svc := &service{
				store:            store,
				aggregateService: aggSvc,
				userService:      &fakeSessionUserService{u: newUser()},
				activityHistory:  d2Svc,
				performances:     d2Svc,
				snapshotService:  snapSvc,
				compRanks:        d2Svc,
				liveProfiles:     liveReader,
			}

			// Tick 1: staging succeeds despite transient comp rank error; CompRankAtSwap remains nil.
			time.Sleep(5 * time.Minute)
			now1 := time.Now().UTC()
			liveReader.setProfile(membershipID, domain.LiveProfile{
				CurrentCharacterID:         charB,
				CurrentCharacterLastPlayed: now1.Add(-time.Minute),
				MintedAt:                   &now1,
				ObservedAt:                 now1,
			})
			res1, err := svc.Run(clog.NewContext(t.Context()), Options{MaxConcurrency: 1})
			if err != nil || res1.ErrorsTotal != 0 {
				t.Fatalf("expected staging to succeed despite comp rank warning, got res=%+v err=%v", res1, err)
			}
			meta1, _ := store.GetWithMeta(t.Context(), "ses-s1")
			if meta1.StagedHandover == nil || meta1.StagedHandover.CompRankAtSwap != nil {
				t.Fatalf("expected staged B with nil CompRankAtSwap after transient error, got %+v", meta1.StagedHandover)
			}

			// Tick 2: check-in is throttled, yet CompRankAtSwap retry runs and persists 3030.
			snapSvc.checkInFn = func(_, _, _ string, _ domain.SessionCheckInOptions) (domain.SessionCheckInResult, error) {
				return domain.SessionCheckInResult{HistoryRecorded: false}, nil
			}
			time.Sleep(time.Minute)
			now2 := time.Now().UTC()
			liveReader.setProfile(membershipID, domain.LiveProfile{
				CurrentCharacterID:         charB,
				CurrentCharacterLastPlayed: now2.Add(-30 * time.Second),
				MintedAt:                   &now2,
				ObservedAt:                 now2,
			})
			res2, err := svc.Run(clog.NewContext(t.Context()), Options{MaxConcurrency: 1})
			if err != nil || res2.ErrorsTotal != 0 {
				t.Fatalf("tick 2 failed: res=%+v err=%v", res2, err)
			}
			meta2, _ := store.GetWithMeta(t.Context(), "ses-s1")
			if meta2.StagedHandover == nil || meta2.StagedHandover.CompRankAtSwap == nil || meta2.StagedHandover.CompRankAtSwap.Points != 3030 {
				t.Fatalf("expected CompRankAtSwap=3030 persisted on retry, got %+v", meta2.StagedHandover)
			}
		})
	})

	t.Run("comp-tracked S1 with matches falls back to live finalization when CompRankAtSwap is nil and avoids double-counting S2", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			startedAt := time.Now().UTC()
			store := newMemorySessionStore()
			store.docs["ses-s1"] = &domain.Session{
				ID:                 "ses-s1",
				UserID:             userID,
				CharacterID:        charA,
				Status:             domain.SessionStatusPending,
				StartedAt:          startedAt,
				AggregateIDs:       []string{"agg-a1"},
				LastSeenActivityID: "act-a1",
				CompTracking: &domain.CompTracking{
					Enabled: true,
					Start:   &domain.CompRankSnapshot{Points: 3000},
				},
			}
			_ = store.SetStagedHandover(t.Context(), "ses-s1", &domain.StagedHandover{
				CharacterID: charB,
				DetectedAt:  startedAt.Add(5 * time.Minute),
			})
			aggSvc := newFakeSessionAggregateService()
			aggSvc.seed(seedAggA(startedAt))

			time.Sleep(12 * time.Minute)
			now := time.Now().UTC()
			bPeriod := now.Add(-time.Minute)
			liveReader := &fakeLiveProfileReader{}
			liveReader.setProfile(membershipID, domain.LiveProfile{
				CurrentCharacterID:         charB,
				CurrentCharacterLastPlayed: bPeriod,
				MintedAt:                   &now,
				ObservedAt:                 now,
			})
			d2Svc := &fakeSessionD2Service{
				getCompRankFn: func(_ context.Context, _ int64, _ int64, _ string) (*domain.CompRankSnapshot, error) {
					return &domain.CompRankSnapshot{Points: 3140}, nil
				},
				activitiesByChr: map[string][]domain.ActivityInfo{
					charA: {{InstanceID: "act-a1", Period: startedAt.Add(3 * time.Minute), Mode: "Competitive", EstimatedGameMode: gamemode.Competitive}},
					charB: {{InstanceID: "act-b1", Period: bPeriod, Mode: "Competitive", EstimatedGameMode: gamemode.Competitive}},
				},
				perfsByAct: map[string]map[string]domain.Performance{
					"act-b1": {charB: handoverMatchPerf(20, 8, 5, 0, roseHash)},
				},
			}
			svc := &service{
				store:            store,
				aggregateService: aggSvc,
				userService:      &fakeSessionUserService{u: newUser()},
				activityHistory:  d2Svc,
				performances:     d2Svc,
				snapshotService:  &fakeSessionSnapshotService{},
				compRanks:        d2Svc,
				liveProfiles:     liveReader,
			}

			// Fail rank capture during staging while keeping SkipSave=true so CompRankAtSwap stays nil,
			// verifying fallback to live finalization on S1 and Start=nil on S2.
			res, err := svc.Run(clog.NewContext(t.Context()), Options{MaxConcurrency: 1, SkipSave: true})
			if err != nil || res.ErrorsTotal != 0 {
				t.Fatalf("tick failed: res=%+v err=%v", res, err)
			}
			if res.CompFinalizedCount != 1 {
				t.Fatalf("expected S1 finalized live (count=1), got %d", res.CompFinalizedCount)
			}

			s1, _ := store.Get(t.Context(), "ses-s1")
			if s1.CompTracking == nil || s1.CompTracking.End == nil || s1.CompTracking.End.Points != 3140 || s1.CompTracking.PointDelta == nil || *s1.CompTracking.PointDelta != 140 {
				t.Fatalf("expected S1 live finalized End=3140 PointDelta=+140, got %+v", s1.CompTracking)
			}

			s2 := singleTargetSession(t, store, "ses-s1")
			if !s2.TracksComp() || s2.CompTracking.Start != nil {
				t.Fatalf("expected S2 enabled with Start=nil (not S1.Start) when CompRankAtSwap is nil, got %+v", s2.CompTracking)
			}
		})
	})

	t.Run("0-match comp-tracked S1 deleted on handover seeds S2 with cmp.Or(CompRankAtSwap, S1.CompTracking.Start)", func(t *testing.T) {
		for _, tc := range []struct {
			name        string
			swapSnap    *domain.CompRankSnapshot
			skipSave    bool
			wantStartPt int
		}{
			{
				name:        "prefers CompRankAtSwap",
				swapSnap:    &domain.CompRankSnapshot{Points: 3025, DivisionName: "Gold I"},
				skipSave:    true,
				wantStartPt: 3025,
			},
			{
				name:        "falls back to S1.CompTracking.Start when CompRankAtSwap is nil",
				swapSnap:    nil,
				skipSave:    true,
				wantStartPt: 3000,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					startedAt := time.Now().UTC()
					store := newMemorySessionStore()
					store.docs["ses-s1"] = &domain.Session{
						ID:           "ses-s1",
						UserID:       userID,
						CharacterID:  charA,
						Status:       domain.SessionStatusPending,
						StartedAt:    startedAt,
						AggregateIDs: []string{},
						CompTracking: &domain.CompTracking{
							Enabled: true,
							Start:   &domain.CompRankSnapshot{Points: 3000, DivisionName: "Gold I"},
						},
					}
					_ = store.SetStagedHandover(t.Context(), "ses-s1", &domain.StagedHandover{
						CharacterID:    charB,
						DetectedAt:     startedAt.Add(3 * time.Minute),
						CompRankAtSwap: tc.swapSnap,
					})

					time.Sleep(10 * time.Minute)
					bPeriod := time.Now().UTC().Add(-time.Minute)
					d2Svc := &fakeSessionD2Service{
						activitiesByChr: map[string][]domain.ActivityInfo{
							charB: {{InstanceID: "act-b1", Period: bPeriod, Mode: "Control", EstimatedGameMode: "Control"}},
						},
						perfsByAct: map[string]map[string]domain.Performance{
							"act-b1": {charB: handoverMatchPerf(20, 10, 5, 0, roseHash)},
						},
					}
					svc := &service{
						store:            store,
						aggregateService: newFakeSessionAggregateService(),
						userService:      &fakeSessionUserService{u: newUser()},
						activityHistory:  d2Svc,
						performances:     d2Svc,
						snapshotService:  &fakeSessionSnapshotService{},
					}

					res, err := svc.Run(clog.NewContext(t.Context()), Options{MaxConcurrency: 1, SkipSave: tc.skipSave})
					if err != nil || res.ErrorsTotal != 0 {
						t.Fatalf("tick failed: res=%+v err=%v", res, err)
					}
					if _, err := store.Get(t.Context(), "ses-s1"); !errors.Is(err, domain.ErrSessionNotFound) {
						t.Fatalf("expected 0-match ses-s1 deleted, got err=%v", err)
					}
					s2 := singleTargetSession(t, store, "ses-s1")
					if !s2.TracksComp() || s2.CompTracking.Start == nil || s2.CompTracking.Start.Points != tc.wantStartPt {
						t.Fatalf("expected S2 Start=%d, got %+v", tc.wantStartPt, s2.CompTracking)
					}
				})
			})
		}
	})

	t.Run("non-comp S1 handing over on Competitive match auto-triggers S2 without altering S1", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			startedAt := time.Now().UTC()
			store := newMemorySessionStore()
			store.docs["ses-s1"] = &domain.Session{
				ID:                 "ses-s1",
				UserID:             userID,
				CharacterID:        charA,
				Status:             domain.SessionStatusPending,
				StartedAt:          startedAt,
				AggregateIDs:       []string{"agg-a1"},
				LastSeenActivityID: "act-a1",
			}
			aggSvc := newFakeSessionAggregateService()
			aggA := seedAggA(startedAt)
			aggA.ActivityDetails.Mode = "Control"
			aggA.ActivityDetails.EstimatedGameMode = "Control"
			aggSvc.seed(aggA)

			time.Sleep(10 * time.Minute)
			now := time.Now().UTC()
			bPeriod := now.Add(-time.Minute)
			liveReader := &fakeLiveProfileReader{}
			liveReader.setProfile(membershipID, domain.LiveProfile{
				CurrentCharacterID:         charB,
				CurrentCharacterLastPlayed: bPeriod,
				MintedAt:                   &now,
				ObservedAt:                 now,
			})
			d2Svc := &fakeSessionD2Service{
				getCompRankFn: func(_ context.Context, _ int64, _ int64, _ string) (*domain.CompRankSnapshot, error) {
					return &domain.CompRankSnapshot{Points: 4200, DivisionName: "Gold III"}, nil
				},
				activitiesByChr: map[string][]domain.ActivityInfo{
					charA: {{InstanceID: "act-a1", Period: startedAt.Add(3 * time.Minute), Mode: "Control", EstimatedGameMode: "Control"}},
					charB: {{InstanceID: "act-b1", Period: bPeriod, Mode: "Competitive", EstimatedGameMode: gamemode.Competitive}},
				},
				perfsByAct: map[string]map[string]domain.Performance{
					"act-b1": {charB: handoverMatchPerf(24, 9, 4, 0, roseHash)},
				},
			}
			svc := &service{
				store:            store,
				aggregateService: aggSvc,
				userService:      &fakeSessionUserService{u: newUser()},
				activityHistory:  d2Svc,
				performances:     d2Svc,
				snapshotService:  &fakeSessionSnapshotService{},
				compRanks:        d2Svc,
				liveProfiles:     liveReader,
			}

			res, err := svc.Run(clog.NewContext(t.Context()), Options{MaxConcurrency: 1})
			if err != nil || res.ErrorsTotal != 0 {
				t.Fatalf("tick failed: res=%+v err=%v", res, err)
			}
			if res.CompAutoTriggeredCount != 1 {
				t.Fatalf("expected CompAutoTriggeredCount=1, got %d", res.CompAutoTriggeredCount)
			}

			s1, _ := store.Get(t.Context(), "ses-s1")
			if s1.CompTracking != nil {
				t.Fatalf("expected S1.CompTracking to remain nil, got %+v", s1.CompTracking)
			}
			s2 := singleTargetSession(t, store, "ses-s1")
			if !s2.TracksComp() || !s2.CompTracking.AutoTriggered || s2.CompTracking.Start == nil || s2.CompTracking.Start.Points != 4200 {
				t.Fatalf("expected S2 auto-triggered comp tracking at 4200, got %+v", s2.CompTracking)
			}
		})
	})

	t.Run("normal tick observing B after B Competitive match completes skips CompRankAtSwap capture and falls back live", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			startedAt := time.Now().UTC()
			store := newMemorySessionStore()
			store.docs["ses-s1"] = &domain.Session{
				ID:                 "ses-s1",
				UserID:             userID,
				CharacterID:        charA,
				Status:             domain.SessionStatusPending,
				StartedAt:          startedAt,
				AggregateIDs:       []string{"agg-a1"},
				LastSeenActivityID: "act-a1",
				CompTracking: &domain.CompTracking{
					Enabled: true,
					Start:   &domain.CompRankSnapshot{Points: 3000, DivisionName: "Gold I"},
				},
			}
			aggSvc := newFakeSessionAggregateService()
			aggSvc.seed(seedAggA(startedAt))

			time.Sleep(10 * time.Minute)
			now := time.Now().UTC()
			bPeriod := now.Add(-time.Minute)
			liveReader := &fakeLiveProfileReader{}
			liveReader.setProfile(membershipID, domain.LiveProfile{
				CurrentCharacterID:         charB,
				CurrentCharacterLastPlayed: bPeriod,
				MintedAt:                   &now,
				ObservedAt:                 now,
			})
			d2Svc := &fakeSessionD2Service{
				getCompRankFn: func(_ context.Context, _ int64, _ int64, _ string) (*domain.CompRankSnapshot, error) {
					return &domain.CompRankSnapshot{Points: 3140, DivisionName: "Gold II"}, nil
				},
				activitiesByChr: map[string][]domain.ActivityInfo{
					charA: {{InstanceID: "act-a1", Period: startedAt.Add(3 * time.Minute), Mode: "Competitive", EstimatedGameMode: gamemode.Competitive}},
					charB: {{InstanceID: "act-b1", Period: bPeriod, Mode: "Competitive", EstimatedGameMode: gamemode.Competitive}},
				},
				perfsByAct: map[string]map[string]domain.Performance{
					"act-b1": {charB: handoverMatchPerf(22, 8, 4, 0, roseHash)},
				},
			}
			svc := &service{
				store:            store,
				aggregateService: aggSvc,
				userService:      &fakeSessionUserService{u: newUser()},
				activityHistory:  d2Svc,
				performances:     d2Svc,
				snapshotService:  &fakeSessionSnapshotService{},
				compRanks:        d2Svc,
				liveProfiles:     liveReader,
			}

			res, err := svc.Run(clog.NewContext(t.Context()), Options{MaxConcurrency: 1})
			if err != nil || res.ErrorsTotal != 0 {
				t.Fatalf("tick failed: res=%+v err=%v", res, err)
			}
			if res.CompFinalizedCount != 1 {
				t.Fatalf("expected S1 finalized via live fallback (count=1), got %d", res.CompFinalizedCount)
			}
			s1, _ := store.Get(t.Context(), "ses-s1")
			if s1.CompTracking == nil || s1.CompTracking.End == nil || s1.CompTracking.End.Points != 3140 || s1.CompTracking.PointDelta == nil || *s1.CompTracking.PointDelta != 140 {
				t.Fatalf("expected S1 live finalized End=3140 PointDelta=+140, got %+v", s1.CompTracking)
			}
			s2 := singleTargetSession(t, store, "ses-s1")
			if !s2.TracksComp() || s2.CompTracking.Start != nil {
				t.Fatalf("expected S2 enabled with Start=nil when B match was already visible on first rank read, got %+v", s2.CompTracking)
			}
		})
	})

	t.Run("prepareHandoverTarget commits candidate swap rank onto both S1 and S2 atomically and resume uses committed baseline", func(t *testing.T) {
		startedAt := time.Now().UTC()
		store := newMemorySessionStore()
		store.docs["ses-s1"] = &domain.Session{
			ID:           "ses-s1",
			UserID:       userID,
			CharacterID:  charA,
			Status:       domain.SessionStatusPending,
			StartedAt:    startedAt,
			AggregateIDs: []string{"agg-a1"},
			CompTracking: &domain.CompTracking{
				Enabled: true,
				Start:   &domain.CompRankSnapshot{Points: 3000, DivisionName: "Gold I"},
			},
		}
		_ = store.SetStagedHandover(t.Context(), "ses-s1", &domain.StagedHandover{
			CharacterID: charB,
			DetectedAt:  startedAt.Add(5 * time.Minute),
			// Persisted CompRankAtSwap intentionally nil to simulate failed staging write before target creation.
		})

		runner := newTickRunner(NewTickWorkflow(store, store, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil), Options{})
		swapSnap := &domain.CompRankSnapshot{Points: 3100, DivisionName: "Gold II"}
		draft := domain.Session{
			UserID:       userID,
			CharacterID:  charB,
			Name:         "Target",
			Status:       domain.SessionStatusPending,
			StartedAt:    startedAt.Add(6 * time.Minute),
			AggregateIDs: make([]string, 0),
		}
		prep, err := runner.prepareHandoverTarget(t.Context(), "ses-s1", charB, draft, nil, swapSnap)
		if err != nil || prep.status != handoverTargetCreated {
			t.Fatalf("prepareHandoverTarget failed: prep=%+v err=%v", prep, err)
		}
		if prep.target.CompTracking == nil || prep.target.CompTracking.Start == nil || prep.target.CompTracking.Start.Points != 3100 {
			t.Fatalf("expected S2 seeded with 3100, got %+v", prep.target.CompTracking)
		}
		s1Meta, _ := store.GetWithMeta(t.Context(), "ses-s1")
		if s1Meta.StagedHandover == nil || s1Meta.StagedHandover.CompRankAtSwap == nil || s1Meta.StagedHandover.CompRankAtSwap.Points != 3100 {
			t.Fatalf("expected S1.StagedHandover.CompRankAtSwap=3100 persisted atomically, got %+v", s1Meta.StagedHandover)
		}

		// Simulate resume + finalize on a later tick with no in-memory swap rank.
		resumed, err := runner.prepareHandoverTarget(t.Context(), "ses-s1", charB, draft, nil, nil)
		if err != nil || resumed.status != handoverTargetResumed || resumed.target.ID != prep.target.ID {
			t.Fatalf("expected resume of %s, got %+v err=%v", prep.target.ID, resumed, err)
		}
		fin, err := runner.finalizeHandoverSource(t.Context(), "ses-s1", prep.target.ID, charB, startedAt.Add(6*time.Minute))
		if err != nil || fin.outcome != handoverSourceCompleted {
			t.Fatalf("finalizeHandoverSource failed: fin=%+v err=%v", fin, err)
		}
		if fin.session.CompTracking == nil || fin.session.CompTracking.End == nil || fin.session.CompTracking.End.Points != 3100 || fin.session.CompTracking.PointDelta == nil || *fin.session.CompTracking.PointDelta != 100 {
			t.Fatalf("expected S1 finalized from committed 3100 (+100), got %+v", fin.session.CompTracking)
		}
	})

	t.Run("prepareHandoverTarget derives S2 CompTracking from live reloaded S1 after concurrent enable", func(t *testing.T) {
		startedAt := time.Now().UTC()
		store := newMemorySessionStore()
		store.docs["ses-s1"] = &domain.Session{
			ID:           "ses-s1",
			UserID:       userID,
			CharacterID:  charA,
			Status:       domain.SessionStatusPending,
			StartedAt:    startedAt,
			AggregateIDs: []string{"agg-a1"},
		}
		_ = store.SetStagedHandover(t.Context(), "ses-s1", &domain.StagedHandover{
			CharacterID: charB,
			DetectedAt:  startedAt.Add(5 * time.Minute),
		})

		var enabledOnce atomic.Bool
		store.beforeCreateHandover = func(sourceSessionID string) {
			if enabledOnce.CompareAndSwap(false, true) {
				store.mu.Lock()
				s := store.docs[sourceSessionID]
				s.CompTracking = &domain.CompTracking{
					Enabled: true,
					Start:   &domain.CompRankSnapshot{Points: 3000},
				}
				st := store.stagedHandovers[sourceSessionID]
				st.CompRankAtSwap = &domain.CompRankSnapshot{Points: 3080}
				store.stagedHandovers[sourceSessionID] = st
				store.bumpRevisionLocked(sourceSessionID)
				store.mu.Unlock()
			}
		}

		runner := newTickRunner(NewTickWorkflow(store, store, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil), Options{})
		// Stale draft has CompTracking=nil (S1 was non-comp when tick started).
		staleDraft := domain.Session{
			UserID:       userID,
			CharacterID:  charB,
			Name:         "Target",
			Status:       domain.SessionStatusPending,
			StartedAt:    startedAt.Add(6 * time.Minute),
			AggregateIDs: make([]string, 0),
		}
		prep, err := runner.prepareHandoverTarget(t.Context(), "ses-s1", charB, staleDraft, nil, nil)
		if err != nil || prep.status != handoverTargetCreated {
			t.Fatalf("prepareHandoverTarget failed: prep=%+v err=%v", prep, err)
		}
		if !prep.target.TracksComp() || prep.target.CompTracking.Start == nil || prep.target.CompTracking.Start.Points != 3080 {
			t.Fatalf("expected S2 to inherit live CompTracking(Start=3080) after concurrent enable on S1, got %+v", prep.target.CompTracking)
		}
	})

	t.Run("resolveStagedHandover and buildTargetStagedHandover preserve CompRankAtSwap", func(t *testing.T) {
		existing := &domain.StagedHandover{
			CharacterID:     charB,
			TargetSessionID: "ses-target",
			CompRankAtSwap:  &domain.CompRankSnapshot{Points: 3500, DivisionName: "Gold II"},
		}
		meta := domain.SessionWithMeta{
			Session:        domain.Session{ID: "ses-s1", Status: domain.SessionStatusPending},
			StagedHandover: existing,
		}
		resolved, changed := resolveStagedHandover(meta, &domain.StagedHandover{CharacterID: charB})
		if !changed || resolved.TargetSessionID != "ses-target" || resolved.CompRankAtSwap == nil || resolved.CompRankAtSwap.Points != 3500 {
			t.Fatalf("expected resolveStagedHandover to preserve TargetSessionID and CompRankAtSwap, got %+v changed=%v", resolved, changed)
		}

		built := buildTargetStagedHandover(existing, charB, domain.Session{CharacterID: charB, StartedAt: time.Now().UTC()}, nil, nil)
		if built.CompRankAtSwap == nil || built.CompRankAtSwap.Points != 3500 {
			t.Fatalf("expected buildTargetStagedHandover to preserve CompRankAtSwap, got %+v", built)
		}
		built.CompRankAtSwap.Points = 9999
		if existing.CompRankAtSwap.Points != 3500 {
			t.Fatal("expected buildTargetStagedHandover to clone CompRankAtSwap without mutating caller")
		}
	})
}
