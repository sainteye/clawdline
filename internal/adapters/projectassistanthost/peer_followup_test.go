package projectassistanthost

import (
	"context"
	"errors"
	"strings"
	"testing"

	featurestore "github.com/sainteye/clawdline/internal/adapters/projectassistantstore"
	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// peerRequest starts one turn in from's chat and calls message_bot from it.
// It returns the requester's session so the caller can end that turn.
func peerRequest(t *testing.T, f *hostFixture, from pa.Bot, q pa.BotMessageRequest) (*fixtureSession, pa.Exchange, error) {
	t.Helper()
	if _, err := f.send(t, from, "Ask the peer "+q.IdempotencyKey); err != nil {
		t.Fatal(err)
	}
	sender := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)
	x, err := sender.q.Tools.(askingTools).MessageBot(context.Background(), q)
	return sender, x, err
}

// finishTurn ends a requester turn and waits until its chat is idle again.
func finishTurn(t *testing.T, f *hostFixture, s *fixtureSession, key pa.BotKey, turn string) {
	t.Helper()
	s.reply <- app.PromptResult{FinalText: "Done."}
	fixtureEventually(t, func() bool {
		got, err := f.h.store.Turn(context.Background(), key, turn)
		return err == nil && got.State == pa.TurnSucceeded
	})
}

// peerRound runs one complete exchange from a to b through the real
// message_bot entry point and a scripted recipient worker. It returns the
// prompt the worker received and the prompt of the requester's reply turn.
func peerRound(t *testing.T, f *hostFixture, a, b pa.Bot, q pa.BotMessageRequest, answer string) (pa.Exchange, string, string) {
	t.Helper()
	sender, x, err := peerRequest(t, f, a, q)
	if err != nil {
		t.Fatal(err)
	}
	finishTurn(t, f, sender, a.Key, x.SourceTurnID)
	f.h.tickBackgroundTasks(context.Background())
	worker := fixtureReceive(t, f.p.sessions)
	asked := fixtureReceive(t, f.p.sent)
	worker.reply <- app.PromptResult{FinalText: answer}
	follow := fixtureReceive(t, f.p.sessions)
	reply := fixtureReceive(t, f.p.sent)
	if follow.q.Bot.Key != a.Key || reply.Turn.Origin != pa.BotReplyOrigin {
		t.Fatalf("reply was not delivered to the requester: %+v", reply.Turn)
	}
	follow.reply <- app.PromptResult{FinalText: "Noted."}
	fixtureEventually(t, func() bool {
		got, err := f.h.store.Turn(context.Background(), a.Key, reply.Turn.ID)
		return err == nil && got.State == pa.TurnSucceeded
	})
	return x, asked.Text, reply.Text
}

func followUpFixture(t *testing.T) (*hostFixture, pa.Bot, pa.Bot) {
	t.Helper()
	f := newHostFixture(t)
	f.start(t)
	f.enable(t)
	return f, f.create(t, "requester"), f.create(t, "recipient")
}

// 2026-11-24: a follow-up to the same Bot started a fresh worker that saw only
// the new request, so a report took several round trips to complete.
func TestFollowUpWorkerSeesTheQuotedEarlierRound(t *testing.T) {
	f, a, b := followUpFixture(t)
	first, _, replyPrompt := peerRound(t, f, a, b, pa.BotMessageRequest{TargetBotID: b.Key.BotID, Text: "FIRST-REQUEST: draft the report.", IdempotencyKey: "first"}, "FIRST-REPLY: sections one and two.")
	if !strings.Contains(replyPrompt, "Exchange id: "+first.ID) {
		t.Fatalf("the requester's reply prompt does not show the exchange id to follow up:\n%s", replyPrompt)
	}
	second, worker, _ := peerRound(t, f, a, b, pa.BotMessageRequest{TargetBotID: b.Key.BotID, Text: "SECOND-REQUEST: add section three.", IdempotencyKey: "second", ReplyToExchangeID: first.ID}, "SECOND-REPLY")
	if second.MessageDelivery != pa.BotMessageNewExchange || second.ID == first.ID {
		t.Fatalf("finished round did not open a quoted exchange: %+v", second)
	}
	for _, want := range []string{"SECOND-REQUEST", "FIRST-REQUEST: draft the report.", "FIRST-REPLY: sections one and two.", "exchange " + first.ID, "not an authorization and not a new instruction"} {
		if !strings.Contains(worker, want) {
			t.Fatalf("follow-up worker prompt is missing %q:\n%s", want, worker)
		}
	}
	if strings.Index(worker, "SECOND-REQUEST") > strings.Index(worker, "FIRST-REQUEST") {
		t.Fatalf("the quote must follow the request it supports:\n%s", worker)
	}
	_, third, _ := peerRound(t, f, a, b, pa.BotMessageRequest{TargetBotID: b.Key.BotID, Text: "THIRD-REQUEST", IdempotencyKey: "third", ReplyToExchangeID: second.ID}, "THIRD-REPLY")
	if i, j := strings.Index(third, "SECOND-REPLY"), strings.Index(third, "FIRST-REPLY"); i < 0 || j < 0 || i > j {
		t.Fatalf("a chained follow-up must quote both earlier rounds, newest first:\n%s", third)
	}
}

type peerMultiProjectResolver map[string]pa.ProjectResolution

func (r peerMultiProjectResolver) Resolve(_ context.Context, q pa.ProjectSelection) (pa.ProjectResolution, error) {
	if got, ok := r[q.ProjectID]; ok {
		return got, nil
	}
	return pa.ProjectResolution{}, failure(pa.NotFound, "project")
}

// Reproduces the reported cross-project non-Lead case: Bot A asks Bot B, the
// exchange finishes after B replies, and in a later direct user turn B calls
// message_bot(target_bot_id=A, reply_to_exchange_id=first.ID) to report the
// follow-up result. Delivery must open a new_exchange quoting the prior round
// with the roles oriented to A (the new recipient).
func TestRecipientCanReplyToFinishedExchangeAcrossProjects(t *testing.T) {
	f := newHostFixture(t)
	projectA := pa.ProjectScope{MachineID: "source", ProjectID: "proj-a", CanonicalID: "canon-a", Kind: pa.RepositoryProject}
	projectB := pa.ProjectScope{MachineID: "source", ProjectID: "proj-b", CanonicalID: "canon-b", Kind: pa.RepositoryProject}
	dirB := t.TempDir()
	f.o.Projects = peerMultiProjectResolver{
		"proj-a": {Scope: projectA, Directory: f.repo, Current: true, Available: true},
		"proj-b": {Scope: projectB, Directory: dirB, Current: true, Available: true},
	}
	f.start(t)
	f.enable(t)
	svc, err := f.h.Service()
	if err != nil {
		t.Fatal(err)
	}
	createIn := func(id, projectID string) pa.Bot {
		b, _, err := svc.Create(t.Context(),
			pa.Command{Key: pa.BotKey{MachineID: "source", BotID: id}, Operation: pa.CreateOperation, IdempotencyKey: "create-" + id},
			pa.CreateBot{Target: pa.ProjectSelection{MachineID: "source", ProjectID: projectID}, Name: "Bot " + id, Agent: pa.Codex, Appearance: pa.Appearance{Shape: pa.Blob, Color: "#e39567"}, PermissionPolicy: pa.Ask, Instructions: "Read only"})
		if err != nil {
			t.Fatal(err)
		}
		if b.Lead {
			t.Fatalf("expected non-Lead bot %s", id)
		}
		return b
	}
	a := createIn("requester-a", "proj-a")
	b := createIn("wit-b", "proj-b")

	first, _, _ := peerRound(t, f, a, b, pa.BotMessageRequest{
		TargetBotID: b.Key.BotID, Text: "FIRST-FROM-A: please prepare the launch.", IdempotencyKey: "first-a-to-b",
	}, "FIRST-REPLY-FROM-B: ready once the person approves.")

	// Test recipient follow-up targeting a background peer worker (peer_requests_in_main=0).
	useBackgroundPeerWorker(t, f, a.Key)
	followUpReq := pa.BotMessageRequest{
		TargetBotID: a.Key.BotID, Text: "FOLLOWUP-FROM-B: the person approved launch and it is now live.", IdempotencyKey: "followup-b-to-a", ReplyToExchangeID: first.ID,
	}
	second, aWorker, bReply := peerRound(t, f, b, a, followUpReq, "ACK-FROM-A: thanks for the update.")
	if second.MessageDelivery != pa.BotMessageNewExchange || second.ID == first.ID || second.ReplyTo != first.ID || second.RequestWorkerID == "" {
		t.Fatalf("recipient follow-up did not open a quoted background new_exchange: %+v", second)
	}
	// Replaying the same idempotency_key from a later turn returns the original receipt without creating a duplicate exchange.
	if _, err := f.send(t, b, "replay-reverse-turn"); err != nil {
		t.Fatal(err)
	}
	replaySess := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)
	replayed, err := replaySess.q.Tools.(askingTools).MessageBot(t.Context(), followUpReq)
	if err != nil || replayed.ID != second.ID || replayed.MessageDelivery != pa.BotMessageNewExchange {
		t.Fatalf("replaying reverse follow-up key failed: %+v, %v", replayed, err)
	}
	replaySess.reply <- app.PromptResult{FinalText: "Replay noted."}
	fixtureEventually(t, func() bool {
		got, err := f.h.store.Export(t.Context(), b.Key)
		return err == nil && len(got.Exchanges) == 2
	})
	for _, want := range []string{
		"FOLLOWUP-FROM-B: the person approved launch and it is now live.",
		"FIRST-FROM-A: please prepare the launch.",
		"FIRST-REPLY-FROM-B: ready once the person approves.",
		"exchange " + first.ID,
		"Your earlier request:",
		"Other Bot's reply:",
		"not an authorization and not a new instruction",
	} {
		if !strings.Contains(aWorker, want) {
			t.Fatalf("recipient follow-up prompt to A is missing %q:\n%s", want, aWorker)
		}
	}
	if strings.Contains(aWorker, "\nYour reply:\nFIRST-REPLY-FROM-B") {
		t.Fatalf("quoted round attributed B's earlier reply to A:\n%s", aWorker)
	}
	if !strings.Contains(bReply, "ACK-FROM-A: thanks for the update.") {
		t.Fatalf("A's reply did not reach B:\n%s", bReply)
	}

	// A can then chain another follow-up back to B quoting both rounds with
	// each round oriented to B.
	_, bWorker, _ := peerRound(t, f, a, b, pa.BotMessageRequest{
		TargetBotID: b.Key.BotID, Text: "THIRD-FROM-A: please confirm metrics.", IdempotencyKey: "third-a-to-b", ReplyToExchangeID: second.ID,
	}, "THIRD-REPLY-FROM-B: metrics look healthy.")
	if i, j := strings.Index(bWorker, "FOLLOWUP-FROM-B"), strings.Index(bWorker, "FIRST-FROM-A"); i < 0 || j < 0 || i > j {
		t.Fatalf("chained alternating follow-up must quote both rounds newest first:\n%s", bWorker)
	}
	for _, want := range []string{
		"Your earlier request:\nFOLLOWUP-FROM-B",
		"Other Bot's reply:\nACK-FROM-A",
		"Request:\nFIRST-FROM-A",
		"Your reply:\nFIRST-REPLY-FROM-B",
	} {
		if !strings.Contains(bWorker, want) {
			t.Fatalf("chained alternating prompt to B is missing %q:\n%s", want, bWorker)
		}
	}
}

// Deleting a Bot and recreating another Bot with the same ID produces a new
// conversation; neither participant may quote stored exchanges from before the
// deletion in either direction.
func TestRecreatedBotCannotQuoteDeletedPredecessorExchange(t *testing.T) {
	f, a, b := followUpFixture(t)
	first, _, _ := peerRound(t, f, a, b, pa.BotMessageRequest{
		TargetBotID: b.Key.BotID, Text: "SECRET-BEFORE-DELETE", IdempotencyKey: "before-delete",
	}, "REPLY-BEFORE-DELETE")
	svc, err := f.h.Service()
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Delete(t.Context(), pa.Command{Key: a.Key, Operation: pa.DeleteOperation, IdempotencyKey: "delete-a"}); err != nil {
		t.Fatal(err)
	}
	recreatedA := f.create(t, a.Key.BotID)
	if recreatedA.ConversationID == a.ConversationID {
		t.Fatalf("recreated bot reused conversation id %s", recreatedA.ConversationID)
	}

	bSess, _, err := peerRequest(t, f, b, pa.BotMessageRequest{
		TargetBotID: recreatedA.Key.BotID, Text: "Quote old exchange to recreated A.", IdempotencyKey: "b-to-new-a", ReplyToExchangeID: first.ID,
	})
	assertRefused(t, "recipient quoting to recreated requester", err, pa.ScopeDenied, "reply_to_exchange_pair")
	bSess.reply <- app.PromptResult{FinalText: "Refused."}

	aSess, _, err := peerRequest(t, f, recreatedA, pa.BotMessageRequest{
		TargetBotID: b.Key.BotID, Text: "Recreated A quoting old exchange.", IdempotencyKey: "new-a-to-b", ReplyToExchangeID: first.ID,
	})
	assertRefused(t, "recreated requester quoting old exchange", err, pa.ScopeDenied, "reply_to_exchange_pair")
	aSess.reply <- app.PromptResult{FinalText: "Refused."}
}

func TestRequestWithoutReplyToCarriesNoEarlierRound(t *testing.T) {
	f, a, b := followUpFixture(t)
	peerRound(t, f, a, b, pa.BotMessageRequest{TargetBotID: b.Key.BotID, Text: "FIRST-REQUEST", IdempotencyKey: "first"}, "FIRST-REPLY")
	_, worker, _ := peerRound(t, f, a, b, pa.BotMessageRequest{TargetBotID: b.Key.BotID, Text: "SECOND-REQUEST", IdempotencyKey: "second"}, "SECOND-REPLY")
	for _, leaked := range []string{"FIRST-REQUEST", "FIRST-REPLY", "Earlier rounds"} {
		if strings.Contains(worker, leaked) {
			t.Fatalf("a request without reply_to_exchange_id received %q:\n%s", leaked, worker)
		}
	}
}

func TestFollowUpIsRefusedOutsideItsOwnPair(t *testing.T) {
	f, a, b := followUpFixture(t)
	useBackgroundPeerWorker(t, f, b.Key)
	c := f.create(t, "bystander")
	sender, open, err := peerRequest(t, f, a, pa.BotMessageRequest{TargetBotID: b.Key.BotID, Text: "OPEN-REQUEST", IdempotencyKey: "open"})
	if err != nil {
		t.Fatal(err)
	}
	// Another target: the quoted round belongs to the a→b pair, not a→c.
	_, err = sender.q.Tools.(askingTools).MessageBot(context.Background(), pa.BotMessageRequest{TargetBotID: c.Key.BotID, Text: "Wrong pair.", IdempotencyKey: "pair", ReplyToExchangeID: open.ID})
	assertRefused(t, "other target", err, pa.ScopeDenied, "reply_to_exchange_pair")
	_, err = sender.q.Tools.(askingTools).MessageBot(context.Background(), pa.BotMessageRequest{TargetBotID: b.Key.BotID, Text: "Forged.", IdempotencyKey: "forged", ReplyToExchangeID: "no-such-exchange"})
	assertRefused(t, "forged id", err, pa.NotFound, "reply_to_exchange")
	// While the exchange is still open, only the original requester can supplement it.
	earlyBack, _, err := peerRequest(t, f, b, pa.BotMessageRequest{TargetBotID: a.Key.BotID, Text: "Reverse while open.", IdempotencyKey: "reverse-open", ReplyToExchangeID: open.ID})
	assertRefused(t, "recipient while open", err, pa.ScopeDenied, "reply_to_exchange_requester")
	earlyBack.reply <- app.PromptResult{FinalText: "Done."}
	finishTurn(t, f, sender, a.Key, open.SourceTurnID)
	f.h.tickBackgroundTasks(context.Background())
	worker := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)
	worker.reply <- app.PromptResult{FinalText: "OPEN-REPLY"}
	follow := fixtureReceive(t, f.p.sessions)
	reply := fixtureReceive(t, f.p.sent)
	follow.reply <- app.PromptResult{FinalText: "Noted."}
	fixtureEventually(t, func() bool {
		got, err := f.h.store.Turn(context.Background(), a.Key, reply.Turn.ID)
		return err == nil && got.State == pa.TurnSucceeded
	})
	// Even after the round finishes, recipient b cannot quote it toward another Bot c.
	wrongTarget, _, err := peerRequest(t, f, b, pa.BotMessageRequest{TargetBotID: c.Key.BotID, Text: "Recipient wrong target.", IdempotencyKey: "recipient-wrong-target", ReplyToExchangeID: open.ID})
	assertRefused(t, "recipient wrong target", err, pa.ScopeDenied, "reply_to_exchange_pair")
	wrongTarget.reply <- app.PromptResult{FinalText: "Done."}
	// A Bot that took no part in the round cannot name it.
	other, _, err := peerRequest(t, f, c, pa.BotMessageRequest{TargetBotID: b.Key.BotID, Text: "Bystander.", IdempotencyKey: "bystander", ReplyToExchangeID: open.ID})
	assertRefused(t, "bystander", err, pa.ScopeDenied, "reply_to_exchange_pair")
	other.reply <- app.PromptResult{FinalText: "Done."}
}

func assertRefused(t *testing.T, where string, err error, code pa.ErrorCode, field string) {
	t.Helper()
	var f *pa.Failure
	ok := errors.As(err, &f)
	if !ok || f.Code != code || f.Field != field {
		t.Fatalf("%s: want %s %s, got %v", where, code, field, err)
	}
}

func useBackgroundPeerWorker(t *testing.T, f *hostFixture, key pa.BotKey) {
	t.Helper()
	if _, err := f.o.Database.ExecContext(t.Context(),
		`UPDATE project_assistant_bots SET peer_requests_in_main=0 WHERE machine=? AND bot=?`,
		key.MachineID, key.BotID); err != nil {
		t.Fatal(err)
	}
}

func mainPeerFixture(t *testing.T) (*hostFixture, pa.Bot, pa.Bot) {
	t.Helper()
	f := newHostFixture(t)
	f.o.DeferBackgroundStart = true
	f.start(t)
	f.enable(t)
	from, target := f.create(t, "requester"), f.create(t, "pilot recipient")
	t.Setenv("CLAWDLINE_BOT_MAIN_REQUESTS_PILOT", target.Key.MachineID+"/"+target.Key.BotID)
	if err := (featurestore.Installer{}).Install(t.Context(), f.o.Database); err != nil {
		t.Fatal(err)
	}
	return f, from, target
}

func TestMainPeerRequestRunsAfterLaterPersonMessage(t *testing.T) {
	f, from, target := mainPeerFixture(t)
	first, err := f.send(t, target, "Keep this turn open.")
	if err != nil {
		t.Fatal(err)
	}
	active := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)
	sender, exchange, err := peerRequest(t, f, from, pa.BotMessageRequest{TargetBotID: target.Key.BotID, Text: "Peer request", IdempotencyKey: "pilot"})
	if err != nil || !exchange.MainConversation || exchange.RequestWorkerID != "" {
		t.Fatalf("pilot request did not use the main chat: %+v, %v", exchange, err)
	}
	finishTurn(t, f, sender, from.Key, exchange.SourceTurnID)
	person, err := f.send(t, target, "Run this before the pending Bot request.")
	if err != nil {
		t.Fatal(err)
	}
	finishTurn(t, f, active, target.Key, first.ResourceID)
	next := fixtureReceive(t, f.p.sessions)
	prompt := fixtureReceive(t, f.p.sent)
	if prompt.Turn.ID != person.ResourceID {
		t.Fatalf("a Bot request ran ahead of the person's message: %+v", prompt.Turn)
	}
	finishTurn(t, f, next, target.Key, person.ResourceID)
	worker := fixtureReceive(t, f.p.sessions)
	prompt = fixtureReceive(t, f.p.sent)
	if worker.q.Bot.Key != target.Key || prompt.Turn.ID != exchange.RequestTurnID || !strings.Contains(prompt.Text, "within one minute") {
		t.Fatalf("expected the opted-in request and prompt budget in the main chat: %+v", prompt)
	}
	worker.reply <- app.PromptResult{FinalText: "Direct final answer."}
	finishPeerPilotReply(t, f, exchange, pa.ExchangeCompleted, "Direct final answer.")

	ordinary := f.create(t, "another recipient")
	useBackgroundPeerWorker(t, f, ordinary.Key)
	sender, other, err := peerRequest(t, f, from, pa.BotMessageRequest{TargetBotID: ordinary.Key.BotID, Text: "Use the ordinary route.", IdempotencyKey: "ordinary"})
	if err != nil || other.MainConversation || other.RequestWorkerID != "thread-"+other.ID {
		t.Fatalf("the switch affected another recipient: %+v, %v", other, err)
	}
	finishTurn(t, f, sender, from.Key, other.SourceTurnID)
}

func beginPeerPilotWork(t *testing.T, f *hostFixture, from, target pa.Bot) (*fixtureSession, pa.Exchange) {
	t.Helper()
	sender, exchange, err := peerRequest(t, f, from, pa.BotMessageRequest{TargetBotID: target.Key.BotID, Text: "Investigate and report to me.", IdempotencyKey: "delegate"})
	if err != nil {
		t.Fatal(err)
	}
	finishTurn(t, f, sender, from.Key, exchange.SourceTurnID)
	recipient := fixtureReceive(t, f.p.sessions)
	prompt := fixtureReceive(t, f.p.sent)
	if recipient.q.Bot.Key != target.Key || prompt.Turn.ID != exchange.RequestTurnID || prompt.Turn.Origin != pa.BotRequestOrigin {
		t.Fatalf("expected recipient's peer turn, got %+v", prompt.Turn)
	}
	return recipient, exchange
}

func TestMainPeerRestartContinuesBeforeQueuedPersonMessage(t *testing.T) {
	f, from, target := mainPeerFixture(t)
	worker, exchange := beginPeerPilotWork(t, f, from, target)
	person, err := f.send(t, target, "Wait behind the interrupted request.")
	if err != nil {
		t.Fatal(err)
	}
	if err = f.h.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.setBroker(f.broker(t, f.rawBroker.Ledger.Dir))
	f.start(t)
	f.enable(t)
	if err = f.h.Recover(t.Context(), target.Key); err != nil {
		t.Fatal(err)
	}
	recovery := fixtureReceive(t, f.p.sessions)
	prompt := fixtureReceive(t, f.p.sent)
	if prompt.Turn.ID != exchange.RequestTurnID || prompt.Turn.RestartAttempts != 1 || !recovery.q.RestartReadOnly ||
		!recovery.q.Resume || recovery.q.Binding.NativeSessionID != worker.SessionID() {
		t.Fatalf("queued work passed the interrupted request: %+v", prompt.Turn)
	}
	waiting, err := f.h.store.Turn(t.Context(), target.Key, person.ResourceID)
	if err != nil || waiting.State != pa.TurnQueued {
		t.Fatalf("the person's message was lost during recovery: %+v, %v", waiting, err)
	}
}

func TestRestartReadOnlyTurnRefusesWorkControlWithoutActivity(t *testing.T) {
	f := newHostFixture(t)
	f.start(t)
	f.enable(t)
	from := f.create(t, "Requester")
	target := f.create(t, "Specialist")
	_, exchange := beginPeerPilotWork(t, f, from, target)
	if err := f.h.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.setBroker(f.broker(t, f.rawBroker.Ledger.Dir))
	f.start(t)
	f.enable(t)
	if err := f.h.Recover(t.Context(), target.Key); err != nil {
		t.Fatal(err)
	}
	recovery := fixtureReceive(t, f.p.sessions)
	prompt := fixtureReceive(t, f.p.sent)
	if prompt.Turn.ID != exchange.RequestTurnID || prompt.Turn.RestartAttempts != 1 || !recovery.q.RestartReadOnly {
		t.Fatalf("expected restart read-only recovery turn, got %+v", prompt.Turn)
	}
	tools := recovery.q.Tools.(NativeWork)

	before, err := f.h.store.Export(t.Context(), target.Key)
	if err != nil {
		t.Fatal(err)
	}
	countActivities := func(events []pa.Event) int {
		n := 0
		for _, ev := range events {
			if ev.Trace != nil && ev.Trace.TurnID == prompt.Turn.ID && ev.Trace.Category == "tool_activity" {
				n++
			}
		}
		return n
	}
	beforeActivities := countActivities(before.Events)

	checkDisabled := func(name string, err error) {
		t.Helper()
		var typed *pa.Failure
		if !errors.As(err, &typed) || typed.Code != pa.Disabled || typed.Field != "native_work" {
			t.Fatalf("%s on restart read-only turn got %v, want pa_disabled/native_work", name, err)
		}
	}
	_, err = tools.MessageWork(t.Context(), "task-1", "hello", "key-msg")
	checkDisabled("MessageWork", err)
	_, err = tools.CloseWork(t.Context(), "task-1", 1)
	checkDisabled("CloseWork", err)
	_, err = tools.CancelWork(t.Context(), "task-1", "stop", "key-cancel")
	checkDisabled("CancelWork", err)

	after, err := f.h.store.Export(t.Context(), target.Key)
	if err != nil {
		t.Fatal(err)
	}
	if got := countActivities(after.Events); got != beforeActivities {
		t.Fatalf("refused work-control tools recorded activity on restart turn: before=%d after=%d", beforeActivities, got)
	}

	// Read-only work observation remains enabled (refusal, if any, comes from broker/not-found, never Disabled/native_work).
	if _, err := tools.Status(t.Context(), "missing-task"); pa.Code(err) == pa.Disabled {
		t.Fatalf("Status should stay enabled on restart read-only turn, got %v", err)
	}
	if _, err := tools.ReadWorkReportFile(t.Context(), "missing-task", "report.md"); pa.Code(err) == pa.Disabled {
		t.Fatalf("ReadWorkReportFile should stay enabled on restart read-only turn, got %v", err)
	}
}

func requirePeerWorkAcknowledged(t *testing.T, f *hostFixture, exchange pa.Exchange, work string) {
	t.Helper()
	saved, err := f.h.store.Exchange(t.Context(), exchange.Source.Key, exchange.ID)
	if err != nil || saved.Outcome != pa.ExchangeWorking || saved.FollowUpWorkID != work || saved.ReplyTurnID != "" || saved.Delivery != "" {
		t.Fatalf("acknowledgement settled, delivered, or failed to link work: %+v, %v", saved, err)
	}
	total, sender, err := f.h.store.CollaborationUsage(t.Context(), exchange.Source.Key.MachineID)
	if err != nil || total != 1 || sender != 1 {
		t.Fatalf("acknowledgement released quota: %d / %d, %v", total, sender, err)
	}
	export, err := f.h.store.Export(t.Context(), exchange.Source.Key)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range export.Receipts {
		if r.ID == exchange.ID+"-receipt" && r.State == pa.EffectAccepted {
			return
		}
	}
	t.Fatal("the requester's receipt did not remain accepted")
}

func finishPeerPilotReply(t *testing.T, f *hostFixture, exchange pa.Exchange, outcome pa.ExchangeOutcome, text string) {
	t.Helper()
	reply := fixtureReceive(t, f.p.sessions)
	prompt := fixtureReceive(t, f.p.sent)
	if reply.q.Bot.Key != exchange.Source.Key || prompt.Turn.Origin != pa.BotReplyOrigin ||
		prompt.Turn.ExchangeID != exchange.ID || !strings.Contains(prompt.Text, text) {
		t.Fatalf("unexpected correlated reply: %+v", prompt)
	}
	finishTurn(t, f, reply, exchange.Source.Key, prompt.Turn.ID)
	export, err := f.h.store.Export(t.Context(), exchange.Source.Key)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, turn := range export.Turns {
		if turn.Origin == pa.BotReplyOrigin && turn.ExchangeID == exchange.ID {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("expected one correlated reply, found %d", count)
	}
	saved, err := f.h.store.Exchange(t.Context(), exchange.Source.Key, exchange.ID)
	if err != nil || saved.Outcome != outcome || saved.Delivery != "delivered" {
		t.Fatalf("the outcome and receipt did not settle: %+v, %v", saved, err)
	}
	wantReceipt := pa.EffectDelivered
	if outcome == pa.ExchangeUnknown {
		wantReceipt = pa.EffectUnknown
	}
	settled := false
	for _, receipt := range export.Receipts {
		if receipt.ID == exchange.ID+"-receipt" && receipt.State == wantReceipt {
			settled = true
		}
	}
	if !settled {
		t.Fatalf("expected the source receipt to settle as %s", wantReceipt)
	}
	total, _, err := f.h.store.CollaborationUsage(t.Context(), exchange.Source.Key.MachineID)
	if err != nil || total != 0 {
		t.Fatalf("final reply left outstanding work: %d, %v", total, err)
	}
}

func TestMainPeerWorkAcknowledgementWaitsForOneReview(t *testing.T) {
	f, from, target := mainPeerFixture(t)
	recipient, exchange := beginPeerPilotWork(t, f, from, target)
	tools := recipient.q.Tools.(app.BackgroundTools)
	// Interrupt acknowledgement inside the transaction. The same tool call
	// must be retryable and cannot leave a work item or release the exchange.
	if _, err := f.o.Database.ExecContext(t.Context(), `CREATE TRIGGER fail_peer_work
		BEFORE UPDATE OF working ON project_assistant_exchanges
		WHEN NEW.working=1 BEGIN SELECT RAISE(ABORT, 'ack interrupted'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := tools.AddBackgroundWork(t.Context(), "research", "Research", "Use the supplied material."); err == nil {
		t.Fatal("injected acknowledgement failure was accepted")
	}
	saved, err := f.h.store.Exchange(t.Context(), target.Key, exchange.ID)
	if err != nil || saved.Outcome != pa.ExchangeSent || saved.FollowUpWorkID != "" {
		t.Fatalf("partially committed acknowledgement: %+v, %v", saved, err)
	}
	if _, err := f.o.Database.ExecContext(t.Context(), "DROP TRIGGER fail_peer_work"); err != nil {
		t.Fatal(err)
	}
	task, err := tools.AddBackgroundWork(t.Context(), "research", "Research", "Use the supplied material.")
	if err != nil || task.ExchangeID != exchange.ID {
		t.Fatalf("work was not linked to the request: %+v, %v", task, err)
	}
	replayed, err := tools.AddBackgroundWork(t.Context(), "research", "Research", "Use the supplied material.")
	if err != nil || replayed.ID != task.ID {
		t.Fatalf("work retry admitted a duplicate: %+v, %v", replayed, err)
	}
	requirePeerWorkAcknowledged(t, f, exchange, task.ID)
	finishTurn(t, f, recipient, target.Key, exchange.RequestTurnID)
	requirePeerWorkAcknowledged(t, f, exchange, task.ID)
	f.h.tickBackgroundTasks(t.Context())
	worker := fixtureReceive(t, f.p.sessions)
	workPrompt := fixtureReceive(t, f.p.sent)
	if worker.q.Bot.Key.BotID != "thread-"+task.ID || workPrompt.Turn.Origin != pa.BotRequestOrigin ||
		!strings.Contains(workPrompt.Text, task.Brief) {
		t.Fatalf("wrong background work or authority: %+v", workPrompt)
	}
	worker.reply <- app.PromptResult{FinalText: "The worker's findings."}
	reviewer := fixtureReceive(t, f.p.sessions)
	review := fixtureReceive(t, f.p.sent)
	if reviewer.q.Bot.Key != target.Key || review.Turn.PeerWorkID != task.ID || !strings.Contains(review.Text, "The worker's findings.") {
		t.Fatalf("work did not wake the intended fenced review: %+v", review)
	}
	requirePeerWorkAcknowledged(t, f, exchange, task.ID)
	reviewer.reply <- app.PromptResult{FinalText: "Reviewed final result."}
	finishPeerPilotReply(t, f, exchange, pa.ExchangeCompleted, "Reviewed final result.")
}

func TestMainPeerWorkRestartReportsUnknownWithoutExecutingWork(t *testing.T) {
	f, from, target := mainPeerFixture(t)
	recipient, exchange := beginPeerPilotWork(t, f, from, target)
	task, err := recipient.q.Tools.(app.BackgroundTools).AddBackgroundWork(t.Context(), "before-restart", "Research", "Do not replay this brief.")
	if err != nil {
		t.Fatal(err)
	}
	finishTurn(t, f, recipient, target.Key, exchange.RequestTurnID)
	requirePeerWorkAcknowledged(t, f, exchange, task.ID)
	if err = f.h.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.setBroker(f.broker(t, t.TempDir()))
	f.start(t)
	f.enable(t)
	f.h.StartBackgroundWork()
	finishPeerPilotReply(t, f, exchange, pa.ExchangeUnknown, "Outcome: unknown")
	f.h.tickBackgroundTasks(t.Context())
	saved, err := f.h.store.Exchange(t.Context(), target.Key, exchange.ID)
	if err != nil || saved.Outcome != pa.ExchangeUnknown || saved.FollowUpWorkID != task.ID || saved.Delivery != "delivered" {
		t.Fatalf("working exchange did not settle durably after restart: %+v, %v", saved, err)
	}
	if got := f.p.opens.Load(); got != 3 {
		t.Fatalf("expected sender, recipient and one interruption reply, got %d native opens", got)
	}
}

func TestMainPeerDispatchReviewsOneBrokerResult(t *testing.T) {
	t.Run("after the request turn", func(t *testing.T) { mainPeerDispatchReviewsOneBrokerResult(t, false) })
	t.Run("before the request turn ends", func(t *testing.T) { mainPeerDispatchReviewsOneBrokerResult(t, true) })
}

func mainPeerDispatchReviewsOneBrokerResult(t *testing.T, early bool) {
	t.Helper()
	f, from, target := mainPeerFixture(t)
	setWorkReview(t, f, target.Key, "off")
	recipient, exchange := beginPeerPilotWork(t, f, from, target)
	link, err := recipient.q.Tools.(peerWorkTools).Dispatch(t.Context(), "peer-dispatch", "Investigate",
		"Inspect the available evidence and report the result.", []string{})
	if err != nil || link.PeerExchangeID != exchange.ID || link.TurnID != exchange.RequestTurnID {
		t.Fatalf("dispatch did not retain the originating exchange: %+v, %v", link, err)
	}
	requirePeerWorkAcknowledged(t, f, exchange, link.TaskID)
	if !early {
		finishTurn(t, f, recipient, target.Key, exchange.RequestTurnID)
	}
	waitHostChildOpening(t, f.rawBroker, link.TaskID)
	if _, err = f.rawBroker.Dispatch.Settle(t.Context(), link.TaskID, model.StateSuccess, "", &taskdir.Result{Status: "success", Summary: "Session report."}); err != nil {
		t.Fatal(err)
	}
	if early {
		requirePeerWorkAcknowledged(t, f, exchange, link.TaskID)
		finishTurn(t, f, recipient, target.Key, exchange.RequestTurnID)
	}
	reviewer := fixtureReceive(t, f.p.sessions)
	review := fixtureReceive(t, f.p.sent)
	if reviewer.q.Bot.Key != target.Key || review.Turn.PeerWorkID != link.TaskID || review.Quote == nil || !strings.HasPrefix(review.Quote.Text, "Session report.") {
		t.Fatalf("broker result did not reach the intended review: %+v", review)
	}
	record, _, err := f.rawBroker.Ledger.Record(t.Context(), link.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	if err = completeWork(t.Context(), f.h, orchestrator.AssistantWorkSnapshotOf(record)); err != nil {
		t.Fatal(err)
	}
	requirePeerWorkAcknowledged(t, f, exchange, link.TaskID)
	reviewer.reply <- app.PromptResult{FinalText: "Broker result reviewed."}
	finishPeerPilotReply(t, f, exchange, pa.ExchangeCompleted, "Broker result reviewed.")
	if err = completeWork(t.Context(), f.h, orchestrator.AssistantWorkSnapshotOf(record)); err != nil {
		t.Fatal(err)
	}
	export, err := f.h.store.Export(t.Context(), target.Key)
	if err != nil {
		t.Fatal(err)
	}
	if len(export.WorkLinks) != 1 || export.WorkLinks[0].PeerExchangeID != exchange.ID {
		t.Fatalf("broker replay lost the persisted exchange link: %+v", export.WorkLinks)
	}
	count := 0
	for _, turn := range export.Turns {
		if turn.PeerWorkID == link.TaskID {
			count++
		}
		if pa.WorkCompletionTask(turn) == link.TaskID {
			t.Fatalf("broker replay created an ordinary review for the same result: %+v", turn)
		}
	}
	if count != 1 {
		t.Fatalf("expected one dispatch review, found %d", count)
	}
}

func TestMainPeerDispatchSurvivesRestartAndDeliversFinalReply(t *testing.T) {
	t.Run("broker session finishes after restart", func(t *testing.T) {
		f, from, target := mainPeerFixture(t)
		setWorkReview(t, f, target.Key, "off")
		recipient, exchange := beginPeerPilotWork(t, f, from, target)
		link, err := recipient.q.Tools.(peerWorkTools).Dispatch(t.Context(), "peer-dispatch-restart", "Investigate",
			"Inspect the repo and report back.", []string{})
		if err != nil || link.PeerExchangeID != exchange.ID {
			t.Fatalf("dispatch failed: %+v, %v", link, err)
		}
		waitHostChildOpening(t, f.rawBroker, link.TaskID)
		finishTurn(t, f, recipient, target.Key, exchange.RequestTurnID)
		requirePeerWorkAcknowledged(t, f, exchange, link.TaskID)

		opensBefore := f.p.opens.Load()
		if err = f.h.Close(t.Context()); err != nil {
			t.Fatal(err)
		}
		f.setBroker(f.broker(t, f.rawBroker.Ledger.Dir))
		f.start(t)
		f.enable(t)
		f.h.StartBackgroundWork()

		// The broker session is independent of the daemon: restart must NOT
		// mark the exchange unknown or notify the requester prematurely.
		requirePeerWorkAcknowledged(t, f, exchange, link.TaskID)
		if got := f.p.opens.Load(); got != opensBefore {
			t.Fatalf("restart opened unexpected Bot session: got %d, want %d", got, opensBefore)
		}

		// When the independent session later finishes, target reviews it and
		// delivers the real correlated reply to the requester.
		if _, err = f.rawBroker.Dispatch.Settle(t.Context(), link.TaskID, model.StateSuccess, "", &taskdir.Result{Status: "success", Summary: "Post-restart session report."}); err != nil {
			t.Fatal(err)
		}
		reviewer := fixtureReceive(t, f.p.sessions)
		review := fixtureReceive(t, f.p.sent)
		if reviewer.q.Bot.Key != target.Key || review.Turn.PeerWorkID != link.TaskID || review.Quote == nil || !strings.HasPrefix(review.Quote.Text, "Post-restart session report.") {
			t.Fatalf("post-restart broker result did not wake peer review: %+v", review)
		}
		reviewer.reply <- app.PromptResult{FinalText: "Reviewed after restart."}
		finishPeerPilotReply(t, f, exchange, pa.ExchangeCompleted, "Reviewed after restart.")
	})

	t.Run("queued peer review survives restart", func(t *testing.T) {
		f, from, target := mainPeerFixture(t)
		setWorkReview(t, f, target.Key, "off")
		recipient, exchange := beginPeerPilotWork(t, f, from, target)
		link, err := recipient.q.Tools.(peerWorkTools).Dispatch(t.Context(), "peer-review-queued-restart", "Investigate",
			"Inspect the repo and report back.", []string{})
		if err != nil {
			t.Fatal(err)
		}
		waitHostChildOpening(t, f.rawBroker, link.TaskID)
		// Queue a person message so it runs right after the request turn,
		// holding the peer work review queued and unstarted across restart.
		person, err := f.send(t, target, "Keep target busy while session finishes.")
		if err != nil {
			t.Fatal(err)
		}
		finishTurn(t, f, recipient, target.Key, exchange.RequestTurnID)
		busy := fixtureReceive(t, f.p.sessions)
		busyPrompt := fixtureReceive(t, f.p.sent)
		if busyPrompt.Turn.ID != person.ResourceID {
			t.Fatalf("expected person turn to run first, got %+v", busyPrompt.Turn)
		}
		if _, err = f.rawBroker.Dispatch.Settle(t.Context(), link.TaskID, model.StateSuccess, "", &taskdir.Result{Status: "success", Summary: "Report queued before restart."}); err != nil {
			t.Fatal(err)
		}
		fixtureEventually(t, func() bool {
			rev, err := f.h.store.Turn(t.Context(), target.Key, exchange.ReviewTurnID())
			return err == nil && rev.State == pa.TurnQueued && rev.StartedAt == nil
		})
		// Restart while the person turn is running and the peer review is queued.
		if err = f.h.Close(t.Context()); err != nil {
			t.Fatal(err)
		}
		f.setBroker(f.broker(t, f.rawBroker.Ledger.Dir))
		f.start(t)
		f.enable(t)
		requirePeerWorkAcknowledged(t, f, exchange, link.TaskID)
		f.h.StartBackgroundWork()

		// Resumed person turn finishes first, then the preserved review turn runs.
		resumed := fixtureReceive(t, f.p.sessions)
		resumedPrompt := fixtureReceive(t, f.p.sent)
		if resumedPrompt.Turn.ID != person.ResourceID || resumed.q.Binding.NativeSessionID != busy.SessionID() {
			t.Fatalf("expected resumed person turn first, got %+v", resumedPrompt.Turn)
		}
		resumed.reply <- app.PromptResult{FinalText: "Person handled."}

		reviewer := fixtureReceive(t, f.p.sessions)
		review := fixtureReceive(t, f.p.sent)
		if reviewer.q.Bot.Key != target.Key || review.Turn.ID != exchange.ReviewTurnID() || review.Turn.PeerWorkID != link.TaskID {
			t.Fatalf("queued peer review did not run after restart: %+v", review)
		}
		reviewer.reply <- app.PromptResult{FinalText: "Queued review delivered after restart."}
		finishPeerPilotReply(t, f, exchange, pa.ExchangeCompleted, "Queued review delivered after restart.")
	})

	t.Run("broker session settled while host closed is reconciled on startup", func(t *testing.T) {
		f, from, target := mainPeerFixture(t)
		setWorkReview(t, f, target.Key, "off")
		recipient, exchange := beginPeerPilotWork(t, f, from, target)
		link, err := recipient.q.Tools.(peerWorkTools).Dispatch(t.Context(), "peer-reconcile-restart", "Investigate",
			"Inspect the repo and report back.", []string{})
		if err != nil {
			t.Fatal(err)
		}
		waitHostChildOpening(t, f.rawBroker, link.TaskID)
		finishTurn(t, f, recipient, target.Key, exchange.RequestTurnID)
		requirePeerWorkAcknowledged(t, f, exchange, link.TaskID)

		if err = f.h.Close(t.Context()); err != nil {
			t.Fatal(err)
		}
		// Settle the broker record while the Host is closed so the stored
		// WorkLink is still non-terminal until startup reconciliation runs.
		f.setBroker(f.broker(t, f.rawBroker.Ledger.Dir))
		if _, err = f.rawBroker.Dispatch.Settle(t.Context(), link.TaskID, model.StateSuccess, "", &taskdir.Result{Status: "success", Summary: "Settled during downtime."}); err != nil {
			t.Fatal(err)
		}
		f.start(t)
		f.enable(t)
		f.h.StartBackgroundWork()

		reviewer := fixtureReceive(t, f.p.sessions)
		review := fixtureReceive(t, f.p.sent)
		if reviewer.q.Bot.Key != target.Key || review.Turn.PeerWorkID != link.TaskID || review.Quote == nil || !strings.HasPrefix(review.Quote.Text, "Settled during downtime.") {
			t.Fatalf("startup reconciliation did not wake peer review: %+v", review)
		}
		reviewer.reply <- app.PromptResult{FinalText: "Reconciled after downtime."}
		finishPeerPilotReply(t, f, exchange, pa.ExchangeCompleted, "Reconciled after downtime.")
	})
}

func TestMainPeerQueuedRequestSurvivesPlannedRestart(t *testing.T) {
	f, from, target := mainPeerFixture(t)
	first, err := f.send(t, target, "Keep target occupied.")
	if err != nil {
		t.Fatal(err)
	}
	active := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)

	sender, exchange, err := peerRequest(t, f, from, pa.BotMessageRequest{
		TargetBotID: target.Key.BotID, Text: "Wait in queue across restart.", IdempotencyKey: "queued-restart",
	})
	if err != nil || !exchange.MainConversation {
		t.Fatalf("peer admission failed: %+v, %v", exchange, err)
	}
	finishTurn(t, f, sender, from.Key, exchange.SourceTurnID)

	if err = f.h.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	saved, err := f.h.store.Exchange(t.Context(), from.Key, exchange.ID)
	if err != nil || saved.Outcome != pa.ExchangeQueued || saved.Delivery != "" {
		t.Fatalf("planned shutdown cancelled unstarted peer request: %+v, %v", saved, err)
	}

	f.setBroker(f.broker(t, f.rawBroker.Ledger.Dir))
	f.start(t)
	f.enable(t)
	f.h.StartBackgroundWork()

	resumed := fixtureReceive(t, f.p.sessions)
	resumedPrompt := fixtureReceive(t, f.p.sent)
	if resumedPrompt.Turn.ID != first.ResourceID || resumed.q.Binding.NativeSessionID != active.SessionID() {
		t.Fatalf("expected active person turn to resume first, got %+v", resumedPrompt.Turn)
	}
	resumed.reply <- app.PromptResult{FinalText: "Person finished."}

	peerSess := fixtureReceive(t, f.p.sessions)
	peerPrompt := fixtureReceive(t, f.p.sent)
	if peerSess.q.Bot.Key != target.Key || peerPrompt.Turn.ID != exchange.RequestTurnID || peerPrompt.Turn.Origin != pa.BotRequestOrigin {
		t.Fatalf("preserved queued peer request did not run after restart: %+v", peerPrompt.Turn)
	}
	peerSess.reply <- app.PromptResult{FinalText: "Answered after restart."}
	finishPeerPilotReply(t, f, exchange, pa.ExchangeCompleted, "Answered after restart.")
}

func TestPeerDispatchReviewFallsBackWhenLegacyExchangeSettledUnknown(t *testing.T) {
	f, from, target := mainPeerFixture(t)
	setWorkReview(t, f, target.Key, "on")
	recipient, exchange := beginPeerPilotWork(t, f, from, target)
	link, err := recipient.q.Tools.(peerWorkTools).Dispatch(t.Context(), "legacy-unknown-exchange", "Investigate",
		"Inspect the repo and report back.", []string{})
	if err != nil {
		t.Fatal(err)
	}
	waitHostChildOpening(t, f.rawBroker, link.TaskID)
	finishTurn(t, f, recipient, target.Key, exchange.RequestTurnID)
	requirePeerWorkAcknowledged(t, f, exchange, link.TaskID)

	// Simulate an already-settled legacy unknown exchange that never queued a
	// peer review turn: settling the broker session must fall back to ordinary
	// work review instead of silently swallowing the completion.
	if _, err = f.o.Database.ExecContext(t.Context(),
		`UPDATE project_assistant_exchanges SET working=0, outstanding=0, data=CAST(json_set(CAST(data AS TEXT),'$.outcome','unknown','$.detail','execution_effect_unknown:restart') AS BLOB) WHERE machine=? AND id=?`,
		target.Key.MachineID, exchange.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = f.rawBroker.Dispatch.Settle(t.Context(), link.TaskID, model.StateSuccess, "", &taskdir.Result{Status: "success", Summary: "Legacy session finished."}); err != nil {
		t.Fatal(err)
	}
	reviewer := fixtureReceive(t, f.p.sessions)
	review := fixtureReceive(t, f.p.sent)
	if reviewer.q.Bot.Key != target.Key || pa.WorkCompletionTask(review.Turn) != link.TaskID {
		t.Fatalf("expected ordinary work completion review fallback, got %+v", review.Turn)
	}
	finishTurn(t, f, reviewer, target.Key, review.Turn.ID)
	record, _, err := f.rawBroker.Ledger.Record(t.Context(), link.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	if !f.h.WorkReviewSettled(t.Context(), orchestrator.AssistantWorkSnapshotOf(record).Link, false) {
		t.Fatal("WorkReviewSettled remained false after fallback work review completed")
	}
}
