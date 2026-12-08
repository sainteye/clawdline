package projectassistant

import (
	"strings"
	"testing"
	"time"
)

func TestQueuedChatRestartWorkPreservesUnstartedMainPeerRequests(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		name string
		turn Turn
		want bool
	}{
		{"unstarted main peer request", Turn{ID: "req", State: TurnQueued, Origin: BotRequestOrigin, MainPeerRequest: true, ExchangeID: "x1"}, true},
		{"unstarted main peer work review", Turn{ID: "rev", State: TurnQueued, Origin: BotRequestOrigin, MainPeerRequest: true, ExchangeID: "x1", PeerWorkID: "task-1"}, true},
		{"started main peer request", Turn{ID: "req", State: TurnQueued, Origin: BotRequestOrigin, MainPeerRequest: true, ExchangeID: "x1", StartedAt: &now}, false},
		{"background worker peer request", Turn{ID: "req", State: TurnQueued, Origin: BotRequestOrigin, ExchangeID: "x1"}, false},
		{"running main peer request", Turn{ID: "req", State: TurnRunning, Origin: BotRequestOrigin, MainPeerRequest: true, ExchangeID: "x1"}, false},
		{"main peer request in routine", Turn{ID: "req", State: TurnQueued, Origin: BotRequestOrigin, MainPeerRequest: true, RoutineRunID: "run-1"}, false},
	} {
		if got := QueuedChatRestartWork(tc.turn); got != tc.want {
			t.Errorf("%s: QueuedChatRestartWork = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestOrderQueueMovesOnlyAheadOfHeldAutomaticWork(t *testing.T) {
	q := func(id string, origin TurnOrigin) Turn {
		return Turn{ID: id, State: TurnQueued, Origin: origin, IdempotencyKey: id}
	}
	released := q("released", UserOrigin)
	released.ReleasedRestart = true
	running := q("running", HostNoticeOrigin)
	running.State = TurnRunning
	resume := q("resume", HostNoticeOrigin)
	resume.IdempotencyKey = RestartContinuationPrefix + "old"
	edited := q("edited", HostNoticeOrigin)
	edited.QueueEditID = "edit"
	for _, tc := range []struct {
		name string
		in   []Turn
		want string
	}{
		{"ahead of reports and Bot messages", []Turn{q("report", HostNoticeOrigin), q("request", BotRequestOrigin), q("reply", BotReplyOrigin), released}, "released report request reply"},
		{"never ahead of the person's earlier message", []Turn{q("report", HostNoticeOrigin), q("earlier", UserOrigin), q("later-report", HostNoticeOrigin), released}, "report earlier released later-report"},
		{"never ahead of a running turn", []Turn{running, q("report", HostNoticeOrigin), released}, "running released report"},
		{"never ahead of a restart continuation", []Turn{resume, q("report", HostNoticeOrigin), released}, "resume released report"},
		{"never ahead of a held edit", []Turn{edited, released}, "edited released"},
		{"an unmarked message keeps its place", []Turn{q("report", HostNoticeOrigin), q("plain", UserOrigin)}, "report plain"},
	} {
		var got []string
		for _, turn := range OrderQueue(tc.in) {
			got = append(got, turn.ID)
		}
		if strings.Join(got, " ") != tc.want {
			t.Errorf("%s: %v, want %s", tc.name, got, tc.want)
		}
	}
}

func TestRestartReadOnlyTurnCoversBothRecoveryPaths(t *testing.T) {
	for _, tc := range []struct {
		name string
		turn Turn
		want bool
	}{
		{"plain user turn", Turn{ID: "u1", Origin: UserOrigin, IdempotencyKey: "k1"}, false},
		{"in-place restart retry", Turn{ID: "u2", Origin: UserOrigin, RestartAttempts: 1}, true},
		{"host-notice continuation", Turn{ID: "c1", Origin: HostNoticeOrigin, IdempotencyKey: RestartContinuationPrefix + "u1"}, true},
		{"continuation prefix on user origin is ignored", Turn{ID: "u3", Origin: UserOrigin, IdempotencyKey: RestartContinuationPrefix + "u1"}, false},
		{"continuation in routine is ignored", Turn{ID: "r1", Origin: HostNoticeOrigin, RoutineRunID: "run-1", IdempotencyKey: RestartContinuationPrefix + "u1"}, false},
		{"continuation in room is ignored", Turn{ID: "rm1", Origin: HostNoticeOrigin, Room: &RoomTicket{}, IdempotencyKey: RestartContinuationPrefix + "u1"}, false},
	} {
		if got := RestartReadOnlyTurn(tc.turn); got != tc.want {
			t.Errorf("%s: RestartReadOnlyTurn = %v, want %v", tc.name, got, tc.want)
		}
	}
}
