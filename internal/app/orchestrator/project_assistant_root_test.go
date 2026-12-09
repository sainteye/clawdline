package orchestrator

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/proposalstore"
	"github.com/sainteye/clawdline/internal/domain/ledger"

	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/contract"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	domainreceipt "github.com/sainteye/clawdline/internal/domain/receipt"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func assistantRootFixture(t *testing.T) (*Broker, context.Context, pa.WorkRequest, *int) {
	t.Helper()
	b, ctx, _, q, _ := assistantBrokerFixture(t)
	typed := 0
	termIO(b).OnType = func(context.Context, string, string) error { typed++; return nil }
	q.Title = "Integrate the reviewed branches"
	q.Brief = "Merge the reviewed branches into main and push."
	q.Claims = []string{}
	q.Choice.Mode = pa.DispatchModeRoot
	return b, ctx, q, &typed
}

// A Bot's Root is an ordinary Root Assignment: opened once across a retry,
// recorded with the Bot that opened it, and briefed with nothing that makes
// it anybody's child.
func TestBotOpensARootOnceAcrossARetry(t *testing.T) {
	b, ctx, q, typed := assistantRootFixture(t)
	first, replayed, err := b.DispatchAssistantRoot(ctx, q)
	if err != nil || replayed {
		t.Fatalf("first open = %+v replayed=%v err=%v", first, replayed, err)
	}
	again, replayed, err := b.DispatchAssistantRoot(ctx, q)
	if err != nil || !replayed || again.ID != first.ID {
		t.Fatalf("retry = %s replayed=%v err=%v, want %s replayed", again.ID, replayed, err, first.ID)
	}
	if *typed != 1 {
		t.Fatalf("briefing typed %d times, want once", *typed)
	}
	rows, _, err := b.Ledger.Records(ctx)
	if err != nil || len(rows) != 0 {
		t.Fatalf("a Root created child task records: %v %+v", err, rows)
	}
	if first.Ownership != "independent_root" || first.BotOwner == nil || first.BotOwner.Fence != q.Actor.Fence || first.BotOwner.TurnID != "turn" || first.BotOwner.Command != q.Command {
		t.Fatalf("owner record = %+v %+v", first.Ownership, first.BotOwner)
	}
	brief, err := os.ReadFile(first.BriefPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"OPENED BY A BOT", "not anybody's child", "clawdline session report", "--close ready", q.Brief} {
		if !strings.Contains(string(brief), want) {
			t.Errorf("brief lacks %q:\n%s", want, brief)
		}
	}
	for _, child := range []string{"result.json", "Do not push", "task accept"} {
		if strings.Contains(string(brief), child) {
			t.Errorf("brief carries the child restriction %q", child)
		}
	}
	// The same key with different content is a conflict, never a second Root.
	changed := q
	changed.Brief = "Something else entirely."
	if _, _, err := b.DispatchAssistantRoot(ctx, changed); pa.Code(err) != pa.IdempotencyConflict {
		t.Fatalf("changed content = %v, want idempotency conflict", err)
	}
}

func TestBotRootRefusesCompletionTurnsAndPlainDispatchRefusesRootMode(t *testing.T) {
	b, ctx, q, typed := assistantRootFixture(t)
	withTurn := q
	withTurn.ContinueOnCompletion = true
	testBridge(b).OnWorkCompleted = func(context.Context, botsvc.AssistantWorkSnapshot) error { return nil }
	if _, _, err := b.DispatchAssistantRoot(ctx, withTurn); pa.Code(err) != pa.ScopeDenied {
		t.Fatalf("Root with a completion turn = %v, want scope denied", err)
	}
	if _, err := b.DispatchAssistant(ctx, q); pa.Code(err) != pa.Invalid {
		t.Fatalf("child door with mode root = %v, want invalid", err)
	}
	plain := q
	plain.Choice.Mode = ""
	if _, _, err := b.DispatchAssistantRoot(ctx, plain); pa.Code(err) != pa.Invalid {
		t.Fatalf("Root door without mode root = %v, want invalid", err)
	}
	if *typed != 0 {
		t.Fatalf("a refused request typed %d times", *typed)
	}
}

// The Root's first delivery report tells the opening Bot once; a second
// report, and a recovery pass, do not tell it again.
func TestBotIsToldOnceWhenItsRootReportsDelivery(t *testing.T) {
	b, ctx, q, _ := assistantRootFixture(t)
	now := time.Now().UTC()
	b.Ledger.Clock = func() time.Time { return now }
	var told []botsvc.AssistantRootDelivery
	testBridge(b).OnRootDelivered = func(_ context.Context, d botsvc.AssistantRootDelivery) error {
		told = append(told, d)
		return nil
	}
	a, _, err := b.DispatchAssistantRoot(ctx, q)
	if err != nil || a.Executor == nil {
		t.Fatalf("open = %+v %v", a, err)
	}
	row := session.Session{ID: a.Executor.TerminalID, Assistant: session.AssistantCodex, ConversationID: rootConversation,
		State: session.StateIdle, Evidence: session.EvidenceRegistry,
		Observation: session.Observation{ObservedAt: now, Freshness: session.FreshnessCurrent}}
	b.Host.Live = func(context.Context) []session.Session { return []session.Session{row} }
	for _, summary := range []string{"Merged and pushed.", "Pushed again."} {
		if _, err := b.ReportSessionDelivery(ctx, a.Executor.TerminalID, summary); err != nil {
			t.Fatal(err)
		}
		now = now.Add(10 * time.Minute)
		b.RecoverEffects(ctx)
	}
	b.RecoverEffects(ctx)
	if len(told) != 1 {
		t.Fatalf("Bot told %d times, want once: %+v", len(told), told)
	}
	d := told[0]
	if d.AssignmentID != a.ID || d.Summary != "Merged and pushed." || d.Owner.Fence != q.Actor.Fence || d.Title != q.Title {
		t.Fatalf("delivery = %+v", d)
	}
	stored, err := b.Coordination.RootAssignmentByID(ctx, a.ID)
	if err != nil || stored.BotOwner == nil || stored.BotOwner.DeliveredAt == 0 {
		t.Fatalf("delivery receipt = %+v %v", stored.BotOwner, err)
	}
	link := botsvc.AssistantRootLink(stored)
	if link.ID != a.ID || link.Fence != q.Actor.Fence || link.TurnID != "turn" || link.WorkerTerminal != a.Executor.TerminalID {
		t.Fatalf("link = %+v", link)
	}
}

func TestBotRootRecordsAppearanceWithoutBreakingRetryDigest(t *testing.T) {
	b, ctx, c, q, _ := assistantBrokerFixture(t)
	typed := 0
	termIO(b).OnType = func(context.Context, string, string) error { typed++; return nil }
	q.Title = "Clean finished task caches"
	q.Brief = "Remove stale build caches."
	q.Claims = []string{}
	q.Choice.Mode = pa.DispatchModeRoot
	initial := pa.Appearance{Shape: pa.Hex, Color: "#75c6a5"}
	c.BotName = "Test dispatcher"
	c.BotAppearance = initial

	first, replayed, err := b.DispatchAssistantRoot(ctx, q)
	if err != nil || replayed {
		t.Fatalf("first open = %+v replayed=%v err=%v", first, replayed, err)
	}
	if first.BotOwner == nil || first.BotOwner.BotAppearance != initial {
		t.Fatalf("recorded appearance = %+v, want %+v", first.BotOwner, initial)
	}
	c.BotAppearance = pa.Appearance{Shape: pa.Wedge, Color: "#7eafff"}
	again, replayed, err := b.DispatchAssistantRoot(ctx, q)
	if err != nil || !replayed || again.ID != first.ID || again.BotOwner == nil || again.BotOwner.BotAppearance != initial {
		t.Fatalf("retry after appearance change = %+v replayed=%v err=%v, want replay of %s with %+v", again, replayed, err, first.ID, initial)
	}
	if typed != 1 {
		t.Fatalf("briefing typed %d times, want once", typed)
	}
}

func TestBotIsToldWhenItsRootClosesWithoutDeliveryReport(t *testing.T) {
	b, ctx, q, _ := assistantRootFixture(t)
	now := time.Now().UTC().Truncate(time.Second)
	b.Ledger.Clock = func() time.Time { return now }
	var closed []botsvc.AssistantRootClosure
	testBridge(b).OnRootClosed = func(_ context.Context, c botsvc.AssistantRootClosure) error {
		closed = append(closed, c)
		return nil
	}
	a, _, err := b.DispatchAssistantRoot(ctx, q)
	if err != nil || a.Executor == nil {
		t.Fatalf("open = %+v %v", a, err)
	}
	now = now.Add(5 * time.Minute)
	sess := session.Session{ID: a.Executor.TerminalID, Backend: session.Backend(a.Executor.Backend),
		Assistant: session.Assistant(a.Assistant), ConversationID: rootConversation}
	if err := b.Beat.RecordRootClosure(ctx, a.ID, sess, "close", false); err != nil {
		t.Fatal(err)
	}
	b.RecoverEffects(ctx)
	b.RecoverEffects(ctx)
	if len(closed) != 1 {
		t.Fatalf("Bot closure notified %d times, want once: %+v", len(closed), closed)
	}
	if closed[0].AssignmentID != a.ID || closed[0].TerminalID != a.Executor.TerminalID || !closed[0].Safe || closed[0].Forced || !closed[0].ClosedAt.Equal(now) {
		t.Fatalf("closure notice = %+v", closed[0])
	}
	stored, err := b.Coordination.RootAssignmentByID(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	link := botsvc.AssistantRootLink(stored)
	if link.State != pa.WorkUnknown || !link.FinishedAt.Equal(now) {
		t.Fatalf("closed Root link = %+v, want unknown finished at %v", link, now)
	}
}

func TestBotDeliveredRootDoesNotSendClosureAfterDelivery(t *testing.T) {
	b, ctx, q, _ := assistantRootFixture(t)
	now := time.Now().UTC().Truncate(time.Second)
	b.Ledger.Clock = func() time.Time { return now }
	testBridge(b).OnRootDelivered = func(context.Context, botsvc.AssistantRootDelivery) error { return nil }
	var closed []botsvc.AssistantRootClosure
	testBridge(b).OnRootClosed = func(_ context.Context, c botsvc.AssistantRootClosure) error {
		closed = append(closed, c)
		return nil
	}
	a, _, err := b.DispatchAssistantRoot(ctx, q)
	if err != nil || a.Executor == nil {
		t.Fatalf("open = %+v %v", a, err)
	}
	row := session.Session{ID: a.Executor.TerminalID, Backend: session.Backend(a.Executor.Backend),
		Assistant: session.Assistant(a.Assistant), ConversationID: rootConversation,
		State: session.StateIdle, Evidence: session.EvidenceRegistry,
		Observation: session.Observation{ObservedAt: now, Freshness: session.FreshnessCurrent}}
	b.Host.Live = func(context.Context) []session.Session { return []session.Session{row} }
	if _, err := b.ReportSessionDelivery(ctx, a.Executor.TerminalID, "Done."); err != nil {
		t.Fatal(err)
	}
	now = now.Add(10 * time.Minute)
	b.RecoverEffects(ctx)
	if err := b.Beat.RecordRootClosure(ctx, a.ID, row, "close", false); err != nil {
		t.Fatal(err)
	}
	b.RecoverEffects(ctx)
	if len(closed) != 0 {
		t.Fatalf("delivered Root sent closure notice: %+v", closed)
	}
	stored, err := b.Coordination.RootAssignmentByID(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	link := botsvc.AssistantRootLink(stored)
	if link.State != pa.WorkCompleted || link.ResultMessageID != "work-result-"+a.ID || link.FinishedAt.IsZero() {
		t.Fatalf("delivered then closed link = %+v, want completed with result id and finished_at", link)
	}
}

func TestBotRootAwaitingDialogFailureNotifiesBotImmediately(t *testing.T) {
	b, ctx, q, _ := assistantRootFixture(t)
	termIO(b).OnScreen = func(context.Context, string) (string, bool) {
		return screen(t, "codex-update"), true
	}
	var closed []botsvc.AssistantRootClosure
	testBridge(b).OnRootClosed = func(_ context.Context, c botsvc.AssistantRootClosure) error {
		closed = append(closed, c)
		return nil
	}
	a, _, err := b.DispatchAssistantRoot(ctx, q)
	if err != nil || a.State != model.AssignmentAwaitingDialog || a.Executor == nil {
		t.Fatalf("open awaiting dialog = %+v %v", a, err)
	}
	if link := botsvc.AssistantRootLink(a); link.State != pa.WorkWaitingForPerson {
		t.Fatalf("awaiting dialog link = %+v, want waiting_for_person", link)
	}
	// The terminal disappears with a complete reading -> b.Pass fails it and fires AssistantRootClosed immediately.
	b.Beat.Reading = func(context.Context) session.Inventory {
		return session.Inventory{
			Sessions: []session.Session{{ID: "%1", Backend: session.BackendTmux, Assistant: session.AssistantClaude}},
			Complete: true,
			Sources:  map[string]bool{a.Executor.Backend: true},
		}
	}
	b.Beat.Pass(ctx)
	out, err := b.Coordination.RootAssignmentByID(ctx, a.ID)
	if err != nil || out.State != model.AssignmentFailed {
		t.Fatalf("after Pass = %+v %v, want failed", out, err)
	}
	if len(closed) != 1 || closed[0].AssignmentID != a.ID {
		t.Fatalf("closure notifications = %+v, want 1 for %s", closed, a.ID)
	}
	if link := botsvc.AssistantRootLink(out); link.State != pa.WorkFailed || link.FailureReason != rootDialogClosedFailure {
		t.Fatalf("failed dialog link = %+v, want failed with reason %q", link, rootDialogClosedFailure)
	}
}

func TestBotRootReceiptAndSettlementSurviveCancellationAfterAdmission(t *testing.T) {
	b, ctx, q, typed := assistantRootFixture(t)
	execution, end := context.WithCancel(ctx)
	defer end()
	ops := []pa.ActorOperation{pa.DispatchWork, pa.ReadWork}
	issue := func(lifetime context.Context) pa.AssistantExecutionActor {
		t.Helper()
		actor, err := b.Bots.AssistantAuthority.IssueForTurn(ctx, q.Actor.Fence, ops, q.TurnID, lifetime)
		if err != nil {
			t.Fatal(err)
		}
		return actor
	}
	q.Actor = issue(execution)
	var acceptedID string
	b.Ledger.Outbox.EffectFault = func(point string, e ledger.Effect) {
		if point == "root_assignment.accepted" && acceptedID == "" {
			acceptedID = e.Subject
			end()
		}
	}
	_, _, firstErr := b.DispatchAssistantRoot(ctx, q)
	second, finish := context.WithCancel(ctx)
	defer finish()
	q.Actor = issue(second)
	again, replayed, err := b.DispatchAssistantRoot(ctx, q)
	if err != nil || !replayed || again.ID != acceptedID {
		t.Fatalf("same key did not replay the accepted root: first error=%v id=%q replayed=%v err=%v; accepted %q",
			firstErr, again.ID, replayed, err, acceptedID)
	}
	all, err := b.Coordination.RootAssignments(ctx)
	if err != nil || len(all) != 1 || again.State == model.AssignmentAccepted || *typed > 1 {
		t.Fatalf("roots=%d, state=%q, briefings=%d, err=%v", len(all), again.State, *typed, err)
	}
}

func TestRootAdmissionRollsBackWithoutAClaimedReceipt(t *testing.T) {
	b, ctx, _, _ := assistantRootFixture(t)
	id := b.Dispatch.AllocateTaskID()
	receipt := domainreceipt.Key{Scope: dispatchsvc.ScopeRootAssignments, Actor: "machine", Key: b.Dispatch.AllocateTaskID()}
	assignment := model.RootAssignment{ID: id, RequestID: receipt.Key, State: model.AssignmentAccepted}
	if err := b.Coordination.AcceptRootAssignment(ctx, assignment, receipt, b.Ledger.Now()); !errors.Is(err, ledger.ErrConflict) {
		t.Fatalf("admitting without a claimed receipt: %v", err)
	}
	if _, err := proposalstore.NewHandover(testSQLite(b.Ledger.Store).DB()).ReadOpened(ctx, ledger.TableRootAssignments, id); !errors.Is(err, ledger.ErrNoOpened) {
		t.Fatalf("root escaped the transaction rollback: %v", err)
	}
	events, err := b.Ledger.Store.Events.LatestEvents(ctx, "root_assignment.accepted", []string{id})
	if err != nil || len(events) != 0 {
		t.Fatalf("acceptance event escaped the transaction rollback: %d events, %v", len(events), err)
	}
}

func TestMessageWorkToARunningRootReplaysItsDelivery(t *testing.T) {
	for _, agent := range []session.Assistant{session.AssistantCodex, session.AssistantClaude} {
		t.Run(string(agent), func(t *testing.T) {
			b, ctx, current, q, _ := assistantBrokerFixture(t)
			current.Assistant = string(agent)
			q.Choice.Mode = pa.DispatchModeRoot
			q.Claims = []string{}
			q.Title = "Check the running work"
			termIO(b).OnType = func(context.Context, string, string) error { return nil }
			worker := session.Session{ID: "%80", Backend: session.BackendTmux, Assistant: agent, State: session.StateWorking}
			b.Host.Live = func(context.Context) []session.Session { return []session.Session{worker} }
			termIO(b).OnScreen = func(context.Context, string) (string, bool) {
				return screen(t, string(agent)+"-composer"), true
			}
			a, _, err := b.DispatchAssistantRoot(ctx, q)
			if err != nil || a.State != model.AssignmentBriefed {
				t.Fatalf("Root dispatch = %s, %v", a.State, err)
			}
			worker.ConversationID = rootConversation
			b.testSessions().OnMatchRootWorkProcess = func(model.RootAssignment, session.Session) bool { return true }
			writes := 0
			termIO(b).OnType = func(_ context.Context, id, line string) error {
				if id != worker.ID || !strings.Contains(line, "Check the new requirement.") {
					t.Fatalf("unexpected terminal write to %s", id)
				}
				writes++
				return nil
			}

			for _, replayed := range []bool{false, true} {
				got, err := b.AssistantMessageWork(ctx, q.Actor, a.ID, "Check the new requirement.", "root-message")
				if err != nil || got.Stage != outboxsvc.StageDelivered || got.AcceptedAt.IsZero() || got.At.IsZero() || got.Replayed != replayed {
					t.Errorf("message (replayed=%v) = %+v, %v", replayed, got, err)
				}
			}
			if writes != 1 {
				t.Fatalf("wrote %d times, want once", writes)
			}
		})
	}
}

func TestRootMessageRechecksTheAssignmentInsideTheTerminalLane(t *testing.T) {
	for _, change := range []string{"root closed", "terminal reused"} {
		t.Run(change, func(t *testing.T) {
			b, ctx, q, _ := assistantRootFixture(t)
			a, _, err := b.DispatchAssistantRoot(ctx, q)
			if err != nil || a.State != model.AssignmentBriefed {
				t.Fatalf("Root dispatch = %s, %v", a.State, err)
			}
			worker := session.Session{ID: a.Executor.TerminalID, Backend: session.BackendTmux,
				Assistant: session.AssistantCodex, ConversationID: rootConversation}
			b.Host.Live = func(context.Context) []session.Session { return []session.Session{worker} }
			b.testSessions().OnMatchRootWorkProcess = func(model.RootAssignment, session.Session) bool { return true }

			writes := 0
			termIO(b).OnTypeBoundWork = func(ctx context.Context, target session.Session, _ string, before func(context.Context, session.Session) error) error {
				if change == "root closed" {
					if err := b.Beat.RecordRootClosure(ctx, a.ID, target, "close", false); err != nil {
						return err
					}
				} else {
					target.ConversationID = "replacement"
				}
				if err := before(ctx, target); err != nil {
					return err
				}
				writes++
				return nil
			}
			want := "target_not_found"
			if change == "root closed" {
				want = "work_finished"
			}
			for range 2 {
				if _, err := b.AssistantMessageWork(ctx, q.Actor, a.ID, "Check the new requirement.", "root-changed"); refusalCode(err) != want {
					t.Errorf("message = %v, want %s", err, want)
				}
			}
			if writes != 0 {
				t.Fatalf("wrote %d times after the target changed", writes)
			}
		})
	}
}

func TestRootMessageRetryDuringWriteReplaysTheSameDelivery(t *testing.T) {
	b, ctx, q, _ := assistantRootFixture(t)
	a, _, err := b.DispatchAssistantRoot(ctx, q)
	if err != nil || a.State != model.AssignmentBriefed {
		t.Fatalf("Root dispatch = %s, %v", a.State, err)
	}
	worker := session.Session{ID: a.Executor.TerminalID, Backend: session.BackendTmux,
		Assistant: session.AssistantCodex, ConversationID: rootConversation}
	b.Host.Live = func(context.Context) []session.Session { return []session.Session{worker} }
	b.testSessions().OnMatchRootWorkProcess = func(model.RootAssignment, session.Session) bool { return true }

	var writes atomic.Int32
	started := make(chan struct{})
	finish := make(chan struct{})
	defer close(finish)
	first := make(chan error, 1)
	termIO(b).OnType = func(context.Context, string, string) error {
		if writes.Add(1) != 1 {
			return errors.New("retry wrote while the first send was still running")
		}
		close(started)
		<-finish
		return nil
	}
	go func() {
		_, err := b.AssistantMessageWork(ctx, q.Actor, a.ID, "Check the new requirement.", "root-in-flight")
		first <- err
	}()
	select {
	case <-started:
	case err := <-first:
		t.Fatalf("message finished before typing: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("message did not reach the terminal")
	}
	_, pending := b.AssistantMessageWork(ctx, q.Actor, a.ID, "Check the new requirement.", "root-in-flight")
	if refusalCode(pending) != "request_in_progress" {
		t.Errorf("same key while typing: %v", pending)
	}
	finish <- struct{}{}
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	got, err := b.AssistantMessageWork(ctx, q.Actor, a.ID, "Check the new requirement.", "root-in-flight")
	if err != nil || got.Stage != outboxsvc.StageDelivered || !got.Replayed {
		t.Fatalf("same key after delivery = %+v, %v", got, err)
	}
	if count := writes.Load(); count != 1 {
		t.Fatalf("wrote %d times, want once", count)
	}
}

func TestBotRootReceivesUpdatedExplicitCloseDecisions(t *testing.T) {
	b, ctx, q, _ := assistantRootFixture(t)
	now := time.Now().UTC()
	b.Ledger.Clock = func() time.Time { return now }
	var told []botsvc.AssistantRootDelivery
	testBridge(b).OnRootDelivered = func(_ context.Context, d botsvc.AssistantRootDelivery) error {
		told = append(told, d)
		return nil
	}
	a, _, err := b.DispatchAssistantRoot(ctx, q)
	if err != nil || a.Executor == nil {
		t.Fatalf("open = %+v %v", a, err)
	}
	b.Host.Live = func(context.Context) []session.Session {
		return []session.Session{{ID: a.Executor.TerminalID, Assistant: session.AssistantCodex, ConversationID: rootConversation,
			State: session.StateIdle, Evidence: session.EvidenceRegistry,
			Observation: session.Observation{ObservedAt: now, Freshness: session.FreshnessCurrent}}}
	}
	decisions := []session.ReportClose{{Decision: "keep", Reason: "  Await a follow-up.\n  "}, {Decision: "ready"}}
	for _, decision := range decisions {
		out, err := b.ReportSessionDeliveryWithClose(ctx, a.Executor.TerminalID, "Verified.", "", contract.BrokerSessionDeliveryLanding{}, decision)
		if err != nil || out.Close != decision {
			t.Fatalf("report = %+v %v", out, err)
		}
		now = now.Add(time.Minute)
		b.RecoverEffects(ctx)
	}
	if len(told) != 2 || told[0].Close != decisions[0] || told[1].Close != decisions[1] ||
		told[0].ID == "" || told[0].ID == told[1].ID {
		t.Fatalf("Bot reports: %+v", told)
	}
	current, err := b.Coordination.RootAssignmentByID(ctx, a.ID)
	if err != nil || current.BotOwner.DeliveryID != told[1].ID || current.BotOwner.DeliveryClose != decisions[1] {
		t.Fatalf("current Root report: %+v %v", current.BotOwner, err)
	}
}
