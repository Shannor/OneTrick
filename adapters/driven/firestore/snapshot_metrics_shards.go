package firestore

import (
	"context"
	"crypto/sha256"
	"fmt"
	"time"

	"cloud.google.com/go/firestore"
)

type snapshotMetricsWrite struct {
	ref  *firestore.DocumentRef
	data snapshotMetricsDoc
}

func (w snapshotMetricsWrite) sizeEstimate() int {
	// Allow for protobuf framing and Firestore's old and new index entries.
	return len(w.data.Totals) + 2*len(w.ref.Path) + 8*1024
}

func snapshotMetricsWritesFit(writes []snapshotMetricsWrite, cold []*firestore.DocumentRef) bool {
	size := 0
	for _, write := range writes {
		size += write.sizeEstimate()
	}
	for _, ref := range cold {
		size += (snapshotMetricsWrite{ref: ref}).sizeEstimate()
	}
	return size <= snapshotMetricsWriteBudget
}

func snapshotMetricsShards(root *firestore.DocumentRef, generation string) *firestore.CollectionRef {
	return root.Collection("generations").Doc(generation).Collection("shards")
}

func snapshotShardBit(key [sha256.Size]byte, depth int) byte {
	bit := (key[depth/8] >> (7 - depth%8)) & 1
	return '0' + bit
}

// planSnapshotMetricsWrites replaces an oversized leaf with a branch and two
// children. Snapshot IDs stay together across modes and use stable hash paths.
func planSnapshotMetricsWrites(ref *firestore.DocumentRef, shards *firestore.CollectionRef, prefix string, totals snapshotTotalsByMode) ([]snapshotMetricsWrite, error) {
	payload, err := encodeSnapshotMetrics(totals)
	if err != nil {
		return nil, err
	}
	if len(payload) <= maxSnapshotMetricsBytes {
		return []snapshotMetricsWrite{{ref, snapshotMetricsDoc{Totals: payload, Leaf: prefix != "", SchemaVersion: snapshotMetricsSchemaVersion}}}, nil
	}
	if len(prefix) >= sha256.Size*8 {
		return nil, fmt.Errorf("snapshot metrics shard still exceeds the document size limit at maximum depth")
	}

	branch := snapshotMetricsDoc{SchemaVersion: snapshotMetricsSchemaVersion}
	if shards == nil {
		branch.Generation = ref.Collection("generations").NewDoc().ID
		shards = snapshotMetricsShards(ref, branch.Generation)
	}
	children := [2]snapshotTotalsByMode{make(snapshotTotalsByMode), make(snapshotTotalsByMode)}
	for mode, bySnapshot := range totals {
		for id, entry := range bySnapshot {
			child := children[snapshotShardBit(sha256.Sum256([]byte(id)), len(prefix))-'0']
			if child[mode] == nil {
				child[mode] = make(map[string]snapshotMetricsEntry)
			}
			child[mode][id] = entry
		}
	}

	writes := []snapshotMetricsWrite{{ref, branch}}
	for i, child := range children {
		childPrefix := prefix + string(byte('0'+i))
		planned, err := planSnapshotMetricsWrites(shards.Doc(childPrefix), shards, childPrefix, child)
		if err != nil {
			return nil, err
		}
		writes = append(writes, planned...)
	}
	return writes, nil
}

func writeSnapshotMetricsShards(ctx context.Context, db *firestore.Client, writes []snapshotMetricsWrite) error {
	writer := db.BulkWriter(ctx)
	jobs := make([]*firestore.BulkWriterJob, 0, len(writes))
	batchBytes := 0
	for _, write := range writes {
		size := write.sizeEstimate()
		if batchBytes+size > snapshotMetricsWriteBudget {
			writer.Flush()
			batchBytes = 0
		}
		job, err := writer.Set(write.ref, write.data)
		if err != nil {
			writer.End()
			return fmt.Errorf("queue snapshot metrics shard: %w", err)
		}
		jobs = append(jobs, job)
		batchBytes += size
	}
	writer.End()
	for _, job := range jobs {
		if _, err := job.Results(); err != nil {
			return fmt.Errorf("write snapshot metrics shard: %w", err)
		}
	}
	return nil
}

func cleanupSnapshotMetricsShards(ctx context.Context, db *firestore.Client, writes []snapshotMetricsWrite) {
	if len(writes) == 0 {
		return
	}
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	writer := db.BulkWriter(cleanupCtx)
	for _, write := range writes {
		_, _ = writer.Delete(write.ref)
	}
	writer.End()
}

func snapshotMetricsLeaf(tx *firestore.Transaction, shards *firestore.CollectionRef, id string, reads map[string]snapshotMetricsDoc) (string, snapshotMetricsDoc, error) {
	key := sha256.Sum256([]byte(id))
	prefix := ""
	for depth := range sha256.Size * 8 {
		prefix += string(snapshotShardBit(key, depth))
		stored, ok := reads[prefix]
		if !ok {
			doc, err := tx.Get(shards.Doc(prefix))
			if err != nil {
				return "", snapshotMetricsDoc{}, fmt.Errorf("read snapshot metrics shard: %w", err)
			}
			stored, err = readSnapshotMetricsDoc(doc)
			if err != nil {
				return "", snapshotMetricsDoc{}, err
			}
			reads[prefix] = stored
		}
		if stored.Leaf {
			return prefix, stored, nil
		}
	}
	return "", snapshotMetricsDoc{}, fmt.Errorf("snapshot metrics shard exceeds maximum depth")
}
