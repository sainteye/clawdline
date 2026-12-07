//go:build darwin || linux

package http

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/antigravity"
	"github.com/sainteye/clawdline/internal/adapters/antigravitysession"
	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/planner"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/auth"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/icon"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func TestOwnedHTTPPeer(t *testing.T) {
	if os.Getenv("CLW_HTTP_PEER") != "yes" {
		return
	}
	peerDir := os.Getenv("GEMINI_HOME")
	if os.Getenv("GROK_HOME") != "" {
		peerDir = os.Getenv("GROK_HOME")
	}
	scanner := bufio.NewScanner(os.Stdin)
	enc := json.NewEncoder(os.Stdout)
	var interruptedPrompt json.RawMessage
	model, effort, mode := "synthetic-flash", "high", "default"
	efforts := []string{"low", "medium", "high"}
	config := func() []any {
		values := []any{}
		for _, value := range efforts {
			values = append(values, map[string]string{"value": value, "name": value})
		}
		return []any{
			map[string]any{"id": "mode", "type": "select", "currentValue": mode, "options": []any{map[string]string{"value": "default"}, map[string]string{"value": "auto_edit"}, map[string]string{"value": "yolo"}}},
			map[string]any{"id": "model", "type": "select", "currentValue": model, "options": []any{map[string]string{"value": "synthetic-flash", "name": "Synthetic Flash"}, map[string]string{"value": "synthetic-pro", "name": "Synthetic Pro"}}},
			map[string]any{"id": "thinking_level", "type": "select", "currentValue": effort, "options": values},
		}
	}
	for scanner.Scan() {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				SessionID string `json:"sessionId"`
				CWD       string `json:"cwd"`
				Cursor    string `json:"cursor"`
				ConfigID  string `json:"configId"`
				Value     string `json:"value"`
				Prompt    []struct {
					Text     string                     `json:"text"`
					Resource struct{ URI, Text string } `json:"resource"`
				} `json:"prompt"`
			} `json:"params"`
		}
		if json.Unmarshal(scanner.Bytes(), &req) != nil {
			os.Exit(31)
		}
		var result any = map[string]any{}
		switch req.Method {
		case "session/cancel":
			if len(req.ID) != 0 || len(interruptedPrompt) == 0 {
				os.Exit(44)
			}
			os.WriteFile(filepath.Join(peerDir, "native-cancel"), []byte(req.Params.SessionID), 0600)
			enc.Encode(map[string]any{"jsonrpc": "2.0", "id": interruptedPrompt, "result": map[string]string{"stopReason": "cancelled"}})
			interruptedPrompt = nil
			continue
		case "initialize":
			result = map[string]any{"protocolVersion": 1, "agentInfo": map[string]string{"name": "antigravity-acp", "version": "1.4.1"}, "agentCapabilities": map[string]any{"promptCapabilities": map[string]bool{"embeddedContext": true}, "loadSession": true, "sessionCapabilities": map[string]any{"resume": map[string]any{}, "list": map[string]any{}}}}
			if os.Getenv("GROK_HOME") != "" {
				result.(map[string]any)["_meta"] = map[string]any{"grokShell": true, "agentVersion": "1.0.77"}
				result.(map[string]any)["authMethods"] = []any{map[string]string{"id": "cached_token"}}
			}
		case "authenticate":
			if os.Getenv("GROK_HOME") != "" {
				result = map[string]any{"_meta": map[string]any{"auth_mode": "Oidc", "backend_billed": false}}
			}
		case "session/list":
			result = map[string]any{"sessions": []any{map[string]string{"sessionId": "synthetic-http-native", "cwd": req.Params.CWD, "title": "Saved synthetic conversation"}, map[string]string{"sessionId": "synthetic-old-native", "cwd": req.Params.CWD, "title": "Previous CLI conversation"}, map[string]string{"sessionId": "foreign-cwd", "cwd": "/another/project", "title": "Foreign workspace"}}, "nextCursor": "older-native"}
			if req.Params.Cursor == "older-native" {
				result = map[string]any{"sessions": []any{map[string]string{"sessionId": "oldest-native", "cwd": req.Params.CWD, "title": "Oldest conversation"}}}
			}
		case "session/new":
			if os.Getenv("CLW_HTTP_TURN_GATE") != "" {
				_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": "synthetic-http-native", "update": map[string]any{"sessionUpdate": "usage_update", "used": 0, "size": 100}}})
			}
			result = map[string]any{"sessionId": "synthetic-http-native", "models": map[string]any{"currentModelId": "synthetic-flash-high", "availableModels": []any{map[string]string{"modelId": "synthetic-flash-high", "name": "Synthetic High"}, map[string]string{"modelId": "synthetic-flash-low", "name": "Synthetic Low"}}}, "_meta": map[string]any{"antigravity": map[string]any{"tier": map[string]string{"id": "free-tier", "name": "Antigravity Starter Quota"}}}}
			result.(map[string]any)["configOptions"] = config()
		case "session/resume", "session/load":
			if req.Method == "session/load" && req.Params.SessionID == "synthetic-old-native" {
				for _, entry := range []struct{ kind, text string }{{"user_message_chunk", "previous synthetic input"}, {"agent_message_chunk", "previous synthetic reply"}} {
					_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": req.Params.SessionID, "update": map[string]any{"sessionUpdate": entry.kind, "content": map[string]string{"type": "text", "text": entry.text}}}})
				}
			}
			result = map[string]any{"configOptions": config(), "_meta": map[string]any{"antigravity": map[string]any{"tier": map[string]string{"id": "free-tier", "name": "Antigravity Starter Quota"}}}}
		case "session/set_config_option":
			f, _ := os.OpenFile(filepath.Join(peerDir, "config-writes"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
			f.WriteString(req.Params.ConfigID + "=" + req.Params.Value + "\n")
			f.Close()
			if req.Params.ConfigID == "mode" {
				mode = req.Params.Value
			} else if req.Params.ConfigID == "model" {
				model, effort, efforts = req.Params.Value, "medium", []string{"medium", "high"}
			} else {
				effort = req.Params.Value
			}
			result = map[string]any{"configOptions": config()}
		case "session/prompt":
			if os.Getenv("CLW_HTTP_TOOLS") == "yes" {
				for _, update := range []map[string]any{
					{"sessionUpdate": "tool_call", "toolCallId": "read-fixture", "title": "Running view_file", "kind": "read", "status": "in_progress", "locations": []map[string]any{{"path": "/workspace/example.go", "line": 11}}},
					{"sessionUpdate": "tool_call_update", "toolCallId": "read-fixture", "rawOutput": strings.Repeat("complete native output 😀\n", 2000), "status": "completed"},
				} {
					_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": "synthetic-http-native", "update": update}})
				}
			}
			if os.Getenv("CLW_HTTP_INTERRUPT") == "yes" {
				interruptedPrompt = append(json.RawMessage(nil), req.ID...)
				continue
			}
			data, _ := json.Marshal(req.Params.Prompt)
			// Prompt readers use this file as the receipt that the native tool
			// environment is ready. Publish it atomically after its capability.
			if err := os.WriteFile(filepath.Join(peerDir, "last-capability-path"), []byte(os.Getenv("CLAWDLINE_SQUAD_CAPABILITY_FILE")), 0600); err != nil {
				t.Fatal(err)
			}
			promptPath := filepath.Join(peerDir, "last-prompt.json")
			if err := os.WriteFile(promptPath+".tmp", data, 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(promptPath+".tmp", promptPath); err != nil {
				t.Fatal(err)
			}

			if os.Getenv("CLW_HTTP_PERMISSION") == "yes" {
				for i := 0; i < 2; i++ {
					_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": 77, "method": "session/request_permission", "params": map[string]any{"sessionId": "synthetic-http-native", "toolCall": map[string]string{"toolCallId": "native-http-tool", "title": "Run synthetic command?"}, "options": []any{map[string]string{"optionId": "native-allow", "name": "Allow once", "kind": "allow_once"}, map[string]string{"optionId": "native-deny", "name": "Reject once", "kind": "reject_once"}}}})
					if !scanner.Scan() {
						os.Exit(32)
					}
					f, _ := os.OpenFile(filepath.Join(peerDir, "permissions"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
					_, _ = f.Write(append(append([]byte(nil), scanner.Bytes()...), '\n'))
					_ = f.Close()
				}
				result = map[string]string{"stopReason": "end_turn"}
				break
			}
			if len(req.Params.Prompt) == 1 && req.Params.Prompt[0].Text == "/usage" {
				f, _ := os.OpenFile(filepath.Join(peerDir, "usage"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
				f.WriteString("usage\n")
				f.Close()
				_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": "synthetic-http-native", "update": map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": "### Quota Limits\n- **Gemini Models**\n  - **Weekly Limit Remaining:** 62% remaining (resets Oct 29, 2026, 07:51 UTC)\n- **Claude and GPT models**\n  - **Weekly Limit Remaining:** 9% remaining\n- **Gemini 4 Argon**\n  - **Gemini 4 Argon Weekly Limit:** 0% remaining (resets Nov 6, 2026, 02:00 UTC)"}}}})
				result = map[string]string{"stopReason": "end_turn"}
				break
			}
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": "synthetic-http-native", "update": map[string]any{"sessionUpdate": "usage_update", "used": 12, "size": 100}}})
			reply := "synthetic HTTP reply"
			if raw, err := os.ReadFile(filepath.Join(peerDir, "reply-text")); err == nil {
				reply = string(raw)
			}
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": "synthetic-http-native", "update": map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": reply}}}})
			// Hold the response boundary after text is visible. Text alone
			// does not prove the sender has released its metadata operation.
			if gate := os.Getenv("CLW_HTTP_TURN_GATE"); gate != "" {
				deadline := time.Now().Add(3 * time.Second)
				for {
					if _, err := os.Stat(gate); err == nil {
						break
					}
					if time.Now().After(deadline) {
						t.Fatal("turn gate was not released")
					}
					time.Sleep(time.Millisecond)
				}
			}
			result = map[string]string{"stopReason": "end_turn"}
		}
		_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}
	os.Exit(0)
}

func RunOwnedPermissionUsesExistingHTTPKeyAuthorizationAndMenuWire(t *testing.T, mount MountSessions) {
	ownedPermissionHTTPTest(t, mount, session.AssistantAntigravity)
}
func RunGrokPermissionUsesExistingAuthorizationAndNativeOffers(t *testing.T, mount MountSessions) {
	ownedPermissionHTTPTest(t, mount, session.AssistantGrok)
}
func ownedPermissionHTTPTest(t *testing.T, mount MountSessions, assistant session.Assistant) {
	t.Setenv("CLW_HTTP_PEER", "yes")
	t.Setenv("CLW_HTTP_PERMISSION", "yes")
	s := capacityServer(t)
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
	h, err := antigravitysession.New(context.Background(), antigravitysession.Options{Assistant: assistant, Executable: exe, AccountDir: dir, Args: []string{"-test.run=^TestOwnedHTTPPeer$"}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := h.Shutdown(); err != nil {
			t.Error(err)
		}
	}()
	if assistant == session.AssistantGrok {
		s.grokSessions.Store(h)
	} else {
		s.antigravitySessions.Store(h)
	}
	s.terminals = []ports.TerminalHost{ownedAntigravityTerminal{s}}
	s.inventory = app.Inventory{Terminals: s.terminals}
	mount(t, s)
	row, err := h.Open(context.Background(), ports.OpenRequest{Cwd: dir})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.actions().Send(context.Background(), row.ID, "synthetic permission input"); err != nil {
		t.Fatal(err)
	}
	wait := func(previous string) session.Session {
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			inv := s.inventory.Read(context.Background())
			for _, r := range inv.Sessions {
				if r.Menu != nil && r.Menu.Revision != previous {
					return r
				}
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("native offer not in ordinary inventory")
		return session.Session{}
	}
	first := wait("")
	wire, _ := json.Marshal(wireMenu(first))
	var menu contract.SessionMenu
	if json.Unmarshal(wire, &menu) != nil || menu.Revision != first.Menu.Revision || menu.Options[1].Label != "Reject once" {
		t.Fatalf("wire menu=%s", wire)
	}
	key := func(ctx context.Context, caps auth.Caps, digit, expect string) int {
		body, _ := json.Marshal(contract.KeyRequest{Key: digit, Expect: expect})
		req := httptest.NewRequest(http.MethodPost, "/v1/sessions/"+row.ID+"/key", bytes.NewReader(body))
		req = req.WithContext(context.WithValue(ctx, accessKey{}, access{verdict: auth.Verdict{Allowed: true, Caps: caps}}))
		response := httptest.NewRecorder()
		s.sessionAction(response, req)
		return response.Code
	}
	expect := session.MenuFingerprint(*first.Menu)
	if code := key(context.Background(), auth.NewCaps(auth.Read), "1", expect); code != 403 {
		t.Fatal("read-only key status", code)
	}
	checks := 0
	revoked := app.WithOperationCheck(context.Background(), func() error {
		checks++
		if checks > 1 {
			return app.Refusal{Code: "forbidden", Detail: "This device may read, and not send."}
		}
		return nil
	})
	if code := key(revoked, auth.NewCaps(auth.Read, auth.Send), "1", expect); code != 403 {
		t.Fatal("revoked key status", code)
	}
	if _, err := os.Stat(filepath.Join(dir, "permissions")); !os.IsNotExist(err) {
		t.Fatal("forbidden route wrote a native reply")
	}
	if code := key(context.Background(), auth.NewCaps(auth.Read, auth.Send), "1", expect); code != 200 {
		t.Fatal("allow key status", code)
	}
	second := wait(first.Menu.Revision)
	if code := key(context.Background(), auth.NewCaps(auth.Read, auth.Send), "1", expect); code == 200 {
		t.Fatal("old question accepted")
	}
	if code := key(context.Background(), auth.NewCaps(auth.Read, auth.Send), "2", session.MenuFingerprint(*second.Menu)); code != 200 {
		t.Fatal("deny key status", code)
	}
	deadline := time.Now().Add(time.Second)
	var raw []byte
	for time.Now().Before(deadline) {
		raw, _ = os.ReadFile(filepath.Join(dir, "permissions"))
		if bytes.Count(raw, []byte{'\n'}) == 2 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if strings.Count(string(raw), `"id":77`) != 2 || !strings.Contains(string(raw), `"optionId":"native-allow"`) || !strings.Contains(string(raw), `"optionId":"native-deny"`) {
		t.Fatalf("native replies=%s", raw)
	}
}
func TestOwnedSessionUsesExistingStartInventorySendAndTranscript(t *testing.T) {
	s := capacityServer(t)
	s.icons = &icon.Registry{}
	host := ownedAntigravityTerminal{s}
	s.terminals = []ports.TerminalHost{host}
	s.inventory = app.Inventory{Terminals: s.terminals}
	s.broker = newBroker(s)
	s.antigravityInstallation = func(context.Context) antigravity.Installation {
		return antigravity.Installation{InstalledKnown: true, Installed: false, Reason: "provider_cli_missing"}
	}
	stop, err := s.StartAntigravitySessions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	stop()
	if s.antigravitySessions.Load() != nil {
		t.Fatal("absent configuration and missing CLI enabled runtime")
	}
	dir := t.TempDir()
	t.Setenv("CLW_HTTP_TURN_GATE", filepath.Join(dir, "release-turn"))
	if err := os.MkdirAll(filepath.Join(dir, "antigravity-acp"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "antigravity-acp", "settings.json"), []byte(`{"useG1Credits":false,"auth":{"type":"oauth-personal"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLW_HTTP_PEER", "yes")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cfg, _ := json.Marshal(map[string]any{"executable": exe, "accountDir": dir, "rawTrace": true, "args": []string{"-test.run=^TestOwnedHTTPPeer$"}})
	if err := os.WriteFile(filepath.Join(s.cfg.Dir, "antigravity-acp-pilot.json"), cfg, 0600); err != nil {
		t.Fatal(err)
	}
	stop, err = s.StartAntigravitySessions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	// Explicit fixtures exclude every real provider history or Project.
	fixture := filepath.Join(dir, "places.json")
	paths, _ := json.Marshal([]string{dir})
	if err := os.WriteFile(fixture, paths, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(projects.FixtureEnv, fixture)
	list := s.projectReaders().places.List(nil, 40)
	if len(list) != 1 {
		t.Fatalf("synthetic project list=%+v", list)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/places/fixture/start/antigravity", nil)
	s.startPlace(rec, req, list[0].ID, "antigravity", "", "")
	var answer contract.PlaceStarted
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &answer) != nil || !answer.OK || answer.Backend != contract.BackendOwned {
		t.Fatalf("existing start=%d %s", rec.Code, rec.Body.String())
	}
	inv := s.inventory.Read(context.Background())
	if len(inv.Sessions) != 1 || inv.Sessions[0].ID != answer.ID || inv.Sessions[0].Binding != session.BindingProtocol || inv.Sessions[0].State != session.StateIdle {
		t.Fatalf("inventory overwrote owned protocol: %+v", inv)
	}
	assertContextPercent := func(want int64) {
		t.Helper()
		payload, err := json.Marshal(s.sessionsPayload(context.Background()))
		if err != nil {
			t.Fatal(err)
		}
		var reply struct {
			Sessions []struct {
				ID             string `json:"id"`
				ContextPercent *int64 `json:"context_percent"`
			} `json:"sessions"`
		}
		if err := json.Unmarshal(payload, &reply); err != nil {
			t.Fatal(err)
		}
		for _, row := range reply.Sessions {
			if row.ID == answer.ID {
				if row.ContextPercent == nil || *row.ContextPercent != want {
					t.Fatalf("Session row context reading = %+v, want %d%%", row, want)
				}
				return
			}
		}
		t.Fatal("owned Session missing from the list")
	}
	assertContextPercent(0)
	checks := 0
	ctx := app.WithOperationCheck(context.Background(), func() error { checks++; return nil })
	initial := httptest.NewRecorder()
	s.sessionInfoRoute(initial, httptest.NewRequest(http.MethodGet, "/v1/sessions/fixture/info?parts=summary", nil), answer.ID)
	var initialInfo contract.SessionInfoReply
	if initial.Code != 200 || json.Unmarshal(initial.Body.Bytes(), &initialInfo) != nil || initialInfo.Info.Session.Model != "synthetic-flash" || initialInfo.Info.Session.Effort != "high" || !reflect.DeepEqual(initialInfo.Info.Efforts, []string{"low", "medium", "high"}) || len(initialInfo.Info.Models) != 2 || initialInfo.Info.Models[0].Name != "Synthetic Flash" {
		t.Fatalf("initial native config=%s", initial.Body.String())
	}
	if initialInfo.Info.DevStack != contract.ProjectServerSetupMissing {
		t.Fatalf("initial devstack=%q", initialInfo.Info.DevStack)
	}
	if initialInfo.Info.Protocol == nil || initialInfo.Info.Protocol.Phase != "idle" || !initialInfo.Info.Protocol.TraceEnabled {
		t.Fatalf("initial protocol evidence=%+v", initialInfo.Info.Protocol)
	}
	for _, command := range []string{"/effort low", "/model synthetic-pro"} {
		if _, err := s.actions().Send(ctx, answer.ID, command); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.actions().Send(ctx, answer.ID, "/effort low"); err == nil {
		t.Fatal("model-specific effort list not enforced")
	}
	writes, _ := os.ReadFile(filepath.Join(dir, "config-writes"))
	if string(writes) != "mode=yolo\nthinking_level=low\nmodel=synthetic-pro\n" {
		t.Fatalf("metadata writes=%q", writes)
	}
	if _, err := s.actions().Send(ctx, answer.ID, "synthetic HTTP input"); err != nil {
		t.Fatal(err)
	}
	if checks < 2 {
		t.Fatal("protocol bypassed normal operation checks")
	}
	var page contract.TranscriptPage
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		page = s.transcriptPage(answer.ID, inv.Sessions[0], 20)
		if len(page.Entries) == 2 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if page.Evidence != contract.EvidenceStructured || len(page.Entries) != 2 || page.Entries[0].Role != "user" || page.Entries[1].Text != "synthetic HTTP reply" {
		t.Fatalf("existing transcript=%+v", page)
	}
	summaryResponse := httptest.NewRecorder()
	s.sessionInfoRoute(summaryResponse, httptest.NewRequest(http.MethodGet, "/v1/sessions/fixture/info?parts=summary", nil), answer.ID)
	var summary contract.SessionInfoReply
	if summaryResponse.Code != 200 || json.Unmarshal(summaryResponse.Body.Bytes(), &summary) != nil || len(summary.Info.Models) != 2 || summary.Info.Limits == nil {
		t.Fatalf("summary=%s", summaryResponse.Body.String())
	}
	if p := summary.Info.Protocol; p == nil || p.Phase != "prompt_pending" || p.RequestID == "" || p.CompletedAt != 0 || p.StopReason != "" {
		t.Fatalf("text incorrectly completed protocol=%+v", p)
	}
	if summary.Info.Session.Model != "synthetic-pro" || summary.Info.Session.Effort != "medium" || !reflect.DeepEqual(summary.Info.Efforts, []string{"medium", "high"}) {
		t.Fatalf("summary native config=%s", summaryResponse.Body.String())
	}
	// The provider has emitted text, but its prompt response is still held.
	// Reading full info reads the shared account quota without borrowing the busy conversation.
	busyResponse := httptest.NewRecorder()
	s.sessionInfoRoute(busyResponse, httptest.NewRequest(http.MethodGet, "/v1/sessions/fixture/info", nil), answer.ID)
	var busyInfo contract.SessionInfoReply
	if busyResponse.Code != 200 || json.Unmarshal(busyResponse.Body.Bytes(), &busyInfo) != nil ||
		busyInfo.Info.Limits == nil || busyInfo.Info.Protocol == nil || busyInfo.Info.Protocol.Phase != "prompt_pending" {
		t.Fatalf("busy quota=%d %s", busyResponse.Code, busyResponse.Body.String())
	}
	if err := os.WriteFile(filepath.Join(dir, "release-turn"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".devstack.json"), []byte(`{"up":"make dev","processes":[{"name":"web","port":4173}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	// Acceptance, transcript text, and the completed native response are
	// distinct events. Wait for the shared account quota reading to settle;
	// the fixture's usage receipt below still requires exactly one /usage.
	infoResponse := httptest.NewRecorder()
	var info contract.SessionInfoReply
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		infoResponse = httptest.NewRecorder()
		s.sessionInfoRoute(infoResponse, httptest.NewRequest(http.MethodGet, "/v1/sessions/fixture/info", nil), answer.ID)
		if infoResponse.Code != 200 || json.Unmarshal(infoResponse.Body.Bytes(), &info) != nil {
			t.Fatalf("native info=%d %s", infoResponse.Code, infoResponse.Body.String())
		}
		if info.Info.Limits != nil && len(info.Info.Limits.Windows) == 2 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if infoResponse.Code != 200 || json.Unmarshal(infoResponse.Body.Bytes(), &info) != nil || info.Info.Session.Model != "synthetic-pro" || info.Info.Session.Effort != "medium" || !reflect.DeepEqual(info.Info.Efforts, []string{"medium", "high"}) || info.Info.Context == nil || info.Info.Context.UsedPercent != 12 || info.Info.Context.WindowTokens != 100 || info.Info.Usage != nil || len(info.Info.Models) != 2 || info.Info.Models[1].Command != "synthetic-pro" || info.Info.Limits == nil || len(info.Info.Limits.Windows) != 2 || info.Info.Limits.Windows[0].UsedPercent != 38 || info.Info.Limits.Windows[1].Name != "Argon 7d" || info.Info.Limits.Windows[1].UsedPercent != 100 || !info.Info.Limits.Windows[1].Hit || info.Info.DevStack != contract.ProjectServerSetupReady {
		t.Fatalf("native facts missing or billing invented: %d %s", infoResponse.Code, infoResponse.Body.String())
	}
	assertContextPercent(12)
	// A Bot's follow-up to the work Session it dispatched goes through the
	// bound path, which must reach the same live native process.
	var idle session.Session
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if rows := s.inventory.Read(context.Background()).Sessions; len(rows) == 1 && rows[0].State == session.StateIdle {
			idle = rows[0]
			break
		}
	}
	if idle.ID == "" {
		rows := s.inventory.Read(context.Background()).Sessions
		t.Fatalf("owned Session did not return to idle: %+v", rows)
	}
	if err := s.actions().SendBoundWork(ctx, idle, "synthetic bound input", func(context.Context, session.Session) error { return nil }); err != nil {
		t.Fatalf("bound work send to an owned Session: %v", err)
	}
	// Sample the recorder used by this real-pipe owner, then read the public panel.
	deadline = time.Now().Add(3 * time.Second)
	for s.antigravitySessions.Load().WireTraceStats().QueueRecords != 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	readings := map[string]capacity.Reading{}
	for name, measure := range s.antigravityCapacityMeasures() {
		if strings.HasPrefix(name, "antigravity.acp_trace_") {
			readings[name] = measure()
		}
	}
	fakeBeat(t, s, readings, nil)
	capacityResponse := httptest.NewRecorder()
	s.capacityRoute(capacityResponse, httptest.NewRequest(http.MethodGet, "/v1/capacity", nil))
	var panel contract.CapacityPanel
	if capacityResponse.Code != 200 || json.Unmarshal(capacityResponse.Body.Bytes(), &panel) != nil {
		t.Fatalf("trace capacity panel=%s", capacityResponse.Body.String())
	}
	for name, reading := range readings {
		row := entry(t, panel.Capacity, name)
		if !reading.Known || row.Used == nil || *row.Used != reading.Used || row.State == contract.CapacityStateUnknown {
			t.Fatalf("unmeasured trace capacity %s: %+v", name, row)
		}
	}
	if *entry(t, panel.Capacity, "antigravity.acp_trace_bytes").Used == 0 || *entry(t, panel.Capacity, "antigravity.acp_trace_records").Used == 0 || *entry(t, panel.Capacity, "antigravity.acp_trace_connections").Used != 1 {
		t.Fatal("active recorder reported empty capacity")
	}
	if strings.Contains(capacityResponse.Body.String(), "synthetic HTTP input") || strings.Contains(summaryResponse.Body.String(), "synthetic HTTP input") {
		t.Fatal("raw protocol content leaked into a public summary")
	}
	observedAt := info.Info.Limits.At
	summaryResponse = httptest.NewRecorder()
	s.sessionInfoRoute(summaryResponse, httptest.NewRequest(http.MethodGet, "/v1/sessions/fixture/info?parts=summary", nil), answer.ID)
	if json.Unmarshal(summaryResponse.Body.Bytes(), &summary) != nil || summary.Info.Limits.At != observedAt || len(summary.Info.Limits.Windows) != 2 || summary.Info.Limits.Windows[0].UsedPercent != 38 {
		t.Fatalf("summary diverged from full info: %s", summaryResponse.Body.String())
	}
	footerResponse := httptest.NewRecorder()
	s.providerQuotas(footerResponse, httptest.NewRequest(http.MethodGet, "/v1/provider-quotas", nil))
	var footerSnap contract.ProviderQuotaSnapshot
	if footerResponse.Code != 200 || json.Unmarshal(footerResponse.Body.Bytes(), &footerSnap) != nil {
		t.Fatalf("footer quota=%d %s", footerResponse.Code, footerResponse.Body.String())
	}
	var geminiFooter *contract.ProviderQuotaRow
	for i := range footerSnap.Providers {
		if footerSnap.Providers[i].ID == "gemini" {
			geminiFooter = &footerSnap.Providers[i]
		}
	}
	if geminiFooter == nil || geminiFooter.ObservedAt == 0 || geminiFooter.ObservedAt != observedAt || len(geminiFooter.Windows) != 2 || geminiFooter.Windows[0].UsedPercent != 38 {
		t.Fatalf("footer diverged from session info: %+v", geminiFooter)
	}
	usage, _ := os.ReadFile(filepath.Join(dir, "usage"))
	if string(usage) != "usage\n" {
		t.Fatalf("shared account quota ran /usage more than once: %q", usage)
	}
	page = s.transcriptPage(answer.ID, inv.Sessions[0], 20)
	if len(page.Entries) != 4 || page.Entries[1].Text != "synthetic HTTP reply" || page.Entries[2].Text != "synthetic bound input" {
		t.Fatal("quota entered transcript, or the bound send is missing", page)
	}
	for _, row := range s.availableAssistants() {
		if row.ID == "antigravity" && (row.AuthState != contract.StartAuthStateReady || !row.Capabilities.Send || !row.Capabilities.Transcript || !row.Capabilities.Resume || !row.Capabilities.Menus) {
			t.Fatalf("incorrect preview capabilities: %+v", row)
		}
	}
	if err := host.Close(context.Background(), inv.Sessions[0]); err != nil {
		t.Fatal(err)
	}
	stop()
	inv = s.inventory.Read(context.Background())
	if len(inv.Sessions) != 0 {
		t.Fatal("shutdown retained live Session")
	}
}

func TestOwnedSmartTitleReadsStructuredHistory(t *testing.T) {
	t.Setenv("CLW_HTTP_PEER", "yes")
	s := capacityServer(t)
	s.icons = &icon.Registry{}
	s.broker = newBroker(s)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "antigravity-acp"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "antigravity-acp", "settings.json"), []byte(`{"useG1Credits":false,"auth":{"type":"oauth-personal"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	opts := antigravitysession.Options{Executable: exe, AccountDir: dir, StateDir: filepath.Join(dir, "history"), Args: []string{"-test.run=^TestOwnedHTTPPeer$"}}
	h, err := antigravitysession.New(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = h.Shutdown() }()
	s.antigravitySessions.Store(h)
	s.terminals = []ports.TerminalHost{ownedAntigravityTerminal{s}}
	s.inventory = app.Inventory{Terminals: s.terminals}
	row, err := h.Open(t.Context(), ports.OpenRequest{Cwd: dir})
	if err != nil {
		t.Fatal(err)
	}
	runs := 0
	s.nameSession = func(_ context.Context, text, _ string) (string, error) {
		runs++
		for _, want := range []string{"<opening_request>\nBuild a calendar", "<later_requests>\nAdd reminders", "<latest_reply>\nsynthetic HTTP reply"} {
			if !strings.Contains(text, want) {
				t.Fatalf("missing %q in naming context %q", want, text)
			}
		}
		return "Calendar reminders", nil
	}
	if rec := act(t, s, "smart-title", row.ID, "empty-owned", `{}`); rec.Code != 409 || codeOf(t, rec) != "conversation_empty" {
		t.Fatalf("empty: %d %s", rec.Code, rec.Body)
	}
	if runs != 0 {
		t.Fatal("empty history spent a naming turn")
	}
	for _, text := range []string{"Build a calendar", "Add reminders"} {
		deadline := time.Now().Add(3 * time.Second)
		for {
			err := h.Send(t.Context(), row, text)
			if err == nil {
				break
			}
			// Idle is published before the previous job releases its write
			// admission. Retry only a proven refusal before any bytes were sent.
			var typed *antigravitysession.Error
			if !errors.As(err, &typed) || typed.Code != "busy" || !typed.BeforeWrite() || time.Now().After(deadline) {
				t.Fatal(err)
			}
			time.Sleep(time.Millisecond)
		}
		deadline = time.Now().Add(3 * time.Second)
		for {
			inv, err := h.Inventory(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if len(inv.Sessions) == 1 && inv.Sessions[0].State == session.StateIdle {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("turn did not settle")
			}
			time.Sleep(time.Millisecond)
		}
	}
	if err := h.Shutdown(); err != nil {
		t.Fatal(err)
	}
	h, err = antigravitysession.New(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	s.antigravitySessions.Store(h)
	rec := act(t, s, "smart-title", row.ID, "name-owned", `{}`)
	replay := act(t, s, "smart-title", row.ID, "name-owned", `{}`)
	if rec.Code != 200 || replay.Code != 200 || runs != 1 {
		t.Fatalf("naming: %d %s / %d %s, runs=%d", rec.Code, rec.Body, replay.Code, replay.Body, runs)
	}
	var reply contract.SessionTitleReply
	if json.Unmarshal(rec.Body.Bytes(), &reply) != nil || reply.Title != "Calendar reminders" || reply.DisplayTitle != reply.Title {
		t.Fatalf("saved title: %s", rec.Body)
	}
	if processes, _ := h.Stats(); processes != 0 {
		t.Fatal("naming resumed the provider")
	}
	s.antigravitySessions.Store(nil)
	if _, err := s.firstRequest(row); err == nil {
		t.Fatal("missing host was treated as empty history")
	}
	if runs != 1 {
		t.Fatal("unavailable history spent a naming turn")
	}
}

func TestNativeGeminiAccountQuotaReachesFooterWithoutAUserConversation(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("CLW_HTTP_PEER", "yes")
	if err := os.MkdirAll(filepath.Join(root, "antigravity-acp"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "antigravity-acp", "settings.json"), []byte(`{"useG1Credits":false,"auth":{"type":"oauth-personal"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	h, err := antigravitysession.New(context.Background(), antigravitysession.Options{Executable: exe, AccountDir: root, Args: []string{"-test.run=^TestOwnedHTTPPeer$"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := h.Shutdown(); err != nil {
			t.Error(err)
		}
	})
	s := &Server{}
	// Initialize the quota service before the native host attaches to guard
	// against startup-order drift back to retired Gemini CLI credentials.
	_ = s.providerQuotaReader().Inspect(time.Now())
	s.antigravitySessions.Store(h)
	read := func() contract.ProviderQuotaSnapshot {
		rec := httptest.NewRecorder()
		s.providerQuotas(rec, httptest.NewRequest("GET", "/v1/provider-quotas", nil))
		if rec.Code != 200 {
			t.Fatalf("quota endpoint: %d", rec.Code)
		}
		var out contract.ProviderQuotaSnapshot
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	out := read()
	deadline := time.Now().Add(3 * time.Second)
	for out.Updating && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
		out = read()
	}
	var gemini *contract.ProviderQuotaRow
	for i := range out.Providers {
		if out.Providers[i].ID == "gemini" {
			gemini = &out.Providers[i]
		}
	}
	if gemini == nil || gemini.Source != "provider_cli" || len(gemini.Windows) != 2 || gemini.Windows[0].UsedPercent != 38 || gemini.Windows[1].Name != "Argon 7d" || gemini.Windows[1].UsedPercent != 100 || gemini.Windows[1].ResetsAt != time.Date(2026, 11, 6, 2, 0, 0, 0, time.UTC).Unix() || gemini.Stale {
		t.Fatalf("Gemini footer=%+v", gemini)
	}
	inv, err := h.Inventory(context.Background())
	if err != nil || len(inv.Sessions) != 0 {
		t.Fatalf("quota created a visible Session: %+v %v", inv, err)
	}
	rawPrompt, err := os.ReadFile(filepath.Join(root, "last-prompt.json"))
	if err != nil {
		t.Fatal(err)
	}
	var prompt []struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(rawPrompt, &prompt) != nil || len(prompt) != 1 || prompt[0].Text != "/usage" {
		t.Fatal("quota sent a model turn instead of the fixed metadata command")
	}
	usage, err := os.ReadFile(filepath.Join(root, "usage"))
	if err != nil || string(usage) != "usage\n" {
		t.Fatalf("metadata read was replayed: %q %v", usage, err)
	}
}

func TestOwnedSessionReportsMissingProfileInsteadOfGenericDisabled(t *testing.T) {
	s := capacityServer(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cfg, _ := json.Marshal(map[string]any{"executable": exe, "accountDir": filepath.Join(t.TempDir(), "removed-account")})
	if err := os.WriteFile(filepath.Join(s.cfg.Dir, "antigravity-acp-pilot.json"), cfg, 0600); err != nil {
		t.Fatal(err)
	}
	stop, err := s.StartAntigravitySessions(context.Background())
	if stop != nil {
		stop()
	}
	if err == nil {
		t.Fatal("a deleted account directory was advertised as usable")
	}
	for _, row := range s.availableAssistants() {
		if row.ID == "antigravity" && row.IntegrationState != contract.StartIntegrationStateMissing {
			t.Fatalf("missing setup became %+v", row)
		}
	}
}

func TestOwnedSessionReplacesOnlyAMissingLegacyExecutable(t *testing.T) {
	s := capacityServer(t)
	dir := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	s.antigravityInstallation = func(context.Context) antigravity.Installation {
		return antigravity.Installation{InstalledKnown: true, Installed: true, Compatible: true, Path: exe, Version: "1.5.0"}
	}
	cfg, _ := json.Marshal(map[string]any{"executable": filepath.Join(dir, "deleted-evaluation", "agy_acp_server.par"), "accountDir": dir})
	if err := os.WriteFile(filepath.Join(s.cfg.Dir, "antigravity-acp-pilot.json"), cfg, 0600); err != nil {
		t.Fatal(err)
	}
	stop, err := s.StartAntigravitySessions(context.Background())
	if err != nil {
		t.Fatalf("installed CLI could not replace removed evaluation binary: %v", err)
	}
	defer stop()
	if s.antigravitySessions.Load() == nil {
		t.Fatal("runtime was not restored")
	}
}

func TestLegacyExecutableRecoveryPreservesProfileAndCustomLaunches(t *testing.T) {
	s := capacityServer(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	s.antigravityInstallation = func(context.Context) antigravity.Installation {
		return antigravity.Installation{InstalledKnown: true, Installed: true, Compatible: true, Path: exe}
	}
	for _, tc := range []struct {
		name    string
		args    []string
		recover bool
	}{
		{"agy_acp_server.par", nil, true}, {"custom-server", nil, false}, {"agy_acp_server.par", []string{"custom"}, false},
	} {
		path := filepath.Join(t.TempDir(), tc.name)
		args := append([]string(nil), tc.args...)
		err := s.resolveOwnedAntigravityExecutable(context.Background(), &path, &args)
		if tc.recover {
			if err != nil || path != exe || !reflect.DeepEqual(args, []string{"acp", "--app-data-dir", "antigravity-acp"}) {
				t.Fatalf("recovery = %q %v %v", path, args, err)
			}
		} else if err == nil {
			t.Fatalf("custom launch %s was replaced", tc.name)
		}
	}
}

func TestOwnedSessionAutoEnablesCompatibleCLIWithoutPilotFile(t *testing.T) {
	s := capacityServer(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	s.antigravityInstallation = func(context.Context) antigravity.Installation {
		return antigravity.Installation{InstalledKnown: true, Installed: true, Compatible: true, Path: exe, Version: "1.5.16"}
	}
	stop, err := s.StartAntigravitySessions(context.Background())
	if err != nil {
		t.Fatalf("auto-enable failed: %v", err)
	}
	if s.antigravitySessions.Load() == nil {
		t.Fatal("compatible CLI did not auto-enable owned runtime")
	}
	settingsPath := filepath.Join(s.cfg.Dir, "antigravity-account", "antigravity-acp", "settings.json")
	raw, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatalf("default settings missing: %v", err)
	}
	if string(raw) != defaultAntigravityPersonalSettings {
		t.Fatalf("default settings = %q, want %q", string(raw), defaultAntigravityPersonalSettings)
	}
	// Existing settings must not be overwritten on a later startup.
	custom := `{"useG1Credits":false,"auth":{"type":"oauth-personal"},"toolPermission":"always-proceed"}`
	if err := os.WriteFile(settingsPath, []byte(custom), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ensureDefaultAntigravityAccountDir(s.cfg.Dir); err != nil {
		t.Fatalf("ensureDefaultAntigravityAccountDir failed: %v", err)
	}
	if after, err := os.ReadFile(settingsPath); err != nil || string(after) != custom {
		t.Fatalf("existing settings overwritten: %q %v", string(after), err)
	}
	found := false
	for _, row := range s.availableAssistants() {
		if row.ID != "antigravity" {
			continue
		}
		found = true
		if row.IntegrationState != contract.StartIntegrationStateActive || row.Capabilities == nil || !row.Capabilities.Start {
			t.Fatalf("auto-enabled assistant not active/startable: %+v", row)
		}
	}
	if !found {
		t.Fatal("antigravity missing from availableAssistants")
	}
	stop()
	if s.antigravitySessions.Load() != nil {
		t.Fatal("stop did not clear auto-enabled runtime")
	}
}

func TestOwnedSessionAutoEnablesAfterLateCLIInstall(t *testing.T) {
	s := capacityServer(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	installed := false
	s.antigravityInstallation = func(context.Context) antigravity.Installation {
		if !installed {
			return antigravity.Installation{InstalledKnown: true, Installed: false, Reason: "provider_cli_missing"}
		}
		return antigravity.Installation{InstalledKnown: true, Installed: true, Compatible: true, Path: exe, Version: "1.5.16"}
	}
	stop, err := s.StartAntigravitySessions(context.Background())
	if err != nil {
		t.Fatalf("StartAntigravitySessions failed: %v", err)
	}
	defer stop()
	if s.antigravitySessions.Load() != nil {
		t.Fatal("missing CLI enabled runtime")
	}
	installed = true
	var got contract.StartAssistant
	for _, row := range s.availableAssistants() {
		if row.ID == "antigravity" {
			got = row
		}
	}
	if s.antigravitySessions.Load() == nil || got.IntegrationState != contract.StartIntegrationStateActive || got.Capabilities == nil || !got.Capabilities.Start {
		t.Fatalf("late CLI install did not auto-enable runtime: %+v", got)
	}
	stop()
	if s.antigravitySessions.Load() != nil {
		t.Fatal("stop did not clean up late-started runtime")
	}
}

func TestOwnedSessionAutoEnableRefusesIncompatibleCLIAndAccountDirFailure(t *testing.T) {
	s := capacityServer(t)
	s.antigravityInstallation = func(context.Context) antigravity.Installation {
		return antigravity.Installation{InstalledKnown: true, Installed: true, Compatible: false, Reason: "provider_cli_incompatible"}
	}
	stop, err := s.StartAntigravitySessions(context.Background())
	if err != nil {
		t.Fatalf("incompatible CLI returned startup error: %v", err)
	}
	stop()
	if s.antigravitySessions.Load() != nil {
		t.Fatal("incompatible CLI enabled runtime")
	}

	s2 := capacityServer(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	s2.antigravityInstallation = func(context.Context) antigravity.Installation {
		return antigravity.Installation{InstalledKnown: true, Installed: true, Compatible: true, Path: exe, Version: "1.5.16"}
	}
	// Block creation of the default account directory with a regular file.
	if err := os.WriteFile(filepath.Join(s2.cfg.Dir, "antigravity-account"), []byte("blocked"), 0600); err != nil {
		t.Fatal(err)
	}
	stop2, err := s2.StartAntigravitySessions(context.Background())
	if stop2 != nil {
		stop2()
	}
	if err == nil {
		t.Fatal("unwritable default account directory was silently ignored")
	}
	if s2.antigravitySessions.Load() != nil {
		t.Fatal("failed account directory setup still published runtime")
	}
}

func TestOwnedTranscriptProjectsCoordinationNotices(t *testing.T) {
	const begin = `<clawdline-notice>{"protocol":"clawdline.coordination","version":1,"kind":"`
	const fields = `","request_id":"a7000000-0000-4000-8000-000000000001","requester_session_id":"a7000000-0000-4000-8000-000000000002","reason":"Maintenance","wake_condition":"Console verified","body":"Receiver instructions"}`
	const end = `</clawdline-notice>`
	t.Setenv("CLW_HTTP_PEER", "yes")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, input, kind string
	}{
		{"pause", begin + "pause" + fields + end, "pause"},
		{"wake", begin + "wake" + fields + end, "wake"},
		{"unknown kind", begin + "other" + fields + end, ""},
		{"quoted in prose", "Example: " + begin + "pause" + fields + end, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			settingsDir := filepath.Join(dir, "antigravity-acp")
			if err := os.MkdirAll(settingsDir, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(settingsDir, "settings.json"), []byte(`{"useG1Credits":false,"auth":{"type":"oauth-personal"}}`), 0600); err != nil {
				t.Fatal(err)
			}
			opts := antigravitysession.Options{Executable: exe, AccountDir: dir, StateDir: filepath.Join(dir, "history"), Args: []string{"-test.run=^TestOwnedHTTPPeer$"}}
			openHost := func() *antigravitysession.Host {
				t.Helper()
				h, err := antigravitysession.New(t.Context(), opts)
				if err != nil {
					t.Fatal(err)
				}
				return h
			}
			h := openHost()
			defer func() { _ = h.Shutdown() }()
			s := capacityServer(t)
			s.terminals = []ports.TerminalHost{ownedAntigravityTerminal{s}}
			s.inventory = app.Inventory{Terminals: s.terminals}
			row, err := h.Open(t.Context(), ports.OpenRequest{Cwd: dir})
			if err != nil {
				t.Fatal(err)
			}
			if err := h.SendProtocol(t.Context(), row, tc.input, nil); err != nil {
				t.Fatal(err)
			}
			check := func() {
				t.Helper()
				s.antigravitySessions.Store(h)
				stored, err := h.TranscriptPage(t.Context(), row, 200, 0, "")
				if err != nil || len(stored.Entries) == 0 || stored.Entries[0].Text != tc.input || stored.Entries[0].Role != "user" {
					t.Fatalf("original input unavailable: %+v, %v", stored.Entries, err)
				}
				w := httptest.NewRecorder()
				s.transcriptRoute(w, httptest.NewRequest(http.MethodGet, "/v1/transcript?session="+row.ID, nil))
				var page contract.TranscriptPage
				if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &page) != nil || len(page.Entries) == 0 {
					t.Fatalf("transcript = %d %s", w.Code, w.Body)
				}
				got := page.Entries[0]
				if got.ID != stored.Entries[0].ID || got.At != stored.Entries[0].At {
					t.Fatalf("row lost its identity: %+v", got)
				}
				if tc.kind == "" {
					if got.Role != "user" || got.Text != tc.input || got.Notice != nil {
						t.Fatalf("plain input was changed: %+v", got)
					}
				} else if got.Role != "notice" || got.Text != "Receiver instructions" || got.Notice == nil ||
					got.Notice.Kind != tc.kind || got.Notice.Reason != "Maintenance" || got.Notice.WakeCondition != "Console verified" {
					t.Fatalf("coordination input was not projected as a card: %+v", got)
				}
			}
			check()
			if err := h.Shutdown(); err != nil {
				t.Fatal(err)
			}
			h = openHost()
			check()
		})
	}
}

func RunOwnedPromptSuggestionsUseCompletedTurnsAndHideCodexQuota(t *testing.T, mount MountSessions) {
	for _, assistant := range []session.Assistant{session.AssistantAntigravity, session.AssistantGrok} {
		t.Run(string(assistant), func(t *testing.T) { testOwnedPromptSuggestions(t, mount, assistant) })
	}
}

func testOwnedPromptSuggestions(t *testing.T, mount MountSessions, assistant session.Assistant) {
	t.Helper()
	dir := t.TempDir()
	gate := filepath.Join(dir, "turn-ready")
	t.Setenv("CLW_HTTP_PEER", "yes")
	t.Setenv("CLW_HTTP_TURN_GATE", gate)
	t.Setenv("CLW_HTTP_TOOLS", "yes")

	if err := os.MkdirAll(filepath.Join(dir, "antigravity-acp"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "antigravity-acp", "settings.json"), []byte(`{"useG1Credits":false,"auth":{"type":"oauth-personal"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	h, err := antigravitysession.New(t.Context(), antigravitysession.Options{
		Assistant: assistant, Executable: executable, AccountDir: dir, StateDir: filepath.Join(dir, "history"),
		Args: []string{"-test.run=^TestOwnedHTTPPeer$"},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Shutdown() })
	s := &Server{cfg: config.Config{Dir: filepath.Join(dir, "machine")}, screenBus: newScreenBus()}
	if assistant == session.AssistantAntigravity {
		s.antigravitySessions.Store(h)
	} else {
		s.grokSessions.Store(h)
	}
	s.inventory = app.Inventory{Terminals: []ports.TerminalHost{ownedAntigravityTerminal{s}}}
	s.promptSuggestions = s.newPromptSuggestions(planner.Planner{})
	type modelCall struct{ user, reply string }
	calls := make(chan modelCall, 8)
	s.promptSuggestions.model = func(_ context.Context, user, reply string, _ time.Duration) (string, error) {
		calls <- modelCall{user, reply}
		if user == "Check the fixture build." {
			return "Run the fixture tests.", nil
		}
		return "A reply accompanied by a refusal must be withheld.", planner.ErrOutOfQuota
	}
	if _, err := s.settingsFile().Set(map[string]any{promptSuggestionSetting: true}); err != nil {
		t.Fatal(err)
	}
	handler := mount(t, s)
	local, _, err := s.CloudCredentials()
	if err != nil {
		t.Fatal(err)
	}
	s.reloadPromptSuggestions()
	changes := s.CloudPromptChanges()
	<-changes
	row, err := h.Open(t.Context(), ports.OpenRequest{Cwd: dir})
	if err != nil {
		t.Fatal(err)
	}
	read := func(requested string) *contract.PromptSuggestion {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "/v1/sessions/"+url.PathEscape(row.ID)+"/screen?suggestion="+requested, nil)
		r.Header.Set("X-Clawdline-Session-Composer", "1")
		r.Host = "127.0.0.1"
		r.Header.Set("Authorization", "Bearer "+local)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		var body testScreenAnswer
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || w.Code != http.StatusOK || bytes.Contains(w.Body.Bytes(), []byte("quota")) {
			t.Fatalf("suggestion read returned an error: %d %s (%v)", w.Code, w.Body.String(), err)
		}
		return body.Screen.PromptSuggestion
	}
	send := func(text string) {
		t.Helper()
		if err := h.Send(t.Context(), row, text); err != nil {
			t.Fatal(err)
		}
	}
	complete := func() session.Session {
		t.Helper()
		if err := os.WriteFile(gate, nil, 0600); err != nil {
			t.Fatal(err)
		}
		for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); {
			inv := s.inventory.Read(t.Context())
			for _, item := range inv.Sessions {
				if item.ID == row.ID && !item.Activity.PromptCompletedAt.IsZero() {
					item.ExpectedStart = ownrecords.ProcessStart(item.PID)
					return item
				}
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("native completion did not reach inventory")
		return session.Session{}
	}
	awaitCall := func(user string) {
		t.Helper()
		select {
		case call := <-calls:
			if call != (modelCall{user, "synthetic HTTP reply"}) {
				t.Fatalf("wrong model context: %+v", call)
			}
		case <-time.After(time.Second):
			t.Fatal("the composer did not request its suggestion")
		}
	}
	candidate := func(item session.Session) string {
		t.Helper()
		row := s.sessionRow(rowInput{item: item, live: liveOf(item)})
		if row.PromptSuggestion == nil || row.PromptSuggestion.ID == "" {
			t.Fatal("completed turn did not publish a demand identity")
		}
		return row.PromptSuggestion.ID
	}

	send("Check the fixture build.")
	if got := read(strings.Repeat("a", 64)); got != nil {
		t.Fatalf("streaming turn advertised a suggestion: %+v", got)
	}
	first := complete()
	firstID := candidate(first)
	read(firstID)
	awaitCall("Check the fixture build.")
	select {
	case <-changes:
	case <-time.After(time.Second):
		t.Fatal("completed suggestion did not notify the console")
	}
	if got := read(firstID); got == nil || got.Text != "Run the fixture tests." {
		t.Fatalf("successful suggestion: %+v", got)
	}

	if err := os.Remove(gate); err != nil {
		t.Fatal(err)
	}
	send("Review the result.")
	if got := read(firstID); got != nil {
		t.Fatalf("the previous suggestion crossed a new turn: %+v", got)
	}
	if request, reply := h.PromptContext(first); request != "" || reply != "" {
		t.Fatal("the previous turn still supplied model context")
	}
	second := complete()
	secondID := candidate(second)
	if firstID == secondID {
		t.Fatal("new reply reused the previous turn identity")
	}
	read(secondID)
	awaitCall("Review the result.")
	for deadline := time.Now().Add(time.Second); ; {
		if _, running := s.promptSuggestions.usage(); running == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("quota refusal did not settle")
		}
		time.Sleep(time.Millisecond)
	}
	for range 3 {
		if got := read(secondID); got == nil || got.State != "none" || got.Text != "" {
			t.Fatalf("quota refusal was visible: %+v", got)
		}
	}
	if turns, running := s.promptSuggestions.usage(); turns != 2 || running != 0 {
		t.Fatalf("quota refusal retried: turns=%d running=%d", turns, running)
	}
	if len(calls) != 0 || len(changes) != 0 {
		t.Fatal("quota refusal generated another call or publication")
	}
}
