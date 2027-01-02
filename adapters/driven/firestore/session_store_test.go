package firestore

import (
	"context"
	"errors"
	"fmt"
	"oneTrick/core/domain"
	corefireteam "oneTrick/core/fireteam"
	coresession "oneTrick/core/session"
	coreticker "oneTrick/core/ticker"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
)

func TestSessionStoreDocRoundTrip(t *testing.T) {
	startedAt := time.Date(2026, 5, 2, 18, 0, 0, 0, time.UTC)
	recordedAt := startedAt.Add(time.Minute)
	updatedAt := startedAt.Add(5 * time.Minute)
	step := 4
	delta := 120

	orig := domain.Session{
		ID:                 "ses-1",
		UserID:             "u-1",
		CharacterID:        "char-1",
		Name:               "Flawless' Goes Brrr",
		Description:        "Trials run",
		Status:             domain.SessionStatusComplete,
		StartedAt:          startedAt,
		StartedBy:          &domain.AuditField{ID: "u-leader", Username: "Leader"},
		AggregateIDs:       []string{"agg-1"},
		LastSeenActivityID: "act-9",
		LastSeenTimestamp:  &recordedAt,
		CompTracking: &domain.CompTracking{
			Enabled:    true,
			PointDelta: &delta,
			Start: &domain.CompRankSnapshot{
				Points:       5800,
				StepIndex:    &step,
				DivisionName: "Platinum III",
				Icon:         "/img/plat.png",
				RecordedAt:   &recordedAt,
			},
		},
		Summary: &domain.SessionSummary{
			TotalMatches:   3,
			Wins:           2,
			Losses:         1,
			Kills:          42,
			HasWeaponKills: true,
			WeaponKills:    24,
			Deaths:         21,
			Assists:        10,
			WinRate:        0.66,
			KDRatio:        2.0,
			KDARatio:       2.24,
			ModesPlayed:    []string{"Competitive"},
			TopWeapons: []domain.SessionWeaponSummary{
				{Name: "Rose", Icon: "/img/rose.png", Kills: 18, PrecisionKills: 12, TierType: 5, TierTypeName: "Legendary"},
			},
			Companions: []domain.SessionCompanion{
				{
					UserID:        "u-2",
					DisplayName:   "Maverick",
					SharedMatches: 2,
					Wins:          2,
					Losses:        0,
					Sessions: []domain.CompanionInstance{
						{
							SessionID:     "ses-2",
							CharacterID:   "char-2",
							Class:         "Titan",
							EmblemURL:     "https://www.bungie.net/emblem-2.jpg",
							SharedMatches: 2,
						},
					},
				},
			},
		},
	}

	doc := toSessionDoc(orig)
	if doc.Status == nil || *doc.Status != "complete" {
		t.Fatalf("expected Firestore status 'complete', got %v", doc.Status)
	}
	if doc.UpdatedAt != nil || doc.LastSnapshotID != "" || doc.LastSnapshotHash != "" || doc.LastSnapshotRecordedAt != nil {
		t.Fatalf("expected zero metadata fields on toSessionDoc, got updatedAt=%v snapID=%q hash=%q recordedAt=%v",
			doc.UpdatedAt, doc.LastSnapshotID, doc.LastSnapshotHash, doc.LastSnapshotRecordedAt)
	}

	got := fromSessionDoc(doc)
	if got.ID != orig.ID || got.UserID != orig.UserID || got.CharacterID != orig.CharacterID {
		t.Fatalf("basic fields mismatch: %+v", got)
	}
	if got.Status != domain.SessionStatusComplete || got.Name != orig.Name || got.Description != orig.Description {
		t.Fatalf("metadata mismatch: %+v", got)
	}
	if got.StartedBy == nil || got.StartedBy.ID != "u-leader" || got.StartedBy.Username != "Leader" {
		t.Fatalf("startedBy mismatch: %+v", got.StartedBy)
	}
	if got.CompTracking == nil || !got.CompTracking.Enabled || got.CompTracking.Start == nil || got.CompTracking.Start.Points != 5800 || *got.CompTracking.Start.StepIndex != 4 {
		t.Fatalf("compTracking mismatch: %+v", got.CompTracking)
	}
	if !got.Summary.Equal(orig.Summary) {
		t.Fatalf("summary mismatch: %+v", got.Summary)
	}
	if len(got.Summary.Companions) != 1 || got.Summary.Companions[0].UserID != "u-2" || len(got.Summary.Companions[0].Sessions) != 1 || got.Summary.Companions[0].Sessions[0].Class != "Titan" {
		t.Fatalf("summary companions mismatch: %+v", got.Summary.Companions)
	}

	doc.UpdatedAt = &updatedAt
	doc.LastSnapshotID = "snap-7"
	doc.LastSnapshotHash = "hash-7"
	doc.LastSnapshotRecordedAt = &recordedAt
	detectedAt := startedAt.Add(10 * time.Minute)
	stagedSnapAt := detectedAt.Add(30 * time.Second)
	compRecordedAt := detectedAt.Add(5 * time.Second)
	compStep := 3
	doc.StagedHandover = toStagedHandoverDoc(&domain.StagedHandover{
		CharacterID:            "char-2",
		DetectedAt:             detectedAt,
		LastSnapshotID:         "snap-char-2",
		LastSnapshotHash:       "hash-char-2",
		LastSnapshotRecordedAt: stagedSnapAt,
		CompRankAtSwap: &domain.CompRankSnapshot{
			Points:       4120,
			StepIndex:    &compStep,
			DivisionName: "Gold III",
			Icon:         "/icons/gold3.png",
			RecordedAt:   &compRecordedAt,
		},
	})
	meta := fromSessionWithMetaDoc(doc)
	if meta.UpdatedAt == nil || !meta.UpdatedAt.Equal(updatedAt) {
		t.Fatalf("updatedAt mismatch: %v", meta.UpdatedAt)
	}
	if meta.LastSnapshotID != "snap-7" || meta.LastSnapshotHash != "hash-7" || !meta.LastSnapshotRecordedAt.Equal(recordedAt) {
		t.Fatalf("snapshot metadata mismatch: %+v", meta)
	}
	if meta.StagedHandover == nil ||
		meta.StagedHandover.CharacterID != "char-2" ||
		!meta.StagedHandover.DetectedAt.Equal(detectedAt) ||
		meta.StagedHandover.LastSnapshotID != "snap-char-2" ||
		meta.StagedHandover.LastSnapshotHash != "hash-char-2" ||
		!meta.StagedHandover.LastSnapshotRecordedAt.Equal(stagedSnapAt) ||
		meta.StagedHandover.CompRankAtSwap == nil ||
		meta.StagedHandover.CompRankAtSwap.Points != 4120 ||
		meta.StagedHandover.CompRankAtSwap.StepIndex == nil ||
		*meta.StagedHandover.CompRankAtSwap.StepIndex != 3 ||
		meta.StagedHandover.CompRankAtSwap.DivisionName != "Gold III" ||
		meta.StagedHandover.CompRankAtSwap.Icon != "/icons/gold3.png" ||
		meta.StagedHandover.CompRankAtSwap.RecordedAt == nil ||
		!meta.StagedHandover.CompRankAtSwap.RecordedAt.Equal(compRecordedAt) {
		t.Fatalf("stagedHandover metadata mismatch: %+v", meta.StagedHandover)
	}
}

func TestSessionStoreEmptyInputs(t *testing.T) {
	store := NewSessionStore(nil)
	ctx := context.Background()

	if _, err := store.Get(ctx, "ses-1"); !errors.Is(err, domain.ErrSessionNotFound) {
		t.Fatalf("expected ErrSessionNotFound from nil-db Get, got %v", err)
	}
	if _, err := store.GetWithMeta(ctx, "ses-1"); !errors.Is(err, domain.ErrSessionNotFound) {
		t.Fatalf("expected ErrSessionNotFound from nil-db GetWithMeta, got %v", err)
	}
	if listed, err := store.List(ctx, coresession.ListFilter{}); err != nil || len(listed) != 0 {
		t.Fatalf("expected empty list, got %+v err=%v", listed, err)
	}
	if completed, err := store.ListCompletedInWindow(ctx, time.Now().Add(-time.Hour), time.Now()); err != nil || len(completed) != 0 {
		t.Fatalf("expected empty completed slice, got %+v err=%v", completed, err)
	}
	if cands, err := store.GetTickCandidates(ctx, time.Now()); err != nil || len(cands) != 0 {
		t.Fatalf("expected empty candidates, got %+v err=%v", cands, err)
	}
	if active, err := store.GetActiveByUserIDs(ctx, nil); err != nil || len(active) != 0 {
		t.Fatalf("expected empty active slice, got %+v err=%v", active, err)
	}
	if docs, err := store.GetActiveSessionsByUserIDs(ctx, []string{}); err != nil || len(docs) != 0 {
		t.Fatalf("expected empty docs slice, got %+v err=%v", docs, err)
	}
	if created, err := store.CreateSessionsIfInactive(ctx, nil); err != nil || len(created) != 0 {
		t.Fatalf("expected empty created slice, got %+v err=%v", created, err)
	}
	if err := store.Delete(ctx, ""); err != nil {
		t.Fatalf("expected nil from empty Delete, got %v", err)
	}
	if err := store.AddAggregateIDs(ctx, "ses-1", nil); err != nil {
		t.Fatalf("expected nil from empty AddAggregateIDs, got %v", err)
	}
}

func TestFirestoreEmulatorSessionStoreFireteamAndConcurrency(t *testing.T) {
	if os.Getenv("FIRESTORE_EMULATOR_HOST") == "" {
		t.Skip("FIRESTORE_EMULATOR_HOST not set; skipping Firestore emulator integration test")
	}

	ctx := context.Background()
	db, err := firestore.NewClient(ctx, "gruntt-destiny-test")
	if err != nil {
		t.Fatalf("failed to create emulator firestore client: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	store := NewSessionStore(db)
	runID := fmt.Sprintf("ft-%d", time.Now().UnixNano())
	userA := "u-a-" + runID
	userB := "u-b-" + runID
	userC := "u-c-" + runID
	base := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)

	var createdIDs []string
	var cleanupMu sync.Mutex
	trackCleanup := func(id string) {
		if id == "" {
			return
		}
		cleanupMu.Lock()
		createdIDs = append(createdIDs, id)
		cleanupMu.Unlock()
	}
	t.Cleanup(func() {
		cleanupMu.Lock()
		defer cleanupMu.Unlock()
		for _, id := range createdIDs {
			_, _ = db.Collection(sessionsCollection).Doc(id).Delete(context.Background())
		}
	})

	completeDocID := "ses-complete-" + runID
	trackCleanup(completeDocID)
	if _, err := db.Collection(sessionsCollection).Doc(completeDocID).Set(ctx, toSessionDoc(domain.Session{
		ID:           completeDocID,
		UserID:       userA,
		CharacterID:  "char-1",
		Status:       domain.SessionStatusComplete,
		StartedAt:    base.Add(-2 * time.Hour),
		AggregateIDs: []string{},
	})); err != nil {
		t.Fatalf("failed seeding completed session: %v", err)
	}

	firstBatch, err := store.CreateSessionsIfInactive(ctx, []domain.Session{
		{
			UserID:       userA,
			CharacterID:  "char-1",
			Status:       domain.SessionStatusPending,
			StartedAt:    base,
			StartedBy:    &domain.AuditField{ID: userA, Username: "Leader"},
			AggregateIDs: []string{},
			CompTracking: &domain.CompTracking{Enabled: true},
		},
		{
			UserID:       userB,
			CharacterID:  "char-2",
			Status:       domain.SessionStatusPending,
			StartedAt:    base.Add(time.Minute),
			StartedBy:    &domain.AuditField{ID: userA, Username: "Leader"},
			AggregateIDs: []string{},
		},
	})
	if err != nil {
		t.Fatalf("CreateSessionsIfInactive first batch failed: %v", err)
	}
	if len(firstBatch) != 2 || !firstBatch[0].Created || !firstBatch[1].Created {
		t.Fatalf("expected 2 created sessions, got %+v", firstBatch)
	}
	trackCleanup(firstBatch[0].Session.ID)
	trackCleanup(firstBatch[1].Session.ID)

	secondBatch, err := store.CreateSessionsIfInactive(ctx, []domain.Session{
		{
			UserID:       userA,
			CharacterID:  "char-1",
			Status:       domain.SessionStatusPending,
			StartedAt:    base.Add(2 * time.Minute),
			AggregateIDs: []string{},
		},
		{
			UserID:       userC,
			CharacterID:  "char-3",
			Status:       domain.SessionStatusPending,
			StartedAt:    base.Add(2 * time.Minute),
			AggregateIDs: []string{},
		},
	})
	if err != nil {
		t.Fatalf("CreateSessionsIfInactive second batch failed: %v", err)
	}
	if len(secondBatch) != 2 || secondBatch[0].Created || secondBatch[0].Session.ID != firstBatch[0].Session.ID {
		t.Fatalf("expected userA/char-1 skipped with existing session %s, got %+v", firstBatch[0].Session.ID, secondBatch[0])
	}
	if !secondBatch[1].Created || secondBatch[1].Session.ID == "" {
		t.Fatalf("expected userC/char-3 created, got %+v", secondBatch[1])
	}
	trackCleanup(secondBatch[1].Session.ID)

	queryUserIDs := make([]string, 0, 35)
	queryUserIDs = append(queryUserIDs, userA)
	for i := range 32 {
		queryUserIDs = append(queryUserIDs, fmt.Sprintf("u-pad-%s-%d", runID, i))
	}
	queryUserIDs = append(queryUserIDs, userB, userC)

	projected, err := store.GetActiveByUserIDs(ctx, queryUserIDs)
	if err != nil {
		t.Fatalf("GetActiveByUserIDs failed: %v", err)
	}
	if len(projected) != 3 {
		t.Fatalf("expected 3 active projected sessions across chunks, got %d: %+v", len(projected), projected)
	}
	byID := make(map[string]domain.ActiveSession, len(projected))
	for _, item := range projected {
		byID[item.SessionID] = item
	}
	if !byID[firstBatch[0].Session.ID].TrackComp || byID[firstBatch[1].Session.ID].TrackComp {
		t.Fatalf("unexpected TrackComp projection values: %+v", byID)
	}

	activeDocs, err := store.GetActiveSessionsByUserIDs(ctx, queryUserIDs)
	if err != nil {
		t.Fatalf("GetActiveSessionsByUserIDs failed: %v", err)
	}
	if len(activeDocs) != 3 {
		t.Fatalf("expected 3 active full session docs, got %d", len(activeDocs))
	}

	raceUser := "u-race-" + runID
	var (
		wg          sync.WaitGroup
		raceResults = make([]corefireteam.CreateSessionResult, 2)
		raceErrs    = make([]error, 2)
	)
	for i := range 2 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			res, err := store.CreateSessionsIfInactive(ctx, []domain.Session{
				{
					UserID:       raceUser,
					CharacterID:  "char-race",
					Status:       domain.SessionStatusPending,
					StartedAt:    base.Add(3 * time.Minute),
					AggregateIDs: []string{},
				},
			})
			raceErrs[idx] = err
			if len(res) > 0 {
				raceResults[idx] = res[0]
			}
		}(i)
	}
	wg.Wait()

	createdCount := 0
	for i := range 2 {
		if raceErrs[i] != nil {
			t.Fatalf("concurrent CreateSessionsIfInactive[%d] failed: %v", i, raceErrs[i])
		}
		trackCleanup(raceResults[i].Session.ID)
		if raceResults[i].Created {
			createdCount++
		}
	}
	if createdCount != 1 {
		t.Fatalf("expected exactly 1 created session under concurrency, got %d: %+v", createdCount, raceResults)
	}
	if raceResults[0].Session.ID == "" || raceResults[0].Session.ID != raceResults[1].Session.ID {
		t.Fatalf("expected both concurrent callers to observe the same winning session ID, got %+v", raceResults)
	}
}

func TestFirestoreEmulatorSessionStore_ListAndCRUD(t *testing.T) {
	if os.Getenv("FIRESTORE_EMULATOR_HOST") == "" {
		t.Skip("FIRESTORE_EMULATOR_HOST not set; skipping Firestore emulator integration test")
	}

	ctx := context.Background()
	db, err := firestore.NewClient(ctx, "gruntt-destiny-test")
	if err != nil {
		t.Fatalf("failed to create emulator firestore client: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	store := NewSessionStore(db)
	runID := fmt.Sprintf("ot30-%d", time.Now().UnixNano())
	userA := "user-a-" + runID
	userB := "user-b-" + runID
	charA1 := "char-a1-" + runID
	charA2 := "char-a2-" + runID
	base := time.Date(2099, 1, 1, 12, 0, 0, 0, time.UTC)

	var seededIDs []string
	t.Cleanup(func() {
		for _, id := range seededIDs {
			_, _ = db.Collection(sessionsCollection).Doc(id).Delete(context.Background())
		}
	})

	seedSession := func(docID string, raw map[string]any) {
		t.Helper()
		seededIDs = append(seededIDs, docID)
		if _, err := db.Collection(sessionsCollection).Doc(docID).Set(ctx, raw); err != nil {
			t.Fatalf("failed to seed session %s: %v", docID, err)
		}
	}

	s1 := "ses-1-" + runID
	s2 := "ses-2-" + runID
	s3 := "ses-3-" + runID
	s4 := "ses-4-" + runID
	s5Pending := "ses-5-pending-" + runID
	s6OtherUser := "ses-6-other-" + runID

	seedSession(s1, map[string]any{
		"id":          s1,
		"userId":      userA,
		"characterId": charA1,
		"status":      string(domain.SessionStatusComplete),
		"startedAt":   base.Add(1 * time.Minute),
	})
	seedSession(s2, map[string]any{
		"id":          s2,
		"userId":      userA,
		"characterId": charA2,
		"status":      string(domain.SessionStatusComplete),
		"startedAt":   base.Add(2 * time.Minute),
	})
	seedSession(s3, map[string]any{
		"userId":      userA,
		"characterId": charA1,
		"status":      string(domain.SessionStatusComplete),
		"startedAt":   base.Add(3 * time.Minute),
	})
	seedSession(s4, map[string]any{
		"id":          s4,
		"userId":      userA,
		"characterId": charA1,
		"status":      string(domain.SessionStatusComplete),
		"startedAt":   base.Add(4 * time.Minute),
		"completedAt": base.Add(30 * time.Minute),
	})
	seedSession(s5Pending, map[string]any{
		"id":           s5Pending,
		"userId":       userA,
		"characterId":  charA1,
		"status":       string(domain.SessionStatusPending),
		"startedAt":    base.Add(5 * time.Minute),
		"compTracking": map[string]any{"enabled": true},
	})
	seedSession(s6OtherUser, map[string]any{
		"id":          s6OtherUser,
		"userId":      userB,
		"characterId": "char-b1-" + runID,
		"status":      string(domain.SessionStatusComplete),
		"startedAt":   base.Add(6 * time.Minute),
	})

	t.Run("uses the document revision to protect a newer summary", func(t *testing.T) {
		snapshot, err := store.GetWithMeta(ctx, s1)
		if err != nil || snapshot.Revision.IsZero() {
			t.Fatalf("expected a session revision, got %v, err=%v", snapshot.Revision, err)
		}
		fresh := &domain.SessionSummary{TotalMatches: 2}
		if err := store.UpdateSummaryIfUnchanged(ctx, s1, fresh, snapshot.Revision, base); err != nil {
			t.Fatalf("update with current revision: %v", err)
		}
		err = store.UpdateSummaryIfUnchanged(ctx, s1, &domain.SessionSummary{TotalMatches: 1}, snapshot.Revision, base)
		if !errors.Is(err, coresession.ErrSessionSummaryStale) {
			t.Fatalf("expected stale revision error, got %v", err)
		}
		session, err := store.Get(ctx, s1)
		if err != nil || session.Summary == nil || session.Summary.TotalMatches != fresh.TotalMatches {
			t.Fatalf("newer summary was not preserved: %+v, err=%v", session.Summary, err)
		}
	})

	t.Run("userId + status filter sorts startedAt DESC and paginates", func(t *testing.T) {
		page0, err := store.List(ctx, coresession.ListFilter{
			UserID: userA,
			Status: domain.SessionStatusComplete,
			Limit:  2,
			Offset: 0,
		})
		if err != nil {
			t.Fatalf("page0 List failed: %v", err)
		}
		if len(page0) != 2 || page0[0].ID != s4 || page0[1].ID != s3 {
			t.Fatalf("expected page0=[%s, %s], got %+v", s4, s3, page0)
		}

		page1, err := store.List(ctx, coresession.ListFilter{
			UserID: userA,
			Status: domain.SessionStatusComplete,
			Limit:  2,
			Offset: 2,
		})
		if err != nil {
			t.Fatalf("page1 List failed: %v", err)
		}
		if len(page1) != 2 || page1[0].ID != s2 || page1[1].ID != s1 {
			t.Fatalf("expected page1=[%s, %s], got %+v", s2, s1, page1)
		}

		page2, err := store.List(ctx, coresession.ListFilter{
			UserID: userA,
			Status: domain.SessionStatusComplete,
			Limit:  2,
			Offset: 4,
		})
		if err != nil {
			t.Fatalf("page2 List failed: %v", err)
		}
		if len(page2) != 0 {
			t.Fatalf("expected empty page2 past end, got %+v", page2)
		}
	})

	t.Run("userId + characterId + status filter", func(t *testing.T) {
		got, err := store.List(ctx, coresession.ListFilter{
			UserID:      userA,
			CharacterID: charA1,
			Status:      domain.SessionStatusComplete,
			Limit:       10,
		})
		if err != nil {
			t.Fatalf("List failed: %v", err)
		}
		if len(got) != 3 || got[0].ID != s4 || got[1].ID != s3 || got[2].ID != s1 {
			t.Fatalf("expected [%s, %s, %s], got %+v", s4, s3, s1, got)
		}
	})

	t.Run("userId only filter includes pending and completed newest-first", func(t *testing.T) {
		got, err := store.List(ctx, coresession.ListFilter{
			UserID: userA,
			Limit:  3,
		})
		if err != nil {
			t.Fatalf("List failed: %v", err)
		}
		if len(got) != 3 || got[0].ID != s5Pending || got[1].ID != s4 || got[2].ID != s3 {
			t.Fatalf("expected [%s, %s, %s], got %+v", s5Pending, s4, s3, got)
		}
	})

	t.Run("status only global feed returns newest completed across users", func(t *testing.T) {
		got, err := store.List(ctx, coresession.ListFilter{
			Status: domain.SessionStatusComplete,
			Limit:  2,
		})
		if err != nil {
			t.Fatalf("List failed: %v", err)
		}
		if len(got) != 2 || got[0].ID != s6OtherUser || got[1].ID != s4 {
			t.Fatalf("expected top 2 global completed [%s, %s], got %+v", s6OtherUser, s4, got)
		}
	})

	t.Run("Get returns ErrSessionNotFound on missing document", func(t *testing.T) {
		_, err := store.Get(ctx, "missing-"+runID)
		if !errors.Is(err, domain.ErrSessionNotFound) {
			t.Fatalf("expected ErrSessionNotFound, got %v", err)
		}
	})

	t.Run("mutations preserve wire schema and GetWithMeta decodes tick metadata", func(t *testing.T) {
		if err := store.UpdateMetadata(ctx, s5Pending, coresession.UpdateInput{
			Name:           "Ranked Grind",
			Description:    "Duo queue",
			HasDescription: true,
		}); err != nil {
			t.Fatalf("UpdateMetadata failed: %v", err)
		}
		seenAt := base.Add(10 * time.Minute)
		if err := store.SetLastActivity(ctx, s5Pending, "act-55", seenAt); err != nil {
			t.Fatalf("SetLastActivity failed: %v", err)
		}
		snapAt := base.Add(11 * time.Minute)
		if err := store.SetLastSnapshot(ctx, s5Pending, domain.SessionCheckInResult{
			SnapshotID: "snap-55", SnapshotHash: "hash-55", SnapshotMetaHash: "meta-55", RecordedAt: snapAt,
		}); err != nil {
			t.Fatalf("SetLastSnapshot failed: %v", err)
		}
		if err := store.SetInitialSnapshot(ctx, s5Pending, domain.SessionCheckInResult{
			SnapshotID: "start-snapshot", SnapshotHash: "start-hash", SnapshotMetaHash: "start-meta", RecordedAt: snapAt.Add(-time.Minute),
		}); err != nil {
			t.Fatalf("SetInitialSnapshot failed: %v", err)
		}
		if err := store.AddAggregateIDs(ctx, s5Pending, []string{"agg-55"}); err != nil {
			t.Fatalf("AddAggregateIDs failed: %v", err)
		}
		delta := 85
		endSnap := domain.CompRankSnapshot{Points: 6100, DivisionName: "Adept III", RecordedAt: &snapAt}
		if err := store.UpdateCompTrackingEnd(ctx, s5Pending, endSnap, &delta); err != nil {
			t.Fatalf("UpdateCompTrackingEnd failed: %v", err)
		}
		sum := &domain.SessionSummary{TotalMatches: 1, Wins: 1, HasWeaponKills: true, ModesPlayed: []string{"Competitive"}}
		if err := store.UpdateSummary(ctx, s5Pending, sum, snapAt); err != nil {
			t.Fatalf("UpdateSummary failed: %v", err)
		}

		withMeta, err := store.GetWithMeta(ctx, s5Pending)
		if err != nil {
			t.Fatalf("GetWithMeta failed: %v", err)
		}
		if withMeta.Session.Name != "Ranked Grind" || withMeta.Session.Description != "Duo queue" {
			t.Fatalf("metadata update mismatch: %+v", withMeta.Session)
		}
		if withMeta.Session.LastSeenActivityID != "act-55" || !slices.Equal(withMeta.Session.AggregateIDs, []string{"agg-55"}) {
			t.Fatalf("activity/aggregate update mismatch: %+v", withMeta.Session)
		}
		if withMeta.LastSnapshotID != "snap-55" || withMeta.LastSnapshotHash != "hash-55" || withMeta.LastSnapshotMetaHash != "meta-55" || !withMeta.LastSnapshotRecordedAt.Equal(snapAt) {
			t.Fatalf("snapshot meta mismatch: %+v", withMeta)
		}
		if withMeta.Session.CompTracking == nil || withMeta.Session.CompTracking.End == nil || withMeta.Session.CompTracking.End.Points != 6100 {
			t.Fatalf("compTracking end mismatch: %+v", withMeta.Session.CompTracking)
		}
		if !withMeta.Session.Summary.Equal(sum) {
			t.Fatalf("summary mismatch: %+v", withMeta.Session.Summary)
		}

		if err := store.UpdateMetadata(ctx, s5Pending, coresession.UpdateInput{
			Description:    "",
			HasDescription: true,
		}); err != nil {
			t.Fatalf("UpdateMetadata clear description failed: %v", err)
		}
		cleared, err := store.Get(ctx, s5Pending)
		if err != nil {
			t.Fatalf("Get after clear description failed: %v", err)
		}
		if cleared.Name != "Ranked Grind" || cleared.Description != "" {
			t.Fatalf("expected name preserved and description cleared, got %+v", cleared)
		}
	})
}

func TestFirestoreEmulatorSessionStore_EnableCompTracking(t *testing.T) {
	if os.Getenv("FIRESTORE_EMULATOR_HOST") == "" {
		t.Skip("FIRESTORE_EMULATOR_HOST not set; skipping Firestore emulator integration test")
	}
	ctx := t.Context()
	db, err := firestore.NewClient(ctx, "gruntt-destiny-test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := NewSessionStore(db)
	now := time.Now()
	seed := func(t *testing.T, completedAt *time.Time) string {
		t.Helper()
		ref := db.Collection(sessionsCollection).NewDoc()
		t.Cleanup(func() { _, _ = ref.Delete(context.Background()) })
		// Deliberately leave status pending to verify the legacy completion field is respected.
		ses := domain.Session{Status: domain.SessionStatusPending, StartedAt: now, CompletedAt: completedAt}
		if _, err := ref.Set(ctx, toSessionDoc(ses)); err != nil {
			t.Fatal(err)
		}
		return ref.ID
	}
	manual := domain.CompTracking{Enabled: true, Start: &domain.CompRankSnapshot{Points: 5100}}
	autoStart := &domain.CompRankSnapshot{Points: 5300}
	cutoff := now.Add(-coresession.CompletedGracePeriod)

	t.Run("auto tick preserves a manual baseline", func(t *testing.T) {
		id := seed(t, nil)
		if _, enabled, err := store.EnableCompTrackingIfInactive(ctx, id, manual); err != nil || !enabled {
			t.Fatalf("manual activation = %v, %v", enabled, err)
		}
		got, enabled, err := store.EnableCompTrackingAuto(ctx, id, autoStart, now.Add(-2*time.Minute), cutoff, []string{"match"})
		if err != nil || enabled || !got.TracksComp() || got.CompTracking.AutoTriggered || got.CompTracking.Start.Points != 5100 ||
			!slices.Equal(got.AggregateIDs, []string{"match"}) {
			t.Fatalf("tick did not preserve the manual baseline: %+v, %v, %v", got, enabled, err)
		}
	})

	t.Run("concurrent writers preserve the winning baseline", func(t *testing.T) {
		id := seed(t, nil)
		type result struct {
			session domain.Session
			enabled bool
			err     error
		}
		results := make(chan result, 2)
		var writers sync.WaitGroup
		writers.Go(func() {
			ses, enabled, err := store.EnableCompTrackingIfInactive(ctx, id, manual)
			results <- result{ses, enabled, err}
		})
		writers.Go(func() {
			ses, enabled, err := store.EnableCompTrackingAuto(ctx, id, autoStart, now.Add(-2*time.Minute), cutoff, []string{"match"})
			results <- result{ses, enabled, err}
		})
		writers.Wait()
		a, b := <-results, <-results
		got, err := store.GetSessionByID(ctx, id)
		if err != nil || a.err != nil || b.err != nil || a.enabled == b.enabled || !got.TracksComp() || got.CompTracking.Start == nil ||
			!slices.Equal(got.AggregateIDs, []string{"match"}) {
			t.Fatalf("got session %+v, activations %+v %+v, error %v", got, a, b, err)
		}
		for _, r := range []result{a, b} {
			if !r.session.TracksComp() || r.session.CompTracking.AutoTriggered != got.CompTracking.AutoTriggered ||
				r.session.CompTracking.Start.Points != got.CompTracking.Start.Points {
				t.Fatalf("activation result differs from persisted winner: %+v vs %+v", r.session.CompTracking, got.CompTracking)
			}
		}
	})

	t.Run("recently completed sessions only allow automatic activation", func(t *testing.T) {
		id := seed(t, new(now.Add(-time.Minute)))
		if _, _, err := store.EnableCompTrackingIfInactive(ctx, id, manual); !errors.Is(err, corefireteam.ErrSessionNotActive) {
			t.Fatalf("manual activation should fail on a completed session, got %v", err)
		}
		if _, enabled, err := store.EnableCompTrackingAuto(ctx, id, autoStart, now.Add(-2*time.Minute), cutoff, []string{"match"}); err != nil || !enabled {
			t.Fatalf("auto activation = %v, %v", enabled, err)
		}
		got, err := store.GetSessionByID(ctx, id)
		if err != nil || !got.TracksComp() || !got.CompTracking.AutoTriggered || got.CompTracking.Start == nil ||
			got.CompTracking.End == nil || got.CompTracking.Start.Points != autoStart.Points || got.CompTracking.End.Points != autoStart.Points ||
			got.CompTracking.PointDelta == nil || *got.CompTracking.PointDelta != 0 {
			t.Fatalf("expected finalized auto tracking, got %+v, %v", got.CompTracking, err)
		}

		// Simulate completion between linking the match and opening the transaction.
		raceID := seed(t, new(now.Add(-3*time.Minute)))
		if _, _, err := store.EnableCompTrackingAuto(ctx, raceID, autoStart, now.Add(-2*time.Minute), cutoff, []string{"later"}); !errors.Is(err, corefireteam.ErrSessionNotActive) {
			t.Fatalf("post-completion match accepted by transaction: %v", err)
		}

		expiredID := seed(t, new(cutoff.Add(-time.Minute)))
		if _, _, err := store.EnableCompTrackingAuto(ctx, expiredID, autoStart, now.Add(-2*time.Minute), cutoff, []string{"match"}); !errors.Is(err, corefireteam.ErrSessionNotActive) {
			t.Fatalf("auto activation should fail outside the grace window, got %v", err)
		}
	})
}

func TestFirestoreEmulatorSessionStore_EnableCompTrackingForActiveSession(t *testing.T) {
	if os.Getenv("FIRESTORE_EMULATOR_HOST") == "" {
		t.Skip("FIRESTORE_EMULATOR_HOST not set")
	}
	ctx := t.Context()
	db, err := firestore.NewClient(ctx, "demo-onetrick-ot91")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := NewSessionStore(db)
	now := time.Now()
	seed := func(t *testing.T, ses domain.Session) *firestore.DocumentRef {
		t.Helper()
		ref := db.Collection(sessionsCollection).NewDoc()
		ses.ID = ref.ID
		if _, err := ref.Set(ctx, toSessionDoc(ses)); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = ref.Delete(context.Background()) })
		return ref
	}
	tracking := domain.CompTracking{Enabled: true, Start: &domain.CompRankSnapshot{Points: 5100}}

	t.Run("replaced, ended, missing, or mismatched sessions cannot be upgraded", func(t *testing.T) {
		original := domain.Session{
			UserID: "stale-owner", CharacterID: "guardian",
			Status: domain.SessionStatusPending, StartedAt: now.Add(-time.Minute),
		}
		originalRef := seed(t, original)
		replacement := original
		replacement.StartedAt = now
		replacementRef := seed(t, replacement)
		ended := original
		ended.CharacterID = "ended-guardian"
		ended.CompletedAt = new(now)
		endedRef := seed(t, ended)
		missingID := db.Collection(sessionsCollection).NewDoc().ID
		for _, target := range []struct {
			id  string
			key domain.SessionKey
		}{
			{id: originalRef.ID, key: original.Key()},
			{id: endedRef.ID, key: ended.Key()},
			{id: missingID, key: original.Key()},
			{id: replacementRef.ID, key: domain.SessionKey{UserID: "other-owner", CharacterID: original.CharacterID}},
			{id: replacementRef.ID, key: domain.SessionKey{UserID: original.UserID, CharacterID: "other-guardian"}},
		} {
			got, enabled, err := store.EnableCompTrackingForActiveSession(ctx, target.id, target.key, tracking)
			if !errors.Is(err, corefireteam.ErrSessionNotActive) || enabled || got.ID != "" {
				t.Fatalf("upgrade %s for %+v = %+v, %v, %v", target.id, target.key, got, enabled, err)
			}
		}
		for _, ref := range []*firestore.DocumentRef{originalRef, replacementRef, endedRef} {
			ses, err := store.GetSessionByID(ctx, ref.ID)
			if err != nil || ses.TracksComp() {
				t.Fatalf("session %s changed: %+v, %v", ref.ID, ses, err)
			}
		}
	})

	t.Run("concurrent exact upgrades report one new activation", func(t *testing.T) {
		pending := domain.Session{
			UserID: "concurrent-owner", CharacterID: "guardian",
			Status: domain.SessionStatusPending, StartedAt: now,
		}
		ref := seed(t, pending)
		type result struct {
			session domain.Session
			enabled bool
			err     error
		}
		results := make(chan result, 2)
		var writers sync.WaitGroup
		for _, points := range []int{5100, 5300} {
			writers.Go(func() {
				input := domain.CompTracking{Enabled: true, Start: &domain.CompRankSnapshot{Points: points}}
				ses, enabled, err := store.EnableCompTrackingForActiveSession(ctx, ref.ID, pending.Key(), input)
				results <- result{session: ses, enabled: enabled, err: err}
			})
		}
		writers.Wait()
		a, b := <-results, <-results
		if a.err != nil || b.err != nil || a.enabled == b.enabled || !a.session.TracksComp() || !b.session.TracksComp() ||
			a.session.CompTracking.Start == nil || b.session.CompTracking.Start == nil ||
			a.session.CompTracking.Start.Points != b.session.CompTracking.Start.Points {
			t.Fatalf("concurrent exact upgrades = %+v and %+v", a, b)
		}
	})

	t.Run("Revision CAS primitives SetStagedHandoverIfUnchanged, CreateHandoverSession, EndSessionIfUnchanged, and DeleteIfUnchanged", func(t *testing.T) {
		var (
			_ coreticker.SessionTickStore        = (*SessionStore)(nil)
			_ coreticker.SessionMaintenanceStore = (*SessionStore)(nil)
		)

		owner := fmt.Sprintf("handover-owner-%d", time.Now().UnixNano())
		sourceRef := seed(t, domain.Session{
			UserID:       owner,
			CharacterID:  "char-a",
			Status:       domain.SessionStatusPending,
			StartedAt:    now,
			StartedBy:    &domain.AuditField{ID: "leader-1", Username: "Leader"},
			AggregateIDs: []string{"agg-a1"},
			CompTracking: &domain.CompTracking{
				Enabled: true,
				Start:   &domain.CompRankSnapshot{Points: 3000, DivisionName: "Gold I"},
			},
		})

		initialMeta, err := store.GetWithMeta(ctx, sourceRef.ID)
		if err != nil || initialMeta.Revision.IsZero() {
			t.Fatalf("expected non-zero initial Revision on GetWithMeta, got meta=%+v err=%v", initialMeta, err)
		}

		detectedAt := now.Add(2 * time.Minute)
		recordedAt := detectedAt.Add(15 * time.Second)
		staged := &domain.StagedHandover{
			CharacterID:            "char-b",
			DetectedAt:             detectedAt,
			LastSnapshotID:         "snap-b-1",
			LastSnapshotHash:       "hash-b-1",
			LastSnapshotRecordedAt: recordedAt,
		}
		if err := store.SetStagedHandoverIfUnchanged(ctx, sourceRef.ID, staged, initialMeta.Revision); err != nil {
			t.Fatalf("SetStagedHandoverIfUnchanged(fresh) failed: %v", err)
		}
		if err := store.SetStagedHandoverIfUnchanged(ctx, sourceRef.ID, staged, initialMeta.Revision); !errors.Is(err, domain.ErrSessionRevisionConflict) {
			t.Fatalf("expected ErrSessionRevisionConflict on stale SetStagedHandoverIfUnchanged, got %v", err)
		}

		meta, err := store.GetWithMeta(ctx, sourceRef.ID)
		if err != nil || meta.StagedHandover == nil || meta.StagedHandover.CharacterID != "char-b" || meta.StagedHandover.LastSnapshotID != "snap-b-1" {
			t.Fatalf("expected persisted StagedHandover on GetWithMeta, got meta=%+v err=%v", meta, err)
		}

		// Clearing with nil removes the field.
		if err := store.SetStagedHandover(ctx, sourceRef.ID, nil); err != nil {
			t.Fatalf("SetStagedHandover(clear) failed: %v", err)
		}
		clearedMeta, err := store.GetWithMeta(ctx, sourceRef.ID)
		if err != nil || clearedMeta.StagedHandover != nil {
			t.Fatalf("expected nil StagedHandover after clear, got meta=%+v err=%v", clearedMeta, err)
		}

		// Stale sourceRevision on CreateHandoverSession rejects without creating S2.
		stagedC := domain.StagedHandover{
			CharacterID:            "char-c",
			DetectedAt:             detectedAt.Add(time.Minute),
			LastSnapshotID:         "snap-c-1",
			LastSnapshotHash:       "hash-c-1",
			LastSnapshotRecordedAt: recordedAt.Add(time.Minute),
		}
		if _, created, err := store.CreateHandoverSession(ctx, sourceRef.ID, initialMeta.Revision, domain.Session{
			UserID:      owner,
			CharacterID: "char-c",
			Status:      domain.SessionStatusPending,
			StartedAt:   stagedC.DetectedAt,
		}, nil, stagedC); !errors.Is(err, domain.ErrSessionRevisionConflict) || created {
			t.Fatalf("expected ErrSessionRevisionConflict on stale CreateHandoverSession, got created=%v err=%v", created, err)
		}
		activeBeforeCreate, err := store.GetActiveByUserIDs(ctx, []string{owner})
		if err != nil || len(activeBeforeCreate) != 1 {
			t.Fatalf("expected no target session created on stale revision, got %+v err=%v", activeBeforeCreate, err)
		}

		// Current sourceRevision creates S2 and stamps TargetSessionID onto S1.
		s2, created, err := store.CreateHandoverSession(ctx, sourceRef.ID, clearedMeta.Revision, domain.Session{
			UserID:      owner,
			CharacterID: "char-c",
			Name:        "Fresh Handover Session",
			Status:      domain.SessionStatusPending,
			StartedAt:   stagedC.DetectedAt,
			StartedBy:   &domain.AuditField{ID: "leader-1", Username: "Leader"},
		}, &domain.SessionCheckInResult{
			SnapshotID:   stagedC.LastSnapshotID,
			SnapshotHash: stagedC.LastSnapshotHash,
			RecordedAt:   stagedC.LastSnapshotRecordedAt,
		}, stagedC)
		if err != nil || !created || s2.ID == "" {
			t.Fatalf("CreateHandoverSession(fresh) = %+v created=%v err=%v", s2, created, err)
		}
		t.Cleanup(func() {
			_, _ = db.Collection(sessionsCollection).Doc(s2.ID).Delete(context.Background())
		})

		afterCreateMeta, err := store.GetWithMeta(ctx, sourceRef.ID)
		if err != nil || afterCreateMeta.StagedHandover == nil || afterCreateMeta.StagedHandover.TargetSessionID != s2.ID {
			t.Fatalf("expected source StagedHandover.TargetSessionID=%s, got %+v err=%v", s2.ID, afterCreateMeta.StagedHandover, err)
		}
		s2Meta, err := store.GetWithMeta(ctx, s2.ID)
		if err != nil || s2Meta.LastSnapshotID != "snap-c-1" || s2Meta.LastSnapshotHash != "hash-c-1" {
			t.Fatalf("expected handover session seeded with staged snapshot metadata, got %+v err=%v", s2Meta, err)
		}

		// Duplicate CreateHandoverSession onto already-active (owner, char-c) returns (existing, false, nil).
		otherSourceRef := seed(t, domain.Session{
			UserID:      owner,
			CharacterID: "char-d",
			Status:      domain.SessionStatusPending,
			StartedAt:   now,
		})
		otherMeta, err := store.GetWithMeta(ctx, otherSourceRef.ID)
		if err != nil {
			t.Fatalf("GetWithMeta(otherSource) failed: %v", err)
		}
		dup, dupCreated, err := store.CreateHandoverSession(ctx, otherSourceRef.ID, otherMeta.Revision, domain.Session{
			UserID:      owner,
			CharacterID: "char-c",
			Status:      domain.SessionStatusPending,
			StartedAt:   detectedAt,
		}, nil, stagedC)
		if err != nil || dupCreated || dup.ID != s2.ID {
			t.Fatalf("expected duplicate CreateHandoverSession skipped onto %s, got %+v created=%v err=%v", s2.ID, dup, dupCreated, err)
		}

		// EndSessionIfUnchanged rejects stale revision and succeeds on current revision, clearing StagedHandover and stitching comp end.
		swapEnd := &domain.CompRankSnapshot{Points: 3125, DivisionName: "Gold II"}
		swapDelta := 125
		if err := store.EndSessionIfUnchanged(
			ctx,
			sourceRef.ID,
			clearedMeta.Revision,
			domain.AuditField{ID: "system", Username: "system"},
			stagedC.DetectedAt,
			&domain.SessionSummary{TotalMatches: 1, Wins: 1},
			swapEnd,
			&swapDelta,
		); !errors.Is(err, domain.ErrSessionRevisionConflict) {
			t.Fatalf("expected ErrSessionRevisionConflict on stale EndSessionIfUnchanged, got %v", err)
		}
		if err := store.EndSessionIfUnchanged(
			ctx,
			sourceRef.ID,
			afterCreateMeta.Revision,
			domain.AuditField{ID: "system", Username: "system"},
			stagedC.DetectedAt,
			&domain.SessionSummary{TotalMatches: 1, Wins: 1},
			swapEnd,
			&swapDelta,
		); err != nil {
			t.Fatalf("EndSessionIfUnchanged(fresh) failed: %v", err)
		}
		endedMeta, err := store.GetWithMeta(ctx, sourceRef.ID)
		if err != nil ||
			!endedMeta.Session.IsCompleted() ||
			endedMeta.StagedHandover != nil ||
			endedMeta.Session.Summary == nil ||
			endedMeta.Session.Summary.TotalMatches != 1 ||
			endedMeta.Session.CompTracking == nil ||
			endedMeta.Session.CompTracking.End == nil ||
			endedMeta.Session.CompTracking.End.Points != 3125 ||
			endedMeta.Session.CompTracking.PointDelta == nil ||
			*endedMeta.Session.CompTracking.PointDelta != 125 {
			t.Fatalf("expected EndSessionIfUnchanged to complete S1 with summary, comp end/delta, and clear StagedHandover, got %+v err=%v", endedMeta, err)
		}

		// DeleteIfUnchanged rejects stale revision and deletes on current revision.
		zeroSourceRef := seed(t, domain.Session{
			UserID:       owner,
			CharacterID:  "char-zero-a",
			Status:       domain.SessionStatusPending,
			StartedAt:    now,
			AggregateIDs: []string{},
		})
		zeroMeta1, err := store.GetWithMeta(ctx, zeroSourceRef.ID)
		if err != nil {
			t.Fatalf("GetWithMeta(zeroSource) failed: %v", err)
		}
		if err := store.TouchLastSeen(ctx, zeroSourceRef.ID, now.Add(time.Minute)); err != nil {
			t.Fatalf("TouchLastSeen(zeroSource) failed: %v", err)
		}
		if err := store.DeleteIfUnchanged(ctx, zeroSourceRef.ID, zeroMeta1.Revision); !errors.Is(err, domain.ErrSessionRevisionConflict) {
			t.Fatalf("expected ErrSessionRevisionConflict on stale DeleteIfUnchanged, got %v", err)
		}
		zeroMeta2, err := store.GetWithMeta(ctx, zeroSourceRef.ID)
		if err != nil {
			t.Fatalf("GetWithMeta(zeroSource fresh) failed: %v", err)
		}
		if err := store.DeleteIfUnchanged(ctx, zeroSourceRef.ID, zeroMeta2.Revision); err != nil {
			t.Fatalf("DeleteIfUnchanged(fresh) failed: %v", err)
		}
		if _, err := store.Get(ctx, zeroSourceRef.ID); !errors.Is(err, domain.ErrSessionNotFound) {
			t.Fatalf("expected deleted source session NotFound, got err=%v", err)
		}
	})
}
