//go:build darwin || linux

package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/sainteye/clawdline/internal/adapters/brokerfs"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/usagestore"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/app/taskresources"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/taskresource"
)

// A callback is a command the daemon runs for a root and reports on when it
// exits. These run real processes: a callback that only pretends to run
// proves nothing about the process group it has to stop.

func callbackRequest(t *testing.T, id string, argv ...string) dispatchsvc.CallbackRequest {
	t.Helper()
	return dispatchsvc.CallbackRequest{
		TaskID: id, Title: "The wait is over", Argv: argv, Dir: t.TempDir(), TimeoutMinutes: 5,
		Root: model.RootRef{SessionID: rootConversation, Assistant: "claude"},
	}
}

// settledWithin waits for the callback to end on its own.
func settledWithin(t *testing.T, b *Broker, ctx context.Context, id string, d time.Duration) brokerstate.Record {
	t.Helper()
	deadline := time.Now().Add(d)
	for {
		r, _, err := b.Ledger.Record(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if r.State.Terminal() && !b.Dispatch.StartOpen(ctx, id) {
			return r
		}
		if time.Now().After(deadline) {
			t.Fatalf("callback %s is still %s after %s", id, r.State, d)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// alive reports whether a process group still has a member.
func alive(pgid int) bool { return syscall.Kill(-pgid, 0) == nil }

func TestACallbackSettlesOnItsExitAndOwesItsRootANotice(t *testing.T) {
	for _, tc := range []struct {
		name  string
		argv  []string
		state model.State
		head  string
		last  string
	}{
		{"success", []string{"sh", "-c", "echo deployed"}, model.StateSuccess, "exit 0 after", "deployed"},
		{"failure", []string{"sh", "-c", "echo first; echo the stamp never matched; exit 3"}, model.StateFailure, "exit 3 after", "the stamp never matched"},
		{"no such command", []string{"/nonexistent/clawdline-callback-test"}, model.StateFailure, "exit 127 after", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, ctx := newTestBroker(t)
			id := "c0000000-0000-4000-8000-000000000001"
			out, err := b.Dispatch.StartCallback(ctx, callbackRequest(t, id, tc.argv...))
			if err != nil {
				t.Fatal(err)
			}
			// The answer is the task as it stands once the start has run: a
			// command that ends before the answer is read back — dash reports
			// a missing command in about a millisecond — is already settled,
			// and `clawdline callback` prints that ending instead of "end
			// your turn".
			if (out.Record.State != model.StateBriefed && out.Record.State != tc.state) || out.Record.Callback == nil ||
				out.Record.Kind != dispatchsvc.TaskKindCallback || out.Record.Callback.Intent != dispatchsvc.CallbackIntentWait {
				t.Fatalf("started as %+v", out.Record)
			}
			if out.Record.Callback.CallingSessionID == "" || out.Record.Callback.CallingSessionID != out.Record.RootTerminalID {
				t.Fatalf("callback caller %q, resolved session %q", out.Record.Callback.CallingSessionID, out.Record.RootTerminalID)
			}
			r := settledWithin(t, b, ctx, id, 10*time.Second)
			if r.Callback.CallingSessionID != out.Record.Callback.CallingSessionID {
				t.Fatalf("stored callback caller %q, want %q", r.Callback.CallingSessionID, out.Record.Callback.CallingSessionID)
			}
			if r.State != tc.state {
				t.Fatalf("state %s, want %s: %s", r.State, tc.state, r.Verdict)
			}
			if !strings.HasPrefix(r.Verdict, tc.head) || !strings.Contains(r.Verdict, tc.last) {
				t.Fatalf("verdict %q does not start %q and carry %q", r.Verdict, tc.head, tc.last)
			}
			if r.Notice == nil {
				t.Fatal("a settled callback owes its root a notice and has none")
			}
			if got := b.Beat.FinishedLine(r, r.Notice.ID); !strings.HasPrefix(got, "callback "+id[:8]+" finished: "+string(tc.state)) {
				t.Fatalf("notice line %q", got)
			}
			if changed, err := b.Beat.Acknowledge(ctx, id, r.Notice.ID); err != nil || !changed {
				t.Fatalf("first result read was changed=%v, err=%v", changed, err)
			}
			if changed, err := b.Beat.Acknowledge(ctx, id, r.Notice.ID); err != nil || changed {
				t.Fatalf("repeated result read was changed=%v, err=%v", changed, err)
			}
			if r.Callback.Exit == nil {
				t.Fatal("the exit status was not recorded")
			}
		})
	}
}

func TestTerminalCallbackRunsInResolvedWorkingDirectory(t *testing.T) {
	b, ctx := newTestBroker(t)
	dir, outside := t.TempDir(), t.TempDir()
	nested := filepath.Join(outside, "nested")
	if err := os.Mkdir(nested, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(nested, link); err != nil {
		t.Fatal(err)
	}

	req := callbackRequest(t, dispatchsvc.NewUUID(), "sh", "-c", "printf actual-cwd > result")
	req.Dir = link + string(filepath.Separator) + ".."
	if _, err := b.Dispatch.StartCallback(ctx, req); err != nil {
		t.Fatal(err)
	}
	if r := settledWithin(t, b, ctx, req.TaskID, 10*time.Second); r.State != model.StateSuccess {
		t.Fatalf("callback settled as %s: %s", r.State, r.Verdict)
	}
	observed, err := os.ReadFile(filepath.Join(outside, "result"))
	if err != nil || string(observed) != "actual-cwd" {
		t.Fatalf("callback did not execute in the resolved directory: %q, %v", observed, err)
	}
	conflict := req
	conflict.Dir = dir
	if _, err := b.Dispatch.StartCallback(ctx, conflict); refusalCode(err) != "callback_conflict" {
		t.Fatalf("the lexical parent replay got %v, want callback_conflict", err)
	}
	if replay, err := b.Dispatch.StartCallback(ctx, req); err != nil || !replay.Replayed {
		t.Fatalf("same working directory did not replay: %+v, %v", replay, err)
	}
}

func TestTheSameCallbackStartedTwiceRunsOnce(t *testing.T) {
	b, ctx := newTestBroker(t)
	id := "c0000000-0000-4000-8000-000000000002"
	req := callbackRequest(t, id, "sh", "-c", "echo once >> ran")
	if _, err := b.Dispatch.StartCallback(ctx, req); err != nil {
		t.Fatal(err)
	}
	again, err := b.Dispatch.StartCallback(ctx, req)
	if err != nil || !again.Replayed {
		t.Fatalf("the retry was %+v, %v; want a replay", again, err)
	}
	req.Intent = dispatchsvc.CallbackIntentHeavy
	if _, err := b.Dispatch.StartCallback(ctx, req); refusalCode(err) != "intent_conflict" {
		t.Fatalf("a changed intent was replayed: %v", err)
	}
	settledWithin(t, b, ctx, id, 10*time.Second)
	raw, _ := os.ReadFile(filepath.Join(req.Dir, "ran"))
	if string(raw) != "once\n" {
		t.Fatalf("the command ran %q", raw)
	}
}

func TestACallbackIsRefusedBeforeAnythingStarts(t *testing.T) {
	b, ctx := newTestBroker(t)
	id := "c0000000-0000-4000-8000-000000000003"
	for _, tc := range []struct {
		name string
		edit func(*dispatchsvc.CallbackRequest)
		code string
	}{
		{"no command", func(r *dispatchsvc.CallbackRequest) { r.Argv = nil }, "bad_task"},
		{"too many words", func(r *dispatchsvc.CallbackRequest) {
			r.Argv = make([]string, brokerstate.MaxCallbackArgs+1)
			r.Argv[0] = "true"
		}, "bad_task"},
		{"too long", func(r *dispatchsvc.CallbackRequest) {
			r.Argv = []string{"echo", strings.Repeat("x", brokerstate.CallbackCommandLimit)}
		}, "bad_task"},
		{"a credential in env", func(r *dispatchsvc.CallbackRequest) { r.Env = map[string]string{"GITHUB_TOKEN": "x"} }, "bad_task"},
		{"relative dir", func(r *dispatchsvc.CallbackRequest) { r.Dir = "here" }, "bad_task"},
		{"long timeout", func(r *dispatchsvc.CallbackRequest) { r.TimeoutMinutes = 241 }, "bad_task"},
		{"no root", func(r *dispatchsvc.CallbackRequest) { r.Root.SessionID = "" }, "root_session_required"},
		{"unknown intent", func(r *dispatchsvc.CallbackRequest) { r.Intent = "something-else" }, "bad_task"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := callbackRequest(t, id, "touch", "ran")
			tc.edit(&req)
			_, err := b.Dispatch.StartCallback(ctx, req)
			if got := refusalCode(err); got != tc.code {
				t.Fatalf("refusal %q (%v), want %q", got, err, tc.code)
			}
			if _, _, err := b.Ledger.Record(ctx, id); !isNotFound(err) {
				t.Fatalf("a refused callback left a task: %v", err)
			}
		})
	}
}

func TestADispatchCannotCallItselfACallback(t *testing.T) {
	b, _ := newTestBroker(t)
	id := "c0000000-0000-4000-8000-000000000004"
	root, _ := json.Marshal(map[string]any{"session_id": rootConversation, "assistant": "claude"})
	p, claims := 1, []string{}
	_, err := b.Dispatch.Admit(id, draft{Protocol: &p, TaskID: id, Assistant: "claude", ProjectDir: t.TempDir(), Kind: dispatchsvc.TaskKindCallback,
		Title: "Do the thing", Instructions: "Do it", Claims: &claims, Root: (*json.RawMessage)(&root)}, false, false)
	if refusalCode(err) != "bad_task" {
		t.Fatalf("a dispatch of kind callback was %v; it has no command for the daemon to run and must be refused", err)
	}
}

func TestCallbacksHaveTheirOwnCapAndTakeNoChildSlot(t *testing.T) {
	b, ctx := newTestBroker(t)
	b.Dispatch.MaxChildren = 1
	for i := 0; i < brokerstate.MaxCallbacksPerRoot; i++ {
		r := brokerstate.Record{
			Protocol: brokerstate.Protocol, ID: "c1000000-0000-4000-8000-00000000000" + string(rune('0'+i)), Assistant: "claude",
			Kind: dispatchsvc.TaskKindCallback, Title: "t", State: model.StateBriefed, CreatedAt: time.Now(), Claims: []string{},
			Root:     &model.RootRef{SessionID: rootConversation, Assistant: "claude"},
			Callback: &model.Callback{Argv: []string{"true"}, Dir: t.TempDir()},
		}
		if err := b.Ledger.Save(ctx, r, brokerstate.HashSecret("s"), "task.queued"); err != nil {
			t.Fatal(err)
		}
	}
	_, err := b.Dispatch.StartCallback(ctx, callbackRequest(t, "c0000000-0000-4000-8000-000000000005", "true"))
	if got := refusalCode(err); got != "callback_capacity" {
		t.Fatalf("callback %d was %q, want callback_capacity", brokerstate.MaxCallbacksPerRoot+1, got)
	}
	live, err := b.Ledger.LiveTasks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(childrenOf(live)); n != 0 {
		t.Fatalf("%d running callbacks count as %d children", brokerstate.MaxCallbacksPerRoot, n)
	}
}

func TestCancellingACallbackStopsItsWholeProcessGroup(t *testing.T) {
	b, ctx := newTestBroker(t)
	id := "c0000000-0000-4000-8000-000000000006"
	// The grandchild is what a deploy script leaves behind.
	if _, err := b.Dispatch.StartCallback(ctx, callbackRequest(t, id, "sh", "-c", "sleep 60 & sleep 60")); err != nil {
		t.Fatal(err)
	}
	r, _, _ := b.Ledger.Record(ctx, id)
	if r.Callback.PGID == 0 || !alive(r.Callback.PGID) {
		t.Fatalf("not running: %+v", r.Callback)
	}
	if _, err := b.Dispatch.CancelTask(ctx, id, "wrong target", "", dispatchsvc.CancelCaller{Person: true, Principal: "local"}); err != nil {
		t.Fatal(err)
	}
	r = settledWithin(t, b, ctx, id, 10*time.Second)
	if r.State != model.StateCancelled {
		t.Fatalf("state %s after cancel", r.State)
	}
	deadline := time.Now().Add(10 * time.Second)
	for alive(r.Callback.PGID) {
		if time.Now().After(deadline) {
			t.Fatalf("process group %d outlived its cancel", r.Callback.PGID)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestACallbackPastItsTimeoutIsStopped(t *testing.T) {
	b, ctx := newTestBroker(t)
	id := "c0000000-0000-4000-8000-000000000007"
	req := callbackRequest(t, id, "sleep", "60")
	req.TimeoutMinutes = 1
	if _, err := b.Dispatch.StartCallback(ctx, req); err != nil {
		t.Fatal(err)
	}
	r, _, _ := b.Ledger.Record(ctx, id)
	later := time.Now().Add(2 * time.Minute)
	b.Ledger.Clock = func() time.Time { return later }
	if !b.Dispatch.TendCallback(ctx, r) {
		t.Fatal("the beat did not settle a callback past its timeout")
	}
	r = settledWithin(t, b, ctx, id, time.Second)
	if r.State != model.StateTimeout || !strings.HasPrefix(r.Verdict, "stopped at its 1-minute timeout") {
		t.Fatalf("%s: %q", r.State, r.Verdict)
	}
	if r.Notice == nil || !strings.HasPrefix(b.Beat.FinishedLine(r, r.Notice.ID), "callback "+id[:8]+" finished: timeout") {
		t.Fatalf("timeout has no actionable completion notice: %+v", r.Notice)
	}
	if changed, err := b.Beat.Acknowledge(ctx, id, r.Notice.ID); err != nil || !changed {
		t.Fatalf("timeout result read was changed=%v, err=%v", changed, err)
	}
	if changed, err := b.Beat.Acknowledge(ctx, id, r.Notice.ID); err != nil || changed {
		t.Fatalf("repeated timeout read was changed=%v, err=%v", changed, err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for alive(r.Callback.PGID) {
		if time.Now().After(deadline) {
			t.Fatal("the command outlived its timeout")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// stranded is a callback a daemon recorded and then stopped watching: the
// record is live, and its directory is whatever the run left.
func stranded(t *testing.T, b *Broker, ctx context.Context, id string, pid int) (brokerstate.Record, callbackFiles) {
	t.Helper()
	r := brokerstate.Record{
		Protocol: brokerstate.Protocol, ID: id, Assistant: "claude", Kind: dispatchsvc.TaskKindCallback, Title: "t", State: model.StateBriefed,
		CreatedAt: time.Now().Add(-time.Hour), Claims: []string{}, TimeoutMinutes: 240,
		Root:     &model.RootRef{SessionID: rootConversation, Assistant: "claude"},
		Callback: &model.Callback{Argv: []string{"true"}, Dir: t.TempDir(), PID: pid, PGID: pid},
		Dir:      b.Ledger.Resources.Tasks.Path(id),
	}
	if err := os.MkdirAll(r.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := b.Ledger.Save(ctx, r, brokerstate.HashSecret("s"), "task.queued"); err != nil {
		t.Fatal(err)
	}
	return r, callbackFiles{Dir: r.Dir}
}

func TestARestartedDaemonSettlesACallbackFromItsExitFile(t *testing.T) {
	b, ctx := newTestBroker(t)
	id := "c0000000-0000-4000-8000-000000000008"
	r, files := stranded(t, b, ctx, id, 999999)
	_ = os.WriteFile(files.Attempt(), []byte("x"), 0o600)
	_ = os.WriteFile(files.Log(), []byte("pushed\nall green\n"), 0o600)
	_ = os.WriteFile(files.Exit(), []byte("0"), 0o600)
	if !b.Dispatch.TendCallback(ctx, r) {
		t.Fatal("the beat did not settle from the exit file")
	}
	r, _, _ = b.Ledger.Record(ctx, id)
	if r.State != model.StateSuccess || !strings.Contains(r.Verdict, "all green") {
		t.Fatalf("%s: %q", r.State, r.Verdict)
	}
}

// The attempt marker is on disk and there is no exit status: whatever became
// of the command, a recovery must not run a deploy a second time.
func TestAnAttemptedCallbackWithNoExitIsNeverRunAgain(t *testing.T) {
	b, ctx := newTestBroker(t)
	id := "c0000000-0000-4000-8000-000000000009"
	r, files := stranded(t, b, ctx, id, 0)
	_ = os.WriteFile(files.Attempt(), []byte("x"), 0o600)
	got := b.Dispatch.RunCallbackStart(ctx, ledger.Effect{Kind: dispatchsvc.EffectCallbackStart, Subject: id})
	if _, err := os.Stat(files.Pid()); err == nil {
		t.Fatalf("the command was started again: %s", got.Outcome)
	}
	r, _, _ = b.Ledger.Record(ctx, id)
	if r.State != model.StateFailure || !strings.HasPrefix(r.Verdict, "outcome unknown") || r.Callback.NotStarted {
		t.Fatalf("%s: %q", r.State, r.Verdict)
	}
}

// Exercise the handler with an expiring attempt context, then persist its
// outcome through the same independent record context used by runEffect.
// No production timeout needs to elapse to reproduce a lost admission verdict.
func TestCallbackResourceRefusalKeepsItsDurableCause(t *testing.T) {
	for _, phase := range []string{"admission deadline", "allocation deadline", "shared cache refusal", "recovered refusal"} {
		t.Run(phase, func(t *testing.T) {
			b, ctx := newTestBroker(t)
			enableTestResources(t, b)
			id := "c0000000-0000-4000-8000-000000000021"
			req := callbackRequest(t, id, "sh", "-c", "touch should-not-run")
			req.Intent = dispatchsvc.CallbackIntentHeavy
			r := brokerstate.Record{Protocol: brokerstate.Protocol, ID: id, Assistant: "claude", Kind: dispatchsvc.TaskKindCallback,
				Title: req.Title, State: model.StateBriefed, CreatedAt: time.Now(), TimeoutMinutes: 5,
				Dir: b.Ledger.Resources.Tasks.Path(id), ProjectDir: req.Dir, Claims: []string{}, Root: &req.Root,
				Callback: &model.Callback{Intent: req.Intent, Argv: req.Argv, Dir: req.Dir}}
			if err := os.MkdirAll(r.Dir, 0o700); err != nil {
				t.Fatal(err)
			}
			ids, err := b.Ledger.Create(ctx, r, "", ledger.Effect{Kind: dispatchsvc.EffectCallbackStart, Subject: id})
			if err != nil {
				t.Fatal(err)
			}
			if phase == "recovered refusal" {
				if _, err := testSQLite(b.Ledger.Store).Tasks.Outbox.StartEffect(ctx, ids[0]); err != nil {
					t.Fatal(err)
				}
			}
			e, err := testSQLite(b.Ledger.Store).Tasks.Outbox.StartEffect(ctx, ids[0])
			if err != nil {
				t.Fatal(err)
			}
			attempt := ctx
			wantCause := "resource_measurement_unknown"
			if strings.HasSuffix(phase, "deadline") {
				var cancel context.CancelFunc
				attempt, cancel = context.WithTimeout(ctx, 20*time.Millisecond)
				defer cancel()
			}
			b.Ledger.Resources.Managed.OtherUsage = func(context.Context) (taskresource.Usage, error) {
				return taskresource.Usage{Known: true}, nil
			}
			switch phase {
			case "admission deadline":
				wantCause = "resource_measurement_interrupted"
				b.Ledger.Resources.Managed.OtherUsage = func(c context.Context) (taskresource.Usage, error) {
					<-c.Done()
					return taskresource.Usage{}, c.Err()
				}
			case "shared cache refusal":
				wantCause = "resource_identity_changed"
				// A registered row with a conflicting owner reaches a late preparation
				// error whose returned Record is empty; retain the original task ID.
				project, err := filepath.EvalSymlinks(req.Dir)
				if err != nil {
					t.Fatal(err)
				}
				owner := taskresource.Owner{Kind: "shared_go", ID: uuid.NewSHA1(uuid.NameSpaceURL, []byte(project)).String(), Project: t.TempDir()}
				originalOwner := b.Ledger.Resources.Managed.Owner
				seeded := false
				b.Ledger.Resources.Managed.Owner = func(c context.Context, kind, id string) (taskresources.OwnerState, error) {
					if !seeded {
						seeded = true // admission has passed; inject before cache attachment
						resourceID := uuid.NewString()
						if err := usagestore.NewResource(testSQLite(b.Ledger.Store).DB()).RegisterTaskResource(ctx, taskresource.Resource{
							ID: resourceID, RelativePath: resourceID, Generation: uuid.NewString(), Owner: owner,
							Identity: "injected-conflict", Class: taskresource.Cache, CreatedAt: time.Now().Unix(),
						}); err != nil {
							t.Fatal(err)
						}
					}
					return originalOwner(c, kind, id)
				}
			default:
				b.Ledger.Resources.Managed.Owner = func(c context.Context, _, _ string) (taskresources.OwnerState, error) {
					if phase == "allocation deadline" {
						<-c.Done()
					}
					return taskresources.OwnerState{}, errors.New(wantCause)
				}
			}
			res := b.Dispatch.RunCallbackStart(attempt, e)
			if strings.HasSuffix(phase, "deadline") && !errors.Is(attempt.Err(), context.DeadlineExceeded) {
				t.Fatalf("attempt did not expire: %v", attempt.Err())
			}
			if err := b.Ledger.Outbox.Finish(attempt, b.Ledger.Store.EffectStore(), b.effectHooks(), e, res); err != nil {
				t.Fatal(err)
			}
			// Read a fresh SQLite handle, rather than trusting the handler's
			// return value or an in-memory copy of the task.
			reopened, err := store.Open(b.Ledger.Dir)
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close()
			restarted := New(Config{
				Ledger: &brokerstate.TaskLedger{
					Store:     newTestStoreRepos(reopened),
					Resources: resourcesvc.Service{Projects: projects.BrokerProjects{}, FS: brokerfs.Resources{}, Tasks: b.Ledger.Resources.Tasks},
					Dir:       b.Ledger.Dir,
				},
			})
			got, _, err := restarted.Ledger.Record(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			if got.State != model.StateFailure || !strings.HasPrefix(got.Verdict, "resource_admission_refused: ") || !strings.Contains(got.Verdict, wantCause) {
				t.Fatalf("durable task lost source cause %q: %s: %q", wantCause, got.State, got.Verdict)
			}
			if got.Callback.NotStarted != (phase != "recovered refusal") || got.Callback.PID != 0 || !got.Callback.StartedAt.IsZero() {
				t.Fatalf("incorrect launch evidence: %+v", got.Callback)
			}
			effects, err := reopened.Tasks.Outbox.Effects(ctx, dispatchsvc.EffectCallbackStart, id)
			if err != nil || len(effects) != 1 || effects[0].State != ledger.EffectDone || !strings.Contains(effects[0].Outcome, wantCause) {
				t.Fatalf("durable effect lost source cause: %+v, %v", effects, err)
			}
			if replay, err := restarted.Dispatch.StartCallback(ctx, req); err != nil || !replay.Replayed {
				t.Fatalf("same ID was not replayed: %+v, %v", replay, err)
			}
			if replay := restarted.Dispatch.RunCallbackStart(ctx, e); replay.State != ledger.EffectDone {
				t.Fatalf("settled start was retried: %+v", replay)
			}
			restarted.RecoverEffects(ctx)
			b.Dispatch.TendCallback(ctx, r) // even an old beat snapshot cannot replace the verdict
			again, _, err := restarted.Ledger.Record(ctx, id)
			if err != nil || again.State != got.State || again.Verdict != got.Verdict || !again.FinishedAt.Equal(got.FinishedAt) || again.Notice.ID != got.Notice.ID {
				t.Fatalf("terminal receipt changed: %+v, %v", again, err)
			}
			afterEffects, err := reopened.Tasks.Outbox.Effects(ctx, dispatchsvc.EffectCallbackStart, id)
			if err != nil || len(afterEffects) != 1 || afterEffects[0].Attempts != effects[0].Attempts || afterEffects[0].Outcome != effects[0].Outcome {
				t.Fatalf("start effect was repeated or replaced: %+v, %v", afterEffects, err)
			}
			for _, path := range []string{filepath.Join(req.Dir, "should-not-run"), (callbackFiles{Dir: r.Dir}).Attempt(), (callbackFiles{Dir: r.Dir}).Pid()} {
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Fatalf("command launch evidence exists at %s: %v", path, err)
				}
			}
		})
	}
}

func TestCallbackResourceRefusalPreservesConcurrentCancellation(t *testing.T) {
	b, ctx := newTestBroker(t)
	enableTestResources(t, b)
	id := "c0000000-0000-4000-8000-000000000022"
	b.Ledger.Resources.Managed.Owner = func(context.Context, string, string) (taskresources.OwnerState, error) {
		if _, err := b.Dispatch.Settle(ctx, id, model.StateCancelled, "cancelled during resource preparation", nil); err != nil {
			t.Fatal(err)
		}
		return taskresources.OwnerState{}, errors.New("resource_measurement_unknown")
	}
	req := callbackRequest(t, id, "sh", "-c", "touch should-not-run")
	out, err := b.Dispatch.StartCallback(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if out.Record.State != model.StateCancelled || out.Record.Verdict != "cancelled during resource preparation" || out.Record.Callback.NotStarted {
		t.Fatalf("cancellation was replaced by resource failure: %+v", out.Record)
	}
	effects, err := testSQLite(b.Ledger.Store).Tasks.Outbox.Effects(ctx, dispatchsvc.EffectCallbackStart, id)
	if err != nil || len(effects) != 1 || effects[0].State != ledger.EffectDone {
		t.Fatalf("settled cancellation left a failed start effect: %+v, %v", effects, err)
	}
	if _, err := os.Stat(filepath.Join(req.Dir, "should-not-run")); !os.IsNotExist(err) {
		t.Fatalf("cancelled command ran: %v", err)
	}
}

func TestARestartedDaemonAdoptsACallbackStillRunning(t *testing.T) {
	b, ctx := newTestBroker(t)
	id := "c0000000-0000-4000-8000-000000000010"
	r, files := stranded(t, b, ctx, id, 0)
	r.CreatedAt = time.Now()
	proc, err := startCallbackProcess(brokerstate.Record{ID: id, Dir: r.Dir, Callback: &model.Callback{Argv: []string{"sleep", "60"}, Dir: r.Callback.Dir}},
		files, func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stopGroup(proc.Pgid, time.Second); proc.Wait() })
	got := b.Dispatch.RunCallbackStart(ctx, ledger.Effect{Kind: dispatchsvc.EffectCallbackStart, Subject: id})
	r, _, _ = b.Ledger.Record(ctx, id)
	if r.Callback.PID != proc.Pid || r.State.Terminal() {
		t.Fatalf("not adopted (%s): %+v, %s", got.Outcome, r.Callback, r.State)
	}
}

// A start that waited on the lock while the task was settled
// must find it settled and not begin. Without the reread under the lock this
// starts a command for a task that already told its root it ended.
func TestNoCommandStartsAfterItsCallbackIsSettled(t *testing.T) {
	b, ctx := newTestBroker(t)
	id := "c0000000-0000-4000-8000-000000000011"
	r, files := stranded(t, b, ctx, id, 0)
	if _, err := b.Dispatch.Settle(ctx, id, model.StateCancelled, "cancelled", nil); err != nil {
		t.Fatal(err)
	}
	_, err := startCallbackProcess(r, files, b.Dispatch.CallbackLive(ctx, id))
	if !errors.Is(err, errCallbackSettled) {
		t.Fatalf("a start after settlement answered %v", err)
	}
	if attempted(files) {
		t.Fatal("the attempt marker was written for a settled callback")
	}
	if held, _ := lockHeld(files.Lock()); held {
		t.Fatal("the refused start kept the lock")
	}
}

// The other side of the fence: while a settler holds the lock, a start
// cannot take it, and a beat cannot settle a start that holds it.
func TestTheLockFencesStartingFromSettling(t *testing.T) {
	b, ctx := newTestBroker(t)
	id := "c0000000-0000-4000-8000-000000000012"
	r, files := stranded(t, b, ctx, id, 0)
	// Keep the command alive until cleanup so the assertion observes a held lock.
	r.Callback.Argv = []string{"sleep", "60"}
	held, err := fence(files.Lock())
	if err != nil || held == nil {
		t.Fatalf("fence: %v", err)
	}
	if _, err := startCallbackProcess(r, files, b.Dispatch.CallbackLive(ctx, id)); err == nil || attempted(files) {
		t.Fatal("a start began while a settler held the lock")
	}
	unfence(held)

	proc, err := startCallbackProcess(r, files, b.Dispatch.CallbackLive(ctx, id))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stopGroup(proc.Pgid, time.Second); proc.Wait() })
	_ = os.Remove(files.Attempt()) // as if the marker were not there: the lock alone must stop the beat
	if b.Dispatch.TendCallback(ctx, r) {
		t.Fatal("the beat settled a callback whose command holds the lock")
	}
	if now, _, _ := b.Ledger.Record(ctx, id); now.State.Terminal() {
		t.Fatalf("settled as %s while running", now.State)
	}
}

func TestAVerdictKeepsTheLastLineOfALongOutput(t *testing.T) {
	dir := filepath.Join(t.TempDir(), strings.Repeat("managed-cache-", 10))
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	files := callbackFiles{Dir: dir}
	var out strings.Builder
	for i := 0; i < 2000; i++ {
		out.WriteString(strings.Repeat("noise ", 20) + "\n")
	}
	out.WriteString("FAILED: the stamp is behind\n")
	_ = os.WriteFile(files.Log(), []byte(out.String()), 0o600)
	got := callbackVerdict("exit 1 after 2m", files)
	if !strings.HasPrefix(got, "exit 1 after 2m") || !strings.HasSuffix(strings.TrimSpace(got), "FAILED: the stamp is behind") {
		t.Fatalf("verdict %q", got)
	}
	if n := len([]rune(got)); n > summaryLimit {
		t.Fatalf("verdict is %d runes, past %d", n, summaryLimit)
	}
	// A single oversized UTF-8 line still retains the actual failure suffix.
	if err := os.WriteFile(files.Log(), []byte(strings.Repeat("訊息", summaryLimit)+"FAILED: final error\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got = callbackVerdict("exit 1", files)
	if len([]rune(got)) > summaryLimit || !strings.HasSuffix(got, "FAILED: final error") {
		t.Fatal("failure suffix lost or verdict unbounded")
	}
	if err := os.WriteFile(files.Log(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := callbackVerdict(strings.Repeat("status", summaryLimit), files); len([]rune(got)) > summaryLimit {
		t.Fatal("empty-output verdict unbounded")
	}
}

func TestAFinishedCallbacksFilesAreReclaimedAfterAWeek(t *testing.T) {
	b, ctx := newTestBroker(t)
	b.testProcesses().OnUses = func(context.Context, string) string { return "absent" }
	id := "c0000000-0000-4000-8000-000000000013"
	if _, err := b.Dispatch.StartCallback(ctx, callbackRequest(t, id, "sh", "-c", "echo out")); err != nil {
		t.Fatal(err)
	}
	r := settledWithin(t, b, ctx, id, 10*time.Second)
	files := callbackFiles{Dir: r.Dir}
	if d := b.Dispatch.ReclaimCallback(ctx, r, r.FinishedAt.Add(24*time.Hour), false); d.Outcome != "" {
		t.Fatalf("a day-old callback was %+v", d)
	}
	d := b.Dispatch.ReclaimCallback(ctx, r, r.FinishedAt.Add(brokerstate.CallbackRetentionDays*24*time.Hour), false)
	if d.Outcome != resourcesvc.ReclaimRemoved || d.Reason != resourcesvc.WhyCallbackFiles {
		t.Fatalf("%+v", d)
	}
	if _, err := os.Stat(files.Log()); !os.IsNotExist(err) {
		t.Fatal("output.log survived its reclaim")
	}
}
