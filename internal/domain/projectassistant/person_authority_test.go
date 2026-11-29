package projectassistant

import (
	"slices"
	"testing"
)

func TestPersonMessageIDsUpgradeOnlyAJoinedReply(t *testing.T) {
	report := Turn{ID: "report", MessageID: "m-report", Origin: HostNoticeOrigin, IdempotencyKey: WorkCompletionPrefix + "task"}
	person := Turn{ID: "person", MessageID: "m-person", Origin: UserOrigin, State: TurnSucceeded, JoinedTurnID: "report"}
	notice := Turn{ID: "notice", MessageID: "m-notice", Origin: HostNoticeOrigin, State: TurnSucceeded, JoinedTurnID: "report"}
	queued := Turn{ID: "queued", MessageID: "m-queued", Origin: UserOrigin, State: TurnQueued}
	direct := Turn{ID: "direct", MessageID: "m-direct", Origin: UserOrigin}
	for _, tt := range []struct {
		name  string
		turn  Turn
		turns []Turn
		want  []string
	}{
		{name: "report alone", turn: report, turns: []Turn{report, notice, queued}},
		{name: "report the person joined", turn: report, turns: []Turn{report, person, notice}, want: []string{"m-person"}},
		{name: "direct turn", turn: direct, turns: []Turn{direct}, want: []string{"m-direct"}},
		{name: "room turn", turn: Turn{ID: "report", Origin: HostNoticeOrigin, Room: &RoomTicket{}}, turns: []Turn{person}},
		{name: "network turn", turn: Turn{ID: "report", Origin: HostNoticeOrigin, Network: &NetworkWork{}}, turns: []Turn{person}},
	} {
		if got := PersonMessageIDs(tt.turn, tt.turns); !slices.Equal(got, tt.want) {
			t.Errorf("%s: %v, want %v", tt.name, got, tt.want)
		}
	}
}
