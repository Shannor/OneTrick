package session

import (
	"context"
	"errors"
	"fmt"
	"oneTrick/api"
	"os"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
)

func TestFirestoreEmulatorSessionStore_ListDocsAndGetDoc(t *testing.T) {
	if os.Getenv("FIRESTORE_EMULATOR_HOST") == "" {
		t.Skip("FIRESTORE_EMULATOR_HOST not set; skipping Firestore emulator integration test")
	}

	ctx := context.Background()
	db, err := firestore.NewClient(ctx, "gruntt-destiny-test")
	if err != nil {
		t.Fatalf("failed to create emulator firestore client: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	store := NewFirestoreStore(db)
	runID := fmt.Sprintf("ot37-%d", time.Now().UnixNano())
	userA := "user-a-" + runID
	userB := "user-b-" + runID
	charA1 := "char-a1-" + runID
	charA2 := "char-a2-" + runID
	base := time.Date(2099, 1, 1, 12, 0, 0, 0, time.UTC)

	var seededIDs []string
	t.Cleanup(func() {
		for _, id := range seededIDs {
			_, _ = db.Collection(collection).Doc(id).Delete(context.Background())
		}
	})

	seedSession := func(docID string, raw map[string]any) {
		t.Helper()
		seededIDs = append(seededIDs, docID)
		if _, err := db.Collection(collection).Doc(docID).Set(ctx, raw); err != nil {
			t.Fatalf("failed to seed session %s: %v", docID, err)
		}
	}

	// Seed 5 sessions for userA across two characters and two statuses, plus 1 for userB.
	// Deliberately omit embedded "id" on s3 to verify Ref.ID back-population in ListDocs.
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
		"status":      string(api.SessionComplete),
		"startedAt":   base.Add(1 * time.Minute),
	})
	seedSession(s2, map[string]any{
		"id":          s2,
		"userId":      userA,
		"characterId": charA2,
		"status":      string(api.SessionComplete),
		"startedAt":   base.Add(2 * time.Minute),
	})
	seedSession(s3, map[string]any{
		"userId":      userA,
		"characterId": charA1,
		"status":      string(api.SessionComplete),
		"startedAt":   base.Add(3 * time.Minute),
	})
	seedSession(s4, map[string]any{
		"id":          s4,
		"userId":      userA,
		"characterId": charA1,
		"status":      string(api.SessionComplete),
		"startedAt":   base.Add(4 * time.Minute),
	})
	seedSession(s5Pending, map[string]any{
		"id":          s5Pending,
		"userId":      userA,
		"characterId": charA1,
		"status":      string(api.SessionPending),
		"startedAt":   base.Add(5 * time.Minute),
	})
	seedSession(s6OtherUser, map[string]any{
		"id":          s6OtherUser,
		"userId":      userB,
		"characterId": "char-b1-" + runID,
		"status":      string(api.SessionComplete),
		"startedAt":   base.Add(6 * time.Minute),
	})

	t.Run("userId + status filter sorts startedAt DESC and paginates with limit and offset", func(t *testing.T) {
		complete := api.SessionComplete
		page0, err := store.ListDocs(ctx, &userA, nil, &complete, 2, 0)
		if err != nil {
			t.Fatalf("page0 ListDocs failed: %v", err)
		}
		if len(page0) != 2 || page0[0].ID != s4 || page0[1].ID != s3 {
			t.Fatalf("expected page0=[%s, %s] (with Ref.ID backfilled on s3), got %+v", s4, s3, page0)
		}

		page1, err := store.ListDocs(ctx, &userA, nil, &complete, 2, 2)
		if err != nil {
			t.Fatalf("page1 ListDocs failed: %v", err)
		}
		if len(page1) != 2 || page1[0].ID != s2 || page1[1].ID != s1 {
			t.Fatalf("expected page1=[%s, %s], got %+v", s2, s1, page1)
		}

		page2, err := store.ListDocs(ctx, &userA, nil, &complete, 2, 4)
		if err != nil {
			t.Fatalf("page2 ListDocs failed: %v", err)
		}
		if len(page2) != 0 {
			t.Fatalf("expected empty page2 past end, got %+v", page2)
		}
	})

	t.Run("userId + characterId + status filter", func(t *testing.T) {
		complete := api.SessionComplete
		got, err := store.ListDocs(ctx, &userA, &charA1, &complete, 10, 0)
		if err != nil {
			t.Fatalf("ListDocs failed: %v", err)
		}
		if len(got) != 3 || got[0].ID != s4 || got[1].ID != s3 || got[2].ID != s1 {
			t.Fatalf("expected [%s, %s, %s], got %+v", s4, s3, s1, got)
		}
	})

	t.Run("userId only filter includes pending and completed newest-first", func(t *testing.T) {
		got, err := store.ListDocs(ctx, &userA, nil, nil, 3, 0)
		if err != nil {
			t.Fatalf("ListDocs failed: %v", err)
		}
		if len(got) != 3 || got[0].ID != s5Pending || got[1].ID != s4 || got[2].ID != s3 {
			t.Fatalf("expected [%s, %s, %s], got %+v", s5Pending, s4, s3, got)
		}
	})

	t.Run("status only global feed returns newest completed across users", func(t *testing.T) {
		complete := api.SessionComplete
		got, err := store.ListDocs(ctx, nil, nil, &complete, 2, 0)
		if err != nil {
			t.Fatalf("ListDocs failed: %v", err)
		}
		if len(got) != 2 || got[0].ID != s6OtherUser || got[1].ID != s4 {
			t.Fatalf("expected top 2 global completed [%s, %s], got %+v", s6OtherUser, s4, got)
		}
	})

	t.Run("characterId + status filter without userId", func(t *testing.T) {
		complete := api.SessionComplete
		got, err := store.ListDocs(ctx, nil, &charA1, &complete, 10, 0)
		if err != nil {
			t.Fatalf("ListDocs failed: %v", err)
		}
		if len(got) != 3 || got[0].ID != s4 || got[1].ID != s3 || got[2].ID != s1 {
			t.Fatalf("expected [%s, %s, %s], got %+v", s4, s3, s1, got)
		}
	})

	t.Run("unfiltered ListDocs returns newest across all statuses and users", func(t *testing.T) {
		got, err := store.ListDocs(ctx, nil, nil, nil, 2, 0)
		if err != nil {
			t.Fatalf("ListDocs failed: %v", err)
		}
		if len(got) != 2 || got[0].ID != s6OtherUser || got[1].ID != s5Pending {
			t.Fatalf("expected top 2 global [%s, %s], got %+v", s6OtherUser, s5Pending, got)
		}
	})

	t.Run("GetDoc returns ErrNotFound on missing document", func(t *testing.T) {
		_, err := store.GetDoc(ctx, "missing-"+runID)
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("expected ErrNotFound, got %v", err)
		}
	})
}
