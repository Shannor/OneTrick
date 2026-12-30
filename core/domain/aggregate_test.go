package domain

import (
	"slices"
	"testing"
)

func TestAggregateIsOrphaned(t *testing.T) {
	tests := []struct {
		name string
		agg  Aggregate
		want bool
	}{
		{
			name: "populated session and snapshot",
			agg: Aggregate{
				SessionIDs:  []string{"ses-1"},
				SnapshotIDs: []string{"snap-1"},
				SnapshotLinks: map[string]SnapshotLink{
					"char-1": {SnapshotID: "snap-1", SessionID: "ses-1"},
				},
			},
			want: false,
		},
		{
			name: "remaining session only",
			agg: Aggregate{
				SessionIDs: []string{"ses-2"},
			},
			want: false,
		},
		{
			name: "remaining snapshotId inside links",
			agg: Aggregate{
				SnapshotLinks: map[string]SnapshotLink{
					"char-1": {SnapshotID: "snap-2"},
				},
			},
			want: false,
		},
		{
			name: "remaining sessionId inside links",
			agg: Aggregate{
				SnapshotLinks: map[string]SnapshotLink{
					"char-1": {SessionID: "ses-2"},
				},
			},
			want: false,
		},
		{
			name: "cleared links with only confidence metadata is orphaned",
			agg: Aggregate{
				SnapshotLinks: map[string]SnapshotLink{
					"char-1": {ConfidenceLevel: ConfidenceMedium},
				},
			},
			want: true,
		},
		{
			name: "zero value aggregate is orphaned",
			agg:  Aggregate{},
			want: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.agg.IsOrphaned(); got != tc.want {
				t.Fatalf("IsOrphaned() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestAggregateDetachSession(t *testing.T) {
	orig := Aggregate{
		ID:           "agg-1",
		SessionIDs:   []string{"ses-a", "ses-b"},
		SnapshotIDs:  []string{"snap-a"},
		CharacterIDs: []string{"char-a", "char-b", "char-c"},
		SnapshotLinks: map[string]SnapshotLink{
			"char-a": {CharacterID: "char-a", SessionID: "ses-a", SnapshotID: "snap-a"},
			"char-b": {CharacterID: "char-b", SessionID: "ses-b"},
			"char-c": {CharacterID: "char-c", SessionID: "ses-b", SnapshotID: "snap-c"},
		},
		Performance: map[string]Performance{
			"char-a": {},
			"char-b": {},
			"char-c": {},
		},
	}

	plan := orig.DetachSession("ses-b")

	if !slices.Equal(plan.ClearSessionCharIDs, []string{"char-c"}) {
		t.Fatalf("ClearSessionCharIDs = %v, want [char-c]", plan.ClearSessionCharIDs)
	}
	if !slices.Equal(plan.RemoveCharIDs, []string{"char-b"}) {
		t.Fatalf("RemoveCharIDs = %v, want [char-b]", plan.RemoveCharIDs)
	}
	if !slices.Equal(plan.SurvivingSessionIDs, []string{"ses-a"}) {
		t.Fatalf("SurvivingSessionIDs = %v, want [ses-a]", plan.SurvivingSessionIDs)
	}
	if !slices.Equal(plan.Cleaned.CharacterIDs, []string{"char-a", "char-c"}) {
		t.Fatalf("Cleaned.CharacterIDs = %v, want [char-a char-c]", plan.Cleaned.CharacterIDs)
	}
	if _, exists := plan.Cleaned.SnapshotLinks["char-b"]; exists {
		t.Fatal("expected unlinked char-b removed from Cleaned.SnapshotLinks")
	}
	if _, exists := plan.Cleaned.Performance["char-b"]; exists {
		t.Fatal("expected unlinked char-b removed from Cleaned.Performance")
	}
	if plan.Cleaned.SnapshotLinks["char-c"].SessionID != "" || plan.Cleaned.SnapshotLinks["char-c"].SnapshotID != "snap-c" {
		t.Fatalf("expected char-c session cleared and snapshot kept, got %+v", plan.Cleaned.SnapshotLinks["char-c"])
	}
	// Verify original aggregate was not mutated.
	if orig.SnapshotLinks["char-b"].SessionID != "ses-b" || len(orig.CharacterIDs) != 3 {
		t.Fatalf("original aggregate was mutated: %+v", orig)
	}
}

func TestAggregateRemoveSnapshot(t *testing.T) {
	orig := Aggregate{
		ID:          "agg-1",
		SessionIDs:  []string{"ses-1"},
		SnapshotIDs: []string{"snap-a", "snap-b"},
		SnapshotLinks: map[string]SnapshotLink{
			"char-1": {CharacterID: "char-1", SessionID: "ses-1", SnapshotID: "snap-a", OriginalSnapshotID: "snap-a"},
			"char-2": {CharacterID: "char-2", SnapshotID: "snap-b", OriginalSnapshotID: "snap-a"},
		},
	}

	plan := orig.RemoveSnapshot("snap-a")

	if !slices.Equal(plan.Cleaned.SnapshotIDs, []string{"snap-b"}) {
		t.Fatalf("Cleaned.SnapshotIDs = %v, want [snap-b]", plan.Cleaned.SnapshotIDs)
	}
	if !slices.Equal(plan.ClearSnapshotCharIDs, []string{"char-1"}) {
		t.Fatalf("ClearSnapshotCharIDs = %v, want [char-1]", plan.ClearSnapshotCharIDs)
	}
	if !slices.Equal(plan.ClearOriginalSnapshotCharIDs, []string{"char-1", "char-2"}) {
		t.Fatalf("ClearOriginalSnapshotCharIDs = %v, want [char-1 char-2]", plan.ClearOriginalSnapshotCharIDs)
	}
	if plan.Cleaned.IsOrphaned() {
		t.Fatal("expected aggregate with remaining session/snapshot not to be orphaned")
	}
	// Verify original was not mutated.
	if orig.SnapshotLinks["char-1"].SnapshotID != "snap-a" {
		t.Fatalf("original aggregate was mutated: %+v", orig)
	}
}

func TestAggregateRebindSnapshot(t *testing.T) {
	t.Run("deduplicates target and records originalSnapshotId", func(t *testing.T) {
		agg := Aggregate{
			ID:          "agg-1",
			SnapshotIDs: []string{"snap-a", "snap-b"},
			SnapshotLinks: map[string]SnapshotLink{
				"char-1": {
					CharacterID:      "char-1",
					SnapshotID:       "snap-a",
					SessionID:        "ses-1",
					ConfidenceLevel:  ConfidenceHigh,
					ConfidenceSource: ConfidenceSourceSystem,
					UserID:           "user-1",
					DisplayName:      "Guardian#1234",
				},
			},
		}

		plan := agg.RebindSnapshot("char-1", "snap-a", "snap-b")
		if !plan.Changed {
			t.Fatal("expected Changed=true")
		}
		if !slices.Equal(plan.SnapshotIDs, []string{"snap-b"}) {
			t.Fatalf("SnapshotIDs = %v, want [snap-b]", plan.SnapshotIDs)
		}
		if plan.UpdatedLink.SnapshotID != "snap-b" ||
			plan.UpdatedLink.OriginalSnapshotID != "snap-a" ||
			plan.UpdatedLink.ConfidenceSource != ConfidenceSourceUser ||
			plan.UpdatedLink.UserID != "user-1" ||
			plan.UpdatedLink.DisplayName != "Guardian#1234" {
			t.Fatalf("unexpected UpdatedLink: %+v", plan.UpdatedLink)
		}
	})

	t.Run("chain rebind preserves existing originalSnapshotId", func(t *testing.T) {
		agg := Aggregate{
			ID:          "agg-1",
			SnapshotIDs: []string{"snap-b"},
			SnapshotLinks: map[string]SnapshotLink{
				"char-1": {
					CharacterID:        "char-1",
					SnapshotID:         "snap-b",
					OriginalSnapshotID: "snap-a",
					ConfidenceSource:   ConfidenceSourceUser,
				},
			},
		}

		plan := agg.RebindSnapshot("char-1", "snap-b", "snap-c")
		if !plan.Changed {
			t.Fatal("expected Changed=true")
		}
		if !slices.Equal(plan.SnapshotIDs, []string{"snap-c"}) {
			t.Fatalf("SnapshotIDs = %v, want [snap-c]", plan.SnapshotIDs)
		}
		if plan.UpdatedLink.SnapshotID != "snap-c" || plan.UpdatedLink.OriginalSnapshotID != "snap-a" {
			t.Fatalf("expected originalSnapshotId preserved as snap-a, got %+v", plan.UpdatedLink)
		}
	})

	t.Run("skips when character link is missing, belongs to a different snapshot, or characterID is empty", func(t *testing.T) {
		agg := Aggregate{
			ID:          "agg-1",
			SnapshotIDs: []string{"snap-a", "snap-other"},
			SnapshotLinks: map[string]SnapshotLink{
				"char-1": {
					CharacterID: "char-1",
					SnapshotID:  "snap-other",
				},
			},
		}

		if plan := agg.RebindSnapshot("", "snap-a", "snap-b"); plan.Changed {
			t.Fatalf("expected Changed=false for empty characterID, got %+v", plan)
		}
		if plan := agg.RebindSnapshot("char-missing", "snap-a", "snap-b"); plan.Changed {
			t.Fatalf("expected Changed=false for missing characterID, got %+v", plan)
		}
		if plan := agg.RebindSnapshot("char-1", "snap-a", "snap-b"); plan.Changed {
			t.Fatalf("expected Changed=false for mismatched snapshot link, got %+v", plan)
		}
	})
}

func TestAggregateMembershipIDsFromLinks(t *testing.T) {
	agg := Aggregate{
		SnapshotLinks: map[string]SnapshotLink{
			"char-b": {CharacterID: "char-b", SessionID: "ses-2", SnapshotID: "snap-2"},
			"char-a": {CharacterID: "", SessionID: "ses-1", SnapshotID: "snap-1"},
		},
	}
	sess, snaps, chars := agg.MembershipIDsFromLinks()
	if !slices.Equal(sess, []string{"ses-1", "ses-2"}) ||
		!slices.Equal(snaps, []string{"snap-1", "snap-2"}) ||
		!slices.Equal(chars, []string{"char-a", "char-b"}) {
		t.Fatalf("unexpected membership IDs: sess=%v snaps=%v chars=%v", sess, snaps, chars)
	}
}

func TestAggregateRestoreSnapshot(t *testing.T) {
	t.Run("restores pre-merge and post-merge links back to source and clears originalSnapshotId", func(t *testing.T) {
		for _, source := range []ConfidenceSource{ConfidenceSourceUser, ConfidenceSourceSystem} {
			agg := Aggregate{
				ID:          "agg-1",
				SnapshotIDs: []string{"snap-b"},
				SnapshotLinks: map[string]SnapshotLink{
					"char-1": {
						CharacterID:        "char-1",
						SnapshotID:         "snap-b",
						OriginalSnapshotID: "snap-a",
						SessionID:          "ses-1",
						ConfidenceLevel:    ConfidenceHigh,
						ConfidenceSource:   source,
						UserID:             "user-1",
					},
				},
			}

			plan := agg.RestoreSnapshot("char-1", "snap-b", "snap-a")
			if !plan.Changed {
				t.Fatalf("source=%s: expected Changed=true", source)
			}
			if !slices.Equal(plan.SnapshotIDs, []string{"snap-a"}) {
				t.Fatalf("source=%s: SnapshotIDs = %v, want [snap-a]", source, plan.SnapshotIDs)
			}
			if plan.UpdatedLink.SnapshotID != "snap-a" ||
				plan.UpdatedLink.OriginalSnapshotID != "" ||
				plan.UpdatedLink.ConfidenceSource != source ||
				plan.UpdatedLink.SessionID != "ses-1" ||
				plan.UpdatedLink.UserID != "user-1" {
				t.Fatalf("source=%s: unexpected UpdatedLink: %+v", source, plan.UpdatedLink)
			}
			if agg.SnapshotLinks["char-1"].SnapshotID != "snap-b" || agg.SnapshotLinks["char-1"].OriginalSnapshotID != "snap-a" {
				t.Fatalf("source=%s: original aggregate mutated: %+v", source, agg)
			}
		}
	})

	t.Run("retains primary snapshotId when another character still links to it", func(t *testing.T) {
		agg := Aggregate{
			ID:          "agg-shared",
			SnapshotIDs: []string{"snap-b"},
			SnapshotLinks: map[string]SnapshotLink{
				"char-1": {CharacterID: "char-1", SnapshotID: "snap-b", OriginalSnapshotID: "snap-a"},
				"char-2": {CharacterID: "char-2", SnapshotID: "snap-b", OriginalSnapshotID: ""},
			},
		}

		plan := agg.RestoreSnapshot("char-1", "snap-b", "snap-a")
		if !plan.Changed {
			t.Fatal("expected Changed=true")
		}
		if !slices.Equal(plan.SnapshotIDs, []string{"snap-b", "snap-a"}) {
			t.Fatalf("SnapshotIDs = %v, want [snap-b snap-a]", plan.SnapshotIDs)
		}
	})

	t.Run("ignores primary own matches, sibling source matches, and invalid args", func(t *testing.T) {
		agg := Aggregate{
			ID:          "agg-skip",
			SnapshotIDs: []string{"snap-b"},
			SnapshotLinks: map[string]SnapshotLink{
				"char-own":     {CharacterID: "char-own", SnapshotID: "snap-b", OriginalSnapshotID: ""},
				"char-sibling": {CharacterID: "char-sibling", SnapshotID: "snap-b", OriginalSnapshotID: "snap-a2"},
			},
		}
		for _, tc := range []struct {
			charID, mergedInto, restored string
		}{
			{"char-own", "snap-b", "snap-a"},
			{"char-sibling", "snap-b", "snap-a"},
			{"char-missing", "snap-b", "snap-a"},
			{"", "snap-b", "snap-a"},
			{"char-own", "", "snap-a"},
			{"char-own", "snap-b", ""},
			{"char-own", "snap-b", "snap-b"},
		} {
			if plan := agg.RestoreSnapshot(tc.charID, tc.mergedInto, tc.restored); plan.Changed {
				t.Fatalf("RestoreSnapshot(%+v) expected Changed=false, got %+v", tc, plan)
			}
		}
		if CanRestoreSnapshotLink("", "snap-b", "snap-a") ||
			CanRestoreSnapshotLink("char-1", "", "snap-a") ||
			CanRestoreSnapshotLink("char-1", "snap-b", "") ||
			CanRestoreSnapshotLink("char-1", "snap-b", "snap-b") {
			t.Fatal("expected CanRestoreSnapshotLink to reject empty or identical IDs")
		}
		if !CanRestoreSnapshotLink("char-1", "snap-b", "snap-a") {
			t.Fatal("expected CanRestoreSnapshotLink to allow distinct non-empty IDs")
		}
	})
}

func TestSnapshotLinkValidityAndSessionID(t *testing.T) {
	cases := []struct {
		name       string
		link       SnapshotLink
		snapshotID string
		wantValid  bool
		wantSes    string
	}{
		{
			name:       "high confidence matching snapshot",
			link:       SnapshotLink{SnapshotID: "snap-1", SessionID: " ses-1 ", ConfidenceLevel: ConfidenceHigh},
			snapshotID: "snap-1",
			wantValid:  true,
			wantSes:    "ses-1",
		},
		{
			name:       "legacy empty confidence matching snapshot",
			link:       SnapshotLink{SnapshotID: "snap-1", SessionID: "ses-2"},
			snapshotID: "snap-1",
			wantValid:  true,
			wantSes:    "ses-2",
		},
		{
			name:       "noMatch confidence rejected",
			link:       SnapshotLink{SnapshotID: "snap-1", SessionID: "ses-1", ConfidenceLevel: ConfidenceNoMatch},
			snapshotID: "snap-1",
			wantValid:  false,
			wantSes:    "",
		},
		{
			name:       "notFound confidence rejected",
			link:       SnapshotLink{SnapshotID: "snap-1", SessionID: "ses-1", ConfidenceLevel: ConfidenceNotFound},
			snapshotID: "snap-1",
			wantValid:  false,
			wantSes:    "",
		},
		{
			name:       "mismatched snapshot rejected",
			link:       SnapshotLink{SnapshotID: "snap-other", SessionID: "ses-1", ConfidenceLevel: ConfidenceHigh},
			snapshotID: "snap-1",
			wantValid:  true,
			wantSes:    "",
		},
		{
			name:       "empty snapshot rejected",
			link:       SnapshotLink{SnapshotID: "", SessionID: "ses-1", ConfidenceLevel: ConfidenceHigh},
			snapshotID: "snap-1",
			wantValid:  false,
			wantSes:    "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.link.IsValidSnapshotLink(); got != tc.wantValid {
				t.Fatalf("IsValidSnapshotLink() = %v, want %v", got, tc.wantValid)
			}
			if got := tc.link.SessionIDForSnapshot(tc.snapshotID); got != tc.wantSes {
				t.Fatalf("SessionIDForSnapshot(%q) = %q, want %q", tc.snapshotID, got, tc.wantSes)
			}
		})
	}
}

func TestResolveActiveSnapshotLinks(t *testing.T) {
	t.Run("direct link forwarding sets originalSnapshotId", func(t *testing.T) {
		links := map[string]SnapshotLink{
			"char-1": {CharacterID: "char-1", SnapshotID: "snap-a"},
		}
		resolved, changed := ResolveActiveSnapshotLinks(links, map[string]string{
			"snap-a": "snap-b",
			"snap-b": "",
		})
		if !changed {
			t.Fatal("expected changed=true")
		}
		got := resolved["char-1"]
		if got.SnapshotID != "snap-b" || got.OriginalSnapshotID != "snap-a" {
			t.Fatalf("got %+v, want snapshotId=snap-b originalSnapshotId=snap-a", got)
		}
		if links["char-1"].SnapshotID != "snap-a" || links["char-1"].OriginalSnapshotID != "" {
			t.Fatalf("input links mutated: %+v", links)
		}
	})

	t.Run("one-hop chain forwarding resolves to final active target", func(t *testing.T) {
		links := map[string]SnapshotLink{
			"char-1": {CharacterID: "char-1", SnapshotID: "snap-a"},
		}
		resolved, changed := ResolveActiveSnapshotLinks(links, map[string]string{
			"snap-a": "snap-b",
			"snap-b": "snap-c",
		})
		if !changed {
			t.Fatal("expected changed=true")
		}
		got := resolved["char-1"]
		if got.SnapshotID != "snap-c" || got.OriginalSnapshotID != "snap-a" {
			t.Fatalf("got %+v, want snapshotId=snap-c originalSnapshotId=snap-a", got)
		}
	})

	t.Run("missing merge target preserves originID link unchanged", func(t *testing.T) {
		links := map[string]SnapshotLink{
			"char-1": {CharacterID: "char-1", SnapshotID: "snap-a"},
			"char-2": {CharacterID: "char-2", SnapshotID: "snap-b", OriginalSnapshotID: "snap-a2"},
		}
		resolved, changed := ResolveActiveSnapshotLinks(links, map[string]string{
			"snap-a":  "snap-missing",
			"snap-a2": "snap-missing-2",
		})
		if changed {
			t.Fatalf("expected changed=false when merge targets are missing, got %+v", resolved)
		}
		if resolved["char-1"].SnapshotID != "snap-a" || resolved["char-1"].OriginalSnapshotID != "" {
			t.Fatalf("unexpected char-1: %+v", resolved["char-1"])
		}
		if resolved["char-2"].SnapshotID != "snap-b" || resolved["char-2"].OriginalSnapshotID != "snap-a2" {
			t.Fatalf("unexpected char-2: %+v", resolved["char-2"])
		}
	})

	t.Run("restored active origin clears originalSnapshotId", func(t *testing.T) {
		links := map[string]SnapshotLink{
			"char-1": {CharacterID: "char-1", SnapshotID: "snap-b", OriginalSnapshotID: "snap-a"},
		}
		resolved, changed := ResolveActiveSnapshotLinks(links, map[string]string{
			"snap-a": "",
		})
		if !changed {
			t.Fatal("expected changed=true")
		}
		got := resolved["char-1"]
		if got.SnapshotID != "snap-a" || got.OriginalSnapshotID != "" {
			t.Fatalf("got %+v, want snapshotId=snap-a originalSnapshotId=''", got)
		}
	})

	t.Run("missing origin doc leaves link unchanged", func(t *testing.T) {
		links := map[string]SnapshotLink{
			"char-1": {CharacterID: "char-1", SnapshotID: "snap-b", OriginalSnapshotID: "snap-missing"},
		}
		resolved, changed := ResolveActiveSnapshotLinks(links, map[string]string{
			"snap-other": "",
		})
		if changed {
			t.Fatalf("expected changed=false, got %+v", resolved)
		}
		if resolved["char-1"] != links["char-1"] {
			t.Fatalf("got %+v, want %+v", resolved["char-1"], links["char-1"])
		}
	})

	t.Run("empty links or empty target map returns unchanged", func(t *testing.T) {
		if _, changed := ResolveActiveSnapshotLinks(nil, map[string]string{"snap-a": ""}); changed {
			t.Fatal("expected changed=false for nil links")
		}
		links := map[string]SnapshotLink{"char-1": {SnapshotID: "snap-a"}}
		got, changed := ResolveActiveSnapshotLinks(links, nil)
		if changed || got["char-1"].SnapshotID != "snap-a" {
			t.Fatalf("unexpected result for nil map: changed=%v got=%+v", changed, got)
		}
	})
}

func TestIsSnapshotMergedInto(t *testing.T) {
	tests := []struct {
		name     string
		source   string
		expected string
		targets  map[string]string
		want     bool
	}{
		{
			name:     "direct merge match",
			source:   "snap-a",
			expected: "snap-b",
			targets:  map[string]string{"snap-a": "snap-b"},
			want:     true,
		},
		{
			name:     "one-hop chain match",
			source:   "snap-a",
			expected: "snap-c",
			targets:  map[string]string{"snap-a": "snap-b", "snap-b": "snap-c"},
			want:     true,
		},
		{
			name:     "active unmerged source rejected",
			source:   "snap-a",
			expected: "snap-b",
			targets:  map[string]string{"snap-a": ""},
			want:     false,
		},
		{
			name:     "missing intermediate doc rejected",
			source:   "snap-a",
			expected: "snap-c",
			targets:  map[string]string{"snap-a": "snap-b"},
			want:     false,
		},
		{
			name:     "two-hop chain rejected",
			source:   "snap-a",
			expected: "snap-d",
			targets:  map[string]string{"snap-a": "snap-b", "snap-b": "snap-c", "snap-c": "snap-d"},
			want:     false,
		},
		{
			name:     "same id or empty ids rejected",
			source:   "snap-a",
			expected: "snap-a",
			targets:  map[string]string{"snap-a": "snap-b"},
			want:     false,
		},
		{
			name:     "empty source rejected",
			source:   "",
			expected: "snap-b",
			targets:  map[string]string{"": "snap-b"},
			want:     false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsSnapshotMergedInto(tc.source, tc.expected, tc.targets); got != tc.want {
				t.Fatalf("IsSnapshotMergedInto(%q, %q) = %v, want %v", tc.source, tc.expected, got, tc.want)
			}
		})
	}
}

func TestAggregatePlanSessionLinkUpdate(t *testing.T) {
	t.Run("linkChanged=true rewrites incoming snapshotId and prunes stale ids", func(t *testing.T) {
		agg := Aggregate{
			SnapshotIDs: []string{"snap-a", "snap-other"},
			SnapshotLinks: map[string]SnapshotLink{
				"char-1": {CharacterID: "char-1", SnapshotID: "snap-a"},
				"char-2": {CharacterID: "char-2", SnapshotID: "snap-other"},
			},
		}
		incoming := SnapshotLink{CharacterID: "char-1", SnapshotID: "snap-a"}
		resolved := SnapshotLink{CharacterID: "char-1", SnapshotID: "snap-b", OriginalSnapshotID: "snap-a"}

		plan := agg.PlanSessionLinkUpdate("char-1", incoming, resolved, []string{"snap-a"})
		if !plan.RebuildSnapshotIDs {
			t.Fatal("expected RebuildSnapshotIDs=true")
		}
		if plan.ClearOriginalSnapshotID {
			t.Fatal("expected ClearOriginalSnapshotID=false")
		}
		if !slices.Equal(plan.ResolvedSnapshotIDs, []string{"snap-b"}) {
			t.Fatalf("ResolvedSnapshotIDs = %v, want [snap-b]", plan.ResolvedSnapshotIDs)
		}
		if !slices.Equal(plan.CommittedSnapshotIDs, []string{"snap-other", "snap-b"}) {
			t.Fatalf("CommittedSnapshotIDs = %v, want [snap-other snap-b]", plan.CommittedSnapshotIDs)
		}
		if !slices.Equal(agg.SnapshotIDs, []string{"snap-a", "snap-other"}) {
			t.Fatalf("original aggregate SnapshotIDs mutated: %v", agg.SnapshotIDs)
		}
	})

	t.Run("linkChanged=false merge race rebuilds and prunes stale prevLink snapshotId", func(t *testing.T) {
		agg := Aggregate{
			SnapshotIDs: []string{"snap-a"},
			SnapshotLinks: map[string]SnapshotLink{
				"char-1": {CharacterID: "char-1", SnapshotID: "snap-a"},
			},
		}
		link := SnapshotLink{CharacterID: "char-1", SnapshotID: "snap-b", OriginalSnapshotID: "snap-a"}

		plan := agg.PlanSessionLinkUpdate("char-1", link, link, []string{"snap-b"})
		if !plan.RebuildSnapshotIDs {
			t.Fatal("expected RebuildSnapshotIDs=true")
		}
		if plan.ClearOriginalSnapshotID {
			t.Fatal("expected ClearOriginalSnapshotID=false")
		}
		if !slices.Equal(plan.CommittedSnapshotIDs, []string{"snap-b"}) {
			t.Fatalf("CommittedSnapshotIDs = %v, want [snap-b]", plan.CommittedSnapshotIDs)
		}
	})

	t.Run("linkChanged=false restore race prunes previous merged target and clears originalSnapshotId", func(t *testing.T) {
		agg := Aggregate{
			SnapshotIDs: []string{"snap-b"},
			SnapshotLinks: map[string]SnapshotLink{
				"char-1": {CharacterID: "char-1", SnapshotID: "snap-b", OriginalSnapshotID: "snap-a"},
			},
		}
		link := SnapshotLink{CharacterID: "char-1", SnapshotID: "snap-a"}

		plan := agg.PlanSessionLinkUpdate("char-1", link, link, []string{"snap-a"})
		if !plan.RebuildSnapshotIDs {
			t.Fatal("expected RebuildSnapshotIDs=true")
		}
		if !plan.ClearOriginalSnapshotID {
			t.Fatal("expected ClearOriginalSnapshotID=true")
		}
		if !slices.Equal(plan.CommittedSnapshotIDs, []string{"snap-a"}) {
			t.Fatalf("CommittedSnapshotIDs = %v, want [snap-a]", plan.CommittedSnapshotIDs)
		}
	})

	t.Run("preserves stale snapshotId still linked by another character", func(t *testing.T) {
		agg := Aggregate{
			SnapshotIDs: []string{"snap-a", "snap-b"},
			SnapshotLinks: map[string]SnapshotLink{
				"char-1": {CharacterID: "char-1", SnapshotID: "snap-b", OriginalSnapshotID: "snap-a"},
				"char-2": {CharacterID: "char-2", SnapshotID: "snap-b"},
			},
		}
		incoming := SnapshotLink{CharacterID: "char-1", SnapshotID: "snap-b", OriginalSnapshotID: "snap-a"}
		resolved := SnapshotLink{CharacterID: "char-1", SnapshotID: "snap-a"}

		plan := agg.PlanSessionLinkUpdate("char-1", incoming, resolved, []string{"snap-b"})
		if !plan.RebuildSnapshotIDs {
			t.Fatal("expected RebuildSnapshotIDs=true")
		}
		if !plan.ClearOriginalSnapshotID {
			t.Fatal("expected ClearOriginalSnapshotID=true")
		}
		if !slices.Equal(plan.CommittedSnapshotIDs, []string{"snap-a", "snap-b"}) {
			t.Fatalf("CommittedSnapshotIDs = %v, want [snap-a snap-b]", plan.CommittedSnapshotIDs)
		}
	})

	t.Run("clears stale originalSnapshotId when incoming restores active link", func(t *testing.T) {
		agg := Aggregate{
			SnapshotIDs: []string{"snap-a"},
			SnapshotLinks: map[string]SnapshotLink{
				"char-1": {CharacterID: "char-1", SnapshotID: "snap-a", OriginalSnapshotID: "snap-a"},
			},
		}
		link := SnapshotLink{CharacterID: "char-1", SnapshotID: "snap-a"}

		plan := agg.PlanSessionLinkUpdate("char-1", link, link, []string{"snap-a"})
		if plan.RebuildSnapshotIDs {
			t.Fatal("expected RebuildSnapshotIDs=false")
		}
		if !plan.ClearOriginalSnapshotID {
			t.Fatal("expected ClearOriginalSnapshotID=true")
		}
		if !slices.Equal(plan.CommittedSnapshotIDs, []string{"snap-a"}) {
			t.Fatalf("CommittedSnapshotIDs = %v, want [snap-a]", plan.CommittedSnapshotIDs)
		}
	})

	t.Run("empty incomingSnapshotIDs preserves existing aggregate snapshotIds", func(t *testing.T) {
		agg := Aggregate{
			SnapshotIDs: []string{"snap-a", "snap-other"},
			SnapshotLinks: map[string]SnapshotLink{
				"char-1": {CharacterID: "char-1", SnapshotID: "snap-a"},
			},
		}
		link := SnapshotLink{CharacterID: "char-1", SnapshotID: "snap-a"}

		plan := agg.PlanSessionLinkUpdate("char-1", link, link, nil)
		if plan.RebuildSnapshotIDs {
			t.Fatal("expected RebuildSnapshotIDs=false")
		}
		if len(plan.ResolvedSnapshotIDs) != 0 {
			t.Fatalf("expected empty ResolvedSnapshotIDs, got %v", plan.ResolvedSnapshotIDs)
		}
		if !slices.Equal(plan.CommittedSnapshotIDs, []string{"snap-a", "snap-other"}) {
			t.Fatalf("CommittedSnapshotIDs = %v, want [snap-a snap-other]", plan.CommittedSnapshotIDs)
		}
	})
}

func TestAggregateMakePrimarySnapshot(t *testing.T) {
	t.Run("round-trips A1, B, and sibling A2 provenance", func(t *testing.T) {
		aggA1 := Aggregate{
			SnapshotIDs: []string{"snap-b"},
			SnapshotLinks: map[string]SnapshotLink{
				"char-1": {CharacterID: "char-1", SnapshotID: "snap-b", OriginalSnapshotID: "snap-a1"},
			},
		}
		planA1 := aggA1.MakePrimarySnapshot("char-1", "snap-b", "snap-a1")
		if !planA1.Changed || planA1.UpdatedLink.SnapshotID != "snap-a1" || planA1.UpdatedLink.OriginalSnapshotID != "" {
			t.Fatalf("unexpected A1 plan: %+v", planA1)
		}
		if !slices.Equal(planA1.SnapshotIDs, []string{"snap-a1"}) {
			t.Fatalf("A1 SnapshotIDs = %v, want [snap-a1]", planA1.SnapshotIDs)
		}

		aggB := Aggregate{
			SnapshotIDs: []string{"snap-b"},
			SnapshotLinks: map[string]SnapshotLink{
				"char-1": {CharacterID: "char-1", SnapshotID: "snap-b", OriginalSnapshotID: ""},
			},
		}
		planB := aggB.MakePrimarySnapshot("char-1", "snap-b", "snap-a1")
		if !planB.Changed || planB.UpdatedLink.SnapshotID != "snap-a1" || planB.UpdatedLink.OriginalSnapshotID != "snap-b" {
			t.Fatalf("unexpected B plan: %+v", planB)
		}

		aggA2 := Aggregate{
			SnapshotIDs: []string{"snap-b"},
			SnapshotLinks: map[string]SnapshotLink{
				"char-1": {CharacterID: "char-1", SnapshotID: "snap-b", OriginalSnapshotID: "snap-a2"},
			},
		}
		planA2 := aggA2.MakePrimarySnapshot("char-1", "snap-b", "snap-a1")
		if !planA2.Changed || planA2.UpdatedLink.SnapshotID != "snap-a1" || planA2.UpdatedLink.OriginalSnapshotID != "snap-a2" {
			t.Fatalf("unexpected A2 plan: %+v", planA2)
		}

		for _, tc := range []struct {
			name           string
			plan           SnapshotRebindPlan
			wantOriginalID string
		}{
			{name: "A1", plan: planA1, wantOriginalID: "snap-a1"},
			{name: "B", plan: planB},
			{name: "A2", plan: planA2, wantOriginalID: "snap-a2"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				rebound := Aggregate{
					SnapshotIDs:   tc.plan.SnapshotIDs,
					SnapshotLinks: map[string]SnapshotLink{"char-1": tc.plan.UpdatedLink},
				}
				back := rebound.MakePrimarySnapshot("char-1", "snap-a1", "snap-b")
				if !back.Changed || back.UpdatedLink.SnapshotID != "snap-b" || back.UpdatedLink.OriginalSnapshotID != tc.wantOriginalID {
					t.Fatalf("unexpected round-trip plan: %+v", back)
				}
			})
		}
	})

	t.Run("preserves old primary ID still linked by another character", func(t *testing.T) {
		agg := Aggregate{
			SnapshotIDs: []string{"snap-b"},
			SnapshotLinks: map[string]SnapshotLink{
				"char-1": {CharacterID: "char-1", SnapshotID: "snap-b"},
				"char-2": {CharacterID: "char-2", SnapshotID: "snap-b"},
			},
		}
		plan := agg.MakePrimarySnapshot("char-1", "snap-b", "snap-a1")
		if !plan.Changed || plan.UpdatedLink.SnapshotID != "snap-a1" {
			t.Fatalf("expected char-1 link to move to snap-a1, got %+v", plan)
		}
		if !slices.Equal(plan.SnapshotIDs, []string{"snap-b", "snap-a1"}) {
			t.Fatalf("SnapshotIDs = %v, want [snap-b snap-a1]", plan.SnapshotIDs)
		}
	})

	t.Run("no-op when linked to unrelated snapshot", func(t *testing.T) {
		agg := Aggregate{
			SnapshotIDs: []string{"snap-other"},
			SnapshotLinks: map[string]SnapshotLink{
				"char-1": {CharacterID: "char-1", SnapshotID: "snap-other"},
			},
		}
		plan := agg.MakePrimarySnapshot("char-1", "snap-b", "snap-a1")
		if plan.Changed {
			t.Fatalf("expected no change, got %+v", plan)
		}
	})
}

func TestCanMakePrimarySnapshotLinkRejectsInvalidArguments(t *testing.T) {
	for _, tc := range []struct {
		name         string
		characterID  string
		oldPrimaryID string
		newPrimaryID string
	}{
		{name: "empty character ID", oldPrimaryID: "snap-b", newPrimaryID: "snap-a1"},
		{name: "empty old primary ID", characterID: "char-1", newPrimaryID: "snap-a1"},
		{name: "empty new primary ID", characterID: "char-1", oldPrimaryID: "snap-b"},
		{name: "identical primary IDs", characterID: "char-1", oldPrimaryID: "snap-b", newPrimaryID: "snap-b"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if CanMakePrimarySnapshotLink(tc.characterID, tc.oldPrimaryID, tc.newPrimaryID) {
				t.Fatal("expected CanMakePrimarySnapshotLink to reject invalid arguments")
			}
		})
	}
}
