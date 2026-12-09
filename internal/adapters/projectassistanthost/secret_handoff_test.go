package projectassistanthost

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"testing"

	rootapp "github.com/sainteye/clawdline/internal/app"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

var botSecretUUIDv5 = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-5[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

type secretAskingTools interface {
	RequestSecret(context.Context, pa.RequestSecretInput) (pa.PermissionOffer, error)
	ListQuestions(context.Context) ([]pa.PendingQuestion, error)
	WithdrawQuestion(context.Context, pa.WithdrawQuestionRequest) (pa.PermissionOffer, error)
	MessageBot(context.Context, pa.BotMessageRequest) (pa.Exchange, error)
}

func TestBotSecretHandoffLifecycleWakeAndIsolation(t *testing.T) {
	f := newHostFixture(t)
	secrets := rootapp.NewSecretHandoffs()
	f.o.SecretHandoffs = secrets
	sessionIDs := installUUIDProvider(f)
	f.start(t)
	f.enable(t)
	svc, err := f.h.Service()
	if err != nil {
		t.Fatal(err)
	}

	alice := f.create(t, "alice")
	bob := f.create(t, "bob")

	// Start a person-authorized main-chat turn on Alice.
	if _, err := f.send(t, alice, "Create the VM with my token."); err != nil {
		t.Fatal(err)
	}
	aliceSession := fixtureReceive(t, f.p.sessions)
	_ = fixtureReceive(t, sessionIDs)
	firstPrompt := fixtureReceive(t, f.p.sent)

	tools := aliceSession.q.Tools.(secretAskingTools)
	offer, err := tools.RequestSecret(t.Context(), pa.RequestSecretInput{
		Title:  "Cloud token",
		Label:  "Provider API Token",
		Reason: "Required to create the requested VM.",
	})
	if err != nil {
		t.Fatalf("RequestSecret: %v", err)
	}
	if !botSecretUUIDv5.MatchString(offer.ID) || offer.Kind != pa.SecretHandoffOfferKind || offer.SecretHandoff == nil {
		t.Fatalf("unexpected secret offer: %+v", offer)
	}
	if offer.SecretHandoff.RequestTurnID != firstPrompt.Turn.ID || offer.State != pa.PermissionPending {
		t.Fatalf("unexpected secret metadata: %+v", offer)
	}
	// Idempotent retry in the same turn returns the same offer.
	retryOffer, err := tools.RequestSecret(t.Context(), pa.RequestSecretInput{
		Title:  "Cloud token",
		Label:  "Provider API Token",
		Reason: "Required to create the requested VM.",
	})
	if err != nil || retryOffer.ID != offer.ID {
		t.Fatalf("idempotent retry: %+v, %v", retryOffer, err)
	}
	// list_questions exposes pending secret requests.
	listed, err := tools.ListQuestions(t.Context())
	if err != nil || len(listed) != 1 || listed[0].QuestionID != offer.ID {
		t.Fatalf("list_questions: %+v, %v", listed, err)
	}

	// End turn 1 while waiting for the person to submit.
	aliceSession.reply <- app.PromptResult{FinalText: "Please submit the token on the card."}
	fixtureEventually(t, func() bool {
		turn, err := f.h.store.Turn(t.Context(), alice.Key, firstPrompt.Turn.ID)
		return err == nil && turn.State == pa.TurnSucceeded
	})

	// Ordinary /answer must refuse Secret Handoff cards so values never enter chat.
	if _, err := svc.Answer(t.Context(), pa.Command{
		Key: alice.Key, Operation: pa.AnswerOperation, IdempotencyKey: "wrong-route", ContentHash: strings.Repeat("a", 64),
	}, pa.PermissionAnswer{Fence: offer.Fence, OfferID: offer.ID, Text: "NEVER_IN_CHAT"}); pa.Code(err) != pa.Invalid {
		t.Fatalf("ordinary Answer should refuse secret handoff: %v", err)
	}

	// Empty or oversized submissions leave the offer pending.
	action := pa.SecretHandoffAction{
		Command: pa.Command{Key: alice.Key, Operation: pa.SecretHandoffOperation, IdempotencyKey: "sub-1", ContentHash: strings.Repeat("b", 64)},
		Fence:   offer.Fence,
		OfferID: offer.ID,
		Action:  pa.SecretHandoffActionSubmit,
	}
	if _, err := f.h.SecretHandoff.Submit(t.Context(), action, nil); pa.Code(err) != pa.Invalid {
		t.Fatalf("empty secret should fail: %v", err)
	}
	if _, err := f.h.SecretHandoff.Submit(t.Context(), action, []byte(strings.Repeat("x", rootapp.MaxSecretHandoffBytes+1))); pa.Code(err) != pa.CapacityFull {
		t.Fatalf("oversized secret should fail: %v", err)
	}

	// Valid submission stores value in memory only, resolves offer as received, and wakes Alice.
	const secretValue = "SAFE_BOT_SECRET_FIXTURE_991"
	receipt, err := f.h.SecretHandoff.Submit(t.Context(), action, []byte(secretValue))
	if err != nil {
		t.Fatalf("SubmitSecretHandoff: %v", err)
	}
	// Retrying with a different value replays the first receipt without replacing the value.
	replayAction := action
	replayAction.Command.IdempotencyKey = "sub-1-retry"
	replayReceipt, err := f.h.SecretHandoff.Submit(t.Context(), replayAction, []byte("DIFFERENT_REPLACEMENT_VALUE"))
	if err != nil || replayReceipt.ResourceID != receipt.ResourceID {
		t.Fatalf("value-independent replay failed: %+v vs %+v (err=%v)", replayReceipt, receipt, err)
	}
	// Switching action from submit to decline on the same offer conflicts.
	declineConflict := action
	declineConflict.Action = pa.SecretHandoffActionDecline
	if _, err := f.h.SecretHandoff.Submit(t.Context(), declineConflict, nil); pa.Code(err) != pa.StaleVersion {
		t.Fatalf("conflicting action should fail closed: %v", err)
	}

	// Alice wakes with a non-secret prompt referencing handoff_id and `clawdline secret run`.
	aliceWakeSession := fixtureReceive(t, f.p.sessions)
	aliceWakeID := fixtureReceive(t, sessionIDs)
	wakePrompt := fixtureReceive(t, f.p.sent)
	if strings.Contains(wakePrompt.Text, secretValue) {
		t.Fatal("wake prompt leaked the secret value")
	}
	if !strings.Contains(wakePrompt.Text, offer.ID) || !strings.Contains(wakePrompt.Text, "clawdline secret run") {
		t.Fatalf("wake prompt missing handoff instructions: %q", wakePrompt.Text)
	}

	// Start a live turn on Bob to verify cross-Bot isolation during claim.
	if _, err := f.send(t, bob, "Try to steal."); err != nil {
		t.Fatal(err)
	}
	bobSession := fixtureReceive(t, f.p.sessions)
	bobID := fixtureReceive(t, sessionIDs)
	fixtureReceive(t, f.p.sent)

	bobCaller, ok := f.h.AgentCaller(bobID)
	if !ok {
		t.Fatal("bob caller missing")
	}
	if _, _, status, code, _ := bobCaller.ResolveSecretHandoff(t.Context(), offer.ID); status != http.StatusNotFound || code != "secret_handoff_unavailable" {
		t.Fatalf("other Bot resolved Alice's secret: status=%d code=%s", status, code)
	}

	// Alice resolves her own secret during her woken turn, claims it once, and marks the offer used.
	aliceCaller, ok := f.h.AgentCaller(aliceWakeID)
	if !ok {
		t.Fatal("alice caller missing")
	}
	scope, markUsed, status, code, detail := aliceCaller.ResolveSecretHandoff(t.Context(), offer.ID)
	if status != http.StatusOK {
		t.Fatalf("Alice ResolveSecretHandoff failed: status=%d code=%s detail=%s", status, code, detail)
	}
	claimed, err := secrets.Take(offer.ID, scope)
	if err != nil || string(claimed) != secretValue {
		t.Fatalf("Take: err=%v got=%q", err, string(claimed))
	}
	if err := markUsed(t.Context()); err != nil {
		t.Fatalf("markUsed: %v", err)
	}
	secrets.ForgetClaim(offer.ID)

	// Second claim is refused.
	if _, _, status, code, _ := aliceCaller.ResolveSecretHandoff(t.Context(), offer.ID); status != http.StatusConflict || code != "secret_handoff_unavailable" {
		t.Fatalf("second claim should be refused: status=%d code=%s", status, code)
	}

	// Exported state marks the offer used and contains zero occurrences of the secret.
	exported, err := f.h.store.Export(t.Context(), alice.Key)
	if err != nil {
		t.Fatal(err)
	}
	var storedOffer *pa.PermissionOffer
	for i := range exported.Permissions {
		if exported.Permissions[i].ID == offer.ID {
			storedOffer = &exported.Permissions[i]
			break
		}
	}
	if storedOffer == nil || storedOffer.SecretHandoff == nil || storedOffer.SecretHandoff.Status != pa.SecretHandoffStatusUsed || storedOffer.SecretHandoff.UsedAt == nil {
		t.Fatalf("offer was not marked used: %+v", storedOffer)
	}
	for _, msg := range exported.Messages {
		if strings.Contains(msg.Text, secretValue) {
			t.Fatalf("secret leaked into persisted message: %+v", msg)
		}
	}

	aliceWakeSession.reply <- app.PromptResult{FinalText: "VM created."}
	bobSession.reply <- app.PromptResult{FinalText: "Done."}
}

func TestBotSecretHandoffRefusesPeerWorkerAndSupportsDeclineAndWithdraw(t *testing.T) {
	f := newHostFixture(t)
	secrets := rootapp.NewSecretHandoffs()
	f.o.SecretHandoffs = secrets
	f.start(t)
	f.enable(t)

	alice := f.create(t, "alice")
	bob := f.create(t, "bob")

	// 1. Peer-request worker cannot call RequestSecret in v1.
	if _, err := f.send(t, alice, "Ask Bob for a token."); err != nil {
		t.Fatal(err)
	}
	aliceSession := fixtureReceive(t, f.p.sessions)
	alicePrompt := fixtureReceive(t, f.p.sent)
	if _, err := aliceSession.q.Tools.(secretAskingTools).MessageBot(t.Context(), pa.BotMessageRequest{
		TargetBotID: bob.Key.BotID, Text: "Do a task that needs a secret.", IdempotencyKey: "peer-req-1",
	}); err != nil {
		t.Fatal(err)
	}
	// While Alice is in her own user turn, test withdraw_question on a secret offer.
	toWithdraw, err := aliceSession.q.Tools.(secretAskingTools).RequestSecret(t.Context(), pa.RequestSecretInput{
		Label: "Temporary key", Reason: "Test withdrawal.",
	})
	if err != nil {
		t.Fatalf("RequestSecret for withdraw: %v", err)
	}
	withdrawn, err := aliceSession.q.Tools.(secretAskingTools).WithdrawQuestion(t.Context(), pa.WithdrawQuestionRequest{
		QuestionID: toWithdraw.ID, Reason: "No longer needed.",
	})
	if err != nil || withdrawn.State != pa.PermissionCancelled || withdrawn.SecretHandoff.Status != pa.SecretHandoffStatusWithdrawn {
		t.Fatalf("withdraw secret offer: %+v, %v", withdrawn, err)
	}

	// Create a second offer to test person decline.
	toDecline, err := aliceSession.q.Tools.(secretAskingTools).RequestSecret(t.Context(), pa.RequestSecretInput{
		Label: "Declined key", Reason: "Test person decline.",
	})
	if err != nil {
		t.Fatalf("RequestSecret for decline: %v", err)
	}
	aliceSession.reply <- app.PromptResult{FinalText: "Waiting."}
	fixtureEventually(t, func() bool {
		turn, err := f.h.store.Turn(t.Context(), alice.Key, alicePrompt.Turn.ID)
		return err == nil && turn.State == pa.TurnSucceeded
	})

	// Bob receives the peer request; RequestSecret must be refused on peer-request turn.
	bobSession := fixtureReceive(t, f.p.sessions)
	peerPrompt := fixtureReceive(t, f.p.sent)
	if peerPrompt.Turn.Origin != pa.BotRequestOrigin {
		t.Fatalf("expected peer request turn, got %+v", peerPrompt.Turn)
	}
	if _, err := bobSession.q.Tools.(secretAskingTools).RequestSecret(t.Context(), pa.RequestSecretInput{
		Label: "Peer secret", Reason: "Should be refused.",
	}); pa.Code(err) != pa.ScopeDenied {
		t.Fatalf("peer-request worker should be refused: %v", err)
	}
	bobSession.reply <- app.PromptResult{FinalText: "Refused as expected."}
	// Drain the correlated peer-reply turn sent back to Alice before testing decline.
	peerReplySession := fixtureReceive(t, f.p.sessions)
	peerReplyPrompt := fixtureReceive(t, f.p.sent)
	peerReplySession.reply <- app.PromptResult{FinalText: "Noted."}
	fixtureEventually(t, func() bool {
		turn, err := f.h.store.Turn(t.Context(), alice.Key, peerReplyPrompt.Turn.ID)
		return err == nil && turn.State == pa.TurnSucceeded
	})

	// Person declines Alice's second offer: Alice wakes with decline notice, nothing stored in memory.
	if _, err := f.h.SecretHandoff.Submit(t.Context(), pa.SecretHandoffAction{
		Command: pa.Command{Key: alice.Key, Operation: pa.SecretHandoffOperation, IdempotencyKey: "decline-1", ContentHash: strings.Repeat("c", 64)},
		Fence:   toDecline.Fence,
		OfferID: toDecline.ID,
		Action:  pa.SecretHandoffActionDecline,
	}, nil); err != nil {
		t.Fatalf("decline SubmitSecretHandoff: %v", err)
	}
	declineSession := fixtureReceive(t, f.p.sessions)
	declineWake := fixtureReceive(t, f.p.sent)
	if !strings.Contains(declineWake.Text, "declined") || !strings.Contains(declineWake.Text, toDecline.ID) {
		t.Fatalf("unexpected decline wake prompt: %q", declineWake.Text)
	}
	if secrets.Pending(toDecline.ID, pa.BotSecretScope(alice.Key, alice.ConversationID)) {
		t.Fatal("declined handoff must not store any value")
	}
	declineSession.reply <- app.PromptResult{FinalText: "Understood."}
}
