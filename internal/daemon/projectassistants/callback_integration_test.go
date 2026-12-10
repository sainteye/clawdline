//go:build darwin || linux

package projectassistants

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/contract"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// POST /v1/orchestrator/callbacks (brokerCallback, orchestrator.StartCallback).
type gateCallbackProvider struct {
	sessionID string
	started   chan struct{}
	release   chan struct{}
}

func (p *gateCallbackProvider) Capabilities(_ context.Context, b pa.Bot) (pa.Capabilities, error) {
	caps := paServerCaps(b)
	caps.Resume = true
	return caps, nil
}

func (p *gateCallbackProvider) Open(_ context.Context, _ app.OpenRequest, _ func(context.Context, app.ProtocolEvent) error) (app.ProviderSession, error) {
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
	// Make f.project a git repository so the Bot has a repository Project grant.
	cmd := exec.Command("git", "init", "-q")
	cmd.Dir = f.project
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v (%s)", err, out)
	}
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

	postCallback := func(taskID, dir string) *httptest.ResponseRecorder {
		payload, err := json.Marshal(map[string]any{
			"task_id": taskID,
			"title":   "Hosted console serves abcdef1",
			"argv":    []string{"true"},
			"dir":     dir,
			"root":    map[string]string{"session_id": nativeSessionID, "assistant": "claude"},
		})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/v1/orchestrator/callbacks", strings.NewReader(string(payload)))
		req.Host = "127.0.0.1"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(machineHeader, f.machine)
		rec := httptest.NewRecorder()
		f.s.Handler().ServeHTTP(rec, req)
		return rec
	}

	// Cross-Project directory is refused even with a valid machine token and
	// person-started turn.
	otherDir := t.TempDir()
	cross := postCallback("c5000000-0000-4000-8000-000000000078", otherDir)
	if cross.Code != http.StatusForbidden || codeOf(t, cross) != "bot_callback_cross_project_refused" {
		t.Fatalf("cross-project callback: %d %s", cross.Code, cross.Body)
	}

	// Verify the accepting daemon preserves non-default target config (state dir,
	// install root, XDG dirs, port) on the spawned callback process.
	customRoot := filepath.Join(t.TempDir(), "custom-install-root")
	customXDG := filepath.Join(t.TempDir(), "custom-xdg-data")
	t.Setenv("CLAWDLINE_NEXT_INSTALL_ROOT", customRoot)
	t.Setenv("XDG_DATA_HOME", customXDG)
	t.Setenv("CLAWDLINE_NEXT_PORT", "17728")

	// Same-Project directory succeeds through the real gate without gate_proof.
	const taskID = "c5000000-0000-4000-8000-000000000079"
	envOut := filepath.Join(f.project, "callback-target-env.txt")
	payload, err := json.Marshal(map[string]any{
		"task_id": taskID,
		"title":   "Hosted console serves abcdef1",
		"argv":    []string{"sh", "-c", `printf '%s|%s|%s|%s' "$CLAWDLINE_NEXT_DIR" "$CLAWDLINE_NEXT_INSTALL_ROOT" "$XDG_DATA_HOME" "$CLAWDLINE_NEXT_PORT" > '` + envOut + `'`},
		"dir":     f.project,
		"root":    map[string]string{"session_id": nativeSessionID, "assistant": "claude"},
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
		t.Fatalf("same-project Bot callback failed: %d %s", okRec.Code, okRec.Body)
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
