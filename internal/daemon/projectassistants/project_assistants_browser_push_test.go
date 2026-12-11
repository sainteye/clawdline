package projectassistants

import (
	"context"
	"encoding/json"
	"fmt"
	nethttp "net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/projectassistanthost"
	featurestore "github.com/sainteye/clawdline/internal/adapters/projectassistantstore"
	"github.com/sainteye/clawdline/internal/app/browserbridge"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/contract"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestBotNewSitePushOpensItsOwnChat(t *testing.T) {
	f := newPAServerFixture(t, true)
	f.mountBrowser()
	f.enable(t)
	paServerOK(t, f.request(t, "POST", "/v1/project-assistants", f.local, f.create()))
	bot := f.get(t, f.local)
	f.s.executionMachineID = f.key.MachineID
	destinations := make(chan outboxsvc.PushDestination, 1)
	f.s.rawBroker.Ledger.Outbox.Notifications = brokerstate.NotificationPortFuncs{
		OnSend: func(ctx context.Context, _, _, session, _ string, dest outboxsvc.PushDestination) (int, int, error) {
			destinations <- dest
			return 1, 0, nil
		},
		OnNotifyEnabled: func() bool { return true },
	}
	if _, err := f.s.settingsFile().Set(map[string]any{"browser_notify_new_site": true,
		"browser_policy": json.RawMessage(`{"order":["isolated","native","user_chrome"],"automatic":{"native":false,"isolated":true,"user_chrome":false}}`)}); err != nil {
		t.Fatal(err)
	}
	bridge, err := f.s.browserService().Profiles().Channel("isolated")
	if err != nil {
		t.Fatal(err)
	}
	info := browserbridge.HostInfo{Mode: "isolated", Version: "scripted", ManagedTabs: "1"}
	probe, cancel := context.WithCancel(t.Context())
	cancel()
	bridge.Poll(probe, info)
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	done := make(chan error, 1)
	go func() {
		commands := bridge.Poll(ctx, info)
		if len(commands) != 1 {
			done <- fmt.Errorf("expected one browser command, got %d", len(commands))
			return
		}
		done <- bridge.Deliver([]browserbridge.Result{{ID: commands[0].ID, OK: true, Tab: 9, URL: "https://synthetic.example"}})
	}()
	owner := projectassistanthost.BrowserOwner(pa.Fence{Key: f.key, Project: paDomainProjectScope(bot.Bot.Project), ConversationID: bot.Conversation.ID}, 0)
	if _, err := f.s.projectAssistantBrowser().Command(ctx, owner, app.BrowserCommand{Op: "open", Args: json.RawMessage(`{"url":"https://synthetic.example"}`)}); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-destinations:
		if got.Bot != f.key.BotID || got.Conversation != bot.Conversation.ID {
			t.Fatalf("new-site destination = %+v", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no notice")
	}
}

// Seed real durable tool records and their reply without calling a provider.
func seedBotBrowserReply(t *testing.T, f *paServerFixture, key pa.BotKey) {
	t.Helper()
	store := featurestore.New(f.s.Store.ProjectAssistantDatabase())
	x, err := store.Export(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	c := x.Conversation
	c.BindingID, c.Generation, c.ActiveTurnID = "browser-ui-binding", 1, "browser-ui-turn"
	fence := pa.Fence{Key: key, Project: x.Bot.Project, ConversationID: c.ID, BindingID: c.BindingID, Generation: c.Generation}
	turn := pa.Turn{ID: c.ActiveTurnID, Fence: fence, MessageID: "browser-ui-request", State: pa.TurnRunning, Instructions: x.Bot.Instructions, MemoryRevision: 1, IdempotencyKey: "browser-ui-turn"}
	commit := func(id string, version int64, mutation app.Mutation) {
		mutation.Command = pa.Command{Key: key, Operation: pa.EditOperation, IdempotencyKey: id, ContentHash: strings.Repeat("a", 64)}
		mutation.ExpectedVersion = version
		mutation.Receipt = pa.Receipt{ID: id, State: pa.EffectDelivered}
		if _, err := store.Commit(t.Context(), mutation); err != nil {
			t.Fatal(err)
		}
	}
	c.Version++
	commit("browser-ui-start", x.Bot.Version, app.Mutation{Conversation: &c, Turn: &turn,
		Binding:  &pa.ExecutionBinding{Fence: fence, Agent: x.Bot.Agent, MemoryRevision: 1, InstructionRevision: 1},
		Messages: []pa.Message{{ID: turn.MessageID, Fence: fence, TurnID: turn.ID, Kind: pa.UserMessage, Text: "Use browser_command to open the page", At: time.Now().UTC()}}})
	fresh, err := store.Export(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	c = fresh.Conversation
	c.ActiveTurnID = ""
	c.Version++
	turn.State = pa.TurnSucceeded
	trace := pa.Trace{TurnID: turn.ID, Category: "tool_call", Text: "mcp__clawdline__browser_command", Complete: true}
	commit("browser-ui-reply", fresh.Bot.Version, app.Mutation{Conversation: &c, Turn: &turn,
		Messages: []pa.Message{{ID: "browser-ui-reply", Fence: fence, TurnID: turn.ID, Kind: pa.AssistantMessage, Text: "The page is ready. Sign in through the browser.", At: time.Now().UTC()}},
		Events:   []pa.Event{{Version: pa.ContractVersion, ID: "browser-ui-tool-" + key.BotID, Fence: fence, Kind: pa.TraceUpdated, At: time.Now().UTC(), Trace: &trace}}})
}

func TestBotBrowserReplyEntryFacts(t *testing.T) {
	f := newPAServerFixture(t, true)
	f.enable(t)
	paServerOK(t, f.request(t, "POST", "/v1/project-assistants", f.local, f.create()))
	seedBotBrowserReply(t, f, f.key)
	x, err := featurestore.New(f.s.Store.ProjectAssistantDatabase()).Export(t.Context(), f.key)
	if err != nil {
		t.Fatal(err)
	}
	if len(x.Messages) != 2 || len(x.Turns) != 1 || x.Turns[0].State != pa.TurnSucceeded {
		t.Fatalf("reply facts: %+v", x)
	}
	found := false
	for _, event := range x.Events {
		if event.Trace != nil && event.Trace.Text == "mcp__clawdline__browser_command" && event.Trace.TurnID == x.Messages[1].TurnID {
			found = true
		}
	}
	if !found {
		t.Fatal("browser trace is not linked to the reply")
	}
	second := f.create()
	second.Command.Key.BotID = "synthetic-second-browser-bot"
	second.Command.IdempotencyKey = "second-browser-bot"
	paServerOK(t, f.request(t, "POST", "/v1/project-assistants", f.local, second))
	seedBotBrowserReply(t, f, pa.BotKey{MachineID: f.key.MachineID, BotID: second.Command.Key.BotID})
	if f.providerCalls.Load() != 0 {
		t.Fatal("fixture called a provider")
	}
}

// Run explicitly: the normal gate does not launch a browser. The handler owns
// an empty state directory and a temporary TCP port, with a scripted host.
func TestBotChatBrowserPanelE2E(t *testing.T) {
	if os.Getenv("BOTS_BROWSER_UI_E2E") != "1" {
		t.Skip("explicit browser acceptance")
	}
	f := newPAServerFixture(t, true)
	f.mountBrowser()
	f.enable(t)
	paServerOK(t, f.request(t, "POST", "/v1/project-assistants", f.local, f.create()))
	seedBotBrowserReply(t, f, f.key)
	empty := f.create()
	empty.Command.Key.BotID = "synthetic-empty-bot"
	empty.Command.IdempotencyKey = "empty-bot"
	empty.Settings.Name = "Empty Bot"
	paServerOK(t, f.request(t, "POST", "/v1/project-assistants", f.local, empty))
	seedBotBrowserReply(t, f, pa.BotKey{MachineID: empty.Command.Key.MachineID, BotID: empty.Command.Key.BotID})
	var emptyBot contract.ProjectAssistantGetResponse
	if err := json.Unmarshal(f.request(t, "GET", "/v1/project-assistants/"+empty.Command.Key.BotID+"?machine_id="+f.key.MachineID, f.local, nil).Body.Bytes(), &emptyBot); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.settingsFile().Set(map[string]any{"browser_policy": json.RawMessage(`{"order":["isolated","native","user_chrome"],"automatic":{"native":false,"isolated":true,"user_chrome":false}}`)}); err != nil {
		t.Fatal(err)
	}
	bridge, err := f.s.browserService().Profiles().Channel("isolated")
	if err != nil {
		t.Fatal(err)
	}
	shot := scriptedJPEG(t)
	var closedTab atomic.Bool
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		nextTab := 40
		for ctx.Err() == nil {
			for _, c := range bridge.Poll(ctx, browserbridge.HostInfo{Mode: "isolated", Version: "0.5.0"}) {
				result := browserbridge.Result{ID: c.ID, OK: true, Tab: c.Tab, URL: "https://synthetic.example/form", Value: json.RawMessage(`{"ok":true}`)}
				if c.Op == "open" {
					nextTab++
					result.Tab = nextTab
				}
				if c.Op == "screenshot" {
					if c.Tab == 42 && closedTab.Load() {
						result = browserbridge.Result{ID: c.ID, Tab: c.Tab, Error: "the tab was closed"}
					} else {
						result.Value, _ = json.Marshal(map[string]any{"data": shot, "url": "https://synthetic.example/form", "title": "Synthetic browser page", "width": 320, "height": 240, "layout": "desktop"})
					}
				}
				if err := bridge.Deliver([]browserbridge.Result{result}); err != nil {
					t.Errorf("host deliver: %v", err)
				}
			}
		}
	}()
	defer func() { stop(); <-done }()
	probe, cancel := context.WithCancel(t.Context())
	cancel()
	bridge.Poll(probe, browserbridge.HostInfo{Mode: "isolated", Version: "scripted", ManagedTabs: "1"})
	bot := f.get(t, f.local)
	owner := projectassistanthost.BrowserOwner(paDomainFence(contract.ProjectAssistantFence{Key: bot.Bot.Key, Project: bot.Bot.Project, ConversationID: bot.Conversation.ID}), 0)
	if _, err := f.s.projectAssistantBrowser().Command(t.Context(), owner, app.BrowserCommand{Op: "open", Args: json.RawMessage(`{"url":"https://synthetic.example/form"}`)}); err != nil {
		t.Fatal(err)
	}
	mux := nethttp.NewServeMux()
	mux.Handle("/", f.h)
	mux.HandleFunc("POST /__fixture/close-browser-tab", func(w nethttp.ResponseWriter, _ *nethttp.Request) {
		closedTab.Store(true)
		w.WriteHeader(nethttp.StatusNoContent)
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	command := exec.CommandContext(t.Context(), "node", filepath.Join(root, "web/console/tools/project-assistants-browser-panel.e2e.mjs"))
	command.Dir = root
	command.Env = append(os.Environ(), "BOTS_ORIGIN="+server.URL, "BOTS_TOKEN="+f.local, "BOTS_READ_TOKEN="+f.readonly, "BOTS_MACHINE="+f.key.MachineID, "BOTS_BOT="+f.key.BotID, "BOTS_CONVERSATION="+bot.Conversation.ID, "BOTS_EMPTY_BOT="+emptyBot.Bot.Key.BotID, "BOTS_EMPTY_CONVERSATION="+emptyBot.Conversation.ID)
	if os.Getenv("PLAYWRIGHT_BROWSERS_PATH") == "" {
		// TestMain isolates HOME. Resolve only the installed test-browser cache
		// from the OS account; the daemon and Chrome still keep the empty HOME.
		account, err := user.Current()
		if err != nil {
			t.Fatalf("resolve test browser cache; set PLAYWRIGHT_BROWSERS_PATH: %v", err)
		}
		cache := filepath.Join(account.HomeDir, ".cache", "ms-playwright")
		switch runtime.GOOS {
		case "darwin":
			cache = filepath.Join(account.HomeDir, "Library", "Caches", "ms-playwright")
		case "windows":
			cache = filepath.Join(account.HomeDir, "AppData", "Local", "ms-playwright")
		default:
			if root := os.Getenv("XDG_CACHE_HOME"); root != "" {
				cache = filepath.Join(root, "ms-playwright")
			}
		}
		command.Env = append(command.Env, "PLAYWRIGHT_BROWSERS_PATH="+cache)
	}
	output, err := command.CombinedOutput()
	t.Log(string(output))
	if err != nil {
		t.Fatal(err)
	}
	if f.providerCalls.Load() != 0 {
		t.Fatalf("model provider called %d times", f.providerCalls.Load())
	}
}
