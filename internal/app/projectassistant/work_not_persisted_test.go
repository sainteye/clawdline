package projectassistant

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
	gitadapter "github.com/sainteye/clawdline/internal/adapters/git"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/proposalstore"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
)

type reconcileTestRepo struct {
	*runtimeStore
	failMu          sync.Mutex
	failProjection  bool
	workLinkCommits atomic.Int64
}

func (r *reconcileTestRepo) setFailProjection(fail bool) {
	r.failMu.Lock()
	defer r.failMu.Unlock()
	r.failProjection = fail
}

func (r *reconcileTestRepo) Commit(ctx context.Context, m Mutation) (pa.Receipt, error) {
	r.failMu.Lock()
	fail := r.failProjection
	r.failMu.Unlock()
	if fail && len(m.WorkLinks) > 0 {
		return pa.Receipt{}, errors.New("injected work link persistence failure")
	}
	r.runtimeStore.mu.Lock()
	defer r.runtimeStore.mu.Unlock()
	if r.runtimeStore.failCommit {
		return pa.Receipt{}, runtimeFailure(pa.OutcomeUnknown, "injected_store_failure")
	}
	if x, ok := r.runtimeStore.receipts[receiptKey(m.Command)]; ok {
		if x.Command != m.Command {
			return x, runtimeFailure(pa.IdempotencyConflict, "receipt")
		}
		return x, nil
	}
	if m.ExpectedVersion != r.runtimeStore.bot.Version || m.Bot == nil || m.Bot.Version != r.runtimeStore.bot.Version+1 {
		return pa.Receipt{}, runtimeFailure(pa.StaleVersion, "bot")
	}
	for i := range m.Events {
		m.Events[i].Seq = int64(len(r.runtimeStore.events) + i + 1)
		if err := pa.ValidateEvent(m.Events[i]); err != nil {
			return pa.Receipt{}, err
		}
	}
	r.runtimeStore.bot = clone(*m.Bot)
	if m.Conversation != nil {
		r.runtimeStore.c = *m.Conversation
	}
	if m.Turn != nil {
		if _, ok := r.runtimeStore.turns[m.Turn.ID]; !ok {
			r.runtimeStore.order = append(r.runtimeStore.order, m.Turn.ID)
		}
		r.runtimeStore.turns[m.Turn.ID] = clone(*m.Turn)
	}
	if m.Binding != nil {
		r.runtimeStore.bindings[m.Binding.Fence.BindingID] = *m.Binding
	}
	for _, msg := range m.Messages {
		duplicate := false
		for _, old := range r.runtimeStore.messages {
			if old.ID == msg.ID {
				duplicate = true
				break
			}
		}
		if !duplicate {
			msg.Seq = int64(len(r.runtimeStore.messages) + 1)
			r.runtimeStore.messages = append(r.runtimeStore.messages, msg)
		}
	}
	for _, link := range clone(m.WorkLinks) {
		r.workLinkCommits.Add(1)
		updated := false
		for i, old := range r.runtimeStore.work {
			if old.ID == link.ID {
				r.runtimeStore.work[i] = link
				updated = true
				break
			}
		}
		if !updated {
			r.runtimeStore.work = append(r.runtimeStore.work, link)
		}
	}
	r.runtimeStore.events = append(r.runtimeStore.events, clone(m.Events)...)
	r.runtimeStore.receipts[receiptKey(m.Command)] = m.Receipt
	r.runtimeStore.mutations = append(r.runtimeStore.mutations, clone(m))
	return m.Receipt, nil
}

type workNotPersistedFixture struct {
	engine      *Engine
	bridge      *BrokerWorkBridge
	broker      *orchestrator.Broker
	repo        *reconcileTestRepo
	provider    *runtimeProvider
	current     *botsvc.AssistantCurrent
	source      pa.SourceStatus
	feature     pa.FeatureState
	sourceScope pa.ProjectScope
	targetScope pa.ProjectScope
	targetDir   string
	turnID      string
	request     pa.WorkRequest
	launcher    *bridgeLauncher
	deliveries  atomic.Int64
	lastScreen  string
}

func newWorkNotPersistedFixture(t *testing.T, crossProject bool, autoClose *bool) *workNotPersistedFixture {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	makeRepo := func() string {
		repoDir := t.TempDir()
		repoDir, err := filepath.EvalSymlinks(repoDir)
		if err != nil {
			t.Fatal(err)
		}
		bridgeGit(t, repoDir, "init", "-q", "-b", "main")
		if err := os.WriteFile(filepath.Join(repoDir, "a.go"), []byte("package a\n"), 0600); err != nil {
			t.Fatal(err)
		}
		bridgeGit(t, repoDir, "add", "a.go")
		bridgeGit(t, repoDir, "commit", "-q", "-m", "Initial fixture")
		return repoDir
	}
	sourceDir := makeRepo()
	targetDir := sourceDir
	key := pa.BotKey{MachineID: "source", BotID: "bot"}
	sourceScope := pa.ProjectScope{MachineID: key.MachineID, ProjectID: "project-source", CanonicalID: "canonical-source", Kind: pa.RepositoryProject}
	targetScope := sourceScope
	if crossProject {
		targetDir = makeRepo()
		targetScope = pa.ProjectScope{MachineID: key.MachineID, ProjectID: "project-target", CanonicalID: "canonical-target", Kind: pa.RepositoryProject}
	}
	fence := pa.Fence{Key: key, Project: sourceScope, ConversationID: "chat", Generation: 1, BindingID: "binding"}
	originTurnID := "turn-origin"
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	feature := pa.FeatureState{Enabled: true}
	source := pa.SourceStatus{MachineID: key.MachineID, State: pa.SourceOnline, Readable: true, Writable: true, Fresh: true, Access: pa.Interactive}
	current := &botsvc.AssistantCurrent{
		Fence:                  fence,
		Feature:                feature,
		Source:                 source,
		Project:                pa.ProjectResolution{Scope: sourceScope, Directory: sourceDir, Current: true, Available: true},
		ActiveTurnID:           originTurnID,
		DispatchAllowed:        true,
		ProjectDispatchAllowed: crossProject,
		AllowedClaims:          []string{"a.go"},
		Assistant:              "codex",
	}
	authority, err := botsvc.NewAssistantAuthority(botsvc.AssistantAuthorityOptions{
		Current: func(context.Context, pa.BotKey) (botsvc.AssistantCurrent, error) { return *current, nil },
		ResolveProject: func(_ context.Context, sel pa.ProjectSelection) (pa.ProjectResolution, error) {
			if sel.ProjectID == targetScope.ProjectID {
				return pa.ProjectResolution{Scope: targetScope, Directory: targetDir, Current: true, Available: true}, nil
			}
			return pa.ProjectResolution{Scope: sourceScope, Directory: sourceDir, Current: true, Available: true}, nil
		},
		Clock: time.Now,
	})
	if err != nil {
		t.Fatal(err)
	}

	screenBytes, err := os.ReadFile("../orchestrator/testdata/codex-composer.txt")
	if err != nil {
		t.Fatal(err)
	}
	const observedTail = "Verification output: all targeted checks passed."

	launcher := &bridgeLauncher{}
	workerSession := session.Session{
		ID:             "%80",
		Backend:        session.BackendTmux,
		Assistant:      session.AssistantCodex,
		ConversationID: "worker-conv-1",
		State:          session.StateIdle,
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
			Live:     func(context.Context) []session.Session { return []session.Session{workerSession} },
			Sessions: brokerstate.SessionObserverPortFuncs{OnWorkSessionTail: func(session.Session) string { return observedTail }},
			TerminalIO: &brokerstate.TerminalPortFuncs{
				OnScreen: func(context.Context, string) (string, bool) { return string(screenBytes), true },
				OnType:   func(context.Context, string, string) error { return nil },
			},
		},
		Dispatch: dispatchsvc.LaunchOptions{
			ScreenReadEvery: time.Millisecond,
		},
	})

	originMsg := pa.Message{ID: "msg-origin", Fence: fence, TurnID: originTurnID, Seq: 1, Kind: pa.UserMessage, Text: "Please dispatch the work.", At: time.Now()}
	originTurn := pa.Turn{
		ID: originTurnID, Fence: fence, MessageID: originMsg.ID, Origin: pa.UserOrigin,
		State: pa.TurnRunning, MemoryRevision: 1,
	}
	baseStore := &runtimeStore{
		bot:         pa.Bot{Key: key, Project: sourceScope, Agent: pa.Codex, PermissionPolicy: pa.Ask, ConversationID: "chat", Version: 1, Instructions: pa.InstructionSnapshot{Revision: 1, Text: "fixed"}},
		c:           pa.Conversation{Key: key, ID: "chat", BindingID: "binding", Generation: 1, ActiveTurnID: originTurnID, LastMessageSeq: 1},
		turns:       map[string]pa.Turn{originTurnID: originTurn},
		order:       []string{originTurnID},
		bindings:    map[string]pa.ExecutionBinding{"binding": {Fence: fence, Agent: pa.Codex, MemoryRevision: 1}},
		messages:    []pa.Message{originMsg},
		permissions: map[string]pa.PermissionOffer{},
		receipts:    map[string]pa.Receipt{},
	}
	repo := &reconcileTestRepo{runtimeStore: baseStore}
	memRev := pa.MemoryRevision{Key: key, Project: sourceScope, Revision: 1}
	mem := &runtimeMemory{current: memRev, snapshot: pa.ContextSnapshot{Memory: memRev, ProvenanceComplete: true}}
	provider := &runtimeProvider{sent: make(chan PromptRequest, 8), memory: mem}

	var engine *Engine
	bridge, err := NewWorkBridge(WorkBridgeOptions{
		Repository: repo,
		Broker:     testWorkBrokerPort(broker),
		Clock:      time.Now,
		LockProjection: func(k pa.BotKey) func() {
			if engine == nil {
				return func() {}
			}
			return engine.LockWorkProjection(k)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	var seq atomic.Int64
	engine, err = NewRuntime(RuntimeOptions{
		Repository:      repo,
		Memory:          mem,
		WorkBridge:      bridge,
		ProjectResolver: runtimeResolver{scope: sourceScope},
		Provider:        provider,
		Clock:           time.Now,
		ID:              func() string { return fmt.Sprintf("id-%d", seq.Add(1)) },
		Authorize: func(context.Context, pa.BotKey) (pa.FeatureState, pa.SourceStatus, error) {
			return feature, source, nil
		},
		Limits: RuntimeLimits{MaxBots: 4, CleanupTimeout: time.Second},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Close(context.Background()) })

	f := &workNotPersistedFixture{
		engine:      engine,
		bridge:      bridge,
		broker:      broker,
		repo:        repo,
		provider:    provider,
		current:     current,
		source:      source,
		feature:     feature,
		sourceScope: sourceScope,
		targetScope: targetScope,
		targetDir:   targetDir,
		turnID:      originTurnID,
		launcher:    launcher,
		lastScreen:  observedTail,
	}
	broker.Bots.AssistantBridge = &botsvc.AssistantBridgeFuncs{
		OnWorkChanged: bridge.Sync,
		OnWorkCompleted: func(ctx context.Context, completion botsvc.AssistantWorkSnapshot) error {
			f.deliveries.Add(1)
			if err := bridge.Sync(ctx, completion); err != nil {
				return err
			}
			return engine.WakeWorkCompletion(ctx, completion.Link, feature, source)
		},
	}

	actor, err := authority.Issue(ctx, fence, []pa.ActorOperation{pa.DispatchWork, pa.ReadWork}, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	q := pa.WorkRequest{
		Actor:                actor,
		Command:              pa.Command{Key: key, Operation: pa.DispatchOperation, IdempotencyKey: "dispatch-reconcile-1", ContentHash: strings.Repeat("b", 64)},
		TurnID:               originTurnID,
		Title:                "Reconcile work after unknown dispatch",
		Brief:                "Change only a.go and report round 1.",
		Claims:               []string{"a.go"},
		ContinueOnCompletion: true,
		Choice:               pa.DispatchChoice{AutoClose: autoClose},
	}
	if crossProject {
		q.TargetProject = targetScope
	}
	f.request = q
	return f
}

func submitRoundReport(t *testing.T, broker *orchestrator.Broker, taskID, summary string, round int) {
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

func (f *workNotPersistedFixture) finishOriginTurn(t *testing.T) {
	t.Helper()
	f.repo.runtimeStore.mu.Lock()
	turn := f.repo.runtimeStore.turns[f.turnID]
	turn.State = pa.TurnSucceeded
	f.repo.runtimeStore.turns[f.turnID] = turn
	f.repo.runtimeStore.c.ActiveTurnID = ""
	f.repo.runtimeStore.mu.Unlock()
}

func assertSameWorkLinkJSON(t *testing.T, got, want pa.WorkLink) {
	t.Helper()
	a, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	if string(a) != string(b) {
		t.Fatalf("WorkLink mismatch:\n got: %s\nwant: %s", a, b)
	}
}

func TestWorkBridgeAutoCloseFalseCrossProjectSyncStatusAndReminder(t *testing.T) {
	autoClose := false
	f := newWorkNotPersistedFixture(t, true, &autoClose)
	ctx := context.Background()

	link, err := f.engine.DispatchWork(ctx, f.request)
	if err != nil {
		t.Fatalf("DispatchWork with auto_close=false failed: %v", err)
	}
	if link.AutoClose == nil || *link.AutoClose {
		t.Fatalf("expected AutoClose=false, got %+v", link.AutoClose)
	}
	waitBridgeSpawn(t, f.broker, link.TaskID)

	// Negative security check: mismatched AutoClose value must still be denied as work_snapshot.
	r, _, err := f.broker.Ledger.Record(ctx, link.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	forged := orchestrator.AssistantWorkSnapshotOf(r)
	forged.Owner.AutoClose = nil
	var failure *pa.Failure
	if err := f.bridge.Sync(ctx, forged); !errors.As(err, &failure) || failure.Code != pa.ScopeDenied || failure.Field != "work_snapshot" {
		t.Fatalf("mismatched AutoClose was not rejected: %v", err)
	}

	// Worker reminder on executing auto_close=false task must succeed, not fail work_snapshot.
	_, secret, err := taskdir.LoadCredential(f.broker.Ledger.Resources.Tasks.Path(link.TaskID))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.broker.Ledger.Accept(ctx, link.TaskID, secret); err != nil {
		t.Fatal(err)
	}
	r, _, err = f.broker.Ledger.Record(ctx, link.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	remLink, remMsgID, err := f.bridge.SyncWorkerReminder(ctx, botsvc.WorkerReminder{
		TaskID: link.TaskID, Round: 1, Conditions: model.WorkerUnreportedIdle,
		State: session.StateIdle, At: time.Now(),
	}, *r.AssistantOwner)
	if err != nil || remMsgID == "" || remLink.TaskID != link.TaskID {
		t.Fatalf("SyncWorkerReminder with auto_close=false failed: link=%+v msg=%q err=%v", remLink, remMsgID, err)
	}

	// Repeated Status calls on unchanged auto_close=false link must be no-ops.
	if _, err := f.bridge.Status(ctx, f.request.Actor, link.TaskID); err != nil {
		t.Fatalf("first Status after accept: %v", err)
	}
	before, _ := f.repo.Export(ctx, f.request.Command.Key)
	commitsBefore := f.repo.workLinkCommits.Load()
	for range 3 {
		view, err := f.bridge.StatusWithSession(ctx, f.request.Actor, link.TaskID)
		if err != nil {
			t.Fatalf("StatusWithSession with auto_close=false failed: %v", err)
		}
		if view.TaskID != link.TaskID || view.Session == nil || !strings.Contains(view.Session.LastOutput, f.lastScreen) {
			t.Fatalf("StatusWithSession missing live output: %+v", view)
		}
	}
	after, _ := f.repo.Export(ctx, f.request.Command.Key)
	if len(after.Events) != len(before.Events) || f.repo.workLinkCommits.Load() != commitsBefore {
		t.Fatalf("repeated Status on unchanged auto_close=false link wrote duplicate commits: events %d->%d commits %d->%d",
			len(before.Events), len(after.Events), commitsBefore, f.repo.workLinkCommits.Load())
	}

	// Receipt lookup agrees with Status lookup, including live session.last_output.
	receipt, err := f.bridge.Receipt(ctx, f.request.Actor, f.request.Command.IdempotencyKey)
	if err != nil || receipt.State != WorkReceiptAccepted || receipt.TaskID != link.TaskID || receipt.Link == nil {
		t.Fatalf("Receipt failed: %+v %v", receipt, err)
	}
	view, err := f.bridge.StatusWithSession(ctx, f.request.Actor, link.TaskID)
	if err != nil {
		t.Fatalf("StatusWithSession failed: %v", err)
	}
	assertSameWorkLinkJSON(t, view.WorkLink, *receipt.Link)
	if receipt.Session == nil || !strings.Contains(receipt.Session.LastOutput, f.lastScreen) {
		t.Fatalf("Receipt missing live session.last_output: %+v", receipt.Session)
	}
}

func TestWorkNotPersistedMidDispatchReconcilesScopeSnapshotAndExactOnceReview(t *testing.T) {
	autoClose := false
	f := newWorkNotPersistedFixture(t, true, &autoClose)
	ctx := context.Background()

	// Inject projection persistence failure mid-dispatch to force pa_outcome_unknown / work_not_persisted.
	f.repo.setFailProjection(true)
	_, err := f.engine.DispatchWork(ctx, f.request)
	var failure *pa.Failure
	wantID := botsvc.AssistantTaskID(f.request.Command)
	if !errors.As(err, &failure) || failure.Code != pa.OutcomeUnknown || failure.Field != "work_not_persisted" || failure.TaskID != wantID {
		t.Fatalf("expected pa_outcome_unknown/work_not_persisted with task_id %s, got %v", wantID, err)
	}
	waitBridgeSpawn(t, f.broker, wantID)
	x, _ := f.repo.Export(ctx, f.request.Command.Key)
	if len(x.WorkLinks) != 0 {
		t.Fatalf("expected no persisted WorkLink after injected work_not_persisted, got %+v", x.WorkLinks)
	}

	// Clear the injected failure and finish the originating turn so the review turn can run.
	f.repo.setFailProjection(false)
	f.finishOriginTurn(t)

	// Worker reports round 1. Broker outbox delivers completion to the Bot even though dispatch returned work_not_persisted.
	const reportSummary = "Round 1 report body: root cause identified and fixed."
	submitRoundReport(t, f.broker, wantID, reportSummary, 1)

	review := receivePrompt(t, f.provider)
	if pa.WorkCompletionTask(review.Turn) != wantID {
		t.Fatalf("unexpected review turn: %+v", review.Turn)
	}
	if review.Quote == nil || !strings.Contains(review.Quote.Text, reportSummary) {
		t.Fatalf("review turn missing quoted report body: %+v", review.Quote)
	}
	f.provider.session().reply <- PromptResult{FinalText: "Reviewed round 1."}
	awaitTurn(t, &runtimeFixture{store: f.repo.runtimeStore, key: f.request.Command.Key}, review.Turn.ID, pa.TurnSucceeded)

	// Replaying the completion delivery must be strictly idempotent: no second review turn or duplicate report message.
	r, _, err := f.broker.Ledger.Record(ctx, wantID)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.broker.Bots.AssistantBridge.WorkCompleted(ctx, orchestrator.AssistantWorkSnapshotOf(r)); err != nil {
		t.Fatalf("replayed AssistantWorkCompleted failed: %v", err)
	}
	x, _ = f.repo.Export(ctx, f.request.Command.Key)
	reviewTurns := 0
	for _, turn := range x.Turns {
		if pa.WorkCompletionTask(turn) == wantID {
			reviewTurns++
		}
	}
	if reviewTurns != 1 || f.provider.count() != 1 {
		t.Fatalf("expected exactly one review turn, got turns=%d prompts=%d", reviewTurns, f.provider.count())
	}
	reportMessages := 0
	for _, msg := range x.Messages {
		if msg.ID == fmt.Sprintf("work-result-%s-report-1", wantID) {
			reportMessages++
			if !strings.Contains(msg.Text, reportSummary) {
				t.Fatalf("persisted report message missing summary: %q", msg.Text)
			}
		}
	}
	if reportMessages != 1 {
		t.Fatalf("expected exactly one persisted report message, got %d", reportMessages)
	}

	// Scope + snapshot check: task_id lookup matches idempotency_key lookup and both include report body and live output.
	statusView, err := f.bridge.StatusWithSession(ctx, f.request.Actor, wantID)
	if err != nil {
		t.Fatalf("StatusWithSession after reconciliation failed: %v", err)
	}
	receipt, err := f.bridge.Receipt(ctx, f.request.Actor, f.request.Command.IdempotencyKey)
	if err != nil || receipt.State != WorkReceiptAccepted || receipt.TaskID != wantID || receipt.Link == nil {
		t.Fatalf("Receipt after reconciliation failed: %+v %v", receipt, err)
	}
	assertSameWorkLinkJSON(t, statusView.WorkLink, *receipt.Link)
	if statusView.State != pa.WorkAwaitingDispatcher || statusView.ReportRound != 1 || statusView.ReportStatus != "success" || !statusView.ContinuationEnabled {
		t.Fatalf("unexpected reconciled snapshot: %+v", statusView.WorkLink)
	}
	if !strings.Contains(statusView.Report, reportSummary) || receipt.Report != statusView.Report {
		t.Fatalf("report body mismatch: status=%q receipt=%q", statusView.Report, receipt.Report)
	}
	if statusView.Session == nil || !strings.Contains(statusView.Session.LastOutput, f.lastScreen) {
		t.Fatalf("StatusWithSession missing live session.last_output: %+v", statusView.Session)
	}
	if receipt.Session == nil || !strings.Contains(receipt.Session.LastOutput, f.lastScreen) {
		t.Fatalf("Receipt missing live session.last_output: %+v", receipt.Session)
	}

	// Another Bot on the same machine can read ordinary work status across Projects,
	// while idempotency_key receipts stay scoped to the owning Bot and foreign
	// machine actors remain denied.
	peerFence := f.request.Actor.Fence
	peerFence.Key.BotID = "unrelated-bot"
	peerFence.Project.ProjectID = "unrelated-project"
	peerFence.Project.CanonicalID = "canonical-unrelated"
	savedCurrent := *f.current
	f.current.Fence = peerFence
	f.current.Project.Scope = peerFence.Project
	peerActor, err := f.broker.Bots.AssistantAuthority.Issue(ctx, peerFence, []pa.ActorOperation{pa.ReadWork}, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.bridge.StatusWithSession(ctx, peerActor, wantID); err != nil {
		t.Fatalf("same-machine cross-project task_id lookup refused: %v", err)
	}
	if _, err := f.bridge.Receipt(ctx, peerActor, f.request.Command.IdempotencyKey); pa.Code(err) != pa.NotFound {
		t.Fatalf("foreign idempotency_key lookup not hidden as not_found: %v", err)
	}
	foreignFence := peerFence
	foreignFence.Key.MachineID = "other-machine"
	foreignFence.Project.MachineID = "other-machine"
	f.current.Fence = foreignFence
	f.current.Project.Scope = foreignFence.Project
	if _, err := f.broker.Bots.AssistantAuthority.Issue(ctx, foreignFence, []pa.ActorOperation{pa.ReadWork}, time.Now().Add(time.Hour)); pa.Code(err) != pa.ScopeDenied {
		t.Fatalf("foreign machine authority not denied: %v", err)
	}
	*f.current = savedCurrent
}

func TestWorkNotPersistedMidDispatchReconcilesBeforeWorkerReminder(t *testing.T) {
	autoClose := false
	f := newWorkNotPersistedFixture(t, false, &autoClose)
	ctx := context.Background()

	f.repo.setFailProjection(true)
	_, err := f.engine.DispatchWork(ctx, f.request)
	var failure *pa.Failure
	wantID := botsvc.AssistantTaskID(f.request.Command)
	if !errors.As(err, &failure) || failure.Code != pa.OutcomeUnknown || failure.Field != "work_not_persisted" || failure.TaskID != wantID {
		t.Fatalf("expected work_not_persisted, got %v", err)
	}
	waitBridgeSpawn(t, f.broker, wantID)

	_, secret, err := taskdir.LoadCredential(f.broker.Ledger.Resources.Tasks.Path(wantID))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.broker.Ledger.Accept(ctx, wantID, secret); err != nil {
		t.Fatal(err)
	}
	f.repo.setFailProjection(false)
	f.finishOriginTurn(t)

	r, _, err := f.broker.Ledger.Record(ctx, wantID)
	if err != nil {
		t.Fatal(err)
	}
	rem := botsvc.WorkerReminder{
		TaskID: wantID, Round: 1, Conditions: model.WorkerUnreportedIdle,
		State: session.StateIdle, At: time.Now(),
	}
	remLink, msgID, err := f.bridge.SyncWorkerReminder(ctx, rem, *r.AssistantOwner)
	if err != nil || msgID == "" {
		t.Fatalf("SyncWorkerReminder failed after work_not_persisted: link=%+v msg=%q err=%v", remLink, msgID, err)
	}
	if err := f.engine.WakeWorkerReminder(ctx, remLink, msgID, f.feature, f.source); err != nil {
		t.Fatalf("WakeWorkerReminder failed after reconciliation: %v", err)
	}
	prompt := receivePrompt(t, f.provider)
	if prompt.Quote == nil || prompt.Quote.MessageID != msgID {
		t.Fatalf("worker reminder turn did not quote reminder message %s: %+v", msgID, prompt.Quote)
	}
	f.provider.session().reply <- PromptResult{FinalText: "Checked worker."}
	awaitTurn(t, &runtimeFixture{store: f.repo.runtimeStore, key: f.request.Command.Key}, prompt.Turn.ID, pa.TurnSucceeded)

	if err := f.engine.WakeWorkerReminder(ctx, remLink, msgID, f.feature, f.source); err != nil {
		t.Fatalf("replayed WakeWorkerReminder failed: %v", err)
	}
	if f.provider.count() != 1 {
		t.Fatalf("replayed WakeWorkerReminder queued a duplicate turn: prompts=%d", f.provider.count())
	}
}

func TestStatusMatchesReceiptWhenOwnerMovedConversation(t *testing.T) {
	autoClose := false
	f := newWorkNotPersistedFixture(t, false, &autoClose)
	ctx := context.Background()

	link, err := f.engine.DispatchWork(ctx, f.request)
	if err != nil {
		t.Fatalf("DispatchWork failed: %v", err)
	}
	waitBridgeSpawn(t, f.broker, link.TaskID)
	const reportSummary = "Report body visible after conversation move."
	submitRoundReport(t, f.broker, link.TaskID, reportSummary, 1)

	movedFence := f.request.Actor.Fence
	movedFence.ConversationID = "chat-2"
	f.current.Fence = movedFence
	f.repo.runtimeStore.mu.Lock()
	f.repo.runtimeStore.bot.ConversationID = "chat-2"
	f.repo.runtimeStore.c.ID = "chat-2"
	f.repo.runtimeStore.work = nil
	f.repo.runtimeStore.mu.Unlock()
	movedActor, err := f.broker.Bots.AssistantAuthority.Issue(ctx, movedFence, []pa.ActorOperation{pa.ReadWork}, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}

	receipt, err := f.bridge.Receipt(ctx, movedActor, f.request.Command.IdempotencyKey)
	if err != nil || receipt.State != WorkReceiptAccepted || receipt.Link == nil {
		t.Fatalf("Receipt from moved conversation failed: %+v %v", receipt, err)
	}
	statusView, err := f.bridge.StatusWithSession(ctx, movedActor, link.TaskID)
	if err != nil {
		t.Fatalf("StatusWithSession from moved conversation failed: %v", err)
	}
	assertSameWorkLinkJSON(t, statusView.WorkLink, *receipt.Link)
	if !strings.Contains(statusView.Report, reportSummary) || receipt.Report != statusView.Report {
		t.Fatalf("report body mismatch after move: status=%q receipt=%q", statusView.Report, receipt.Report)
	}
	if statusView.Session == nil || receipt.Session == nil || statusView.Session.LastOutput != receipt.Session.LastOutput {
		t.Fatalf("session mismatch after move: status=%+v receipt=%+v", statusView.Session, receipt.Session)
	}
	x, _ := f.repo.Export(ctx, movedFence.Key)
	if len(x.WorkLinks) != 0 {
		t.Fatalf("Status polluted moved conversation WorkLinks: %+v", x.WorkLinks)
	}
}

func TestWorkNotPersistedStatusBeforeDeliveryStillDeliversReviewOnce(t *testing.T) {
	autoClose := false
	f := newWorkNotPersistedFixture(t, true, &autoClose)
	ctx := context.Background()

	var heldMu sync.Mutex
	var held []botsvc.AssistantWorkSnapshot
	f.broker.Bots.AssistantBridge.(*botsvc.AssistantBridgeFuncs).OnWorkCompleted = func(_ context.Context, completion botsvc.AssistantWorkSnapshot) error {
		heldMu.Lock()
		held = append(held, completion)
		heldMu.Unlock()
		return nil
	}

	f.repo.setFailProjection(true)
	_, err := f.engine.DispatchWork(ctx, f.request)
	var failure *pa.Failure
	wantID := botsvc.AssistantTaskID(f.request.Command)
	if !errors.As(err, &failure) || failure.Code != pa.OutcomeUnknown || failure.Field != "work_not_persisted" || failure.TaskID != wantID {
		t.Fatalf("expected work_not_persisted with task_id %s, got %v", wantID, err)
	}
	if _, err := f.engine.DispatchWork(ctx, f.request); !errors.As(err, &failure) || failure.Code != pa.OutcomeUnknown || failure.Field != "work_not_persisted" || failure.TaskID != wantID {
		t.Fatalf("retry while failing did not return work_not_persisted: %v", err)
	}
	waitBridgeSpawn(t, f.broker, wantID)
	if f.launcher.calls.Load() != 1 {
		t.Fatalf("retry launched duplicate worker: calls=%d", f.launcher.calls.Load())
	}

	const reportSummary = "Round 1 report reconciled via Status before review wake."
	submitRoundReport(t, f.broker, wantID, reportSummary, 1)

	f.repo.setFailProjection(false)
	f.finishOriginTurn(t)

	view, err := f.bridge.StatusWithSession(ctx, f.request.Actor, wantID)
	if err != nil {
		t.Fatalf("StatusWithSession reconciliation failed: %v", err)
	}
	if view.State != pa.WorkAwaitingDispatcher || view.ReportRound != 1 || !strings.Contains(view.Report, reportSummary) || view.Session == nil || !strings.Contains(view.Session.LastOutput, f.lastScreen) {
		t.Fatalf("reconciled StatusWithSession unexpected: %+v", view)
	}
	receipt, err := f.bridge.Receipt(ctx, f.request.Actor, f.request.Command.IdempotencyKey)
	if err != nil || receipt.State != WorkReceiptAccepted || receipt.Link == nil {
		t.Fatalf("Receipt failed: %+v %v", receipt, err)
	}
	assertSameWorkLinkJSON(t, view.WorkLink, *receipt.Link)
	if receipt.Report != view.Report || receipt.Session == nil || receipt.Session.LastOutput != view.Session.LastOutput {
		t.Fatalf("Receipt diverged from StatusWithSession: receipt=%+v view=%+v", receipt, view)
	}

	x, _ := f.repo.Export(ctx, f.request.Command.Key)
	reportMsgID := fmt.Sprintf("work-result-%s-report-1", wantID)
	foundReport := false
	for _, m := range x.Messages {
		if m.ID == reportMsgID && strings.Contains(m.Text, reportSummary) {
			foundReport = true
		}
	}
	if !foundReport {
		t.Fatalf("Status reconciliation did not persist report message %s: %+v", reportMsgID, x.Messages)
	}

	heldMu.Lock()
	deliveries := append([]botsvc.AssistantWorkSnapshot(nil), held...)
	heldMu.Unlock()
	if len(deliveries) == 0 {
		t.Fatal("expected broker to emit completion snapshot for round 1")
	}
	for range 2 {
		snap := deliveries[len(deliveries)-1]
		if err := f.bridge.Sync(ctx, snap); err != nil {
			t.Fatalf("Sync during delayed completion failed: %v", err)
		}
		if err := f.engine.WakeWorkCompletion(ctx, snap.Link, f.feature, f.source); err != nil {
			t.Fatalf("WakeWorkCompletion failed: %v", err)
		}
	}
	review := receivePrompt(t, f.provider)
	if pa.WorkCompletionTask(review.Turn) != wantID || review.Quote == nil || !strings.Contains(review.Quote.Text, reportSummary) {
		t.Fatalf("unexpected review prompt: %+v", review)
	}
	f.provider.session().reply <- PromptResult{FinalText: "Reviewed after Status reconciliation."}
	awaitTurn(t, &runtimeFixture{store: f.repo.runtimeStore, key: f.request.Command.Key}, review.Turn.ID, pa.TurnSucceeded)

	x, _ = f.repo.Export(ctx, f.request.Command.Key)
	reportMsgs, reviewTurns := 0, 0
	for _, m := range x.Messages {
		if m.ID == reportMsgID {
			reportMsgs++
		}
	}
	for _, turn := range x.Turns {
		if pa.WorkCompletionTask(turn) == wantID {
			reviewTurns++
		}
	}
	if reportMsgs != 1 || reviewTurns != 1 || f.provider.count() != 1 {
		t.Fatalf("expected 1 report message and 1 review turn, got messages=%d turns=%d prompts=%d", reportMsgs, reviewTurns, f.provider.count())
	}
}

func TestPersistentProjectionFailureAgreesAcrossTaskIDAndIdempotencyKey(t *testing.T) {
	autoClose := false
	f := newWorkNotPersistedFixture(t, true, &autoClose)
	ctx := context.Background()

	f.repo.setFailProjection(true)
	_, err := f.engine.DispatchWork(ctx, f.request)
	var failure *pa.Failure
	wantID := botsvc.AssistantTaskID(f.request.Command)
	if !errors.As(err, &failure) || failure.Code != pa.OutcomeUnknown || failure.Field != "work_not_persisted" || failure.TaskID != wantID {
		t.Fatalf("expected work_not_persisted, got %v", err)
	}
	waitBridgeSpawn(t, f.broker, wantID)
	const reportSummary = "Report available during ongoing projection failure."
	submitRoundReport(t, f.broker, wantID, reportSummary, 1)

	// While projection persistence is STILL failing, both task_id and
	// idempotency_key return the same broker facts and ProjectionPending=true.
	view, err := f.bridge.StatusWithSession(ctx, f.request.Actor, wantID)
	if err != nil {
		t.Fatalf("StatusWithSession during projection failure failed: %v", err)
	}
	receipt, err := f.bridge.Receipt(ctx, f.request.Actor, f.request.Command.IdempotencyKey)
	if err != nil || receipt.State != WorkReceiptAccepted || receipt.Link == nil {
		t.Fatalf("Receipt during projection failure failed: %+v %v", receipt, err)
	}
	assertSameWorkLinkJSON(t, view.WorkLink, *receipt.Link)
	if !view.ProjectionPending || !receipt.ProjectionPending {
		t.Fatalf("expected ProjectionPending=true on both lookups: view=%v receipt=%v", view.ProjectionPending, receipt.ProjectionPending)
	}
	if !strings.Contains(view.Report, reportSummary) || receipt.Report != view.Report {
		t.Fatalf("report mismatch during projection failure: view=%q receipt=%q", view.Report, receipt.Report)
	}
	if view.Session == nil || receipt.Session == nil || view.Session.LastOutput != receipt.Session.LastOutput {
		t.Fatalf("session mismatch during projection failure: view=%+v receipt=%+v", view.Session, receipt.Session)
	}
}

func TestRootDeliverySummaryStaysBoundToDeliveredReportIDAndConversation(t *testing.T) {
	f := newWorkNotPersistedFixture(t, false, nil)
	ctx := context.Background()

	const (
		rootID   = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
		termID   = "%80"
		origConv = "root-conv-A"
		reused   = "foreign-conv-B"
	)
	openedAtTime := time.Now().Add(-5 * time.Minute).UTC().Truncate(time.Second)
	deliveredAtTime := time.Now().Add(-2 * time.Minute).UTC().Truncate(time.Second)
	openedAt := openedAtTime.Unix()
	deliveredAt := deliveredAtTime.Unix()

	// Seed a delivered Bot-opened Root whose DeliveryID is "rep-a" and DeliverySummary is "Report A body".
	// Then append a later ordinary session.delivered event B (no report ID) on the same terminal.
	rawRoot, err := json.Marshal(map[string]any{
		"id":          rootID,
		"request_id":  botsvc.AssistantTaskID(f.request.Command),
		"state":       "briefed",
		"assistant":   "codex",
		"project_dir": f.targetDir,
		"label":       "Delivered Root",
		"created_at":  openedAt,
		"briefed_at":  openedAt,
		"executor": map[string]any{
			"terminal_id": termID,
			"backend":     "tmux",
			"opened_at":   openedAt,
		},
		"bot_owner": map[string]any{
			"fence":            f.request.Actor.Fence,
			"turn_id":          f.turnID,
			"command":          f.request.Command,
			"request_hash":     botsvc.AssistantRequestHash(f.request),
			"bot_name":         "Bot",
			"delivered_at":     deliveredAt,
			"delivery_id":      "rep-a",
			"delivery_summary": "Report A body",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := proposalstore.NewHandover(f.broker.Ledger.Store.Events.(*store.Store).DB()).CreateOpened(ctx, ledger.TableRootAssignments, ledger.Opened{
		ID: rootID, State: "briefed", CreatedAt: openedAtTime, UpdatedAt: deliveredAtTime, Record: rawRoot,
	}, nil); err != nil {
		t.Fatal(err)
	}
	// Later ordinary report B on the same terminal (no ID, newer timestamp).
	laterEvent, _ := json.Marshal(map[string]any{
		"conversation": origConv,
		"summary":      "Later ordinary report B body",
		"at":           deliveredAt + 60,
	})
	if _, err := f.broker.Ledger.Store.Events.AppendWithEffects(ctx, ledger.Event{
		Kind: "session.delivered", Subject: termID, Payload: laterEvent,
	}); err != nil {
		t.Fatal(err)
	}

	view, err := f.bridge.StatusWithSession(ctx, f.request.Actor, rootID)
	if err != nil {
		t.Fatalf("Root StatusWithSession failed: %v", err)
	}
	if view.Report != "Report A body" {
		t.Fatalf("Root StatusWithSession returned wrong report body: got %q, want %q", view.Report, "Report A body")
	}

	// Legacy Root without DeliverySummary on a reused terminal with a foreign conversation
	// must NOT attach the reused terminal's summary.
	const legacyRootID = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	rawLegacy, _ := json.Marshal(map[string]any{
		"id":          legacyRootID,
		"request_id":  "cccccccc-cccc-4ccc-8ccc-cccccccccccc",
		"state":       "briefed",
		"assistant":   "codex",
		"project_dir": f.targetDir,
		"label":       "Legacy Root",
		"created_at":  openedAt,
		"briefed_at":  openedAt,
		"executor": map[string]any{
			"terminal_id": "%99",
			"backend":     "tmux",
			"opened_at":   openedAt,
		},
		"bot_owner": map[string]any{
			"fence":        f.request.Actor.Fence,
			"turn_id":      f.turnID,
			"command":      f.request.Command,
			"request_hash": botsvc.AssistantRequestHash(f.request),
			"bot_name":     "Bot",
			"delivered_at": deliveredAt,
			"delivery_id":  "rep-legacy",
		},
	})
	if err := proposalstore.NewHandover(f.broker.Ledger.Store.Events.(*store.Store).DB()).CreateOpened(ctx, ledger.TableRootAssignments, ledger.Opened{
		ID: legacyRootID, State: "briefed", CreatedAt: openedAtTime, UpdatedAt: deliveredAtTime, Record: rawLegacy,
	}, nil); err != nil {
		t.Fatal(err)
	}
	reusedEvent, _ := json.Marshal(map[string]any{
		"id":           "rep-legacy",
		"conversation": reused,
		"summary":      "Reused terminal foreign summary",
		"at":           deliveredAt,
	})
	if _, err := f.broker.Ledger.Store.Events.AppendWithEffects(ctx, ledger.Event{
		Kind: "session.delivered", Subject: "%99", Payload: reusedEvent,
	}); err != nil {
		t.Fatal(err)
	}
	legacyView, err := f.bridge.StatusWithSession(ctx, f.request.Actor, legacyRootID)
	if err != nil {
		t.Fatalf("Legacy Root StatusWithSession failed: %v", err)
	}
	if legacyView.Report != "" {
		t.Fatalf("Legacy Root attached foreign reused-terminal summary: %q", legacyView.Report)
	}
}
