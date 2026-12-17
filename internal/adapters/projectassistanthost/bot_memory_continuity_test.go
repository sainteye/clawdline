package projectassistanthost

import (
	"context"
	"strings"
	"testing"
	"time"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type memoryInspectTools interface {
	EditMemory(context.Context, string, app.MemoryEdit) error
	MemoryIndex(context.Context) (app.MemoryIndex, error)
	MemoryDetail(context.Context, string) (pa.MemoryDetail, error)
}

func TestPeerRequestDefaultsToMainChatWithMemoryAndFreshContinuation(t *testing.T) {
	ctx := t.Context()
	f := newHostFixture(t)
	f.start(t)
	f.enable(t)
	requester, reviewer := f.create(t, "requester"), f.create(t, "reviewer")

	// Establish live main-chat history and saved Bot memory on the recipient.
	first, err := f.send(t, reviewer, "Review batch 1 and remember our escalation rule.")
	if err != nil {
		t.Fatal(err)
	}
	mainSession := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)
	const savedRule = "Escalate ambiguous studio photos to the user with the dashboard link."
	if err = mainSession.q.Tools.(memoryInspectTools).EditMemory(ctx, "rule-1", app.MemoryEdit{Append: savedRule}); err != nil {
		t.Fatal(err)
	}
	finishTurn(t, f, mainSession, reviewer.Key, first.ResourceID)

	// Without any pilot env var, a peer request lands in the recipient's main
	// conversation and resumes the live main session.
	sender, ex1, err := peerRequest(t, f, requester, pa.BotMessageRequest{
		TargetBotID: reviewer.Key.BotID, Text: "Share your photo review checklist.", IdempotencyKey: "ask-1",
	})
	if err != nil || !ex1.MainConversation || ex1.RequestWorkerID != "" {
		t.Fatalf("peer request did not default to main chat: %+v, %v", ex1, err)
	}
	finishTurn(t, f, sender, requester.Key, ex1.SourceTurnID)
	peerMain := fixtureReceive(t, f.p.sessions)
	peerPrompt := fixtureReceive(t, f.p.sent)
	if peerMain.q.Bot.Key != reviewer.Key || !peerMain.q.Resume || peerMain.q.Binding.NativeSessionID != mainSession.SessionID() {
		t.Fatalf("peer request did not resume the recipient's main session: bot=%v resume=%v sid=%q want=%q",
			peerMain.q.Bot.Key, peerMain.q.Resume, peerMain.q.Binding.NativeSessionID, mainSession.SessionID())
	}
	if !strings.Contains(peerPrompt.Context.Text, savedRule) {
		t.Fatalf("peer prompt lacked saved Bot memory: %q", peerPrompt.Context.Text)
	}
	peerMain.reply <- app.PromptResult{FinalText: "Here is the checklist from my experience."}
	finishPeerPilotReply(t, f, ex1, pa.ExchangeCompleted, "Here is the checklist from my experience.")

	// Even when the recipient's main session must start fresh (for example after
	// standing instructions change), a subsequent peer request carries both the
	// Bot's memory and its recent main-chat continuation.
	service, err := f.h.Service()
	if err != nil {
		t.Fatal(err)
	}
	latest, err := f.h.store.Bot(ctx, reviewer.Key)
	if err != nil {
		t.Fatal(err)
	}
	updatedInstructions := "Always cite actual review experience."
	if _, _, err = service.Edit(ctx, pa.Command{Key: reviewer.Key, Operation: pa.EditOperation, IdempotencyKey: "edit-instructions"},
		pa.EditBot{
			ExpectedVersion:  latest.Version,
			Name:             latest.Name,
			Appearance:       latest.Appearance,
			Agent:            latest.Agent,
			PermissionPolicy: latest.PermissionPolicy,
			Mode:             latest.Mode,
			Instructions:     updatedInstructions,
		}); err != nil {
		t.Fatal(err)
	}

	sender2, ex2, err := peerRequest(t, f, requester, pa.BotMessageRequest{
		TargetBotID: reviewer.Key.BotID, Text: "Remind me what you did in batch 1.", IdempotencyKey: "ask-2",
	})
	if err != nil || !ex2.MainConversation {
		t.Fatalf("second peer request: %+v, %v", ex2, err)
	}
	finishTurn(t, f, sender2, requester.Key, ex2.SourceTurnID)
	freshPeer := fixtureReceive(t, f.p.sessions)
	freshPrompt := fixtureReceive(t, f.p.sent)
	if freshPeer.q.Resume || freshPrompt.Handoff == nil {
		t.Fatalf("expected fresh main session with handoff after instruction edit: resume=%v handoff=%v", freshPeer.q.Resume, freshPrompt.Handoff != nil)
	}
	opening := fixtureOpening(t, freshPrompt)
	if !strings.Contains(opening, savedRule) {
		t.Fatalf("fresh peer opening lacked Bot memory: %q", opening)
	}
	if len(freshPrompt.Handoff.Continuation) == 0 || !strings.Contains(opening, "Review batch 1") {
		t.Fatalf("fresh peer opening lacked main-chat continuation: cont=%+v opening=%q", freshPrompt.Handoff.Continuation, opening)
	}
	freshPeer.reply <- app.PromptResult{FinalText: "In batch 1 we escalated ambiguous photos."}
	finishPeerPilotReply(t, f, ex2, pa.ExchangeCompleted, "In batch 1 we escalated ambiguous photos.")
}

func TestBackgroundWorkerInheritsOwnerMemoryPromptAndTools(t *testing.T) {
	ctx := t.Context()
	f := newHostFixture(t)
	f.o.Lead.SharedMemory = func(context.Context, pa.Bot) string { return "- Shared machine rule.\n" }
	f.start(t)
	f.enable(t)
	requester, owner := f.create(t, "requester"), f.create(t, "owner")

	const keptRule = "Always check verification selfie before approving."
	const droppedRule = "Obsolete rule that must stay forgotten."

	first, err := f.send(t, owner, "Save and prune review memory, then delegate background work.")
	if err != nil {
		t.Fatal(err)
	}
	ownerSession := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)
	memTools := ownerSession.q.Tools.(memoryInspectTools)
	if err = memTools.EditMemory(ctx, "save-kept", app.MemoryEdit{Append: keptRule}); err != nil {
		t.Fatal(err)
	}
	if err = memTools.EditMemory(ctx, "save-drop", app.MemoryEdit{Append: droppedRule}); err != nil {
		t.Fatal(err)
	}
	if err = memTools.EditMemory(ctx, "drop-old", app.MemoryEdit{Old: droppedRule, Delete: true}); err != nil {
		t.Fatal(err)
	}
	bgTask, err := ownerSession.q.Tools.(app.BackgroundTools).AddBackgroundWork(ctx, "bg-mem", "Audit rules", "Check our saved review rules.")
	if err != nil {
		t.Fatal(err)
	}
	finishTurn(t, f, ownerSession, owner.Key, first.ResourceID)

	// 1. add_work background worker inherits owner memory in opening and tools.
	f.h.tickBackgroundTasks(ctx)
	bgWorker := fixtureReceive(t, f.p.sessions)
	bgPrompt := fixtureReceive(t, f.p.sent)
	if bgWorker.q.Bot.Key.BotID != "thread-"+bgTask.ID {
		t.Fatalf("unexpected background worker: %+v", bgWorker.q.Bot.Key)
	}
	opening := fixtureOpening(t, bgPrompt)
	if !strings.Contains(opening, keptRule) || !strings.Contains(opening, "Shared machine rule.") || strings.Contains(opening, droppedRule) {
		t.Fatalf("add_work opening memory mismatch: %q", opening)
	}
	index, err := bgWorker.q.Tools.(memoryInspectTools).MemoryIndex(ctx)
	if err != nil || len(index.Entries) != 1 || index.Entries[0].Text != keptRule {
		t.Fatalf("add_work read_memory = %+v, %v", index, err)
	}
	detail, err := bgWorker.q.Tools.(memoryInspectTools).MemoryDetail(ctx, index.Entries[0].ID)
	if err != nil || detail.Text != keptRule {
		t.Fatalf("add_work memory_detail = %+v, %v", detail, err)
	}
	bgWorker.reply <- app.PromptResult{FinalText: "Background audit done."}
	fixtureEventually(t, func() bool {
		turn, err := f.h.store.Turn(ctx, bgWorker.q.Bot.Key, bgPrompt.Turn.ID)
		return err == nil && turn.State == pa.TurnSucceeded
	})

	// 2. An explicit legacy thread-* peer worker also inherits owner memory.
	useBackgroundPeerWorker(t, f, owner.Key)
	sender, ex, err := peerRequest(t, f, requester, pa.BotMessageRequest{
		TargetBotID: owner.Key.BotID, Text: "What are your saved rules?", IdempotencyKey: "legacy-peer",
	})
	if err != nil || ex.RequestWorkerID == "" {
		t.Fatalf("legacy peer worker not created: %+v, %v", ex, err)
	}
	finishTurn(t, f, sender, requester.Key, ex.SourceTurnID)
	f.h.tickBackgroundTasks(ctx)
	peerWorker := fixtureReceive(t, f.p.sessions)
	peerPrompt := fixtureReceive(t, f.p.sent)
	peerOpening := fixtureOpening(t, peerPrompt)
	if !strings.Contains(peerOpening, keptRule) || strings.Contains(peerOpening, droppedRule) {
		t.Fatalf("legacy peer worker opening memory mismatch: %q", peerOpening)
	}
	peerIndex, err := peerWorker.q.Tools.(memoryInspectTools).MemoryIndex(ctx)
	if err != nil || len(peerIndex.Entries) != 1 || peerIndex.Entries[0].Text != keptRule {
		t.Fatalf("legacy peer worker read_memory = %+v, %v", peerIndex, err)
	}
	peerWorker.reply <- app.PromptResult{FinalText: keptRule}
	follow := fixtureReceive(t, f.p.sessions)
	reply := fixtureReceive(t, f.p.sent)
	if follow.q.Bot.Key != requester.Key || reply.Turn.Origin != pa.BotReplyOrigin || !strings.Contains(reply.Text, keptRule) {
		t.Fatalf("legacy peer reply mismatch: %+v", reply)
	}
	finishTurn(t, f, follow, requester.Key, reply.Turn.ID)
	saved, err := f.h.store.Exchange(ctx, requester.Key, ex.ID)
	if err != nil || saved.Outcome != pa.ExchangeCompleted || saved.Delivery != "delivered" {
		t.Fatalf("legacy exchange outcome = %+v, %v", saved, err)
	}
}

func TestIsolatedRoutineReceivesBotAndSharedMemoryOpening(t *testing.T) {
	ctx := t.Context()
	f := newHostFixture(t)
	now := time.Date(2026, time.December, 2, 14, 0, 0, 0, time.UTC)
	f.o.Clock = func() time.Time { return now }
	f.o.Lead.SharedMemory = func(context.Context, pa.Bot) string { return "- Shared routine note.\n" }
	f.start(t)
	f.enable(t)
	bot := f.create(t, "reviewer")
	saveFixtureCharter(t, f, bot.Project, 0, "Always escalate borderline items.")

	const rule = "Flag uncertain items and leave them for human review."
	first, err := f.send(t, bot, "Remember the rule and set up an hourly check.")
	if err != nil {
		t.Fatal(err)
	}
	mainSession := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)
	if err = mainSession.q.Tools.(memoryInspectTools).EditMemory(ctx, "save-rule", app.MemoryEdit{Append: rule}); err != nil {
		t.Fatal(err)
	}
	saved := saveFixtureRoutine(t, mainSession.q.Tools.(app.RoutineTools), "Hourly review")
	finishTurn(t, f, mainSession, bot.Key, first.ResourceID)

	if _, err = f.h.Service(); err != nil {
		t.Fatal(err)
	}
	// Trigger a test run of the isolated routine.
	second, err := f.send(t, bot, "Test run the hourly routine.")
	if err != nil {
		t.Fatal(err)
	}
	secondSession := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)
	if _, err = secondSession.q.Tools.(app.RoutineTools).Routines(ctx, app.RoutineRequest{
		Action: "test", ID: saved, IdempotencyKey: "test-run-1",
	}); err != nil {
		t.Fatal(err)
	}
	finishTurn(t, f, secondSession, bot.Key, second.ResourceID)

	routineSession := fixtureReceive(t, f.p.sessions)
	routinePrompt := fixtureReceive(t, f.p.sent)
	if routineSession.q.Resume || !strings.HasPrefix(routineSession.q.Bot.Key.BotID, "thread-routine-") || routineSession.q.Binding.SessionSlot != "" {
		t.Fatalf("expected isolated routine worker session, got bot=%s resume=%v slot=%q", routineSession.q.Bot.Key.BotID, routineSession.q.Resume, routineSession.q.Binding.SessionSlot)
	}
	if !routinePrompt.OpeningMemory || routinePrompt.Handoff != nil {
		t.Fatalf("isolated routine missing OpeningMemory flag: openingMemory=%v handoff=%v", routinePrompt.OpeningMemory, routinePrompt.Handoff != nil)
	}
	if !strings.Contains(routinePrompt.Context.Text, rule) || !strings.Contains(routinePrompt.Context.Text, "Shared routine note.") ||
		!strings.Contains(routinePrompt.Context.Text, "Always escalate borderline items.") {
		t.Fatalf("isolated routine prompt lacked charter, Bot or shared memory: %q", routinePrompt.Context.Text)
	}
	if strings.Contains(routinePrompt.Text, "<team_charter") {
		t.Fatalf("isolated routine duplicated charter in prompt body: %q", routinePrompt.Text)
	}
	routineSession.reply <- app.PromptResult{FinalText: "Hourly check complete."}
	fixtureEventually(t, func() bool {
		turn, err := f.h.store.Turn(ctx, routineSession.q.Bot.Key, routinePrompt.Turn.ID)
		return err == nil && turn.State == pa.TurnSucceeded
	})
}

func TestBackgroundWorkerRefusesDirectMemoryWriteAndFailsAfterOwnerForget(t *testing.T) {
	ctx := t.Context()
	f := newHostFixture(t)
	f.start(t)
	f.enable(t)
	owner := f.create(t, "owner")

	const secret = "Temporary sensitive fact to be forgotten."
	first, err := f.send(t, owner, "Save fact and delegate background research.")
	if err != nil {
		t.Fatal(err)
	}
	ownerSession := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)
	if err = ownerSession.q.Tools.(memoryInspectTools).EditMemory(ctx, "save-secret", app.MemoryEdit{Append: secret}); err != nil {
		t.Fatal(err)
	}
	indexBefore, err := ownerSession.q.Tools.(memoryInspectTools).MemoryIndex(ctx)
	if err != nil || len(indexBefore.Entries) != 1 {
		t.Fatalf("owner memory before = %+v, %v", indexBefore, err)
	}
	bgTask, err := ownerSession.q.Tools.(app.BackgroundTools).AddBackgroundWork(ctx, "bg-forget", "Research", "Inspect current memory.")
	if err != nil {
		t.Fatal(err)
	}
	finishTurn(t, f, ownerSession, owner.Key, first.ResourceID)

	f.h.tickBackgroundTasks(ctx)
	bgWorker := fixtureReceive(t, f.p.sessions)
	bgPrompt := fixtureReceive(t, f.p.sent)
	if bgWorker.q.Bot.Key.BotID != "thread-"+bgTask.ID {
		t.Fatalf("unexpected worker: %+v", bgWorker.q.Bot.Key)
	}
	if bgWorker.q.Tools.(app.ToolVisibility).ToolVisible("edit_memory") {
		t.Fatal("add_work worker advertised edit_memory")
	}
	if err = bgWorker.q.Tools.(memoryInspectTools).EditMemory(ctx, "repersist", app.MemoryEdit{Append: secret}); pa.Code(err) != pa.ScopeDenied {
		t.Fatalf("add_work worker direct EditMemory = %v, want pa_scope_denied", err)
	}

	// Owner forgets the fact while the background worker is still running.
	service, err := f.h.Service()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = service.Forget(ctx, app.ForgetRequest{
		Command:          pa.Command{Key: owner.Key, Operation: pa.ForgetOperation, IdempotencyKey: "forget-live"},
		Project:          owner.Project,
		ExpectedRevision: indexBefore.Revision,
		SourceIDs:        []string{indexBefore.Entries[0].ID},
	}); err != nil {
		t.Fatal(err)
	}

	// Any tool call on the stale worker is now refused, and finishing cannot
	// publish an answer built from the forgotten memory.
	if _, err = bgWorker.q.Tools.(memoryInspectTools).MemoryIndex(ctx); pa.Code(err) != pa.ContextStale {
		t.Fatalf("stale worker MemoryIndex after owner Forget = %v, want pa_context_stale", err)
	}
	bgWorker.reply <- app.PromptResult{FinalText: "Stale answer referencing " + secret}
	fixtureEventually(t, func() bool {
		turn, err := f.h.store.Turn(ctx, bgWorker.q.Bot.Key, bgPrompt.Turn.ID)
		return err == nil && turn.State == pa.TurnFailed
	})
	workerExport, err := f.h.store.Export(ctx, bgWorker.q.Bot.Key)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range workerExport.Messages {
		if strings.Contains(m.Text, secret) {
			t.Fatalf("worker published answer after owner Forget: %+v", m)
		}
	}
	if got := liveMemory(t, f, owner.Key); len(got) != 0 {
		t.Fatalf("forgotten fact reappeared in owner memory: %+v", got)
	}
}

func TestLeadCanStillContactHiddenPermanentBotAfterSchema19(t *testing.T) {
	ctx := t.Context()
	f := newHostFixture(t)
	f.start(t)
	f.enable(t)
	lead, hidden := f.create(t, "lead"), f.create(t, "hidden-specialist")

	const specialistRule = "Specialist private checklist."
	setup, err := f.send(t, hidden, "Remember specialist checklist.")
	if err != nil {
		t.Fatal(err)
	}
	hSession := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)
	if err = hSession.q.Tools.(memoryInspectTools).EditMemory(ctx, "spec-1", app.MemoryEdit{Append: specialistRule}); err != nil {
		t.Fatal(err)
	}
	finishTurn(t, f, hSession, hidden.Key, setup.ResourceID)

	// Mark lead as Lead and hide the specialist Bot.
	curLead, err := f.h.store.Bot(ctx, lead.Key)
	if err != nil {
		t.Fatal(err)
	}
	curLead.Lead = true
	if _, err = f.h.store.Commit(ctx, app.Mutation{
		Command:         pa.Command{Key: lead.Key, Operation: pa.EditOperation, IdempotencyKey: "make-lead", ContentHash: strings.Repeat("a", 64)},
		ExpectedVersion: curLead.Version,
		Bot:             &curLead,
		DesignateLead:   true,
		Receipt:         pa.Receipt{ID: "make-lead", State: pa.EffectDelivered},
	}); err != nil {
		t.Fatal(err)
	}
	curHidden, err := f.h.store.Bot(ctx, hidden.Key)
	if err != nil {
		t.Fatal(err)
	}
	curHidden.Hidden = true
	if _, err = f.h.store.Commit(ctx, app.Mutation{
		Command:         pa.Command{Key: hidden.Key, Operation: pa.EditOperation, IdempotencyKey: "hide-bot", ContentHash: strings.Repeat("b", 64)},
		ExpectedVersion: curHidden.Version,
		Bot:             &curHidden,
		Receipt:         pa.Receipt{ID: "hide-bot", State: pa.EffectDelivered},
	}); err != nil {
		t.Fatal(err)
	}

	sender, ex, err := peerRequest(t, f, lead, pa.BotMessageRequest{
		TargetBotID: hidden.Key.BotID, Text: "Share your specialist checklist.", IdempotencyKey: "lead-hidden",
	})
	if err != nil || ex.MainConversation || ex.RequestWorkerID == "" {
		t.Fatalf("Lead request to hidden permanent Bot did not route to background worker: %+v, %v", ex, err)
	}
	finishTurn(t, f, sender, lead.Key, ex.SourceTurnID)
	f.h.tickBackgroundTasks(ctx)
	worker := fixtureReceive(t, f.p.sessions)
	prompt := fixtureReceive(t, f.p.sent)
	if opening := fixtureOpening(t, prompt); !strings.Contains(opening, specialistRule) {
		t.Fatalf("hidden Bot worker lacked owner memory: %q", opening)
	}
	worker.reply <- app.PromptResult{FinalText: specialistRule}
	follow := fixtureReceive(t, f.p.sessions)
	reply := fixtureReceive(t, f.p.sent)
	if follow.q.Bot.Key != lead.Key || !strings.Contains(reply.Text, specialistRule) {
		t.Fatalf("hidden Bot reply did not reach Lead: %+v", reply)
	}
	finishTurn(t, f, follow, lead.Key, reply.Turn.ID)
}
