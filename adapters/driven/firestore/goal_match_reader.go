package firestore

import (
	"cmp"
	"context"
	"math"
	"oneTrick/core/domain"
	"oneTrick/core/goal"
	"oneTrick/ptr"
	"oneTrick/set"
	"time"

	"cloud.google.com/go/firestore"
)

type projectedGoalMatchDoc struct {
	ActivityID string `firestore:"activityId"`
	Activity   struct {
		InstanceID string    `firestore:"instanceId"`
		Period     time.Time `firestore:"period"`
		IsPrivate  *bool     `firestore:"isPrivate"`
		Mode       string    `firestore:"mode"`
		Activity   string    `firestore:"activity"`
		Location   string    `firestore:"location"`
	} `firestore:"activityHistory"`
	Links map[string]struct {
		SessionID string `firestore:"sessionId"`
		UserID    string `firestore:"userId"`
	} `firestore:"snapshotLinks"`
	Performance map[string]struct {
		PlayerStats struct {
			Kills    projectedOptionalStatValueDoc `firestore:"kills"`
			Deaths   projectedOptionalStatValueDoc `firestore:"deaths"`
			Standing projectedOptionalStatValueDoc `firestore:"standing"`
		} `firestore:"playerStats"`
	} `firestore:"performance"`
}

func (f *TelemetryMatchStore) RecentGoalMatches(ctx context.Context, key goal.Key, limit int, from time.Time) ([]goal.Match, error) {
	character := key.CharacterID
	query := f.buildBaseQuery(character, "", time.Time{}, time.Now()).SelectPaths(
		firestore.FieldPath{"activityId"},
		firestore.FieldPath{"activityHistory", "instanceId"},
		firestore.FieldPath{"activityHistory", "period"},
		firestore.FieldPath{"activityHistory", "isPrivate"},
		firestore.FieldPath{"activityHistory", "mode"},
		firestore.FieldPath{"activityHistory", "activity"},
		firestore.FieldPath{"activityHistory", "location"},
		firestore.FieldPath{"snapshotLinks", character, "sessionId"},
		firestore.FieldPath{"snapshotLinks", character, "userId"},
		firestore.FieldPath{"performance", character, "playerStats", "kills", "value"},
		firestore.FieldPath{"performance", character, "playerStats", "deaths", "value"},
		firestore.FieldPath{"performance", character, "playerStats", "standing", "value"},
	)
	matches := make([]goal.Match, 0, limit)
	seen := set.New[string]()
	pageSize := limit
	if !from.IsZero() {
		pageSize++
	}
	page := query.Limit(pageSize)
	older := 0
	for {
		docs, err := page.Documents(ctx).GetAll()
		if err != nil {
			return nil, err
		}
		for _, snapshot := range docs {
			var raw projectedGoalMatchDoc
			if err := snapshot.DataTo(&raw); err != nil {
				return nil, err
			}
			id, match, ok := raw.match(key)
			if !ok || seen.Contains(id) {
				continue
			}
			seen.Add(id)
			matches = append(matches, match)
			// Retain the lookback needed to evaluate the oldest pending window.
			if from.IsZero() || match.PlayedAt.Before(from) {
				older++
			}
			if older == limit {
				return matches, nil
			}
		}
		if len(docs) < pageSize {
			break
		}
		pageSize = goal.MaxWindow
		page = query.StartAfter(docs[len(docs)-1]).Limit(pageSize)
	}
	return matches, nil
}

func (d projectedGoalMatchDoc) match(key goal.Key) (string, goal.Match, bool) {
	link := d.Links[key.CharacterID]
	id := cmp.Or(d.ActivityID, d.Activity.InstanceID)
	activity := domain.ActivityInfo{
		Activity: d.Activity.Activity, Location: d.Activity.Location, Mode: d.Activity.Mode,
		IsPrivate: ptr.Deref(d.Activity.IsPrivate), HasIsPrivate: d.Activity.IsPrivate != nil,
	}
	if id == "" || d.Activity.Period.IsZero() || activity.IsPrivateCrucibleMatch() ||
		link.SessionID == "" || (link.UserID != "" && link.UserID != key.UserID) {
		return "", goal.Match{}, false
	}
	stats := d.Performance[key.CharacterID].PlayerStats
	if !validGoalStat(stats.Kills.Value) || !validGoalStat(stats.Deaths.Value) {
		return "", goal.Match{}, false
	}
	result := goal.Match{PlayedAt: d.Activity.Period, Kills: int(*stats.Kills.Value), Deaths: int(*stats.Deaths.Value)}
	if standing := stats.Standing.Value; standing != nil {
		switch *standing {
		case 0:
			result.Outcome = goal.Win
		case 1:
			result.Outcome = goal.Loss
		}
	}
	return id, result, true
}

func validGoalStat(value *float64) bool {
	return value != nil && *value >= 0 && *value <= math.MaxInt32 && *value == math.Trunc(*value)
}
