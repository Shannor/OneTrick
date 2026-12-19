package firestore

import (
	"os"
	"testing"
	"time"

	"oneTrick/core/domain"
	"oneTrick/core/gamemode"

	"cloud.google.com/go/firestore"
)

func TestFirestoreEmulatorLoadoutSessions(t *testing.T) {
	if os.Getenv("FIRESTORE_EMULATOR_HOST") == "" {
		t.Skip("FIRESTORE_EMULATOR_HOST is required")
	}
	ctx := t.Context()
	db, err := firestore.NewClient(ctx, "gruntt-destiny-test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	prefix := "ot2-" + db.Collection(aggregatesCollection).NewDoc().ID
	charOwner := prefix + "-char-owner"
	charMate := prefix + "-char-mate"
	snapOwner := prefix + "-snap-owner"
	snapMate := prefix + "-snap-mate"
	sesActive := prefix + "-ses-active"
	sesDone := prefix + "-ses-done"
	sesMate := prefix + "-ses-mate"
	aggShared := prefix + "-agg-shared"
	aggNoMatch := prefix + "-agg-nomatch"
	aggLegacyMode := prefix + "-agg-legacy"
	aggSolo := prefix + "-agg-solo"

	t.Cleanup(func() {
		for _, id := range []string{aggShared, aggNoMatch, aggLegacyMode, aggSolo} {
			_, _ = db.Collection(aggregatesCollection).Doc(id).Delete(ctx)
		}
		for _, id := range []string{sesActive, sesDone, sesMate} {
			_, _ = db.Collection(sessionsCollection).Doc(id).Delete(ctx)
		}
	})

	now := time.Now().UTC().Truncate(time.Second)
	for _, ses := range []domain.Session{
		{
			ID:           sesDone,
			UserID:       prefix + "-user",
			CharacterID:  charOwner,
			Status:       domain.SessionStatusComplete,
			StartedAt:    now.Add(-2 * time.Hour),
			AggregateIDs: []string{aggShared},
			Summary: &domain.SessionSummary{
				TotalMatches: 1,
				Wins:         1,
				Kills:        12,
				Deaths:       4,
				Companions: []domain.SessionCompanion{
					{UserID: prefix + "-mate", DisplayName: "Mate#1234", SharedMatches: 1},
				},
			},
		},
		{
			ID:          sesActive,
			UserID:      prefix + "-user",
			CharacterID: charOwner,
			Status:      domain.SessionStatusPending,
			StartedAt:   now.Add(-1 * time.Hour),
		},
		{
			ID:          sesMate,
			UserID:      prefix + "-mate",
			CharacterID: charMate,
			Status:      domain.SessionStatusComplete,
			StartedAt:   now.Add(-3 * time.Hour),
		},
	} {
		if _, err := db.Collection(sessionsCollection).Doc(ses.ID).Set(ctx, toSessionDoc(ses)); err != nil {
			t.Fatal(err)
		}
	}

	aggStore := NewAggregateStore(db)
	statsStore := NewStatsStore(db)
	sessionStore := NewSessionStore(db)

	// Shared fireteam aggregate: teammate's sessionId must NEVER leak onto owner.
	if _, err := aggStore.Create(ctx, domain.Aggregate{
		ID:           aggShared,
		SessionIDs:   []string{sesDone, sesMate},
		CharacterIDs: []string{charOwner, charMate},
		SnapshotIDs:  []string{snapOwner, snapMate},
		ActivityDetails: domain.ActivityInfo{
			EstimatedGameMode: gamemode.Trials,
		},
		SnapshotLinks: map[string]domain.SnapshotLink{
			charOwner: {CharacterID: charOwner, SnapshotID: snapOwner, SessionID: sesDone, ConfidenceLevel: domain.ConfidenceHigh},
			charMate:  {CharacterID: charMate, SnapshotID: snapMate, SessionID: sesMate, ConfidenceLevel: domain.ConfidenceHigh},
		},
		Performance: map[string]domain.Performance{
			charOwner: {PlayerStats: domain.PlayerStats{
				Kills:    domain.StatValuePair{Value: 12, Present: true},
				Deaths:   domain.StatValuePair{Value: 4, Present: true},
				Assists:  domain.StatValuePair{Value: 3, Present: true},
				Standing: domain.StatValuePair{Value: 0, Present: true},
			}},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// noMatch confidence link must be excluded.
	if _, err := aggStore.Create(ctx, domain.Aggregate{
		ID:           aggNoMatch,
		SessionIDs:   []string{sesActive},
		CharacterIDs: []string{charOwner},
		SnapshotIDs:  []string{snapOwner},
		ActivityDetails: domain.ActivityInfo{
			EstimatedGameMode: gamemode.Trials,
		},
		SnapshotLinks: map[string]domain.SnapshotLink{
			charOwner: {CharacterID: charOwner, SnapshotID: snapOwner, SessionID: sesActive, ConfidenceLevel: domain.ConfidenceNoMatch},
		},
		Performance: map[string]domain.Performance{
			charOwner: {PlayerStats: domain.PlayerStats{
				Kills:    domain.StatValuePair{Value: 5, Present: true},
				Deaths:   domain.StatValuePair{Value: 5, Present: true},
				Standing: domain.StatValuePair{Value: 1, Present: true},
			}},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Legacy aggregate missing estimatedGameMode resolves via gamemode.ResolveName.
	if _, err := aggStore.Create(ctx, domain.Aggregate{
		ID:           aggLegacyMode,
		SessionIDs:   []string{sesActive},
		CharacterIDs: []string{charOwner},
		SnapshotIDs:  []string{snapOwner},
		ActivityDetails: domain.ActivityInfo{
			Mode:     "Control",
			Activity: "Control: Matchmade",
		},
		SnapshotLinks: map[string]domain.SnapshotLink{
			charOwner: {CharacterID: charOwner, SnapshotID: snapOwner, SessionID: sesActive, ConfidenceLevel: domain.ConfidenceMedium},
		},
		Performance: map[string]domain.Performance{
			charOwner: {PlayerStats: domain.PlayerStats{
				Kills:    domain.StatValuePair{Value: 8, Present: true},
				Deaths:   domain.StatValuePair{Value: 4, Present: true},
				Standing: domain.StatValuePair{Value: 1, Present: true},
			}},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Outside-session match must not appear.
	if _, err := aggStore.Create(ctx, domain.Aggregate{
		ID:           aggSolo,
		CharacterIDs: []string{charOwner},
		SnapshotIDs:  []string{snapOwner},
		ActivityDetails: domain.ActivityInfo{
			EstimatedGameMode: gamemode.Trials,
		},
		SnapshotLinks: map[string]domain.SnapshotLink{
			charOwner: {CharacterID: charOwner, SnapshotID: snapOwner, ConfidenceLevel: domain.ConfidenceHigh},
		},
		Performance: map[string]domain.Performance{
			charOwner: {PlayerStats: domain.PlayerStats{
				Kills:    domain.StatValuePair{Value: 6, Present: true},
				Deaths:   domain.StatValuePair{Value: 2, Present: true},
				Standing: domain.StatValuePair{Value: 0, Present: true},
			}},
		},
	}); err != nil {
		t.Fatal(err)
	}

	allMatches, err := statsStore.ListSnapshotSessionMatches(ctx, charOwner, snapOwner, "")
	if err != nil {
		t.Fatalf("ListSnapshotSessionMatches(\"\") failed: %v", err)
	}
	if len(allMatches) != 2 {
		t.Fatalf("expected 2 valid session matches (excluding teammate, noMatch, solo), got %+v", allMatches)
	}

	qpMatches, err := statsStore.ListSnapshotSessionMatches(ctx, charOwner, snapOwner, gamemode.QuickPlay)
	if err != nil {
		t.Fatalf("ListSnapshotSessionMatches(quickplay) failed: %v", err)
	}
	if len(qpMatches) != 1 || qpMatches[0].SessionID != sesActive || !qpMatches[0].Lost {
		t.Fatalf("unexpected quickplay matches: %+v", qpMatches)
	}

	gotSessions, err := sessionStore.GetByIDs(ctx, []string{sesDone, sesActive, prefix + "-missing", sesDone})
	if err != nil {
		t.Fatalf("SessionStore.GetByIDs failed: %v", err)
	}
	if len(gotSessions) != 2 {
		t.Fatalf("expected 2 existing unique sessions, got %d", len(gotSessions))
	}
	for _, ses := range gotSessions {
		if ses.ID == sesDone && (ses.Summary == nil || len(ses.Summary.Companions) != 1) {
			t.Fatalf("expected sessionSummary + companions decoded on %s, got %+v", sesDone, ses.Summary)
		}
		if ses.ID == sesActive && ses.AggregateIDs == nil {
			t.Fatalf("expected nil aggregateIds normalized to empty slice on %s", sesActive)
		}
	}
}
