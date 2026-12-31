package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"oneTrick/api"
	"oneTrick/core/domain"
	"oneTrick/core/stats"
	"slices"
	"testing"
	"time"
)

type mergedSourcesFixture struct {
	stats.SnapshotReader
	snapshots []domain.CharacterSnapshot
	matches   []stats.MergedLoadoutMatch
}

func (f mergedSourcesFixture) Get(_ context.Context, id string) (domain.CharacterSnapshot, error) {
	for _, snap := range f.snapshots {
		if snap.ID == id {
			return snap, nil
		}
	}
	return domain.CharacterSnapshot{}, domain.ErrSnapshotNotFound
}

func (f mergedSourcesFixture) ListMergedInto(_ context.Context, ids []string) ([]domain.CharacterSnapshot, error) {
	var children []domain.CharacterSnapshot
	for _, snap := range f.snapshots {
		if slices.Contains(ids, snap.MergedIntoID) {
			children = append(children, snap)
		}
	}
	return children, nil
}

func (f mergedSourcesFixture) StreamMergedLoadoutMatches(_ context.Context, _ string, ids []string, visit func(stats.MergedLoadoutMatch)) error {
	for _, match := range f.matches {
		if slices.Contains(ids, match.SnapshotID) {
			visit(match)
		}
	}
	return nil
}

func TestGetMergedSourcesRoute(t *testing.T) {
	owner := domain.User{ID: "owner", CharacterIDs: []string{"12345"}}
	at := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	fixture := mergedSourcesFixture{
		snapshots: []domain.CharacterSnapshot{
			{ID: "primary", UserID: owner.ID, CharacterID: "12345"},
			{ID: "archived", UserID: owner.ID, CharacterID: "12345", MergedIntoID: "primary", MergedAt: new(at)},
			{ID: "chained", UserID: owner.ID, CharacterID: "12345", MergedIntoID: "archived", MergedAt: new(at)},
			{ID: "foreign", UserID: "other", CharacterID: "12345", MergedIntoID: "primary"},
			{ID: "different-character", UserID: owner.ID, CharacterID: "67890", MergedIntoID: "primary"},
			{ID: "standalone", UserID: owner.ID, CharacterID: "12345"},
		},
		matches: []stats.MergedLoadoutMatch{
			{SnapshotID: "primary", OriginalSnapshotID: "archived", Period: at},
			{SnapshotID: "archived", OriginalSnapshotID: "chained", Period: at},
			{SnapshotID: "standalone", Period: at},
		},
	}
	service := stats.NewService(nil, nil, fixture, nil, nil).
		WithMergedSourceSnapshots(fixture).
		WithMergedLoadoutMatches(fixture)

	for _, tc := range []struct {
		name, snapshotID string
		user             domain.User
		status           int
	}{
		{"missing bearer token", "primary", domain.User{}, http.StatusUnauthorized},
		{"non-owner", "primary", domain.User{ID: "other"}, http.StatusForbidden},
		{"missing snapshot", "missing", owner, http.StatusNotFound},
		{"archived snapshot", "archived", owner, http.StatusNotFound},
		{"primary character not owned", "primary", domain.User{ID: owner.ID, CharacterIDs: []string{"67890"}}, http.StatusNotFound},
		{"standalone primary", "standalone", owner, http.StatusOK},
		{"primary with archived sources", "primary", owner, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			router := newHandlerTestRouter(t, Server{
				AuthWorkflow: &mockAuthWorkflow{verifyUser: tc.user},
				StatsService: service,
			})
			req := httptest.NewRequest(http.MethodGet, "/snapshots/"+tc.snapshotID+"/merged-sources", nil)
			if tc.user.ID != "" {
				req.Header.Set("Authorization", "Bearer test-token")
			}
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			t.Logf("%s %s -> %d", req.Method, req.URL.Path, rec.Code)
			if rec.Code != tc.status {
				t.Fatalf("expected %d, got %d: %s", tc.status, rec.Code, rec.Body)
			}
			if rec.Code != http.StatusOK {
				return
			}
			if got := rec.Header().Get("Cache-Control"); got != "private, no-store" {
				t.Fatalf("unexpected Cache-Control header %q", got)
			}
			var group api.MergedLoadoutGroup
			if err := json.Unmarshal(rec.Body.Bytes(), &group); err != nil {
				t.Fatal(err)
			}
			if group.Primary.ID != tc.snapshotID || group.TotalBoundMatches != 1 {
				t.Fatalf("unexpected primary group: %+v", group)
			}
			if tc.snapshotID == "standalone" {
				if len(group.Sources) != 0 || !bytes.Contains(rec.Body.Bytes(), []byte(`"sources":[]`)) || group.PrimaryLifetimeMatches != 1 {
					t.Fatalf("expected empty sources and one direct match: %s", rec.Body)
				}
				t.Log(`"sources":[]`)
				return
			}
			if len(group.Sources) != 2 || !group.HasOutpacingSource {
				t.Fatalf("expected two archived sources, including an outpacing source: %+v", group)
			}
			first, chained := group.Sources[0], group.Sources[1]
			if first.Snapshot.ID != "archived" || first.SourcePostMergeMatches != 1 ||
				first.PrimaryPostMergeMatches != 0 || !first.OutpacingPrimary || first.WeaponTraits == nil ||
				first.MergedAt == nil || !at.Equal(*first.MergedAt) ||
				chained.Snapshot.ID != "chained" || chained.SourceLifetimeMatches != 1 {
				t.Fatalf("unexpected source attribution: %+v", group.Sources)
			}
			t.Logf("source=%s sourcePostMergeMatches=%d primaryPostMergeMatches=%d outpacingPrimary=%t",
				first.Snapshot.ID, first.SourcePostMergeMatches, first.PrimaryPostMergeMatches, first.OutpacingPrimary)
		})
	}
}
