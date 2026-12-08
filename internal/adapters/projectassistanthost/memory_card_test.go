package projectassistanthost

import (
	"context"
	"errors"
	"testing"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type memoryCardTools interface {
	MessageBot(context.Context, pa.BotMessageRequest) (pa.Exchange, error)
	EditMemory(context.Context, string, app.MemoryEdit) error
	MemoryNeedsPerson() bool
}

func liveMemory(t *testing.T, f *hostFixture, key pa.BotKey) map[string]pa.MemoryEntry {
	t.Helper()
	x, err := f.h.store.Export(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]pa.MemoryEntry{}
	for _, e := range x.MemoryEntries {
		if !e.Forgotten {
			out[e.Text] = e
		}
	}
	return out
}

// A Bot asked by another Bot to remember something (Atlas asking Lens and
// Fuse to record an acceptance case) gets a memory card in its own main chat;
// the person's Save writes the literal fact, Don't save writes nothing.
func TestPeerRequestMemoryBecomesACardThePersonSaves(t *testing.T) {
	ctx := context.Background()
	f := newHostFixture(t)
	f.start(t)
	f.enable(t)
	a, b := f.create(t, "atlas"), f.create(t, "lens")
	if _, err := f.send(t, a, "Ask Lens to remember the acceptance case."); err != nil {
		t.Fatal(err)
	}
	sender := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)
	x, err := sender.q.Tools.(memoryCardTools).MessageBot(ctx, pa.BotMessageRequest{TargetBotID: b.Key.BotID, Text: "Please remember the acceptance case.", IdempotencyKey: "remember"})
	if err != nil {
		t.Fatal(err)
	}
	sender.reply <- app.PromptResult{FinalText: "Asked Lens."}
	fixtureEventually(t, func() bool {
		turn, err := f.h.store.Turn(ctx, a.Key, x.SourceTurnID)
		return err == nil && turn.State == pa.TurnSucceeded
	})
	f.h.tickBackgroundTasks(ctx)
	worker := fixtureReceive(t, f.p.sessions)
	if peer := fixtureReceive(t, f.p.sent); peer.Turn.Origin != pa.BotRequestOrigin {
		t.Fatalf("unexpected worker prompt: %+v", peer.Turn)
	}
	tools := worker.q.Tools.(memoryCardTools)
	const keep, drop = "Acceptance covers only the observed peer-memory case.", "A fact the person declines."
	for i, text := range []string{keep, drop} {
		if err = tools.EditMemory(ctx, "card-"+string(rune('a'+i)), app.MemoryEdit{Append: text}); err != nil {
			t.Fatalf("edit_memory in a peer request = %v (%s), want a memory card", err, pa.Code(err))
		}
	}
	if !tools.MemoryNeedsPerson() {
		t.Fatal("the peer turn's edit_memory does not tell the Bot it waits for the person")
	}
	if err = tools.EditMemory(ctx, "card-old", app.MemoryEdit{Old: "Acceptance", New: "Changed"}); pa.Code(err) != pa.ScopeDenied {
		t.Fatalf("a peer turn rewrote memory: %v", err)
	}
	if got := liveMemory(t, f, b.Key); len(got) != 0 {
		t.Fatalf("peer text reached memory without the person: %+v", got)
	}
	cards := map[string]pa.PermissionOffer{}
	for _, p := range decisionOffers(t, f, b.Key) {
		if p.Decision.Memory != "" {
			cards[p.Decision.Memory] = p
		}
	}
	if len(cards) != 2 || cards[keep].State != pa.PermissionPending || cards[keep].Decision.ExchangeID != "" || cards[keep].Decision.MemoryExchangeID != x.ID || cards[keep].Decision.SourceBotID != a.Key.BotID || cards[keep].ExpiresAt.IsZero() {
		t.Fatalf("Lens's main chat has no pending memory cards: %+v", cards)
	}
	// The card does not hold the exchange: Atlas still gets Lens's reply.
	worker.reply <- app.PromptResult{FinalText: "Proposed the fact for the person to save."}
	fixtureEventually(t, func() bool {
		got, err := f.h.store.Exchange(ctx, a.Key, x.ID)
		return err == nil && got.Outcome == pa.ExchangeCompleted
	})
	service, err := f.h.Service()
	if err != nil {
		t.Fatal(err)
	}
	press := func(key string, card pa.PermissionOffer, option string) error {
		_, e := service.Answer(ctx, pa.Command{Key: b.Key, Operation: pa.AnswerOperation, IdempotencyKey: key}, pa.PermissionAnswer{Fence: card.Fence, OfferID: card.ID, OptionID: option})
		return e
	}
	if err = press("typed", cards[keep], ""); err == nil {
		t.Fatal("a memory card accepted an answer that is neither Save nor Don't save")
	}
	if err = press("skip", cards[drop], pa.MemorySkipOptionID); err != nil {
		t.Fatal(err)
	}
	replyWorker := fixtureReceive(t, f.p.sessions)
	if prompt := fixtureReceive(t, f.p.sent); prompt.Turn.Origin != pa.BotReplyOrigin {
		t.Fatalf("unexpected correlated reply: %+v", prompt.Turn)
	}
	replyWorker.reply <- app.PromptResult{FinalText: "Lens proposed the fact."}
	if _, err = f.send(t, b, "One unrelated message."); err != nil {
		t.Fatal(err)
	}
	unrelatedWorker := fixtureReceive(t, f.p.sessions)
	if prompt := fixtureReceive(t, f.p.sent); prompt.Turn.Origin != pa.UserOrigin || prompt.Turn.Fence.Key != b.Key {
		t.Fatalf("unexpected unrelated prompt: %+v", prompt.Turn)
	}
	if err = press("save", cards[keep], pa.MemorySaveOptionID); err != nil {
		t.Fatalf("a chat message closed the independent memory proposal: %v", err)
	}
	got := liveMemory(t, f, b.Key)
	saved, ok := got[keep]
	if len(got) != 1 || !ok || len(saved.Sources) != 1 || saved.Sources[0].Kind != pa.ApprovedBotMemorySource || saved.WrittenByPerson() {
		t.Fatalf("memory after Save and Don't save = %+v", got)
	}
	if err = press("save-again", cards[keep], pa.MemorySkipOptionID); err == nil {
		t.Fatal("a memory card was answered twice")
	}
	for _, p := range decisionOffers(t, f, b.Key) {
		if p.State != pa.PermissionResolved {
			t.Fatalf("card left pending: %+v", p)
		}
	}
	unrelatedWorker.reply <- app.PromptResult{FinalText: "Answered the unrelated message."}
	t.Logf("peer edit_memory -> card; Save wrote %q as an approved Bot entry; Don't save wrote nothing", keep)
}

func failureField(err error) string {
	var f *pa.Failure
	if errors.As(err, &f) {
		return f.Field
	}
	return ""
}

// Reproduces the reported case: Lead Bot sends message_bot to another Bot, gets
// a correlated Bot reply turn (BotReplyOrigin), and tries to edit existing
// memory. Direct old/new, delete, and topic-note mutations are refused with
// pa_scope_denied and field bot_reply_memory_card_append_only; append creates
// a pending memory card attributed to the exchange; the next direct user turn
// performs the same old/new replacement immediately.
func TestCorrelatedBotReplyMemoryProposesAppendAndRefusesDirectMutation(t *testing.T) {
	ctx := context.Background()
	f := newHostFixture(t)
	f.start(t)
	f.enable(t)
	a, b := f.create(t, "atlas"), f.create(t, "lens")

	// Seed an existing short fact in Atlas's memory during a direct user turn.
	if _, err := f.send(t, a, "Remember our release window and ask Lens to check readiness."); err != nil {
		t.Fatal(err)
	}
	sender := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)
	senderTools := sender.q.Tools.(memoryCardTools)
	if senderTools.MemoryNeedsPerson() {
		t.Fatal("direct user turn unexpectedly reported MemoryNeedsPerson=true")
	}
	if err := senderTools.EditMemory(ctx, "seed-1", app.MemoryEdit{Append: "Release cadence is weekly on Tuesday."}); err != nil {
		t.Fatalf("seed memory in direct turn: %v", err)
	}
	x, err := senderTools.MessageBot(ctx, pa.BotMessageRequest{
		TargetBotID:    b.Key.BotID,
		Text:           "Check whether the release day moved to Wednesday.",
		IdempotencyKey: "check-release-day",
	})
	if err != nil {
		t.Fatal(err)
	}
	sender.reply <- app.PromptResult{FinalText: "Asked Lens to check."}
	fixtureEventually(t, func() bool {
		turn, err := f.h.store.Turn(ctx, a.Key, x.SourceTurnID)
		return err == nil && turn.State == pa.TurnSucceeded
	})

	// Lens handles the request turn (BotRequestOrigin): old/new is refused with
	// bot_request_memory_card_append_only.
	f.h.tickBackgroundTasks(ctx)
	worker := fixtureReceive(t, f.p.sessions)
	if peer := fixtureReceive(t, f.p.sent); peer.Turn.Origin != pa.BotRequestOrigin {
		t.Fatalf("unexpected worker prompt: %+v", peer.Turn)
	}
	workerTools := worker.q.Tools.(memoryCardTools)
	if err := workerTools.EditMemory(ctx, "req-replace", app.MemoryEdit{Old: "Tuesday", New: "Wednesday"}); pa.Code(err) != pa.ScopeDenied || failureField(err) != "bot_request_memory_card_append_only" {
		t.Fatalf("peer request replace = %v (field=%q), want pa_scope_denied/bot_request_memory_card_append_only", err, failureField(err))
	}
	worker.reply <- app.PromptResult{FinalText: "Confirmed: release day is now Wednesday."}

	// Atlas receives the correlated Bot reply turn (BotReplyOrigin).
	replySession := fixtureReceive(t, f.p.sessions)
	replyPrompt := fixtureReceive(t, f.p.sent)
	if replyPrompt.Turn.Origin != pa.BotReplyOrigin {
		t.Fatalf("expected BotReplyOrigin, got %+v", replyPrompt.Turn)
	}
	replyTools := replySession.q.Tools.(memoryCardTools)
	if !replyTools.MemoryNeedsPerson() {
		t.Fatal("correlated Bot reply turn must report MemoryNeedsPerson=true")
	}

	// Direct replace, delete, and topic note edits are refused with a clear field.
	for name, edit := range map[string]app.MemoryEdit{
		"replace": {Old: "Tuesday", New: "Wednesday"},
		"delete":  {Old: "Tuesday", Delete: true},
		"note":    {Note: &app.MemoryNoteEdit{Title: "Release", Summary: "Cadence", Body: "Wednesday", ExpectedRevision: 1}},
	} {
		if err := replyTools.EditMemory(ctx, "reply-"+name, edit); pa.Code(err) != pa.ScopeDenied || failureField(err) != "bot_reply_memory_card_append_only" {
			t.Fatalf("correlated reply %s = %v (field=%q), want pa_scope_denied/bot_reply_memory_card_append_only", name, err, failureField(err))
		}
	}

	// Append becomes a pending memory proposal card attributed to the exchange.
	const proposal = "Release cadence moved from Tuesday to Wednesday."
	if err := replyTools.EditMemory(ctx, "reply-append", app.MemoryEdit{Append: proposal}); err != nil {
		t.Fatalf("correlated reply append = %v, want pending memory card", err)
	}
	if got := liveMemory(t, f, a.Key); len(got) != 1 || got["Release cadence is weekly on Tuesday."].ID == "" {
		t.Fatalf("correlated reply mutated live memory directly: %+v", got)
	}
	var found *pa.PermissionOffer
	for _, p := range decisionOffers(t, f, a.Key) {
		if p.Decision != nil && p.Decision.Memory == proposal {
			cp := p
			found = &cp
			break
		}
	}
	if found == nil || found.State != pa.PermissionPending || found.Decision.MemoryExchangeID != x.ID || found.Decision.SourceBotID != b.Key.BotID {
		t.Fatalf("correlated reply memory card missing or misattributed: %+v", found)
	}
	replySession.reply <- app.PromptResult{FinalText: "Lens confirmed Wednesday; proposed a memory card for you to save."}
	fixtureEventually(t, func() bool {
		turn, err := f.h.store.Turn(ctx, a.Key, replyPrompt.Turn.ID)
		return err == nil && turn.State == pa.TurnSucceeded
	})

	// Next direct user turn: the same old/new replacement succeeds immediately.
	if _, err := f.send(t, a, "Yes, update my saved release day to Wednesday."); err != nil {
		t.Fatal(err)
	}
	directSession := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)
	directTools := directSession.q.Tools.(memoryCardTools)
	if directTools.MemoryNeedsPerson() {
		t.Fatal("subsequent direct user turn reported MemoryNeedsPerson=true")
	}
	if err := directTools.EditMemory(ctx, "direct-replace", app.MemoryEdit{Old: "Tuesday", New: "Wednesday"}); err != nil {
		t.Fatalf("direct turn replace = %v, want nil", err)
	}
	directSession.reply <- app.PromptResult{FinalText: "Updated your memory."}
	got := liveMemory(t, f, a.Key)
	if _, ok := got["Release cadence is weekly on Wednesday."]; !ok {
		t.Fatalf("direct turn did not update memory: %+v", got)
	}
}
