package sessionlifecycle

import (
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
)

func TestOnlyTheRunningHeavyCallbackOwnsTheSessionMarker(t *testing.T) {
	const taskID = "c0000000-0000-4000-8000-000000000001"
	const sessionID = "d0000000-0000-4000-8000-000000000001"
	holder := brokerstate.LeaseHolder{CallbackTaskID: taskID, Session: sessionID, Phase: "running", Liveness: "alive", Reason: "go test", AcquiredAt: time.Unix(1730000000, 0)}
	record := brokerstate.Record{ID: taskID, State: model.StateBriefed,
		Callback: &model.Callback{Intent: dispatchsvc.CallbackIntentHeavy}, Root: &model.RootRef{SessionID: sessionID}}
	assert := func(name string, h brokerstate.LeaseHolder, r brokerstate.Record, want bool) {
		t.Helper()
		id, work := heavyCallbackOwner(&h, r)
		if (work != nil) != want {
			t.Fatalf("%s: id %q, work %+v, want marker %t", name, id, work, want)
		}
		if want && (id != sessionID || work.TaskID != taskID || work.Reason != "go test" || work.StartedAt != 1730000000) {
			t.Fatalf("%s: id %q, work %+v", name, id, work)
		}
	}
	assert("running", holder, record, true)
	h := holder
	h.Phase = "waiting"
	assert("slot held while waiting for memory", h, record, false)
	h = holder
	h.Liveness = "unknown"
	assert("unproven holder", h, record, false)
	h = holder
	h.CallbackTaskID = ""
	assert("direct heavy command", h, record, false)
	r := record
	r.Callback = &model.Callback{Intent: dispatchsvc.CallbackIntentWait}
	assert("wait callback", holder, r, false)
	r = record
	r.Callback = &model.Callback{}
	assert("legacy callback", holder, r, false)
	r = record
	r.Root = &model.RootRef{SessionID: "someone-else"}
	assert("other session", holder, r, false)
	r = record
	r.State = model.StateSuccess
	assert("completed callback", holder, r, false)
}
