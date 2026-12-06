package projectassistanthost

import (
	"fmt"
	"strings"
	"testing"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestPeerRequestCanForwardToAnotherBot(t *testing.T) {
	f, a, b := followUpFixture(t)
	c := f.create(t, "third")
	sender, original, err := peerRequest(t, f, a, pa.BotMessageRequest{
		TargetBotID: b.Key.BotID, IdempotencyKey: "original", Text: "Review the layout.",
	})
	if err != nil {
		t.Fatal(err)
	}
	finishTurn(t, f, sender, a.Key, original.SourceTurnID)
	f.h.tickBackgroundTasks(t.Context())
	worker := fixtureReceive(t, f.p.sessions)
	first := fixtureReceive(t, f.p.sent)
	if first.Turn.ID != original.RequestTurnID {
		t.Fatalf("wrong request turn: %+v", first.Turn)
	}
	tools := worker.q.Tools.(NativeWork)
	page, err := tools.ListBots(t.Context(), pa.BotDirectoryQuery{Query: c.Name})
	if err != nil || len(page.Bots) != 1 || page.Bots[0].ID != c.Key.BotID {
		t.Fatalf("third Bot is missing from directory: %+v, %v", page, err)
	}
	q := pa.BotMessageRequest{TargetBotID: c.Key.BotID, IdempotencyKey: "forwarded", Text: "Check the icon alignment."}
	forwarded, err := tools.MessageBot(t.Context(), q)
	if err != nil || forwarded.Target.Key != c.Key || forwarded.Hops != original.Hops+1 {
		t.Fatalf("forwarded exchange = %+v, %v", forwarded, err)
	}
	if !tools.ToolVisible("message_bot") {
		t.Fatal("message_bot is missing from the request turn")
	}
	for _, grants := range []struct{ create, pause bool }{{true, false}, {false, true}} {
		refused := q
		refused.CreateRoutine, refused.PauseRoutines = grants.create, grants.pause
		_, err = tools.MessageBot(t.Context(), refused)
		assertRefused(t, "delegated routine", err, pa.ScopeDenied, "routine_delegation_direct")
	}
	self := q
	self.TargetBotID, self.IdempotencyKey = b.Key.BotID, "self"
	_, err = tools.MessageBot(t.Context(), self)
	assertRefused(t, "worker's own Bot", err, pa.ScopeDenied, "collaboration_project")

	f.h.tickBackgroundTasks(t.Context())
	third := fixtureReceive(t, f.p.sessions)
	second := fixtureReceive(t, f.p.sent)
	if second.Turn.ID != forwarded.RequestTurnID || second.Turn.Hops != forwarded.Hops || !strings.Contains(second.Text, q.Text) {
		t.Fatalf("third Bot did not receive the forwarded request: %+v", second)
	}
	initial, err := f.h.current(t.Context(), first.Turn.Fence.Key)
	if err != nil || !initial.PeerRootAllowed {
		t.Fatalf("initial peer request lost its existing dispatch scope: %+v, %v", initial, err)
	}
	forwardedScope, err := f.h.current(t.Context(), second.Turn.Fence.Key)
	if err != nil || forwardedScope.PeerRootAllowed {
		t.Fatalf("forwarding inherited the initial peer request's dispatch scope: %+v, %v", forwardedScope, err)
	}
	third.reply <- app.PromptResult{FinalText: "The icon is aligned."}
	finishTurn(t, f, worker, original.Recipient().Key, original.RequestTurnID)

	sessions := make(map[pa.Fence]*fixtureSession)
	for range 2 {
		session := fixtureReceive(t, f.p.sessions)
		sessions[session.q.Binding.Fence] = session
	}
	seen := make(map[string]bool)
	for range 2 {
		reply := fixtureReceive(t, f.p.sent)
		session := sessions[reply.Turn.Fence]
		if session == nil {
			t.Fatalf("no session for reply: %+v", reply.Turn)
		}
		if seen[reply.Turn.ExchangeID] {
			t.Fatalf("duplicate reply: %+v", reply.Turn)
		}
		seen[reply.Turn.ExchangeID] = true
		switch reply.Turn.ExchangeID {
		case original.ID:
			if reply.Turn.Fence.Key != a.Key || reply.Turn.Origin != pa.BotReplyOrigin {
				t.Fatalf("initial reply delivered to the wrong recipient: %+v", reply.Turn)
			}
		case forwarded.ID:
			if reply.Turn.Fence.Key != original.Recipient().Key || reply.Turn.Origin != pa.BotReplyOrigin ||
				reply.Turn.Hops != forwarded.Hops || !strings.Contains(reply.Text, "The icon is aligned.") {
				t.Fatalf("forwarded reply did not return to the sender's conversation: %+v", reply)
			}
		default:
			t.Fatalf("unexpected reply: %+v", reply.Turn)
		}
		session.reply <- app.PromptResult{FinalText: "Noted."}
	}
}

func TestForwardedPeerRequestStopsACycleAtTheHopLimit(t *testing.T) {
	f := newHostFixture(t)
	f.o.Limits.MaxBots = pa.MaxCollaborationHops + 1
	f.start(t)
	f.enable(t)
	bots := make([]pa.Bot, pa.MaxCollaborationHops+1)
	for i := range bots {
		bots[i] = f.create(t, fmt.Sprintf("chain-%d", i))
	}
	sender, exchange, err := peerRequest(t, f, bots[0], pa.BotMessageRequest{
		TargetBotID: bots[1].Key.BotID, IdempotencyKey: "start", Text: "Start the review chain.",
	})
	if err != nil {
		t.Fatal(err)
	}
	finishTurn(t, f, sender, bots[0].Key, exchange.SourceTurnID)
	for hop := 1; hop <= pa.MaxCollaborationHops; hop++ {
		f.h.tickBackgroundTasks(t.Context())
		session := fixtureReceive(t, f.p.sessions)
		prompt := fixtureReceive(t, f.p.sent)
		if prompt.Turn.ID != exchange.RequestTurnID || prompt.Turn.Hops != hop {
			t.Fatalf("hop %d reached the wrong turn: %+v", hop, prompt.Turn)
		}
		t.Cleanup(func() { session.reply <- app.PromptResult{FinalText: "Done."} })
		tools := session.q.Tools.(NativeWork)
		q := pa.BotMessageRequest{IdempotencyKey: "forward", Text: "Continue the review chain."}
		if hop == pa.MaxCollaborationHops {
			q.TargetBotID = bots[1].Key.BotID
			_, err = tools.MessageBot(t.Context(), q)
			assertRefused(t, "cycle at hop limit", err, pa.CapacityFull, "bot_hops")
			return
		}
		q.TargetBotID = bots[hop+1].Key.BotID
		exchange, err = tools.MessageBot(t.Context(), q)
		if err != nil {
			t.Fatalf("forward from hop %d: %v", hop, err)
		}
	}
}

func TestForwardingSharesVisibleBotQuota(t *testing.T) {
	f := newHostFixture(t)
	f.o.DeferBackgroundStart = true
	f.start(t)
	f.enable(t)
	a, b, c := f.create(t, "requester"), f.create(t, "recipient"), f.create(t, "third")
	useBackgroundPeerWorker(t, f, b.Key)
	useBackgroundPeerWorker(t, f, c.Key)
	sender, original, err := peerRequest(t, f, a, pa.BotMessageRequest{
		TargetBotID: b.Key.BotID, IdempotencyKey: "seed", Text: "Review the layout.",
	})
	if err != nil {
		t.Fatal(err)
	}
	finishTurn(t, f, sender, a.Key, original.SourceTurnID)
	f.h.tickBackgroundTasks(t.Context())
	private := fixtureReceive(t, f.p.sessions)
	prompt := fixtureReceive(t, f.p.sent)
	if prompt.Turn.Fence.Key == b.Key || prompt.Turn.ID != original.RequestTurnID {
		t.Fatal("incoming request did not use B's private worker")
	}
	defer func() { private.reply <- app.PromptResult{FinalText: "Done."} }()
	for i := range pa.MaxCollaborationPerSender {
		_, err := private.q.Tools.(NativeWork).MessageBot(t.Context(), pa.BotMessageRequest{
			TargetBotID: c.Key.BotID, IdempotencyKey: fmt.Sprintf("request-%d", i), Text: "Check the icon alignment.",
		})
		if err != nil {
			t.Fatalf("private worker request %d: %v", i+1, err)
		}
	}
	visible, _, err := peerRequest(t, f, b, pa.BotMessageRequest{
		TargetBotID: c.Key.BotID, IdempotencyKey: "over-limit", Text: "Review the color.",
	})
	defer func() { visible.reply <- app.PromptResult{FinalText: "Done."} }()
	assertRefused(t, "B after its private worker has filled B's quota", err, pa.CapacityFull, "bot_sender_outstanding")
	total, largest, err := f.h.store.CollaborationUsage(t.Context(), b.Key.MachineID)
	if err != nil || total != pa.MaxCollaborationPerSender+1 || largest != pa.MaxCollaborationPerSender {
		t.Fatalf("outstanding machine and sender counts = %d, %d, %v", total, largest, err)
	}
}

func TestForwardedReplyUsesAndReleasesItsBackgroundSlot(t *testing.T) {
	for _, late := range []bool{false, true} {
		name := "reply queued while original is running"
		if late {
			name = "reply queued after original ends survives restart"
		}
		t.Run(name, func(t *testing.T) {
			f := newHostFixture(t)
			f.o.DeferBackgroundStart = true
			f.start(t)
			f.enable(t)
			a, b, c := f.create(t, "requester"), f.create(t, "recipient"), f.create(t, "third")
			useBackgroundPeerWorker(t, f, b.Key)
			sender, original, err := peerRequest(t, f, a, pa.BotMessageRequest{
				TargetBotID: b.Key.BotID, IdempotencyKey: "request", Text: "Coordinate the review.",
			})
			if err != nil {
				t.Fatal(err)
			}
			finishTurn(t, f, sender, a.Key, original.SourceTurnID)
			f.h.tickBackgroundTasks(t.Context())
			worker := fixtureReceive(t, f.p.sessions)
			request := fixtureReceive(t, f.p.sent)
			key := original.Recipient().Key
			if key == b.Key || request.Turn.ID != original.RequestTurnID {
				t.Fatalf("expected original request in a private worker: %+v", request.Turn)
			}
			forwarded, err := worker.q.Tools.(NativeWork).MessageBot(t.Context(), pa.BotMessageRequest{
				TargetBotID: c.Key.BotID, IdempotencyKey: "forward", Text: "Check the icon.",
			})
			if err != nil {
				t.Fatal(err)
			}
			third := fixtureReceive(t, f.p.sessions)
			check := fixtureReceive(t, f.p.sent)
			if check.Turn.ID != forwarded.RequestTurnID {
				t.Fatalf("expected forwarded request: %+v", check.Turn)
			}

			finishOriginal := func() {
				finishTurn(t, f, worker, key, request.Turn.ID)
			}
			replyID := forwarded.ID + "-reply-turn"
			if late {
				finishOriginal()
				aReply := fixtureReceive(t, f.p.sessions)
				aPrompt := fixtureReceive(t, f.p.sent)
				finishTurn(t, f, aReply, a.Key, aPrompt.Turn.ID)
			}
			third.reply <- app.PromptResult{FinalText: "The icon is aligned."}
			fixtureEventually(t, func() bool {
				reply, err := f.h.store.Turn(t.Context(), key, replyID)
				return err == nil && reply.State == pa.TurnQueued
			})
			if late {
				waiting, err := f.h.store.BackgroundSlotWaiting(t.Context(), key)
				if err != nil || !waiting {
					t.Fatalf("late reply is missing its durable scheduler entry: waiting=%v, %v", waiting, err)
				}
				reopenContinuationHost(t, f)
				f.h.tickBackgroundTasks(t.Context())
			} else {
				finishOriginal()
			}

			sessions := make(map[pa.Fence]*fixtureSession)
			count := 2
			if late {
				count = 1
			}
			for range count {
				session := fixtureReceive(t, f.p.sessions)
				sessions[session.q.Binding.Fence] = session
			}
			received := false
			for range count {
				reply := fixtureReceive(t, f.p.sent)
				session := sessions[reply.Turn.Fence]
				if session == nil {
					t.Fatalf("no session for reply: %+v", reply.Turn)
				}
				if reply.Turn.ID == replyID {
					received = true
					if reply.Turn.Fence.Key != key || !strings.Contains(reply.Text, "The icon is aligned.") || !hasBackgroundSlot(t, f, key) {
						t.Fatalf("private reply did not run in its original worker and slot: %+v", reply.Turn)
					}
				}
				finishTurn(t, f, session, reply.Turn.Fence.Key, reply.Turn.ID)
			}
			if !received || hasBackgroundSlot(t, f, key) {
				t.Fatalf("worker did not deliver the reply and release its slot: received=%v", received)
			}
		})
	}
}

func hasBackgroundSlot(t *testing.T, f *hostFixture, key pa.BotKey) bool {
	t.Helper()
	queues, err := f.h.store.BackgroundQueues(t.Context(), key.MachineID)
	if err != nil {
		t.Fatal(err)
	}
	for _, queue := range queues {
		for _, worker := range queue.Workers {
			if worker == key {
				return true
			}
		}
	}
	return false
}
