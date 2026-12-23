package fireteam

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	clog "github.com/Shannor/canonical-logger"
)

type updatedRosterCall struct {
	userID       string
	characters   []Character
	characterIDs []string
	updatedAt    time.Time
}

type fakeUserReader struct {
	mu               sync.Mutex
	playersByID      map[string]Player
	getPlayerErr     error
	getPlayerCalls   int
	partyPlayers     []Player
	partyErr         error
	partyLookupCalls int
	capturedPartyIDs []string
	updateCharsErr   error
	updatedRosters   []updatedRosterCall
}

func (f *fakeUserReader) GetUser(_ context.Context, id string) (Player, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.getPlayerCalls++
	if f.getPlayerErr != nil {
		return Player{}, f.getPlayerErr
	}
	if p, ok := f.playersByID[id]; ok {
		return p, nil
	}
	return Player{}, ErrUserNotFound
}

func (f *fakeUserReader) FindByPartyMembershipIDs(_ context.Context, membershipIDs []string) ([]Player, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.partyLookupCalls++
	f.capturedPartyIDs = append([]string(nil), membershipIDs...)
	if f.partyErr != nil {
		return nil, f.partyErr
	}
	return f.partyPlayers, nil
}

func (f *fakeUserReader) UpdateCharactersIfUnchanged(
	_ context.Context,
	userID string,
	expectedUpdatedAt time.Time,
	characters []Character,
	characterIDs []string,
	observedAt time.Time,
) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.updateCharsErr != nil {
		return false, f.updateCharsErr
	}
	if p, ok := f.playersByID[userID]; ok {
		storedAt := p.LastUpdatedCharacters.UTC().Truncate(time.Microsecond)
		expectedAt := expectedUpdatedAt.UTC().Truncate(time.Microsecond)
		if !storedAt.Equal(expectedAt) || observedAt.UTC().Before(storedAt) {
			return false, nil
		}
		f.playersByID[userID] = p.WithCharacters(characters, observedAt)
	}
	f.updatedRosters = append(f.updatedRosters, updatedRosterCall{
		userID:       userID,
		characters:   append([]Character(nil), characters...),
		characterIDs: append([]string(nil), characterIDs...),
		updatedAt:    observedAt,
	})
	return true, nil
}

type fakePartyReader struct {
	membershipIDs      []string
	partyMembers       []PartyMember
	currentCharacterID string
	characters         []Character
	err                error
	fn                 func(ctx context.Context, primaryMembershipID int64, membershipType int64) (PartySnapshot, error)
	calls              int
	capturedPMID       int64
	capturedPMType     int64
}

func (f *fakePartyReader) GetParty(ctx context.Context, primaryMembershipID int64, membershipType int64) (PartySnapshot, error) {
	f.calls++
	f.capturedPMID = primaryMembershipID
	f.capturedPMType = membershipType
	if f.fn != nil {
		return f.fn(ctx, primaryMembershipID, membershipType)
	}
	if f.err != nil {
		return PartySnapshot{}, f.err
	}
	return PartySnapshot{
		MembershipIDs:      f.membershipIDs,
		PartyMembers:       f.partyMembers,
		CurrentCharacterID: f.currentCharacterID,
		Characters:         f.characters,
	}, nil
}

type fakeCurrentCharacterReader struct {
	mu    sync.Mutex
	calls int
	fn    func(ctx context.Context, primaryMembershipID int64, membershipType int64, includeCompRank bool) (LiveCharacterProfile, error)
}

func (f *fakeCurrentCharacterReader) ResolveCurrentCharacter(
	ctx context.Context,
	primaryMembershipID int64,
	membershipType int64,
	includeCompRank bool,
) (LiveCharacterProfile, error) {
	f.mu.Lock()
	f.calls++
	f.mu.Unlock()
	if f.fn != nil {
		return f.fn(ctx, primaryMembershipID, membershipType, includeCompRank)
	}
	return LiveCharacterProfile{}, ErrDestinyUnavailable
}

type fakeSessionStore struct {
	activeSummaries    []ActiveSession
	activeSummaryErr   error
	activeSummaryCalls int
	capturedSummaryIDs []string

	activeDocs      []Session
	activeDocsErr   error
	activeDocsCalls int
	capturedDocsIDs []string

	createErr     error
	createFn      func(ctx context.Context, sessions []Session) ([]CreateSessionResult, error)
	createCalls   int
	createdDocs   []Session
	nextID        int
	beforeUpgrade func(sessionID string) error
}

func (f *fakeSessionStore) GetSessionByID(_ context.Context, sessionID string) (Session, error) {
	for _, session := range f.activeDocs {
		if session.ID == sessionID {
			return session, nil
		}
	}
	return Session{}, ErrSessionNotFound
}

func (f *fakeSessionStore) EnableCompTrackingIfInactive(_ context.Context, sessionID string, tracking CompTracking) (Session, bool, error) {
	for i, session := range f.activeDocs {
		if session.ID != sessionID {
			continue
		}
		if !session.IsPending() {
			return Session{}, false, ErrSessionNotActive
		}
		if session.TracksComp() {
			return session, false, nil
		}
		session.CompTracking = &tracking
		f.activeDocs[i] = session
		return session, true, nil
	}
	return Session{}, false, ErrSessionNotFound
}

func (f *fakeSessionStore) EnableCompTrackingForActiveSession(ctx context.Context, sessionID string, key SessionKey, tracking CompTracking) (Session, bool, error) {
	if f.beforeUpgrade != nil {
		if err := f.beforeUpgrade(sessionID); err != nil {
			return Session{}, false, err
		}
	}
	var active Session
	for _, session := range f.activeDocs {
		if session.Key() == key && session.IsPending() && (active.ID == "" || session.IsNewerThan(active)) {
			active = session
		}
	}
	if active.ID != sessionID {
		return Session{}, false, ErrSessionNotActive
	}
	return f.EnableCompTrackingIfInactive(ctx, sessionID, tracking)
}

func (f *fakeSessionStore) GetActiveByUserIDs(_ context.Context, userIDs []string) ([]ActiveSession, error) {
	f.activeSummaryCalls++
	f.capturedSummaryIDs = append([]string(nil), userIDs...)
	if f.activeSummaryErr != nil {
		return nil, f.activeSummaryErr
	}
	return f.activeSummaries, nil
}

func (f *fakeSessionStore) GetActiveSessionsByUserIDs(_ context.Context, userIDs []string) ([]Session, error) {
	f.activeDocsCalls++
	f.capturedDocsIDs = append([]string(nil), userIDs...)
	if f.activeDocsErr != nil {
		return nil, f.activeDocsErr
	}
	out := make([]Session, 0, len(f.activeDocs))
	allowed := make(map[string]struct{}, len(userIDs))
	for _, id := range userIDs {
		allowed[id] = struct{}{}
	}
	for _, doc := range f.activeDocs {
		if _, ok := allowed[doc.UserID]; ok {
			out = append(out, doc)
		}
	}
	return out, nil
}

func (f *fakeSessionStore) CreateSessionsIfInactive(ctx context.Context, sessions []Session) ([]CreateSessionResult, error) {
	f.createCalls++
	if f.createFn != nil {
		return f.createFn(ctx, sessions)
	}
	if f.createErr != nil {
		return nil, f.createErr
	}
	results := make([]CreateSessionResult, len(sessions))
	for i, ses := range sessions {
		f.nextID++
		ses.ID = fmt.Sprintf("ses-new-%d", f.nextID)
		results[i] = CreateSessionResult{Session: ses, Created: true}
		f.createdDocs = append(f.createdDocs, ses)
	}
	return results, nil
}

type fakeCompRankReader struct {
	mu    sync.Mutex
	calls int
	fn    func(ctx context.Context, primaryMembershipID int64, membershipType int64, characterID string) (CompRankSnapshot, bool, error)
}

func (f *fakeCompRankReader) GetCompetitiveRank(ctx context.Context, primaryMembershipID int64, membershipType int64, characterID string) (CompRankSnapshot, bool, error) {
	f.mu.Lock()
	f.calls++
	f.mu.Unlock()
	if f.fn != nil {
		return f.fn(ctx, primaryMembershipID, membershipType, characterID)
	}
	return CompRankSnapshot{Points: 5000, DivisionName: "Platinum II"}, true, nil
}

func TestIndexPlayersByMembershipDoesNotMutateInput(t *testing.T) {
	p1 := Player{ID: "u-1", PrimaryMembershipID: "111", MemberID: "m-1"}
	p2 := Player{
		ID:                  "u-2",
		PrimaryMembershipID: "222",
		Memberships:         []Membership{{ID: "alt-222", Type: 2}},
	}

	base := indexPlayersByMembership(nil, p1)
	merged := indexPlayersByMembership(base, p2)

	if len(base) != 2 {
		t.Fatalf("expected original map untouched with 2 keys, got %d: %+v", len(base), base)
	}
	if _, exists := base["222"]; exists {
		t.Fatalf("expected original map not to be mutated with p2 key")
	}
	if len(merged) != 4 || merged["111"].ID != "u-1" || merged["222"].ID != "u-2" || merged["alt-222"].ID != "u-2" {
		t.Fatalf("unexpected merged index: %+v", merged)
	}
}

func TestFireteamServiceGetFireteam(t *testing.T) {
	hunter := Character{ID: "char-1", Class: "Hunter", Light: 2010}
	titan := Character{ID: "char-2", Class: "Titan", Light: 2010}
	warlock := Character{ID: "char-3", Class: "Warlock", Light: 2005}
	t1 := time.Date(2026, 5, 1, 18, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 5, 1, 19, 0, 0, 0, time.UTC)

	caller := Player{
		ID:                  "u-caller",
		MemberID:            "bnet-caller",
		PrimaryMembershipID: "4611686018467484863",
		DisplayName:         "Caller",
		Memberships: []Membership{
			{ID: "4611686018467484863", Type: 3},
			{ID: "4611686018467480000", Type: 1},
		},
		Characters: []Character{hunter},
	}

	t.Run("0 party members returns empty slice without batch user or session queries", func(t *testing.T) {
		users := &fakeUserReader{playersByID: map[string]Player{"u-caller": caller}}
		party := &fakePartyReader{membershipIDs: nil}
		sessions := &fakeSessionStore{}
		svc := NewService(users, party, nil, sessions, nil)

		got, err := svc.GetFireteam(clog.NewContext(context.Background()), "u-caller", false)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got == nil || len(got) != 0 {
			t.Fatalf("expected non-nil empty slice, got %#v", got)
		}
		if users.getPlayerCalls != 1 {
			t.Fatalf("expected 1 caller lookup, got %d", users.getPlayerCalls)
		}
		if users.partyLookupCalls != 0 {
			t.Fatalf("expected 0 party batch lookups, got %d", users.partyLookupCalls)
		}
		if sessions.activeSummaryCalls != 0 {
			t.Fatalf("expected 0 active session lookups, got %d", sessions.activeSummaryCalls)
		}
	})

	t.Run("1 party member (caller solo) reuses caller without redundant user batch query and hydrates active sessions", func(t *testing.T) {
		users := &fakeUserReader{playersByID: map[string]Player{"u-caller": caller}}
		party := &fakePartyReader{
			membershipIDs: []string{caller.PrimaryMembershipID},
		}
		sessions := &fakeSessionStore{
			activeSummaries: []ActiveSession{
				{
					SessionID:   "ses-1",
					UserID:      "u-caller",
					CharacterID: "char-1",
					StartedAt:   t1,
					TrackComp:   true,
				},
			},
		}
		svc := NewService(users, party, nil, sessions, nil)

		got, err := svc.GetFireteam(clog.NewContext(context.Background()), "u-caller", false)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if party.calls != 1 || party.capturedPMID != 4611686018467484863 || party.capturedPMType != 3 {
			t.Fatalf("unexpected Bungie GetPartyMembershipIDs call: calls=%d pmID=%d type=%d", party.calls, party.capturedPMID, party.capturedPMType)
		}
		if users.getPlayerCalls != 1 {
			t.Fatalf("expected 1 caller lookup, got %d", users.getPlayerCalls)
		}
		if users.partyLookupCalls != 0 {
			t.Fatalf("expected 0 extra party user queries when only caller is in party, got %d", users.partyLookupCalls)
		}
		if sessions.activeSummaryCalls != 1 || !reflect.DeepEqual(sessions.capturedSummaryIDs, []string{"u-caller"}) {
			t.Fatalf("expected 1 active session query for [u-caller], got calls=%d ids=%v", sessions.activeSummaryCalls, sessions.capturedSummaryIDs)
		}
		if len(got) != 1 || got[0].ID != "u-caller" || len(got[0].ActiveSessions) != 1 {
			t.Fatalf("expected 1 active session on caller, got %+v", got)
		}
		ses := got[0].ActiveSessions[0]
		if ses.SessionID != "ses-1" || ses.CharacterID != "char-1" || !ses.StartedAt.Equal(t1) || !ses.TrackComp {
			t.Fatalf("unexpected active session payload: %+v", ses)
		}
	})

	t.Run("non-Cross-Save caller matched via secondary linked membership in Player.Memberships", func(t *testing.T) {
		users := &fakeUserReader{playersByID: map[string]Player{"u-caller": caller}}
		party := &fakePartyReader{
			membershipIDs: []string{" 4611686018467480000 "},
		}
		sessions := &fakeSessionStore{}
		svc := NewService(users, party, nil, sessions, nil)

		got, err := svc.GetFireteam(clog.NewContext(context.Background()), "u-caller", false)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if users.partyLookupCalls != 0 {
			t.Fatalf("expected 0 party batch lookups when secondary caller membership matches locally, got %d", users.partyLookupCalls)
		}
		if len(got) != 1 || got[0].ID != "u-caller" {
			t.Fatalf("expected caller matched via linked membership, got %+v", got)
		}
	})

	t.Run("multiple party members uses 1 batched user lookup, trims whitespace, deduplicates lookupIDs, and preserves order", func(t *testing.T) {
		mate1 := Player{
			ID:                  "u-mate1",
			MemberID:            "bnet-mate1",
			PrimaryMembershipID: "4611686018467484001",
			DisplayName:         "MateOne",
			Memberships:         []Membership{{ID: "4611686018467484001", Type: 3}, {ID: "alt-mate1", Type: 2}},
			Characters:          []Character{titan},
		}
		mate2 := Player{
			ID:                  "u-mate2",
			MemberID:            "bnet-mate2",
			PrimaryMembershipID: "4611686018467484002",
			DisplayName:         "MateTwo",
			Characters:          nil,
		}
		mate3ByMemberID := Player{
			ID:                  "u-mate3",
			MemberID:            "999000333",
			PrimaryMembershipID: "4611686018467484003",
			DisplayName:         "MateThree",
			Characters:          []Character{warlock},
		}

		users := &fakeUserReader{
			playersByID:  map[string]Player{"u-caller": caller},
			partyPlayers: []Player{mate1, mate2, mate3ByMemberID},
		}
		party := &fakePartyReader{
			membershipIDs: []string{
				" " + caller.PrimaryMembershipID + " ",
				"",
				"   ",
				" " + mate1.PrimaryMembershipID + " ",
				"4611686018499999999",
				mate2.PrimaryMembershipID,
				mate1.PrimaryMembershipID,
				"alt-mate1",
				"999000333",
			},
		}
		sessions := &fakeSessionStore{
			activeSummaries: []ActiveSession{
				{
					SessionID:   "ses-mate1-a",
					UserID:      "u-mate1",
					CharacterID: "char-2",
					StartedAt:   t2,
					TrackComp:   true,
				},
				{
					SessionID:   "ses-mate1-b",
					UserID:      "u-mate1",
					CharacterID: "char-2-alt",
					StartedAt:   t1,
					TrackComp:   false,
				},
				{
					SessionID:   "ses-mate3",
					UserID:      "u-mate3",
					CharacterID: "char-3",
					StartedAt:   t1,
					TrackComp:   false,
				},
			},
		}
		svc := NewService(users, party, nil, sessions, nil)

		got, err := svc.GetFireteam(clog.NewContext(context.Background()), "u-caller", false)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		if users.getPlayerCalls != 1 {
			t.Fatalf("expected exactly 1 caller lookup (no N+1 loop), got %d", users.getPlayerCalls)
		}
		if users.partyLookupCalls != 1 {
			t.Fatalf("expected exactly 1 batched party user lookup, got %d", users.partyLookupCalls)
		}
		wantLookupIDs := []string{
			mate1.PrimaryMembershipID,
			"4611686018499999999",
			mate2.PrimaryMembershipID,
			"alt-mate1",
			"999000333",
		}
		if !reflect.DeepEqual(users.capturedPartyIDs, wantLookupIDs) {
			t.Fatalf("expected trimmed deduplicated lookupIDs %v, got %v", wantLookupIDs, users.capturedPartyIDs)
		}

		if sessions.activeSummaryCalls != 1 {
			t.Fatalf("expected exactly 1 batched active session lookup, got %d", sessions.activeSummaryCalls)
		}
		wantSessionUserIDs := []string{"u-caller", "u-mate1", "u-mate2", "u-mate3"}
		if !reflect.DeepEqual(sessions.capturedSummaryIDs, wantSessionUserIDs) {
			t.Fatalf("expected active session query for %v, got %v", wantSessionUserIDs, sessions.capturedSummaryIDs)
		}

		if len(got) != 4 {
			t.Fatalf("expected 4 matched registered members, got %d: %+v", len(got), got)
		}
		if got[0].ID != "u-caller" || got[0].ActiveSessions == nil || len(got[0].ActiveSessions) != 0 {
			t.Fatalf("expected caller with empty activeSessions slice, got %+v", got[0])
		}
		if got[1].ID != "u-mate1" || len(got[1].ActiveSessions) != 2 {
			t.Fatalf("expected mate1 with 2 active sessions, got %+v", got[1])
		}
		if got[1].ActiveSessions[0].SessionID != "ses-mate1-a" || !got[1].ActiveSessions[0].TrackComp {
			t.Fatalf("unexpected mate1 first session: %+v", got[1].ActiveSessions[0])
		}
		if got[1].ActiveSessions[1].SessionID != "ses-mate1-b" || got[1].ActiveSessions[1].TrackComp {
			t.Fatalf("unexpected mate1 second session: %+v", got[1].ActiveSessions[1])
		}
		if got[2].ID != "u-mate2" || got[2].Characters == nil || got[2].ActiveSessions == nil || len(got[2].ActiveSessions) != 0 {
			t.Fatalf("expected mate2 with empty non-nil characters and activeSessions, got %+v", got[2])
		}
		if got[3].ID != "u-mate3" || got[3].MembershipID != mate3ByMemberID.PrimaryMembershipID || len(got[3].ActiveSessions) != 1 {
			t.Fatalf("expected mate3 with 1 active session, got %+v", got[3])
		}
	})

	t.Run("unregistered-only party skips active session lookup and returns non-nil empty slice", func(t *testing.T) {
		users := &fakeUserReader{
			playersByID:  map[string]Player{"u-caller": caller},
			partyPlayers: []Player{},
		}
		party := &fakePartyReader{
			membershipIDs: []string{"4611686018499999998", "4611686018499999999"},
		}
		sessions := &fakeSessionStore{}
		svc := NewService(users, party, nil, sessions, nil)

		got, err := svc.GetFireteam(clog.NewContext(context.Background()), "u-caller", false)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got == nil || len(got) != 0 {
			t.Fatalf("expected non-nil empty slice, got %#v", got)
		}
		if users.partyLookupCalls != 1 {
			t.Fatalf("expected 1 batched party lookup, got %d", users.partyLookupCalls)
		}
		if sessions.activeSummaryCalls != 0 {
			t.Fatalf("expected 0 active session queries when no party members are registered, got %d", sessions.activeSummaryCalls)
		}
	})

	t.Run("propagates caller ErrUserNotFound without calling Bungie or sessions", func(t *testing.T) {
		users := &fakeUserReader{playersByID: map[string]Player{}}
		party := &fakePartyReader{}
		sessions := &fakeSessionStore{}
		svc := NewService(users, party, nil, sessions, nil)

		_, err := svc.GetFireteam(clog.NewContext(context.Background()), "missing-user", false)
		if !errors.Is(err, ErrUserNotFound) {
			t.Fatalf("expected error wrapping ErrUserNotFound, got %v", err)
		}
		if party.calls != 0 {
			t.Fatalf("expected 0 Bungie calls when caller is not found, got %d", party.calls)
		}
		if sessions.activeSummaryCalls != 0 {
			t.Fatalf("expected 0 session calls when caller is not found, got %d", sessions.activeSummaryCalls)
		}
	})

	t.Run("allows a 5s Bungie response", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			users := &fakeUserReader{playersByID: map[string]Player{"u-caller": caller}}
			party := &fakePartyReader{
				fn: func(ctx context.Context, _ int64, _ int64) (PartySnapshot, error) {
					timer := time.NewTimer(5 * time.Second)
					defer timer.Stop()
					select {
					case <-ctx.Done():
						return PartySnapshot{}, ctx.Err()
					case <-timer.C:
						return PartySnapshot{MembershipIDs: []string{caller.PrimaryMembershipID}}, nil
					}
				},
			}
			svc := NewService(users, party, nil, &fakeSessionStore{}, nil)
			members, err := svc.GetFireteam(clog.NewContext(t.Context()), "u-caller", false)
			if err != nil || len(members) != 1 || members[0].ID != caller.ID {
				t.Fatalf("expected the caller's roster after a 5s lookup, got %v, %v", members, err)
			}
		})
	})

	t.Run("distinguishes the party deadline from upstream unavailability and caller cancellation", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			users := &fakeUserReader{playersByID: map[string]Player{"u-caller": caller}}
			partyDown := &fakePartyReader{err: ErrDestinyUnavailable}
			svcDown := NewService(users, partyDown, nil, &fakeSessionStore{}, nil)
			upstreamCtx := clog.NewContext(t.Context())
			_, err := svcDown.GetFireteam(upstreamCtx, "u-caller", false)
			if !errors.Is(err, ErrDestinyUnavailable) || errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("expected upstream ErrDestinyUnavailable, got %v", err)
			}
			if attrs := fmt.Sprint(clog.BagFromContext(upstreamCtx).Attrs()); !strings.Contains(attrs, "partyLookupTimedOut=false") {
				t.Fatalf("expected upstream unavailability without a timeout, got %s", attrs)
			}

			hangingParty := &fakePartyReader{
				fn: func(ctx context.Context, _ int64, _ int64) (PartySnapshot, error) {
					<-ctx.Done()
					return PartySnapshot{}, context.Cause(ctx)
				},
			}
			svcTimeout := NewService(users, hangingParty, nil, &fakeSessionStore{}, nil)
			timeoutCtx := clog.NewContext(t.Context())
			start := time.Now()
			_, err = svcTimeout.GetFireteam(timeoutCtx, "u-caller", false)
			if !errors.Is(err, ErrDestinyUnavailable) || !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("expected timeout to map to ErrDestinyUnavailable wrapping DeadlineExceeded, got %v", err)
			}
			if elapsed := time.Since(start); elapsed != 6*time.Second {
				t.Fatalf("expected the party lookup to time out after 6s, got %v", elapsed)
			}
			if attrs := fmt.Sprint(clog.BagFromContext(timeoutCtx).Attrs()); !strings.Contains(attrs, "partyLookupTimedOut=true") {
				t.Fatalf("expected a party lookup timeout in the log, got %s", attrs)
			}

			parentCtx, cancelParent := context.WithCancel(clog.NewContext(t.Context()))
			cancelParent()
			_, err = svcTimeout.GetFireteam(parentCtx, "u-caller", false)
			if !errors.Is(err, context.Canceled) || errors.Is(err, ErrDestinyUnavailable) {
				t.Fatalf("expected caller cancellation to propagate context.Canceled, got %v", err)
			}
		})
	})

	t.Run("does not log a shorter Bungie client timeout as a party lookup timeout", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			users := &fakeUserReader{playersByID: map[string]Player{"u-caller": caller}}
			party := &fakePartyReader{
				fn: func(ctx context.Context, _ int64, _ int64) (PartySnapshot, error) {
					clientCtx, cancel := context.WithTimeout(ctx, time.Second)
					defer cancel()
					<-clientCtx.Done()
					return PartySnapshot{}, clientCtx.Err()
				},
			}
			svc := NewService(users, party, nil, &fakeSessionStore{}, nil)
			ctx := clog.NewContext(t.Context())
			_, err := svc.GetFireteam(ctx, "u-caller", false)
			if !errors.Is(err, ErrDestinyUnavailable) || !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("expected the client timeout to map to Destiny unavailable, got %v", err)
			}
			if attrs := fmt.Sprint(clog.BagFromContext(ctx).Attrs()); !strings.Contains(attrs, "partyLookupTimedOut=false") {
				t.Fatalf("expected the client timeout to leave partyLookupTimedOut=false, got %s", attrs)
			}
		})
	})

	t.Run("includeUnregistered returns unrecorded Bungie party members in party order and skips blank membershipIds", func(t *testing.T) {
		mate1 := Player{
			ID:                  "u-mate1",
			MemberID:            "bnet-mate1",
			PrimaryMembershipID: "4611686018467484001",
			DisplayName:         "MateOne",
			Memberships:         []Membership{{ID: "4611686018467484001", Type: 3}},
			Characters:          []Character{titan},
		}
		users := &fakeUserReader{
			playersByID:  map[string]Player{"u-caller": caller},
			partyPlayers: []Player{mate1},
		}
		party := &fakePartyReader{
			partyMembers: []PartyMember{
				{MembershipID: "4611686018499999991", DisplayName: " FirstUnreg "},
				{MembershipID: "   ", DisplayName: "MissingID"},
				{MembershipID: caller.PrimaryMembershipID, DisplayName: "CallerBungieName"},
				{MembershipID: "4611686018499999991", DisplayName: "DuplicateFirstUnreg"},
				{MembershipID: mate1.PrimaryMembershipID, DisplayName: "MateOneBungie"},
				{MembershipID: "4611686018499999992", DisplayName: "SecondUnreg"},
			},
		}
		sessions := &fakeSessionStore{
			activeSummaries: []ActiveSession{
				{SessionID: "ses-caller", UserID: "u-caller", CharacterID: "char-1", StartedAt: t1},
			},
		}
		svc := NewService(users, party, nil, sessions, nil)

		defaultGot, err := svc.GetFireteam(clog.NewContext(t.Context()), "u-caller", false)
		if err != nil {
			t.Fatalf("unexpected error with includeUnregistered=false: %v", err)
		}
		if len(defaultGot) != 2 {
			t.Fatalf("expected 2 registered members when includeUnregistered=false, got %d: %+v", len(defaultGot), defaultGot)
		}
		if !defaultGot[0].Registered || defaultGot[0].ID != "u-caller" || !defaultGot[1].Registered || defaultGot[1].ID != "u-mate1" {
			t.Fatalf("unexpected default registered members: %+v", defaultGot)
		}

		allGot, err := svc.GetFireteam(clog.NewContext(t.Context()), "u-caller", true)
		if err != nil {
			t.Fatalf("unexpected error with includeUnregistered=true: %v", err)
		}
		if len(allGot) != 4 {
			t.Fatalf("expected 4 members (2 registered + 2 unique unrecorded) in party order, got %d: %+v", len(allGot), allGot)
		}

		if allGot[0].Registered || allGot[0].ID != "" || allGot[0].MembershipID != "4611686018499999991" ||
			allGot[0].DisplayName != "FirstUnreg" || allGot[0].Characters == nil || len(allGot[0].Characters) != 0 ||
			allGot[0].ActiveSessions == nil || len(allGot[0].ActiveSessions) != 0 {
			t.Fatalf("unexpected first unrecorded member: %+v", allGot[0])
		}
		if !allGot[1].Registered || allGot[1].ID != "u-caller" || allGot[1].DisplayName != "Caller" || len(allGot[1].ActiveSessions) != 1 {
			t.Fatalf("unexpected caller member: %+v", allGot[1])
		}
		if !allGot[2].Registered || allGot[2].ID != "u-mate1" || allGot[2].DisplayName != "MateOne" {
			t.Fatalf("unexpected registered teammate member: %+v", allGot[2])
		}
		if allGot[3].Registered || allGot[3].ID != "" || allGot[3].MembershipID != "4611686018499999992" ||
			allGot[3].DisplayName != "SecondUnreg" || allGot[3].Characters == nil || len(allGot[3].Characters) != 0 ||
			allGot[3].ActiveSessions == nil || len(allGot[3].ActiveSessions) != 0 {
			t.Fatalf("unexpected trailing unrecorded member: %+v", allGot[3])
		}
	})

	t.Run("StartSession and StartSessions reject blank and unregistered targets cleanly", func(t *testing.T) {
		users := &fakeUserReader{
			playersByID:  map[string]Player{"u-caller": caller},
			partyPlayers: []Player{},
		}
		party := &fakePartyReader{
			membershipIDs: []string{caller.PrimaryMembershipID, "4611686018499999999"},
			partyMembers: []PartyMember{
				{MembershipID: caller.PrimaryMembershipID, DisplayName: "Caller"},
				{MembershipID: "4611686018499999999", DisplayName: "UnregMate"},
			},
		}
		store := &fakeSessionStore{}
		svc := NewService(users, party, nil, store, nil)

		if _, err := svc.StartSession(clog.NewContext(t.Context()), "u-caller", StartSessionTarget{UserID: "   ", CharacterID: "char-1"}, false); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("expected ErrInvalidRequest for blank StartSession target, got %v", err)
		}
		if _, err := svc.StartSession(clog.NewContext(t.Context()), "u-caller", StartSessionTarget{UserID: "4611686018499999999", CharacterID: "char-1"}, false); !errors.Is(err, ErrNotInFireteam) {
			t.Fatalf("expected ErrNotInFireteam for unregistered StartSession target, got %v", err)
		}
		if _, err := svc.StartSessions(clog.NewContext(t.Context()), "u-caller", []StartSessionTarget{{UserID: "  "}}, false); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("expected ErrInvalidRequest for blank StartSessions target, got %v", err)
		}
		if _, err := svc.StartSessions(clog.NewContext(t.Context()), "u-caller", []StartSessionTarget{{UserID: "4611686018499999999"}}, false); !errors.Is(err, ErrNotInFireteam) {
			t.Fatalf("expected ErrNotInFireteam for unregistered StartSessions target, got %v", err)
		}
		if store.createCalls != 0 {
			t.Fatalf("expected zero sessions created for rejected targets, got %d", store.createCalls)
		}
	})

	t.Run("propagates party batch lookup and active session reader errors", func(t *testing.T) {
		usersPartyErr := &fakeUserReader{
			playersByID: map[string]Player{"u-caller": caller},
			partyErr:    errors.New("firestore batch error"),
		}
		partyWithMate := &fakePartyReader{
			membershipIDs: []string{"4611686018467484001"},
		}
		svcPartyErr := NewService(usersPartyErr, partyWithMate, nil, &fakeSessionStore{}, nil)
		if _, err := svcPartyErr.GetFireteam(clog.NewContext(context.Background()), "u-caller", false); err == nil {
			t.Fatal("expected error when party batch lookup fails")
		}

		users := &fakeUserReader{playersByID: map[string]Player{"u-caller": caller}}
		partySolo := &fakePartyReader{
			membershipIDs: []string{caller.PrimaryMembershipID},
		}
		sessionsErr := &fakeSessionStore{activeSummaryErr: errors.New("sessions query failed")}
		svcSesErr := NewService(users, partySolo, nil, sessionsErr, nil)
		if _, err := svcSesErr.GetFireteam(clog.NewContext(context.Background()), "u-caller", false); err == nil {
			t.Fatal("expected error when active session lookup fails")
		}
	})
}

func TestFireteamServiceStartSession(t *testing.T) {
	caller := Player{
		ID:                  "u-caller",
		MemberID:            "bnet-caller",
		PrimaryMembershipID: "4611686018467484863",
		DisplayName:         "Caller",
		Memberships:         []Membership{{ID: "4611686018467484863", Type: 3}},
	}
	mate1 := Player{
		ID:                  "u-mate1",
		MemberID:            "bnet-mate1",
		PrimaryMembershipID: "4611686018467484001",
		DisplayName:         "MateOne",
		Memberships:         []Membership{{ID: "4611686018467484001", Type: 3}},
	}

	t.Run("self-start succeeds offline with 0 Bungie party calls", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			users := &fakeUserReader{playersByID: map[string]Player{"u-caller": caller}}
			party := &fakePartyReader{err: errors.New("should not be called for self")}
			store := &fakeSessionStore{}
			svc := &service{users: users, party: party, sessions: store}

			startedAt := time.Now()
			created, err := svc.StartSession(clog.NewContext(t.Context()), "u-caller", StartSessionTarget{UserID: "u-caller", CharacterID: "char-1"}, false)
			if err != nil {
				t.Fatalf("expected self-start to succeed offline, got %v", err)
			}
			if party.calls != 0 {
				t.Fatalf("expected 0 Bungie party calls for self-start, got %d", party.calls)
			}
			if created.UserID != "u-caller" || created.CharacterID != "char-1" || created.Status != SessionStatusPending {
				t.Fatalf("unexpected created session: %+v", created)
			}
			if created.StartedBy == nil || created.StartedBy.ID != "u-caller" || created.StartedBy.Username != "Caller" {
				t.Fatalf("expected StartedBy populated from caller, got %+v", created.StartedBy)
			}
			if !created.StartedAt.Equal(startedAt) {
				t.Fatalf("StartedAt = %v, want %v", created.StartedAt, startedAt)
			}
		})
	})

	t.Run("non-self target not in Bungie party returns ErrNotInFireteam without creating session", func(t *testing.T) {
		users := &fakeUserReader{
			playersByID:  map[string]Player{"u-caller": caller},
			partyPlayers: []Player{mate1},
		}
		party := &fakePartyReader{membershipIDs: []string{caller.PrimaryMembershipID, mate1.PrimaryMembershipID}}
		store := &fakeSessionStore{}
		svc := NewService(users, party, nil, store, nil)

		_, err := svc.StartSession(clog.NewContext(context.Background()), "u-caller", StartSessionTarget{UserID: "u-stranger", CharacterID: "char-9"}, false)
		if !errors.Is(err, ErrNotInFireteam) {
			t.Fatalf("expected ErrNotInFireteam, got %v", err)
		}
		if party.calls != 1 {
			t.Fatalf("expected 1 Bungie party call, got %d", party.calls)
		}
		if store.activeDocsCalls != 0 || store.createCalls != 0 {
			t.Fatalf("expected 0 store calls on unauthorized target, got active=%d create=%d", store.activeDocsCalls, store.createCalls)
		}
	})

	t.Run("non-self fireteam member succeeds with StartedBy caller and trackComp", func(t *testing.T) {
		users := &fakeUserReader{
			playersByID:  map[string]Player{"u-caller": caller},
			partyPlayers: []Player{mate1},
		}
		party := &fakePartyReader{membershipIDs: []string{caller.PrimaryMembershipID, mate1.PrimaryMembershipID}}
		store := &fakeSessionStore{}
		comp := &fakeCompRankReader{
			fn: func(_ context.Context, pmID int64, pmType int64, charID string) (CompRankSnapshot, bool, error) {
				if pmID != 4611686018467484001 || pmType != 3 || charID != "char-2" {
					t.Errorf("unexpected comp rank lookup args: %d %d %s", pmID, pmType, charID)
				}
				return CompRankSnapshot{Points: 6100, DivisionName: "Adept III"}, true, nil
			},
		}
		svc := NewService(users, party, nil, store, comp)

		created, err := svc.StartSession(clog.NewContext(context.Background()), "u-caller", StartSessionTarget{UserID: "u-mate1", CharacterID: "char-2"}, true)
		if err != nil {
			t.Fatalf("expected fireteam start to succeed, got %v", err)
		}
		if party.calls != 1 {
			t.Fatalf("expected 1 Bungie party call, got %d", party.calls)
		}
		if created.StartedBy == nil || created.StartedBy.ID != "u-caller" || created.StartedBy.Username != "Caller" {
			t.Fatalf("expected StartedBy caller, got %+v", created.StartedBy)
		}
		if created.CompTracking == nil || !created.CompTracking.Enabled || created.CompTracking.Start == nil || created.CompTracking.Start.Points != 6100 {
			t.Fatalf("expected starting comp rank attached, got %+v", created.CompTracking)
		}
	})

	t.Run("returns ErrAlreadyActive when matching character already has a pending session", func(t *testing.T) {
		users := &fakeUserReader{playersByID: map[string]Player{"u-caller": caller}}
		party := &fakePartyReader{}
		store := &fakeSessionStore{
			activeDocs: []Session{
				{ID: "ses-existing", UserID: "u-caller", CharacterID: "char-1", Status: SessionStatusPending},
			},
		}
		svc := NewService(users, party, nil, store, nil)

		_, err := svc.StartSession(clog.NewContext(context.Background()), "u-caller", StartSessionTarget{UserID: "u-caller", CharacterID: "char-1"}, false)
		if !errors.Is(err, ErrAlreadyActive) {
			t.Fatalf("expected ErrAlreadyActive, got %v", err)
		}
		if store.createCalls != 0 {
			t.Fatalf("expected 0 CreateSessions calls when already active, got %d", store.createCalls)
		}
	})
}

func TestFireteamServiceStartSessions(t *testing.T) {
	fixedNow := time.Date(2026, 5, 2, 18, 0, 0, 0, time.UTC)
	caller := Player{
		ID:                  "u-caller",
		MemberID:            "bnet-caller",
		PrimaryMembershipID: "4611686018467484863",
		DisplayName:         "Caller",
		Memberships:         []Membership{{ID: "4611686018467484863", Type: 3}},
	}
	mate1 := Player{
		ID:                  "u-mate1",
		MemberID:            "bnet-mate1",
		PrimaryMembershipID: "4611686018467484001",
		DisplayName:         "MateOne",
		Memberships:         []Membership{{ID: "4611686018467484001", Type: 3}},
	}
	mate2 := Player{
		ID:                  "u-mate2",
		MemberID:            "bnet-mate2",
		PrimaryMembershipID: "4611686018467484002",
		DisplayName:         "MateTwo",
		Memberships:         []Membership{{ID: "4611686018467484002", Type: 2}},
	}

	t.Run("3 members with 1 already active creates 2 with StartedBy caller and returns 1 skipped_active in 1 party call and 1 batched store read/write", func(t *testing.T) {
		existing := Session{
			ID:           "ses-existing-mate1",
			UserID:       "u-mate1",
			CharacterID:  "char-2",
			Status:       SessionStatusPending,
			StartedAt:    fixedNow.Add(-time.Hour),
			AggregateIDs: []string{"agg-1"},
		}
		users := &fakeUserReader{
			playersByID:  map[string]Player{"u-caller": caller},
			partyPlayers: []Player{mate1, mate2},
		}
		party := &fakePartyReader{
			membershipIDs: []string{caller.PrimaryMembershipID, mate1.PrimaryMembershipID, mate2.PrimaryMembershipID},
		}
		store := &fakeSessionStore{activeDocs: []Session{existing}}
		svc := &service{
			users:    users,
			party:    party,
			sessions: store,
		}

		results, err := svc.StartSessions(
			clog.NewContext(context.Background()),
			"u-caller",
			[]StartSessionTarget{
				{UserID: "u-caller", CharacterID: "char-1"},
				{UserID: "u-mate1", CharacterID: "char-2"},
				{UserID: "u-mate2", CharacterID: "char-3"},
				{UserID: "u-mate2", CharacterID: "char-3"},
			},
			false,
		)
		if err != nil {
			t.Fatalf("StartSessions failed: %v", err)
		}
		if party.calls != 1 {
			t.Fatalf("expected 1 Bungie party call, got %d", party.calls)
		}
		if users.partyLookupCalls != 1 {
			t.Fatalf("expected 1 batched user lookup, got %d", users.partyLookupCalls)
		}
		if store.activeDocsCalls != 1 {
			t.Fatalf("expected 1 batched active-session query, got %d", store.activeDocsCalls)
		}
		if store.createCalls != 1 || len(store.createdDocs) != 2 {
			t.Fatalf("expected 1 batched create for 2 sessions, got calls=%d count=%d", store.createCalls, len(store.createdDocs))
		}
		if len(results) != 3 {
			t.Fatalf("expected 3 deduplicated results, got %d", len(results))
		}
		if results[0].Outcome != StartSessionOutcomeStarted || results[0].UserID != "u-caller" || results[0].Session.StartedBy == nil || results[0].Session.StartedBy.ID != "u-caller" {
			t.Fatalf("unexpected first result: %+v", results[0])
		}
		if results[1].Outcome != StartSessionOutcomeSkippedActive || results[1].Session.ID != "ses-existing-mate1" {
			t.Fatalf("unexpected second result: %+v", results[1])
		}
		if results[2].Outcome != StartSessionOutcomeStarted || results[2].UserID != "u-mate2" || results[2].Session.StartedBy == nil || results[2].Session.StartedBy.Username != "Caller" {
			t.Fatalf("unexpected third result: %+v", results[2])
		}
	})

	t.Run("mixed start and exact upgrade report distinct outcomes on retry", func(t *testing.T) {
		existing := Session{
			ID: "existing", UserID: mate1.ID, CharacterID: "active-guardian",
			Status: SessionStatusPending, StartedAt: fixedNow,
		}
		users := &fakeUserReader{playersByID: map[string]Player{caller.ID: caller}, partyPlayers: []Player{mate1}}
		party := &fakePartyReader{membershipIDs: []string{caller.PrimaryMembershipID, mate1.PrimaryMembershipID}}
		store := &fakeSessionStore{activeDocs: []Session{existing}}
		svc := &service{users: users, party: party, sessions: store}
		ctx := clog.NewContext(t.Context())
		upgrade := StartSessionTarget{UserID: mate1.ID, CharacterID: existing.CharacterID, ExpectedSessionID: existing.ID}
		results, err := svc.StartSessions(ctx, caller.ID, []StartSessionTarget{
			upgrade,
			{UserID: caller.ID, CharacterID: "new-guardian"},
			upgrade,
		}, false)
		if err != nil || len(results) != 2 {
			t.Fatalf("mixed results = %+v, %v", results, err)
		}
		if got := results[0]; got.Outcome != StartSessionOutcomeCompTrackingEnabled || got.Session.ID != existing.ID || !got.Session.TracksComp() {
			t.Fatalf("upgrade result = %+v", got)
		}
		if got := results[1]; got.Outcome != StartSessionOutcomeStarted || got.Session.TracksComp() ||
			len(store.createdDocs) != 1 || store.createdDocs[0].UserID != caller.ID {
			t.Fatalf("legacy start result = %+v, created %+v", got, store.createdDocs)
		}
		repeated, err := svc.StartSessions(ctx, caller.ID, []StartSessionTarget{upgrade}, true)
		if err != nil || len(repeated) != 1 || repeated[0].Outcome != StartSessionOutcomeCompTrackingAlreadyEnabled ||
			repeated[0].Session.ID != existing.ID || !repeated[0].Session.TracksComp() || store.createCalls != 1 {
			t.Fatalf("repeated upgrade = %+v, %v, create calls %d", repeated, err, store.createCalls)
		}
	})

	t.Run("completed legacy row does not hide the starting rank", func(t *testing.T) {
		pending := Session{
			ID: "pending", UserID: caller.ID, CharacterID: "guardian",
			Status: SessionStatusPending, StartedAt: fixedNow,
		}
		completed := pending
		completed.ID = "completed"
		completed.StartedAt = fixedNow.Add(time.Minute)
		completed.CompletedAt = new(fixedNow.Add(2 * time.Minute))
		store := &fakeSessionStore{activeDocs: []Session{pending, completed}}
		ranks := &fakeCompRankReader{}
		svc := &service{
			users:     &fakeUserReader{playersByID: map[string]Player{caller.ID: caller}},
			sessions:  store,
			compRanks: ranks,
		}
		results, err := svc.StartSessions(clog.NewContext(t.Context()), caller.ID, []StartSessionTarget{
			{UserID: caller.ID, CharacterID: pending.CharacterID, ExpectedSessionID: pending.ID},
		}, false)
		if err != nil || len(results) != 1 {
			t.Fatalf("upgrade results = %+v, %v", results, err)
		}
		got := results[0]
		if got.Outcome != StartSessionOutcomeCompTrackingEnabled || got.Session.ID != pending.ID ||
			!got.Session.TracksComp() || got.Session.CompTracking.Start == nil ||
			got.Session.CompTracking.Start.Points != 5000 || ranks.calls != 1 || store.activeDocs[1].TracksComp() {
			t.Fatalf("upgrade result = %+v, tracking = %+v, rank calls = %d", got, got.Session.CompTracking, ranks.calls)
		}
	})

	t.Run("retry preserves sessions committed before an upgrade write failed", func(t *testing.T) {
		first := Session{
			ID: "first", UserID: caller.ID, CharacterID: "first-guardian",
			Status: SessionStatusPending, StartedAt: fixedNow,
		}
		second := first
		second.ID = "second"
		second.CharacterID = "second-guardian"
		store := &fakeSessionStore{activeDocs: []Session{first, second}}
		writeErr := errors.New("upgrade write failed")
		store.beforeUpgrade = func(sessionID string) error {
			if sessionID == second.ID {
				return writeErr
			}
			return nil
		}
		svc := &service{
			users:    &fakeUserReader{playersByID: map[string]Player{caller.ID: caller}},
			sessions: store,
		}
		targets := []StartSessionTarget{
			{UserID: caller.ID, CharacterID: "new-guardian"},
			{UserID: caller.ID, CharacterID: first.CharacterID, ExpectedSessionID: first.ID},
			{UserID: caller.ID, CharacterID: second.CharacterID, ExpectedSessionID: second.ID},
		}
		ctx := clog.NewContext(t.Context())
		results, err := svc.StartSessions(ctx, caller.ID, targets, false)
		if !errors.Is(err, writeErr) || len(results) != 0 || len(store.createdDocs) != 1 ||
			!store.activeDocs[0].TracksComp() || store.activeDocs[1].TracksComp() {
			t.Fatalf("failed request = %+v, %v, created = %+v, active = %+v", results, err, store.createdDocs, store.activeDocs)
		}

		// Expose the newly committed session to the retry's active read.
		started := store.createdDocs[0]
		store.activeDocs = append(store.activeDocs, started)
		store.beforeUpgrade = nil
		results, err = svc.StartSessions(ctx, caller.ID, targets, false)
		if err != nil || len(results) != len(targets) || store.createCalls != 1 {
			t.Fatalf("retry = %+v, %v, create calls = %d", results, err, store.createCalls)
		}
		if results[0].Outcome != StartSessionOutcomeSkippedActive || results[0].Session.ID != started.ID ||
			results[1].Outcome != StartSessionOutcomeCompTrackingAlreadyEnabled || results[1].Session.ID != first.ID ||
			results[2].Outcome != StartSessionOutcomeCompTrackingEnabled || results[2].Session.ID != second.ID {
			t.Fatalf("retry outcomes = %+v", results)
		}
	})

	t.Run("stale upgrade never starts or changes a replacement", func(t *testing.T) {
		existing := Session{
			ID: "expected", UserID: caller.ID, CharacterID: "guardian",
			Status: SessionStatusPending, StartedAt: fixedNow,
		}
		replacement := Session{
			ID: "replacement", UserID: caller.ID, CharacterID: existing.CharacterID,
			Status: SessionStatusPending, StartedAt: fixedNow.Add(time.Minute),
		}
		for _, tt := range []struct {
			name    string
			atWrite []Session
		}{
			{name: "deleted"},
			{name: "ended", atWrite: []Session{{ID: existing.ID, UserID: caller.ID, CharacterID: existing.CharacterID, Status: SessionStatusComplete}}},
			{name: "replaced", atWrite: []Session{existing, replacement}},
			{name: "wrong owner", atWrite: []Session{{ID: existing.ID, UserID: mate1.ID, CharacterID: existing.CharacterID, Status: SessionStatusPending}}},
			{name: "wrong Guardian", atWrite: []Session{{ID: existing.ID, UserID: caller.ID, CharacterID: "other", Status: SessionStatusPending}}},
		} {
			t.Run(tt.name, func(t *testing.T) {
				store := &fakeSessionStore{activeDocs: []Session{existing}}
				store.beforeUpgrade = func(string) error {
					store.activeDocs = tt.atWrite
					return nil
				}
				svc := &service{
					users:    &fakeUserReader{playersByID: map[string]Player{caller.ID: caller}},
					sessions: store,
				}
				results, err := svc.StartSessions(clog.NewContext(t.Context()), caller.ID, []StartSessionTarget{
					{UserID: caller.ID, CharacterID: existing.CharacterID, ExpectedSessionID: existing.ID},
				}, true)
				if err != nil || len(results) != 1 || results[0].Outcome != StartSessionOutcomeStaleSession ||
					results[0].Session.ID != "" || store.createCalls != 0 {
					t.Fatalf("stale upgrade = %+v, %v, create calls %d", results, err, store.createCalls)
				}
				for _, ses := range store.activeDocs {
					if ses.TracksComp() {
						t.Fatalf("stale upgrade changed session %+v", ses)
					}
				}
			})
		}
	})

	t.Run("conflicting start and upgrade intents are rejected", func(t *testing.T) {
		store := &fakeSessionStore{}
		svc := &service{
			users:    &fakeUserReader{playersByID: map[string]Player{caller.ID: caller}},
			sessions: store,
		}
		_, err := svc.StartSessions(clog.NewContext(t.Context()), caller.ID, []StartSessionTarget{
			{UserID: caller.ID, CharacterID: "guardian"},
			{UserID: caller.ID, CharacterID: "guardian", ExpectedSessionID: "expected"},
		}, true)
		if !errors.Is(err, ErrInvalidRequest) || store.createCalls != 0 {
			t.Fatalf("conflicting targets = %v, create calls %d", err, store.createCalls)
		}
	})

	t.Run("self-only bulk start works offline with 0 Bungie party calls", func(t *testing.T) {
		users := &fakeUserReader{playersByID: map[string]Player{"u-caller": caller}}
		party := &fakePartyReader{err: errors.New("should not call Bungie")}
		store := &fakeSessionStore{}
		svc := NewService(users, party, nil, store, nil)

		results, err := svc.StartSessions(
			clog.NewContext(context.Background()),
			"u-caller",
			[]StartSessionTarget{{UserID: "u-caller", CharacterID: "char-1"}},
			false,
		)
		if err != nil {
			t.Fatalf("expected self-only StartSessions to succeed offline, got %v", err)
		}
		if party.calls != 0 {
			t.Fatalf("expected 0 Bungie calls, got %d", party.calls)
		}
		if len(results) != 1 || results[0].Outcome != StartSessionOutcomeStarted {
			t.Fatalf("unexpected results: %+v", results)
		}
	})

	t.Run("trackComp captures ranks for new and skipped active sessions concurrently", func(t *testing.T) {
		existing := Session{
			ID:          "ses-existing-mate1",
			UserID:      "u-mate1",
			CharacterID: "char-2",
			Status:      SessionStatusPending,
			StartedAt:   fixedNow.Add(-time.Hour),
		}
		users := &fakeUserReader{
			playersByID:  map[string]Player{"u-caller": caller},
			partyPlayers: []Player{mate1, mate2},
		}
		party := &fakePartyReader{
			membershipIDs: []string{caller.PrimaryMembershipID, mate1.PrimaryMembershipID, mate2.PrimaryMembershipID},
		}
		store := &fakeSessionStore{activeDocs: []Session{existing}}

		entered := make(chan string, 3)
		release := make(chan struct{})
		comp := &fakeCompRankReader{
			fn: func(_ context.Context, pmID int64, _ int64, charID string) (CompRankSnapshot, bool, error) {
				entered <- charID
				<-release
				if pmID == 4611686018467484002 {
					return CompRankSnapshot{}, false, errors.New("bungie hiccup")
				}
				return CompRankSnapshot{Points: 5820, DivisionName: "Platinum III"}, true, nil
			},
		}

		svc := NewService(users, party, nil, store, comp)
		done := make(chan struct{})
		var (
			results []StartSessionResult
			err     error
		)
		go func() {
			defer close(done)
			results, err = svc.StartSessions(
				clog.NewContext(context.Background()),
				"u-caller",
				[]StartSessionTarget{
					{UserID: "u-caller", CharacterID: "char-1"},
					{UserID: "u-mate1", CharacterID: "char-2"},
					{UserID: "u-mate2", CharacterID: "char-3"},
				},
				true,
			)
		}()

		for range 3 {
			select {
			case <-entered:
			case <-time.After(2 * time.Second):
				t.Fatal("expected starting comp rank fetches to run concurrently")
			}
		}
		close(release)
		<-done

		if err != nil {
			t.Fatalf("expected StartSessions with partial comp rank failure to succeed, got %v", err)
		}
		if comp.calls != 3 {
			t.Fatalf("expected exactly 3 comp rank calls, got %d", comp.calls)
		}
		if results[0].Session.CompTracking == nil || !results[0].Session.CompTracking.Enabled || results[0].Session.CompTracking.Start == nil || results[0].Session.CompTracking.Start.Points != 5820 {
			t.Fatalf("expected caller comp start snapshot, got %+v", results[0].Session.CompTracking)
		}
		if got := results[1]; got.Outcome != StartSessionOutcomeSkippedActive || got.Session.ID != existing.ID ||
			!got.Session.TracksComp() || got.Session.CompTracking.AutoTriggered ||
			got.Session.CompTracking.Start == nil || got.Session.CompTracking.Start.Points != 5820 {
			t.Fatalf("expected mate1 to keep their session and gain manual comp tracking, got %+v", got)
		}
		if results[2].Session.CompTracking == nil || !results[2].Session.CompTracking.Enabled || results[2].Session.CompTracking.Start != nil {
			t.Fatalf("expected mate2 compTracking enabled with nil start after best-effort failure, got %+v", results[2].Session.CompTracking)
		}
	})

	t.Run("already tracked sessions make no create or rank calls", func(t *testing.T) {
		users := &fakeUserReader{playersByID: map[string]Player{"u-caller": caller}}
		party := &fakePartyReader{}
		store := &fakeSessionStore{
			activeDocs: []Session{
				{
					ID: "ses-existing", UserID: "u-caller", CharacterID: "char-1", Status: SessionStatusPending,
					CompTracking: &CompTracking{Enabled: true, AutoTriggered: true, Start: &CompRankSnapshot{Points: 4000}},
				},
			},
		}
		comp := &fakeCompRankReader{}
		svc := NewService(users, party, nil, store, comp)

		results, err := svc.StartSessions(
			clog.NewContext(context.Background()),
			"u-caller",
			[]StartSessionTarget{{UserID: "u-caller", CharacterID: "char-1"}},
			true,
		)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if store.createCalls != 0 || comp.calls != 0 {
			t.Fatalf("expected 0 create and 0 comp calls when all skipped, got create=%d comp=%d", store.createCalls, comp.calls)
		}
		if len(results) != 1 || results[0].Outcome != StartSessionOutcomeSkippedActive {
			t.Fatalf("unexpected results: %+v", results)
		}
	})

	t.Run("returns ErrNotInFireteam when any target is not in caller party or caller is offline", func(t *testing.T) {
		users := &fakeUserReader{
			playersByID:  map[string]Player{"u-caller": caller},
			partyPlayers: []Player{mate1},
		}
		party := &fakePartyReader{membershipIDs: []string{caller.PrimaryMembershipID, mate1.PrimaryMembershipID}}
		store := &fakeSessionStore{}
		svc := NewService(users, party, nil, store, nil)

		_, err := svc.StartSessions(
			clog.NewContext(context.Background()),
			"u-caller",
			[]StartSessionTarget{
				{UserID: "u-caller", CharacterID: "char-1"},
				{UserID: "u-stranger", CharacterID: "char-9"},
			},
			false,
		)
		if !errors.Is(err, ErrNotInFireteam) {
			t.Fatalf("expected ErrNotInFireteam, got %v", err)
		}
		if store.activeDocsCalls != 0 || store.createCalls != 0 {
			t.Fatalf("expected 0 store calls when authorization fails, got active=%d create=%d", store.activeDocsCalls, store.createCalls)
		}

		partyOffline := &fakePartyReader{membershipIDs: nil}
		svcOffline := NewService(users, partyOffline, nil, store, nil)
		_, err = svcOffline.StartSessions(
			clog.NewContext(context.Background()),
			"u-caller",
			[]StartSessionTarget{{UserID: "u-mate1", CharacterID: "char-2"}},
			false,
		)
		if !errors.Is(err, ErrNotInFireteam) {
			t.Fatalf("expected ErrNotInFireteam when caller party is empty, got %v", err)
		}
	})

	t.Run("maps Bungie unavailable and timeout to ErrDestinyUnavailable while preserving caller cancellation", func(t *testing.T) {
		users := &fakeUserReader{playersByID: map[string]Player{"u-caller": caller}}
		store := &fakeSessionStore{}

		svcDown := NewService(users, &fakePartyReader{err: ErrDestinyUnavailable}, nil, store, nil)
		_, err := svcDown.StartSessions(
			clog.NewContext(context.Background()),
			"u-caller",
			[]StartSessionTarget{{UserID: "u-mate1", CharacterID: "char-2"}},
			false,
		)
		if !errors.Is(err, ErrDestinyUnavailable) {
			t.Fatalf("expected ErrDestinyUnavailable, got %v", err)
		}

		partyTimeout := &fakePartyReader{
			fn: func(ctx context.Context, _ int64, _ int64) (PartySnapshot, error) {
				<-ctx.Done()
				return PartySnapshot{}, ctx.Err()
			},
		}
		svcTimeout := &service{
			users:        users,
			party:        partyTimeout,
			sessions:     store,
			partyTimeout: 20 * time.Millisecond,
		}
		_, err = svcTimeout.StartSessions(
			clog.NewContext(context.Background()),
			"u-caller",
			[]StartSessionTarget{{UserID: "u-mate1", CharacterID: "char-2"}},
			false,
		)
		if !errors.Is(err, ErrDestinyUnavailable) || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected ErrDestinyUnavailable wrapping DeadlineExceeded, got %v", err)
		}

		canceledCtx, cancel := context.WithCancel(clog.NewContext(context.Background()))
		cancel()
		_, err = svcTimeout.StartSessions(
			canceledCtx,
			"u-caller",
			[]StartSessionTarget{{UserID: "u-mate1", CharacterID: "char-2"}},
			false,
		)
		if !errors.Is(err, context.Canceled) || errors.Is(err, ErrDestinyUnavailable) {
			t.Fatalf("expected caller cancellation to propagate context.Canceled, got %v", err)
		}
	})

	t.Run("validates empty members, >12 members cap, blank fields, and missing caller", func(t *testing.T) {
		users := &fakeUserReader{playersByID: map[string]Player{}}
		store := &fakeSessionStore{}
		svc := NewService(users, &fakePartyReader{}, nil, store, nil)

		if _, err := svc.StartSessions(clog.NewContext(context.Background()), "u-caller", nil, false); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("expected ErrInvalidRequest on empty targets, got %v", err)
		}
		tooMany := make([]StartSessionTarget, maxStartSessionTargets+1)
		for i := range tooMany {
			tooMany[i] = StartSessionTarget{UserID: "u-caller", CharacterID: fmt.Sprintf("char-%d", i)}
		}
		if _, err := svc.StartSessions(clog.NewContext(context.Background()), "u-caller", tooMany, false); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("expected ErrInvalidRequest when exceeding %d targets, got %v", maxStartSessionTargets, err)
		}
		if _, err := svc.StartSessions(clog.NewContext(context.Background()), "u-caller", []StartSessionTarget{{UserID: "u-caller", CharacterID: "  "}}, false); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("expected ErrInvalidRequest on blank characterId, got %v", err)
		}
		if _, err := svc.StartSessions(clog.NewContext(context.Background()), "missing", []StartSessionTarget{{UserID: "missing", CharacterID: "char-1"}}, false); !errors.Is(err, ErrUserNotFound) {
			t.Fatalf("expected ErrUserNotFound for missing caller, got %v", err)
		}
	})

	t.Run("canonicalizes alias actorId to caller.ID across StartSession and StartSessions", func(t *testing.T) {
		aliasID := caller.PrimaryMembershipID
		existing := Session{
			ID:          "ses-existing-canonical",
			UserID:      caller.ID,
			CharacterID: "char-active",
			Status:      SessionStatusPending,
			StartedAt:   fixedNow.Add(-time.Hour),
		}
		users := &fakeUserReader{
			playersByID: map[string]Player{
				aliasID:   caller,
				caller.ID: caller,
			},
		}
		party := &fakePartyReader{err: errors.New("should not call Bungie for self alias")}
		store := &fakeSessionStore{activeDocs: []Session{existing}}
		svc := &service{users: users, party: party, sessions: store}

		if _, err := svc.StartSession(
			clog.NewContext(context.Background()),
			aliasID,
			StartSessionTarget{UserID: aliasID, CharacterID: "char-active"},
			false,
		); !errors.Is(err, ErrAlreadyActive) {
			t.Fatalf("expected ErrAlreadyActive when existing session is stored under canonical caller.ID, got %v", err)
		}

		created, err := svc.StartSession(
			clog.NewContext(context.Background()),
			aliasID,
			StartSessionTarget{UserID: aliasID, CharacterID: "char-new"},
			false,
		)
		if err != nil {
			t.Fatalf("unexpected error creating session via alias actorID: %v", err)
		}
		if created.UserID != caller.ID {
			t.Fatalf("expected created session UserID=%q, got %q", caller.ID, created.UserID)
		}

		results, err := svc.StartSessions(
			clog.NewContext(context.Background()),
			aliasID,
			[]StartSessionTarget{
				{UserID: aliasID, CharacterID: "char-active"},
				{UserID: caller.ID, CharacterID: "char-active"},
				{UserID: aliasID, CharacterID: "char-bulk"},
				{UserID: caller.ID, CharacterID: "char-bulk"},
			},
			false,
		)
		if err != nil {
			t.Fatalf("unexpected error in StartSessions via alias actorID: %v", err)
		}
		if len(results) != 2 {
			t.Fatalf("expected alias + canonical pairs deduplicated to 2 results, got %d: %+v", len(results), results)
		}
		if results[0].Outcome != StartSessionOutcomeSkippedActive || results[0].UserID != caller.ID || results[0].Session.ID != "ses-existing-canonical" {
			t.Fatalf("unexpected first canonical result: %+v", results[0])
		}
		if results[1].Outcome != StartSessionOutcomeStarted || results[1].UserID != caller.ID || results[1].Session.UserID != caller.ID {
			t.Fatalf("unexpected second canonical result: %+v", results[1])
		}
		if party.calls != 0 {
			t.Fatalf("expected 0 Bungie party calls for self alias requests, got %d", party.calls)
		}
	})

	t.Run("bounds starting comp rank fetch with timeout and degrades cleanly to Start: nil", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			users := &fakeUserReader{playersByID: map[string]Player{"u-caller": caller}}
			store := &fakeSessionStore{}
			hangingComp := &fakeCompRankReader{
				fn: func(ctx context.Context, _ int64, _ int64, _ string) (CompRankSnapshot, bool, error) {
					<-ctx.Done()
					return CompRankSnapshot{}, false, ctx.Err()
				},
			}
			svc := &service{
				users:        users,
				party:        &fakePartyReader{},
				sessions:     store,
				compRanks:    hangingComp,
				partyTimeout: 20 * time.Millisecond,
			}

			ses, err := svc.StartSession(
				clog.NewContext(t.Context()),
				"u-caller",
				StartSessionTarget{UserID: "u-caller", CharacterID: "char-1"},
				true,
			)
			if err != nil {
				t.Fatalf("expected StartSession to degrade gracefully on comp rank timeout, got %v", err)
			}
			if ses.CompTracking == nil || !ses.CompTracking.Enabled || ses.CompTracking.Start != nil {
				t.Fatalf("expected CompTracking{Enabled: true, Start: nil}, got %+v", ses.CompTracking)
			}

			results, err := svc.StartSessions(
				clog.NewContext(t.Context()),
				"u-caller",
				[]StartSessionTarget{{UserID: "u-caller", CharacterID: "char-2"}},
				true,
			)
			if err != nil {
				t.Fatalf("expected StartSessions to degrade gracefully on comp rank timeout, got %v", err)
			}
			if len(results) != 1 || results[0].Session.CompTracking == nil || !results[0].Session.CompTracking.Enabled || results[0].Session.CompTracking.Start != nil {
				t.Fatalf("expected bulk CompTracking{Enabled: true, Start: nil}, got %+v", results)
			}
		})
	})

	t.Run("handles concurrent double-click race returned by CreateSessionsIfInactive", func(t *testing.T) {
		winningSession := Session{
			ID:          "ses-race-winner",
			UserID:      "u-caller",
			CharacterID: "char-1",
			Status:      SessionStatusPending,
			StartedAt:   fixedNow,
		}
		users := &fakeUserReader{playersByID: map[string]Player{"u-caller": caller}}
		store := &fakeSessionStore{
			createFn: func(_ context.Context, _ []Session) ([]CreateSessionResult, error) {
				return []CreateSessionResult{{Session: winningSession, Created: false}}, nil
			},
		}
		svc := NewService(users, &fakePartyReader{}, nil, store, nil)

		if _, err := svc.StartSession(
			clog.NewContext(context.Background()),
			"u-caller",
			StartSessionTarget{UserID: "u-caller", CharacterID: "char-1"},
			false,
		); !errors.Is(err, ErrAlreadyActive) {
			t.Fatalf("expected ErrAlreadyActive on StartSession race, got %v", err)
		}

		results, err := svc.StartSessions(
			clog.NewContext(context.Background()),
			"u-caller",
			[]StartSessionTarget{{UserID: "u-caller", CharacterID: "char-1"}},
			false,
		)
		if err != nil {
			t.Fatalf("unexpected error on StartSessions race: %v", err)
		}
		if len(results) != 1 || results[0].Outcome != StartSessionOutcomeSkippedActive || results[0].Session.ID != "ses-race-winner" {
			t.Fatalf("expected skipped_active with winning session on race, got %+v", results)
		}
	})
}

func TestGetFireteamSortsActiveSessionsNewestFirstWithIDTieBreaker(t *testing.T) {
	t1 := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	caller := Player{
		ID:                  "u-caller",
		PrimaryMembershipID: "4611686018467484863",
		DisplayName:         "Caller",
		Memberships:         []Membership{{ID: "4611686018467484863", Type: 3}},
	}
	users := &fakeUserReader{playersByID: map[string]Player{"u-caller": caller}}
	party := &fakePartyReader{membershipIDs: []string{caller.PrimaryMembershipID}}
	store := &fakeSessionStore{
		activeSummaries: []ActiveSession{
			{SessionID: "ses-older", UserID: "u-caller", CharacterID: "c1", StartedAt: t1},
			{SessionID: "ses-tie-b", UserID: "u-caller", CharacterID: "c2", StartedAt: t2},
			{SessionID: "ses-tie-a", UserID: "u-caller", CharacterID: "c3", StartedAt: t2},
		},
	}
	svc := NewService(users, party, nil, store, nil)

	members, err := svc.GetFireteam(clog.NewContext(context.Background()), "u-caller", false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(members) != 1 || len(members[0].ActiveSessions) != 3 {
		t.Fatalf("unexpected members: %+v", members)
	}
	gotIDs := []string{
		members[0].ActiveSessions[0].SessionID,
		members[0].ActiveSessions[1].SessionID,
		members[0].ActiveSessions[2].SessionID,
	}
	wantIDs := []string{"ses-tie-a", "ses-tie-b", "ses-older"}
	if !reflect.DeepEqual(gotIDs, wantIDs) {
		t.Fatalf("expected active sessions sorted %v, got %v", wantIDs, gotIDs)
	}
}

func TestEnableCompTracking(t *testing.T) {
	owner := Player{ID: "owner", PrimaryMembershipID: "111", Memberships: []Membership{{ID: "111", Type: 3}}}
	mate := Player{ID: "mate", PrimaryMembershipID: "222", Memberships: []Membership{{ID: "222", Type: 3}}}
	session := Session{ID: "session", UserID: owner.ID, CharacterID: "char", Status: SessionStatusPending}
	for _, tt := range []struct {
		name       string
		actor      string
		sessionID  string
		complete   bool
		tracking   *CompTracking
		inParty    bool
		partyErr   error
		rankErr    error
		wantErr    error
		partyCalls int
		rankCalls  int
		wantPoints int
	}{
		{name: "owner", actor: owner.ID, sessionID: session.ID, rankCalls: 1, wantPoints: 5150},
		{name: "teammate", actor: mate.ID, sessionID: session.ID, inParty: true, partyCalls: 1, rankCalls: 1, wantPoints: 5150},
		{name: "already enabled", actor: owner.ID, sessionID: session.ID, tracking: &CompTracking{
			Enabled: true, AutoTriggered: true, Start: &CompRankSnapshot{Points: 4000},
		}, wantPoints: 4000},
		{name: "rank unavailable", actor: owner.ID, sessionID: session.ID, rankErr: ErrDestinyUnavailable, rankCalls: 1},
		{name: "missing caller", sessionID: session.ID, wantErr: ErrUnauthorized},
		{name: "unknown caller", actor: "missing", sessionID: session.ID, wantErr: ErrUserNotFound},
		{name: "unknown session", actor: owner.ID, sessionID: "missing", wantErr: ErrSessionNotFound},
		{name: "completed", actor: owner.ID, sessionID: session.ID, complete: true, wantErr: ErrSessionNotActive},
		{name: "outside party", actor: mate.ID, sessionID: session.ID, wantErr: ErrNotInFireteam, partyCalls: 1},
		{name: "party unavailable", actor: mate.ID, sessionID: session.ID, partyErr: ErrDestinyUnavailable, wantErr: ErrDestinyUnavailable, partyCalls: 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			seed := session
			seed.CompTracking = tt.tracking
			if tt.complete {
				// Legacy documents may still say pending after completion.
				seed.CompletedAt = new(time.Now())
			}
			users := &fakeUserReader{playersByID: map[string]Player{owner.ID: owner, mate.ID: mate}}
			party := &fakePartyReader{err: tt.partyErr}
			if tt.inParty {
				party.membershipIDs = []string{owner.PrimaryMembershipID, mate.PrimaryMembershipID}
				users.partyPlayers = []Player{owner}
			}
			ranks := &fakeCompRankReader{fn: func(_ context.Context, id, kind int64, characterID string) (CompRankSnapshot, bool, error) {
				if id != 111 || kind != 3 || characterID != seed.CharacterID {
					t.Errorf("rank lookup targeted the wrong player: %d %d %s", id, kind, characterID)
				}
				return CompRankSnapshot{Points: 5150}, tt.rankErr == nil, tt.rankErr
			}}
			store := &fakeSessionStore{activeDocs: []Session{seed}}
			svc := NewService(users, party, nil, store, ranks)
			got, err := svc.EnableCompTracking(clog.NewContext(t.Context()), tt.actor, tt.sessionID)
			if !errors.Is(err, tt.wantErr) || party.calls != tt.partyCalls || ranks.calls != tt.rankCalls {
				t.Fatalf("got error %v, %d party calls, %d rank calls", err, party.calls, ranks.calls)
			}
			if err != nil {
				return
			}
			if got.ID != seed.ID || !got.TracksComp() || !reflect.DeepEqual(got.CompTracking, store.activeDocs[0].CompTracking) {
				t.Fatalf("expected updated session and persisted tracking, got %+v", got)
			}
			if got.CompTracking.AutoTriggered != (tt.tracking != nil && tt.tracking.AutoTriggered) {
				t.Fatalf("unexpected activation source: %+v", got.CompTracking)
			}
			start := got.CompTracking.Start
			if (tt.wantPoints == 0 && start != nil) || (tt.wantPoints != 0 && (start == nil || start.Points != tt.wantPoints)) {
				t.Fatalf("got start %+v, want %d points", start, tt.wantPoints)
			}
		})
	}
}
