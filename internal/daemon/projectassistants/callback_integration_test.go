//go:build darwin || linux

package projectassistants

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/contract"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// POST /v1/orchestrator/callbacks (brokerCallback, orchestrator.StartCallback).
type gateCallbackProvider struct {
	sessionID string
	bindingID string
	started   chan struct{}
	release   chan struct{}
}

func (p *gateCallbackProvider) Capabilities(_ context.Context, b pa.Bot) (pa.Capabilities, error) {
	caps := paServerCaps(b)
	caps.Resume = true
	return caps, nil
}

func (p *gateCallbackProvider) Open(_ context.Context, q app.OpenRequest, _ func(context.Context, app.ProtocolEvent) error) (app.ProviderSession, error) {
	p.bindingID = q.Binding.Fence.BindingID
	return &gateCallbackSession{p: p}, nil
}

type gateCallbackSession struct{ p *gateCallbackProvider }

func (s *gateCallbackSession) SessionID() string { return s.p.sessionID }
func (s *gateCallbackSession) Send(ctx context.Context, _ app.PromptRequest) (app.PendingPrompt, error) {
	select {
	case <-s.p.started:
	default:
		close(s.p.started)
	}
	return &gateCallbackPrompt{p: s.p, ctx: ctx}, nil
}
func (s *gateCallbackSession) Answer(context.Context, string, string) error { return nil }
func (s *gateCallbackSession) Cancel(context.Context) error                 { return nil }
func (s *gateCallbackSession) Close(context.Context) error                  { return nil }

type gateCallbackPrompt struct {
	p   *gateCallbackProvider
	ctx context.Context
}

func (pr *gateCallbackPrompt) Wait(ctx context.Context) (app.PromptResult, error) {
	select {
	case <-pr.p.release:
		return app.PromptResult{FinalText: "done"}, nil
	case <-ctx.Done():
		return app.PromptResult{}, ctx.Err()
	}
}

// Regression for the gate_proof defect: a Bot's shell runs `clawdline callback`
// with the orchestrator machine token through the real HTTP gate, and
// projectAssistantSource must not read that machine access as a missing human
// gate_proof.
func TestBotCallbackThroughGateDoesNotFailGateProof(t *testing.T) {
	f := newPAServerFixture(t, true)
	f.s.coreHandler()
	f.s.setBroker(f.s.coreBroker)
	const nativeSessionID = "20000000-0000-4000-8000-000000000077"
	prov := &gateCallbackProvider{
		sessionID: nativeSessionID,
		started:   make(chan struct{}),
		release:   make(chan struct{}),
	}
	f.s.projectAssistants.provider = func() (app.Provider, error) { return prov, nil }
	f.enable(t)
	create := f.create()
	create.Settings.Agent = contract.ProjectAssistantAgentClaude
	paServerOK(t, f.request(t, http.MethodPost, "/v1/project-assistants", f.local, create))

	got := f.get(t, f.local)
	sendReq := contract.ProjectAssistantSendRequest{
		Command: contract.ProjectAssistantCommand{
			Key:            got.Bot.Key,
			Operation:      contract.ProjectAssistantOperationSend,
			IdempotencyKey: "start-callback-turn",
		},
		Fence: contract.ProjectAssistantFence{
			Key:            got.Bot.Key,
			Project:        got.Bot.Project,
			ConversationID: got.Conversation.ID,
			BindingID:      got.Conversation.BindingID,
			Generation:     got.Conversation.Generation,
		},
		Text: "Run a deploy callback",
	}
	paServerOK(t, f.request(t, http.MethodPost, "/v1/project-assistants/"+f.key.BotID+"/messages", f.local, sendReq))
	select {
	case <-prov.started:
	case <-time.After(5 * time.Second):
		t.Fatal("Bot turn did not start")
	}

	// Verify the accepting daemon preserves non-default target config (state dir,
	// install root, XDG dirs, port) on the spawned callback process.
	customRoot := filepath.Join(t.TempDir(), "custom-install-root")
	customXDG := filepath.Join(t.TempDir(), "custom-xdg-data")
	t.Setenv("CLAWDLINE_NEXT_INSTALL_ROOT", customRoot)
	t.Setenv("XDG_DATA_HOME", customXDG)
	t.Setenv("CLAWDLINE_NEXT_PORT", "17728")

	// An unregistered directory succeeds through the real gate without gate_proof.
	const taskID = "c5000000-0000-4000-8000-000000000079"
	dir := t.TempDir()
	envOut := filepath.Join(dir, "callback-target-env.txt")
	payload, err := json.Marshal(map[string]any{
		"task_id":        taskID,
		"title":          "Hosted console serves abcdef1",
		"argv":           []string{"sh", "-c", `printf '%s|%s|%s|%s' "$CLAWDLINE_NEXT_DIR" "$CLAWDLINE_NEXT_INSTALL_ROOT" "$XDG_DATA_HOME" "$CLAWDLINE_NEXT_PORT" > '` + envOut + `'`},
		"dir":            dir,
		"bot_binding_id": prov.bindingID,
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/orchestrator/callbacks", strings.NewReader(string(payload)))
	req.Host = "127.0.0.1"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(machineHeader, f.machine)
	okRec := httptest.NewRecorder()
	f.s.Handler().ServeHTTP(okRec, req)
	if okRec.Code != http.StatusOK {
		t.Fatalf("Bot callback in unregistered directory failed: %d %s", okRec.Code, okRec.Body)
	}
	var started contract.BrokerDispatchResult
	if err := json.Unmarshal(okRec.Body.Bytes(), &started); err != nil || started.Task.ID != taskID {
		t.Fatalf("unexpected callback answer: %s (%v)", okRec.Body, err)
	}

	close(prov.release)
	deadline := time.Now().Add(10 * time.Second)
	for {
		rec, _, err := f.s.rawBroker.Ledger.Record(context.Background(), taskID)
		if err == nil && rec.State.Terminal() {
			if rec.State != model.StateSuccess {
				t.Fatalf("Bot callback settled as %s: %s", rec.State, rec.Verdict)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("Bot callback did not settle within 10s (state=%s)", rec.State)
		}
		time.Sleep(50 * time.Millisecond)
	}
	rawEnv, err := os.ReadFile(envOut)
	if err != nil {
		t.Fatalf("callback did not write target env file: %v", err)
	}
	wantEnv := f.s.cfg.Dir + "|" + customRoot + "|" + customXDG + "|17728"
	if string(rawEnv) != wantEnv {
		t.Fatalf("callback target env = %q, want %q", string(rawEnv), wantEnv)
	}
}

type legacyBashProvider struct {
	gateCallbackProvider
	onClose func() error
	prompts chan app.PromptRequest
}

func (p *legacyBashProvider) Open(ctx context.Context, q app.OpenRequest, sink func(context.Context, app.ProtocolEvent) error) (app.ProviderSession, error) {
	s, err := p.gateCallbackProvider.Open(ctx, q, sink)
	return &legacyBashSession{ProviderSession: s, p: p}, err
}

type legacyBashSession struct {
	app.ProviderSession
	p *legacyBashProvider
}

func (s *legacyBashSession) Send(ctx context.Context, q app.PromptRequest) (app.PendingPrompt, error) {
	s.p.prompts <- q
	return s.ProviderSession.Send(ctx, q)
}

func (s *legacyBashSession) Close(ctx context.Context) error {
	if err := s.p.onClose(); err != nil {
		return err
	}
	return s.ProviderSession.Close(ctx)
}

func TestBotReportsLegacyBackgroundCommandAtTurnClose(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CLAWDLINE_NEXT_DIR", t.TempDir())
	t.Setenv("CLAWDLINE_ISOLATED", "1")
	f := newPAServerFixture(t, true)

	const command = "sleep 120"
	var closed sync.Once
	var finishOutput func() error
	p := &legacyBashProvider{
		gateCallbackProvider: gateCallbackProvider{
			sessionID: "20000000-0000-4000-8000-000000000078",
			started:   make(chan struct{}), release: make(chan struct{}),
		},
		onClose: func() error {
			var err error
			closed.Do(func() {
				if finishOutput != nil {
					err = finishOutput()
				}
			})
			return err
		},
		prompts: make(chan app.PromptRequest, 2),
	}
	f.s.projectAssistants.provider = func() (app.Provider, error) { return p, nil }
	f.enable(t)
	create := f.create()
	create.Settings.Agent = contract.ProjectAssistantAgentClaude
	paServerOK(t, f.request(t, http.MethodPost, "/v1/project-assistants", f.local, create))

	send := func(id string, text string) {
		got := f.get(t, f.local)
		req := contract.ProjectAssistantSendRequest{
			Command: f.command(pa.SendOperation, id),
			Fence: contract.ProjectAssistantFence{
				Key: got.Bot.Key, Project: got.Bot.Project, ConversationID: got.Conversation.ID,
				BindingID: got.Conversation.BindingID, Generation: got.Conversation.Generation,
			},
			Text: text,
		}
		paServerOK(t, f.request(t, http.MethodPost, "/v1/project-assistants/"+f.key.BotID+"/messages", f.local, req))
	}
	nextPrompt := func() app.PromptRequest {
		t.Helper()
		select {
		case q := <-p.prompts:
			return q
		case <-time.After(5 * time.Second):
			t.Fatal("Bot turn did not reach the provider")
			return app.PromptRequest{}
		}
	}
	const progress = "synthetic output marker"
	const commandSecret = "synthetic command marker"
	send("sleep", "Start the command and end this turn")
	first := nextPrompt()
	if first.Turn.StartedAt == nil {
		t.Fatal("turn is missing its start time")
	}
	path := transcript.ClaudePath(home, f.project, p.sessionID)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	const task = "bactiveslp"
	var record strings.Builder
	encode := func(line map[string]any) {
		t.Helper()
		if err := json.NewEncoder(&record).Encode(line); err != nil {
			t.Fatal(err)
		}
	}
	announce := func(id, command string, at time.Time) {
		stamp := at.UTC().Format(time.RFC3339Nano)
		encode(map[string]any{"type": "assistant", "timestamp": stamp, "message": map[string]any{"role": "assistant", "content": []any{map[string]any{
			"type": "tool_use", "id": "toolu_" + id, "name": "Bash", "input": map[string]any{"command": command, "run_in_background": true},
		}}}})
		encode(map[string]any{"type": "user", "timestamp": stamp, "message": map[string]any{"role": "user", "content": []any{map[string]any{
			"type": "tool_result", "tool_use_id": "toolu_" + id, "content": "Command running in background with ID: " + id + ". You will be notified when it completes.",
		}}}})
	}
	now := time.Now()
	announce(task, command+" # "+commandSecret, now)
	folder := transcript.NewShells().Folder(path)
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Dir(folder)) })
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	writeLog := func(id, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(folder, id+".output"), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeLog(task, progress+"\n")
	// Six newer successful commands would fill the normal display window.
	for i := range 6 {
		id := "bcomplete" + strconv.Itoa(i)
		announce(id, "true", now.Add(time.Nanosecond))
		writeLog(id, "complete\n[exited with code 0]\n")
	}
	if err := os.WriteFile(path, []byte(record.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	finishOutput = func() error {
		return os.WriteFile(filepath.Join(folder, task+".output"), []byte(progress+"\n[killed]\n"), 0o600)
	}
	close(p.release)
	deadline := time.Now().Add(5 * time.Second)
	for f.get(t, f.local).Conversation.ActiveTurnID != "" {
		if time.Now().After(deadline) {
			t.Fatal("Bot turn did not finish")
		}
		time.Sleep(20 * time.Millisecond)
	}
	got := f.get(t, f.local)
	path = "/v1/project-assistants/" + f.key.BotID + "/messages?machine_id=" + f.key.MachineID + "&conversation_id=" + got.Conversation.ID + "&before_seq=0&page_size=10"
	response := f.request(t, http.MethodGet, path, f.local, nil)
	paServerOK(t, response)
	var seen contract.ProjectAssistantHistoryResponse
	if err := json.Unmarshal(response.Body.Bytes(), &seen); err != nil {
		t.Fatal(err)
	}
	var notice contract.ProjectAssistantMessage
	for _, m := range seen.Items {
		if m.TurnID == first.Turn.ID && m.Notice != nil && m.Notice.Key == "native_command_no_exit" {
			if notice.ID != "" || m.Notice.CommandID != task {
				t.Fatalf("wrong command notice: %+v", m)
			}
			notice = m
		}
	}
	if !strings.Contains(notice.Text, "clawdline callback") || !strings.Contains(notice.Text, task) {
		t.Fatalf("turn completed without the command notice: %q", notice.Text)
	}
	assertNoRawLog := func(text string) {
		t.Helper()
		for _, secret := range []string{progress, commandSecret} {
			if strings.Contains(text, secret) {
				t.Fatalf("command or stdout copied into chat or prompt: %s", secret)
			}
		}
	}
	assertNoRawLog(response.Body.String())
	events := f.request(t, http.MethodGet, "/v1/project-assistants/"+f.key.BotID+"/events?machine_id="+f.key.MachineID+"&after_seq=0&page_size=256", f.local, nil)
	paServerOK(t, events)
	if !strings.Contains(events.Body.String(), notice.ID) {
		t.Fatal("chat event stream did not contain the command notice")
	}
	assertNoRawLog(events.Body.String())

	send("after-sleep", "What happened?")
	if q := nextPrompt(); !strings.Contains(q.Text, task) || !strings.Contains(q.Text, "no exit status") {
		t.Fatalf("Bot did not receive the command outcome in its next prompt: %q", q.Text)
	} else {
		assertNoRawLog(q.Text)
	}
	for f.get(t, f.local).Conversation.ActiveTurnID != "" {
		if time.Now().After(deadline) {
			t.Fatal("Bot follow-up turn did not finish")
		}
		time.Sleep(20 * time.Millisecond)
	}
	output := f.request(t, http.MethodGet, "/v1/project-assistants/"+f.key.BotID+"/commands/"+notice.ID+"?machine_id="+f.key.MachineID, f.local, nil)
	paServerOK(t, output)
	var log contract.ProjectAssistantBackgroundCommandsResponse
	if err := json.Unmarshal(output.Body.Bytes(), &log); err != nil || log.Output == nil || !log.Output.Command.Stopped ||
		!strings.Contains(log.Output.Command.Command, command) || !strings.Contains(log.Output.Text, progress) {
		t.Fatalf("reading the prior turn's log by notice ID: %s (%v)", output.Body.String(), err)
	}
	other := f.create()
	other.Command.Key.BotID = "other-command-bot"
	other.Command.IdempotencyKey = "create-other-command-bot"
	paServerOK(t, f.request(t, http.MethodPost, "/v1/project-assistants", f.local, other))
	paAssertHTTPFailure(t, f.request(t, http.MethodGet, "/v1/project-assistants/other-command-bot/commands/"+notice.ID+"?machine_id="+f.key.MachineID, f.local, nil), http.StatusNotFound, pa.NotFound)

	send("already-told", "Continue")
	if q := nextPrompt(); strings.Contains(q.Text, task) {
		t.Fatalf("Bot received the same command outcome twice: %q", q.Text)
	}
}
