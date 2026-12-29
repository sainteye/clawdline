package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/brokerfs"
	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/app/lane"
	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/work"
)

func assistantBrokerFixture(t *testing.T) (*Broker, context.Context, *botsvc.AssistantCurrent, pa.WorkRequest, *atomic.Int64) {
	t.Helper()
	return assistantBrokerFixtureWithAuthority(t, time.Now, nil)
}

func assistantBrokerFixtureWithAuthority(t *testing.T, now func() time.Time, resolve func(context.Context, pa.ProjectSelection) (pa.ProjectResolution, error)) (*Broker, context.Context, *botsvc.AssistantCurrent, pa.WorkRequest, *atomic.Int64) {
	t.Helper()
	b, ctx := newTestBroker(t)
	repo := gitRepo(t)
	key := pa.BotKey{MachineID: "source", BotID: "bot"}
	scope := pa.ProjectScope{MachineID: key.MachineID, ProjectID: "project", CanonicalID: "canonical", Kind: pa.RepositoryProject}
	c := &botsvc.AssistantCurrent{Fence: pa.Fence{Key: key, Project: scope, ConversationID: "chat", BindingID: "binding", Generation: 1},
		Source: pa.SourceStatus{MachineID: key.MachineID, State: pa.SourceOnline, Readable: true, Writable: true, Fresh: true, Access: pa.Interactive}, Feature: pa.FeatureState{Enabled: true},
		Project: pa.ProjectResolution{Scope: scope, Directory: repo, Current: true, Available: true}, ActiveTurnID: "turn", DispatchAllowed: true, AllowedClaims: []string{"a.go", "new.go"}, Assistant: "codex"}
	authority, err := botsvc.NewAssistantAuthority(botsvc.AssistantAuthorityOptions{Current: func(_ context.Context, k pa.BotKey) (botsvc.AssistantCurrent, error) {
		if k != c.Fence.Key {
			return botsvc.AssistantCurrent{}, assistantFailure(pa.ScopeDenied, "bot")
		}
		return *c, nil
	}, Clock: now, ResolveProject: resolve})
	if err != nil {
		t.Fatal(err)
	}
	b.Bots.AssistantAuthority = authority
	testBridge(b).OnWorkChanged = func(context.Context, botsvc.AssistantWorkSnapshot) error { return nil }
	b.Dispatch.SquadActorRequired = true
	b.Host.Launcher = &recordingLauncher{pane: "%80"}
	b.Host.Live = func(context.Context) []session.Session {
		return []session.Session{{ID: "%80", Backend: session.BackendTmux, Assistant: session.AssistantCodex}}
	}
	termIO(b).OnScreen = func(_ context.Context, id string) (string, bool) { return screen(t, "codex-composer"), id == "%80" }
	var calls atomic.Int64
	termIO(b).OnType = func(_ context.Context, terminal, text string) error {
		calls.Add(1)
		rows, _, err := b.Ledger.Records(ctx)
		if err != nil || len(rows) != 1 || rows[0].State != model.StateQueued {
			t.Errorf("launch preceded durable admission: %v %+v", err, rows)
		}
		return nil
	}
	actor, err := authority.Issue(ctx, c.Fence, []pa.ActorOperation{pa.DispatchWork, pa.ReadWork}, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	q := pa.WorkRequest{Actor: actor, Command: pa.Command{Key: key, Operation: pa.DispatchOperation, IdempotencyKey: "one", ContentHash: strings.Repeat("a", 64)}, TurnID: "turn", Brief: "Change only a.go in the isolated worktree.", Claims: []string{"a.go"}}
	return b, ctx, c, q, &calls
}

// A Bot's dispatch resolves its permission exactly as a Session's child does:
// from the person's dispatch permission setting, whatever the agent.
func TestBotDispatchUsesTheSessionChildPermission(t *testing.T) {
	b, ctx, current, request, _ := assistantBrokerFixture(t)
	current.Assistant = "claude"
	if _, err := nextconfig.Open(b.Ledger.Dir).Set(map[string]any{"orchestrator_permission": "edits"}); err != nil {
		t.Fatal(err)
	}
	b.Host.Live = func(context.Context) []session.Session {
		return []session.Session{{ID: "%80", Backend: session.BackendTmux, Assistant: session.AssistantClaude}}
	}
	termIO(b).OnScreen = func(context.Context, string) (string, bool) { return screen(t, "claude-composer"), true }
	out, err := b.DispatchAssistant(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	line := b.Host.Launcher.(*recordingLauncher).line()
	if out.Record.PermissionMode != "edits" || !strings.Contains(line, "--permission-mode acceptEdits") {
		t.Fatalf("dispatch did not use the dispatch setting: state=%s mode=%s command=%s", out.Record.State, out.Record.PermissionMode, line)
	}
	if out.Record.Title != "Change only a.go in the isolated worktree." {
		t.Fatalf("legacy dispatch title = %q", out.Record.Title)
	}
}

func TestAssistantDispatchLinksOnlyARegisteredBoardItemInItsProject(t *testing.T) {
	b, ctx, current, request, _ := assistantBrokerFixture(t)
	request.BoardItemID = dispatchsvc.NewUUID()
	if _, err := b.DispatchAssistant(ctx, request); pa.Code(err) != pa.ScopeDenied {
		t.Fatalf("missing Board item: %v", err)
	}
	item := work.ItemV2{
		ID: request.BoardItemID, ProjectID: current.Project.Scope.ProjectID, ProjectPath: current.Project.Directory,
		Kind: work.KindIssue, Title: "Keep the dispatch evidence", Phase: work.PhaseImplementing,
		OwnerSession: "board-owner", DeploymentPolicy: work.DeployAgentDecides,
		CreatedBy: "person", CreatedAt: time.Now(), UpdatedAt: time.Now(), Cycle: 1, Version: 1,
	}
	foreign := item
	foreign.ID = dispatchsvc.NewUUID()
	foreign.ProjectID = "another-project"
	if err := testSQLite(b.Ledger.Store).Work.Items.WriteWorkV2(ctx, func(tx *store.WorkV2Tx) error {
		if err := tx.Items().CreateItem(item, "person", "{}"); err != nil {
			return err
		}
		return tx.Items().CreateItem(foreign, "person", "{}")
	}); err != nil {
		t.Fatal(err)
	}
	request.BoardItemID = foreign.ID
	dispatched, err := b.DispatchAssistant(ctx, request)
	if err != nil {
		t.Fatalf("cross-project Board item should succeed: %v", err)
	}
	link := AssistantWorkSnapshotOf(dispatched.Record).Link
	if link.BoardItemID != foreign.ID || link.Title != dispatched.Record.Title {
		t.Fatalf("missing Board link: %+v", link)
	}
	got, err := testSQLite(b.Ledger.Store).Work.Items.WorkV2Item(ctx, foreign.ID)
	if err != nil || got.OwnerSession != foreign.OwnerSession || got.Phase != foreign.Phase || got.Version != foreign.Version {
		t.Fatalf("dispatch changed the Board item: %+v %v", got, err)
	}
}

func TestAssistantBrokerAcceptsIndependentOwnerAndReportsResultAndLanding(t *testing.T) {
	b, ctx, current, q, calls := assistantBrokerFixture(t)
	var states []pa.WorkState
	testBridge(b).OnWorkChanged = func(_ context.Context, s botsvc.AssistantWorkSnapshot) error {
		states = append(states, s.Link.State)
		return nil
	}
	out, err := b.DispatchAssistant(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	r := out.Record
	if r.AssistantOwner == nil || r.Root != nil || r.RootTerminalID != "" || r.ScheduleID != "" || r.Callback != nil || r.WorkID != "" {
		t.Fatalf("fabricated Session or automation owner: %+v", r)
	}
	if r.Worktree == nil || r.Worktree.Path == current.Project.Directory || r.Isolation != brokerstate.IsolationWorktree || r.Scope() != brokerstate.LeaseWorktree || len(r.Claims) != 1 || r.Claims[0] != "a.go" {
		t.Fatalf("isolation/claims: %+v", r)
	}
	if _, err := os.Stat(filepath.Join(r.Worktree.Path, "a.go")); err != nil {
		t.Fatal(err)
	}
	public, _ := json.Marshal(r)
	brief, err := os.ReadFile(filepath.Join(b.Ledger.Resources.Tasks.Path(r.ID), "CHILD.md"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(public), q.Actor.CapabilityID) || strings.Contains(string(brief), q.Actor.CapabilityID) {
		t.Fatal("private actor credential escaped")
	}
	if !strings.Contains(string(brief), "Bot") {
		t.Fatal("brief does not name its actual owner")
	}
	s, err := b.AssistantStatus(ctx, q.Actor, r.ID)
	if err != nil || s.Link.State != pa.WorkAccepted {
		t.Fatalf("accepted projection %+v %v", s, err)
	}
	if _, err = b.Ledger.Mutate(ctx, r.ID, "task.accepted", func(r *brokerstate.Record) error { r.State = model.StateBriefed; return nil }); err != nil {
		t.Fatal(err)
	}
	s, err = b.AssistantStatus(ctx, q.Actor, r.ID)
	if err != nil || s.Link.State != pa.WorkExecuting {
		t.Fatalf("executing %+v %v", s, err)
	}
	commit := commitFile(t, r.Worktree.Path, "a.go", "package a\n// changed\n")
	if _, err = b.Dispatch.Settle(ctx, r.ID, model.StateSuccess, "", &taskdir.Result{Status: "success", Summary: "The scoped change is ready."}); err != nil {
		t.Fatal(err)
	}
	s, err = b.AssistantStatus(ctx, q.Actor, r.ID)
	if err != nil || s.Link.State != pa.WorkCompleted || s.Link.DeliveryCommit != commit || s.Link.LandingCommit != "" || s.Link.Landing != "pending" || s.Link.LandingNote == "" || s.Result != "The scoped change is ready." {
		t.Fatalf("completed %+v %v", s, err)
	}
	gitIn(t, current.Project.Directory, "merge", "--ff-only", r.Worktree.Branch)
	if _, err = land(b, ctx, r.ID, "landed", "main", commit); err != nil {
		t.Fatal(err)
	}
	s, err = b.AssistantStatus(ctx, q.Actor, r.ID)
	if err != nil || s.Link.State != pa.WorkLanded || s.Link.LandingCommit != commit || s.Link.LandingTarget != "main" || s.Link.Landing != "landed" {
		t.Fatalf("landed %+v %v", s, err)
	}
	if calls.Load() != 1 {
		t.Fatalf("worker launch count %d", calls.Load())
	}
	if len(states) < 3 || states[len(states)-1] != pa.WorkLanded {
		t.Fatalf("source callback states %v", states)
	}
	if _, err = b.Dispatch.Dispatch(ctx, dispatchsvc.DispatchRequest{TaskID: r.ID, Secret: w1Secret}); pa.Code(err) != pa.ScopeDenied {
		t.Fatalf("ordinary door replayed Bot task: %v", err)
	}
}

func TestAssistantBrokerRejectsForgedExpiredRevokedAndCrossScopeActors(t *testing.T) {
	var clock func() time.Time
	cases := map[string]func(*Broker, *botsvc.AssistantCurrent, *pa.WorkRequest){
		"missing validator": func(b *Broker, _ *botsvc.AssistantCurrent, _ *pa.WorkRequest) { b.Bots.AssistantAuthority = nil },
		"missing sink":      func(b *Broker, _ *botsvc.AssistantCurrent, _ *pa.WorkRequest) { b.Bots.AssistantBridge = nil },
		"forged credential": func(_ *Broker, _ *botsvc.AssistantCurrent, q *pa.WorkRequest) {
			q.Actor.CapabilityID = strings.Repeat("b", 64)
		},
		"forged operations": func(_ *Broker, _ *botsvc.AssistantCurrent, q *pa.WorkRequest) {
			q.Actor.Operations = append(q.Actor.Operations, pa.ActorOperation("approve"))
		},
		"forged source": func(_ *Broker, _ *botsvc.AssistantCurrent, q *pa.WorkRequest) { q.Actor.Fence.Key.MachineID = "other" },
		"forged bot":    func(_ *Broker, _ *botsvc.AssistantCurrent, q *pa.WorkRequest) { q.Actor.Fence.Key.BotID = "other" },
		"forged project": func(_ *Broker, _ *botsvc.AssistantCurrent, q *pa.WorkRequest) {
			q.Actor.Fence.Project.ProjectID = "other"
		},
		"old generation":   func(_ *Broker, c *botsvc.AssistantCurrent, _ *pa.WorkRequest) { c.Fence.Generation++ },
		"old binding":      func(_ *Broker, c *botsvc.AssistantCurrent, _ *pa.WorkRequest) { c.Fence.BindingID = "new" },
		"old conversation": func(_ *Broker, c *botsvc.AssistantCurrent, _ *pa.WorkRequest) { c.Fence.ConversationID = "new" },
		"expired": func(_ *Broker, _ *botsvc.AssistantCurrent, _ *pa.WorkRequest) {
			clock = func() time.Time { return time.Now().Add(2 * time.Hour) }
		},
		"revoked binding":    func(_ *Broker, c *botsvc.AssistantCurrent, _ *pa.WorkRequest) { c.BindingRevoked = true },
		"revoked source":     func(_ *Broker, c *botsvc.AssistantCurrent, _ *pa.WorkRequest) { c.Source.State = pa.SourceRevoked },
		"stale source":       func(_ *Broker, c *botsvc.AssistantCurrent, _ *pa.WorkRequest) { c.Source.Fresh = false },
		"read only":          func(_ *Broker, c *botsvc.AssistantCurrent, _ *pa.WorkRequest) { c.Source.Writable = false },
		"disabled":           func(_ *Broker, c *botsvc.AssistantCurrent, _ *pa.WorkRequest) { c.Feature.Enabled = false },
		"dispatch policy":    func(_ *Broker, c *botsvc.AssistantCurrent, _ *pa.WorkRequest) { c.DispatchAllowed = false },
		"canonical registry": func(_ *Broker, c *botsvc.AssistantCurrent, _ *pa.WorkRequest) { c.Project.Scope.CanonicalID = "other" },
		"stale registry":     func(_ *Broker, c *botsvc.AssistantCurrent, _ *pa.WorkRequest) { c.Project.Current = false },
		"wrong turn":         func(_ *Broker, _ *botsvc.AssistantCurrent, q *pa.WorkRequest) { q.TurnID = "other" },
		"old turn capability": func(_ *Broker, c *botsvc.AssistantCurrent, q *pa.WorkRequest) {
			c.ActiveTurnID = "next-turn"
			q.TurnID = c.ActiveTurnID
		},
		"cross command":     func(_ *Broker, _ *botsvc.AssistantCurrent, q *pa.WorkRequest) { q.Command.Key.BotID = "other" },
		"unauthorized file": func(_ *Broker, _ *botsvc.AssistantCurrent, q *pa.WorkRequest) { q.Claims = []string{"secret.go"} },
		"traversal": func(_ *Broker, c *botsvc.AssistantCurrent, q *pa.WorkRequest) {
			c.AllowedClaims = []string{"../secret"}
			q.Claims = c.AllowedClaims
		},
		"windows traversal": func(_ *Broker, c *botsvc.AssistantCurrent, q *pa.WorkRequest) {
			c.AllowedClaims = []string{"..\\secret"}
			q.Claims = c.AllowedClaims
		},
		"directory": func(_ *Broker, c *botsvc.AssistantCurrent, q *pa.WorkRequest) {
			c.AllowedClaims = []string{"."}
			q.Claims = c.AllowedClaims
		},
		"absolute path": func(_ *Broker, c *botsvc.AssistantCurrent, q *pa.WorkRequest) {
			c.AllowedClaims = []string{c.Project.Directory + "/a.go"}
			q.Claims = c.AllowedClaims
		},
	}
	for name, alter := range cases {
		t.Run(name, func(t *testing.T) {
			clock = time.Now
			b, ctx, c, q, calls := assistantBrokerFixtureWithAuthority(t, func() time.Time { return clock() }, nil)
			alter(b, c, &q)
			if _, err := b.DispatchAssistant(ctx, q); err == nil {
				t.Fatal("invalid actor/request accepted")
			}
			rows, _, err := b.Ledger.Records(ctx)
			if err != nil || len(rows) != 0 || calls.Load() != 0 {
				t.Fatalf("refusal wrote/spawned %+v %d %v", rows, calls.Load(), err)
			}
		})
	}
}

func TestAssistantBrokerIdempotencyCapacityAndHistoricalRead(t *testing.T) {
	b, ctx, c, q, calls := assistantBrokerFixture(t)
	b.Dispatch.MaxChildren = 1
	c.BotName = "Original dispatcher"
	appearance := pa.Appearance{Shape: pa.Hex, Color: "#75c6a5"}
	c.BotAppearance = appearance
	one, err := b.DispatchAssistant(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	c.BotName = "Renamed dispatcher"
	c.BotAppearance = pa.Appearance{Shape: pa.Wedge, Color: "#7eafff"}
	replay, err := b.DispatchAssistant(ctx, q)
	if err != nil || !replay.Replayed || replay.Record.ID != one.Record.ID || calls.Load() != 1 {
		t.Fatalf("replay %+v %v calls=%d", replay, err, calls.Load())
	}
	if owner := replay.Record.AssistantOwner; owner == nil || owner.BotName != "Original dispatcher" ||
		owner.BotAppearance != appearance {
		t.Fatalf("dispatch lost its recorded Bot identity: %+v", owner)
	}
	changed := q
	changed.Brief += " Different payload."
	if _, err = b.DispatchAssistant(ctx, changed); pa.Code(err) != pa.IdempotencyConflict {
		t.Fatalf("same command different arguments: %v", err)
	}
	changed = q
	changed.Command.ContentHash = strings.Repeat("b", 64)
	if _, err = b.DispatchAssistant(ctx, changed); pa.Code(err) != pa.IdempotencyConflict {
		t.Fatalf("same key different hash: %v", err)
	}
	changed = q
	changed.Command.IdempotencyKey = "two"
	if _, err = b.DispatchAssistant(ctx, changed); refusalCode(err) != "over_capacity" {
		t.Fatalf("per-Bot capacity: %v", err)
	}
	c.Fence.Generation++
	c.Fence.BindingID = "next-binding"
	actor, err := b.Bots.AssistantAuthority.Issue(ctx, c.Fence, []pa.ActorOperation{pa.ReadWork}, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = b.AssistantStatus(ctx, actor, one.Record.ID); err != nil {
		t.Fatalf("new generation cannot read historical task: %v", err)
	}
	if _, err = b.DispatchAssistant(ctx, q); pa.Code(err) != pa.StaleGeneration {
		t.Fatalf("old generation still executes: %v", err)
	}
	c.Feature.Enabled = false
	c.Source.Access = pa.HistoryOnly
	if _, err = b.AssistantStatus(ctx, actor, one.Record.ID); err != nil {
		t.Fatalf("disabled history cannot read: %v", err)
	}
}

func TestAssistantBrokerRestartRecoversAcceptedTaskWithoutLaunchingAgain(t *testing.T) {
	b, ctx, c, q, calls := assistantBrokerFixture(t)
	b.Ledger.Outbox.EffectFault = func(point string, _ ledger.Effect) {
		if point == "started" {
			panic("crash after durable acceptance")
		}
	}
	func() {
		defer func() {
			if recover() == nil {
				t.Error("fault did not execute")
			}
		}()
		_, _ = b.DispatchAssistant(ctx, q)
	}()
	held, _, err := b.Ledger.Record(ctx, botsvc.AssistantTaskID(q.Command))
	if err != nil || held.State != model.StateQueued || held.AssistantOwner == nil {
		t.Fatalf("durable task lost: %+v %v", held, err)
	}
	restarted := New(Config{
		Ledger: &brokerstate.TaskLedger{
			Store:     b.Ledger.Store,
			Resources: resourcesvc.Service{Projects: projects.BrokerProjects{}, FS: brokerfs.Resources{}, Tasks: b.Ledger.Resources.Tasks, Git: b.Ledger.Resources.Git},
			Dir:       b.Ledger.Dir,
		},
		Host: brokerstate.SessionHost{
			Live:       b.Host.Live,
			Launcher:   b.Host.Launcher,
			TerminalIO: b.Host.TerminalIO,
		},
		Bots: &botsvc.Service[brokerstate.Record]{AssistantBridge: b.Bots.AssistantBridge},
	})
	restarted.Bots.AssistantAuthority, err = botsvc.NewAssistantAuthority(botsvc.AssistantAuthorityOptions{Current: func(context.Context, pa.BotKey) (botsvc.AssistantCurrent, error) { return *c, nil }, Clock: time.Now})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = restarted.AssistantStatus(ctx, q.Actor, held.ID); pa.Code(err) != pa.ScopeDenied {
		t.Fatalf("restart kept old credential: %v", err)
	}
	q.Actor, err = restarted.Bots.AssistantAuthority.Issue(ctx, c.Fence, []pa.ActorOperation{pa.DispatchWork, pa.ReadWork}, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	recovered, err := restarted.DispatchAssistant(ctx, q)
	if err != nil || !recovered.Replayed || recovered.Record.State != model.StateQueued || calls.Load() != 0 {
		t.Fatalf("unknown effect replayed: %+v %v calls=%d", recovered, err, calls.Load())
	}
}

func TestAssistantBrokerDoesNotRelaxNormalSessionOrSquadAdmission(t *testing.T) {
	b, ctx, _, _, _ := assistantBrokerFixture(t)
	id := "a1000000-0000-4000-8000-000000000001"
	writeBrief(t, b, id, b.Ledger.Dir, nil)
	if _, err := b.Dispatch.Dispatch(ctx, dispatchsvc.DispatchRequest{TaskID: id, Secret: w1Secret, Offered: true}); refusalCode(err) != "root_unresolved" {
		t.Fatalf("normal root check changed: %v", err)
	}
	if _, err := botsvc.NewAssistantAuthority(botsvc.AssistantAuthorityOptions{Clock: time.Now}); err == nil {
		t.Fatal("nil validator accepted")
	}
	// Existing Squad-bound roots must still prove the same launch capability.
	capability := boundCapability(t, b, ctx, rootConversation, "%1")
	b.Host.Live = func(context.Context) []session.Session {
		return []session.Session{{ID: "%1", Assistant: session.AssistantClaude, ConversationID: rootConversation}}
	}
	if _, err := b.Dispatch.Dispatch(ctx, dispatchsvc.DispatchRequest{TaskID: id, Secret: w1Secret, Offered: true}); refusalCode(err) != "session_actor_required" {
		t.Fatalf("normal Squad check changed: %v cap-present=%v", err, capability != "")
	}
}

func TestAssistantBrokerHonorsMachineAndTerminalBackpressure(t *testing.T) {
	t.Run("machine child capacity", func(t *testing.T) {
		b, ctx, c, q, calls := assistantBrokerFixture(t)
		b.Dispatch.MaxChildren = 1
		for i := 0; i < b.Dispatch.MachineChildren(); i++ {
			id := fmt.Sprintf("a0000000-0000-4000-8000-%012d", i)
			r := brokerstate.Record{Protocol: brokerstate.Protocol, ID: id, Assistant: "codex", State: model.StateBriefed, ProjectDir: c.Project.Directory, Claims: []string{}, CreatedAt: time.Now()}
			if err := b.Ledger.Save(ctx, r, brokerstate.HashSecret("fixture"), "task.briefed"); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := b.DispatchAssistant(ctx, q); refusalCode(err) != "over_capacity" {
			t.Fatalf("machine capacity bypassed: %v", err)
		}
		if calls.Load() != 0 {
			t.Fatal("full machine launched a worker")
		}
	})
	t.Run("terminal lane capacity", func(t *testing.T) {
		b, ctx, _, q, calls := assistantBrokerFixture(t)
		b.Dispatch.Lanes = lane.New(1)
		release, err := b.Dispatch.Lanes.Acquire(ctx, "occupied")
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		if _, err = b.DispatchAssistant(ctx, q); refusalCode(err) != "terminal_busy" {
			t.Fatalf("terminal backpressure bypassed: %v", err)
		}
		if _, _, err = b.Ledger.Record(ctx, botsvc.AssistantTaskID(q.Command)); !isNotFound(err) || calls.Load() != 0 {
			t.Fatalf("busy lane recorded or launched: %v", err)
		}
	})
}

func TestAssistantBrokerRechecksRevocationBeforeDurableAcceptance(t *testing.T) {
	b, ctx, c, q, calls := assistantBrokerFixture(t)
	b.Dispatch.AssistantQuotas = func(time.Time) ([]brokerstate.AssistantQuotaSnapshot, error) {
		c.BindingRevoked = true
		return nil, nil
	}
	if _, err := b.DispatchAssistant(ctx, q); pa.Code(err) != pa.Revoked {
		t.Fatalf("revoked during admission accepted: %v", err)
	}
	if _, _, err := b.Ledger.Record(ctx, botsvc.AssistantTaskID(q.Command)); !isNotFound(err) || calls.Load() != 0 {
		t.Fatalf("revocation left effects: %v", err)
	}
}

func TestAssistantBrokerRejectsSymlinkAndDirectoryClaims(t *testing.T) {
	for _, kind := range []string{"directory", "symlink file", "symlink parent"} {
		t.Run(kind, func(t *testing.T) {
			b, ctx, c, q, calls := assistantBrokerFixture(t)
			claim := "scope"
			switch kind {
			case "directory":
				if err := os.Mkdir(filepath.Join(c.Project.Directory, claim), 0700); err != nil {
					t.Fatal(err)
				}
			case "symlink file":
				if err := os.Symlink(filepath.Join(c.Project.Directory, "a.go"), filepath.Join(c.Project.Directory, claim)); err != nil {
					t.Skipf("symlinks unavailable: %v", err)
				}
			case "symlink parent":
				if err := os.Symlink(t.TempDir(), filepath.Join(c.Project.Directory, claim)); err != nil {
					t.Skipf("symlinks unavailable: %v", err)
				}
				claim += "/new.go"
			}
			c.AllowedClaims = []string{claim}
			q.Claims = []string{claim}
			if _, err := b.DispatchAssistant(ctx, q); pa.Code(err) != pa.ScopeDenied {
				t.Fatalf("unsafe claim accepted: %v", err)
			}
			if calls.Load() != 0 {
				t.Fatal("unsafe claim launched worker")
			}
		})
	}
}

func TestAssistantTurnCapabilityIsBoundToItsTurnAndExecution(t *testing.T) {
	b, ctx, current, request, _ := assistantBrokerFixture(t)
	authority := b.Bots.AssistantAuthority
	ops := []pa.ActorOperation{pa.DispatchWork, pa.ReadWork}
	first, endFirst := context.WithCancel(ctx)
	defer endFirst()
	active, endActive := context.WithCancel(ctx)
	defer endActive()

	old, err := authority.IssueForTurn(ctx, current.Fence, ops, request.TurnID, first)
	if err != nil {
		t.Fatal(err)
	}
	reopened, err := authority.IssueForTurn(ctx, current.Fence, ops, request.TurnID, active)
	if err != nil {
		t.Fatal(err)
	}
	if old.CapabilityID == reopened.CapabilityID {
		t.Fatal("different executions received the same capability")
	}
	request.Actor = old
	if err := b.ValidateAssistantWork(ctx, request); err != nil {
		t.Fatalf("active execution refused: %v", err)
	}

	endFirst()
	if err := b.ValidateAssistantWork(ctx, request); pa.Code(err) != pa.Revoked {
		t.Fatalf("cancelled execution dispatched with the same active turn: %v", err)
	}
	if _, err := authority.Verify(ctx, old, pa.ReadWork); pa.Code(err) != pa.Revoked {
		t.Fatalf("cancelled execution read work: %v", err)
	}
	forged := reopened
	forged.CapabilityID = old.CapabilityID
	if _, err := authority.Verify(ctx, forged, pa.ReadWork); pa.Code(err) != pa.ScopeDenied {
		t.Fatalf("old signature accepted with a different lifetime: %v", err)
	}
	request.Actor = reopened
	if err := b.ValidateAssistantWork(ctx, request); err != nil {
		t.Fatalf("cancelling one execution revoked the other: %v", err)
	}

	current.ActiveTurnID = "replacement"
	request.TurnID = current.ActiveTurnID
	if err := b.ValidateAssistantWork(ctx, request); pa.Code(err) != pa.StaleVersion {
		t.Fatalf("old execution dispatched for a replacement turn: %v", err)
	}
	if _, err := authority.Verify(ctx, reopened, pa.ReadWork); pa.Code(err) != pa.StaleVersion {
		t.Fatalf("old execution read in a replacement turn: %v", err)
	}
	current.ActiveTurnID = ""
	if _, err := authority.Verify(ctx, reopened, pa.ReadWork); pa.Code(err) != pa.StaleVersion {
		t.Fatalf("ended turn read work with an uncancelled lifetime: %v", err)
	}
}

func TestAssistantDispatchDropsAdmissionWhenTheTurnEndsDuringValidation(t *testing.T) {
	for _, mode := range []string{"", pa.DispatchModeRoot} {
		name := string(mode)
		if name == "" {
			name = "child"
		}
		t.Run(name, func(t *testing.T) {
			var resolveProject func(context.Context, pa.ProjectSelection) (pa.ProjectResolution, error)
			b, ctx, current, request, calls := assistantBrokerFixtureWithAuthority(t, time.Now, func(ctx context.Context, q pa.ProjectSelection) (pa.ProjectResolution, error) {
				return resolveProject(ctx, q)
			})
			lifetime, end := context.WithCancel(ctx)
			defer end()
			ops := []pa.ActorOperation{pa.DispatchWork, pa.ReadWork}
			var err error
			request.Actor, err = b.Bots.AssistantAuthority.IssueForTurn(ctx, current.Fence, ops, request.TurnID, lifetime)
			if err != nil {
				t.Fatal(err)
			}
			current.ProjectDispatchAllowed = true
			request.TargetProject = current.Project.Scope
			request.Choice.Mode = mode
			reads := 0
			resolveProject = func(context.Context, pa.ProjectSelection) (pa.ProjectResolution, error) {
				reads++
				// The child resolves the target once before Dispatch and again at
				// each of its two admission checks. The root has one entry check.
				if mode == pa.DispatchModeRoot || reads == 3 {
					end()
				}
				return current.Project, nil
			}
			if mode == pa.DispatchModeRoot {
				_, _, err = b.DispatchAssistantRoot(ctx, request)
			} else {
				_, err = b.DispatchAssistant(ctx, request)
			}
			if err == nil || lifetime.Err() == nil {
				t.Fatalf("dispatch did not refuse the revoked admission: %v (target reads=%d)", err, reads)
			}
			tasks, _, taskErr := b.Ledger.Records(ctx)
			roots, rootErr := b.Coordination.RootAssignments(ctx)
			if taskErr != nil || rootErr != nil || len(tasks) != 0 || len(roots) != 0 || calls.Load() != 0 {
				t.Fatalf("revoked admission left tasks=%d/%v roots=%d/%v launches=%d", len(tasks), taskErr, len(roots), rootErr, calls.Load())
			}
		})
	}
}

func TestAssistantBrokerHistoryReadSurvivesExecutionRevocation(t *testing.T) {
	clock := time.Now
	b, ctx, c, q, calls := assistantBrokerFixtureWithAuthority(t, func() time.Time { return clock() }, nil)
	out, err := b.DispatchAssistant(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	readActor, err := b.Bots.AssistantAuthority.Issue(ctx, c.Fence, []pa.ActorOperation{pa.ReadWork}, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	c.Feature.Enabled = false
	c.BindingRevoked = true
	c.ActiveTurnID = ""
	c.DispatchAllowed = false
	c.Source.Access = pa.HistoryOnly
	c.Source.Writable = false
	newReader, err := b.Bots.AssistantAuthority.Issue(ctx, c.Fence, []pa.ActorOperation{pa.ReadWork}, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatalf("execution revocation removed historical read authority: %v", err)
	}
	for _, reader := range []pa.AssistantExecutionActor{readActor, newReader} {
		if snapshot, e := b.AssistantStatus(ctx, reader, out.Record.ID); e != nil || snapshot.Link.TaskID != out.Record.ID {
			t.Fatalf("history Status cannot recover accepted task: %+v %v", snapshot, e)
		}
	}
	if _, err = b.AssistantStatus(ctx, q.Actor, out.Record.ID); err == nil {
		t.Fatal("mixed execution actor silently downgraded to history")
	}
	if _, err = b.Bots.AssistantAuthority.Issue(ctx, c.Fence, []pa.ActorOperation{pa.DispatchWork, pa.ReadWork}, time.Now().Add(time.Hour)); err == nil {
		t.Fatal("revoked execution authority reissued")
	}
	if _, err = b.DispatchAssistant(ctx, q); err == nil {
		t.Fatal("revoked actor still dispatched")
	}
	readRequest := q
	readRequest.Actor = newReader
	if _, err = b.DispatchAssistant(ctx, readRequest); pa.Code(err) != pa.ScopeDenied {
		t.Fatalf("history actor gained execution: %v", err)
	}
	base := *c
	for name, alter := range map[string]func(){
		"source revoked":    func() { c.Source.State = pa.SourceRevoked },
		"source unreadable": func() { c.Source.Readable = false },
		"stale fence":       func() { c.Fence.Generation++ },
	} {
		t.Run(name, func(t *testing.T) {
			*c = base
			alter()
			if _, e := b.AssistantStatus(ctx, newReader, out.Record.ID); e == nil {
				t.Fatal("history security check bypassed")
			}
		})
	}
	*c = base
	forged := newReader
	forged.CapabilityID = strings.Repeat("b", 64)
	if _, err = b.AssistantStatus(ctx, forged, out.Record.ID); pa.Code(err) != pa.ScopeDenied {
		t.Fatalf("forged history credential: %v", err)
	}
	clock = func() time.Time { return time.Now().Add(2 * time.Hour) }
	if _, err = b.AssistantStatus(ctx, newReader, out.Record.ID); pa.Code(err) != pa.Expired {
		t.Fatalf("expired history credential: %v", err)
	}
	clock = time.Now
	// Every Bot of the Project on this machine reads the work, in any of its
	// conversations; it never was the credential's business which one.
	for name, alter := range map[string]func(){
		"other Bot":          func() { c.Fence.Key.BotID = "other" },
		"other conversation": func() { c.Fence.ConversationID = "other" },
	} {
		t.Run(name, func(t *testing.T) {
			*c = base
			alter()
			reader, e := b.Bots.AssistantAuthority.Issue(ctx, c.Fence, []pa.ActorOperation{pa.ReadWork}, time.Now().Add(time.Hour))
			if e != nil {
				t.Fatal(e)
			}
			if _, e = b.AssistantStatus(ctx, reader, out.Record.ID); e != nil {
				t.Fatalf("a Bot of the same Project could not read the work: %v", e)
			}
		})
	}
	*c = base
	c.Fence.Project.ProjectID = "other"
	c.Project.Scope = c.Fence.Project
	crossReader, e := b.Bots.AssistantAuthority.Issue(ctx, c.Fence, []pa.ActorOperation{pa.ReadWork}, time.Now().Add(time.Hour))
	if e != nil {
		t.Fatal(e)
	}
	if _, e = b.AssistantStatus(ctx, crossReader, out.Record.ID); e != nil {
		t.Fatalf("same-machine cross-project reader should succeed: %v", e)
	}
	for name, alter := range map[string]func(){
		"other source": func() {
			c.Fence.Key.MachineID = "other"
			c.Fence.Project.MachineID = "other"
			c.Project.Scope = c.Fence.Project
			c.Source.MachineID = "other"
		},
	} {
		t.Run(name, func(t *testing.T) {
			*c = base
			alter()
			reader, e := b.Bots.AssistantAuthority.Issue(ctx, c.Fence, []pa.ActorOperation{pa.ReadWork}, time.Now().Add(time.Hour))
			if e != nil {
				t.Fatal(e)
			}
			if _, e = b.AssistantStatus(ctx, reader, out.Record.ID); pa.Code(e) != pa.ScopeDenied {
				t.Fatalf("valid reader crossed historical owner scope: %v", e)
			}
		})
	}
	*c = base
	if calls.Load() != 1 {
		t.Fatal("history recovery launched another worker")
	}
}

// A Project-wide policy admits a file no list names, as CodyNC lets a Bot
// work anywhere in its workspace, and still refuses every unsafe path.
func TestAssistantBrokerProjectWidePolicyKeepsPathChecks(t *testing.T) {
	b, ctx, c, q, _ := assistantBrokerFixture(t)
	c.AllowedClaims, c.AnyProjectFile = nil, true
	q.Claims = []string{"docs/unlisted.md"}
	if _, err := b.DispatchAssistant(ctx, q); err != nil {
		t.Fatalf("a Project file was refused under a Project-wide policy: %v", err)
	}
	for _, claim := range []string{"../outside.go", "..", ".", "docs/*.md", "/etc/hosts"} {
		b, ctx, c, q, calls := assistantBrokerFixture(t)
		c.AllowedClaims, c.AnyProjectFile = nil, true
		q.Claims = []string{claim}
		if _, err := b.DispatchAssistant(ctx, q); pa.Code(err) != pa.ScopeDenied {
			t.Fatalf("%q was admitted under a Project-wide policy: %v", claim, err)
		}
		if calls.Load() != 0 {
			t.Fatalf("%q launched a worker", claim)
		}
	}
	b, ctx, c, q, _ = assistantBrokerFixture(t)
	c.AnyProjectFile = true
	if err := os.Symlink(t.TempDir(), filepath.Join(c.Project.Directory, "linked")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	q.Claims = []string{"linked/new.go"}
	if _, err := b.DispatchAssistant(ctx, q); pa.Code(err) != pa.ScopeDenied {
		t.Fatalf("a symlinked parent was admitted under a Project-wide policy: %v", err)
	}
}

// A worker whose first screen holds a dialog tells the Bot chat that the
// person must answer it, instead of looking like ordinary acceptance.
func TestAssistantWorkSnapshotShowsAWorkerWaitingForThePerson(t *testing.T) {
	owner := &model.AssistantOwner{Fence: pa.Fence{Key: pa.BotKey{MachineID: "m", BotID: "b"}}, TurnID: "turn"}
	r := brokerstate.Record{ID: "task", State: model.StateSpawning, RecordOwnership: brokerstate.RecordOwnership{AssistantOwner: owner}}
	if got := AssistantWorkSnapshotOf(r).Link.State; got != pa.WorkAccepted {
		t.Fatalf("a spawning worker without a dialog: %s", got)
	}
	r.AwaitingDialogSince = time.Unix(1700000000, 0)
	if got := AssistantWorkSnapshotOf(r).Link.State; got != pa.WorkWaitingForPerson {
		t.Fatalf("a worker holding a dialog was not shown as waiting for the person: %s", got)
	}
	r.State = model.StateSpawnFailed
	if got := AssistantWorkSnapshotOf(r).Link.State; got != pa.WorkFailed {
		t.Fatalf("an unanswered dialog that ended the spawn: %s", got)
	}
}

func TestAssistantProjectDispatchRejectsLostOrChangedAuthority(t *testing.T) {
	var resolveProject func(context.Context, pa.ProjectSelection) (pa.ProjectResolution, error)
	b, ctx, current, q, _ := assistantBrokerFixtureWithAuthority(t, time.Now, func(ctx context.Context, q pa.ProjectSelection) (pa.ProjectResolution, error) {
		return resolveProject(ctx, q)
	})
	target := current.Project
	target.Scope.ProjectID = "destination"
	target.Scope.CanonicalID = "destination"
	q.TargetProject = target.Scope
	resolveProject = func(_ context.Context, selection pa.ProjectSelection) (pa.ProjectResolution, error) {
		if selection.ProjectID != q.TargetProject.ProjectID || selection.MachineID != current.Fence.Key.MachineID {
			t.Fatalf("wrong destination lookup: %+v", selection)
		}
		return target, nil
	}
	if _, err := b.DispatchAssistant(ctx, q); pa.Code(err) != pa.ScopeDenied {
		t.Fatalf("non-lead dispatch: %v", err)
	}
	current.ProjectDispatchAllowed = true
	target.Scope.CanonicalID = "replacement"
	if _, err := b.DispatchAssistant(ctx, q); pa.Code(err) != pa.StaleVersion {
		t.Fatalf("changed destination: %v", err)
	}
	rows, _, err := b.Ledger.Records(ctx)
	if err != nil || len(rows) != 0 {
		t.Fatalf("a rejected dispatch wrote a task: %+v %v", rows, err)
	}
}

// A non-lead Bot may only reach another Project after the person approved
// that exact destination; asking alone admits nothing.
func TestAssistantProjectDispatchNeedsTheApprovedDestination(t *testing.T) {
	var resolveProject func(context.Context, pa.ProjectSelection) (pa.ProjectResolution, error)
	b, ctx, current, q, _ := assistantBrokerFixtureWithAuthority(t, time.Now, func(ctx context.Context, q pa.ProjectSelection) (pa.ProjectResolution, error) {
		return resolveProject(ctx, q)
	})
	target := current.Project
	target.Scope.ProjectID = "destination"
	target.Scope.CanonicalID = "destination"
	q.TargetProject = target.Scope
	resolveProject = func(context.Context, pa.ProjectSelection) (pa.ProjectResolution, error) {
		return target, nil
	}
	current.ProjectDispatchAskable = true
	if _, err := b.DispatchAssistant(ctx, q); pa.Code(err) != pa.ScopeDenied {
		t.Fatalf("unapproved destination: %v", err)
	}
	current.ApprovedProjects = []string{"another"}
	if _, err := b.DispatchAssistant(ctx, q); pa.Code(err) != pa.ScopeDenied {
		t.Fatalf("approval for another destination: %v", err)
	}
	current.ApprovedProjects = []string{"destination"}
	target.Scope.CanonicalID = "replacement"
	// Passing authorization reaches the Broker's own destination recheck.
	if _, err := b.DispatchAssistant(ctx, q); pa.Code(err) != pa.StaleVersion {
		t.Fatalf("approved destination was not rechecked: %v", err)
	}
	current.ProjectDispatchAskable = false
	if _, err := b.DispatchAssistant(ctx, q); pa.Code(err) != pa.ScopeDenied {
		t.Fatalf("approval outside a direct turn: %v", err)
	}
}

func TestAssistantBrokerAdmitsBotPersonaThroughTheBrokerCatalog(t *testing.T) {
	b, ctx, _, q, _ := assistantBrokerFixture(t)
	plain := botsvc.AssistantRequestHash(q)
	q.Persona = ""
	if botsvc.AssistantRequestHash(q) != plain {
		t.Fatal("an empty persona changed the request hash of existing receipts")
	}
	q.Persona = "no-such-persona"
	_, err := b.DispatchAssistant(ctx, q)
	var failure *pa.Failure
	if !errors.As(err, &failure) || failure.Code != pa.Invalid || failure.Field != "persona" {
		t.Fatalf("unknown persona = %v, want pa_invalid persona", err)
	}
	q.Persona = "performance"
	if botsvc.AssistantRequestHash(q) == plain {
		t.Fatal("a persona is not part of the request hash")
	}
	out, err := b.DispatchAssistant(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if out.Record.Persona != "performance" || out.Record.AssistantOwner.Persona != "performance" {
		t.Fatalf("dispatched persona = %q owner %+v", out.Record.Persona, out.Record.AssistantOwner)
	}
	q.Persona = "architect"
	if _, err = b.DispatchAssistant(ctx, q); pa.Code(err) != pa.IdempotencyConflict {
		t.Fatalf("same key with another persona = %v, want conflict", err)
	}
}

func TestBotChildSettlementSurvivesCancellationAfterAdmission(t *testing.T) {
	b, ctx, _, q, calls := assistantBrokerFixture(t)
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
	id := botsvc.AssistantTaskID(q.Command)
	b.Ledger.Outbox.WorkUnitEdge = func(task, edge, state string, _ time.Time) {
		if task == id && edge == "start" && state == string(model.StateQueued) {
			end()
		}
	}
	_, firstErr := b.DispatchAssistant(ctx, q)
	record, _, err := b.Ledger.Record(ctx, id)
	if err != nil || record.State == model.StateQueued || execution.Err() == nil {
		t.Fatalf("accepted child was not settled after cancellation: state=%q record error=%v dispatch error=%v", record.State, err, firstErr)
	}
	second, finish := context.WithCancel(ctx)
	defer finish()
	q.Actor = issue(second)
	again, err := b.DispatchAssistant(ctx, q)
	if err != nil || !again.Replayed || again.Record.ID != id || again.Record.State != record.State {
		t.Fatalf("same key did not return the settled child: %+v %v", again, err)
	}
	all, _, err := b.Ledger.Records(ctx)
	if err != nil || len(all) != 1 || calls.Load() > 1 {
		t.Fatalf("accepted children=%d, launches=%d, err=%v", len(all), calls.Load(), err)
	}
}
