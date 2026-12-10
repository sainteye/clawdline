package projectassistanthost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func submitHostRoundReport(t *testing.T, broker *orchestrator.Broker, taskID, summary string, round int) {
	t.Helper()
	ctx := context.Background()
	dir := broker.Ledger.Resources.Tasks.Path(taskID)
	_, secret, err := taskdir.LoadCredential(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := broker.Ledger.Accept(ctx, taskID, secret); err != nil {
		t.Fatal(err)
	}
	draft, err := json.Marshal(map[string]any{
		"clawdline_protocol": brokerstate.Protocol,
		"task_id":            taskID,
		"status":             "success",
		"summary":            summary,
		"close":              map[string]any{"decision": "ready"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("report-%d.json.tmp", round)), draft, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := taskdir.FinishReport(dir, round); err != nil {
		t.Fatal(err)
	}
	if err := broker.CompleteReport(ctx, taskID, secret, round); err != nil {
		t.Fatal(err)
	}
}

// A Bot handling a main-chat peer supplement turn can dispatch, inspect via
// task_id and idempotency_key (both returning report body and live output),
// and message its own peer-origin work without hitting peer_work_origin.
// Another Bot in the exact same Project is denied read and message access.
func TestPeerSupplementDispatchReadableMessageableAndBotOnlyScoped(t *testing.T) {
	ctx := context.Background()
	f := newHostFixture(t)
	f.o.Limits.MaxBots = 6
	const observedTail = "Worker last output: supplement task finished checks."
	workerSess := session.Session{
		ID: "%80", Backend: session.BackendTmux, Assistant: session.AssistantCodex,
		ConversationID: "peer-supp-worker-conv", State: session.StateIdle,
	}
	f.rawBroker.Host.Live = func(context.Context) []session.Session { return []session.Session{workerSess} }
	f.rawBroker.Host.Sessions = brokerstate.SessionObserverPortFuncs{OnWorkSessionTail: func(session.Session) string { return observedTail }}
	f.rawBroker.Host.TerminalIO.(*brokerstate.TerminalPortFuncs).OnType = func(context.Context, string, string) error { return nil }
	f.start(t)
	f.enable(t)

	requester := f.create(t, "requester")
	dispatcher := f.create(t, "dispatcher")
	bystander := f.create(t, "bystander")
	setWorkReview(t, f, dispatcher.Key, "off")

	// Dispatcher handles peer requests in its main conversation (default).
	sender, exchange, err := peerRequest(t, f, requester, pa.BotMessageRequest{
		TargetBotID: dispatcher.Key.BotID, Text: "Initial request for dispatcher.", IdempotencyKey: "peer-init",
	})
	if err != nil {
		t.Fatal(err)
	}
	// Receive dispatcher's initial request turn and keep it open while requester sends a supplement.
	dispSess := fixtureReceive(t, f.p.sessions)
	initReq := fixtureReceive(t, f.p.sent)
	if dispSess.q.Bot.Key != dispatcher.Key || initReq.Turn.ID != exchange.RequestTurnID {
		t.Fatalf("unexpected initial peer turn: bot=%s turn=%+v", dispSess.q.Bot.Key.BotID, initReq.Turn)
	}
	// Send a supplement while the exchange is still open.
	supplement, err := sender.q.Tools.(peerWorkTools).MessageBot(ctx, pa.BotMessageRequest{
		TargetBotID: dispatcher.Key.BotID, ReplyToExchangeID: exchange.ID,
		Text: "Supplement: also dispatch a same-project check.", IdempotencyKey: "peer-supp",
	})
	if err != nil {
		t.Fatalf("supplement admission failed: %v", err)
	}
	finishTurn(t, f, sender, requester.Key, exchange.SourceTurnID)
	// Finish the initial request turn so the reply turn and queued supplement turn run next.
	dispSess.reply <- app.PromptResult{FinalText: "Initial handled."}
	var suppSess *fixtureSession
	var suppReq app.PromptRequest
	started := make(map[string]*fixtureSession, 2)
	for range 2 {
		s := fixtureReceive(t, f.p.sessions)
		started[s.q.Tools.(NativeWork).turnID] = s
	}
	for range 2 {
		p := fixtureReceive(t, f.p.sent)
		s := started[p.Turn.ID]
		if s == nil {
			t.Fatalf("prompt has no matching native fixture: %s", p.Turn.ID)
		}
		if p.Turn.ID == supplement.SupplementTurnID {
			suppSess, suppReq = s, p
		} else if s.q.Bot.Key == requester.Key && p.Turn.Origin == pa.BotReplyOrigin {
			finishTurn(t, f, s, requester.Key, p.Turn.ID)
		} else {
			t.Fatalf("unexpected Bot turn: %s %s", s.q.Bot.Key.BotID, p.Turn.ID)
		}
	}
	if suppSess == nil || !suppReq.Turn.ExchangeSupplement || suppReq.Turn.Origin != pa.BotRequestOrigin {
		t.Fatalf("expected supplement BotRequestOrigin turn, got %+v", suppReq.Turn)
	}

	autoClose := false
	dispCtx := pa.WithDispatchChoice(ctx, pa.DispatchChoice{AutoClose: &autoClose})
	dispTools := suppSess.q.Tools.(NativeWork)
	if suppSess.q.Bot.Key != dispatcher.Key || dispTools.turnID != suppReq.Turn.ID {
		t.Fatalf("supplement tools belong to %s turn %s, want %s turn %s",
			suppSess.q.Bot.Key.BotID, dispTools.turnID, dispatcher.Key.BotID, suppReq.Turn.ID)
	}
	link, err := dispTools.Dispatch(dispCtx, "supp-work-key", "Verify peer supplement dispatch", "Change only a.go.", []string{"a.go"})
	if err != nil {
		t.Fatalf("dispatch_work from peer supplement turn failed: %v", err)
	}
	waitHostChildOpening(t, f.rawBroker, link.TaskID)

	const reportSummary = "Peer supplement round 1 report body."
	submitHostRoundReport(t, f.rawBroker, link.TaskID, reportSummary, 1)

	// Dispatching Bot reads via both task_id and idempotency_key: both succeed and agree.
	view, err := dispTools.WorkStatusWithSession(ctx, link.TaskID)
	if err != nil {
		t.Fatalf("work_status(task_id) by dispatching Bot failed: %v", err)
	}
	receipt, err := dispTools.WorkReceipt(ctx, "supp-work-key")
	if err != nil {
		t.Fatalf("work_status(idempotency_key) by dispatching Bot failed: %v", err)
	}
	if receipt.State != app.WorkReceiptAccepted || receipt.TaskID != link.TaskID || receipt.Link == nil {
		t.Fatalf("unexpected receipt: %+v", receipt)
	}
	if view.State != pa.WorkAwaitingDispatcher || receipt.Link.State != pa.WorkAwaitingDispatcher {
		t.Fatalf("state mismatch: view=%s receipt=%s", view.State, receipt.Link.State)
	}
	if !strings.Contains(view.Report, reportSummary) || receipt.Report != view.Report {
		t.Fatalf("report mismatch: view=%q receipt=%q", view.Report, receipt.Report)
	}
	if view.Session == nil || !strings.Contains(view.Session.LastOutput, observedTail) ||
		receipt.Session == nil || receipt.Session.LastOutput != view.Session.LastOutput {
		t.Fatalf("session.last_output mismatch: view=%+v receipt=%+v", view.Session, receipt.Session)
	}

	// Dispatching Bot can message its own awaiting_dispatcher peer-origin work without peer_work_origin.
	msgRec, err := dispTools.MessageWork(ctx, link.TaskID, "Please double-check one detail.", "supp-msg-1")
	if err != nil || msgRec.Stage != pa.WorkMessageDelivered {
		t.Fatalf("message_work by dispatching Bot failed: %+v %v", msgRec, err)
	}
	finishTurn(t, f, suppSess, dispatcher.Key, suppReq.Turn.ID)

	// Another Bot in the same Project must be denied on both tools.
	byReceipt, err := f.send(t, bystander, "check bystander scope")
	if err != nil {
		t.Fatal(err)
	}
	bySess := fixtureReceive(t, f.p.sessions)
	byPrompt := fixtureReceive(t, f.p.sent)
	byTools := bySess.q.Tools.(NativeWork)
	if bySess.q.Bot.Key != bystander.Key || byPrompt.Turn.ID != byReceipt.ResourceID || byTools.turnID != byReceipt.ResourceID {
		t.Fatalf("bystander tools belong to %s turn %s, want %s turn %s",
			bySess.q.Bot.Key.BotID, byTools.turnID, bystander.Key.BotID, byReceipt.ResourceID)
	}
	var refused *pa.Failure
	if _, err := byTools.WorkStatusWithSession(ctx, link.TaskID); !errors.As(err, &refused) || refused.Code != pa.ScopeDenied || refused.Field != "work_owner" {
		t.Fatalf("same-project bystander read peer-origin work: %v", err)
	}
	if _, err := byTools.MessageWork(ctx, link.TaskID, "Intruding message.", "intrude-1"); !errors.As(err, &refused) || refused.Code != pa.ScopeDenied || refused.Field != "work_owner" {
		t.Fatalf("same-project bystander messaged peer-origin work: %v", err)
	}

	// Simulate a pre-fix legacy main-chat peer dispatch record (peer_origin absent on broker row):
	// durable turn provenance must STILL deny the same-Project bystander while allowing the dispatcher.
	if _, err := f.o.Database.ExecContext(ctx, `UPDATE broker_tasks SET record=json_remove(record,'$.assistant_owner.peer_origin') WHERE id=?`, link.TaskID); err != nil {
		t.Fatal(err)
	}
	if _, err := byTools.WorkStatusWithSession(ctx, link.TaskID); !errors.As(err, &refused) || refused.Code != pa.ScopeDenied || refused.Field != "work_owner" {
		t.Fatalf("same-project bystander read legacy peer-origin work: %v", err)
	}
	if _, err := byTools.MessageWork(ctx, link.TaskID, "Legacy intrude.", "intrude-2"); !errors.As(err, &refused) || refused.Code != pa.ScopeDenied || refused.Field != "work_owner" {
		t.Fatalf("same-project bystander messaged legacy peer-origin work: %v", err)
	}
	finishTurn(t, f, bySess, bystander.Key, byReceipt.ResourceID)

	// Dispatcher still reads its legacy peer-origin work cleanly in a later turn.
	laterReceipt, err := f.send(t, dispatcher, "check legacy peer task")
	if err != nil {
		t.Fatal(err)
	}
	dispLater := fixtureReceive(t, f.p.sessions)
	laterPrompt := fixtureReceive(t, f.p.sent)
	laterTools := dispLater.q.Tools.(NativeWork)
	if dispLater.q.Bot.Key != dispatcher.Key || laterPrompt.Turn.ID != laterReceipt.ResourceID || laterTools.turnID != laterReceipt.ResourceID {
		t.Fatalf("dispatcher tools belong to %s turn %s, want %s turn %s",
			dispLater.q.Bot.Key.BotID, laterTools.turnID, dispatcher.Key.BotID, laterReceipt.ResourceID)
	}
	if got, err := laterTools.WorkStatusWithSession(ctx, link.TaskID); err != nil || got.TaskID != link.TaskID {
		t.Fatalf("dispatching Bot could not read legacy peer-origin work: %+v %v", got, err)
	}
	dispLater.reply <- app.PromptResult{FinalText: "Still readable by dispatcher."}
}

// ReconcileAffectedWork makes already-affected tasks (missing WorkLink and
// previously refused pa_scope_denied outbox rows) readable by their dispatcher
// and delivers each pending review turn exactly once, while never waking a
// review turn for a Bot-cancelled task.
func TestReconcileAffectedWorkRestoresProjectionAndDeliversReviewOnce(t *testing.T) {
	ctx := context.Background()
	f := newHostFixture(t)
	f.o.Limits.MaxBots = 4
	const observedTail = "Reconciled worker terminal tail."
	workerSess := session.Session{
		ID: "%80", Backend: session.BackendTmux, Assistant: session.AssistantCodex,
		ConversationID: "reconcile-worker-conv", State: session.StateIdle,
	}
	f.rawBroker.Host.Live = func(context.Context) []session.Session { return []session.Session{workerSess} }
	f.rawBroker.Host.Sessions = brokerstate.SessionObserverPortFuncs{OnWorkSessionTail: func(session.Session) string { return observedTail }}
	f.rawBroker.Host.TerminalIO.(*brokerstate.TerminalPortFuncs).OnType = func(context.Context, string, string) error { return nil }
	f.start(t)
	f.enable(t)

	bot := f.create(t, "reconciler")
	if _, err := f.send(t, bot, "dispatch affected work"); err != nil {
		t.Fatal(err)
	}
	sess := fixtureReceive(t, f.p.sessions)
	origin := fixtureReceive(t, f.p.sent)
	tools := sess.q.Tools.(NativeWork)

	autoClose := false
	dispCtx := pa.WithDispatchChoice(ctx, pa.DispatchChoice{AutoClose: &autoClose})
	linkA, err := tools.Dispatch(dispCtx, "affected-report-1", "Affected reported task", "Change only a.go.", []string{"a.go"})
	if err != nil {
		t.Fatalf("dispatch task A: %v", err)
	}
	waitHostChildOpening(t, f.rawBroker, linkA.TaskID)

	linkB, err := tools.Dispatch(dispCtx, "affected-cancelled-1", "Affected cancelled task", "Change only a.go.", []string{"a.go"})
	if err != nil {
		t.Fatalf("dispatch task B: %v", err)
	}
	waitHostChildOpening(t, f.rawBroker, linkB.TaskID)

	// Hold outbox completion to simulate pre-fix pa_scope_denied refusal, then finish origin turn.
	origBridge := f.rawBroker.Bots.CurrentAssistantBridge()
	over := cloneAssistantBridge(origBridge)
	over.OnWorkCompleted = func(context.Context, botsvc.AssistantWorkSnapshot) error {
		return &pa.Failure{Code: pa.ScopeDenied, Field: "work_snapshot"}
	}
	f.rawBroker.Bots.SetAssistantBridge(over)
	const reportSummary = "Reconciled round 1 summary for affected task A."
	submitHostRoundReport(t, f.rawBroker, linkA.TaskID, reportSummary, 1)

	if _, err := tools.CancelWork(ctx, linkB.TaskID, "No longer needed.", "cancel-b-1"); err != nil {
		t.Fatalf("cancel task B: %v", err)
	}
	sess.reply <- app.PromptResult{FinalText: "Dispatched."}
	fixtureEventually(t, func() bool {
		turn, err := f.h.store.Turn(ctx, bot.Key, origin.Turn.ID)
		return err == nil && turn.State == pa.TurnSucceeded
	})

	// Restore real completion sink and wipe the projected WorkLinks to simulate work_not_persisted on disk.
	f.rawBroker.Bots.SetAssistantBridge(origBridge)
	if _, err := f.o.Database.ExecContext(ctx, `DELETE FROM project_assistant_bot_facts WHERE machine=? AND bot=? AND collection='WorkLinks'`, bot.Key.MachineID, bot.Key.BotID); err != nil {
		t.Fatal(err)
	}
	// Ensure the outbox row for task A reflects the pre-fix pa_scope_denied failure.
	if _, err := f.o.Database.ExecContext(ctx, `UPDATE outbox SET state='failed', outcome='pa_scope_denied' WHERE kind=? AND subject=?`, botsvc.EffectAssistantWorkCompleted, linkA.TaskID); err != nil {
		t.Fatal(err)
	}

	// Run reconciliation twice: task A and task B become readable, task A gets exactly one review turn, task B gets zero.
	f.h.ReconcileAffectedWork(ctx)
	reviewSess := fixtureReceive(t, f.p.sessions)
	review := fixtureReceive(t, f.p.sent)
	if pa.WorkCompletionTask(review.Turn) != linkA.TaskID {
		t.Fatalf("unexpected reconciled review turn: %+v", review.Turn)
	}
	if review.Quote == nil || !strings.Contains(review.Quote.Text, reportSummary) {
		t.Fatalf("reconciled review turn missing report quote: %+v", review.Quote)
	}
	reviewSess.reply <- app.PromptResult{FinalText: "Reviewed reconciled task A."}
	fixtureEventually(t, func() bool {
		turn, err := f.h.store.Turn(ctx, bot.Key, review.Turn.ID)
		return err == nil && turn.State == pa.TurnSucceeded
	})

	// Second reconciliation pass must be strictly idempotent (no second review turn).
	f.h.ReconcileAffectedWork(ctx)
	export, err := f.h.store.Export(ctx, bot.Key)
	if err != nil {
		t.Fatal(err)
	}
	links := map[string]pa.WorkLink{}
	for _, wl := range export.WorkLinks {
		links[wl.TaskID] = wl
	}
	if links[linkA.TaskID].State != pa.WorkAwaitingDispatcher || links[linkA.TaskID].ReportRound != 1 {
		t.Fatalf("task A WorkLink not reconciled: %+v", links[linkA.TaskID])
	}
	if links[linkB.TaskID].State != pa.WorkFailed {
		t.Fatalf("task B WorkLink not reconciled: %+v", links[linkB.TaskID])
	}
	reviewCountA, reviewCountB := 0, 0
	for _, turn := range export.Turns {
		switch pa.WorkCompletionTask(turn) {
		case linkA.TaskID:
			reviewCountA++
		case linkB.TaskID:
			reviewCountB++
		}
	}
	if reviewCountA != 1 || reviewCountB != 0 {
		t.Fatalf("reconciled review turn counts: A=%d (want 1), B=%d (want 0)", reviewCountA, reviewCountB)
	}

	// After reconciliation completes, AffectedBotWorkRepairs must return 0 rows
	// so already-reconciled tasks (including awaiting_dispatcher with historical
	// failed pa_scope_denied outbox rows) are NOT re-read on every startup.
	remaining, err := workRepairStore(f.h).AffectedBotWorkRepairs(ctx, bot.Key.MachineID, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(remaining) != 0 {
		t.Fatalf("expected 0 remaining repair candidates after reconciliation, got %v", remaining)
	}

	// Simulate a terminal task with a complete WorkLink whose result message is
	// missing AND whose round-1 outbox was marked work_report_superseded:
	// first test missing-result-message repair (with review receipt intact -> no
	// duplicate review turn), then test superseded terminal review delivery once.
	if _, err := f.rawBroker.Dispatch.Settle(ctx, linkA.TaskID, model.StateTimeout, "Review window elapsed.", nil); err != nil {
		t.Fatal(err)
	}
	termSnap := orchestrator.AssistantWorkSnapshotOf(mustBrokerRecord(t, f.rawBroker, linkA.TaskID))
	endMsgID := termSnap.Link.ResultMessageID
	if endMsgID == "" {
		t.Fatal("expected terminal ResultMessageID")
	}
	if err := f.h.bridge.Sync(ctx, termSnap); err != nil {
		t.Fatal(err)
	}
	// Rename only the unquoted terminal result message so WorkLink still points
	// to endMsgID while Messages lacks it (preserving contiguous message seqs).
	if _, err := f.o.Database.ExecContext(ctx, `UPDATE project_assistant_bot_facts SET member='work-result-placeholder', data=json_set(CAST(data AS TEXT),'$.id','work-result-placeholder') WHERE machine=? AND bot=? AND collection='Messages' AND member=?`, bot.Key.MachineID, bot.Key.BotID, endMsgID); err != nil {
		t.Fatal(err)
	}
	missingMsg, err := workRepairStore(f.h).AffectedBotWorkRepairs(ctx, bot.Key.MachineID, "")
	if err != nil || len(missingMsg) != 1 || missingMsg[0] != linkA.TaskID {
		t.Fatalf("expected missing-result-message candidate [%s], got %v %v", linkA.TaskID, missingMsg, err)
	}
	f.h.ReconcileAffectedWork(ctx)
	export, err = f.h.store.Export(ctx, bot.Key)
	if err != nil {
		t.Fatal(err)
	}
	restoredMsg, turnsAfter := false, 0
	for _, m := range export.Messages {
		if m.ID == endMsgID && strings.Contains(m.Text, "Review window elapsed.") {
			restoredMsg = true
		}
	}
	for _, turn := range export.Turns {
		if pa.WorkCompletionTask(turn) == linkA.TaskID {
			turnsAfter++
		}
	}
	if !restoredMsg || turnsAfter != 1 {
		t.Fatalf("missing result message repair failed: restored=%v reviewTurns=%d", restoredMsg, turnsAfter)
	}

	// Now remove the review receipt and mark the outbox work_report_superseded:
	// AffectedBotWorkRepairs must still select the complete terminal task and
	// deliver its pending review turn once (even when ResultMessageID differs
	// from the original round-1 message ID).
	if _, err := f.o.Database.ExecContext(ctx, `DELETE FROM project_assistant_receipts WHERE machine=? AND bot=? AND command_key LIKE ?`, bot.Key.MachineID, bot.Key.BotID, pa.WorkCompletionPrefix+linkA.TaskID+"%"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.o.Database.ExecContext(ctx, `UPDATE outbox SET state='done', outcome='work_report_superseded' WHERE kind=? AND subject=?`, botsvc.EffectAssistantWorkCompleted, linkA.TaskID); err != nil {
		t.Fatal(err)
	}
	superseded, err := workRepairStore(f.h).AffectedBotWorkRepairs(ctx, bot.Key.MachineID, "")
	if err != nil || len(superseded) != 1 || superseded[0] != linkA.TaskID {
		t.Fatalf("expected superseded terminal candidate [%s], got %v %v", linkA.TaskID, superseded, err)
	}
	f.h.ReconcileAffectedWork(ctx)
	lateSess := fixtureReceive(t, f.p.sessions)
	lateReview := fixtureReceive(t, f.p.sent)
	if pa.WorkCompletionTask(lateReview.Turn) != linkA.TaskID {
		t.Fatalf("unexpected superseded terminal review turn: %+v", lateReview.Turn)
	}
	lateSess.reply <- app.PromptResult{FinalText: "Reviewed terminal task."}
	fixtureEventually(t, func() bool {
		turn, err := f.h.store.Turn(ctx, bot.Key, lateReview.Turn.ID)
		return err == nil && turn.State == pa.TurnSucceeded
	})
	if finalRemaining, err := workRepairStore(f.h).AffectedBotWorkRepairs(ctx, bot.Key.MachineID, ""); err != nil || len(finalRemaining) != 0 {
		t.Fatalf("expected 0 candidates after terminal review reconciliation, got %v %v", finalRemaining, err)
	}
}

func TestReconcileAffectedWorkSkipsForgottenOrRevokedHistoricalTasks(t *testing.T) {
	ctx := context.Background()
	f := newHostFixture(t)
	f.o.Limits.MaxBots = 4
	f.start(t)
	f.enable(t)
	bot := f.create(t, "hist-reconciler")

	if _, err := f.send(t, bot, "Dispatch historical tasks."); err != nil {
		t.Fatal(err)
	}
	sess := fixtureReceive(t, f.p.sessions)
	origin := fixtureReceive(t, f.p.sent)
	tools := sess.q.Tools.(NativeWork)

	revokedLink, err := tools.Dispatch(ctx, "hist-revoked-1", "Historical revoked task", "Change a.go.", []string{"a.go"})
	if err != nil {
		t.Fatalf("dispatch revoked task: %v", err)
	}
	waitHostChildOpening(t, f.rawBroker, revokedLink.TaskID)

	forgottenLink, err := tools.Dispatch(ctx, "hist-forgotten-1", "Historical forgotten task", "Read only.", []string{})
	if err != nil {
		t.Fatalf("dispatch forgotten task: %v", err)
	}
	waitHostChildOpening(t, f.rawBroker, forgottenLink.TaskID)

	origBridge := f.rawBroker.Bots.CurrentAssistantBridge()
	over := cloneAssistantBridge(origBridge)
	over.OnWorkCompleted = func(context.Context, botsvc.AssistantWorkSnapshot) error {
		return &pa.Failure{Code: pa.Revoked, Field: "binding"}
	}
	f.rawBroker.Bots.SetAssistantBridge(over)
	if _, err := f.rawBroker.Dispatch.Settle(ctx, revokedLink.TaskID, model.StateSuccess, "Finished earlier.", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.rawBroker.Dispatch.Settle(ctx, forgottenLink.TaskID, model.StateSuccess, "Finished before forget.", nil); err != nil {
		t.Fatal(err)
	}
	sess.reply <- app.PromptResult{FinalText: "Dispatched."}
	fixtureEventually(t, func() bool {
		turn, err := f.h.store.Turn(ctx, bot.Key, origin.Turn.ID)
		return err == nil && turn.State == pa.TurnSucceeded
	})
	f.rawBroker.Bots.SetAssistantBridge(origBridge)

	// Sync terminal WorkLinks so both tasks are projected, then remove any
	// completion receipts so only outbox/memory rules decide repair eligibility.
	for _, tid := range []string{revokedLink.TaskID, forgottenLink.TaskID} {
		snap := orchestrator.AssistantWorkSnapshotOf(mustBrokerRecord(t, f.rawBroker, tid))
		if err := f.h.bridge.Sync(ctx, snap); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.o.Database.ExecContext(ctx, `DELETE FROM project_assistant_receipts WHERE machine=? AND bot=? AND command_key LIKE ?`, bot.Key.MachineID, bot.Key.BotID, pa.WorkCompletionPrefix+"%"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.o.Database.ExecContext(ctx, `UPDATE outbox SET state='failed', outcome=? WHERE kind=? AND subject=?`, string(pa.Revoked), botsvc.EffectAssistantWorkCompleted, revokedLink.TaskID); err != nil {
		t.Fatal(err)
	}

	// Case 1: pa_revoked outbox row must not be selected for review repair.
	candidates, err := workRepairStore(f.h).AffectedBotWorkRepairs(ctx, bot.Key.MachineID, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range candidates {
		if id == revokedLink.TaskID {
			t.Fatalf("revoked historical task %s should not be selected for repair: %v", revokedLink.TaskID, candidates)
		}
	}

	// Case 2: advance forgotten_through past the originating turn so both tasks
	// have stale origins, and wipe outbox for forgottenLink (simulating pre-outbox
	// historical tasks). Neither task should be selected or emit work_review_held.
	if _, err := f.o.Database.ExecContext(ctx, `DELETE FROM outbox WHERE kind=? AND subject=?`, botsvc.EffectAssistantWorkCompleted, forgottenLink.TaskID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.o.Database.ExecContext(ctx, `UPDATE project_assistant_bots SET data=json_set(CAST(data AS TEXT),'$.Memory.revision',999,'$.Memory.forgotten_through',999) WHERE machine=? AND bot=?`, bot.Key.MachineID, bot.Key.BotID); err != nil {
		t.Fatal(err)
	}
	candidates, err = workRepairStore(f.h).AffectedBotWorkRepairs(ctx, bot.Key.MachineID, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 0 {
		t.Fatalf("expected 0 repair candidates after origin turn was forgotten, got %v", candidates)
	}

	// Case 3: even if forgottenLink's WorkLink projection is missing (triggering
	// projection repair), ReconcileAffectedWork must restore the WorkLink without
	// posting a work-completion-refused notice at the bottom of the chat.
	if _, err := f.o.Database.ExecContext(ctx, `DELETE FROM project_assistant_bot_facts WHERE machine=? AND bot=? AND collection='WorkLinks' AND member=?`, bot.Key.MachineID, bot.Key.BotID, forgottenLink.TaskID); err != nil {
		t.Fatal(err)
	}
	f.h.ReconcileAffectedWork(ctx)
	export, err := f.h.store.Export(ctx, bot.Key)
	if err != nil {
		t.Fatal(err)
	}
	foundLink := false
	for _, wl := range export.WorkLinks {
		if wl.TaskID == forgottenLink.TaskID && wl.State == pa.WorkCompleted {
			foundLink = true
		}
	}
	if !foundLink {
		t.Fatalf("expected forgotten task WorkLink to be restored, got %+v", export.WorkLinks)
	}
	for _, m := range export.Messages {
		if m.Notice != nil && m.Notice.Key == pa.NoticeWorkReviewHeld {
			t.Fatalf("reconciliation must not emit work_review_held for stale historical task: %+v", m)
		}
	}
	if remaining, err := workRepairStore(f.h).AffectedBotWorkRepairs(ctx, bot.Key.MachineID, ""); err != nil || len(remaining) != 0 {
		t.Fatalf("expected 0 remaining repair candidates after quiet stale reconciliation, got %v %v", remaining, err)
	}
}

func mustBrokerRecord(t *testing.T, b *orchestrator.Broker, id string) brokerstate.Record {
	t.Helper()
	r, _, err := b.Ledger.Record(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return r
}
