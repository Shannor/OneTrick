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
		"":       make(map[string]stats.SnapshotMatchTotals),
		"trials": make(map[string]stats.SnapshotMatchTotals),
	}
	for i := range 200 {
		id := strings.Repeat("s", 384) + fmt.Sprint(i)
		totals[""][id] = stats.SnapshotMatchTotals{Games: 2, Kills: i}
		totals["trials"][id] = stats.SnapshotMatchTotals{Games: 1, Kills: i}
	}
	writes, err := planSnapshotMetricsWrites(root, nil, "", totals)
	if err != nil {
		t.Fatal(err)
	}
	if len(writes) < 3 || writes[0].ref != root || writes[0].data.Generation == "" || len(writes[0].data.Totals) != 0 {
		t.Fatalf("expected a generation root and at least two child writes, got %d writes", len(writes))
	}
	reassembled := snapshotTotalsByMode{
		"":       make(map[string]stats.SnapshotMatchTotals),
		"trials": make(map[string]stats.SnapshotMatchTotals),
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
			for id, total := range bySnapshot {
				key := sha256.Sum256([]byte(id))
				for i := range len(write.ref.ID) {
					if write.ref.ID[i] != snapshotShardBit(key, i) {
						t.Fatalf("snapshot %q was placed in the wrong shard", id)
					}
				}
				if _, exists := reassembled[mode][id]; exists {
					t.Fatalf("snapshot %q is duplicated in mode %q", id, mode)
				}
				reassembled[mode][id] = total
			}
		}
	}
	for mode, want := range totals {
		if !maps.Equal(reassembled[mode], want) {
			t.Errorf("reassembled %q totals differ from the input", mode)
		}
	}
}
