package fireteam

import (
	"context"
	"errors"
	"oneTrick/core/domain"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	clog "github.com/Shannor/canonical-logger"
)

func TestGetFireteamCurrentCharacterAndRosterSync(t *testing.T) {
	hunter := Character{ID: "char-hunter", Class: "Hunter", Light: 2020}
	warlock := Character{ID: "char-warlock", Class: "Warlock", Light: 2015}
	titanNew := Character{ID: "char-titan-new", Class: "Titan", Light: 2010}
	mateChar := Character{ID: "char-mate", Class: "Titan", Light: 2019}

	caller := Player{
		ID:                  "u-caller",
		MemberID:            "bnet-caller",
		PrimaryMembershipID: "1001",
		DisplayName:         "Caller",
		Memberships:         []Membership{{ID: "1001", Type: 3}},
		CharacterIDs:        []string{"char-hunter", "char-warlock"},
		Characters:          []Character{hunter, warlock},
	}
	mate := Player{
		ID:                  "u-mate",
		MemberID:            "bnet-mate",
		PrimaryMembershipID: "2002",
		DisplayName:         "Mate",
		Memberships:         []Membership{{ID: "2002", Type: 3}},
		CharacterIDs:        []string{"char-mate"},
		Characters:          []Character{mateChar},
	}

	t.Run("populates caller currentCharacterId, omits teammate currentCharacterId, and syncs roster on diff", func(t *testing.T) {
		users := &fakeUserReader{
			playersByID:  map[string]Player{"u-caller": caller},
			partyPlayers: []Player{mate},
		}
		party := &fakePartyReader{
			membershipIDs:      []string{"1001", "2002"},
			currentCharacterID: "char-titan-new",
			characters:         []Character{hunter, titanNew},
		}
		profiles := &fakeCurrentCharacterReader{
			fn: func(context.Context, int64, int64, bool) (LiveCharacterProfile, error) {
				t.Fatal("GET /fireteam must make zero teammate GetProfile calls")
				return LiveCharacterProfile{}, nil
			},
		}
		svc := NewService(users, party, profiles, &fakeSessionStore{}, nil)

		members, err := svc.GetFireteam(clog.NewContext(t.Context()), "u-caller", false)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(members) != 2 {
			t.Fatalf("expected 2 members, got %d", len(members))
		}
		if members[0].ID != "u-caller" || members[0].CurrentCharacterID != "char-titan-new" {
			t.Fatalf("expected caller currentCharacterId=char-titan-new, got %+v", members[0])
		}
		if len(members[0].Characters) != 2 || members[0].Characters[1].ID != "char-titan-new" {
			t.Fatalf("expected refreshed caller characters in response, got %+v", members[0].Characters)
		}
		if members[1].ID != "u-mate" || members[1].CurrentCharacterID != "" {
			t.Fatalf("expected teammate currentCharacterId omitted, got %+v", members[1])
		}
		if len(users.updatedRosters) != 1 || users.updatedRosters[0].userID != "u-caller" ||
			!slices.Equal(users.updatedRosters[0].characterIDs, []string{"char-hunter", "char-titan-new"}) {
			t.Fatalf("expected caller roster persisted, got %+v", users.updatedRosters)
		}
	})

	t.Run("skips roster write when live character IDs match cached set in different order", func(t *testing.T) {
		users := &fakeUserReader{playersByID: map[string]Player{"u-caller": caller}}
		party := &fakePartyReader{
			membershipIDs:      []string{"1001"},
			currentCharacterID: "char-warlock",
			characters:         []Character{warlock, hunter},
		}
		svc := NewService(users, party, nil, &fakeSessionStore{}, nil)

		members, err := svc.GetFireteam(clog.NewContext(t.Context()), "u-caller", false)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(members) != 1 || members[0].CurrentCharacterID != "char-warlock" {
			t.Fatalf("unexpected members: %+v", members)
		}
		if len(users.updatedRosters) != 0 {
			t.Fatalf("expected zero roster updates when set matches, got %+v", users.updatedRosters)
		}
	})

	t.Run("skips stale roster write when stored roster changed concurrently", func(t *testing.T) {
		t0 := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
		t1 := t0.Add(1 * time.Second)
		t2 := t0.Add(2 * time.Second)

		staleCaller := caller
		staleCaller.LastUpdatedCharacters = t0
		newerRoster := []Character{hunter, {ID: "char-newest", Class: "Titan", Light: 2025}}

		users := &fakeUserReader{playersByID: map[string]Player{"u-caller": staleCaller}}
		party := &fakePartyReader{
			fn: func(_ context.Context, _ int64, _ int64) (PartySnapshot, error) {
				// Simulate an overlapping GET /fireteam writing a fresher roster at t2 while this call observed t1.
				users.mu.Lock()
				users.playersByID["u-caller"] = staleCaller.WithCharacters(newerRoster, t2)
				users.mu.Unlock()
				return PartySnapshot{
					MembershipIDs:      []string{"1001"},
					CurrentCharacterID: "char-titan-new",
					Characters:         []Character{hunter, titanNew},
					ObservedAt:         t1,
				}, nil
			},
		}
		svc := NewService(users, party, nil, &fakeSessionStore{}, nil)

		if _, err := svc.GetFireteam(clog.NewContext(t.Context()), "u-caller", false); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(users.updatedRosters) != 0 {
			t.Fatalf("expected stale roster write to be skipped, got %+v", users.updatedRosters)
		}
		got := users.playersByID["u-caller"]
		if !slices.Equal(got.CharacterIDs, []string{"char-hunter", "char-newest"}) || !got.LastUpdatedCharacters.Equal(t2) {
			t.Fatalf("expected newer concurrent roster preserved, got ids=%v updatedAt=%v", got.CharacterIDs, got.LastUpdatedCharacters)
		}
	})
}

func TestStartSessionsCurrentCharacterResolution(t *testing.T) {
	fixedNow := time.Date(2026, 6, 1, 18, 0, 0, 0, time.UTC)

	caller := Player{
		ID:                  "u-caller",
		MemberID:            "bnet-caller",
		PrimaryMembershipID: "1001",
		DisplayName:         "Caller",
		Memberships:         []Membership{{ID: "1001", Type: 3}},
		CharacterIDs:        []string{"char-c1"},
		Characters:          []Character{{ID: "char-c1", Class: "Hunter", Light: 2020}},
	}
	mate1 := Player{
		ID:                  "u-mate1",
		MemberID:            "bnet-mate1",
		PrimaryMembershipID: "2002",
		DisplayName:         "MateOne",
		Memberships:         []Membership{{ID: "2002", Type: 3}},
		CharacterIDs:        []string{"char-m1-old"},
		Characters:          []Character{{ID: "char-m1-old", Class: "Titan", Light: 2015}},
	}
	mate2 := Player{
		ID:                  "u-mate2",
		MemberID:            "bnet-mate2",
		PrimaryMembershipID: "3003",
		DisplayName:         "MateTwo",
		Memberships:         []Membership{{ID: "3003", Type: 3}},
		CharacterIDs:        []string{"char-m2-warlock"},
		Characters:          []Character{{ID: "char-m2-warlock", Class: "Warlock", Light: 2018}},
	}

	t.Run("rejects expectedSessionId without characterId with ErrInvalidRequest", func(t *testing.T) {
		svc := NewService(
			&fakeUserReader{playersByID: map[string]Player{"u-caller": caller}},
			&fakePartyReader{},
			&fakeCurrentCharacterReader{},
			&fakeSessionStore{},
			nil,
		)

		_, err := svc.StartSessions(clog.NewContext(t.Context()), "u-caller", []StartSessionTarget{
			{UserID: "u-caller", ExpectedSessionID: "ses-1"},
		}, true)
		if !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("expected ErrInvalidRequest when expectedSessionId has no characterId, got %v", err)
		}
	})

	t.Run("resolves auto targets in parallel with trackComp in one call, upgrades active pairs, and syncs mismatched rosters", func(t *testing.T) {
		users := &fakeUserReader{
			playersByID:  map[string]Player{"u-caller": caller},
			partyPlayers: []Player{mate1, mate2},
		}
		party := &fakePartyReader{
			membershipIDs:      []string{"1001", "2002", "3003"},
			currentCharacterID: "char-c1",
			characters:         caller.Characters,
		}
		store := &fakeSessionStore{
			activeDocs: []Session{
				{
					ID:          "ses-m2-active",
					UserID:      "u-mate2",
					CharacterID: "char-m2-warlock",
					Status:      SessionStatusPending,
					StartedAt:   fixedNow.Add(-20 * time.Minute),
				},
			},
		}

		var mu sync.Mutex
		resolvedMembers := make(map[int64]bool)
		profiles := &fakeCurrentCharacterReader{
			fn: func(_ context.Context, pmID int64, _ int64, includeCompRank bool) (LiveCharacterProfile, error) {
				if !includeCompRank {
					t.Errorf("expected includeCompRank=true for pmID=%d", pmID)
				}
				mu.Lock()
				resolvedMembers[pmID] = true
				mu.Unlock()
				switch pmID {
				case 2002:
					return LiveCharacterProfile{
						CurrentCharacterID: "char-m1-new",
						Characters: []Character{
							{ID: "char-m1-new", Class: "Hunter", Light: 2020},
						},
						CompRank:    CompRankSnapshot{Points: 5800, DivisionName: "Platinum III"},
						HasCompRank: true,
					}, nil
				case 3003:
					return LiveCharacterProfile{
						CurrentCharacterID: "char-m2-warlock",
						Characters:         mate2.Characters,
						CompRank:           CompRankSnapshot{Points: 4500, DivisionName: "Gold II"},
						HasCompRank:        true,
					}, nil
				default:
					return LiveCharacterProfile{}, ErrDestinyUnavailable
				}
			},
		}

		var compCalls []int64
		compRanks := &fakeCompRankReader{
			fn: func(_ context.Context, pmID int64, _ int64, charID string) (CompRankSnapshot, bool, error) {
				mu.Lock()
				compCalls = append(compCalls, pmID)
				mu.Unlock()
				if pmID != 1001 || charID != "char-c1" {
					t.Errorf("unexpected standalone CompRank call for pmID=%d charID=%s", pmID, charID)
				}
				return CompRankSnapshot{Points: 6200, DivisionName: "Platinum II"}, true, nil
			},
		}

		svc := NewService(users, party, profiles, store, compRanks)
		results, err := svc.StartSessions(clog.NewContext(t.Context()), "u-caller", []StartSessionTarget{
			{UserID: "u-caller", CharacterID: "char-c1"},
			{UserID: "u-mate1"},
			{UserID: "u-mate2"},
			{UserID: "u-mate2", CharacterID: "char-m2-warlock"}, // deduplicates after resolution
		}, true)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(results) != 3 {
			t.Fatalf("expected 3 deduplicated results, got %d: %+v", len(results), results)
		}

		if results[0].Outcome != StartSessionOutcomeStarted || results[0].CharacterID != "char-c1" ||
			results[0].Session.CompTracking == nil || results[0].Session.CompTracking.Start == nil || results[0].Session.CompTracking.Start.Points != 6200 {
			t.Fatalf("unexpected caller result: %+v", results[0])
		}
		if results[1].Outcome != StartSessionOutcomeStarted || results[1].CharacterID != "char-m1-new" ||
			results[1].Session.CompTracking == nil || results[1].Session.CompTracking.Start == nil || results[1].Session.CompTracking.Start.Points != 5800 {
			t.Fatalf("unexpected mate1 result: %+v", results[1])
		}
		if results[2].Outcome != StartSessionOutcomeSkippedActive || results[2].CharacterID != "char-m2-warlock" ||
			results[2].Session.ID != "ses-m2-active" || results[2].Session.CompTracking == nil || !results[2].Session.CompTracking.Enabled ||
			results[2].Session.CompTracking.Start == nil || results[2].Session.CompTracking.Start.Points != 4500 {
			t.Fatalf("unexpected mate2 upgraded skipped_active result: %+v", results[2])
		}

		if profiles.calls != 2 || !resolvedMembers[2002] || !resolvedMembers[3003] {
			t.Fatalf("expected 2 parallel auto-resolve calls for mate1 and mate2, got calls=%d members=%v", profiles.calls, resolvedMembers)
		}
		if !slices.Equal(compCalls, []int64{1001}) {
			t.Fatalf("expected standalone CompRank call ONLY for explicit caller target, got %v", compCalls)
		}
		if len(store.createdDocs) != 2 {
			t.Fatalf("expected 2 created sessions (no duplicate for mate2), got %d", len(store.createdDocs))
		}
		if len(users.updatedRosters) != 1 || users.updatedRosters[0].userID != "u-mate1" ||
			!slices.Equal(users.updatedRosters[0].characterIDs, []string{"char-m1-new"}) {
			t.Fatalf("expected roster sync for mate1 only, got %+v", users.updatedRosters)
		}
	})

	t.Run("fails atomically before any writes on Bungie throttle or 503 and propagates Retry-After with 10s floor", func(t *testing.T) {
		for _, tc := range []struct {
			name           string
			mate2Err       error
			wantRetryAfter int
		}{
			{
				name:           "honors Bungie ThrottleSeconds above 10s floor",
				mate2Err:       domain.WithRetryAfter(domain.ErrBungieThrottled, 18),
				wantRetryAfter: 18,
			},
			{
				name:           "applies 10s floor when Bungie returns 503 without Retry-After",
				mate2Err:       ErrDestinyUnavailable,
				wantRetryAfter: 10,
			},
			{
				name:           "applies 10s floor when Bungie ThrottleSeconds is below 10s",
				mate2Err:       domain.WithRetryAfter(domain.ErrBungieThrottled, 3),
				wantRetryAfter: 10,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				users := &fakeUserReader{
					playersByID:  map[string]Player{"u-caller": caller},
					partyPlayers: []Player{mate1, mate2},
				}
				party := &fakePartyReader{membershipIDs: []string{"1001", "2002", "3003"}}
				store := &fakeSessionStore{}
				profiles := &fakeCurrentCharacterReader{
					fn: func(_ context.Context, pmID int64, _ int64, _ bool) (LiveCharacterProfile, error) {
						if pmID == 2002 {
							return LiveCharacterProfile{
								CurrentCharacterID: "char-m1-new",
								Characters:         []Character{{ID: "char-m1-new", Class: "Hunter"}},
							}, nil
						}
						return LiveCharacterProfile{}, tc.mate2Err
					},
				}

				svc := NewService(users, party, profiles, store, nil)
				_, err := svc.StartSessions(clog.NewContext(t.Context()), "u-caller", []StartSessionTarget{
					{UserID: "u-caller", CharacterID: "char-c1"},
					{UserID: "u-mate1"},
					{UserID: "u-mate2"},
				}, false)
				if !errors.Is(err, ErrDestinyUnavailable) && !errors.Is(err, domain.ErrBungieThrottled) {
					t.Fatalf("expected unavailable/throttled error, got %v", err)
				}
				secs, ok := domain.RetryAfterSeconds(err)
				if !ok || secs != tc.wantRetryAfter {
					t.Fatalf("expected RetryAfterSeconds=%d, got (%d, %v)", tc.wantRetryAfter, secs, ok)
				}
				if store.createCalls != 0 || len(store.createdDocs) != 0 {
					t.Fatalf("expected zero sessions written on atomic failure, got calls=%d docs=%d", store.createCalls, len(store.createdDocs))
				}
				if len(users.updatedRosters) != 0 {
					t.Fatalf("expected zero roster writes on atomic failure, got %+v", users.updatedRosters)
				}
			})
		}
	})

	t.Run("gives auto-resolution ~8s timeout budget for transport retries and fails cleanly past 8s", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			users := &fakeUserReader{
				playersByID:  map[string]Player{"u-caller": caller},
				partyPlayers: []Player{mate1},
			}
			party := &fakePartyReader{membershipIDs: []string{"1001", "2002"}}
			store := &fakeSessionStore{}

			slowRetryOK := &fakeCurrentCharacterReader{
				fn: func(ctx context.Context, _ int64, _ int64, _ bool) (LiveCharacterProfile, error) {
					timer := time.NewTimer(5 * time.Second)
					defer timer.Stop()
					select {
					case <-ctx.Done():
						return LiveCharacterProfile{}, ctx.Err()
					case <-timer.C:
						return LiveCharacterProfile{
							CurrentCharacterID: "char-m1-old",
							Characters:         mate1.Characters,
						}, nil
					}
				},
			}

			svc := NewService(users, party, slowRetryOK, store, nil)
			results, err := svc.StartSessions(clog.NewContext(t.Context()), "u-caller", []StartSessionTarget{
				{UserID: "u-mate1"},
			}, false)
			if err != nil {
				t.Fatalf("expected 5s retry delay to succeed inside 8s budget, got %v", err)
			}
			if len(results) != 1 || results[0].CharacterID != "char-m1-old" || results[0].Outcome != StartSessionOutcomeStarted {
				t.Fatalf("unexpected results after 5s retry: %+v", results)
			}

			storeTimeout := &fakeSessionStore{}
			hanging := &fakeCurrentCharacterReader{
				fn: func(ctx context.Context, _ int64, _ int64, _ bool) (LiveCharacterProfile, error) {
					<-ctx.Done()
					return LiveCharacterProfile{}, ctx.Err()
				},
			}
			svcHang := NewService(users, party, hanging, storeTimeout, nil)
			_, err = svcHang.StartSessions(clog.NewContext(t.Context()), "u-caller", []StartSessionTarget{
				{UserID: "u-mate1"},
			}, false)
			if !errors.Is(err, ErrDestinyUnavailable) || !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("expected ErrDestinyUnavailable wrapping DeadlineExceeded after 8s, got %v", err)
			}
			if secs, ok := domain.RetryAfterSeconds(err); !ok || secs != defaultFireteamRetryAfterSeconds {
				t.Fatalf("expected RetryAfterSeconds=%d on timeout, got (%d, %v)", defaultFireteamRetryAfterSeconds, secs, ok)
			}
			if storeTimeout.createCalls != 0 {
				t.Fatalf("expected zero sessions written on timeout, got %d", storeTimeout.createCalls)
			}
		})
	})

	t.Run("requires caller online signal for self-only Auto starts while preserving offline explicit self starts", func(t *testing.T) {
		users := &fakeUserReader{playersByID: map[string]Player{"u-caller": caller}}

		// Offline caller requesting Auto self-start must fail and write zero sessions.
		offlineParty := &fakePartyReader{membershipIDs: nil}
		offlineStore := &fakeSessionStore{}
		offlineProfiles := &fakeCurrentCharacterReader{
			fn: func(context.Context, int64, int64, bool) (LiveCharacterProfile, error) {
				t.Fatal("ResolveCurrentCharacter must not run when caller is offline")
				return LiveCharacterProfile{}, nil
			},
		}
		svcOffline := NewService(users, offlineParty, offlineProfiles, offlineStore, nil)
		_, err := svcOffline.StartSessions(clog.NewContext(t.Context()), "u-caller", []StartSessionTarget{
			{UserID: "u-caller"},
		}, false)
		if !errors.Is(err, ErrNotInFireteam) {
			t.Fatalf("expected ErrNotInFireteam for offline self-only Auto start, got %v", err)
		}
		if offlineParty.calls != 1 || offlineStore.createCalls != 0 {
			t.Fatalf("expected 1 party check and 0 created sessions, got party=%d creates=%d", offlineParty.calls, offlineStore.createCalls)
		}

		// Online caller requesting Auto self-start succeeds using caller's live Current Character.
		onlineParty := &fakePartyReader{
			membershipIDs:      []string{"1001"},
			currentCharacterID: "char-c1",
			characters:         caller.Characters,
		}
		onlineStore := &fakeSessionStore{}
		svcOnline := NewService(users, onlineParty, offlineProfiles, onlineStore, nil)
		results, err := svcOnline.StartSessions(clog.NewContext(t.Context()), "u-caller", []StartSessionTarget{
			{UserID: "u-caller"},
		}, false)
		if err != nil {
			t.Fatalf("expected online self-only Auto start to succeed, got %v", err)
		}
		if len(results) != 1 || results[0].CharacterID != "char-c1" || results[0].Outcome != StartSessionOutcomeStarted {
			t.Fatalf("unexpected online self-only Auto result: %+v", results)
		}

		// Explicit self-start still skips party check (0 Bungie calls).
		explicitParty := &fakePartyReader{err: errors.New("must not call party for explicit self start")}
		explicitStore := &fakeSessionStore{}
		svcExplicit := NewService(users, explicitParty, nil, explicitStore, nil)
		explicitRes, err := svcExplicit.StartSessions(clog.NewContext(t.Context()), "u-caller", []StartSessionTarget{
			{UserID: "u-caller", CharacterID: "char-c1"},
		}, false)
		if err != nil || len(explicitRes) != 1 || explicitParty.calls != 0 {
			t.Fatalf("expected explicit self start to bypass party check, got res=%+v partyCalls=%d err=%v", explicitRes, explicitParty.calls, err)
		}
	})
}
