package firestore

import (
	"context"
	"errors"
	"oneTrick/core/domain"
	"oneTrick/core/goal"
	"time"

	"cloud.google.com/go/firestore"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type GoalStore struct {
	db *firestore.Client
}

func NewGoalStore(db *firestore.Client) *GoalStore {
	return &GoalStore{db: db}
}

func (s *GoalStore) scope(key goal.Key) *firestore.DocumentRef {
	return s.db.Collection(usersCollection).Doc(key.UserID).Collection("characterGoals").Doc(key.CharacterID)
}

func activeGoals(ref *firestore.DocumentRef) firestore.Query {
	return ref.Collection("goals").Where("status", "==", goal.Active).Limit(goal.MaxActiveGoals)
}

func (s *GoalStore) List(ctx context.Context, key goal.Key) ([]goal.Goal, error) {
	query := s.scope(key).Collection("goals").OrderBy("createdAt", firestore.Desc)
	return readGoals(query.Documents(ctx))
}

func (s *GoalStore) ListActive(ctx context.Context, key goal.Key) ([]goal.Goal, error) {
	return readGoals(activeGoals(s.scope(key)).Documents(ctx))
}

func readGoals(iter *firestore.DocumentIterator) ([]goal.Goal, error) {
	defer iter.Stop()
	snapshots, err := iter.GetAll()
	if err != nil {
		return nil, err
	}
	items := make([]goal.Goal, 0, len(snapshots))
	for _, snapshot := range snapshots {
		item, err := decodeGoal(snapshot, nil)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, nil
}

func (s *GoalStore) Create(ctx context.Context, key goal.Key, item goal.Goal) (goal.Goal, error) {
	scope := s.scope(key)
	ref := scope.Collection("goals").NewDoc()
	item.ID = ref.ID
	err := s.db.RunTransaction(ctx, func(_ context.Context, tx *firestore.Transaction) error {
		// Concurrent creates serialize on the same character document, including when the active list is empty.
		if _, err := tx.Get(scope); err != nil && status.Code(err) != codes.NotFound {
			return err
		}
		iter := tx.Documents(activeGoals(scope))
		defer iter.Stop()
		existing, err := iter.GetAll()
		if err != nil {
			return err
		}
		if len(existing) >= goal.MaxActiveGoals {
			return goal.ErrActiveLimit
		}
		if err := tx.Set(scope, map[string]any{"updatedAt": firestore.ServerTimestamp}); err != nil {
			return err
		}
		return tx.Create(ref, toGoalDoc(item))
	})
	if err != nil {
		return goal.Goal{}, err
	}
	return item, nil
}

func (s *GoalStore) Update(ctx context.Context, key goal.Key, id string, input goal.UpdateInput, at time.Time) error {
	ref := s.scope(key).Collection("goals").Doc(id)
	return s.db.RunTransaction(ctx, func(_ context.Context, tx *firestore.Transaction) error {
		item, err := decodeGoal(tx.Get(ref))
		if err != nil {
			return err
		}
		updated, err := item.WithUpdate(input, at)
		if err != nil || updated.Revision == item.Revision {
			return err
		}
		return tx.Set(ref, toGoalDoc(updated))
	})
}

func (s *GoalStore) Delete(ctx context.Context, key goal.Key, id string) error {
	ref := s.scope(key).Collection("goals").Doc(id)
	_, err := ref.Delete(ctx, firestore.Exists)
	if status.Code(err) == codes.NotFound || status.Code(err) == codes.FailedPrecondition {
		return goal.ErrNotFound
	}
	return err
}

const pendingGoalMatchesField = "pendingMatchesFrom"

type goalCheckpointDoc struct {
	From time.Time `firestore:"pendingMatchesFrom"`
}

func (s *GoalStore) PendingMatches(ctx context.Context, key goal.Key) (goal.MatchCheckpoint, error) {
	doc, err := s.scope(key).Get(ctx)
	if status.Code(err) == codes.NotFound {
		return goal.MatchCheckpoint{}, nil
	}
	if err != nil {
		return goal.MatchCheckpoint{}, err
	}
	var pending goalCheckpointDoc
	if err := doc.DataTo(&pending); err != nil {
		return goal.MatchCheckpoint{}, err
	}
	return goal.MatchCheckpoint{From: pending.From, Version: doc.UpdateTime}, nil
}

type goalCheckpointWrite struct {
	ref  *firestore.DocumentRef
	from time.Time
}

// planMatchCheckpoint is read before the aggregate transaction queues its writes.
func (s *GoalStore) planMatchCheckpoint(tx *firestore.Transaction, characterID string, link domain.SnapshotLink, period time.Time) (goalCheckpointWrite, error) {
	if s == nil || characterID == "" || link.UserID == "" || link.SessionID == "" || period.IsZero() {
		return goalCheckpointWrite{}, nil
	}
	ref := s.scope(goal.Key{UserID: link.UserID, CharacterID: characterID})
	doc, err := tx.Get(ref)
	if status.Code(err) == codes.NotFound {
		// The character has never created a goal.
		return goalCheckpointWrite{}, nil
	}
	if err != nil {
		return goalCheckpointWrite{}, err
	}
	var pending goalCheckpointDoc
	if err := doc.DataTo(&pending); err != nil {
		return goalCheckpointWrite{}, err
	}
	if !pending.From.IsZero() && pending.From.Before(period) {
		period = pending.From
	}
	return goalCheckpointWrite{ref: ref, from: period}, nil
}

func (w goalCheckpointWrite) apply(tx *firestore.Transaction) error {
	if w.ref == nil {
		return nil
	}
	// UpdateTime must advance even when the oldest pending match stays the same.
	return tx.Update(w.ref, []firestore.Update{
		{Path: pendingGoalMatchesField, Value: w.from},
		{Path: "updatedAt", Value: firestore.ServerTimestamp},
	})
}

func (s *GoalStore) ApplyMatchCheckpoint(ctx context.Context, key goal.Key, checkpoint goal.MatchCheckpoint, candidates []goal.Completion) ([]goal.Goal, error) {
	scope := s.scope(key)
	refs := make([]*firestore.DocumentRef, 0, len(candidates))
	collection := scope.Collection("goals")
	for _, candidate := range candidates {
		refs = append(refs, collection.Doc(candidate.ID))
	}
	var completed []goal.Goal
	err := s.db.RunTransaction(ctx, func(_ context.Context, tx *firestore.Transaction) error {
		completed = nil
		state, err := tx.Get(scope)
		if err != nil {
			return err
		}
		if !state.UpdateTime.Equal(checkpoint.Version) {
			// Another write changed the collection of pending matches. Leave it for the next pass.
			return nil
		}
		if len(refs) > 0 {
			snapshots, err := tx.GetAll(refs)
			if err != nil {
				return err
			}
			completed = make([]goal.Goal, 0, len(snapshots))
			for i, snapshot := range snapshots {
				current, err := decodeGoal(snapshot, nil)
				if errors.Is(err, goal.ErrNotFound) {
					continue
				}
				if err != nil {
					return err
				}
				candidate := candidates[i]
				if current.Status == goal.Active && current.Revision == candidate.Revision {
					current = current.WithCompletion(candidate)
					if err := tx.Set(refs[i], toGoalDoc(current)); err != nil {
						return err
					}
				}
				completed = append(completed, current)
			}
		}
		return tx.Update(scope, []firestore.Update{{Path: pendingGoalMatchesField, Value: firestore.Delete}})
	})
	return completed, err
}

type goalDoc struct {
	Type          goal.Type        `firestore:"type"`
	Target        float64          `firestore:"target"`
	Window        int              `firestore:"window"`
	Source        goal.Source      `firestore:"source"`
	Status        goal.Status      `firestore:"status"`
	BaselineValue *float64         `firestore:"baselineValue,omitempty"`
	CreatedAt     time.Time        `firestore:"createdAt"`
	UpdatedAt     time.Time        `firestore:"updatedAt"`
	CompletedAt   time.Time        `firestore:"completedAt,omitempty"`
	Revision      int              `firestore:"revision"`
	Progress      *goalProgressDoc `firestore:"progress,omitempty"`
}

type goalProgressDoc struct {
	MatchesPlayed  int     `firestore:"matchesPlayed"`
	DecidedMatches int     `firestore:"decidedMatches"`
	Value          float64 `firestore:"value"`
}

func toGoalDoc(item goal.Goal) goalDoc {
	doc := goalDoc{
		Type: item.Type, Target: item.Target, Window: item.Window, Source: item.Source, Status: item.Status,
		CreatedAt: item.CreatedAt, UpdatedAt: item.UpdatedAt, CompletedAt: item.CompletedAt, Revision: item.Revision,
	}
	if item.HasBaseline {
		doc.BaselineValue = new(item.BaselineValue)
	}
	if item.Status == goal.Completed {
		doc.Progress = &goalProgressDoc{
			MatchesPlayed: item.Progress.MatchesPlayed, DecidedMatches: item.Progress.DecidedMatches, Value: item.Progress.Value,
		}
	}
	return doc
}

func decodeGoal(snapshot *firestore.DocumentSnapshot, err error) (goal.Goal, error) {
	if status.Code(err) == codes.NotFound {
		return goal.Goal{}, goal.ErrNotFound
	}
	if err != nil {
		return goal.Goal{}, err
	}
	if !snapshot.Exists() {
		return goal.Goal{}, goal.ErrNotFound
	}
	var doc goalDoc
	if err := snapshot.DataTo(&doc); err != nil {
		return goal.Goal{}, err
	}
	item := goal.Goal{
		ID: snapshot.Ref.ID, Type: doc.Type, Target: doc.Target, Window: doc.Window, Source: doc.Source, Status: doc.Status,
		CreatedAt: doc.CreatedAt, UpdatedAt: doc.UpdatedAt, CompletedAt: doc.CompletedAt, Revision: doc.Revision,
	}
	if doc.BaselineValue != nil {
		item.BaselineValue, item.HasBaseline = *doc.BaselineValue, true
	}
	if doc.Progress != nil {
		item.Progress = goal.Progress{
			MatchesPlayed: doc.Progress.MatchesPlayed, DecidedMatches: doc.Progress.DecidedMatches,
			Value: doc.Progress.Value, HasValue: true,
		}
	}
	return item, nil
}
