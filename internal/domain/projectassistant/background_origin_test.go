package projectassistant

import "testing"

// Any running turn of this machine may start background work: a routine, a
// room, another Bot's request or a host notice as much as the person's own
// message. A request from another machine starts nothing here.
func TestBackgroundWorkStartsFromAnyRunningTurnOfThisMachine(t *testing.T) {
	for name, turn := range map[string]Turn{
		"person":      {Origin: UserOrigin, State: TurnRunning},
		"routine":     {Origin: HostNoticeOrigin, RoutineRunID: "run", State: TurnRunning},
		"room":        {Origin: UserOrigin, Room: &RoomTicket{}, State: TurnRunning},
		"peer":        {Origin: BotRequestOrigin, State: TurnWaitingPermission},
		"bot reply":   {Origin: BotReplyOrigin, State: TurnRunning},
		"work review": {Origin: HostNoticeOrigin, State: TurnRunning},
	} {
		if !CanDelegateBackground(turn) {
			t.Errorf("%s turn cannot start background work", name)
		}
	}
	for name, turn := range map[string]Turn{
		"another machine": {Origin: NetworkRequestOrigin, State: TurnRunning},
		"finished":        {Origin: UserOrigin, State: TurnSucceeded},
	} {
		if CanDelegateBackground(turn) {
			t.Errorf("%s turn started background work", name)
		}
	}
}
