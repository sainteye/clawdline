package orchestrator

import (
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestSpawnFailureReasonNamesWhatStoppedTheStart(t *testing.T) {
	at := time.Unix(1000, 0)
	cases := []struct {
		name string
		r    brokerstate.Record
		want string
	}{
		{"not failed", brokerstate.Record{State: model.StateFailure, RecordBriefingState: brokerstate.RecordBriefingState{AwaitingDialogSince: at}}, ""},
		{"dialog waiting", brokerstate.Record{State: model.StateSpawnFailed, RecordBriefingState: brokerstate.RecordBriefingState{AwaitingDialogSince: at}}, dispatchsvc.SpawnFailureDialogUnanswered},
		{"dialog over the briefing", brokerstate.Record{State: model.StateSpawnFailed, RecordBriefingState: brokerstate.RecordBriefingState{Briefing: &brokerstate.Briefing{HeldSince: at, CoveredAt: at}}}, dispatchsvc.SpawnFailureDialogUnanswered},
		{"restart lost it", brokerstate.Record{State: model.StateSpawnFailed, RecordBriefingState: brokerstate.RecordBriefingState{Unbriefed: true}}, dispatchsvc.SpawnFailureRestarted},
		{"restart marked explicitly", brokerstate.Record{State: model.StateSpawnFailed, RecordBriefingState: brokerstate.RecordBriefingState{Unbriefed: true, SpawnRestarted: true, SpawnError: "context canceled"}}, dispatchsvc.SpawnFailureRestarted},
		{"restart read it held", brokerstate.Record{State: model.StateSpawnFailed, RecordBriefingState: brokerstate.RecordBriefingState{Briefing: &brokerstate.Briefing{HeldSince: at, ResumedAt: at}}}, dispatchsvc.SpawnFailureRestarted},
		{"fresh context canceled without restart", brokerstate.Record{State: model.StateSpawnFailed, RecordBriefingState: brokerstate.RecordBriefingState{Unbriefed: true, SpawnError: "context canceled"}}, dispatchsvc.SpawnFailureCouldNotOpen},
		{"fresh owned configure failure", brokerstate.Record{State: model.StateSpawnFailed, RecordBriefingState: brokerstate.RecordBriefingState{Unbriefed: true, SpawnError: "permission_unavailable"}}, dispatchsvc.SpawnFailureCouldNotOpen},
		{"fresh briefing timeout", brokerstate.Record{State: model.StateSpawnFailed, RecordBriefingState: brokerstate.RecordBriefingState{Unbriefed: true, SpawnError: "the child session did not reach a prompt"}}, dispatchsvc.SpawnFailureCouldNotOpen},
		{"held in composer", brokerstate.Record{State: model.StateSpawnFailed, RecordBriefingState: brokerstate.RecordBriefingState{Briefing: &brokerstate.Briefing{HeldSince: at}}}, dispatchsvc.SpawnFailureBriefingNotSubmitted},
		{"could not open", brokerstate.Record{State: model.StateSpawnFailed, RecordBriefingState: brokerstate.RecordBriefingState{SpawnError: "open failed"}}, dispatchsvc.SpawnFailureCouldNotOpen},
	}
	for _, c := range cases {
		if got := dispatchsvc.SpawnFailureReason(&c.r); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestABotWorkLinkCarriesTheSpawnFailureReason(t *testing.T) {
	owner := &model.AssistantOwner{Fence: pa.Fence{Key: pa.BotKey{MachineID: "m", BotID: "b"}}, TurnID: "turn"}
	failed := AssistantWorkSnapshotOf(brokerstate.Record{ID: "t", State: model.StateSpawnFailed, RecordOwnership: brokerstate.RecordOwnership{AssistantOwner: owner}, RecordBriefingState: brokerstate.RecordBriefingState{AwaitingDialogSince: time.Unix(1, 0)}})
	if failed.Link.State != pa.WorkFailed || failed.Link.FailureReason != dispatchsvc.SpawnFailureDialogUnanswered {
		t.Fatalf("spawn_failed link: %+v", failed.Link)
	}
	ran := AssistantWorkSnapshotOf(brokerstate.Record{ID: "t", State: model.StateFailure, RecordOwnership: brokerstate.RecordOwnership{AssistantOwner: owner}})
	if ran.Link.FailureReason != "" {
		t.Fatalf("a task that ran carries a start failure: %+v", ran.Link)
	}
}
