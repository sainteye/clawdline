package projectassistanthost

import (
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/store"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	br "github.com/sainteye/clawdline/internal/domain/botrequest"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestBotRequestPeerReviewerCompletesChecklistWithAnotherHolder(t *testing.T) {
	ctx := t.Context()
	f := newHostFixture(t)
	f.o.Limits.MaxBots = 4
	f.start(t)
	f.enable(t)
	requester, reviewer, holder := f.create(t, "requester"), f.create(t, "reviewer"), f.create(t, "holder")
	db := f.o.Broker.Store
	newCard := func(msg string) br.Card {
		t.Helper()
		card, err := br.NewCard(br.CardID(holder.Key.MachineID, requester.Key.BotID, requester.ConversationID, msg), holder.Project.ProjectID, "", requester.Key.BotID,
			br.Authority{Bot: requester.Key.BotID, MessageID: msg}, br.CreateInput{Title: "Review changes", Checklist: []string{"Review first patch", "Review second patch", "Publish"}}, brNow)
		if err != nil {
			t.Fatal(err)
		}
		if err = card.Handoff(br.Actor{Bot: requester.Key.BotID}, holder.Key.BotID, br.RoleIntegrator, "Integrate after review."); err != nil {
			t.Fatal(err)
		}
		card, _, err = db.CreateBotRequest(ctx, card)
		if err != nil {
			t.Fatal(err)
		}
		return card
	}
	card, unrelated := newCard("review"), newCard("unrelated")
	if _, err := f.send(t, requester, "review"); err != nil {
		t.Fatal(err)
	}
	main := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)
	x, err := main.q.Tools.(peerWorkTools).MessageBot(pa.WithBotRequest(ctx, card.ID),
		pa.BotMessageRequest{TargetBotID: reviewer.Key.BotID, Text: "Review both patches and tick the review steps.", IdempotencyKey: "review"})
	if err != nil || x.RequestWorkerID == "" {
		t.Fatalf("review request: %+v, %v", x, err)
	}
	main.reply <- app.PromptResult{FinalText: "Requested review."}
	f.h.tickBackgroundTasks(ctx)
	worker := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)
	tools := worker.q.Tools.(app.BotRequestTools)
	call := func(name string, q botRequestArgs) (any, error) {
		t.Helper()
		return tools.BotRequest(ctx, name, mustJSON(t, q))
	}
	card, err = db.BotRequestCard(ctx, card.ID)
	if err != nil || !card.InChain(reviewer.Key.BotID) || card.InChain(x.RequestWorkerID) || card.Baton.Bot != holder.Key.BotID {
		t.Fatalf("reviewer and holder: %+v, %v", card, err)
	}
	first := botRequestArgs{
		CardID: card.ID[:8], ExpectedVersion: card.Version, IdempotencyKey: "first",
		Entries: []br.Mark{{Label: "Review first patch", State: br.EntryDone, Note: "Pass."}},
	}
	out, err := call("bot_request_check", first)
	if err != nil {
		t.Fatalf("the delegated reviewer could not check off the first step: %v", err)
	}
	got := out.(botRequestReply)
	if got.Card.Baton.Bot != holder.Key.BotID || got.Card.Checklist[0].ReportedBy != "bot:"+reviewer.Key.BotID || got.Done != 1 {
		t.Fatalf("review attribution or baton: %+v", got)
	}
	first.CardID = card.ID
	out, err = call("bot_request_check", first)
	if err != nil || !out.(botRequestReply).Replayed {
		t.Fatalf("same review write did not replay: %+v, %v", out, err)
	}
	stale := first
	stale.IdempotencyKey = "stale"
	stale.Entries = []br.Mark{{Label: "Review second patch", State: br.EntryDone, Note: "Pass."}}
	if _, err = call("bot_request_check", stale); br.CodeOf(err) != br.CodeVersionConflict {
		t.Fatalf("a stale review update was not refused: %v", err)
	}
	batch := botRequestArgs{IdempotencyKey: "second", Cards: []store.BotRequestCheckTarget{
		{CardID: card.ID, Expected: got.Card.Version}, {CardID: unrelated.ID, Expected: unrelated.Version},
	}, Entries: []br.Mark{{Label: "Review second patch", State: br.EntryDone, Note: "Pass."}}}
	out, err = call("bot_request_check", batch)
	if err != nil {
		t.Fatal(err)
	}
	results := out.(map[string]any)["results"].([]store.BotRequestCheckResult)
	if len(results) != 2 || results[0].Outcome != "ok" || results[1].Code != br.CodeForbidden {
		t.Fatalf("scoped batch results: %+v", results)
	}
	for _, mark := range []br.Mark{
		{Label: "Publish", State: br.EntryNotNeeded, Note: "Skip it."},
		{Label: "Review first patch", State: br.EntryOpen},
		{Label: "Review first patch", State: br.EntryDone, Note: "Replace evidence."},
		{Label: "New step", State: br.EntryDone, Note: "Pass."},
	} {
		if _, err = call("bot_request_check", botRequestArgs{CardID: card.ID, ExpectedVersion: results[0].Version, IdempotencyKey: "forbidden", Entries: []br.Mark{mark}}); br.CodeOf(err) != br.CodeForbidden {
			t.Fatalf("reviewer changed another part of the checklist: %+v, %v", mark, err)
		}
	}
	worker.reply <- app.PromptResult{FinalText: "Reviewed both patches."}
}
