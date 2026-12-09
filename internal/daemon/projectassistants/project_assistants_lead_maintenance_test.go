package projectassistants

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	featurestore "github.com/sainteye/clawdline/internal/adapters/projectassistantstore"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/contract"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type leadMaintenanceObservation struct {
	open   app.OpenRequest
	prompt app.PromptRequest
}

type leadMaintenanceSession struct {
	*groupsManagerSession
	observed chan<- leadMaintenanceObservation
	state    app.NativeContextState
}

func (s *leadMaintenanceSession) Send(_ context.Context, q app.PromptRequest) (app.PendingPrompt, error) {
	s.state = app.NativeContextState{TurnID: q.Turn.ID, Fence: q.Turn.Fence, NativeSessionID: s.SessionID(),
		UsageKnown: true, UsedTokens: 1200, WindowTokens: 2000}
	if q.Compact {
		s.state.UsedTokens, s.state.CompactedAfter, s.state.CompactedBefore = 300, 300, 1200
		s.state.Compactions, s.state.CompactedTurnID = 1, q.Turn.ID
	}
	s.observed <- leadMaintenanceObservation{open: s.q, prompt: q}
	return s, nil
}

func (s *leadMaintenanceSession) Wait(context.Context) (app.PromptResult, error) {
	return app.PromptResult{FinalText: "Synthetic reply"}, nil
}

func (s *leadMaintenanceSession) NativeContext() app.NativeContextState { return s.state }

func TestLeadMaintainsAnotherBotsMemoryAndContext(t *testing.T) {
	f := newPAServerFixture(t, true)
	ready := make(chan app.LeadBotTools, 1)
	finishLead := make(chan struct{})
	defer close(finishLead)
	manager := &groupsManagerProvider{outcome: make(chan error, 1), run: func(ctx context.Context, native app.NativeTools) error {
		tools := native.(app.LeadBotTools)
		if err := tools.LeadBotAvailable(ctx); err != nil {
			return err
		}
		ready <- tools
		select {
		case <-finishLead:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}}
	observed := make(chan leadMaintenanceObservation, 3)
	f.s.projectAssistants.provider = func() (app.Provider, error) {
		return paServerProvider{capability: func(b pa.Bot) (pa.Capabilities, error) {
			return manager.Capabilities(context.Background(), b)
		}, open: func(_ context.Context, q app.OpenRequest) (app.ProviderSession, error) {
			session := &groupsManagerSession{p: manager, q: q}
			if q.Bot.Lead {
				return session, nil
			}
			return &leadMaintenanceSession{groupsManagerSession: session, observed: observed}, nil
		}}, nil
	}
	f.enable(t)
	paServerOK(t, f.request(t, http.MethodPost, "/v1/project-assistants", f.local, f.create()))
	groupsManagerDesignateLead(t, f, f.get(t, f.local).Bot)
	create := f.create()
	create.Command.Key.BotID, create.Command.IdempotencyKey = "target", "target"
	create.Settings.Name = "Synthetic target"
	paServerOK(t, f.request(t, http.MethodPost, "/v1/project-assistants", f.local, create))
	paServerOK(t, f.send(t, f.local, "maintain-target"))
	var tools app.LeadBotTools
	select {
	case tools = <-ready:
	case err := <-manager.outcome:
		t.Fatalf("lead controls unavailable: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("lead turn did not start")
	}

	call := func(method, suffix, key string, body any) (json.RawMessage, error) {
		t.Helper()
		q := app.LeadBotRequest{Method: method, Path: "/target" + suffix, IdempotencyKey: key}
		if body != nil {
			var err error
			q.Body, err = json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
		}
		return tools.ManageBots(t.Context(), q)
	}
	fetchTarget := func() contract.ProjectAssistantGetResponse {
		t.Helper()
		raw, err := call(http.MethodGet, "", "", nil)
		var response contract.ProjectAssistantGetResponse
		if err != nil || json.Unmarshal(raw, &response) != nil {
			t.Fatalf("read the target: %s, %v", raw, err)
		}
		return response
	}
	fenceOf := func(g contract.ProjectAssistantGetResponse) contract.ProjectAssistantFence {
		return contract.ProjectAssistantFence{Key: g.Bot.Key, Project: g.Bot.Project, ConversationID: g.Conversation.ID,
			BindingID: g.Conversation.BindingID, Generation: g.Conversation.Generation}
	}
	await := func(receipt contract.ProjectAssistantReceipt, state pa.TurnState) leadMaintenanceObservation {
		t.Helper()
		var seen leadMaintenanceObservation
		select {
		case seen = <-observed:
		case <-time.After(5 * time.Second):
			t.Fatal("target did not receive a native prompt")
		}
		repo := featurestore.New(f.s.Store.ProjectAssistantDatabase())
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			turn, err := repo.Turn(t.Context(), paDomainBotKey(create.Command.Key), receipt.ResourceID)
			if err == nil && turn.State == state {
				return seen
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("target turn did not reach", state)
		return seen
	}
	send := func(id, text string) leadMaintenanceObservation {
		t.Helper()
		r := f.request(t, http.MethodPost, "/v1/project-assistants/target/messages", f.local, contract.ProjectAssistantSendRequest{
			Command: contract.ProjectAssistantCommand{Key: create.Command.Key, Operation: "send", IdempotencyKey: id},
			Fence:   fenceOf(fetchTarget()), Text: text,
		})
		paServerOK(t, r)
		return await(paHTTPDecode[contract.ProjectAssistantReceiptResponse](t, r).Receipt, pa.TurnSucceeded)
	}

	before := fetchTarget()
	if _, err := call(http.MethodPost, "/messages", "no-session", map[string]any{"compact": true, "fence": fenceOf(before)}); !leadMaintenanceRefused(err, pa.Unsupported, "compact_no_session") {
		t.Fatalf("compaction did not reach the existing runtime check: %v", err)
	}
	verifyLeadMemoryWrites(t, call)
	send("first", "History to preserve.")
	fence := fenceOf(fetchTarget())
	if _, err := call(http.MethodPost, "/messages", "send", map[string]any{"text": "Arbitrary message", "fence": fence}); !leadMaintenanceRefused(err, pa.ScopeDenied, "bot_control_write") {
		t.Fatalf("the compaction tool admitted an ordinary message: %v", err)
	}
	if _, err := call(http.MethodPost, "/messages", "smuggle", map[string]any{"compact": true, "text": "Arbitrary message", "fence": fence}); !leadMaintenanceRefused(err, pa.Invalid, "compact") {
		t.Fatalf("compaction admitted caller text: %v", err)
	}
	compact := map[string]any{"compact": true, "fence": fence}
	raw, err := call(http.MethodPost, "/messages", "compact", compact)
	var receipt contract.ProjectAssistantReceiptResponse
	if err != nil || json.Unmarshal(raw, &receipt) != nil {
		t.Fatalf("compact the target: %s, %v", raw, err)
	}
	seen := await(receipt.Receipt, pa.TurnSucceeded)
	if !seen.open.Resume || !seen.prompt.Compact || seen.prompt.Text != "/compact" {
		t.Fatalf("wrong native maintenance prompt: resumed=%v, prompt=%+v", seen.open.Resume, seen.prompt)
	}
	again, err := call(http.MethodPost, "/messages", "compact", compact)
	var replay contract.ProjectAssistantReceiptResponse
	if err != nil || json.Unmarshal(again, &replay) != nil || replay.Receipt.ResourceID != receipt.Receipt.ResourceID {
		t.Fatalf("compaction did not replay its receipt: %s, %v", again, err)
	}
	got := fetchTarget()
	change := map[string]any{"settings": map[string]any{"expected_version": got.Bot.Version, "roster": map[string]bool{"fresh_context": true}}}
	if _, err := call(http.MethodPatch, "", "new-session", change); err != nil {
		t.Fatalf("lead could not start a fresh session: %v", err)
	}
	newPrompt := send("second", "Continue in fresh context.")
	if newPrompt.open.Resume || strings.Contains(newPrompt.prompt.Text, "History to preserve.") {
		t.Fatalf("new session did not reset model context: %+v", newPrompt)
	}
	after := fetchTarget()
	if after.Conversation.ID != before.Conversation.ID || after.Conversation.LastMessageSeq <= got.Conversation.LastMessageSeq || after.Conversation.Generation <= got.Conversation.Generation {
		t.Fatalf("fresh session did not keep the original chat: before %+v, after %+v", got.Conversation, after.Conversation)
	}
	repo := featurestore.New(f.s.Store.ProjectAssistantDatabase())
	export, err := repo.Export(t.Context(), paDomainBotKey(create.Command.Key))
	if err != nil || len(export.Messages) == 0 || export.Messages[0].Text != "History to preserve." {
		t.Fatalf("the original history is unavailable: %v", err)
	}
}

func leadMaintenanceRefused(err error, code pa.ErrorCode, field string) bool {
	var refusal *pa.Failure
	return errors.As(err, &refusal) && refusal.Code == code && refusal.Field == field
}

func verifyLeadMemoryWrites(t *testing.T, call func(string, string, string, any) (json.RawMessage, error)) {
	t.Helper()
	read := func() contract.ProjectAssistantMemoryViewResponse {
		t.Helper()
		raw, err := call(http.MethodGet, "/memory-view", "", nil)
		var view contract.ProjectAssistantMemoryViewResponse
		if err != nil || json.Unmarshal(raw, &view) != nil {
			t.Fatalf("read target memory: %s, %v", raw, err)
		}
		return view
	}
	save := func(id, message string, version int64) {
		t.Helper()
		body := map[string]any{"expected_revision": version, "entry": map[string]string{"id": "fixture-note", "text": message}}
		if _, err := call(http.MethodPost, "/memory", id, body); err != nil {
			t.Fatalf("write target memory: %v", err)
		}
	}
	first := read()
	save("memory-create", "Old fact.", first.View.Memory.Revision)
	old := read()
	save("memory-replace", "Corrected fact.", old.View.Memory.Revision)
	current := read()
	var row contract.ProjectAssistantMemoryRow
	for _, layer := range current.View.Layers {
		for _, entry := range layer.Entries {
			if layer.Layer == "bot" && entry.ID == "fixture-note" {
				row = entry
			}
		}
	}
	if row.Text != "Corrected fact." || len(row.Sources) != 1 || current.View.Memory.Revision <= old.View.Memory.Revision {
		t.Fatalf("editing did not replace the Bot's entry: %+v", row)
	}
	body := map[string]any{"expected_revision": current.View.Memory.Revision, "source_ids": []string{row.Sources[0].ID}}
	if _, err := call(http.MethodPost, "/memory/forget", "forget", body); err != nil {
		t.Fatalf("remove target memory: %v", err)
	}
	if fresh := read(); fresh.View.Memory.ForgottenCount <= current.View.Memory.ForgottenCount {
		t.Fatal(fmt.Sprint("forget did not advance tombstones: ", fresh.View.Memory))
	}
}
