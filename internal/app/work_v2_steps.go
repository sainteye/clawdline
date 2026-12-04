package app

import (
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/domain/work"
)

func stepCountsOf(steps []work.StepV2) store.WorkV2StepCounts {
	var out store.WorkV2StepCounts
	out.Total = len(steps)
	for _, st := range steps {
		switch st.Status() {
		case "cancelled":
			out.Cancelled++
		case "done":
			out.Done++
		default:
			out.Open++
		}
	}
	return out
}
