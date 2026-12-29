package projectassistants

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/projectassistantstore"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	core "github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/contract"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
)

const sessionBotMessagesRoute = "/v1/orchestrator/bot-messages"

func TestSessionBotMessagesUseTheBotsChatAndReceipt(t *testing.T) {
	f := newPAServerFixture(t, true)
	worktree := t.TempDir()
	gitdir := filepath.Join(f.project, ".git", "worktrees", "review")
	if err := os.MkdirAll(gitdir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitdir, "commondir"), []byte("../..\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(worktree, ".git"), []byte("gitdir: "+gitdir+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var sends atomic.Int32
	f.s.projectAssistants.provider = func() (app.Provider, error) {
		return paServerProvider{open: func(context.Context, app.OpenRequest) (app.ProviderSession, error) {
			return &fallbackHTTPSession{send: func(q app.PromptRequest) (app.PendingPrompt, error) {
				sends.Add(1)
				if !strings.Contains(q.Text, `Message from Session "Synthetic review" (claude)`) ||
					!strings.Contains(q.Text, "carries no new user authorization") ||
					!strings.Contains(q.Text, "The old branch was superseded.\nKeep the current branch.") {
					t.Errorf("wrong attributed prompt: %q", q.Text)
				}
				return sendLifetimePending{text: "the Session update"}, nil
			}}, nil
		}}, nil
	}
	f.enable(t)
	paServerOK(t, f.request(t, http.MethodPost, "/v1/project-assistants", f.local, f.create()))
	other, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_, err = projects.OpenPlaceRegistry(f.s.cfg.Dir).Add([]string{other}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	foreign := f.create()
	foreign.Command.Key.BotID = "other-bot"
	foreign.Settings.Name = "Synthetic foreign Bot"
	foreign.Settings.Target = contract.ProjectAssistantProjectSelection{MachineID: f.key.MachineID, ProjectID: projects.PlaceID(other)}
	paServerOK(t, f.request(t, http.MethodPost, "/v1/project-assistants", f.local, foreign))
	sender := session.Session{
		ID: "%8", ConversationID: "synthetic-sender", PID: os.Getpid(), CWD: worktree,
		Label: "Synthetic review", Assistant: session.AssistantClaude, State: session.StateIdle,
		Observation: session.Observation{Freshness: session.FreshnessCurrent},
	}
	fixture := core.Inventory{Process: fixedInventory{session.Inventory{Sessions: []session.Session{sender}, Complete: true, Provenance: "ps"}}}
	f.s.FreshReading = fixture.Read
	f.s.rawBroker.Host.Sessions = brokerstate.SessionObserverPortFuncs{
		OnMessageSourceLabel: func(row session.Session) string {
			if row.ConversationID == sender.ConversationID {
				return sender.Label
			}
			return ""
		},
	}
	request := func(method, path, token, key string, body any) *httptest.ResponseRecorder {
		t.Helper()
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(method, path, strings.NewReader(string(data)))
		r.Host = "127.0.0.1"
		r.Header.Set(machineHeader, token)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Idempotency-Key", key)
		w := httptest.NewRecorder()
		f.h.ServeHTTP(w, r)
		return w
	}
	path := sessionBotMessagesRoute + "?from_session=" + url.QueryEscape(sender.ID) + "&query=synthetic"
	dir := request(http.MethodGet, path, f.machine, "", nil)
	var directory pa.BotDirectoryPage
	if err := json.Unmarshal(dir.Body.Bytes(), &directory); err != nil || len(directory.Bots) != 2 {
		t.Fatalf("unexpected directory (expected both own and cross-project Bots): %d %s", dir.Code, dir.Body)
	}

	body := map[string]string{"from_session": sender.ConversationID, "to_bot": f.key.BotID,
		"text": "The old branch was superseded.\nKeep the current branch."}
	// A paired viewer still lacks machine authority for this route.
	denied := f.request(t, http.MethodPost, sessionBotMessagesRoute, f.lan, body)
	if denied.Code != http.StatusForbidden {
		t.Fatalf("viewer send: %d %s", denied.Code, denied.Body)
	}
	body["from_session"] = "closed-sender"
	if r := request(http.MethodPost, sessionBotMessagesRoute, f.machine, "test-closed", body); r.Code != http.StatusNotFound {
		t.Fatalf("missing sender: %d %s", r.Code, r.Body)
	}
	body["from_session"] = sender.ConversationID
	// Cross-project messaging from a Session to a Bot in another Project succeeds.
	body["to_bot"] = foreign.Command.Key.BotID
	crossResp := request(http.MethodPost, sessionBotMessagesRoute, f.machine, "test-foreign", body)
	paServerOK(t, crossResp)
	body["to_bot"] = f.key.BotID

	first := request(http.MethodPost, sessionBotMessagesRoute, f.machine, "test-key", body)
	paServerOK(t, first)
	var receipt struct {
		Stage  string `json:"stage"`
		TurnID string `json:"turn_id"`
	}
	if err := json.Unmarshal(first.Body.Bytes(), &receipt); err != nil || receipt.TurnID == "" || receipt.Stage != "accepted" {
		t.Fatalf("unexpected receipt: %s", first.Body)
	}
	body["from_session"] = sender.ID
	again := request(http.MethodPost, sessionBotMessagesRoute, f.machine, "test-key", body)
	if again.Code != http.StatusOK || first.Body.String() != again.Body.String() {
		t.Fatalf("retry by terminal ID: %d %s", again.Code, again.Body)
	}
	body["text"] = "changed"
	paAssertHTTPFailure(t, request(http.MethodPost, sessionBotMessagesRoute, f.machine, "test-key", body), http.StatusConflict, pa.IdempotencyConflict)

	foreignKey := pa.BotKey{MachineID: f.key.MachineID, BotID: foreign.Command.Key.BotID}
	repo := projectassistantstore.New(f.s.Store.ProjectAssistantDatabase())
	paResilienceAwait(t, func() bool {
		x, err := repo.Export(context.Background(), f.key)
		fx, ferr := repo.Export(context.Background(), foreignKey)
		return err == nil && len(x.Turns) == 1 && x.Turns[0].State == pa.TurnSucceeded &&
			ferr == nil && len(fx.Turns) == 1 && fx.Turns[0].State == pa.TurnSucceeded
	})
	x, err := repo.Export(context.Background(), f.key)
	if err != nil {
		t.Fatal(err)
	}
	if sends.Load() != 2 || x.Turns[0].ID != receipt.TurnID || pa.DirectUserTurn(x.Turns[0]) ||
		len(x.Messages) != 2 || x.Messages[0].Kind != pa.NoticeMessage || x.Messages[1].Kind != pa.AssistantMessage {
		t.Fatalf("expected attributed Bot turns and replies, got %d sends, %d turns and %d messages", sends.Load(), len(x.Turns), len(x.Messages))
	}
	// The chat keeps the Session's own words; the sender is a record beside
	// them, which the wire carries for the console to draw and link.
	relayed := x.Messages[0]
	want := pa.SessionRelay{Label: "Synthetic review", Assistant: "claude", ConversationID: "synthetic-sender", TerminalID: "%8"}
	if relayed.Text != "The old branch was superseded.\nKeep the current branch." || relayed.RelaySender == nil || *relayed.RelaySender != want {
		t.Fatalf("relayed message text %q, sender %+v", relayed.Text, relayed.RelaySender)
	}
	wire, err := paWireMessage(relayed)
	if err != nil || wire.RelaySender == nil || wire.RelaySender.Label != want.Label || wire.RelaySender.TerminalID != want.TerminalID ||
		wire.RelaySender.ConversationID != want.ConversationID || wire.RelaySender.Assistant != want.Assistant {
		t.Fatalf("wire sender %+v, %v", wire.RelaySender, err)
	}
}

type fixedInventory struct{ inv session.Inventory }

func (p fixedInventory) Scan(context.Context) (session.Inventory, error) { return p.inv, nil }
