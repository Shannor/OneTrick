package firestore

import (
	"context"
	"errors"
	"oneTrick/core/baseline"
	"oneTrick/ptr"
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
	return doc.toReport(), nil
}

type baselineDoc struct {
	WindowStart        time.Time               `firestore:"windowStart"`
	ComputedAt         time.Time               `firestore:"computedAt"`
	RefreshAvailableAt time.Time               `firestore:"refreshAvailableAt"`
	Overall            baselineStatsDoc        `firestore:"overall"`
	ThreeVsThree       baselineStatsDoc        `firestore:"threeVsThree"`
	SixVsSix           baselineStatsDoc        `firestore:"sixVsSix"`
	OtherMatches       int                     `firestore:"otherMatches"`
	StrongestMaps      []baselineMapDoc        `firestore:"strongestMaps"`
	ProblemMaps        []baselineMapDoc        `firestore:"problemMaps"`
	TopWeapons         []baselineWeaponDoc     `firestore:"topWeapons"`
	TopWeaponTypes     []baselineWeaponTypeDoc `firestore:"topWeaponTypes"`
	CompRank           *compRankSnapshotDoc    `firestore:"compRank,omitempty"`
	NextRankPoints     int                     `firestore:"nextRankPoints"`
	NextRankDivision   string                  `firestore:"nextRankDivision"`
	EquippedWeapons    []baselineItemDoc       `firestore:"equippedWeapons"`
	Subclass           baselineItemDoc         `firestore:"subclass"`
	StarterGoals       []baselineGoalDoc       `firestore:"starterGoals"`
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

type baselineItemDoc struct {
	Hash            int64  `firestore:"hash"`
	Name            string `firestore:"name"`
	IconURL         string `firestore:"iconUrl"`
	WeaponType      string `firestore:"weaponType"`
	TierType        int    `firestore:"tierType"`
	RoundsPerMinute int    `firestore:"roundsPerMinute"`
}

type baselineWeaponDoc struct {
	Item           baselineItemDoc `firestore:"item"`
	Kills          int             `firestore:"kills"`
	KillShare      float64         `firestore:"killShare"`
	PrecisionKills int             `firestore:"precisionKills"`
	PrecisionRate  float64         `firestore:"precisionRate"`
}

type baselineWeaponTypeDoc struct {
	RoundsPerMinute int     `firestore:"roundsPerMinute"`
	Name            string  `firestore:"name"`
	Kills           int     `firestore:"kills"`
	KillShare       float64 `firestore:"killShare"`
	PrecisionKills  int     `firestore:"precisionKills"`
	PrecisionRate   float64 `firestore:"precisionRate"`
}

type baselineGoalDoc struct {
	Type        string  `firestore:"type"`
	Target      float64 `firestore:"target"`
	MatchWindow int     `firestore:"matchWindow"`
	MapHash     int64   `firestore:"mapHash"`
	Division    string  `firestore:"division"`
}

func toBaselineDoc(r baseline.Report) baselineDoc {
	doc := baselineDoc{
		WindowStart: r.WindowStart, ComputedAt: r.ComputedAt, RefreshAvailableAt: r.RefreshAvailableAt,
		Overall: baselineStatsDoc(r.Overall), ThreeVsThree: baselineStatsDoc(r.ThreeVsThree),
		SixVsSix: baselineStatsDoc(r.SixVsSix), OtherMatches: r.OtherMatches,
		StrongestMaps: toBaselineMapDocs(r.StrongestMaps), ProblemMaps: toBaselineMapDocs(r.ProblemMaps),
		TopWeapons:     make([]baselineWeaponDoc, 0, len(r.TopWeapons)),
		TopWeaponTypes: make([]baselineWeaponTypeDoc, 0, len(r.TopWeaponTypes)),
		NextRankPoints: r.Profile.NextRankPoints, NextRankDivision: r.Profile.NextRankDivision,
		EquippedWeapons: make([]baselineItemDoc, 0, len(r.Profile.EquippedWeapons)),
		Subclass:        baselineItemDoc(r.Profile.Subclass),
		StarterGoals:    make([]baselineGoalDoc, 0, len(r.StarterGoals)),
	}
	if r.Profile.HasCompRank {
		doc.CompRank = toCompRankSnapshotDoc(&r.Profile.CompRank)
	}
	for _, w := range r.TopWeapons {
		doc.TopWeapons = append(doc.TopWeapons, baselineWeaponDoc{
			Item: baselineItemDoc(w.Item), Kills: w.Kills, KillShare: w.KillShare,
			PrecisionKills: w.PrecisionKills, PrecisionRate: w.PrecisionRate,
		})
	}
	for _, w := range r.TopWeaponTypes {
		doc.TopWeaponTypes = append(doc.TopWeaponTypes, baselineWeaponTypeDoc(w))
	}
	for _, w := range r.Profile.EquippedWeapons {
		doc.EquippedWeapons = append(doc.EquippedWeapons, baselineItemDoc(w))
	}
	for _, g := range r.StarterGoals {
		doc.StarterGoals = append(doc.StarterGoals, baselineGoalDoc(g))
	}
	return doc
}

func (d baselineDoc) toReport() baseline.Report {
	report := baseline.Report{
		WindowStart: d.WindowStart, ComputedAt: d.ComputedAt, RefreshAvailableAt: d.RefreshAvailableAt,
		Overall: baseline.Stats(d.Overall), ThreeVsThree: baseline.Stats(d.ThreeVsThree),
		SixVsSix: baseline.Stats(d.SixVsSix), OtherMatches: d.OtherMatches,
		StrongestMaps: fromBaselineMapDocs(d.StrongestMaps), ProblemMaps: fromBaselineMapDocs(d.ProblemMaps),
		TopWeapons:     make([]baseline.WeaponStats, 0, len(d.TopWeapons)),
		TopWeaponTypes: make([]baseline.WeaponTypeStats, 0, len(d.TopWeaponTypes)),
		StarterGoals:   make([]baseline.Goal, 0, len(d.StarterGoals)),
		Profile: baseline.Profile{
			CompRank: ptr.Deref(fromCompRankSnapshotDoc(d.CompRank)), HasCompRank: d.CompRank != nil,
			NextRankPoints: d.NextRankPoints, NextRankDivision: d.NextRankDivision,
			EquippedWeapons: make([]baseline.Item, 0, len(d.EquippedWeapons)), Subclass: baseline.Item(d.Subclass),
		},
	}
	for _, w := range d.TopWeapons {
		report.TopWeapons = append(report.TopWeapons, baseline.WeaponStats{
			Item: baseline.Item(w.Item), Kills: w.Kills, KillShare: w.KillShare,
			PrecisionKills: w.PrecisionKills, PrecisionRate: w.PrecisionRate,
		})
	}
	for _, w := range d.TopWeaponTypes {
		report.TopWeaponTypes = append(report.TopWeaponTypes, baseline.WeaponTypeStats(w))
	}
	for _, w := range d.EquippedWeapons {
		report.Profile.EquippedWeapons = append(report.Profile.EquippedWeapons, baseline.Item(w))
	}
	for _, g := range d.StarterGoals {
		report.StarterGoals = append(report.StarterGoals, baseline.Goal(g))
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
