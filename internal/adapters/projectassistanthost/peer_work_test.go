package projectassistanthost

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/app/cloudops"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
)

type peerWorkTools interface {
	Dispatch(context.Context, string, string, string, []string) (pa.WorkLink, error)
	Status(context.Context, string) (pa.WorkLink, error)
	MessageWork(context.Context, string, string, string) (pa.WorkMessageReceipt, error)
	MessageBot(context.Context, pa.BotMessageRequest) (pa.Exchange, error)
}

// A Bot answering another Bot's message_bot runs in a private thread worker.
// That turn reads and adds to the work this same Bot dispatched from its own
// chat, and to work any other Bot of the same Project dispatched.
func TestPeerRequestTurnReachesItsProjectsDispatchedWork(t *testing.T) {
	ctx := context.Background()
	f := newHostFixture(t)
	f.o.Limits.MaxBots = 4
	f.rawBroker.Host.Live = func(context.Context) []session.Session {
		return []session.Session{{ID: "%80", Backend: session.BackendTmux, Assistant: session.AssistantCodex, ConversationID: "worker-conversation"}}
	}
	var mu sync.Mutex
	var typed []string
	f.setBrokerType(func(_ context.Context, _, text string) error {
		mu.Lock()
		defer mu.Unlock()
		typed = append(typed, text)
		return nil
	})
	// relayed returns the Session messages typed so far, not briefings.
	relayed := func() []transcript.Entry {
		mu.Lock()
		defer mu.Unlock()
		var out []transcript.Entry
		for _, line := range typed {
			if m, ok := transcript.SessionMessage(line, 1); ok {
				out = append(out, m)
			}
		}
		return out
	}
	f.start(t)
	f.enable(t)
	atlas, lens := f.create(t, "atlas"), f.create(t, "lens")
	useBackgroundPeerWorker(t, f, atlas.Key)

	// Atlas dispatches from its own chat, and the work Session signs in.
	if _, err := f.send(t, atlas, "dispatch"); err != nil {
		t.Fatal(err)
	}
	main := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)
	own, ok := main.q.Tools.(peerWorkTools)
	if !ok {
		t.Fatal("Atlas's chat has no work tools")
	}
	link, err := own.Dispatch(ctx, "work", "Show unconfirmed delivery", "Change only a.go in the isolated worktree.", []string{"a.go"})
	if err != nil {
		t.Fatal(err)
	}
	waitHostChildOpening(t, f.rawBroker, link.TaskID)
	_, secret, err := taskdir.LoadCredential(f.rawBroker.Ledger.Resources.Tasks.Path(link.TaskID))
	if err != nil || secret == "" {
		t.Fatal("the worker cannot load its credential", err)
	}
	fixtureEventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		for _, line := range typed {
			if strings.HasPrefix(line, "You are a Clawdline CHILD agent for task "+link.TaskID) {
				if strings.Contains(line, secret) {
					t.Fatal("worker briefing exposed its credential")
				}
				typed = nil
				return true
			}
		}
		return false
	})
	if _, err = f.rawBroker.Ledger.Accept(ctx, link.TaskID, secret); err != nil {
		t.Fatal(err)
	}
	main.reply <- app.PromptResult{FinalText: "Dispatched."}
	fixtureEventually(t, func() bool {
		turn, err := f.h.store.Export(ctx, atlas.Key)
		return err == nil && turn.Conversation.ActiveTurnID == ""
	})

	// Lens dispatches work of its own, then asks Atlas to pass on a spec.
	if _, err = f.send(t, lens, "ask"); err != nil {
		t.Fatal(err)
	}
	asker := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)
	lensTools, ok := asker.q.Tools.(peerWorkTools)
	if !ok {
		t.Fatal("Lens's chat has no work tools")
	}
	foreign, err := lensTools.Dispatch(ctx, "lens-work", "Check the delivery copy", "Change only a.go in the isolated worktree.", []string{"a.go"})
	if err != nil {
		t.Fatal(err)
	}
	x, err := lensTools.MessageBot(ctx, pa.BotMessageRequest{TargetBotID: atlas.Key.BotID, Text: "Please add the new delivery spec to your running task.", IdempotencyKey: "spec"})
	if err != nil || x.RequestWorkerID == "" {
		t.Fatalf("request was not assigned to Atlas's thread worker: %+v, %v", x, err)
	}
	waitHostChildOpening(t, f.rawBroker, foreign.TaskID)
	asker.reply <- app.PromptResult{FinalText: "Asked Atlas."}
	fixtureEventually(t, func() bool {
		turn, err := f.h.store.Turn(ctx, lens.Key, x.SourceTurnID)
		return err == nil && turn.State == pa.TurnSucceeded
	})
	f.h.tickBackgroundTasks(ctx)
	worker := fixtureReceive(t, f.p.sessions)
	request := fixtureReceive(t, f.p.sent)
	if request.Turn.Origin != pa.BotRequestOrigin || worker.q.Bot.Key == atlas.Key {
		t.Fatalf("not a peer-request worker turn: %+v", request.Turn)
	}
	peer, ok := worker.q.Tools.(peerWorkTools)
	if !ok {
		t.Fatal("the peer-request turn has no work tools")
	}

	read, err := peer.Status(ctx, link.TaskID)
	if err != nil || read.TaskID != link.TaskID || read.State != pa.WorkExecuting {
		t.Fatalf("work_status on Atlas's own work from the peer-request turn: %+v, %v", read, err)
	}
	sent, err := peer.MessageWork(ctx, link.TaskID, "Show 'delivery not confirmed' when no receipt arrives.", "spec-1")
	if err != nil || sent.Stage != pa.WorkMessageDelivered {
		t.Fatalf("message_work on Atlas's own work from the peer-request turn: %+v, %v", sent, err)
	}
	lines := relayed()
	if len(lines) != 1 {
		t.Fatalf("typed %d messages, want 1: %+v", len(lines), lines)
	}
	m := lines[0]
	if !strings.Contains(m.Text, "來自 Bot atlas（派工者）") || !strings.Contains(m.Text, "轉述 Bot lens 的請求") ||
		!strings.Contains(m.Text, "relaying a request from Bot lens") || !strings.Contains(m.Text, "not the person's authorization") ||
		!strings.HasSuffix(m.Text, "Show 'delivery not confirmed' when no receipt arrives.") {
		t.Fatalf("the worker cannot tell the message relays another Bot's request: %+v", m)
	}

	// Lens works in the same Project, so its work is in reach too.
	if read, err := peer.Status(ctx, foreign.TaskID); err != nil || read.TaskID != foreign.TaskID {
		t.Fatalf("work_status on another Bot's work in the same Project: %+v, %v", read, err)
	}
	worker.reply <- app.PromptResult{FinalText: "Passed the spec to my running task."}
}

// A Bot answering another Bot's message_bot does the requested work itself:
// it dispatches into its own Project and drives tabs it opened in that turn.
// Another Project still needs the person, who cannot be asked in a peer turn.
func TestPeerRequestTurnDispatchesAndUsesItsOwnBrowser(t *testing.T) {
	ctx := context.Background()
	f, _, chrome := browserFixture(t)
	f.o.Limits.MaxBots = 4
	f.start(t)
	f.enable(t)
	atlas, lens := f.create(t, "atlas"), f.create(t, "lens")
	useBackgroundPeerWorker(t, f, atlas.Key)

	if _, err := f.send(t, lens, "ask"); err != nil {
		t.Fatal(err)
	}
	asker := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)
	lensTools := asker.q.Tools.(peerWorkTools)
	x, err := lensTools.MessageBot(ctx, pa.BotMessageRequest{TargetBotID: atlas.Key.BotID, Text: "Please dispatch the fix and take a 390px screenshot.", IdempotencyKey: "fix"})
	if err != nil || x.RequestWorkerID == "" {
		t.Fatalf("request was not assigned to Atlas's thread worker: %+v, %v", x, err)
	}
	asker.reply <- app.PromptResult{FinalText: "Asked Atlas."}
	fixtureEventually(t, func() bool {
		turn, err := f.h.store.Turn(ctx, lens.Key, x.SourceTurnID)
		return err == nil && turn.State == pa.TurnSucceeded
	})
	f.h.tickBackgroundTasks(ctx)
	worker := fixtureReceive(t, f.p.sessions)
	request := fixtureReceive(t, f.p.sent)
	if request.Turn.Origin != pa.BotRequestOrigin || worker.q.Bot.Key == atlas.Key {
		t.Fatalf("not a peer-request worker turn: %+v", request.Turn)
	}
	peer := worker.q.Tools.(peerWorkTools)

	link, err := peer.Dispatch(ctx, "peer-work", "Fix the peer-turn tools", "Change only a.go in the isolated worktree.", []string{"a.go"})
	if err != nil || link.TaskID == "" {
		t.Fatalf("dispatch_work from the peer-request turn: %+v, %v", link, err)
	}
	var refused *pa.Failure
	other := worker.q.Tools.(interface {
		DispatchToProject(context.Context, string, string, string, []string, string) (pa.WorkLink, error)
	})
	if _, err = other.DispatchToProject(ctx, "peer-other", "Elsewhere", "Change only a.go.", []string{"a.go"}, "elsewhere"); !errors.As(err, &refused) || refused.Code != pa.ScopeDenied {
		t.Fatalf("without a folder resolver, cross-project dispatch should refuse cleanly: %v", err)
	}
	// The exchange traces to a person turn in the sender's chat.
	rootCtx := pa.WithDispatchChoice(ctx, pa.DispatchChoice{Mode: pa.DispatchModeRoot})
	root, err := peer.Dispatch(rootCtx, "peer-root", "Integrate the fix", "Merge and push the fix.", []string{})
	if err != nil || root.TaskID == "" || root.Fence != request.Turn.Fence || root.TurnID != request.Turn.ID {
		t.Fatalf("the person-rooted request did not open a Root owned by the request turn: %+v %v", root, err)
	}
	if receipt, err := worker.q.Tools.(app.WorkReceiptTools).WorkReceipt(ctx, "peer-root"); err != nil || receipt.State != app.WorkReceiptAccepted || receipt.TaskID != root.TaskID {
		t.Fatalf("request worker's Root receipt: %+v %v", receipt, err)
	}
	waitHostChildOpening(t, f.rawBroker, link.TaskID)
	waitHostRootBrief(t, f.rawBroker, root.TaskID)

	tools := browserToolsOf(t, worker)
	if r := chrome.run(t, tools, "open", `{"url":"http://127.0.0.1:9/page"}`); r.err != nil {
		t.Fatalf("browser open from the peer-request turn: %v", r.err)
	}
	if r := chrome.run(t, tools, "screenshot", ""); r.err != nil {
		t.Fatalf("browser screenshot from the peer-request turn: %v", r.err)
	}
	owner := BrowserOwner(worker.q.Binding.Fence, worker.q.Binding.ForgottenThrough)
	if got := chrome.b.OwnerOf(31); got != owner {
		t.Fatalf("tab owner = %q, want the worker's own %q", got, owner)
	}
	status, err := tools.BrowserStatus(ctx)
	if err != nil || len(status.Tabs) != 1 || status.Tabs[0].Tab != 31 {
		t.Fatalf("browser_status from the peer-request turn: %+v, %v", status, err)
	}
	worker.reply <- app.PromptResult{FinalText: "Dispatched and captured."}
}

// Work a Bot dispatches while answering another Bot belongs to its main chat:
// a notice there names who asked and the task, the task attaches to it, the
// main chat's work_status reads it and its completion wakes the main chat,
// not the hidden thread that dispatched it.
func TestPeerDispatchedWorkLandsInTheMainChat(t *testing.T) {
	ctx := context.Background()
	f, _, _ := browserFixture(t)
	f.o.Limits.MaxBots = 4
	f.o.ProductLanguage = func() string { return "zh-Hant" }
	f.o.Reader = f.st.ProjectAssistantReader()
	f.o.ReadViewByteLimit = cloudops.ReadPlaintextBytesLimit
	f.start(t)
	f.enable(t)
	atlas, lens := f.create(t, "atlas"), f.create(t, "lens")
	useBackgroundPeerWorker(t, f, atlas.Key)
	if _, err := f.send(t, lens, "ask"); err != nil {
		t.Fatal(err)
	}
	asker := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)
	x, err := asker.q.Tools.(peerWorkTools).MessageBot(ctx, pa.BotMessageRequest{TargetBotID: atlas.Key.BotID, Text: "Please dispatch the fix.", IdempotencyKey: "fix"})
	if err != nil {
		t.Fatal(err)
	}
	asker.reply <- app.PromptResult{FinalText: "Asked Atlas."}
	fixtureEventually(t, func() bool {
		turn, err := f.h.store.Turn(ctx, lens.Key, x.SourceTurnID)
		return err == nil && turn.State == pa.TurnSucceeded
	})
	f.h.tickBackgroundTasks(ctx)
	worker := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)
	if worker.q.Bot.Key == atlas.Key {
		t.Fatal("the request did not run in Atlas's thread worker")
	}
	tools := worker.q.Tools.(peerWorkTools)
	service, err := f.h.Service()
	if err != nil {
		t.Fatal(err)
	}
	query := pa.ReadViewRequest{Key: atlas.Key, ConversationID: atlas.ConversationID, Mode: pa.ReadViewSnapshot, PageSize: 100}
	before, err := service.View(ctx, query)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tools.Dispatch(ctx, "refused-peer-work", "Refused dispatch", "Change only a.go.", []string{"../a.go"}); err == nil {
		t.Fatal("invalid claims reached admission")
	}
	refused, err := f.h.store.Export(ctx, atlas.Key)
	if err != nil {
		t.Fatal(err)
	}
	var failures int
	for _, message := range refused.Messages {
		if strings.HasPrefix(message.ID, "peer-dispatch-") {
			if message.Notice == nil || message.Notice.Key != pa.NoticePeerDispatchFailed || message.Notice.FailureCode != string(pa.ScopeDenied) || message.Notice.FailureField != "claims" {
				t.Fatalf("refused dispatch wrote a success notice: %+v", message)
			}
			failures++
		}
	}
	if failures != 1 || len(refused.WorkLinks) != 0 {
		t.Fatalf("refused dispatch should have one failure and no work link: failures=%d links=%d", failures, len(refused.WorkLinks))
	}
	link, err := tools.Dispatch(ctx, "peer-work", "Fix the header", "Change only a.go.", []string{"a.go"})
	if err != nil {
		t.Fatal(err)
	}
	// The same dispatch again is the same task and the same single notice.
	again, err := tools.Dispatch(ctx, "peer-work", "Fix the header", "Change only a.go.", []string{"a.go"})
	if err != nil || again.TaskID != link.TaskID {
		t.Fatalf("repeated dispatch: %+v, %v", again, err)
	}
	main, err := f.h.store.Export(ctx, atlas.Key)
	if err != nil {
		t.Fatal(err)
	}
	hidden, _ := f.h.store.Export(ctx, worker.q.Bot.Key)
	if link.Fence.Key != atlas.Key || len(main.WorkLinks) != 1 || len(hidden.WorkLinks) != 0 {
		t.Fatalf("task owned by %s; main chat links=%d, hidden thread links=%d", link.Fence.Key.BotID, len(main.WorkLinks), len(hidden.WorkLinks))
	}
	var notices []pa.Message
	for _, m := range main.Messages {
		if m.Kind == pa.NoticeMessage && m.TurnID == link.TurnID {
			notices = append(notices, m)
		}
	}
	if len(notices) != 1 || notices[0].Text != "應 Bot lens 的請求派出任務「Fix the header」。" {
		t.Fatalf("main-chat notice: %+v", notices)
	}
	if notice := notices[0].Notice; notice == nil || notice.Key != pa.NoticePeerDispatch || notice.Cause != link.TaskID || notice.Requester != lens.Name || notice.TaskTitle != link.Title || notice.RequesterAppearance == nil || *notice.RequesterAppearance != lens.Appearance {
		t.Fatalf("work notice lost its attribution: %+v", notice)
	}
	reloaded, err := service.View(ctx, query)
	if err != nil {
		t.Fatal(err)
	}
	query.Mode, query.SourceEpoch, query.AfterSeq = pa.ReadViewEvents, before.View.SourceEpoch, before.View.Head.EventFrontier
	live, err := service.View(ctx, query)
	if err != nil {
		t.Fatal(err)
	}
	var snapshotAnchor, liveAnchor, noticeEventSeq int64
	for _, item := range reloaded.View.Items {
		if item.Work != nil && item.Work.TaskID == link.TaskID {
			snapshotAnchor = item.AnchorMessageSeq
		}
	}
	for _, item := range live.View.Items {
		e := item.Event
		if e != nil && e.Message != nil && e.Message.ID == notices[0].ID {
			noticeEventSeq = e.Seq
		}
		if e != nil && e.Work != nil && e.Work.TaskID == link.TaskID {
			if noticeEventSeq == 0 || noticeEventSeq >= e.Seq {
				t.Fatal("the work event arrived before its owner notice")
			}
			liveAnchor = item.AnchorMessageSeq
		}
	}
	if snapshotAnchor != notices[0].Seq || liveAnchor != snapshotAnchor {
		t.Fatalf("notice sequence %d, snapshot anchor %d, live anchor %d", notices[0].Seq, snapshotAnchor, liveAnchor)
	}
	// The worker can still read the work it dispatched for its owner.
	if got, err := tools.Status(ctx, link.TaskID); err != nil || got.TaskID != link.TaskID {
		t.Fatalf("work_status from the thread worker: %+v, %v", got, err)
	}
	worker.reply <- app.PromptResult{FinalText: "Dispatched."}
	// Atlas's answer goes back to Lens as a reply turn.
	reply := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)
	if reply.q.Bot.Key != lens.Key {
		t.Fatalf("the answer went to %s, not Lens", reply.q.Bot.Key.BotID)
	}
	reply.reply <- app.PromptResult{FinalText: "Thanks."}
	fixtureEventually(t, func() bool {
		x, err := f.h.store.Export(ctx, lens.Key)
		return err == nil && x.Conversation.ActiveTurnID == ""
	})

	if _, err := f.send(t, atlas, "how is the fix going?"); err != nil {
		t.Fatal(err)
	}
	chat := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)
	if got, err := chat.q.Tools.(peerWorkTools).Status(ctx, link.TaskID); err != nil || got.TaskID != link.TaskID {
		t.Fatalf("work_status from Atlas's main chat: %+v, %v", got, err)
	}
	chat.reply <- app.PromptResult{FinalText: "Still running."}
	fixtureEventually(t, func() bool {
		x, err := f.h.store.Export(ctx, atlas.Key)
		return err == nil && x.Conversation.ActiveTurnID == ""
	})

	if _, err := f.rawBroker.Dispatch.Settle(ctx, link.TaskID, model.StateSuccess, "", &taskdir.Result{Status: "success", Summary: "Header fixed."}); err != nil {
		t.Fatal(err)
	}
	wake := fixtureReceive(t, f.p.sent)
	if pa.WorkCompletionTask(wake.Turn) != link.TaskID || wake.Turn.Fence.Key != atlas.Key {
		t.Fatalf("the review turn ran in %s, not Atlas's main chat: %+v", wake.Turn.Fence.Key.BotID, wake.Turn)
	}
}

// peerFolders resolves "own" to the fixture's Project and "other" to a
// different registered repository, as the person's team folders would.
type peerFolders struct{ fixtureResolver }

func (r peerFolders) Resolve(ctx context.Context, q pa.ProjectSelection) (pa.ProjectResolution, error) {
	if q.ProjectID == "other-project" {
		s := r.f.scope
		s.ProjectID, s.CanonicalID = "other-project", "other-canonical"
		return pa.ProjectResolution{Scope: s, Directory: r.f.repo, Current: true, Available: true}, nil
	}
	return r.fixtureResolver.Resolve(ctx, q)
}

func (r peerFolders) ResolveTeamFolder(ctx context.Context, machine, folder string) (pa.ProjectResolution, error) {
	switch folder {
	case "own":
		return r.Resolve(ctx, pa.ProjectSelection{MachineID: machine, ProjectID: r.f.scope.ProjectID})
	case "other":
		return r.Resolve(ctx, pa.ProjectSelection{MachineID: machine, ProjectID: "other-project"})
	}
	return pa.ProjectResolution{}, failure(pa.NotFound, "project")
}

// A Bot answering another Bot may dispatch read-only work, such as an
// acceptance Session that only takes screenshots, with an empty claims array.
// The work belongs to its main chat like any peer dispatch.
// Another Project, and the options that need the person, stay refused.
func TestPeerRequestTurnDispatchesReadOnlyWorkInItsOwnProject(t *testing.T) {
	ctx := context.Background()
	f, _, _ := browserFixture(t)
	f.o.Projects = peerFolders{fixtureResolver{f}}
	f.o.Limits.MaxBots = 4
	f.start(t)
	f.enable(t)
	atlas, lens := f.create(t, "atlas"), f.create(t, "lens")
	useBackgroundPeerWorker(t, f, atlas.Key)
	if _, err := f.send(t, lens, "ask"); err != nil {
		t.Fatal(err)
	}
	asker := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)
	x, err := asker.q.Tools.(peerWorkTools).MessageBot(ctx, pa.BotMessageRequest{TargetBotID: atlas.Key.BotID, Text: "Please take the acceptance screenshots.", IdempotencyKey: "shots"})
	if err != nil {
		t.Fatal(err)
	}
	asker.reply <- app.PromptResult{FinalText: "Asked Atlas."}
	fixtureEventually(t, func() bool {
		turn, err := f.h.store.Turn(ctx, lens.Key, x.SourceTurnID)
		return err == nil && turn.State == pa.TurnSucceeded
	})
	f.h.tickBackgroundTasks(ctx)
	worker := fixtureReceive(t, f.p.sessions)
	request := fixtureReceive(t, f.p.sent)
	if request.Turn.Origin != pa.BotRequestOrigin || worker.q.Bot.Key == atlas.Key {
		t.Fatalf("not a peer-request worker turn: %+v", request.Turn)
	}
	tools := worker.q.Tools.(NativeWork)

	var refused *pa.Failure
	if _, err = tools.DispatchToProject(ctx, "peer-missing", "Elsewhere", "Read only.", []string{}, "missing"); !errors.As(err, &refused) || refused.Code != pa.NotFound {
		t.Fatalf("missing project should return not found: %v", err)
	}
	if otherLink, err := tools.DispatchToProject(ctx, "peer-other", "Elsewhere", "Read only.", []string{}, "other"); err != nil || otherLink.TaskID == "" {
		t.Fatalf("a peer-request turn should be able to dispatch into another registered Project: %+v, %v", otherLink, err)
	}

	const title, brief = "Take acceptance screenshots", "Read only: take 390px screenshots, change nothing."
	link, err := tools.Dispatch(ctx, "peer-read", title, brief, []string{})
	if err != nil || link.TaskID == "" {
		t.Fatalf("read-only dispatch in the Bot's own Project from a peer-request turn: %+v, %v", link, err)
	}
	if replay, err := tools.DispatchToProject(ctx, "peer-read", title, brief, []string{}, "own"); err != nil || replay.TaskID != link.TaskID {
		t.Fatalf("naming the same Project did not replay the receipt: %+v, %v", replay, err)
	}
	main, err := f.h.store.Export(ctx, atlas.Key)
	if err != nil {
		t.Fatal(err)
	}
	hidden, _ := f.h.store.Export(ctx, worker.q.Bot.Key)
	if link.Fence.Key != atlas.Key || len(main.WorkLinks) != 2 || len(hidden.WorkLinks) != 0 {
		t.Fatalf("task owned by %s; main chat links=%d, hidden thread links=%d", link.Fence.Key.BotID, len(main.WorkLinks), len(hidden.WorkLinks))
	}
	worker.reply <- app.PromptResult{FinalText: "Dispatched the screenshots."}
}

func TestPeerReplyTurnDispatchesReadOnlyWorkInItsOwnProject(t *testing.T) {
	ctx := context.Background()
	f := newHostFixture(t)
	f.o.Projects = peerFolders{fixtureResolver{f}}
	f.start(t)
	f.enable(t)
	requester, recipient := f.create(t, "requester"), f.create(t, "recipient")
	sender, exchange, err := peerRequest(t, f, requester, pa.BotMessageRequest{
		TargetBotID: recipient.Key.BotID, Text: "Suggest a follow-up check.", IdempotencyKey: "suggest-check",
	})
	if err != nil {
		t.Fatal(err)
	}
	finishTurn(t, f, sender, requester.Key, exchange.SourceTurnID)
	f.h.tickBackgroundTasks(ctx)
	worker := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)
	worker.reply <- app.PromptResult{FinalText: "Check the receipt."}
	reply := fixtureReceive(t, f.p.sessions)
	wake := fixtureReceive(t, f.p.sent)
	if reply.q.Bot.Key != requester.Key || wake.Turn.Origin != pa.BotReplyOrigin {
		t.Fatalf("not a reply turn for the requester: %+v", wake.Turn)
	}
	link, err := reply.q.Tools.(NativeWork).DispatchToProject(ctx, "reply-read", "Inspect the receipt", "Read only.", []string{}, "own")
	if err != nil || link.TaskID == "" || link.Fence.Key != requester.Key || link.TurnID != wake.Turn.ID {
		t.Fatalf("reply dispatch in the Bot's own Project: %+v, %v", link, err)
	}
	reply.reply <- app.PromptResult{FinalText: "Dispatched the check."}
}

// A Host composed without a language reader writes its notices in English.
func TestHostWithoutProductLanguageWritesEnglish(t *testing.T) {
	if got := (&Host{}).productLanguage(); got != "en" {
		t.Fatalf("productLanguage = %q, want en", got)
	}
}
