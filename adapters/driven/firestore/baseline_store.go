package firestore

import (
	"context"
	"errors"
	"oneTrick/core/baseline"
	"oneTrick/core/goal"
	"time"

	"cloud.google.com/go/firestore"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type BaselineStore struct {
	db *firestore.Client
}

func NewBaselineStore(db *firestore.Client) *BaselineStore {
	return &BaselineStore{db: db}
}

func (s *BaselineStore) Get(ctx context.Context, key baseline.Key) (baseline.Report, error) {
	snapshot, err := s.ref(key).Get(ctx)
	return decodeBaseline(snapshot, err)
}

func (s *BaselineStore) Save(ctx context.Context, key baseline.Key, report baseline.Report) (baseline.Report, error) {
	ref := s.ref(key)
	var saved baseline.Report
	err := s.db.RunTransaction(ctx, func(_ context.Context, tx *firestore.Transaction) error {
		existing, err := decodeBaseline(tx.Get(ref))
		switch {
		case err == nil && report.ComputedAt.Before(existing.RefreshAvailableAt):
			saved = existing
			return nil
		case err != nil && !errors.Is(err, baseline.ErrNotFound):
			return err
		}
		saved = report
		return tx.Set(ref, toBaselineDoc(report))
	})
	if err != nil {
		return baseline.Report{}, err
	}
	return saved, nil
}

func (s *BaselineStore) ref(key baseline.Key) *firestore.DocumentRef {
	return s.db.Collection(usersCollection).Doc(key.UserID).Collection("characterBaselines").
		Doc(key.MembershipID + "_" + key.CharacterID)
}

func decodeBaseline(snapshot *firestore.DocumentSnapshot, err error) (baseline.Report, error) {
	if status.Code(err) == codes.NotFound {
		return baseline.Report{}, baseline.ErrNotFound
	}
	if err != nil {
		return baseline.Report{}, err
	}
	var doc baselineDoc
	if err := snapshot.DataTo(&doc); err != nil {
		return baseline.Report{}, err
	}
	if doc.MatchLimit != baseline.MatchLimit {
		return baseline.Report{}, baseline.ErrNotFound
	}
	return doc.toReport(), nil
}

type baselineDoc struct {
	MatchLimit         int              `firestore:"matchLimit"`
	OldestMatchAt      time.Time        `firestore:"oldestMatchAt,omitempty"`
	NewestMatchAt      time.Time        `firestore:"newestMatchAt,omitempty"`
	WindowStart        time.Time        `firestore:"windowStart"`
	ComputedAt         time.Time        `firestore:"computedAt"`
	RefreshAvailableAt time.Time        `firestore:"refreshAvailableAt"`
	Overall            baselineStatsDoc `firestore:"overall"`
}

type baselineStatsDoc struct {
	MatchesPlayed int     `firestore:"matchesPlayed"`
	KD            float64 `firestore:"kd"`
	WinRate       float64 `firestore:"winRate"`
}

func toBaselineDoc(r baseline.Report) baselineDoc {
	return baselineDoc{
		MatchLimit:    baseline.MatchLimit,
		OldestMatchAt: r.OldestMatchAt, NewestMatchAt: r.NewestMatchAt,
		WindowStart: r.WindowStart, ComputedAt: r.ComputedAt, RefreshAvailableAt: r.RefreshAvailableAt,
		Overall: baselineStatsDoc(r.Overall),
	}
}

func (d baselineDoc) toReport() baseline.Report {
	return baseline.Report{
		OldestMatchAt: d.OldestMatchAt, NewestMatchAt: d.NewestMatchAt,
		WindowStart: d.WindowStart, ComputedAt: d.ComputedAt, RefreshAvailableAt: d.RefreshAvailableAt,
		Overall: baseline.Stats(d.Overall),
	}
}

func (s *BaselineStore) ReadGoalBaseline(ctx context.Context, key goal.Key, membershipID string) (goal.Baseline, error) {
	report, err := s.Get(ctx, baseline.Key{UserID: key.UserID, CharacterID: key.CharacterID, MembershipID: membershipID})
	if errors.Is(err, baseline.ErrNotFound) {
		return goal.Baseline{}, nil
	}
	if err != nil {
		return goal.Baseline{}, err
	}
	return goal.Baseline{
		KD: report.Overall.KD, WinRate: report.Overall.WinRate, MatchesPlayed: report.Overall.MatchesPlayed,
	}, nil
}
