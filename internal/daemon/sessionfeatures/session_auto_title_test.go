//go:build darwin || linux

package sessionfeatures

import (
	"bufio"
	"context"
	"encoding/json"
	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/daemon/antigravity"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/antigravitysession"
	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/domain/session"
)

type automaticTitleFixture struct {
	*Service
	ag *antigravity.Service
}

func newAutomaticTitleFixture(t *testing.T) *automaticTitleFixture {
	t.Helper()
	s, _ := testService(t)
	ag := antigravity.New(config.Config{Dir: s.dir}, s.settingsFile())
	ag.BindRuntime(antigravity.Runtime{Store: s.runtime.Store, Title: s.AutomaticOwnedTitle})
	s.runtime.OwnedHost = func(assistant session.Assistant) httptransport.SessionNamingHost {
		if h := ag.OwnedHost(assistant); h != nil {
			return h
		}
		return nil
	}
	s.runtime.OwnOverlay = func(context.Context, []ownrecords.Live) (ownrecords.Own, error) {
		return ownrecords.Own{}, nil
	}
	return &automaticTitleFixture{Service: s, ag: ag}
}

func automaticGeminiFixture(t *testing.T) (*automaticTitleFixture, session.Session) {
	t.Helper()
	t.Setenv("CLW_TITLE_PEER", "yes")
	s := newAutomaticTitleFixture(t)
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "antigravity-acp"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "antigravity-acp", "settings.json"), []byte(`{"useG1Credits":false,"auth":{"type":"oauth-personal"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]any{"executable": exe, "accountDir": dir, "args": []string{"-test.run=^TestOwnedTitlePeer$"}})
	if err := os.WriteFile(filepath.Join(s.dir, "antigravity-acp-pilot.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	stop, err := s.ag.StartAntigravitySessions(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	row, err := s.ag.OwnedHost(session.AssistantAntigravity).Open(t.Context(), ports.OpenRequest{Cwd: dir})
	if err != nil {
		t.Fatal(err)
	}
	return s, row
}

func TestGeminiAutomaticNamingRunsAfterItsTurnAndPersists(t *testing.T) {
	s, row := automaticGeminiFixture(t)
	if _, err := nextconfig.Open(s.dir).Set(map[string]any{"codex_auto_name": true, "auto_name_assistant": "claude"}); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	s.nameSession = func(ctx context.Context, text, assistant string) (string, error) {
		calls.Add(1)
		// Naming may run when the prompt is accepted, before the reply exists,
		// or after the turn; either sees the first request. Requiring the
		// reply failed every run on one CPU and twice in 100 on two.
		if assistant != "claude" || !strings.Contains(text, "Build a calendar") {
			return "", context.Canceled
		}
		return "Calendar reminders", nil
	}
	h := s.ag.OwnedHost(session.AssistantAntigravity)
	if err := h.Send(t.Context(), row, "Build a calendar"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		inv, _ := h.Inventory(t.Context())
		if len(inv.Sessions) == 1 && inv.Sessions[0].Rungs.Thread == "Calendar reminders" {
			break
		}
		time.Sleep(time.Millisecond)
	}
	inv, _ := h.Inventory(t.Context())
	if calls.Load() != 1 || len(inv.Sessions) != 1 || inv.Sessions[0].Rungs.Thread != "Calendar reminders" {
		t.Fatalf("automatic naming did not run: calls=%d", calls.Load())
	}
	// The title can land before the turn has settled; a send in that moment
	// is refused antigravity_session_busy (CI run 42336338871).
	sendAutomaticFixture(t, s, row, "Add reminders")
	if err := h.Shutdown(); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatal("named conversation spent another turn")
	}
	s.ag.CompareAndSwapOwnedHost(session.AssistantAntigravity, s.ag.OwnedHost(session.AssistantAntigravity), nil)
	stop, err := s.ag.StartAntigravitySessions(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	// "Add reminders" was still running at Shutdown, so the restart sends its
	// continuation; it holds the host's opening slot that Past also needs.
	waitTitleHostSettled(t, s.ag.OwnedHost(session.AssistantAntigravity), row.ID)
	inv, _ = s.ag.OwnedHost(session.AssistantAntigravity).Inventory(t.Context())
	if len(inv.Sessions) != 1 || inv.Sessions[0].Rungs.Thread != "Calendar reminders" {
		t.Fatal("title did not survive restart")
	}
	past, _, err := s.ag.OwnedHost(session.AssistantAntigravity).Past(t.Context(), row.CWD, "", 10)
	if err != nil || len(past) != 1 || past[0].Title != "Calendar reminders" {
		t.Fatal("history picker lost automatic title", err)
	}
}

func sendAutomaticFixture(t *testing.T, s *automaticTitleFixture, row session.Session, text string) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for {
		h := s.ag.OwnedHost(row.Assistant)
		err := h.Send(t.Context(), row, text)
		if err == nil {
			// A message sent during a turn is queued; wait until it is written.
			for rows, _ := h.QueueUse(); rows > 0; rows, _ = h.QueueUse() {
				if time.Now().After(deadline) {
					t.Fatal("queued message was not sent")
				}
				time.Sleep(time.Millisecond)
			}
			return
		}
		if err.Error() != "antigravity_session_busy" || time.Now().After(deadline) {
			t.Fatal(err)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestGeminiAutomaticNamingRespectsOffAndManualTitles(t *testing.T) {
	for _, manual := range []bool{false, true} {
		t.Run(map[bool]string{false: "off", true: "manual"}[manual], func(t *testing.T) {
			s, row := automaticGeminiFixture(t)
			var calls atomic.Int32
			s.nameSession = func(context.Context, string, string) (string, error) { calls.Add(1); return "Unexpected", nil }
			if manual {
				if _, err := nextconfig.Open(s.dir).Set(map[string]any{"codex_auto_name": true}); err != nil {
					t.Fatal(err)
				}
				if _, err := s.SaveSessionTitle(row, "Human name", time.Now()); err != nil {
					t.Fatal(err)
				}
			}
			s.firstSessionRequest = func(session.Session) (string, error) { return "First request", nil }
			// Invoke the callback synchronously with a live context. Shutdown
			// cancellation must not hide an incorrectly admitted naming turn.
			s.AutomaticOwnedTitle(t.Context(), row)
			if calls.Load() != 0 {
				t.Fatal("off/manual conversation spent a model turn")
			}
		})
	}
}

func TestGeminiFailedAutomaticNamingIsNotRetriedAfterRestart(t *testing.T) {
	s, row := automaticGeminiFixture(t)
	if _, err := nextconfig.Open(s.dir).Set(map[string]any{"codex_auto_name": true, "auto_name_assistant": "claude"}); err != nil {
		t.Fatal(err)
	}
	called := make(chan struct{})
	var calls atomic.Int32
	s.nameSession = func(context.Context, string, string) (string, error) {
		if calls.Add(1) == 1 {
			close(called)
		}
		return "", context.Canceled
	}
	sendAutomaticFixture(t, s, row, "First request")
	select {
	case <-called:
	case <-time.After(time.Second):
		t.Fatal("naming did not start")
	}
	sendAutomaticFixture(t, s, row, "Second request")
	if err := s.ag.OwnedHost(session.AssistantAntigravity).Shutdown(); err != nil {
		t.Fatal(err)
	}
	s.ag.CompareAndSwapOwnedHost(session.AssistantAntigravity, s.ag.OwnedHost(session.AssistantAntigravity), nil)
	stop, err := s.ag.StartAntigravitySessions(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	sendAutomaticFixture(t, s, row, "Third request after restart")
	if err := s.ag.OwnedHost(session.AssistantAntigravity).Shutdown(); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatalf("failed automatic naming repeated %d times", calls.Load())
	}
}

func TestGeminiNamingDoesNotBlockInputOrOverwriteManualName(t *testing.T) {
	s, row := automaticGeminiFixture(t)
	if _, err := nextconfig.Open(s.dir).Set(map[string]any{"codex_auto_name": true, "auto_name_assistant": "claude"}); err != nil {
		t.Fatal(err)
	}
	called, release := make(chan struct{}), make(chan struct{})
	s.nameSession = func(ctx context.Context, _ string, _ string) (string, error) {
		close(called)
		select {
		case <-release:
			return "Model name", nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	sendAutomaticFixture(t, s, row, "First request")
	select {
	case <-called:
	case <-time.After(time.Second):
		t.Fatal("naming did not start")
	}
	sendAutomaticFixture(t, s, row, "Second request while naming runs")
	if _, err := s.SaveSessionTitle(row, "Human name", time.Now()); err != nil {
		t.Fatal(err)
	}
	close(release)
	deadline := time.Now().Add(time.Second)
	var current session.Session
	for time.Now().Before(deadline) {
		inv, _ := s.ag.OwnedHost(session.AssistantAntigravity).Inventory(t.Context())
		if len(inv.Sessions) == 1 {
			current = inv.Sessions[0]
			if current.Rungs.Thread == "Model name" {
				break
			}
		}
		time.Sleep(time.Millisecond)
	}
	if current.Rungs.Thread != "Model name" || s.SessionDisplayLabel(t.Context(), current) != "Human name" {
		t.Fatal("manual name lost its priority")
	}
}

func TestGeminiAutomaticNamingOffDuringTurnPreventsPublication(t *testing.T) {
	s, row := automaticGeminiFixture(t)
	s.firstSessionRequest = func(session.Session) (string, error) { return "First request", nil }
	if _, err := nextconfig.Open(s.dir).Set(map[string]any{"codex_auto_name": true, "auto_name_assistant": "claude"}); err != nil {
		t.Fatal(err)
	}
	called, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	s.nameSession = func(ctx context.Context, _ string, _ string) (string, error) {
		calls.Add(1)
		close(called)
		select {
		case <-release:
			return "Model name", nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	go func() { defer close(done); s.AutomaticOwnedTitle(t.Context(), row) }()
	select {
	case <-called:
	case <-time.After(time.Second):
		t.Fatal("naming did not start")
	}
	if _, err := nextconfig.Open(s.dir).Set(map[string]any{"codex_auto_name": false}); err != nil {
		t.Fatal(err)
	}
	close(release)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("naming did not settle")
	}
	inv, _ := s.ag.OwnedHost(session.AssistantAntigravity).Inventory(t.Context())
	if calls.Load() != 1 || len(inv.Sessions) != 1 || inv.Sessions[0].Rungs.Thread != "" {
		t.Fatal("disabled naming published a title")
	}
}

func TestGeminiAutomaticNamingResolvesSessionModelToAntigravity(t *testing.T) {
	s, row := automaticGeminiFixture(t)
	// auto_name_assistant is set to "session", without explicitly setting codex_auto_name
	if _, err := nextconfig.Open(s.dir).Set(map[string]any{"auto_name_assistant": "session"}); err != nil {
		t.Fatal(err)
	}
	var askedAssistant string
	s.nameSession = func(ctx context.Context, text, assistant string) (string, error) {
		askedAssistant = assistant
		return "Antigravity generated title", nil
	}
	h := s.ag.OwnedHost(session.AssistantAntigravity)
	if err := h.Send(t.Context(), row, "Build an analytics dashboard"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		inv, _ := h.Inventory(t.Context())
		if len(inv.Sessions) == 1 && inv.Sessions[0].Rungs.Thread == "Antigravity generated title" {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if askedAssistant != "antigravity" {
		t.Fatalf("expected assistant antigravity, got %q", askedAssistant)
	}
	inv, _ := h.Inventory(t.Context())
	if len(inv.Sessions) != 1 || inv.Sessions[0].Rungs.Thread != "Antigravity generated title" {
		t.Fatalf("session was not automatically named: %+v", inv.Sessions)
	}
}

// A Grok Session is named by the same producer callback as Gemini; before the
// Grok host carried the callbacks, its title stayed empty forever.
func TestGrokAutomaticNamingRunsAfterItsTurn(t *testing.T) {
	t.Setenv("CLW_TITLE_PEER", "yes")
	s := newAutomaticTitleFixture(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	h, err := antigravitysession.New(t.Context(), s.ag.GrokHostOptions(exe, dir, []string{"-test.run=^TestOwnedTitlePeer$"}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Shutdown() })
	s.ag.CompareAndSwapOwnedHost(session.AssistantGrok, nil, h)
	if _, err := nextconfig.Open(s.dir).Set(map[string]any{"codex_auto_name": true}); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	s.nameSession = func(ctx context.Context, text, assistant string) (string, error) {
		calls.Add(1)
		if !strings.Contains(text, "Build a calendar") {
			return "", context.Canceled
		}
		return "Calendar reminders", nil
	}
	row, err := h.Open(t.Context(), ports.OpenRequest{Cwd: dir})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.Send(t.Context(), row, "Build a calendar"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		inv, _ := h.Inventory(t.Context())
		if len(inv.Sessions) == 1 && inv.Sessions[0].Rungs.Thread == "Calendar reminders" {
			break
		}
		time.Sleep(time.Millisecond)
	}
	inv, _ := h.Inventory(t.Context())
	if calls.Load() != 1 || len(inv.Sessions) != 1 || inv.Sessions[0].Rungs.Thread != "Calendar reminders" {
		t.Fatalf("Grok automatic naming did not run: calls=%d", calls.Load())
	}
}

func waitTitleHostSettled(t *testing.T, h *antigravitysession.Host, id string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		settled := h != nil && !h.Continuing()
		inv, _ := h.Inventory(t.Context())
		for _, row := range inv.Sessions {
			if row.ID == id && row.State == session.StateWorking {
				settled = false
			}
		}
		if settled {
			time.Sleep(20 * time.Millisecond)
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("the Gemini conversation was still working after the restart")
}

// TestOwnedTitlePeer runs the provider protocol out of process without model accounts.
func TestOwnedTitlePeer(t *testing.T) {
	if os.Getenv("CLW_TITLE_PEER") != "yes" {
		return
	}
	scanner := bufio.NewScanner(os.Stdin)
	enc := json.NewEncoder(os.Stdout)
	const nativeID = "synthetic-title-conversation"
	mode := "default"
	for scanner.Scan() {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				Value string `json:"value"`
			} `json:"params"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
			t.Fatal(err)
		}
		result := map[string]any{}
		switch req.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": 1, "agentInfo": map[string]string{"name": "antigravity-acp", "version": "1.4.1"},
				"agentCapabilities": map[string]any{"loadSession": true, "sessionCapabilities": map[string]any{"resume": map[string]any{}}}}
			if os.Getenv("GROK_HOME") != "" {
				result["_meta"] = map[string]any{"grokShell": true, "agentVersion": "1.0.77"}
				result["authMethods"] = []any{map[string]string{"id": "cached_token"}}
			}
		case "authenticate":
			result["_meta"] = map[string]any{"auth_mode": "Oidc", "backend_billed": false}
		case "session/new", "session/load", "session/resume", "session/set_config_option":
			if req.Method == "session/set_config_option" {
				mode = req.Params.Value
			}
			result["sessionId"] = nativeID
			result["configOptions"] = []any{map[string]any{
				"id": "mode", "type": "select", "currentValue": mode,
				"options": []any{map[string]string{"value": "default"}, map[string]string{"value": "auto_edit"}, map[string]string{"value": "yolo"}},
			}}
		case "session/prompt":
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{
				"sessionId": nativeID, "update": map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": "Synthetic reply"}},
			}})
			result["stopReason"] = "end_turn"
		}
		_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}
	os.Exit(0)
}
