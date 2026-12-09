package orchestrator

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/brokerfs"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/app/orchestrator/beatsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func TestBotWorkerContinuesPastLegacyDeadlineWhileMakingProgress(t *testing.T) {
	b, ctx, _, q, _ := assistantBrokerFixture(t)
	now := time.Now()
	b.Ledger.Clock = func() time.Time { return now }
	r, _, worker := startAssistantReview(t, b, ctx, q)
	if r.TimeoutMinutes != 0 || !r.Deadline().IsZero() {
		t.Fatalf("new dispatch carried a wall-clock deadline: %+v", r)
	}
	if _, err := b.Ledger.Mutate(ctx, r.ID, "test.legacy", func(r *brokerstate.Record) error {
		r.TimeoutMinutes = 60
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	worker.State = session.StateWorking
	worker.Activity = session.Activity{At: now, Evidence: session.EvidenceTranscript}
	b.Host.Live = func(context.Context) []session.Session { return []session.Session{worker} }
	b.Beat.Pass(ctx)
	for _, signal := range []string{"transcript", "transcript", "file", "same file", "commit", "transcript"} {
		now = now.Add(40 * time.Minute)
		switch signal {
		case "transcript":
			worker.Activity.At = now
		case "file", "same file":
			path := filepath.Join(r.Worktree.Path, "a.go")
			writeWorkerFile(t, r, "a.go", signal)
			if err := os.Chtimes(path, now, now); err != nil {
				t.Fatal(err)
			}
		case "commit":
			packGit(t, r.Worktree.Path, "commit", "--allow-empty", "-m", "Finish an intermediate step")
		}
		b.Beat.Pass(ctx)
		current, _, err := b.Ledger.Record(ctx, r.ID)
		if err != nil || current.State != model.StateBriefed || current.Stalled() {
			t.Fatalf("worker ended despite %s progress after %v: state=%s, err=%v", signal, now.Sub(r.CreatedAt), current.State, err)
		}
	}
}

func TestBotWorkerStallsAfterObservedInactivity(t *testing.T) {
	b, ctx, _, q, _ := assistantBrokerFixture(t)
	now := time.Now()
	b.Ledger.Clock = func() time.Time { return now }
	r, _, worker := startAssistantReview(t, b, ctx, q)
	worker.State = session.StateWorking
	worker.Activity = session.Activity{At: now, Evidence: session.EvidenceTranscript}
	b.Host.Live = func(context.Context) []session.Session { return []session.Session{worker} }
	dirty := "recovery from a stalled worker\n"
	writeWorkerFile(t, r, "a.go", dirty)
	b.Beat.Pass(ctx)
	idle := time.Duration(capacity.MaximumBotWorkerIdleSeconds) * time.Second

	// A known waiting screen and an incomplete reading each interrupt the
	// observed quiet interval. Neither can count as a stall.
	now = now.Add(idle)
	worker.State = session.StateWaiting
	b.Beat.Pass(ctx)
	worker.State = session.StateWorking
	b.Beat.Pass(ctx)
	now = now.Add(idle)
	worker.Observation.Freshness = session.FreshnessUnverified
	b.Beat.Pass(ctx)
	worker.Observation.Freshness = session.FreshnessCurrent
	b.Beat.Pass(ctx)
	now = now.Add(idle - time.Second)
	if p := b.Beat.Pass(ctx); p.Stalled != 0 || p.TimedOut != 0 {
		t.Fatalf("stall before an entire observed idle window: %+v", p)
	}
	now = now.Add(time.Second)
	if p := b.Beat.Pass(ctx); p.Stalled != 1 || p.TimedOut != 0 {
		t.Fatalf("quiet worker did not stall with a distinct outcome: %+v", p)
	}
	current, _, err := b.Ledger.Record(ctx, r.ID)
	if err != nil || current.State != model.StateFailure || !current.Stalled() ||
		current.AssistantReview.EndReason != assistantWorkStalled || beatsvc.NoticeKind(current) != "task_stalled" {
		t.Fatalf("wrong settlement for inactivity: %+v %v", current, err)
	}
	checkWorkerRecovery(t, current, dirty)
}

func TestBotWorkerCanWaitOnItsCallbackPastTheIdleWindow(t *testing.T) {
	b, ctx, _, q, _ := assistantBrokerFixture(t)
	now := time.Now()
	b.Ledger.Clock = func() time.Time { return now }
	r, _, worker := startAssistantReview(t, b, ctx, q)
	worker.State = session.StateIdle
	worker.Activity = session.Activity{At: now, Evidence: session.EvidenceTranscript}
	b.Host.Live = func(context.Context) []session.Session { return []session.Session{worker} }
	b.Beat.Pass(ctx)
	id := "5a110006-0000-4000-8000-000000000006"
	callback := brokerstate.Record{Protocol: brokerstate.Protocol, ID: id, State: model.StateBriefed, Kind: dispatchsvc.TaskKindCallback,
		Dir: t.TempDir(), CreatedAt: now, TimeoutMinutes: 240,
		Root:     &model.RootRef{SessionID: worker.ConversationID},
		Callback: &model.Callback{CallingSessionID: worker.ID},
	}
	if err := b.Ledger.Save(ctx, callback, "", "task.queued"); err != nil {
		t.Fatal(err)
	}
	b.Bots.RememberCallback(id, 0)
	now = now.Add(2 * time.Duration(capacity.MaximumBotWorkerIdleSeconds) * time.Second)
	b.Beat.Pass(ctx)
	current, _, err := b.Ledger.Record(ctx, r.ID)
	if err != nil || current.State != model.StateBriefed || current.Stalled() {
		t.Fatalf("live callback did not suspend the worker's idle window: %+v %v", current, err)
	}
}

// A child that was briefed and then sat still (stall.go).
//
// Measured on 2026-09-25: the broker typed a child its first line, the model
// answered a lone `<br>` in one second and ended its turn, and the tab sat at
// an empty composer for forty minutes. No receipt came, the task stayed
// `spawning`, nothing told its root, and it would have stayed that way until
// its 240-minute timeout. One line typed into the tab got it working at once.

const (
	stallRule = "────────────────────────────────────────────────────────────"
	// stalledScreen is that tab: the first line, the lone answer, an empty
	// composer in its frame.
	stalledScreen = "> You are a Clawdline CHILD agent for task … read CHILD.md …\n\n⏺ <br>\n\n" +
		stallRule + "\n❯ \n" + stallRule + "\n  ? for shortcuts\n"
	// readingScreen is a child that is slow and working: a live line with
	// its clock and the way out on it.
	readingScreen = "> You are a Clawdline CHILD agent for task …\n\n⏺ Reading CHILD.md\n\n" +
		"✻ Reading… (4m 12s · ↓ 1.2k tokens · esc to interrupt)\n\n" +
		stallRule + "\n❯ \n" + stallRule + "\n"
)

// stallRig is one spawning child in a tmux pane, a clock the test moves, and
// a screen the test chooses.
type stallRig struct {
	t      *testing.T
	b      *Broker
	ctx    context.Context
	id     string
	pane   string
	keys   *typedKeys
	mu     sync.Mutex
	now    time.Time
	screen string
}

func newStallRig(t *testing.T, id string) *stallRig {
	t.Helper()
	return newStallRigWithHash(t, id, brokerstate.HashSecret("s"))
}

func newStallRigWithHash(t *testing.T, id, hash string) *stallRig {
	t.Helper()
	b, ctx := newTestBroker(t)
	x := &stallRig{t: t, b: b, ctx: ctx, id: id, pane: "%5", keys: &typedKeys{},
		now: time.Date(2026, 9, 25, 14, 0, 0, 0, time.UTC), screen: stalledScreen}
	x.wire(b)
	r := brokerstate.Record{Protocol: brokerstate.Protocol, ID: id, Assistant: "claude", Title: "stalled child", State: model.StateSpawning,
		CreatedAt: x.now, Claims: []string{}, TimeoutMinutes: 240, ChildTerminalID: x.pane, ChildBackend: "tmux",
		SpawnedAt: x.now, Root: &model.RootRef{SessionID: rootConversation, Assistant: "claude"}}
	if err := b.Ledger.Save(ctx, r, hash, "task.spawned"); err != nil {
		t.Fatal(err)
	}
	return x
}

// wire points a broker — the first, or one standing in for a daemon that
// restarted — at the rig's clock, screen, keys and machine.
func (x *stallRig) wire(b *Broker) {
	b.Ledger.Clock = func() time.Time {
		x.mu.Lock()
		defer x.mu.Unlock()
		return x.now
	}
	termIO(b).OnType = x.keys.Type
	b.Host.Launcher = &fakeLauncher{}
	termIO(b).OnScreen = func(_ context.Context, id string) (string, bool) {
		x.mu.Lock()
		defer x.mu.Unlock()
		if id != x.pane {
			return "", false
		}
		return x.screen, true
	}
	b.Beat.Reading = func(context.Context) session.Inventory {
		return session.Inventory{Complete: true, Sources: map[string]bool{"tmux": true},
			Sessions: []session.Session{
				{ID: "%1", Assistant: session.AssistantClaude, ConversationID: rootConversation},
				{ID: x.pane, Backend: session.BackendTmux, Assistant: session.AssistantClaude},
			}}
	}
}

func (x *stallRig) show(screen string) {
	x.mu.Lock()
	x.screen = screen
	x.mu.Unlock()
}

// run moves the clock on by d in thirty-second beats, one pass each.
func (x *stallRig) run(d time.Duration) {
	for end := x.now.Add(d); x.now.Before(end); {
		x.mu.Lock()
		x.now = x.now.Add(30 * time.Second)
		x.mu.Unlock()
		x.b.Beat.Pass(x.ctx)
	}
}

func (x *stallRig) record() brokerstate.Record {
	x.t.Helper()
	r, _, err := x.b.Ledger.Record(x.ctx, x.id)
	if err != nil {
		x.t.Fatal(err)
	}
	return r
}

func (x *stallRig) nudges() []string {
	x.keys.mu.Lock()
	defer x.keys.mu.Unlock()
	return append([]string(nil), x.keys.lines[x.pane]...)
}

func (x *stallRig) events(kind string) int {
	x.t.Helper()
	n, err := testSQLite(x.b.Ledger.Store).EventCount(x.ctx, kind)
	if err != nil {
		x.t.Fatal(err)
	}
	return n
}

// The incident: nudged once, naming its CHILD.md and never the secret, then
// reported to its root as stalled — long before its timeout.
func TestAChildIdleAfterItsBriefingIsNudgedOnceThenReportedStalled(t *testing.T) {
	x := newStallRig(t, "5a110001-0000-4000-8000-000000000001")

	x.run(stallIdleLimit - time.Minute)
	if got := x.nudges(); len(got) != 0 {
		t.Fatalf("nudged after %v of idle, before its interval: %q", stallIdleLimit-time.Minute, got)
	}
	x.run(2 * time.Minute)
	got := x.nudges()
	if len(got) != 1 {
		t.Fatalf("a child idle past its interval was typed %d lines, want one nudge: %q", len(got), got)
	}
	childMD := filepath.Join(x.b.Ledger.Resources.Tasks.Path(x.id), "CHILD.md")
	if !strings.Contains(got[0], childMD) {
		t.Errorf("the nudge %q does not name %s", got[0], childMD)
	}
	if strings.Contains(got[0], "TASK_SECRET") || strings.ContainsAny(got[0], "\n\r") {
		t.Errorf("the nudge %q carries the secret's name or a line break", got[0])
	}
	if n := x.events("task.nudged"); n != 1 {
		t.Errorf("task.nudged events = %d, want 1", n)
	}
	if r := x.record(); r.State != model.StateSpawning {
		t.Fatalf("a nudged child is %q, want still spawning", r.State)
	}

	x.run(stallIdleLimit + time.Minute)
	r := x.record()
	if r.State != model.StateSpawnFailed || !strings.Contains(r.Verdict, "stalled") {
		t.Fatalf("still idle after the nudge: state %q, verdict %q; want spawn_failed saying stalled", r.State, r.Verdict)
	}
	if r.Notice == nil {
		t.Fatal("the root was not given a notice")
	}
	wire, err := x.b.Beat.NoticeWire(x.ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(wire, `"kind":"task_stalled"`) || !strings.Contains(wire, "respawn") {
		t.Errorf("the notice does not say stalled, or how to retry it: %s", wire)
	}
	if !r.FinishedAt.Before(r.CreatedAt.Add(30 * time.Minute)) {
		t.Errorf("reported at %v, which is waiting for the timeout", r.FinishedAt)
	}

	x.run(30 * time.Minute)
	if got := x.nudges(); len(got) != 1 {
		t.Fatalf("typed %d lines at the child in all, want exactly one nudge: %q", len(got), got)
	}
}

// A child reading files for a long time shows a live line; it is never typed at.
func TestASlowChildThatIsWorkingIsLeftAlone(t *testing.T) {
	x := newStallRig(t, "5a110002-0000-4000-8000-000000000002")
	x.show(readingScreen)
	x.run(3 * stallIdleLimit)
	if got := x.nudges(); len(got) != 0 {
		t.Fatalf("a working child was typed at: %q", got)
	}
	if r := x.record(); r.State != model.StateSpawning || r.Verdict != "" {
		t.Fatalf("a working child is %q (%q)", r.State, r.Verdict)
	}
	// Idle only between two turns: the clock starts again from the last
	// working reading, not from the first idle one.
	x.show(stalledScreen)
	x.run(stallIdleLimit - time.Minute)
	x.show(readingScreen)
	x.run(time.Minute)
	x.show(stalledScreen)
	x.run(stallIdleLimit - time.Minute)
	if got := x.nudges(); len(got) != 0 {
		t.Fatalf("idle time on both sides of a working reading was added up: %q", got)
	}
}

// A tab holding a dialog would take the nudge as its answer.
func TestAChildShowingAMenuIsNotTypedAt(t *testing.T) {
	x := newStallRig(t, "5a110003-0000-4000-8000-000000000003")
	x.show(screen(t, "claude-trust"))
	x.run(3 * stallIdleLimit)
	if got := x.nudges(); len(got) != 0 {
		t.Fatalf("a child at a dialog was typed at: %q", got)
	}
	if n := x.events("task.nudged"); n != 0 {
		t.Fatalf("task.nudged events = %d at a dialog", n)
	}
	// The spawn clock ends a tab holding a dialog at four minutes, before the
	// nudge's interval is up, so the beat above never reaches the stall's own
	// reading. That reading is asked directly: a menu is never idle to it,
	// though the trust dialog's `❯ No, exit` is a caret session.ReadState
	// calls an idle prompt.
	rd := reading{Sessions: map[string]session.Session{x.pane: {ID: x.pane}}}
	r := brokerstate.Record{ID: x.id, Assistant: "claude", ChildTerminalID: x.pane}
	for _, name := range []string{"claude-trust", "claude-composer"} {
		x.show(screen(t, name))
		if x.b.Beat.ChildIdle(x.ctx, rd, r) {
			t.Errorf("%s reads as an idle child", name)
		}
	}
	x.show(stalledScreen)
	if !x.b.Beat.ChildIdle(x.ctx, rd, r) {
		t.Error("the stalled child's screen does not read as idle")
	}
}

// A child the nudge woke signs for its briefing, and is never reported.
func TestAChildThatSignsAfterTheNudgeIsNotReported(t *testing.T) {
	x := newStallRig(t, "5a110004-0000-4000-8000-000000000004")
	x.run(stallIdleLimit + time.Minute)
	if got := x.nudges(); len(got) != 1 {
		t.Fatalf("typed %d lines, want the nudge", len(got))
	}
	if _, err := x.b.Ledger.Accept(x.ctx, x.id, "s"); err != nil {
		t.Fatal(err)
	}
	// Signed, and then idle at its prompt between two steps of its own.
	x.run(3 * stallIdleLimit)
	r := x.record()
	if r.State != model.StateBriefed || r.Verdict != "" || r.Notice != nil {
		t.Fatalf("a child that signed was reported: state %q, verdict %q", r.State, r.Verdict)
	}
	if got := x.nudges(); len(got) != 1 {
		t.Fatalf("typed %d lines, want only the one nudge", len(got))
	}
}

// The nudge is recorded before it is typed, so a daemon that restarts — and
// forgets every screen it read — does not nudge the same child again.
func TestANudgeIsNeverRepeatedAcrossARestart(t *testing.T) {
	x := newStallRig(t, "5a110005-0000-4000-8000-000000000005")
	x.run(stallIdleLimit + time.Minute)
	if got := x.nudges(); len(got) != 1 {
		t.Fatalf("typed %d lines, want the nudge", len(got))
	}
	restarted := New(Config{
		Ledger: &brokerstate.TaskLedger{
			Store:     x.b.Ledger.Store,
			Resources: resourcesvc.Service{Projects: projects.BrokerProjects{}, FS: brokerfs.Resources{}, Tasks: x.b.Ledger.Resources.Tasks, Git: x.b.Ledger.Resources.Git},
			Dir:       x.b.Ledger.Dir,
		},
		Host: brokerstate.SessionHost{
			Live: x.b.Host.Live,
		},
	})
	x.wire(restarted)
	x.b = restarted
	x.run(stallIdleLimit + time.Minute)
	if got := x.nudges(); len(got) != 1 {
		t.Fatalf("a restarted daemon nudged again: %q", got)
	}
	if r := x.record(); r.State != model.StateSpawnFailed {
		t.Fatalf("after the restart the child is %q, want reported", r.State)
	}
}
