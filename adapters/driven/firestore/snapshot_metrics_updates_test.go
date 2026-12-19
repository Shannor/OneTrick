package firestore

import (
	"maps"
	"oneTrick/core/stats"
	"testing"

	"cloud.google.com/go/firestore"
)

func TestPlanSnapshotMetricDeltaMovesOneMatch(t *testing.T) {
	old := snapshotMatchContribution{
		match: stats.CharacterMatchStat{SnapshotID: "old", Kills: 4, Deaths: 2, Assists: 1, Won: true},
		mode:  "trials",
	}
	updated := snapshotMatchContribution{
		match: stats.CharacterMatchStat{SnapshotID: "new", Kills: 7, Deaths: 3},
		mode:  "competitive",
	}
	remaining := stats.SnapshotMatchTotals{Games: 1, Kills: 2, Deaths: 4, Assists: 2}
	totals := snapshotTotalsByMode{
		"":       {"old": remaining.WithMatch(old.match)},
		"trials": {"old": stats.SnapshotMatchTotals{}.WithMatch(old.match)},
	}
	payload, err := encodeSnapshotMetrics(totals)
	if err != nil {
		t.Fatal(err)
	}
	ref := &firestore.DocumentRef{ID: "character"}
	writes, err := planSnapshotMetricDelta(nil, ref, snapshotMetricsDoc{Totals: payload}, old, updated)
	if err != nil {
		t.Fatal(err)
	}
	if len(writes) != 1 || writes[0].ref != ref || writes[0].data.Generation != "" {
		t.Fatalf("expected one inline rollup write, got %d writes", len(writes))
	}
	got, err := writes[0].data.decodeTotals()
	if err != nil {
		t.Fatal(err)
	}
	next := stats.SnapshotMatchTotals{Games: 1, Kills: 7, Deaths: 3}
	want := snapshotTotalsByMode{
		"":            {"old": remaining, "new": next},
		"competitive": {"new": next},
	}
	if !maps.EqualFunc(got, want, maps.Equal[map[string]stats.SnapshotMatchTotals]) {
		t.Fatalf("rollup after relinking = %v, want %v", got, want)
	}
}
