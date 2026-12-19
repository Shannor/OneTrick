package firestore

import (
	"maps"
	"oneTrick/core/stats"
	"testing"

	"cloud.google.com/go/firestore"
)

func TestPlanSnapshotMetricDeltaMovesOneMatch(t *testing.T) {
	old := snapshotMatchContribution{
		match: stats.CharacterMatchStat{SnapshotID: "old", SessionID: "ses-1", Kills: 4, Deaths: 2, Assists: 1, Won: true},
		mode:  "trials",
	}
	updated := snapshotMatchContribution{
		match: stats.CharacterMatchStat{SnapshotID: "new", SessionID: "ses-1", Kills: 7, Deaths: 3},
		mode:  "competitive",
	}
	remaining := snapshotMetricsEntry{
		Totals:         stats.SnapshotMatchTotals{Games: 1, Kills: 2, Deaths: 4, Assists: 2},
		SessionMatches: map[string]int{"ses-1": 1},
	}
	totals := snapshotTotalsByMode{
		"":       {"old": {Totals: remaining.Totals, SessionMatches: maps.Clone(remaining.SessionMatches)}},
		"trials": {},
	}
	totals.applyMatch(old, true)
	payload, err := encodeSnapshotMetrics(totals)
	if err != nil {
		t.Fatal(err)
	}
	ref := &firestore.DocumentRef{ID: "character"}
	writes, err := planSnapshotMetricDelta(nil, ref, snapshotMetricsDoc{Totals: payload, SchemaVersion: snapshotMetricsSchemaVersion}, old, updated)
	if err != nil {
		t.Fatal(err)
	}
	if len(writes) != 1 || writes[0].ref != ref || writes[0].data.Generation != "" {
		t.Fatalf("expected one inline rollup write, got %d writes", len(writes))
	}
	if writes[0].data.SchemaVersion != snapshotMetricsSchemaVersion {
		t.Fatalf("expected schemaVersion=%d, got %d", snapshotMetricsSchemaVersion, writes[0].data.SchemaVersion)
	}
	got, err := writes[0].data.decodeTotals()
	if err != nil {
		t.Fatal(err)
	}
	next := snapshotMetricsEntry{
		Totals:         stats.SnapshotMatchTotals{Games: 1, Kills: 7, Deaths: 3},
		SessionMatches: map[string]int{"ses-1": 1},
	}
	want := snapshotTotalsByMode{
		"":            {"old": remaining, "new": next},
		"competitive": {"new": next},
	}
	if !maps.EqualFunc(got, want, func(a, b map[string]snapshotMetricsEntry) bool {
		return maps.EqualFunc(a, b, equalSnapshotMetricsEntry)
	}) {
		t.Fatalf("rollup after relinking = %v, want %v", got, want)
	}
}

func TestPlanSnapshotMetricDeltaClearsSessionWithoutDroppingMatch(t *testing.T) {
	before := snapshotMatchContribution{
		match: stats.CharacterMatchStat{SnapshotID: "snap-1", SessionID: "ses-1", Kills: 4, Deaths: 2, Won: true},
		mode:  "trials",
	}
	after := snapshotMatchContribution{
		match: stats.CharacterMatchStat{SnapshotID: "snap-1", SessionID: "", Kills: 4, Deaths: 2, Won: true},
		mode:  "trials",
	}
	totals := make(snapshotTotalsByMode)
	totals.applyMatch(before, true)
	payload, err := encodeSnapshotMetrics(totals)
	if err != nil {
		t.Fatal(err)
	}
	ref := &firestore.DocumentRef{ID: "character"}
	writes, err := planSnapshotMetricDelta(nil, ref, snapshotMetricsDoc{Totals: payload, SchemaVersion: snapshotMetricsSchemaVersion}, before, after)
	if err != nil {
		t.Fatal(err)
	}
	got, err := writes[0].data.decodeTotals()
	if err != nil {
		t.Fatal(err)
	}
	wantEntry := snapshotMetricsEntry{Totals: stats.SnapshotMatchTotals{Games: 1, Kills: 4, Deaths: 2, Wins: 1}}
	if !equalSnapshotMetricsEntry(got[""]["snap-1"], wantEntry) {
		t.Fatalf("expected all-mode entry %+v, got %+v", wantEntry, got[""]["snap-1"])
	}
	if !equalSnapshotMetricsEntry(got["trials"]["snap-1"], wantEntry) {
		t.Fatalf("expected trials entry %+v, got %+v", wantEntry, got["trials"]["snap-1"])
	}
}

func TestSnapshotMetricsDocIsColdOrStale(t *testing.T) {
	if !(snapshotMetricsDoc{}).isColdOrStale() {
		t.Fatal("empty doc must be cold")
	}
	if !(snapshotMetricsDoc{Totals: []byte(`{}`)}).isColdOrStale() {
		t.Fatal("v1 doc without schemaVersion must be treated as stale")
	}
	if !(snapshotMetricsDoc{Generation: "gen-1", SchemaVersion: 1}).isColdOrStale() {
		t.Fatal("sharded v1 doc must be treated as stale")
	}
	if (snapshotMetricsDoc{Totals: []byte(`{}`), SchemaVersion: snapshotMetricsSchemaVersion}).isColdOrStale() {
		t.Fatal("current inline doc should not be stale")
	}
	if (snapshotMetricsDoc{Generation: "gen-1", SchemaVersion: snapshotMetricsSchemaVersion}).isColdOrStale() {
		t.Fatal("current sharded doc should not be stale")
	}
}
