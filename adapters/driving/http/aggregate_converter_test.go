package httpadapter

import (
	coreaggregate "oneTrick/core/aggregate"
	"oneTrick/core/domain"
	"testing"
	"time"
)

func TestToAPIBackfillAggregateDataResponse(t *testing.T) {
	resp := ToAPIBackfillAggregateDataResponse(coreaggregate.BackfillResult{
		Total:   12,
		Updated: 10,
		Failed:  2,
	})
	if resp.Updated != 10 || resp.Failed != 2 {
		t.Fatalf("unexpected response: %+v", resp)
	}
}

func TestToAPIAggregates(t *testing.T) {
	now := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
	aggs := []domain.Aggregate{
		{
			ID:         "agg-1",
			ActivityID: "act-1",
			CreatedAt:  now,
			ActivityDetails: domain.ActivityInfo{
				InstanceID:        "act-1",
				Activity:          "Control",
				EstimatedGameMode: "control",
				IsPrivate:         true,
				HasIsPrivate:      true,
			},
			SnapshotLinks: map[string]domain.SnapshotLink{
				"char-1": {
					CharacterID:      "char-1",
					SnapshotID:       "snap-1",
					SessionID:        "sess-1",
					ConfidenceLevel:  domain.ConfidenceHigh,
					ConfidenceSource: domain.ConfidenceSourceSystem,
					DisplayName:      "Shannor#1234",
				},
			},
			Performance: map[string]domain.Performance{
				"char-1": {
					PlayerStats: domain.PlayerStats{
						Kills:      domain.StatValuePair{Value: 15, DisplayValue: "15", Present: true},
						FireteamID: domain.StatValuePair{Value: 42, DisplayValue: "42", Present: true},
					},
				},
			},
		},
	}

	got := ToAPIAggregates(aggs)
	if len(got) != 1 {
		t.Fatalf("expected 1 aggregate, got %d", len(got))
	}
	a := got[0]
	if a.ID != "agg-1" || a.SessionIds == nil || a.CharacterIds == nil || a.SnapshotIds == nil {
		t.Fatalf("expected non-nil empty ID slices, got %+v", a)
	}
	if a.ActivityDetails.EstimatedGameMode == nil || string(*a.ActivityDetails.EstimatedGameMode) != "control" {
		t.Fatalf("unexpected EstimatedGameMode: %v", a.ActivityDetails.EstimatedGameMode)
	}
	if a.ActivityDetails.IsPrivate == nil || !*a.ActivityDetails.IsPrivate {
		t.Fatalf("expected IsPrivate=true, got %v", a.ActivityDetails.IsPrivate)
	}
	link := a.SnapshotLinks["char-1"]
	if link.DisplayName == nil || *link.DisplayName != "Shannor#1234" {
		t.Fatalf("unexpected link: %+v", link)
	}
	perf := a.Performance["char-1"]
	if perf.PlayerStats.Kills == nil || *perf.PlayerStats.Kills.Value != 15 {
		t.Fatalf("unexpected kills: %+v", perf.PlayerStats.Kills)
	}
	if perf.PlayerStats.FireTeamID == nil || *perf.PlayerStats.FireTeamID.DisplayValue != "42" {
		t.Fatalf("unexpected fireteamId: %+v", perf.PlayerStats.FireTeamID)
	}
}
