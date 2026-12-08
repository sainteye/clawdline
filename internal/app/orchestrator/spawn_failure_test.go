package orchestrator

import (
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestSpawnFailureReasonNamesWhatStoppedTheStart(t *testing.T) {
	at := time.Unix(1000, 0)
	cases := []struct {
		name string
		r    Record
		want string
	}{
		{"not failed", Record{State: StateFailure, RecordBriefingState: brokerstate.RecordBriefingState{AwaitingDialogSince: at}}, ""},
		{"dialog waiting", Record{State: StateSpawnFailed, RecordBriefingState: brokerstate.RecordBriefingState{AwaitingDialogSince: at}}, SpawnFailureDialogUnanswered},
		{"dialog over the briefing", Record{State: StateSpawnFailed, RecordBriefingState: brokerstate.RecordBriefingState{Briefing: &Briefing{HeldSince: at, CoveredAt: at}}}, SpawnFailureDialogUnanswered},
		{"restart lost it", Record{State: StateSpawnFailed, RecordBriefingState: brokerstate.RecordBriefingState{Unbriefed: true}}, SpawnFailureRestarted},
		{"restart marked explicitly", Record{State: StateSpawnFailed, RecordBriefingState: brokerstate.RecordBriefingState{Unbriefed: true, SpawnRestarted: true, SpawnError: "context canceled"}}, SpawnFailureRestarted},
		{"restart read it held", Record{State: StateSpawnFailed, RecordBriefingState: brokerstate.RecordBriefingState{Briefing: &Briefing{HeldSince: at, ResumedAt: at}}}, SpawnFailureRestarted},
		{"fresh context canceled without restart", Record{State: StateSpawnFailed, RecordBriefingState: brokerstate.RecordBriefingState{Unbriefed: true, SpawnError: "context canceled"}}, SpawnFailureCouldNotOpen},
		{"fresh owned configure failure", Record{State: StateSpawnFailed, RecordBriefingState: brokerstate.RecordBriefingState{Unbriefed: true, SpawnError: "permission_unavailable"}}, SpawnFailureCouldNotOpen},
		{"fresh briefing timeout", Record{State: StateSpawnFailed, RecordBriefingState: brokerstate.RecordBriefingState{Unbriefed: true, SpawnError: "the child session did not reach a prompt"}}, SpawnFailureCouldNotOpen},
		{"held in composer", Record{State: StateSpawnFailed, RecordBriefingState: brokerstate.RecordBriefingState{Briefing: &Briefing{HeldSince: at}}}, SpawnFailureBriefingNotSubmitted},
		{"could not open", Record{State: StateSpawnFailed, RecordBriefingState: brokerstate.RecordBriefingState{SpawnError: "open failed"}}, SpawnFailureCouldNotOpen},
	}
	for _, c := range cases {
		if got := SpawnFailureReason(&c.r); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestABotWorkLinkCarriesTheSpawnFailureReason(t *testing.T) {
	owner := &AssistantOwner{Fence: pa.Fence{Key: pa.BotKey{MachineID: "m", BotID: "b"}}, TurnID: "turn"}
	failed := AssistantWorkSnapshotOf(Record{ID: "t", State: StateSpawnFailed, RecordOwnership: brokerstate.RecordOwnership{AssistantOwner: owner}, RecordBriefingState: brokerstate.RecordBriefingState{AwaitingDialogSince: time.Unix(1, 0)}})
	if failed.Link.State != pa.WorkFailed || failed.Link.FailureReason != SpawnFailureDialogUnanswered {
		t.Fatalf("spawn_failed link: %+v", failed.Link)
	}
	ran := AssistantWorkSnapshotOf(Record{ID: "t", State: StateFailure, RecordOwnership: brokerstate.RecordOwnership{AssistantOwner: owner}})
	if ran.Link.FailureReason != "" {
		t.Fatalf("a task that ran carries a start failure: %+v", ran.Link)
	}
}
