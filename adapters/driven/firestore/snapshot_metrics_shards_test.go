package firestore

import (
	"crypto/sha256"
	"fmt"
	"maps"
	"oneTrick/core/stats"
	"strings"
	"testing"

	"cloud.google.com/go/firestore"
)

func TestPlanSnapshotMetricsWritesPartitionsLargeRollup(t *testing.T) {
	// Planning only constructs document references. It performs no RPCs.
	root := new(firestore.Client).Collection("rollups").Doc("character")
	totals := snapshotTotalsByMode{
		"":       make(map[string]snapshotMetricsEntry),
		"trials": make(map[string]snapshotMetricsEntry),
	}
	for i := range 200 {
		id := strings.Repeat("s", 384) + fmt.Sprint(i)
		totals[""][id] = snapshotMetricsEntry{Totals: stats.SnapshotMatchTotals{Games: 2, Kills: i}}
		totals["trials"][id] = snapshotMetricsEntry{Totals: stats.SnapshotMatchTotals{Games: 1, Kills: i}}
	}
	writes, err := planSnapshotMetricsWrites(root, nil, "", totals)
	if err != nil {
		t.Fatal(err)
	}
	if len(writes) < 3 || writes[0].ref != root || writes[0].data.Generation == "" || len(writes[0].data.Totals) != 0 {
		t.Fatalf("expected a generation root and at least two child writes, got %d writes", len(writes))
	}
	if writes[0].data.SchemaVersion != snapshotMetricsSchemaVersion {
		t.Fatalf("expected schemaVersion=%d on root, got %d", snapshotMetricsSchemaVersion, writes[0].data.SchemaVersion)
	}
	reassembled := snapshotTotalsByMode{
		"":       make(map[string]snapshotMetricsEntry),
		"trials": make(map[string]snapshotMetricsEntry),
	}
	for _, write := range writes[1:] {
		if !write.data.Leaf {
			continue
		}
		if len(write.data.Totals) > maxSnapshotMetricsBytes {
			t.Fatalf("leaf %q exceeds the document size budget", write.ref.ID)
		}
		leaf, err := write.data.decodeTotals()
		if err != nil {
			t.Fatal(err)
		}
		for mode, bySnapshot := range leaf {
			for id, entry := range bySnapshot {
				key := sha256.Sum256([]byte(id))
				for i := range len(write.ref.ID) {
					if write.ref.ID[i] != snapshotShardBit(key, i) {
						t.Fatalf("snapshot %q was placed in the wrong shard", id)
					}
				}
				if _, exists := reassembled[mode][id]; exists {
					t.Fatalf("snapshot %q is duplicated in mode %q", id, mode)
				}
				reassembled[mode][id] = entry
			}
		}
	}
	for mode, want := range totals {
		if !maps.EqualFunc(reassembled[mode], want, equalSnapshotMetricsEntry) {
			t.Errorf("reassembled %q totals differ from the input", mode)
		}
	}
}

func equalSnapshotMetricsEntry(a, b snapshotMetricsEntry) bool {
	return a.Totals == b.Totals && maps.Equal(a.SessionMatches, b.SessionMatches)
}
