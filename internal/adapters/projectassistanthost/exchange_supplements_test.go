package projectassistanthost

import (
	"context"
	"errors"
	"strings"
	"testing"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestQueuedBotSupplementUsesTheOriginalWorkerAndSurvivesReplay(t *testing.T) {
	f, a, b := followUpFixture(t)
	sender, original, err := peerRequest(t, f, a, pa.BotMessageRequest{TargetBotID: b.Key.BotID, Text: "Review the layout.", IdempotencyKey: "original"})
	if err != nil {
		t.Fatal(err)
	}
	q := pa.BotMessageRequest{TargetBotID: b.Key.BotID, ReplyToExchangeID: original.ID, Text: "Include the icon.", IdempotencyKey: "queued-supplement"}
	tools := sender.q.Tools.(askingTools)
	added := sendSupplement(t, tools, q, original.ID, pa.BotMessageQueuedInThread)
	replay := sendSupplement(t, tools, q, original.ID, pa.BotMessageQueuedInThread)
	if replay.SupplementTurnID != added.SupplementTurnID {
		t.Fatal("staged input changed on replay", replay, added)
	}
	finishTurn(t, f, sender, a.Key, original.SourceTurnID)
	f.h.tickBackgroundTasks(t.Context())
	worker := fixtureReceive(t, f.p.sessions)
	first := fixtureReceive(t, f.p.sent)
	if first.Turn.ID != original.RequestTurnID {
		t.Fatal("initial request lost its place", first.Turn)
	}
	worker.reply <- app.PromptResult{FinalText: "Reviewed."}
	var next app.PromptRequest
	var senderReply, supplementWorker *fixtureSession
	for range 2 {
		session := fixtureReceive(t, f.p.sessions)
		prompt := fixtureReceive(t, f.p.sent)
		if prompt.Turn.ID == added.SupplementTurnID {
			next, supplementWorker = prompt, session
		} else {
			senderReply = session
		}
	}
	if senderReply == nil || supplementWorker == nil {
		t.Fatalf("expected a correlated reply and one supplemental turn: %+v", next.Turn)
	}
	if next.Turn.Fence.Key != original.Recipient().Key || next.Turn.Fence.ConversationID != original.Recipient().ConversationID ||
		!strings.Contains(next.Text, "Supplement from the requesting Bot ("+a.Name+")") ||
		!strings.Contains(next.Text, q.Text) || !strings.Contains(next.Text, "no user authorization") {
		t.Fatalf("supplement lost its thread or provenance: %s / %+v", next.Text, next.Turn)
	}
	senderReply.reply <- app.PromptResult{FinalText: "Noted."}
	supplementWorker.reply <- app.PromptResult{FinalText: "Icon included."}
	assertOneSupplement(t, f, a, original, q.Text)
}

func TestRunningBotSupplementReplaysTheNativeDelivery(t *testing.T) {
	for _, tc := range []struct {
		name  string
		steer func(context.Context) (app.SteerOutcome, error)
		want  pa.BotMessageDelivery
	}{
		{"joined", func(context.Context) (app.SteerOutcome, error) { return app.SteerJoined, nil }, pa.BotMessageSteered},
		{"refused before write", func(context.Context) (app.SteerOutcome, error) {
			return "", app.SteerRefused(failure(pa.Unsupported, "fixture_steer"))
		}, pa.BotMessageQueuedInThread},
		{"uncertain native answer", func(context.Context) (app.SteerOutcome, error) {
			return "", errors.New("fixture lost the native answer")
		}, pa.BotMessageSteerUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newHostFixture(t)
			f.p.steered = make(chan string, 4)
			f.p.steerResult = tc.steer
			f.start(t)
			f.enable(t)
			a, b := f.create(t, "requester"), f.create(t, "recipient")
			sender, original, err := peerRequest(t, f, a, pa.BotMessageRequest{TargetBotID: b.Key.BotID, Text: "Review the layout.", IdempotencyKey: "original"})
			if err != nil {
				t.Fatal(err)
			}
			f.h.tickBackgroundTasks(t.Context())
			worker := fixtureReceive(t, f.p.sessions)
			fixtureReceive(t, f.p.sent)
			q := pa.BotMessageRequest{TargetBotID: b.Key.BotID, ReplyToExchangeID: original.ID, Text: "Include the icon.", IdempotencyKey: "running-supplement"}
			tools := sender.q.Tools.(askingTools)
			added := sendSupplement(t, tools, q, original.ID, tc.want)
			if got := fixtureReceive(t, f.p.steered); !strings.Contains(got, a.Name) || !strings.Contains(got, q.Text) {
				t.Fatalf("native steer lacked attribution: %s", got)
			}
			replay := sendSupplement(t, tools, q, original.ID, tc.want)
			if replay.SupplementTurnID != added.SupplementTurnID || len(f.p.steered) != 0 {
				t.Fatalf("replay issued another effect: %+v", replay)
			}
			changed := q
			changed.Text = "Different conditions."
			_, err = tools.MessageBot(t.Context(), changed)
			assertRefused(t, "changed replay", err, pa.IdempotencyConflict, "command")
			assertOneSupplement(t, f, a, original, q.Text)
			if tc.want == pa.BotMessageQueuedInThread {
				worker.reply <- app.PromptResult{FinalText: "Original finished."}
				nextWorker := fixtureReceive(t, f.p.sessions)
				next := fixtureReceive(t, f.p.sent)
				if next.Turn.ID != added.SupplementTurnID || nextWorker.q.Bot.Key != original.Recipient().Key || !strings.Contains(next.Text, q.Text) {
					t.Fatalf("a refused steer lost its queued fallback: %+v", next)
				}
				nextWorker.reply <- app.PromptResult{FinalText: "Added."}
			}
		})
	}
}

func sendSupplement(t *testing.T, tools askingTools, q pa.BotMessageRequest, exchangeID string, want pa.BotMessageDelivery) pa.Exchange {
	t.Helper()
	got, err := tools.MessageBot(t.Context(), q)
	if err != nil || got.ID != exchangeID || got.SupplementTurnID == "" || got.MessageDelivery != want {
		t.Fatalf("supplement delivery = %+v, %v, want %s in %s", got, err, want, exchangeID)
	}
	return got
}

func assertOneSupplement(t *testing.T, f *hostFixture, source pa.Bot, original pa.Exchange, text string) {
	t.Helper()
	own, err := f.h.store.Export(t.Context(), source.Key)
	if err != nil || len(own.Exchanges) != 1 {
		t.Fatalf("supplement opened a second exchange: %+v, %v", own.Exchanges, err)
	}
	worker, err := f.h.store.Export(t.Context(), original.Recipient().Key)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, m := range worker.Messages {
		if m.Text == text {
			count++
			if m.Kind != pa.NoticeMessage || m.Notice == nil || m.Notice.Key != pa.NoticeExchangeSupplement || m.Notice.Requester != source.Name {
				t.Fatalf("supplement is missing its Bot author: %+v", m)
			}
		}
	}
	if count != 1 {
		t.Fatalf("transcript has %d copies of the supplement", count)
	}
}

func TestBotSupplementWhileWaitingForPersonKeepsTheCardAndThread(t *testing.T) {
	f := newHostFixture(t)
	f.start(t)
	f.enable(t)
	a, b, original, offer := startPeerQuestion(t, f)
	q := pa.BotMessageRequest{TargetBotID: b.Key.BotID, ReplyToExchangeID: original.ID, Text: "Also record the version.", IdempotencyKey: "decision-supplement"}
	sender, added, err := peerRequest(t, f, a, q)
	if err != nil || added.ID != original.ID || added.MessageDelivery != pa.BotMessageQueuedInThread {
		t.Fatalf("waiting exchange refused the supplement: %+v, %v", added, err)
	}
	f.h.tickBackgroundTasks(t.Context())
	worker := fixtureReceive(t, f.p.sessions)
	prompt := fixtureReceive(t, f.p.sent)
	if worker.q.Bot.Key != original.Recipient().Key || prompt.Turn.ID != added.SupplementTurnID || !strings.Contains(prompt.Text, q.Text) {
		t.Fatalf("supplement did not wake the original worker: %+v", prompt)
	}
	pending, err := f.h.store.Permission(t.Context(), b.Key, offer.ID)
	if err != nil || pending.State != pa.PermissionPending {
		t.Fatalf("supplement changed the person's pending decision: %+v, %v", pending, err)
	}
	x, err := f.h.store.Exchange(t.Context(), a.Key, original.ID)
	if err != nil || x.Outcome != pa.ExchangeNeedsPerson {
		t.Fatalf("supplement changed the outcome of the waiting exchange: %+v, %v", x, err)
	}
	sender.reply <- app.PromptResult{FinalText: "I added it."}
	worker.reply <- app.PromptResult{FinalText: "Version noted. Still waiting for the decision."}
	assertOneSupplement(t, f, a, original, q.Text)
}

func TestBotSupplementStaysQueuedWhenNativeTurnEndsDuringSteering(t *testing.T) {
	f := newHostFixture(t)
	f.p.steered = make(chan string, 2)
	finished := make(chan struct{})
	f.p.steerResult = func(ctx context.Context) (app.SteerOutcome, error) {
		select {
		case <-finished:
			return app.SteerNext, nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	f.start(t)
	f.enable(t)
	a, b := f.create(t, "requester"), f.create(t, "recipient")
	sender, original, err := peerRequest(t, f, a, pa.BotMessageRequest{TargetBotID: b.Key.BotID, Text: "Review the layout.", IdempotencyKey: "original"})
	if err != nil {
		t.Fatal(err)
	}
	f.h.tickBackgroundTasks(t.Context())
	worker := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)
	q := pa.BotMessageRequest{TargetBotID: b.Key.BotID, ReplyToExchangeID: original.ID, Text: "Include the icon.", IdempotencyKey: "during-finish"}
	tools := sender.q.Tools.(askingTools)
	type delivery struct {
		x   pa.Exchange
		err error
	}
	returned := make(chan delivery, 1)
	go func() {
		x, err := tools.MessageBot(t.Context(), q)
		returned <- delivery{x, err}
	}()
	fixtureReceive(t, f.p.steered)
	_, err = tools.MessageBot(t.Context(), q)
	assertRefused(t, "retry with a native response pending", err, pa.OutcomeUnknown, "exchange_supplement_steering")
	worker.reply <- app.PromptResult{FinalText: "Original finished."}
	fixtureEventually(t, func() bool {
		x, err := f.h.store.Exchange(t.Context(), a.Key, original.ID)
		return err == nil && x.Outcome == pa.ExchangeCompleted
	})
	close(finished)
	got := fixtureReceive(t, returned)
	if got.err != nil || got.x.ID != original.ID || got.x.MessageDelivery != pa.BotMessageQueuedInThread {
		t.Fatalf("native finish lost or rerouted accepted input: %+v", got)
	}
	nextWorker := fixtureReceive(t, f.p.sessions)
	next := fixtureReceive(t, f.p.sent)
	if next.Turn.ID != got.x.SupplementTurnID || nextWorker.q.Bot.Key != original.Recipient().Key {
		t.Fatalf("supplement did not run in the original worker: %+v", next.Turn)
	}
	nextWorker.reply <- app.PromptResult{FinalText: "Added."}
	assertOneSupplement(t, f, a, original, q.Text)
}
