package projectassistant

import (
	"testing"
	"time"
)

func TestTurnMovesFollowTheTableAndItsThreeConditions(t *testing.T) {
	queued := Turn{State: TurnQueued}
	steering := Turn{State: TurnQueued, Steering: true}
	for _, tt := range []struct {
		name string
		old  Turn
		next Turn
		want bool
	}{
		{"queued starts", queued, Turn{State: TurnRunning}, true},
		{"queued cannot become uncertain without a steer", queued, Turn{State: TurnUnknown}, false},
		{"a lost steer answer becomes unknown", steering, Turn{State: TurnUnknown}, true},
		{"unknown must also clear the steering flag", steering, Turn{State: TurnUnknown, Steering: true}, false},
		{"a routine turn that never started returns to the queue", Turn{State: TurnRunning, RoutineRunID: "r"}, Turn{State: TurnQueued, RoutineRunID: "r"}, true},
		{"a started routine attempt cannot", Turn{State: TurnRunning, RoutineRunID: "r", Attempts: []AttemptFact{{}}}, Turn{State: TurnQueued, RoutineRunID: "r"}, false},
		{"a chat turn cannot return to the queue", Turn{State: TurnRunning}, Turn{State: TurnQueued}, false},
		{"unknown only settles as failed", Turn{State: TurnUnknown}, Turn{State: TurnRunning}, false},
		{"a finished turn stays finished", Turn{State: TurnSucceeded}, Turn{State: TurnRunning}, false},
	} {
		if got := TurnMoveAllowed(tt.old, tt.next); got != tt.want {
			t.Errorf("%s: TurnMoveAllowed = %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestASteerStartsOnceAndSettlesJoinedOrQueued(t *testing.T) {
	queued := Turn{State: TurnQueued, SteerFallback: SteerFallbackBusy}
	steering, err := queued.StartSteer()
	if err != nil || !steering.Steering {
		t.Fatalf("StartSteer = %+v, %v", steering, err)
	}
	if _, err := steering.StartSteer(); Code(err) != StaleVersion {
		t.Fatalf("a second steer start = %v, want stale_version", err)
	}
	joined, err := steering.SettleSteer("running-turn", "")
	if err != nil || joined.State != TurnSucceeded || joined.JoinedTurnID != "running-turn" || joined.Steering || joined.SteerFallback != "" {
		t.Fatalf("joined = %+v, %v", joined, err)
	}
	waiting, err := steering.SettleSteer("", SteerFallbackTurnEnded)
	if err != nil || waiting.State != TurnQueued || waiting.Steering || waiting.SteerFallback != SteerFallbackTurnEnded {
		t.Fatalf("left queued = %+v, %v", waiting, err)
	}
	if _, err := queued.SettleSteer("", ""); Code(err) != StaleVersion {
		t.Fatalf("settling without a steer = %v, want stale_version", err)
	}
	if _, err := steering.RecordSteerFallback(SteerFallbackBusy); Code(err) != StaleVersion {
		t.Fatalf("a fallback reason during a steer = %v, want stale_version", err)
	}
}

func TestFinishingAndQuiescingClearTheQueueMarkers(t *testing.T) {
	held := Turn{State: TurnQueued, QueueEditID: "edit", SteerFallback: SteerFallbackBusy}
	cancelled, err := held.Finish(TurnCancelled, nil)
	if err != nil || cancelled.QueueEditID != "" || cancelled.SteerFallback != "" || cancelled.Failure != nil {
		t.Fatalf("Finish = %+v, %v", cancelled, err)
	}
	steering := Turn{State: TurnQueued, Steering: true, SteerFallback: SteerFallbackBusy}
	unknown, err := steering.Quiesce(TurnUnknown, Failure{Code: ExecutionEffectUnknown, Field: SteerUnknownField})
	if err != nil || unknown.Steering || unknown.Failure == nil || unknown.Failure.Field != SteerUnknownField {
		t.Fatalf("Quiesce = %+v, %v", unknown, err)
	}
	if unknown.SteerFallback != SteerFallbackBusy {
		t.Fatalf("Quiesce cleared the stored reason: %+v", unknown)
	}
	if _, err := (Turn{State: TurnQueued}).Quiesce(TurnUnknown, Failure{}); Code(err) != StaleVersion {
		t.Fatalf("an unsteered queued turn quiesced as unknown = %v, want stale_version", err)
	}
}

func TestStartRecordsOnlyTheFirstStartAndClearsTheReason(t *testing.T) {
	first := time.Unix(100, 0)
	running, err := (Turn{State: TurnQueued, SteerFallback: SteerFallbackBusy}).Start(first)
	if err != nil || running.State != TurnRunning || running.SteerFallback != "" || !running.StartedAt.Equal(first) {
		t.Fatalf("Start = %+v, %v", running, err)
	}
	again, err := running.Start(time.Unix(200, 0))
	if err != nil || !again.StartedAt.Equal(first) {
		t.Fatalf("a second attempt moved the start time: %+v, %v", again, err)
	}
	if _, err := (Turn{State: TurnSucceeded}).Start(first); Code(err) != StaleVersion {
		t.Fatalf("starting a finished turn = %v, want stale_version", err)
	}
}

func TestUnknownTurnsSettleAsFailedWithTheirReason(t *testing.T) {
	failed := (Turn{State: TurnUnknown}).AcknowledgeUnknown()
	if failed.State != TurnFailed || failed.Failure.Code != ExecutionEffectUnknown || failed.Failure.Field != "acknowledged" {
		t.Fatalf("AcknowledgeUnknown = %+v", failed)
	}
	if running := (Turn{State: TurnRunning}).AcknowledgeUnknown(); running.State != TurnRunning || running.Failure != nil {
		t.Fatalf("acknowledging a running turn changed it: %+v", running)
	}
	if _, err := (Turn{State: TurnRunning}).SettleUnknown("restart_resumed"); Code(err) != StaleVersion {
		t.Fatalf("settling a running turn = %v, want stale_version", err)
	}
}
