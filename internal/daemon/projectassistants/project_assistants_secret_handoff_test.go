package projectassistants

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/projectassistantstore"
	core "github.com/sainteye/clawdline/internal/app"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/contract"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestProjectAssistantSecretHandoffHTTP(t *testing.T) {
	f := newPAServerFixture(t, true)
	secrets := core.NewSecretHandoffs()
	f.s.BindSecretHandoffs(secrets)

	store := projectassistantstore.New(f.s.Store.ProjectAssistantDatabase())
	offered := make(chan pa.PermissionOffer, 1)
	var once sync.Once
	provider := &observationProvider{
		finish:  make(chan struct{}),
		start:   make(chan struct{}),
		started: make(chan struct{}),
		offerDecision: func(ctx context.Context, turn pa.Turn) error {
			var offerErr error
			once.Do(func() {
				offer, err := store.OfferSecretHandoff(ctx, turn.Fence, turn.ID, pa.RequestSecretInput{
					Title:  "Deploy token",
					Label:  "API token",
					Reason: "Needed for a one-time deployment check.",
				}, time.Now())
				if err != nil {
					offerErr = err
					return
				}
				offered <- offer
			})
			return offerErr
		},
	}
	close(provider.start)
	close(provider.finish)
	f.s.projectAssistants.provider = func() (app.Provider, error) { return provider, nil }

	f.enable(t)
	paServerOK(t, f.request(t, http.MethodPost, "/v1/project-assistants", f.local, f.create()))
	got := f.get(t, f.local)

	sendReq := contract.ProjectAssistantSendRequest{
		Command: f.command(pa.SendOperation, "send-secret-turn"),
		Fence: contract.ProjectAssistantFence{
			Key:            got.Bot.Key,
			Project:        got.Bot.Project,
			ConversationID: got.Conversation.ID,
			BindingID:      got.Conversation.BindingID,
			Generation:     got.Conversation.Generation,
		},
		Text: "Run the deployment check.",
	}
	paServerOK(t, f.request(t, http.MethodPost, "/v1/project-assistants/"+f.key.BotID+"/messages", f.local, sendReq))

	var offer pa.PermissionOffer
	select {
	case offer = <-offered:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for secret_handoff offer")
	}

	wireFence := paWireFence(offer.Fence)
	secretPath := "/v1/project-assistants/" + f.key.BotID + "/secret-handoff"

	// 1. Read-only devices cannot submit secrets; the write gate refuses them.
	roResp := f.request(t, http.MethodPost, secretPath, f.readonly, contract.ProjectAssistantSecretHandoffSubmission{
		Command: f.command(pa.SecretHandoffOperation, "secret-ro"),
		Fence:   wireFence,
		OfferID: offer.ID,
		Action:  "submit",
		Value:   "synthetic-secret-ro",
	})
	if roResp.Code != http.StatusForbidden {
		t.Fatalf("read-only submit = %d %s, want 403", roResp.Code, roResp.Body)
	}

	// 2. Generic /permissions/{offer}/answer must refuse secret_handoff offers.
	answerResp := f.request(t, http.MethodPost, "/v1/project-assistants/"+f.key.BotID+"/permissions/"+offer.ID+"/answer", f.local, contract.ProjectAssistantPermissionAnswerRequest{
		Command:  f.command(pa.AnswerOperation, "wrong-route"),
		Fence:    wireFence,
		OfferID:  offer.ID,
		OptionID: "allow",
		TurnID:   offer.TurnID,
	})
	if answerResp.Code != http.StatusBadRequest || !strings.Contains(answerResp.Body.String(), string(pa.Invalid)) {
		t.Fatalf("/permissions/{offer}/answer on secret_handoff = %d %s, want 400 pa_invalid", answerResp.Code, answerResp.Body)
	}

	// 3. Empty submit is refused with Cache-Control: no-store.
	emptyResp := f.request(t, http.MethodPost, secretPath, f.local, contract.ProjectAssistantSecretHandoffSubmission{
		Command: f.command(pa.SecretHandoffOperation, "secret-empty"),
		Fence:   wireFence,
		OfferID: offer.ID,
		Action:  "submit",
		Value:   "",
	})
	if emptyResp.Code != http.StatusBadRequest || !strings.Contains(emptyResp.Body.String(), string(pa.Invalid)) {
		t.Fatalf("empty submit = %d %s, want 400 pa_invalid", emptyResp.Code, emptyResp.Body)
	}
	if got := emptyResp.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("empty Cache-Control = %q, want no-store", got)
	}

	// 4. Oversized submit (>16 KiB) is refused without echoing the secret.
	oversized := strings.Repeat("S", core.MaxSecretHandoffBytes+1)
	bigResp := f.request(t, http.MethodPost, secretPath, f.local, contract.ProjectAssistantSecretHandoffSubmission{
		Command: f.command(pa.SecretHandoffOperation, "secret-oversized"),
		Fence:   wireFence,
		OfferID: offer.ID,
		Action:  "submit",
		Value:   oversized,
	})
	if bigResp.Code != http.StatusTooManyRequests || !strings.Contains(bigResp.Body.String(), string(pa.CapacityFull)) || !strings.Contains(bigResp.Body.String(), "secret_too_large") {
		t.Fatalf("oversized submit = %d %s, want 429 pa_capacity_full (secret_too_large)", bigResp.Code, bigResp.Body)
	}
	if got := bigResp.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("oversized Cache-Control = %q, want no-store", got)
	}
	if strings.Contains(bigResp.Body.String(), "SSSS") {
		t.Fatalf("oversized refusal echoed secret material")
	}

	// 5. Valid submit succeeds with Cache-Control: no-store and never echoes the secret.
	const secretValue = "synthetic-bot-http-secret-012345"
	submitBody := contract.ProjectAssistantSecretHandoffSubmission{
		Command: f.command(pa.SecretHandoffOperation, "secret-submit-1"),
		Fence:   wireFence,
		OfferID: offer.ID,
		Action:  "submit",
		Value:   secretValue,
	}
	okResp := f.request(t, http.MethodPost, secretPath, f.local, submitBody)
	paServerOK(t, okResp)
	if got := okResp.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("submit Cache-Control = %q, want no-store", got)
	}
	if strings.Contains(okResp.Body.String(), secretValue) {
		t.Fatalf("submit response leaked secret value")
	}
	var receipt contract.ProjectAssistantReceiptResponse
	if err := json.Unmarshal(okResp.Body.Bytes(), &receipt); err != nil || receipt.Receipt.ID == "" {
		t.Fatalf("decode submit receipt: %v (%s)", err, okResp.Body)
	}

	// 6. Replaying the same idempotency key returns the value-free receipt cleanly.
	replayResp := f.request(t, http.MethodPost, secretPath, f.local, submitBody)
	paServerOK(t, replayResp)
	if strings.Contains(replayResp.Body.String(), secretValue) {
		t.Fatalf("replay response leaked secret value")
	}
	var replayed contract.ProjectAssistantReceiptResponse
	if err := json.Unmarshal(replayResp.Body.Bytes(), &replayed); err != nil || replayed.Receipt.ID != receipt.Receipt.ID {
		t.Fatalf("replayed receipt = %+v, want ID %q", replayed.Receipt, receipt.Receipt.ID)
	}

	// 7. In-memory store holds the secret once for this Bot's scope only.
	scope := pa.BotSecretScope(offer.Fence.Key, offer.Fence.ConversationID)
	gotSecret, err := secrets.Take(offer.ID, scope)
	if err != nil {
		t.Fatalf("Take stored bot secret: %v", err)
	}
	if !bytes.Equal(gotSecret, []byte(secretValue)) {
		t.Fatalf("claimed secret mismatch")
	}
	if _, err := secrets.Take(offer.ID, scope); err == nil {
		t.Fatal("second Take succeeded; expected one-time consume")
	}
}
