package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/brokerfs"
	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/adapters/terminal"
	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/contract"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func TestBotReviewGetsItsFullWindowAfterLateReport(t *testing.T) {
	b, ctx, _, q, _ := assistantBrokerFixture(t)
	now := time.Now()
	b.Ledger.Clock = func() time.Time { return now }
	r, secret, _ := startAssistantReview(t, b, ctx, q)
	if _, err := b.Ledger.Mutate(ctx, r.ID, "test.legacy", func(r *brokerstate.Record) error {
		r.TimeoutMinutes = 60
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(3 * time.Hour)
	sendAssistantRoundReport(t, b, ctx, r, secret, 1)
	deadline := now.Add(pa.WorkDispatcherWaitLimit)
	now = deadline.Add(-time.Second)
	b.Beat.Pass(ctx)
	link, err := b.AssistantStatus(ctx, q.Actor, r.ID)
	if err != nil || link.Link.State != pa.WorkAwaitingDispatcher || !link.Link.ReviewDeadline.Equal(deadline) {
		t.Fatalf("late report did not receive its full review window: %+v %v", link, err)
	}
	now = deadline
	b.Beat.Pass(ctx)
	link, err = b.AssistantStatus(ctx, q.Actor, r.ID)
	if err != nil || link.Link.State != pa.WorkCompleted || link.Link.ReviewEndReason != assistantReviewTimeout {
		t.Fatalf("review did not expire at its own deadline: %+v %v", link, err)
	}
}

func TestBotReviewExpiryDoesNotFollowTheWorkerIntoANewRound(t *testing.T) {
	b, ctx, _, q, _ := assistantBrokerFixture(t)
	now := time.Now()
	b.Ledger.Clock = func() time.Time { return now }
	r, secret, _ := startAssistantReview(t, b, ctx, q)
	sendAssistantRoundReport(t, b, ctx, r, secret, 1)
	now = now.Add(pa.WorkDispatcherWaitLimit - time.Second)
	termIO(b).OnType = func(context.Context, string, string) error { return nil }
	if receipt, err := b.AssistantMessageWork(ctx, q.Actor, r.ID, "Continue the work.", "after-a-long-review"); err != nil || receipt.Stage != outboxsvc.StageDelivered {
		t.Fatalf("review could not continue before its deadline: %+v %v", receipt, err)
	}
	now = now.Add(2 * time.Second)
	b.Beat.Pass(ctx)
	link, err := b.AssistantStatus(ctx, q.Actor, r.ID)
	if err != nil || link.Link.State != pa.WorkExecuting || !link.Link.ReviewDeadline.IsZero() {
		t.Fatalf("previous review deadline followed the resumed worker: %+v %v", link, err)
	}
	sendAssistantRoundReport(t, b, ctx, r, secret, 2)
	link, err = b.AssistantStatus(ctx, q.Actor, r.ID)
	if err != nil || link.Link.State != pa.WorkAwaitingDispatcher ||
		!link.Link.ReviewDeadline.Equal(now.Add(pa.WorkDispatcherWaitLimit)) {
		t.Fatalf("new report did not receive a new full review window: %+v %v", link, err)
	}
}

func TestBotWorkReportCanContinueByDefault(t *testing.T) {
	for _, disabled := range []bool{false, true} {
		name := "default"
		if disabled {
			name = "disabled"
		}
		t.Run(name, func(t *testing.T) {
			b, ctx, _, q, _ := assistantBrokerFixture(t)
			if disabled {
				if _, err := nextconfig.Open(b.Ledger.Dir).Set(map[string]any{"bot_work_continuation": false}); err != nil {
					t.Fatal(err)
				}
			}
			worker := session.Session{ID: "%80", Backend: session.BackendTmux, Assistant: session.AssistantCodex, ConversationID: "worker-conversation"}
			b.Host.Live = func(context.Context) []session.Session { return []session.Session{worker} }
			var wakes []pa.WorkLink
			testBridge(b).OnWorkCompleted = func(_ context.Context, snapshot botsvc.AssistantWorkSnapshot) error {
				wakes = append(wakes, snapshot.Link)
				return nil
			}
			dispatched, err := b.DispatchAssistant(ctx, q)
			if err != nil {
				t.Fatal(err)
			}
			id := dispatched.Record.ID
			_, secret, err := taskdir.LoadCredential(b.Ledger.Resources.Tasks.Path(id))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := b.Ledger.Accept(ctx, id, secret); err != nil {
				t.Fatal(err)
			}
			r, _, err := b.Ledger.Record(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			brief, err := os.ReadFile(filepath.Join(b.Ledger.Resources.Tasks.Path(id), "CHILD.md"))
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(brief), "--report-round 1") {
				sendAssistantRoundReport(t, b, ctx, r, secret, 1)
			} else {
				body, err := json.Marshal(map[string]any{"task_id": id, "clawdline_protocol": brokerstate.Protocol, "status": "success", "summary": "First result", "task_secret": secret})
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(b.Ledger.Resources.Tasks.Path(id), "result.json"), body, 0600); err != nil {
					t.Fatal(err)
				}
				if err := b.Complete(ctx, id, secret); err != nil {
					t.Fatal(err)
				}
			}
			var typed string
			termIO(b).OnType = func(_ context.Context, terminal, text string) error {
				if terminal != worker.ID {
					t.Fatalf("typed to %s, want %s", terminal, worker.ID)
				}
				typed = text
				return nil
			}
			reply, err := b.AssistantMessageWork(ctx, q.Actor, id, "Try again.", "after-report")
			if disabled {
				var failure *pa.Failure
				if !errors.As(err, &failure) || failure.Code != pa.Expired || failure.Field != "work_finished" ||
					typed != "" || len(wakes) != 1 || wakes[0].State != pa.WorkCompleted {
					t.Fatalf("disabled continuation: %+v %v; published %+v", reply, err, wakes)
				}
				return
			}
			if err != nil || reply.Stage != outboxsvc.StageDelivered || !strings.Contains(typed, "--report-round 2") ||
				len(wakes) != 1 || wakes[0].State != pa.WorkAwaitingDispatcher || wakes[0].WorkerSession != worker.ConversationID {
				t.Fatalf("message after default report: %+v %v; typed %q; published %+v", reply, err, typed, wakes)
			}
			sendAssistantRoundReport(t, b, ctx, r, secret, 2)
		})
	}
}

func startAssistantReview(t *testing.T, b *Broker, ctx context.Context, q pa.WorkRequest) (brokerstate.Record, string, session.Session) {
	t.Helper()
	if _, err := nextconfig.Open(b.Ledger.Dir).Set(map[string]any{"bot_work_continuation": true}); err != nil {
		t.Fatal(err)
	}
	worker := session.Session{ID: "%80", Backend: session.BackendTmux, Assistant: session.AssistantCodex, ConversationID: "worker-conversation"}
	b.Host.Live = func(context.Context) []session.Session { return []session.Session{worker} }
	if testBridge(b).OnWorkCompleted == nil {
		testBridge(b).OnWorkCompleted = func(context.Context, botsvc.AssistantWorkSnapshot) error { return nil }
	}
	out, err := b.DispatchAssistant(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	_, secret, err := taskdir.LoadCredential(b.Ledger.Resources.Tasks.Path(out.Record.ID))
	if err != nil {
		t.Fatal(err)
	}
	r, err := b.Ledger.Accept(ctx, out.Record.ID, secret)
	if err != nil {
		t.Fatal(err)
	}
	r = b.Dispatch.NoteChildConversation(ctx, b.Beat.Read(ctx), r)
	if r.ChildConversationID != worker.ConversationID {
		t.Fatalf("worker was not bound to its conversation: %+v", r)
	}
	return r, secret, worker
}

func sendAssistantRoundReport(t *testing.T, b *Broker, ctx context.Context, r brokerstate.Record, secret string, round int) {
	t.Helper()
	dir := b.Ledger.Resources.Tasks.Path(r.ID)
	draft, err := json.Marshal(map[string]any{"clawdline_protocol": brokerstate.Protocol, "task_id": r.ID, "status": "success", "summary": "Worker result."})
	if err != nil {
		t.Fatal(err)
	}
	// The worker's draft has no credential. The CLI publishes the signed file.
	path := filepath.Join(dir, fmt.Sprintf("report-%d.json.tmp", round))
	if err := os.WriteFile(path, draft, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := taskdir.FinishReport(dir, round); err != nil {
		t.Fatal(err)
	}
	if err := b.CompleteReport(ctx, r.ID, secret, round); err != nil {
		t.Fatal(err)
	}
}

func TestBotWorkContinuesOnTheSameWorkerAndSettlesReviewOnce(t *testing.T) {
	b, ctx, _, q, _ := assistantBrokerFixture(t)
	var wakes []int
	testBridge(b).OnWorkCompleted = func(_ context.Context, snapshot botsvc.AssistantWorkSnapshot) error {
		wakes = append(wakes, snapshot.Link.ReportRound)
		return nil
	}
	r, secret, worker := startAssistantReview(t, b, ctx, q)
	var typed []string
	termIO(b).OnType = func(_ context.Context, id, text string) error {
		if id != worker.ID {
			t.Fatalf("typed to %s", id)
		}
		typed = append(typed, text)
		return nil
	}
	for round := 1; round <= pa.MaxWorkContinuations+1; round++ {
		sendAssistantRoundReport(t, b, ctx, r, secret, round)
		if err := b.CompleteReport(ctx, r.ID, secret, round); err != nil {
			t.Fatal("report replay", err)
		}
		s, err := b.AssistantStatus(ctx, q.Actor, r.ID)
		if err != nil || s.Link.ReportRound != round || s.Link.State != pa.WorkAwaitingDispatcher || s.Link.WorkerSession != worker.ConversationID {
			t.Fatalf("report %d: %+v %v", round, s, err)
		}
		key := fmt.Sprintf("continue-%d", round)
		receipt, err := b.AssistantMessageWork(ctx, q.Actor, r.ID, "Try the other approach.", key)
		if round == pa.MaxWorkContinuations+1 {
			if pa.Code(err) != pa.CapacityFull {
				t.Fatalf("continuation cap: %+v %v", receipt, err)
			}
			break
		}
		if err != nil || receipt.Stage != outboxsvc.StageDelivered || len(typed) != round ||
			!strings.Contains(typed[round-1], fmt.Sprintf("--report-round %d", round+1)) {
			t.Fatalf("continuation %d: %+v %v, typed %v", round, receipt, err, typed)
		}
		if replay, err := b.AssistantMessageWork(ctx, q.Actor, r.ID, "Try the other approach.", key); err != nil || !replay.Replayed || len(typed) != round {
			t.Fatalf("replayed continuation %d: %+v %v, typed %v", round, replay, err, typed)
		}
		current, _, err := b.Ledger.Record(ctx, r.ID)
		if err != nil || current.ChildTerminalID != worker.ID || current.Worktree.Path != r.Worktree.Path ||
			current.Worktree.Branch != r.Worktree.Branch || current.AwaitingDispatcher() {
			t.Fatalf("dispatch did not reuse its worker and branch: %+v %v", current, err)
		}
	}
	var group sync.WaitGroup
	for range 2 {
		group.Go(func() {
			link, err := b.AssistantCloseWork(ctx, q.Actor, r.ID, pa.MaxWorkContinuations+1)
			if pa.Code(err) == pa.OutcomeUnknown {
				return // The other call may still be stopping the executor.
			}
			if err != nil || link.State != pa.WorkCompleted || link.ReviewEndReason != assistantReviewClosed {
				t.Errorf("close: %+v %v", link, err)
			}
		})
	}
	group.Wait()
	if link, err := b.AssistantCloseWork(ctx, q.Actor, r.ID, pa.MaxWorkContinuations+1); err != nil || link.State != pa.WorkCompleted {
		t.Fatalf("settled close replay: %+v %v", link, err)
	}
	launcher := b.Host.Launcher.(*recordingLauncher)
	if len(wakes) != pa.MaxWorkContinuations+1 || len(launcher.closed) != 0 {
		t.Fatalf("review turns %v, closes %v", wakes, launcher.closed)
	}
	if _, err := b.AssistantMessageWork(ctx, q.Actor, r.ID, "After review", "settled"); err != nil {
		t.Fatalf("message to retained Session: %v", err)
	}
	after, _, err := b.Ledger.Record(ctx, r.ID)
	if err != nil || after.Landing == nil || after.Landing.State != model.LandingPending {
		t.Fatalf("landing at close: %+v %v", after.Landing, err)
	}
}

func TestBotWorkUnsentCorrectionKeepsTheReportOpen(t *testing.T) {
	b, ctx, _, q, _ := assistantBrokerFixture(t)
	r, secret, _ := startAssistantReview(t, b, ctx, q)
	sendAssistantRoundReport(t, b, ctx, r, secret, 1)
	termIO(b).OnType = func(context.Context, string, string) error { return terminal.Unsent{Why: "worker busy"} }
	if _, err := b.AssistantMessageWork(ctx, q.Actor, r.ID, "Continue.", "correction"); refusalCode(err) != "work_message_unsent" {
		t.Fatalf("definite refusal: %v", err)
	}
	current, _, err := b.Ledger.Record(ctx, r.ID)
	if err != nil || !current.AwaitingDispatcher() || current.AssistantReview.Pending != "" || current.ExpectedReportRound() != 1 {
		t.Fatalf("unsent correction advanced the report: %+v %v", current.AssistantReview, err)
	}
	termIO(b).OnType = func(context.Context, string, string) error { return nil }
	if result, err := b.AssistantMessageWork(ctx, q.Actor, r.ID, "Continue.", "correction"); err != nil || result.Stage != outboxsvc.StageDelivered {
		t.Fatalf("safe retry: %+v %v", result, err)
	}
}

func TestBotWorkAnUnknownCorrectionCanBeConfirmedByTheNextReport(t *testing.T) {
	b, ctx, _, q, _ := assistantBrokerFixture(t)
	r, secret, _ := startAssistantReview(t, b, ctx, q)
	sendAssistantRoundReport(t, b, ctx, r, secret, 1)
	calls := 0
	termIO(b).OnType = func(context.Context, string, string) error {
		calls++
		return errors.New("delivery not confirmed")
	}
	for range 2 {
		if _, err := b.AssistantMessageWork(ctx, q.Actor, r.ID, "Try again.", "unknown"); refusalCode(err) != "work_message_delivery_unconfirmed" {
			t.Fatalf("uncertain receipt: %v", err)
		}
	}
	if _, err := b.AssistantMessageWork(ctx, q.Actor, r.ID, "Try again.", "different"); pa.Code(err) != pa.OutcomeUnknown {
		t.Fatalf("uncertain correction with a new key: %v", err)
	}
	uncertainStatus, err := b.AssistantStatus(ctx, q.Actor, r.ID)
	if err != nil || !uncertainStatus.Link.DeliveryUnknown {
		t.Fatalf("status while delivery is unknown must expose DeliveryUnknown: %+v %v", uncertainStatus.Link, err)
	}
	sendAssistantRoundReport(t, b, ctx, r, secret, 2)
	after, _, err := b.Ledger.Record(ctx, r.ID)
	if err != nil || calls != 1 || !after.AwaitingDispatcher() || after.AssistantReview.Round != 2 ||
		after.AssistantReview.Pending != "" || after.AssistantReview.DeliveryUnknown {
		t.Fatalf("signed round did not confirm the correction: %+v, sends=%d, %v", after.AssistantReview, calls, err)
	}
	confirmedStatus, err := b.AssistantStatus(ctx, q.Actor, r.ID)
	if err != nil || confirmedStatus.Link.DeliveryUnknown {
		t.Fatalf("confirmed report did not clear DeliveryUnknown: %+v %v", confirmedStatus.Link, err)
	}
}

func TestBotWorkCloseRequestSettlesWithoutStoppingUnlandedWorker(t *testing.T) {
	b, ctx, _, q, _ := assistantBrokerFixture(t)
	r, secret, _ := startAssistantReview(t, b, ctx, q)
	sendAssistantRoundReport(t, b, ctx, r, secret, 1)
	for range 2 {
		link, err := b.AssistantCloseWork(ctx, q.Actor, r.ID, 1)
		if err != nil || link.State != pa.WorkCompleted || link.Landing != "pending" {
			t.Fatalf("review settlement: %+v %v", link, err)
		}
	}
	if closed := b.Host.Launcher.(*recordingLauncher).closed; len(closed) != 0 {
		t.Fatalf("settling review stopped an unlanded worker: %v", closed)
	}
}

func TestBotWorkRecoversTerminalProjectionWithoutAnotherReview(t *testing.T) {
	b, ctx, _, q, _ := assistantBrokerFixture(t)
	wakes := 0
	testBridge(b).OnWorkCompleted = func(context.Context, botsvc.AssistantWorkSnapshot) error { wakes++; return nil }
	r, secret, _ := startAssistantReview(t, b, ctx, q)
	sendAssistantRoundReport(t, b, ctx, r, secret, 1)
	testBridge(b).OnWorkChanged = func(context.Context, botsvc.AssistantWorkSnapshot) error { return errors.New("temporary failure") }
	if _, err := b.AssistantCloseWork(ctx, q.Actor, r.ID, 1); err != nil {
		t.Fatal(err)
	}
	if err := testSQLite(b.Ledger.Store).Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := store.Open(b.Ledger.Dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	var latest pa.WorkLink
	restarted := New(Config{
		Ledger: &brokerstate.TaskLedger{
			Store:     newTestStoreRepos(reopened),
			Resources: resourcesvc.Service{Projects: projects.BrokerProjects{}, FS: brokerfs.Resources{}, Tasks: b.Ledger.Resources.Tasks, Git: b.Ledger.Resources.Git},
			Dir:       b.Ledger.Dir,
		},
		Host: brokerstate.SessionHost{
			Live: b.Host.Live,
		},
		Bots: &botsvc.Service[brokerstate.Record]{AssistantBridge: &botsvc.AssistantBridgeFuncs{
			OnWorkCompleted: testBridge(b).OnWorkCompleted,
			OnWorkChanged: func(_ context.Context, snapshot botsvc.AssistantWorkSnapshot) error {
				latest = snapshot.Link
				return nil
			},
		}},
	})
	restarted.Beat.Pass(ctx)
	if latest.State != pa.WorkCompleted || latest.ReviewEndReason != assistantReviewClosed || wakes != 1 {
		t.Fatalf("terminal update recovery: %+v; review turns %d", latest, wakes)
	}
}

func TestBotWorkAwaitingSurvivesRestartAndRecordsWorkerLoss(t *testing.T) {
	b, ctx, _, q, _ := assistantBrokerFixture(t)
	testBridge(b).OnWorkCompleted = func(context.Context, botsvc.AssistantWorkSnapshot) error {
		return &pa.Failure{Code: pa.CapacityFull, Field: "active_bots"}
	}
	r, secret, worker := startAssistantReview(t, b, ctx, q)
	sendAssistantRoundReport(t, b, ctx, r, secret, 1)
	if err := testSQLite(b.Ledger.Store).Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := store.Open(b.Ledger.Dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	var reviews int
	restarted := New(Config{
		Ledger: &brokerstate.TaskLedger{
			Store:     newTestStoreRepos(reopened),
			Resources: resourcesvc.Service{Projects: projects.BrokerProjects{}, FS: brokerfs.Resources{}, Tasks: b.Ledger.Resources.Tasks, Git: b.Ledger.Resources.Git},
			Dir:       b.Ledger.Dir,
		},
		Host: brokerstate.SessionHost{
			Launcher: b.Host.Launcher,
			Live:     b.Host.Live,
		},
		Bots: &botsvc.Service[brokerstate.Record]{AssistantAuthority: b.Bots.AssistantAuthority,
			AssistantBridge: &botsvc.AssistantBridgeFuncs{
				OnWorkChanged: testBridge(b).OnWorkChanged,
				OnWorkCompleted: func(_ context.Context, snapshot botsvc.AssistantWorkSnapshot) error {
					reviews++
					if snapshot.Link.State != pa.WorkAwaitingDispatcher || snapshot.Link.ReportRound != 1 || snapshot.Result != "Worker result." {
						t.Errorf("recovered report: %+v", snapshot)
					}
					return nil
				},
			}},
	})
	if _, err := nextconfig.Open(b.Ledger.Dir).Set(map[string]any{"bot_work_continuation": false}); err != nil {
		t.Fatal(err)
	}
	restarted.Beat.Pass(ctx)
	restarted.Beat.Pass(ctx)
	s, err := restarted.AssistantStatus(ctx, q.Actor, r.ID)
	if err != nil || s.Link.State != pa.WorkAwaitingDispatcher || reviews != 1 {
		t.Fatalf("restarted with %+v, reviews = %d, err = %v", s, reviews, err)
	}
	restarted.Beat.Reading = func(context.Context) session.Inventory {
		return session.Inventory{Sources: map[string]bool{"tmux": true}}
	}
	restarted.Host.Live = func(context.Context) []session.Session { return nil }
	restarted.Beat.Pass(ctx)
	s, err = restarted.AssistantStatus(ctx, q.Actor, r.ID)
	if err != nil || s.Link.State != pa.WorkCompleted || s.Link.ReviewEndReason != assistantReviewSessionEnded ||
		s.Link.WorkerSession != worker.ConversationID || s.Link.ReportRound != 1 || reviews != 1 {
		t.Fatalf("closed worker: %+v, reviews = %d, err = %v", s, reviews, err)
	}
	if len(b.Host.Launcher.(*recordingLauncher).closed) != 0 {
		t.Fatal("attempted to close a gone terminal")
	}
}

func TestBotWorkReviewDeadlineLeavesTheUnlandedWorkerAndBranch(t *testing.T) {
	b, ctx, _, q, _ := assistantBrokerFixture(t)
	r, secret, _ := startAssistantReview(t, b, ctx, q)
	pending := filepath.Join(r.Worktree.Path, "a.go")
	if err := os.WriteFile(pending, []byte("package a\n// In progress.\n"), 0600); err != nil {
		t.Fatal(err)
	}
	sendAssistantRoundReport(t, b, ctx, r, secret, 1)
	inv, err := b.Maintenance.ReadInventory(ctx, r.ProjectDir, nil)
	if err != nil || len(inv.Live) != 1 || inv.Live[0].Branch != r.Worktree.Branch || len(inv.Droppable) != 0 {
		t.Fatalf("worktree audit while awaiting: %+v %v", inv, err)
	}
	s, err := b.AssistantStatus(ctx, q.Actor, r.ID)
	if err != nil || s.Link.ReviewDeadline.IsZero() {
		t.Fatalf("report deadline: %+v %v", s, err)
	}
	b.Ledger.Clock = func() time.Time { return s.Link.ReviewDeadline }
	if p := b.Beat.Pass(ctx); p.TimedOut != 1 {
		t.Fatalf("timeout pass: %+v", p)
	}
	r, _, err = b.Ledger.Record(ctx, r.ID)
	closed := b.Host.Launcher.(*recordingLauncher).closed
	if err != nil || r.State != model.StateSuccess || r.AssistantReview.EndReason != assistantReviewTimeout ||
		r.Landing == nil || r.Landing.State != model.LandingPending ||
		len(closed) != 0 {
		t.Fatalf("expired: %+v, closes %v, error %v", r, closed, err)
	}
	if _, err := os.Stat(pending); err != nil {
		t.Fatal("unlanded worktree was lost:", err)
	}
	if exists, known := b.Ledger.Resources.Git.BranchExists(ctx, r.Worktree.Repository, r.Worktree.Branch); !known || !exists {
		t.Fatal("unlanded branch was lost")
	}
	if owner, err := b.ResourceService().Owner(ctx, "task", r.ID); err != nil || !owner.Complete || !owner.OutputsSaved {
		t.Fatalf("cleanup cannot see the saved round report: %+v %v", owner, err)
	}
	inv, err = b.Maintenance.ReadInventory(ctx, r.ProjectDir, nil)
	if err != nil || len(inv.Live) != 0 || len(inv.Unlanded) != 1 || inv.Unlanded[0].Branch != r.Worktree.Branch || len(inv.Droppable) != 0 {
		t.Fatalf("worktree audit after timeout: %+v %v", inv, err)
	}
}

func TestBotWorkReportAndCloseCannotBothAdvanceTheRound(t *testing.T) {
	b, ctx, _, q, _ := assistantBrokerFixture(t)
	r, secret, _ := startAssistantReview(t, b, ctx, q)
	sendAssistantRoundReport(t, b, ctx, r, secret, 1)
	var typed atomic.Int64
	termIO(b).OnType = func(context.Context, string, string) error { typed.Add(1); return nil }
	var sendErr, closeErr error
	var group sync.WaitGroup
	group.Go(func() { _, sendErr = b.AssistantMessageWork(ctx, q.Actor, r.ID, "Continue.", "race") })
	group.Go(func() { _, closeErr = b.AssistantCloseWork(ctx, q.Actor, r.ID, 1) })
	group.Wait()
	switch {
	case sendErr == nil && (pa.Code(closeErr) == pa.WorkStillExecuting || pa.Code(closeErr) == pa.ContextStale || pa.Code(closeErr) == pa.OutcomeUnknown) && typed.Load() == 1:
	case closeErr == nil && pa.Code(sendErr) == pa.Expired && typed.Load() == 0:
	default:
		t.Fatalf("send=%v close=%v typed=%d", sendErr, closeErr, typed.Load())
	}
}

func TestFinishedBotWorkAcceptsLateCloseDecision(t *testing.T) {
	b, ctx, _, q, _ := assistantBrokerFixture(t)
	r, secret, worker := startAssistantReview(t, b, ctx, q)
	sendAssistantRoundReport(t, b, ctx, r, secret, 1)
	if _, err := b.AssistantCloseWork(ctx, q.Actor, r.ID, 1); err != nil {
		t.Fatal(err)
	}
	dir := b.Ledger.Resources.Tasks.Path(r.ID)
	draft, err := json.Marshal(map[string]any{
		"clawdline_protocol": brokerstate.Protocol, "task_id": r.ID, "status": "success",
		"summary": "Nothing else to do.", "close": session.ReportClose{Decision: "ready"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "report-2.json.tmp"), draft, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := taskdir.FinishReport(dir, 2); err != nil {
		t.Fatal(err)
	}
	if err := b.CompleteReport(ctx, r.ID, secret, 2); err != nil {
		t.Fatalf("late signed close report: %v", err)
	}
	check := func(want string) {
		t.Helper()
		got, _, err := b.Ledger.Record(ctx, r.ID)
		if err != nil || got.State != model.StateSuccess || got.Result.ReportRound != 1 ||
			got.Result.Summary != "Worker result." || got.Result.CloseDecision().Decision != want {
			t.Fatalf("late close decision did not preserve the settled result: %+v %v", got.Result, err)
		}
	}
	check("ready")
	keep := session.ReportClose{Decision: "keep", Reason: "Waiting for follow-up."}
	if _, err := b.ReportSessionDeliveryWithClose(ctx, worker.ID, "Keep the Session for follow-up.", "", contract.BrokerSessionDeliveryLanding{}, keep); err == nil {
		t.Fatal("the machine-wide report changed a task without its credential")
	}
	if err := b.AmendWorkerClose(ctx, r.ID, strings.Repeat("0", len(secret)), keep, 0); err == nil {
		t.Fatal("the wrong task credential was accepted")
	}
	check("ready")
	if err := b.AmendWorkerClose(ctx, r.ID, secret, keep, 0); err != nil {
		t.Fatal(err)
	}
	check("keep")
	if err := b.CompleteReport(ctx, r.ID, secret, 2); err != nil {
		t.Fatalf("replay: %v", err)
	}
	check("keep")
}

func TestDelayedCloseReportCannotCoverNewBotInput(t *testing.T) {
	b, ctx, _, q, _ := assistantBrokerFixture(t)
	r, secret, _ := startAssistantReview(t, b, ctx, q)
	sendAssistantRoundReport(t, b, ctx, r, secret, 1)
	if _, err := b.AssistantCloseWork(ctx, q.Actor, r.ID, 1); err != nil {
		t.Fatal(err)
	}
	dir := b.Ledger.Resources.Tasks.Path(r.ID)
	body := fmt.Sprintf(`{"clawdline_protocol":1,"task_id":%q,"status":"success","summary":"Old ready","close":{"decision":"ready"}}`, r.ID)
	if err := os.WriteFile(filepath.Join(dir, "report-2.json.tmp"), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	var priorRevision int64
	if _, err := taskdir.FinishReportAtInput(dir, 2, &priorRevision); err != nil {
		t.Fatal(err)
	}
	termIO(b).OnType = func(context.Context, string, string) error { return nil }
	if _, err := b.AssistantMessageWork(ctx, q.Actor, r.ID, "Start a follow-up.", "follow-up-to-completed-work"); err != nil {
		t.Fatal(err)
	}
	laterRevision := int64(1)
	if _, err := taskdir.FinishReportAtInput(dir, 2, &laterRevision); err != nil {
		t.Fatal(err)
	}
	err := b.CompleteReport(ctx, r.ID, secret, 2)
	var refusal model.Refusal
	if !errors.As(err, &refusal) || refusal.Extra["field"] != "input_revision" {
		t.Fatalf("delayed signed report was not refused as stale: %v", err)
	}
	if err := b.AmendWorkerClose(ctx, r.ID, secret, session.ReportClose{Decision: "ready"}, priorRevision); err == nil {
		t.Fatal("delayed direct report was accepted after new input")
	}
	got, _, err := b.Ledger.Record(ctx, r.ID)
	if err != nil || got.CloseAmendmentRound != 0 || got.WorkInputRevision != 1 ||
		got.ReportedInputRevision != 0 || got.Result.CloseDecision().Decision == "ready" {
		t.Fatalf("old receipt changed close eligibility: %+v %v", got.Result, err)
	}
	if err := b.AmendWorkerClose(ctx, r.ID, secret, session.ReportClose{Decision: "ready"}, laterRevision); err != nil {
		t.Fatalf("current close decision failed: %v", err)
	}
}
