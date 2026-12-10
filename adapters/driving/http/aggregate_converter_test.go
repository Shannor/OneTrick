package httpadapter

import (
	coreaggregate "oneTrick/core/aggregate"
	"testing"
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
