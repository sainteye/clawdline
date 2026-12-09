package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func runTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Fixture", "GIT_AUTHOR_EMAIL=fixture@example.com",
		"GIT_COMMITTER_NAME=Fixture", "GIT_COMMITTER_EMAIL=fixture@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestBotCloseExecutingChildReturnsWorkStillExecuting(t *testing.T) {
	b, ctx, _, q, _ := assistantBrokerFixture(t)
	r, _, _ := startAssistantReview(t, b, ctx, q)

	for _, round := range []int{0, 1} {
		_, err := b.AssistantCloseWork(ctx, q.Actor, r.ID, round)
		if pa.Code(err) != pa.WorkStillExecuting {
			t.Fatalf("AssistantCloseWork(round=%d) on executing child err = %v (code=%s), want %s",
				round, err, pa.Code(err), pa.WorkStillExecuting)
		}
		var f *pa.Failure
		if !errors.As(err, &f) || f.Field != "work_still_executing" {
			t.Fatalf("AssistantCloseWork(round=%d) failure = %+v, want field work_still_executing", round, f)
		}
	}
}

func TestBotCancelExecutingChildStopsPreservesCommitsReleasesClaimsAndIsIdempotent(t *testing.T) {
	b, ctx, _, q, _ := assistantBrokerFixture(t)
	r, _, _ := startAssistantReview(t, b, ctx, q)

	// Mark the child as an owned ACP session to verify CloseOwnedChild runs cleanly on cancel.
	closedOwned := 0
	ownedIO(b).OnCloseChild = func(_ context.Context, pane, nativeID, cwd string) error {
		if pane == "owned:acp:child-cancel" && nativeID == r.ChildConversationID {
			closedOwned++
		}
		return nil
	}
	if _, err := b.Ledger.Mutate(ctx, r.ID, "test.owned", func(rec *brokerstate.Record) error {
		rec.ChildBackend = "owned"
		rec.ChildTerminalID = "owned:acp:child-cancel"
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Make a real commit in the child's worktree to prove cancellation keeps it for landing.
	claimedFile := filepath.Join(r.Worktree.Path, "a.go")
	if err := os.WriteFile(claimedFile, []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, r.Worktree.Path, "add", "a.go")
	runTestGit(t, r.Worktree.Path, "commit", "-m", "WIP commit before cancel")

	wakeCalled := 0
	testBridge(b).OnWorkCompleted = func(context.Context, botsvc.AssistantWorkSnapshot) error {
		wakeCalled++
		return nil
	}
	changedCalled := 0
	testBridge(b).OnWorkChanged = func(context.Context, botsvc.AssistantWorkSnapshot) error {
		changedCalled++
		return nil
	}

	// Non-owner Bot is refused.
	other := q.Actor
	other.Fence.Key.BotID = "other-bot"
	if _, err := b.AssistantCancelWork(ctx, other, r.ID, "Not mine", "k-other"); pa.Code(err) != pa.ScopeDenied {
		t.Fatalf("non-owner cancel err = %v, want pa_scope_denied", err)
	}

	// Missing reason is refused.
	if _, err := b.AssistantCancelWork(ctx, q.Actor, r.ID, "   ", "k-empty"); pa.Code(err) != pa.Invalid {
		t.Fatalf("empty reason cancel err = %v, want pa_invalid", err)
	}

	// Owner cancels executing child.
	link, err := b.AssistantCancelWork(ctx, q.Actor, r.ID, "Worker stalled without output", "k-cancel-1")
	if err != nil {
		t.Fatalf("AssistantCancelWork: %v", err)
	}
	if link.State != pa.WorkFailed || link.ReviewEndReason != assistantReviewCancelled {
		t.Fatalf("cancelled link = %+v, want failed/cancelled", link)
	}
	if closedOwned != 1 {
		t.Fatalf("CloseOwned calls = %d, want 1", closedOwned)
	}
	if wakeCalled != 0 {
		t.Fatalf("self-cancel should not wake redundant Bot review turn: %d", wakeCalled)
	}
	if changedCalled == 0 {
		t.Fatal("self-cancel did not notify AssistantWorkChanged")
	}

	stored, _, err := b.Ledger.Record(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.State != model.StateCancelled {
		t.Fatalf("stored state = %s, want cancelled", stored.State)
	}
	if stored.Landing == nil || stored.Landing.State != model.LandingPending || !strings.Contains(stored.Landing.Note, "1 commit(s) to look at") {
		t.Fatalf("cancelled branch commits were not preserved in pending landing: %+v", stored.Landing)
	}
	if exists, known := b.Ledger.Resources.Git.BranchExists(ctx, r.Worktree.Repository, r.Worktree.Branch); !known || !exists {
		t.Fatal("cancelled child branch was removed instead of preserved")
	}

	// Idempotent repeat cancel by owning Bot (same key or empty key) returns the
	// same cancelled link without re-closing; a different key is refused.
	for _, replayKey := range []string{"k-cancel-1", ""} {
		again, err := b.AssistantCancelWork(ctx, q.Actor, r.ID, "Retry cancel", replayKey)
		if err != nil {
			t.Fatalf("idempotent repeat cancel (key=%q) err = %v", replayKey, err)
		}
		if again.State != pa.WorkFailed || again.ReviewEndReason != assistantReviewCancelled {
			t.Fatalf("repeat cancel link = %+v", again)
		}
	}
	if _, err := b.AssistantCancelWork(ctx, q.Actor, r.ID, "Different key", "k-different"); pa.Code(err) != pa.Expired {
		t.Fatalf("repeat cancel with different key err = %v, want pa_expired", err)
	}
	if closedOwned != 1 {
		t.Fatalf("repeat cancel re-closed owned session: %d", closedOwned)
	}

	// File claims were released: a new dispatch claiming the exact same file succeeds.
	termIO(b).OnType = func(context.Context, string, string) error { return nil }
	q2 := q
	q2.Command.IdempotencyKey = "after-cancel-claim"
	q2.Title = "Re-claim after cancel"
	r2, err := b.DispatchAssistant(ctx, q2)
	if err != nil {
		t.Fatalf("dispatch claiming released file after cancel failed: %v", err)
	}
	if r2.Record.ID == r.ID {
		t.Fatal("expected distinct task ID after cancel")
	}
}

func TestBotCancelGateTaskRefusedAndCLIBotCancelAllowed(t *testing.T) {
	b, ctx, _, q, _ := assistantBrokerFixture(t)
	r, _, _ := startAssistantReview(t, b, ctx, q)

	// Mark task as a verification gate task; Bot cancel must refuse it.
	if _, err := b.Ledger.Mutate(ctx, r.ID, "test.gate", func(rec *brokerstate.Record) error {
		rec.Gate = &brokerstate.GateOrigin{}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.AssistantCancelWork(ctx, q.Actor, r.ID, "Try cancel gate", "k-gate"); pa.Code(err) != pa.ScopeDenied {
		t.Fatalf("gate cancel err = %v (code=%s), want pa_scope_denied", err, pa.Code(err))
	}

	// Test CLI `clawdline task cancel` (`CancelTask`) called by the dispatching Bot agent.
	b2, ctx2, _, q2, _ := assistantBrokerFixture(t)
	r2, _, _ := startAssistantReview(t, b2, ctx2, q2)

	ownerSession := "11111111-1111-4111-8111-111111111111"
	otherSession := "22222222-2222-4222-8222-222222222222"
	testBotHost(b2).OnBotAgent = func(_ context.Context, sessionID string) (botsvc.BotCaller, bool) {
		switch sessionID {
		case ownerSession:
			return botsvc.BotCaller{Key: q2.Actor.Fence.Key, Name: "Owner Bot", Assistant: "claude"}, true
		case otherSession:
			otherKey := q2.Actor.Fence.Key
			otherKey.BotID = "other-bot"
			return botsvc.BotCaller{Key: otherKey, Name: "Other", Assistant: "claude"}, true
		default:
			return botsvc.BotCaller{}, false
		}
	}

	// Another Bot is refused.
	if _, err := b2.Dispatch.CancelTask(ctx2, r2.ID, "Wrong Bot", "k-other", dispatchsvc.CancelCaller{SessionID: otherSession}); err == nil {
		t.Fatal("other Bot agent was allowed to cancel task")
	}
	// Owning Bot succeeds via CLI path.
	cancelled, err := b2.Dispatch.CancelTask(ctx2, r2.ID, "Cancelled by Bot CLI", "k-owner", dispatchsvc.CancelCaller{SessionID: ownerSession})
	if err != nil {
		t.Fatalf("owning Bot CLI cancel failed: %v", err)
	}
	if cancelled.Record.State != model.StateCancelled {
		t.Fatalf("CLI cancelled state = %s, want cancelled", cancelled.Record.State)
	}
}

func TestBotCancelOpenedRootAndResolvedAgentFields(t *testing.T) {
	b, ctx, cur, q, _ := assistantBrokerFixture(t)
	termIO(b).OnType = func(context.Context, string, string) error { return nil }
	q.Title = "Integrate the reviewed branches"
	q.Brief = "Merge the reviewed branches into main and push."
	q.Claims = []string{}
	q.Choice.Mode = pa.DispatchModeRoot
	cur.DispatchAgents = []pa.DispatchAgentOption{{Agent: pa.Codex, Efforts: []string{"high", "xhigh"}}}
	b.testSettings().OnDefaultModel = func(agent string) string {
		if agent == "codex" {
			return "gpt-5.4"
		}
		return ""
	}
	q.Choice.Agent = "codex"
	q.Choice.Model = ""
	q.Choice.Effort = "high"

	a, _, err := b.DispatchAssistantRoot(ctx, q)
	if err != nil {
		t.Fatalf("DispatchAssistantRoot: %v", err)
	}
	link := botsvc.AssistantRootLink(a)
	if link.Agent != "codex" || link.Model != "gpt-5.4" || link.Effort != "high" {
		t.Fatalf("resolved Root agent/model/effort = (%q, %q, %q), want (codex, gpt-5.4, high)",
			link.Agent, link.Model, link.Effort)
	}

	// Verify resolved model AND effort were actually passed to the launched command,
	// not only projected onto WorkLink.
	if rec, ok := b.Host.Launcher.(*recordingLauncher); ok {
		cmdLine := rec.line()
		if !strings.Contains(cmdLine, "--model gpt-5.4") || !strings.Contains(cmdLine, "model_reasoning_effort=high") {
			t.Fatalf("launched Root command missing resolved model/effort: %s", cmdLine)
		}
	}

	cancelledRoots := 0
	testBotHost(b).OnCancelBotRoot = func(_ context.Context, got model.RootAssignment, reason string) error {
		if got.ID == a.ID && reason == "Stop stalled Root" {
			cancelledRoots++
		}
		return nil
	}

	// Another Bot in the SAME Project is refused on cancel (strict BotKey check).
	otherSameProject := q.Actor
	otherSameProject.Fence.Key.BotID = "peer-bot-same-project"
	if _, err := b.AssistantCancelWork(ctx, otherSameProject, a.ID, "Not my Root", "k-peer"); pa.Code(err) != pa.ScopeDenied {
		t.Fatalf("same-project peer Bot Root cancel err = %v, want pa_scope_denied", err)
	}

	gotLink, err := b.AssistantCancelWork(ctx, q.Actor, a.ID, "Stop stalled Root", "k-root-cancel")
	if err != nil {
		t.Fatalf("AssistantCancelWork on Root: %v", err)
	}
	if gotLink.State != pa.WorkFailed || gotLink.ReviewEndReason != assistantReviewCancelled {
		t.Fatalf("cancelled Root link = %+v, want failed/cancelled", gotLink)
	}
	if cancelledRoots != 1 {
		t.Fatalf("CancelBotRoot calls = %d, want 1", cancelledRoots)
	}
	// Idempotent repeat cancel does not re-invoke CancelBotRoot.
	if _, err := b.AssistantCancelWork(ctx, q.Actor, a.ID, "Stop stalled Root", "k-root-cancel"); err != nil {
		t.Fatalf("repeat Root cancel: %v", err)
	}
	if cancelledRoots != 1 {
		t.Fatalf("repeat Root cancel re-invoked CancelBotRoot: %d", cancelledRoots)
	}
}

func TestBrokerReportFilesForChildAndRootAndResolvedChildAgent(t *testing.T) {
	b, ctx, cur, q, _ := assistantBrokerFixture(t)
	cur.DispatchAgents = []pa.DispatchAgentOption{{Agent: pa.Codex, Efforts: []string{"high", "xhigh"}}}
	q.Choice.Agent = "codex"
	q.Choice.Model = "gpt-5.4"
	q.Choice.Effort = "xhigh"
	r, _, _ := startAssistantReview(t, b, ctx, q)

	// Verify resolved agent/model/effort on child WorkLink.
	snap, err := b.AssistantStatus(ctx, q.Actor, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Link.Agent != "codex" || snap.Link.Model != "gpt-5.4" || snap.Link.Effort != "xhigh" {
		t.Fatalf("resolved child agent/model/effort = (%q, %q, %q), want (codex, gpt-5.4, xhigh)",
			snap.Link.Agent, snap.Link.Model, snap.Link.Effort)
	}

	// Attach a report file via taskdir.FinishReport and delete the original file.
	srcFile := filepath.Join(r.Worktree.Path, "findings.md")
	const childBody = "# Child Findings\n\nEverything verified.\n"
	if err := os.WriteFile(srcFile, []byte(childBody), 0o600); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(map[string]any{
		"clawdline_protocol": 1,
		"task_id":            r.ID,
		"status":             "success",
		"summary":            "Completed review with attached findings.",
	})
	if err != nil {
		t.Fatal(err)
	}
	taskDir := filepath.Join(b.Ledger.Dir, "tasks", r.ID)
	if err := os.WriteFile(filepath.Join(taskDir, "report-1.json.tmp"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := taskdir.FinishReport(taskDir, 1, srcFile); err != nil {
		t.Fatalf("FinishReport with report file: %v", err)
	}
	if err := os.Remove(srcFile); err != nil {
		t.Fatal(err)
	}

	b.Beat.Pass(ctx)
	snap, err = b.AssistantStatus(ctx, q.Actor, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Link.ReportFiles) != 1 || snap.Link.ReportFiles[0].Name != "findings.md" || snap.Link.ReportFiles[0].Bytes != len(childBody) {
		t.Fatalf("child WorkLink report_files = %+v", snap.Link.ReportFiles)
	}

	// Dispatcher can read the attached file from daemon storage.
	got, err := b.ReadAssistantWorkReportFile(ctx, q.Actor, r.ID, "findings.md")
	if err != nil {
		t.Fatalf("ReadAssistantWorkReportFile: %v", err)
	}
	if got.Content != childBody || got.Name != "findings.md" {
		t.Fatalf("read child report file = %+v", got)
	}
	// Unattached files and traversal paths are refused.
	if _, err := b.ReadAssistantWorkReportFile(ctx, q.Actor, r.ID, "other.md"); pa.Code(err) != pa.NotFound {
		t.Fatalf("unattached file err = %v, want pa_not_found", err)
	}
	if _, err := b.ReadAssistantWorkReportFile(ctx, q.Actor, r.ID, "../brief.md"); pa.Code(err) != pa.Invalid {
		t.Fatalf("traversal file err = %v, want pa_invalid", err)
	}

	// Now verify Root delivery report file attachments.
	bRoot, ctxRoot, qRoot, _ := assistantRootFixture(t)
	a, _, err := bRoot.DispatchAssistantRoot(ctxRoot, qRoot)
	if err != nil || a.Executor == nil {
		t.Fatalf("DispatchAssistantRoot: %+v %v", a, err)
	}
	now := time.Unix(a.BriefedAt+5, 0)
	bRoot.Ledger.Clock = func() time.Time { return now }
	row := session.Session{
		ID: a.Executor.TerminalID, Backend: session.Backend(a.Executor.Backend),
		Assistant: session.Assistant(a.Assistant), ConversationID: "conv-root-report",
		State: session.StateIdle, Evidence: session.EvidenceRegistry,
		Observation: session.Observation{ObservedAt: now, Freshness: session.FreshnessCurrent},
	}
	bRoot.Host.Live = func(context.Context) []session.Session { return []session.Session{row} }
	var delivered botsvc.AssistantRootDelivery
	testBridge(bRoot).OnRootDelivered = func(_ context.Context, d botsvc.AssistantRootDelivery) error {
		delivered = d
		return nil
	}
	rootFileSrc := filepath.Join(t.TempDir(), "root-summary.md")
	const rootBody = "# Root Summary\n\nMerged and verified.\n"
	if err := os.WriteFile(rootFileSrc, []byte(rootBody), 0o600); err != nil {
		t.Fatal(err)
	}
	rf, err := session.ReadReportFileFromDisk(rootFileSrc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(rootFileSrc); err != nil {
		t.Fatal(err)
	}
	if _, err := bRoot.ReportSessionDeliveryWithReport(ctxRoot, row.ID, "Root finished cleanly.", "", contract.BrokerSessionDeliveryLanding{}, session.ReportClose{Decision: "ready"}, []session.ReportFile{rf}); err != nil {
		t.Fatalf("ReportSessionDeliveryWithReport: %v", err)
	}
	// Immediate delivery: no RecoverEffects call needed!
	if delivered.AssignmentID != a.ID || len(delivered.ReportFiles) != 1 || delivered.ReportFiles[0].Name != "root-summary.md" {
		t.Fatalf("immediate Root delivery = %+v", delivered)
	}
	gotRoot, err := bRoot.ReadAssistantWorkReportFile(ctxRoot, qRoot.Actor, a.ID, "root-summary.md")
	if err != nil {
		t.Fatalf("ReadAssistantWorkReportFile on Root: %v", err)
	}
	if gotRoot.Content != rootBody {
		t.Fatalf("Root report file content = %q, want %q", gotRoot.Content, rootBody)
	}
	if _, err := bRoot.ReadAssistantWorkReportFile(ctxRoot, qRoot.Actor, a.ID, "secret.txt"); pa.Code(err) != pa.NotFound {
		t.Fatalf("Root unattached file err = %v, want pa_not_found", err)
	}
}

func TestBrokerDeferredEffectRetriesQuicklyAndPrioritizesCompletionsOverReminders(t *testing.T) {
	b, ctx, _, q, _ := assistantBrokerFixture(t)
	now := time.Now().UTC().Truncate(time.Second)
	b.Ledger.Clock = func() time.Time { return now }

	r1, _, _ := startAssistantReview(t, b, ctx, q)
	// Use a plain typer so both live tasks coexist cleanly in the same broker.
	termIO(b).OnType = func(context.Context, string, string) error { return nil }
	q2 := q
	q2.Claims = []string{}
	q2.Command.IdempotencyKey = "second-task-for-order"
	q2.Title = "Finished second task"
	r2, _, _ := startAssistantReview(t, b, ctx, q2)
	// Mark r2 terminal so EffectAssistantWorkCompleted with empty payload delivers it.
	if _, err := b.Ledger.Mutate(ctx, r2.ID, "test.done", func(rec *brokerstate.Record) error {
		rec.State = model.StateSuccess
		rec.FinishedAt = now
		rec.AssistantReview = nil
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	var order []string
	deferFirst := true
	testBridge(b).OnWorkReminded = func(_ context.Context, d botsvc.WorkerReminder, _ model.AssistantOwner) error {
		order = append(order, "reminder:"+d.TaskID)
		return nil
	}
	testBridge(b).OnWorkCompleted = func(_ context.Context, snap botsvc.AssistantWorkSnapshot) error {
		if deferFirst {
			deferFirst = false
			return errors.New("temporary bot busy")
		}
		order = append(order, "completed:"+snap.Link.TaskID)
		return nil
	}

	// Queue reminder for r1 first, then a deferred completion for r2.
	remPayload, err := json.Marshal(botsvc.WorkerReminder{TaskID: r1.ID, Round: 1, Conditions: model.WorkerUnreportedEarlyIdle, At: now})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Ledger.Store.Events.AppendWithEffects(ctx,
		ledger.Event{Kind: "test.seed", Subject: r1.ID, Payload: []byte(`{}`)},
		ledger.Effect{Kind: effectWorkerReminder, Subject: r1.ID, Payload: remPayload},
	); err != nil {
		t.Fatal(err)
	}
	compID, err := b.Ledger.Store.Events.AppendWithEffects(ctx,
		ledger.Event{Kind: "test.seed", Subject: r2.ID, Payload: []byte(`{}`)},
		ledger.Effect{Kind: botsvc.EffectAssistantWorkCompleted, Subject: r2.ID},
	)
	if err != nil {
		t.Fatal(err)
	}
	// Run completion once so it hits deferFirst and records itself in b.deferred.
	b.RunRecorded(ctx, compID)

	// After deferredEffectRetryLimit (10s) — far shorter than unattendedStarted (3m) —
	// the deferred completion retries on its own even before unattendedPending (30s).
	now = now.Add(deferredEffectRetryLimit + time.Second)
	b.RecoverEffects(ctx)
	if len(order) != 1 || order[0] != "completed:"+r2.ID {
		t.Fatalf("after 10s deferred retry order = %v, want [completed:%s]", order, r2.ID)
	}

	// Now queue a fresh pending completion (newer than the already-pending
	// reminder from above) and verify RecoverEffects drains the completion
	// BEFORE the earlier reminder once both are eligible.
	order = nil
	if _, err := b.Ledger.Store.Events.AppendWithEffects(ctx,
		ledger.Event{Kind: "test.seed2", Subject: r2.ID, Payload: []byte(`{}`)},
		ledger.Effect{Kind: botsvc.EffectAssistantWorkCompleted, Subject: r2.ID},
	); err != nil {
		t.Fatal(err)
	}
	now = now.Add(unattendedPending + time.Second)
	b.RecoverEffects(ctx)
	if len(order) != 2 || order[0] != "completed:"+r2.ID || order[1] != "reminder:"+r1.ID {
		t.Fatalf("priority recovery order = %v, want [completed:%s reminder:%s]", order, r2.ID, r1.ID)
	}
}

func TestBotCancelUnconfirmedStopKeepsClaimsHeld(t *testing.T) {
	b, ctx, _, q, _ := assistantBrokerFixture(t)
	r, _, _ := startAssistantReview(t, b, ctx, q)
	if _, err := b.Ledger.Mutate(ctx, r.ID, "test.owned", func(rec *brokerstate.Record) error {
		rec.ChildBackend = "owned"
		rec.ChildTerminalID = "owned:acp:stop-fail"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	failStop := true
	ownedIO(b).OnCloseChild = func(context.Context, string, string, string) error {
		if failStop {
			return errors.New("acp stop timed out")
		}
		return nil
	}
	// When stopping the worker fails, cancel returns pa_outcome_unknown and
	// keeps the task live so its file claims are NOT prematurely released.
	if _, err := b.AssistantCancelWork(ctx, q.Actor, r.ID, "Abort", "k-stop-fail"); pa.Code(err) != pa.OutcomeUnknown {
		t.Fatalf("unconfirmed stop cancel err = %v, want pa_outcome_unknown", err)
	}
	stored, _, err := b.Ledger.Record(ctx, r.ID)
	if err != nil || stored.State.Terminal() {
		t.Fatalf("task became terminal despite failed stop: %+v %v", stored.State, err)
	}
	// Claims remain held in the live ledger while stop is unconfirmed.
	live, _, err := b.Ledger.LiveLedger(ctx)
	if err != nil || len(live) != 1 || live[0].ID != r.ID || len(live[0].Claims) != 1 || live[0].Claims[0] != "a.go" {
		t.Fatalf("live ledger did not retain claims while stop was unconfirmed: %+v %v", live, err)
	}

	// Once stop succeeds, cancel settles and removes the task (and its claims) from the live ledger.
	failStop = false
	if _, err := b.AssistantCancelWork(ctx, q.Actor, r.ID, "Abort", "k-stop-fail"); err != nil {
		t.Fatalf("retry cancel after stop recovered: %v", err)
	}
	liveAfter, _, err := b.Ledger.LiveLedger(ctx)
	if err != nil || len(liveAfter) != 0 {
		t.Fatalf("live ledger still held task after confirmed stop: %+v %v", liveAfter, err)
	}
}

type blockingRootLauncher struct {
	recordingLauncher
	started chan struct{}
	release chan struct{}
}

func (l *blockingRootLauncher) NewTmuxSession(ctx context.Context, cwd, name, command string) (string, error) {
	close(l.started)
	<-l.release
	return l.recordingLauncher.NewTmuxSession(ctx, cwd, name, command)
}

func TestBotCancelRootWhileLauncherStalledClosesNewlyOpenedSession(t *testing.T) {
	b, ctx, cur, q, _ := assistantBrokerFixture(t)
	termIO(b).OnType = func(context.Context, string, string) error { return nil }
	q.Title = "Stalled Root launch"
	q.Brief = "Verify cancel while launcher is blocked."
	q.Claims = []string{}
	q.Choice.Mode = pa.DispatchModeRoot
	cur.DispatchAgents = []pa.DispatchAgentOption{{Agent: pa.Codex, Efforts: []string{"high"}}}
	q.Choice.Agent = "codex"
	q.Choice.Effort = "high"

	blocker := &blockingRootLauncher{
		recordingLauncher: recordingLauncher{pane: "%91"},
		started:           make(chan struct{}),
		release:           make(chan struct{}),
	}
	b.Host.Launcher = blocker
	closedOnRace := make(chan string, 1)
	testBotHost(b).OnCancelBotRoot = func(_ context.Context, a model.RootAssignment, _ string) error {
		if a.Executor != nil {
			closedOnRace <- a.Executor.TerminalID
		}
		return nil
	}

	done := make(chan error, 1)
	go func() {
		_, _, err := b.DispatchAssistantRoot(ctx, q)
		done <- err
	}()
	<-blocker.started
	roots, err := b.Coordination.RootAssignments(ctx)
	if err != nil || len(roots) != 1 {
		t.Fatalf("accepted Root assignments while launcher stalled = %+v %v", roots, err)
	}
	a := roots[0]
	// Cancel while NewTmuxSession is still blocked (Executor not yet persisted).
	cancelled, err := b.AssistantCancelWork(ctx, q.Actor, a.ID, "Cancelled mid-launch", "k-race")
	if err != nil {
		t.Fatalf("cancel while launcher stalled: %v", err)
	}
	if cancelled.State != pa.WorkFailed || cancelled.ReviewEndReason != assistantReviewCancelled {
		t.Fatalf("mid-launch cancel link = %+v", cancelled)
	}
	// Unblock launcher; finishRootAssignment must detect cancellation won and
	// immediately close the just-opened session without overwriting state.
	close(blocker.release)
	if err := <-done; err != nil {
		t.Fatalf("DispatchAssistantRoot returned err = %v", err)
	}
	select {
	case term := <-closedOnRace:
		if term != "%91" {
			t.Fatalf("closed terminal = %q, want %%91", term)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("launcher did not close newly opened session after mid-launch cancel")
	}
	final, err := b.Coordination.RootAssignmentByID(ctx, a.ID)
	if err != nil || final.State != model.AssignmentFailed || final.Closure == nil || final.Closure.Method != "cancelled" {
		t.Fatalf("final Root state after launch race = %+v %v", final, err)
	}
}

func TestCLICancelBotOpenedRoot(t *testing.T) {
	b, ctx, q, _ := assistantRootFixture(t)
	a, _, err := b.DispatchAssistantRoot(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	cancelled := 0
	testBotHost(b).OnCancelBotRoot = func(context.Context, model.RootAssignment, string) error { cancelled++; return nil }

	ownerSession := "33333333-3333-4333-8333-333333333333"
	otherSession := "44444444-4444-4444-8444-444444444444"
	testBotHost(b).OnBotAgent = func(_ context.Context, sessionID string) (botsvc.BotCaller, bool) {
		switch sessionID {
		case ownerSession:
			return botsvc.BotCaller{Key: q.Actor.Fence.Key, Name: "Owner Bot", Assistant: "claude"}, true
		case otherSession:
			k := q.Actor.Fence.Key
			k.BotID = "other-bot"
			return botsvc.BotCaller{Key: k, Name: "Other Bot", Assistant: "claude"}, true
		default:
			return botsvc.BotCaller{}, false
		}
	}
	if _, err := b.Dispatch.CancelTask(ctx, a.ID, "Wrong Bot", "k-root-other", dispatchsvc.CancelCaller{SessionID: otherSession}); err == nil {
		t.Fatal("other Bot was allowed to CLI-cancel Root")
	}
	res, err := b.Dispatch.CancelTask(ctx, a.ID, "Stop Root via CLI", "k-root-cli", dispatchsvc.CancelCaller{SessionID: ownerSession})
	if err != nil || res.Record.State != model.StateCancelled || cancelled != 1 {
		t.Fatalf("CLI Root cancel = %+v %v (cancelled=%d)", res, err, cancelled)
	}
	replay, err := b.Dispatch.CancelTask(ctx, a.ID, "Stop Root via CLI", "k-root-cli", dispatchsvc.CancelCaller{SessionID: ownerSession})
	if err != nil || !replay.Replayed || cancelled != 1 {
		t.Fatalf("CLI Root cancel replay = %+v %v (cancelled=%d)", replay, err, cancelled)
	}
}

func TestAdoptedRestartWorkCompletionRunsBeforeSlowAdoptedReminder(t *testing.T) {
	b, ctx, _, q, _ := assistantBrokerFixture(t)
	now := time.Now().UTC().Truncate(time.Second)
	b.Ledger.Clock = func() time.Time { return now }

	r1, _, _ := startAssistantReview(t, b, ctx, q)
	termIO(b).OnType = func(context.Context, string, string) error { return nil }
	q2 := q
	q2.Claims = []string{}
	q2.Command.IdempotencyKey = "adopted-second-task"
	r2, _, _ := startAssistantReview(t, b, ctx, q2)
	if _, err := b.Ledger.Mutate(ctx, r2.ID, "test.done", func(rec *brokerstate.Record) error {
		rec.State = model.StateSuccess
		rec.FinishedAt = now
		rec.AssistantReview = nil
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	var order []string
	testBridge(b).OnWorkReminded = func(_ context.Context, d botsvc.WorkerReminder, _ model.AssistantOwner) error {
		order = append(order, "reminder:"+d.TaskID)
		return nil
	}
	testBridge(b).OnWorkCompleted = func(_ context.Context, snap botsvc.AssistantWorkSnapshot) error {
		order = append(order, "completed:"+snap.Link.TaskID)
		return nil
	}

	remPayload, _ := json.Marshal(botsvc.WorkerReminder{TaskID: r1.ID, Round: 1, Conditions: model.WorkerUnreportedEarlyIdle, At: now})
	if _, err := b.Ledger.Store.Events.AppendWithEffects(ctx,
		ledger.Event{Kind: "test.restart", Subject: r1.ID, Payload: []byte(`{}`)},
		ledger.Effect{Kind: effectWorkerReminder, Subject: r1.ID, Payload: remPayload},
	); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Ledger.Store.Events.AppendWithEffects(ctx,
		ledger.Event{Kind: "test.restart", Subject: r2.ID, Payload: []byte(`{}`)},
		ledger.Effect{Kind: botsvc.EffectAssistantWorkCompleted, Subject: r2.ID},
	); err != nil {
		t.Fatal(err)
	}
	// Simulate a daemon restart by closing the old Store handle and opening a
	// fresh handle on b.Dir so AdoptEffects takes over both outbox rows.
	if err := testSQLite(b.Ledger.Store).Close(); err != nil {
		t.Fatal(err)
	}
	restartedStore, err := store.Open(b.Ledger.Dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restartedStore.Close() })
	b.Ledger.Store = newTestStoreRepos(restartedStore)
	b.RecoverEffects(ctx)
	if len(order) != 2 || order[0] != "completed:"+r2.ID || order[1] != "reminder:"+r1.ID {
		t.Fatalf("post-restart adopted order = %v, want [completed:%s reminder:%s]", order, r2.ID, r1.ID)
	}
}
