package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/antigravitysession"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/antigravity"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/daemon/orchestratorhttp"
	"github.com/sainteye/clawdline/internal/daemon/sessionlifecycle"
	"github.com/sainteye/clawdline/internal/daemon/sessions"
	"github.com/sainteye/clawdline/internal/daemon/workv2"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
	cloudtransport "github.com/sainteye/clawdline/internal/transport/cloud"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

var (
	intSessWorkAutoCloseSweepLimit  = time.Duration(httptransport.CapacityLimit(capacity.SessionWorkAutoCloseSweepSeconds)) * time.Second
	intSessRootUnreportedStuckLimit = time.Duration(httptransport.CapacityLimit(capacity.SessionRootReminderStuckSeconds)) * time.Second
	intSessRootUnreportedTailLimit  = int(httptransport.CapacityLimit(capacity.SessionRootReminderTailBytes))
	intSessWorkerEarlyIdleLimit     = time.Duration(httptransport.CapacityLimit(capacity.SessionWorkerEarlyIdleSeconds)) * time.Second
	intSessWorkAutoCloseIdleLimit   = time.Duration(httptransport.CapacityLimit(capacity.SessionWorkAutoCloseIdleSeconds)) * time.Second
)

func intSessNew(t testing.TB) *Server {
	t.Helper()
	return intSessNewAt(t, filepath.Join(t.TempDir(), "state"))
}

func intSessNewAt(t testing.TB, dir string) *Server {
	t.Helper()
	return intSessNewWithHome(t, dir, t.TempDir())
}

func intSessNewWithHome(t testing.TB, dir, home string) *Server {
	t.Helper()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	t.Setenv("CLAWDLINE_ISOLATED", "1")
	t.Setenv("CLAWDLINE_NEXT_WEB", "")
	s, err := New(config.Config{Dir: dir, Host: "127.0.0.1", Port: 7757})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = s.StopCodeGraph(context.Background())
		_ = s.CloseTaskResources()
		s.StopGitHub()
		_ = s.Close()
		runsByServer.Delete(s)
		intSessSweepsByServer.Delete(s)
		_ = s.store.Close()
	})
	s.intSessConfigureInventory(app.Inventory{})
	intSessBindSessions(s, func(*daemonports.SessionRuntime) {})
	return s
}

func intSessCredentials(t testing.TB, s *Server) (string, string) {
	t.Helper()
	local, machine, err := s.CloudCredentials()
	if err != nil {
		t.Fatal(err)
	}
	return local, machine
}

func intSessDevice(t testing.TB, s *Server, name string, sender bool) (string, string) {
	t.Helper()
	gate := daemonports.GateForConfig(s.cfg)
	id, token, err := gate.Authority().AddDeviceWithPermission(name, !sender)
	if err != nil {
		t.Fatal(err)
	}
	return id, token
}

func intSessRequest(method, path, body, key string) *http.Request {
	req := httptest.NewRequest(method, "http://127.0.0.1:7757"+path, strings.NewReader(body))
	req.RemoteAddr = "127.0.0.1:40001"
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	return req
}

func intSessServe(s *Server, w http.ResponseWriter, req *http.Request, machine bool) {
	local, service, err := s.CloudCredentials()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	req.Host = "127.0.0.1:7757"
	req.RemoteAddr = "127.0.0.1:40001"
	if machine {
		req.Header.Set("X-Clawdline-Orchestrator", service)
	} else {
		req.Header.Set("Authorization", "Bearer "+local)
	}
	if req.Body != nil && req.Header.Get("Content-Type") == "" {
		req.Header.Set("Content-Type", "application/json")
	}
	s.Handler().ServeHTTP(w, req)
}

func (s *Server) intSessWorkRoute(w http.ResponseWriter, req *http.Request) {
	intSessServe(s, w, req, strings.HasPrefix(req.URL.Path, "/v1/work/v2/agent/") || strings.HasPrefix(req.URL.Path, "/v1/orchestrator/"))
}

func (s *Server) intSessBrokerRoute(w http.ResponseWriter, req *http.Request) {
	intSessServe(s, w, req, true)
}

func (s *Server) intSessReadRoute(w http.ResponseWriter, req *http.Request) {
	intSessServe(s, w, req, false)
}

type intSessCall struct {
	method, path, body string
	headers            map[string]string
}

func (c intSessCall) intSessDo(h http.Handler) *httptest.ResponseRecorder {
	req := intSessRequest(c.method, c.path, c.body, "")
	for k, v := range c.headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func intSessOwnTodoServer(t *testing.T) (*Server, *intSessPane) {
	t.Helper()
	p := &intSessPane{s: session.Session{ID: "pane-4", Backend: session.BackendTmux, Assistant: session.AssistantClaude,
		ConversationID: "10000000-0000-4000-8000-000000000004", State: session.StateWorking}}
	s := intSessPaneServer(t, p)
	return s, p
}

func intSessTaskRow(ctx context.Context, s *Server, r orchestrator.Record) contract.BrokerTask {
	module := orchestratorhttp.New(orchestratorhttp.Runtime{Broker: s.broker, Store: s.store, StateDir: s.cfg.Dir})
	return module.TaskRow(ctx, r)
}

func intSessWire(t *testing.T, value any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var row map[string]any
	if err := json.Unmarshal(raw, &row); err != nil {
		t.Fatal(err)
	}
	return row
}

func intSessWorkModule(s *Server, settled func(context.Context, projectassistant.WorkLink, bool) bool) *workv2.Service {
	module := workv2.New(s.cfg.Dir)
	rt := s.WorkRuntime()
	if settled != nil {
		rt.Close.ReviewSettled = settled
	}
	module.BindRuntime(rt)
	s.ext.work = module.TransportHooks()
	return module
}

func intSessReviewSettled(_ context.Context, _ projectassistant.WorkLink, _ bool) bool { return true }

func intSessWorkBoard(s *Server) *app.WorkBoard { return app.NewWorkBoard(&s.store.Work.Board) }

func intSessSetExecutionMachine(t *testing.T, s *Server, machine string) {
	t.Helper()
	httptransport.SetCloudLine(s.cfg.Dir, intSessMachineLine(machine))
	t.Cleanup(func() { httptransport.SetCloudLine(s.cfg.Dir, nil) })
}

type intSessMachineLine string

func (line intSessMachineLine) Status() cloudtransport.Status {
	return cloudtransport.Status{MachineID: string(line)}
}

func intSessBindSessions(s *Server, change func(*daemonports.SessionRuntime)) {
	svc := s.ext.sessions.(*sessions.Service)
	rt := SessionRuntimeFor(s)
	change(&rt)
	svc.BindRuntime(rt)
}

func intSessRow(t *testing.T, s *Server, item session.Session) daemonports.SessionRowWire {
	t.Helper()
	rows := s.sessionsPayloadFrom(t.Context(), session.Inventory{Sessions: []session.Session{item}, Complete: true}).Sessions
	if len(rows) != 1 {
		t.Fatalf("Session list has %d rows for %s", len(rows), item.ID)
	}
	return rows[0]
}

func intSessSettingsCall(t *testing.T, s *Server, method, contentType, body string) (*httptest.ResponseRecorder, contract.SettingsSnapshot, contract.Refusal) {
	t.Helper()
	req := intSessRequest(method, "/v1/settings", body, "")
	req.Header.Set("Content-Type", contentType)
	rec := httptest.NewRecorder()
	s.intSessReadRoute(rec, req)
	var snap contract.SettingsSnapshot
	var refusal contract.Refusal
	_ = json.Unmarshal(rec.Body.Bytes(), &snap)
	refusal.Error = intSessCodeOf(t, rec)
	return rec, snap, refusal
}

type intSessProcessFunc func(context.Context) (session.Inventory, error)

func (f intSessProcessFunc) Scan(ctx context.Context) (session.Inventory, error) { return f(ctx) }

var intSessSweepsByServer sync.Map

func (s *Server) intSessSweeps() *workv2.Service {
	if v, ok := intSessSweepsByServer.Load(s); ok {
		return v.(*workv2.Service)
	}
	return intSessSetWorkSweep(s, intSessReviewSettled)
}

func intSessSetWorkSweep(s *Server, review func(context.Context, projectassistant.WorkLink, bool) bool) *workv2.Service {
	module := intSessWorkModule(s, review)
	intSessSweepsByServer.Store(s, module)
	return module
}

func intSessResetSweeps(s *Server) {
	intSessSweepsByServer.Delete(s)
}

func intSessTranscriptPage(t *testing.T, s *Server, id string) contract.TranscriptPage {
	t.Helper()
	req := intSessRequest(http.MethodGet, "/v1/transcript?session="+url.QueryEscape(id)+"&limit=10", "", "")
	rec := httptest.NewRecorder()
	s.intSessReadRoute(rec, req)
	var page contract.TranscriptPage
	if err := json.Unmarshal(rec.Body.Bytes(), &page); rec.Code != http.StatusOK || err != nil {
		t.Fatalf("transcript: %d %s (%v)", rec.Code, rec.Body, err)
	}
	return page
}

func intSessSetOwnedHost(s *Server, assistant session.Assistant, host *antigravitysession.Host) {
	ag := s.ext.antigravity.(*antigravity.Service)
	if !ag.CompareAndSwapOwnedHost(assistant, ag.OwnedHost(assistant), host) {
		panic("owned fixture host changed")
	}
}

func intSessStartFixture(t *testing.T) (*Server, session.Session) {
	t.Helper()
	t.Setenv("CLW_INT_SESS_PEER", "yes")
	s := intSessNew(t)
	ag := s.ext.antigravity.(*antigravity.Service)
	s.intSessConfigureInventory(app.Inventory{Terminals: []ports.TerminalHost{ag.Terminal()}})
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
	raw, _ := json.Marshal(map[string]any{"executable": exe, "accountDir": dir, "args": []string{"-test.run=^TestIntSessOwnedPeer$"}})
	if err := os.WriteFile(filepath.Join(s.cfg.Dir, "antigravity-acp-pilot.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	stop, err := ag.StartAntigravitySessions(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	row, err := ag.OwnedHost(session.AssistantAntigravity).Open(t.Context(), ports.OpenRequest{Cwd: dir})
	if err != nil {
		t.Fatal(err)
	}
	return s, row
}

// TestIntSessOwnedPeer supplies a local ACP subprocess for owned Session tests.
func TestIntSessOwnedPeer(t *testing.T) {
	if os.Getenv("CLW_INT_SESS_PEER") != "yes" {
		t.Skip("ACP subprocess fixture")
	}
	scanner := bufio.NewScanner(os.Stdin)
	out := json.NewEncoder(os.Stdout)
	for scanner.Scan() {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
			t.Fatal(err)
		}
		if len(req.ID) == 0 {
			continue
		}
		config := []map[string]any{{"id": "mode", "type": "select", "currentValue": "yolo",
			"options": []map[string]string{{"value": "default"}, {"value": "auto_edit"}, {"value": "yolo"}}}}
		var result any = map[string]any{}
		switch req.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": 1, "agentInfo": map[string]string{"name": "antigravity-acp", "version": "1.4.1"}}
		case "session/new":
			result = map[string]any{"sessionId": "synthetic-http-native", "configOptions": config}
		}
		if err := out.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result}); err != nil {
			t.Fatal(err)
		}
	}
	os.Exit(0)
}

func (s *Server) intSessConfigureInventory(inv app.Inventory) {
	s.ConfigureInventory(inv)
	s.lifecycle.(*sessionlifecycle.Service).BindRuntime(s.SessionLifecycleRuntime())
}

func intSessProjectHome(t *testing.T) string {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if strings.HasPrefix(base, "/tmp/") || strings.HasPrefix(base, "/private/tmp/") {
		t.Skip("the Project picker excludes /tmp")
	}
	scratch := filepath.Join(base, "scratch")
	if err := os.Mkdir(scratch, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", scratch)
	return base
}
