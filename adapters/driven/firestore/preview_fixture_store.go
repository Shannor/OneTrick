package firestore

import (
	"context"
	"fmt"
	"oneTrick/core/activity"
	"oneTrick/core/domain"

	"cloud.google.com/go/firestore"
)

// PreviewFixtures contains the synthetic documents copied to branch sandboxes.
type PreviewFixtures struct {
	Users      []domain.User
	Snapshots  []domain.CharacterSnapshot
	Histories  []domain.HistoryEntry
	Sessions   []domain.Session
	Aggregates []domain.Aggregate
	Reports    []activity.CarnageReport
}

// SeedPreviewFixtures writes the entire fixture set atomically. Stable document
// IDs let an operator retry the seed without adding duplicate records.
func SeedPreviewFixtures(ctx context.Context, db *firestore.Client, fixtures PreviewFixtures) error {
	batch := db.Batch()
	for _, u := range fixtures.Users {
		batch.Set(db.Collection(usersCollection).Doc(u.ID), toUserDoc(u))
	}
	for _, snapshot := range fixtures.Snapshots {
		batch.Set(db.Collection(snapshotsCollection).Doc(snapshot.ID), toSnapshotDoc(snapshot))
	}
	for _, history := range fixtures.Histories {
		ref := db.Collection(snapshotsCollection).Doc(history.ParentID).Collection(historiesCollection).Doc(history.ID)
		batch.Set(ref, toHistoryDoc(history))
	}
	for _, session := range fixtures.Sessions {
		batch.Set(db.Collection(sessionsCollection).Doc(session.ID), toSessionDoc(session))
	}
	for _, aggregate := range fixtures.Aggregates {
		batch.Set(db.Collection(aggregatesCollection).Doc(aggregate.ID), toAggregateDoc(aggregate))
	}
	for _, report := range fixtures.Reports {
		batch.Set(db.Collection(previewReportsCollection).Doc(report.ActivityDetails.InstanceID), toPreviewReportDoc(report))
	}
	if _, err := batch.Commit(ctx); err != nil {
		return fmt.Errorf("commit preview fixtures: %w", err)
	}
	return nil
}
