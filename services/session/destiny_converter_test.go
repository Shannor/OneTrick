package session

import (
	"encoding/json"
	"oneTrick/api"
	"oneTrick/core/domain"
	"strings"
	"testing"
)

func TestToAPIAggregateNormalizesNilIDSlices(t *testing.T) {
	got := toAPIAggregate(domain.Aggregate{
		ID:         "agg-1",
		ActivityID: "act-1",
	})
	if got.SessionIds == nil || got.CharacterIds == nil || got.SnapshotIds == nil {
		t.Fatalf("expected non-nil ID slices, got sessions=%#v chars=%#v snaps=%#v", got.SessionIds, got.CharacterIds, got.SnapshotIds)
	}
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("json.Marshal failed: %v", err)
	}
	body := string(raw)
	for _, want := range []string{`"sessionIds":[]`, `"characterIds":[]`, `"snapshotIds":[]`} {
		if !strings.Contains(body, want) {
			t.Fatalf("expected JSON to contain %s, got %s", want, body)
		}
	}
}

func TestFromAPIStatPairPtrNullFieldsNotPresent(t *testing.T) {
	if got := fromAPIStatPairPtr(nil); got.Present {
		t.Fatalf("expected Present=false for nil pair, got %+v", got)
	}
	if got := fromAPIStatPairPtr(&api.StatsValuePair{}); got.Present {
		t.Fatalf("expected Present=false for empty pair with nil Value and DisplayValue, got %+v", got)
	}
	zero := 0.0
	if got := fromAPIStatPairPtr(&api.StatsValuePair{Value: &zero}); !got.Present || got.Value != 0 {
		t.Fatalf("expected Present=true Value=0 for explicit zero Value, got %+v", got)
	}
}
