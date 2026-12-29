package projectassistant

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/brokerfs"
	gitadapter "github.com/sainteye/clawdline/internal/adapters/git"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/app/ports"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// The source repository fake implements the port's atomic CAS/receipt facts.
// Admission, worktree effects, capacity and worker launch use the REAL broker
// and its empty SQLite store; the fake launcher never invokes a model.
type bridgeRepository struct {
	Repository
	mu             sync.Mutex
	data           Export
	receipts       map[string]pa.Receipt
	failProjection bool
	beforeCommit   func(Mutation)
}

func (r *bridgeRepository) setFailProjection(fail bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.failProjection = fail
}

func (r *bridgeRepository) Bot(context.Context, pa.BotKey) (pa.Bot, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.data.Bot, nil
}
func (r *bridgeRepository) Export(context.Context, pa.BotKey) (Export, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	x := r.data
	x.Messages = slices.Clone(x.Messages)
	x.WorkLinks = slices.Clone(x.WorkLinks)
	x.Events = slices.Clone(x.Events)
	return x, nil
}
func (r *bridgeRepository) Receipt(_ context.Context, c pa.Command) (*pa.Receipt, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if old, ok := r.receipts[c.IdempotencyKey]; ok && old.Command.Key == c.Key {
		if _, err := pa.DecideReplay(c, &old); err != nil {
			return nil, err
		}
		return &old, nil
	}
	return nil, nil
}
func (r *bridgeRepository) Commit(_ context.Context, m Mutation) (pa.Receipt, error) {
	if r.beforeCommit != nil {
		r.beforeCommit(m)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if old, ok := r.receipts[m.Command.IdempotencyKey]; ok {
		if _, err := pa.DecideReplay(m.Command, &old); err != nil {
			return pa.Receipt{}, err
		}
		return old, nil
	}
	if m.ExpectedVersion != r.data.Bot.Version {
		return pa.Receipt{}, bridgeFailure(pa.StaleVersion, "bot")
	}
	if r.failProjection && len(m.WorkLinks) > 0 {
		return pa.Receipt{}, errors.New("injected source transaction failure")
	}
	if m.Bot != nil {
		r.data.Bot = *m.Bot
	}
	r.data.Bot.Version = m.ExpectedVersion + 1
	if m.Conversation != nil {
		r.data.Conversation = *m.Conversation
	}
	for _, w := range m.WorkLinks {
		found := false
		for i, old := range r.data.WorkLinks {
			if old.ID == w.ID {
				r.data.WorkLinks[i] = w
				found = true
				break
			}
		}
		if !found {
			r.data.WorkLinks = append(r.data.WorkLinks, w)
		}
	}
	r.data.Messages = append(r.data.Messages, m.Messages...)
	r.data.Events = append(r.data.Events, m.Events...)
	receipt := m.Receipt
	receipt.Command = m.Command
	r.receipts[m.Command.IdempotencyKey] = receipt
	return receipt, nil
}

type bridgeLauncher struct {
	ports.Launcher
	calls atomic.Int64
	open  func(context.Context) error
}

func (*bridgeLauncher) ITermRunning(context.Context) (bool, error) { return false, nil }
func (*bridgeLauncher) TmuxReach(context.Context) int              { return 2 }
func (l *bridgeLauncher) NewTmuxSession(ctx context.Context, _, _, _ string) (string, error) {
	l.calls.Add(1)
	if l.open != nil {
		if err := l.open(ctx); err != nil {
			return "", err
		}
	}
	return "%80", nil
}
func (*bridgeLauncher) CloseTmuxSession(context.Context, string, string) (bool, error) {
	return true, nil
}

func bridgeGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func newBridgeFixture(t *testing.T) (*BrokerWorkBridge, *orchestrator.Broker, *bridgeRepository, *botsvc.AssistantCurrent, pa.WorkRequest, *bridgeLauncher) {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	repoDir := t.TempDir()
	repoDir, err := filepath.EvalSymlinks(repoDir)
	if err != nil {
		t.Fatal(err)
	}
	bridgeGit(t, repoDir, "init", "-q", "-b", "main")
	if err = os.WriteFile(filepath.Join(repoDir, "a.go"), []byte("package a\n"), 0600); err != nil {
		t.Fatal(err)
	}
	bridgeGit(t, repoDir, "add", "a.go")
	bridgeGit(t, repoDir, "commit", "-q", "-m", "Initial fixture")
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	key := pa.BotKey{MachineID: "source", BotID: "bot"}
	scope := pa.ProjectScope{MachineID: key.MachineID, ProjectID: "project", CanonicalID: "canonical", Kind: pa.RepositoryProject}
	fence := pa.Fence{Key: key, Project: scope, ConversationID: "chat", Generation: 1, BindingID: "binding"}
	current := &botsvc.AssistantCurrent{Fence: fence, Feature: pa.FeatureState{Enabled: true}, Source: pa.SourceStatus{MachineID: key.MachineID, State: pa.SourceOnline, Readable: true, Writable: true, Fresh: true, Access: pa.Interactive},
		Project: pa.ProjectResolution{Scope: scope, Directory: repoDir, Current: true, Available: true}, ActiveTurnID: "turn", DispatchAllowed: true, AllowedClaims: []string{"a.go"}, Assistant: "codex"}
	authority, err := botsvc.NewAssistantAuthority(botsvc.AssistantAuthorityOptions{Current: func(context.Context, pa.BotKey) (botsvc.AssistantCurrent, error) { return *current, nil }, Clock: time.Now})
	if err != nil {
		t.Fatal(err)
	}
	launcher := &bridgeLauncher{}
	screen, err := os.ReadFile("../orchestrator/testdata/codex-composer.txt")
	if err != nil {
		t.Fatal(err)
	}
	broker := orchestrator.New(orchestrator.Config{
		Ledger: &brokerstate.TaskLedger{
			Store:     newTestBrokerRepos(st),
			Resources: resourcesvc.Service{Projects: projects.BrokerProjects{}, FS: brokerfs.Resources{}, Tasks: taskdir.New(dir), Git: gitadapter.New()},
			Dir:       dir,
		},
		Bots: &botsvc.Service[brokerstate.Record]{AssistantAuthority: authority},
		Host: brokerstate.SessionHost{
			Launcher: launcher,
			Settings: brokerstate.SettingsPolicyPortFuncs{OnTerminal: func() projects.TerminalChoice { return projects.TerminalTmux }},
			Live: func(context.Context) []session.Session {
				return []session.Session{{ID: "%80", Backend: session.BackendTmux, Assistant: session.AssistantCodex}}
			},
			TerminalIO: &brokerstate.TerminalPortFuncs{
				OnType:   func(context.Context, string, string) error { return nil },
				OnScreen: func(context.Context, string) (string, bool) { return string(screen), true },
			},
		},
		Dispatch: dispatchsvc.LaunchOptions{
			ScreenReadEvery: time.Millisecond,
		},
	})
	repository := &bridgeRepository{data: Export{Bot: pa.Bot{Key: key, Project: scope, ConversationID: "chat", Version: 1}, Conversation: pa.Conversation{Key: key, ID: "chat", BindingID: "binding", Generation: 1, ActiveTurnID: "turn"}}, receipts: map[string]pa.Receipt{}}
	bridge, err := NewWorkBridge(WorkBridgeOptions{Repository: repository, Broker: testWorkBrokerPort(broker), Clock: time.Now})
	if err != nil {
		t.Fatal(err)
	}
	broker.Bots.AssistantBridge = &botsvc.AssistantBridgeFuncs{OnWorkChanged: bridge.Sync}
	actor, err := authority.Issue(ctx, fence, []pa.ActorOperation{pa.DispatchWork, pa.ReadWork}, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	q := pa.WorkRequest{Actor: actor, Command: pa.Command{Key: key, Operation: pa.DispatchOperation, IdempotencyKey: "one", ContentHash: strings.Repeat("a", 64)}, TurnID: "turn", Brief: "Change only a.go in the isolated worktree.", Claims: []string{"a.go"}}
	return bridge, broker, repository, current, q, launcher
}

func waitBridgeSpawn(t *testing.T, broker *orchestrator.Broker, id string) brokerstate.Record {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		r, _, err := broker.Ledger.Record(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if r.State != model.StateQueued {
			return r
		}
		select {
		case <-time.After(time.Millisecond):
		case <-ctx.Done():
			t.Fatal("child opening did not settle")
		}
	}
}

func TestWorkBridgeKeepsRuntimeReceiptAndPersistsOneResultThroughLanding(t *testing.T) {
	bridge, broker, repo, _, q, launcher := newBridgeFixture(t)
	ctx := context.Background()
	// This is the exact ownership boundary of Engine.DispatchWork: it wrote
	// the original command unknown BEFORE making its first bridge call.
	bot, _ := repo.Bot(ctx, q.Command.Key)
	if _, err := bridge.commit(ctx, bot, Mutation{Command: q.Command, Receipt: pa.Receipt{State: pa.EffectUnknown, ResourceID: q.TurnID}}); err != nil {
		t.Fatal(err)
	}
	link, err := bridge.Dispatch(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if link.State != pa.WorkAccepted || link.TaskID == "" {
		t.Fatalf("accepted link %+v", link)
	}
	x, _ := repo.Export(ctx, q.Command.Key)
	if len(x.WorkLinks) != 1 || len(x.Messages) != 0 {
		t.Fatalf("link was not persisted %+v", x)
	}
	r := waitBridgeSpawn(t, broker, link.TaskID)
	if _, err = bridge.Dispatch(ctx, q); err != nil || launcher.calls.Load() != 1 {
		t.Fatalf("replay %v launches=%d", err, launcher.calls.Load())
	}
	if err = os.WriteFile(filepath.Join(r.Worktree.Path, "a.go"), []byte("package a\n// ready\n"), 0600); err != nil {
		t.Fatal(err)
	}
	bridgeGit(t, r.Worktree.Path, "add", "a.go")
	bridgeGit(t, r.Worktree.Path, "commit", "-q", "-m", "Scoped fixture delivery")
	commit := bridgeGit(t, r.Worktree.Path, "rev-parse", "HEAD")
	const summary = "Outcome: Updated the scoped file.\n\nVerification:\n- Focused check passed.\n\nRemaining: Browser review."
	if _, err = broker.Dispatch.Settle(ctx, r.ID, model.StateSuccess, "", &taskdir.Result{Status: "success", Summary: summary}); err != nil {
		t.Fatal(err)
	}
	link, err = bridge.Status(ctx, q.Actor, r.ID)
	if err != nil || link.State != pa.WorkCompleted {
		t.Fatalf("completion %+v %v", link, err)
	}
	x, _ = repo.Export(ctx, q.Command.Key)
	if len(x.Messages) != 1 || x.Messages[0].Kind != pa.WorkMessage || !strings.HasPrefix(x.Messages[0].Text, summary+"\n\n") || !strings.Contains(x.Messages[0].Text, "did not state a decision") {
		t.Fatalf("visible result %+v", x.Messages)
	}
	bridgeGit(t, r.Repository, "merge", "--ff-only", r.Worktree.Branch)
	if _, err = broker.Land(ctx, r.ID, brokerstate.LandingRequest{State: "landed", Target: "main", Commit: commit, Machine: true}); err != nil {
		t.Fatal(err)
	}
	link, err = bridge.Status(ctx, q.Actor, r.ID)
	if err != nil || link.State != pa.WorkLanded || link.LandingCommit != commit {
		t.Fatalf("landing %+v %v", link, err)
	}
	if _, err = bridge.Status(ctx, q.Actor, r.ID); err != nil {
		t.Fatal(err)
	}
	x, _ = repo.Export(ctx, q.Command.Key)
	if len(x.Messages) != 1 || x.Conversation.LastMessageSeq != 1 {
		t.Fatalf("completion/landing duplicated unread %+v", x)
	}
	original, err := repo.Receipt(ctx, q.Command)
	if err != nil || original.State != pa.EffectUnknown || original.ResourceID != q.TurnID {
		t.Fatalf("Engine receipt overwritten %+v %v", original, err)
	}
	for _, event := range x.Events {
		if event.Kind == pa.TraceUpdated {
			t.Fatal("work result emitted a trace/unread surrogate")
		}
	}
}

func TestWorkBridgeRecoversAcceptedTaskAfterProjectionFailureAndRestart(t *testing.T) {
	bridge, broker, repo, _, q, launcher := newBridgeFixture(t)
	ctx := context.Background()
	repo.setFailProjection(true)
	if _, err := bridge.Dispatch(ctx, q); err == nil {
		t.Fatal("source write failure was hidden")
	}
	id := botsvc.AssistantTaskID(q.Command)
	r := waitBridgeSpawn(t, broker, id)
	if r.AssistantOwner == nil {
		t.Fatalf("broker acceptance lost %+v", r)
	}
	x, _ := repo.Export(ctx, q.Command.Key)
	if len(x.WorkLinks) != 0 {
		t.Fatal("failed transaction left a link")
	}
	repo.setFailProjection(false)
	restarted, err := NewWorkBridge(WorkBridgeOptions{Repository: repo, Broker: testWorkBrokerPort(broker), Clock: time.Now})
	if err != nil {
		t.Fatal(err)
	}
	link, err := restarted.Status(ctx, q.Actor, id)
	if err != nil || link.TaskID != id {
		t.Fatalf("status did not reconstruct %+v %v", link, err)
	}
	if _, err = restarted.Dispatch(ctx, q); err != nil || launcher.calls.Load() != 1 {
		t.Fatalf("recovery relaunched: %v %d", err, launcher.calls.Load())
	}
	changed := q
	changed.Brief += " Different arguments."
	if _, err = restarted.Dispatch(ctx, changed); pa.Code(err) != pa.IdempotencyConflict {
		t.Fatalf("same command different effect: %v", err)
	}
}

func TestWorkBridgeDoesNotReplayPreparedUnknownWithoutBrokerTask(t *testing.T) {
	bridge, broker, repo, _, q, launcher := newBridgeFixture(t)
	ctx := context.Background()
	id := botsvc.AssistantTaskID(q.Command)
	prepare := bridgeCommand(q.Command.Key, "bridge-prepare-"+id, botsvc.AssistantRequestHash(q))
	bot, _ := repo.Bot(ctx, q.Command.Key)
	if _, err := bridge.commit(ctx, bot, Mutation{Command: prepare, Receipt: pa.Receipt{State: pa.EffectUnknown, ResourceID: id}}); err != nil {
		t.Fatal(err)
	}
	if _, err := bridge.Dispatch(ctx, q); pa.Code(err) != pa.OutcomeUnknown {
		t.Fatalf("unknown preparation replayed: %v", err)
	}
	if _, err := bridge.Status(ctx, q.Actor, id); !bridgeTaskMissing(err) {
		t.Fatalf("status created a task: %v", err)
	}
	rows, _, err := broker.Ledger.Records(ctx)
	if err != nil || len(rows) != 0 || launcher.calls.Load() != 0 {
		t.Fatalf("unknown performed effects %+v %v %d", rows, err, launcher.calls.Load())
	}
	changed := q
	changed.Brief += " Different arguments."
	if _, err := bridge.Dispatch(ctx, changed); pa.Code(err) != pa.IdempotencyConflict {
		t.Fatalf("unknown preparation key conflict lost: %v", err)
	}
}

func TestWorkBridgeRejectsUnauthenticatedInputBeforeAnyReceipt(t *testing.T) {
	bridge, broker, repo, _, q, launcher := newBridgeFixture(t)
	ctx := context.Background()
	q.Actor.Fence.Project.ProjectID = "other"
	if _, err := bridge.Dispatch(ctx, q); pa.Code(err) != pa.ScopeDenied {
		t.Fatalf("forged actor accepted: %v", err)
	}
	if len(repo.receipts) != 0 || launcher.calls.Load() != 0 {
		t.Fatal("forged actor wrote a receipt or launched")
	}
	broker.Bots.AssistantAuthority = nil
	if _, err := NewWorkBridge(WorkBridgeOptions{Repository: repo, Broker: testWorkBrokerPort(broker), Clock: time.Now}); err == nil {
		t.Fatal("nil verifier passed constructor")
	}
}

func TestWorkBridgeCarriesBrokerCapacityWithoutRawCopyOrReplay(t *testing.T) {
	bridge, broker, repo, _, request, launcher := newBridgeFixture(t)
	broker.Dispatch.MaxChildren = 1
	ctx := context.Background()
	first, err := bridge.Dispatch(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	waitBridgeSpawn(t, broker, first.TaskID)
	request.Command.IdempotencyKey = "second-work"
	_, err = bridge.Dispatch(ctx, request)
	var failure *pa.Failure
	if !errors.As(err, &failure) || failure.Code != pa.CapacityFull || failure.RetryAfterSeconds != 60 {
		t.Fatalf("broker capacity lost its assistant code/retry metadata: %v", err)
	}
	if strings.Contains(err.Error(), "All child slots") {
		t.Fatal("broker raw English copy escaped the typed boundary")
	}
	failed, err := bridge.Receipt(ctx, request.Actor, request.Command.IdempotencyKey)
	if err != nil || failed.State != WorkReceiptFailed || failed.SafeToResend {
		t.Fatalf("capacity refusal receipt: %+v %v", failed, err)
	}
	if _, err = bridge.Dispatch(ctx, request); !errors.As(err, &failure) || failure.Field != "work_admission_failed" {
		t.Fatalf("prepared dispatch retried automatically: %v", err)
	}
	rows, _, err := broker.Ledger.Records(ctx)
	if err != nil || len(rows) != 1 || launcher.calls.Load() != 1 {
		t.Fatalf("capacity rejection launched another task: records=%d calls=%d err=%v", len(rows), launcher.calls.Load(), err)
	}
	projection, err := repo.Export(ctx, request.Command.Key)
	if err != nil || len(projection.WorkLinks) != 1 {
		t.Fatalf("capacity rejection invented a work result: %+v %v", projection.WorkLinks, err)
	}
}

func TestWorkBridgeBoardLinkCanArriveAfterAcceptance(t *testing.T) {
	for _, phase := range []string{"accepted", "completed"} {
		t.Run(phase, func(t *testing.T) {
			bridge, broker, repo, _, q, launcher := newBridgeFixture(t)
			ctx := context.Background()
			bot, _ := repo.Bot(ctx, q.Command.Key)
			if _, err := bridge.commit(ctx, bot, Mutation{Command: q.Command, Receipt: pa.Receipt{State: pa.EffectUnknown, ResourceID: q.TurnID}}); err != nil {
				t.Fatal(err)
			}
			link, err := bridge.Dispatch(ctx, q)
			if err != nil {
				t.Fatal(err)
			}
			r := waitBridgeSpawn(t, broker, link.TaskID)
			link, err = bridge.Status(ctx, q.Actor, link.TaskID)
			if err != nil {
				t.Fatal(err)
			}
			var commit string
			if phase == "completed" {
				if err = os.WriteFile(filepath.Join(r.Worktree.Path, "a.go"), []byte("package a\n// linked delivery\n"), 0600); err != nil {
					t.Fatal(err)
				}
				bridgeGit(t, r.Worktree.Path, "add", "a.go")
				bridgeGit(t, r.Worktree.Path, "commit", "-q", "-m", "Scoped linked delivery")
				commit = bridgeGit(t, r.Worktree.Path, "rev-parse", "HEAD")
				if _, err = broker.Dispatch.Settle(ctx, r.ID, model.StateSuccess, "", &taskdir.Result{Status: "success", Summary: "One visible result."}); err != nil {
					t.Fatal(err)
				}
				link, err = bridge.Status(ctx, q.Actor, r.ID)
				if err != nil {
					t.Fatal(err)
				}
			}
			before, _ := repo.Export(ctx, q.Command.Key)
			state := link.State
			boardID := "a1111111-1111-4111-8111-111111111111"
			if err = broker.Beat.BindWork(ctx, link.TaskID, boardID, "fixture"); err != nil {
				t.Fatal(err)
			}
			link, err = bridge.Status(ctx, q.Actor, link.TaskID)
			if err != nil || link.BoardItemID != boardID || link.State != state {
				t.Fatalf("Board binding did not reach same-state link: %+v %v", link, err)
			}
			after, _ := repo.Export(ctx, q.Command.Key)
			if len(after.Messages) != len(before.Messages) || after.Conversation.LastMessageSeq != before.Conversation.LastMessageSeq || len(after.Events) != len(before.Events)+1 {
				t.Fatalf("Board binding changed visible/unread facts: before=%+v after=%+v", before, after)
			}
			for i := 0; i < 3; i++ {
				if _, err = bridge.Status(ctx, q.Actor, r.ID); err != nil {
					t.Fatal(err)
				}
			}
			repeated, _ := repo.Export(ctx, q.Command.Key)
			if len(repeated.Events) != len(after.Events) || len(repeated.Messages) != len(after.Messages) || repeated.Conversation.LastMessageSeq != after.Conversation.LastMessageSeq {
				t.Fatal("identical Status snapshot added events or unread")
			}
			if phase == "completed" {
				bridgeGit(t, r.Repository, "merge", "--ff-only", r.Worktree.Branch)
				if _, err = broker.Land(ctx, r.ID, brokerstate.LandingRequest{State: "landed", Target: "main", Commit: commit, Machine: true}); err != nil {
					t.Fatal(err)
				}
				link, err = bridge.Status(ctx, q.Actor, r.ID)
				if err != nil || link.State != pa.WorkLanded || link.BoardItemID != boardID || link.LandingCommit != commit {
					t.Fatalf("linked landing projection %+v %v", link, err)
				}
				landed, _ := repo.Export(ctx, q.Command.Key)
				if len(landed.Messages) != 1 || landed.Conversation.LastMessageSeq != 1 {
					t.Fatal("Board/landing repeated the visible result")
				}
				if _, err = bridge.Status(ctx, q.Actor, r.ID); err != nil {
					t.Fatal(err)
				}
				repeated, _ = repo.Export(ctx, q.Command.Key)
				if len(repeated.Events) != len(landed.Events) {
					t.Fatal("repeated landed snapshot added an event")
				}
			}
			original, err := repo.Receipt(ctx, q.Command)
			if err != nil || original.State != pa.EffectUnknown || original.ResourceID != q.TurnID {
				t.Fatalf("Runtime receipt changed %+v %v", original, err)
			}
			if launcher.calls.Load() != 1 {
				t.Fatal("projection change relaunched worker")
			}
		})
	}
}

func newTestBrokerRepos(st *store.Store) *brokerstate.StoreRepos {
	if st == nil {
		return nil
	}
	bs := store.NewBrokerStore(st)
	return &brokerstate.StoreRepos{
		Events: bs.Store, Tasks: bs.Tasks, Notices: bs.Notices, Coord: bs.Coord,
		Outbox: bs.Outbox, Receipts: bs.Receipts, Handovers: bs.Handovers, Resources: bs.Resources,
		SessionBoards: bs.SessionBoards, SessionPauses: bs.Sessions, Launches: bs.Launches,
		WorkBoard: bs.WorkBoard, WorkItems: bs.WorkItems, Todos: bs.Workflow, Workflow: bs.Workflow,
	}
}

func testWorkBrokerPort(b *orchestrator.Broker) *WorkBrokerPort {
	if b == nil {
		return nil
	}
	return &WorkBrokerPort{
		Ledger:       b.Ledger,
		Coordination: b.Coordination,
		Bots:         b.Bots,
		Actions:      b,
		Events: func() brokerstate.BrokerEventRepository {
			if b.Ledger == nil || b.Ledger.Store == nil {
				return nil
			}
			return b.Ledger.Store.Events
		},
	}
}
