package ticker

import (
	"context"
	"errors"
	"oneTrick/core/domain"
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
