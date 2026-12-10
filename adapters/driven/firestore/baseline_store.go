package firestore

import (
	"context"
	"errors"
	"oneTrick/core/baseline"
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
	if doc.WeaponHistoryScope != baselineWeaponHistoryScope || doc.MatchLimit != baseline.MatchLimit {
		return baseline.Report{}, baseline.ErrNotFound
	}
	return doc.toReport(), nil
}

const baselineWeaponHistoryScope = "bungieAllTimePvP"

type baselineDoc struct {
	MatchLimit         int                     `firestore:"matchLimit"`
	OldestMatchAt      time.Time               `firestore:"oldestMatchAt,omitempty"`
	NewestMatchAt      time.Time               `firestore:"newestMatchAt,omitempty"`
	WeaponHistoryScope string                  `firestore:"weaponHistoryScope"`
	WindowStart        time.Time               `firestore:"windowStart"`
	ComputedAt         time.Time               `firestore:"computedAt"`
	RefreshAvailableAt time.Time               `firestore:"refreshAvailableAt"`
	Overall            baselineStatsDoc        `firestore:"overall"`
	ThreeVsThree       baselineStatsDoc        `firestore:"threeVsThree"`
	SixVsSix           baselineStatsDoc        `firestore:"sixVsSix"`
	OtherMatches       int                     `firestore:"otherMatches"`
	StrongestMaps      []baselineMapDoc        `firestore:"strongestMaps"`
	ProblemMaps        []baselineMapDoc        `firestore:"problemMaps"`
	TopWeaponTypes     []baselineWeaponTypeDoc `firestore:"topWeaponTypes"`

	StarterGoals []baselineGoalDoc `firestore:"starterGoals"`
}

type baselineStatsDoc struct {
	MatchesPlayed int     `firestore:"matchesPlayed"`
	Wins          int     `firestore:"wins"`
	Losses        int     `firestore:"losses"`
	Kills         int     `firestore:"kills"`
	Deaths        int     `firestore:"deaths"`
	Assists       int     `firestore:"assists"`
	SecondsPlayed int     `firestore:"secondsPlayed"`
	KD            float64 `firestore:"kd"`
	KDA           float64 `firestore:"kda"`
	WinRate       float64 `firestore:"winRate"`
}

type baselineMapDoc struct {
	Hash  int64            `firestore:"hash"`
	Name  string           `firestore:"name"`
	Stats baselineStatsDoc `firestore:"stats"`
}

type baselineWeaponTypeDoc struct {
	Name             string  `firestore:"name"`
	Kills            int     `firestore:"kills"`
	KillShare        float64 `firestore:"killShare"`
	HasPrecisionRate bool    `firestore:"hasPrecisionRate"`
	PrecisionRate    float64 `firestore:"precisionRate"`
}

type baselineGoalDoc struct {
	Type        string  `firestore:"type"`
	Target      float64 `firestore:"target"`
	MatchWindow int     `firestore:"matchWindow"`
	MapHash     int64   `firestore:"mapHash"`
}

func toBaselineDoc(r baseline.Report) baselineDoc {
	doc := baselineDoc{
		WeaponHistoryScope: baselineWeaponHistoryScope,
		MatchLimit:         baseline.MatchLimit,
		OldestMatchAt:      r.OldestMatchAt, NewestMatchAt: r.NewestMatchAt,
		WindowStart: r.WindowStart, ComputedAt: r.ComputedAt, RefreshAvailableAt: r.RefreshAvailableAt,
		Overall: baselineStatsDoc(r.Overall), ThreeVsThree: baselineStatsDoc(r.ThreeVsThree),
		SixVsSix: baselineStatsDoc(r.SixVsSix), OtherMatches: r.OtherMatches,
		StrongestMaps: toBaselineMapDocs(r.StrongestMaps), ProblemMaps: toBaselineMapDocs(r.ProblemMaps),

		TopWeaponTypes: make([]baselineWeaponTypeDoc, 0, len(r.TopWeaponTypes)),
		StarterGoals:   make([]baselineGoalDoc, 0, len(r.StarterGoals)),
	}
	for _, w := range r.TopWeaponTypes {
		doc.TopWeaponTypes = append(doc.TopWeaponTypes, baselineWeaponTypeDoc(w))
	}
	for _, g := range r.StarterGoals {
		doc.StarterGoals = append(doc.StarterGoals, baselineGoalDoc(g))
	}
	return doc
}

func (d baselineDoc) toReport() baseline.Report {
	report := baseline.Report{
		OldestMatchAt: d.OldestMatchAt, NewestMatchAt: d.NewestMatchAt,
		WindowStart: d.WindowStart, ComputedAt: d.ComputedAt, RefreshAvailableAt: d.RefreshAvailableAt,
		Overall: baseline.Stats(d.Overall), ThreeVsThree: baseline.Stats(d.ThreeVsThree),
		SixVsSix: baseline.Stats(d.SixVsSix), OtherMatches: d.OtherMatches,
		StrongestMaps: fromBaselineMapDocs(d.StrongestMaps), ProblemMaps: fromBaselineMapDocs(d.ProblemMaps),

		TopWeaponTypes: make([]baseline.WeaponTypeStats, 0, len(d.TopWeaponTypes)),
		StarterGoals:   make([]baseline.Goal, 0, len(d.StarterGoals)),
	}
	for _, w := range d.TopWeaponTypes {
		report.TopWeaponTypes = append(report.TopWeaponTypes, baseline.WeaponTypeStats(w))
	}
	for _, g := range d.StarterGoals {
		switch g.Type {
		case baseline.GoalRollingKD, baseline.GoalRollingWinRate, baseline.GoalTrackedMatches:
			report.StarterGoals = append(report.StarterGoals, baseline.Goal(g))
		}
	}
	return report
}

func toBaselineMapDocs(maps []baseline.MapStats) []baselineMapDoc {
	result := make([]baselineMapDoc, 0, len(maps))
	for _, m := range maps {
		result = append(result, baselineMapDoc{Hash: m.Hash, Name: m.Name, Stats: baselineStatsDoc(m.Stats)})
	}
	return result
}

func fromBaselineMapDocs(maps []baselineMapDoc) []baseline.MapStats {
	result := make([]baseline.MapStats, 0, len(maps))
	for _, m := range maps {
		result = append(result, baseline.MapStats{Hash: m.Hash, Name: m.Name, Stats: baseline.Stats(m.Stats)})
	}
	return result
}
