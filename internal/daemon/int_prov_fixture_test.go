package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/daemon/sessionfeatures"
	"github.com/sainteye/clawdline/internal/daemon/sessions"
	"github.com/sainteye/clawdline/internal/domain/auth"
	"github.com/sainteye/clawdline/internal/domain/session"
	cloudtransport "github.com/sainteye/clawdline/internal/transport/cloud"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

const intProvMachineHeader = "X-Clawdline-Orchestrator"
const intProvSessionCookie = "clawdline-next"

func intProvNew(t *testing.T, cfg config.Config) *Server {
	t.Helper()
	t.Setenv("CLAWDLINE_ISOLATED", "1")
	t.Setenv("CLAWDLINE_NEXT_DIR", t.TempDir())
	if cfg.Dir == "" {
		cfg.Dir = t.TempDir()
	}
	if cfg.Host == "" {
		cfg.Host = "127.0.0.1"
	}
	if cfg.Port == 0 {
		cfg.Port = 7757
	}
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = s.StopProjectAssistants(context.Background())
		_ = s.StopCodeGraph(context.Background())
		_ = s.CloseTaskResources()
		_ = s.Close()
		_ = s.store.Close()
	})
	intProvConfigureInventory(s, app.Inventory{})
	return s
}

func intProvConfigureInventory(s *Server, inv app.Inventory) {
	if inv.Identity == nil {
		inv.Identity = transcript.NewHost()
	}
	s.ConfigureInventory(inv)
	s.sessionService().(*sessions.Service).BindRuntime(SessionRuntimeFor(s))
}

func intProvServe(t *testing.T, s *Server, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	r.Host = fmt.Sprintf("127.0.0.1:%d", s.cfg.Port)
	if r.Header.Get("Authorization") == "" && r.Header.Get(intProvMachineHeader) == "" {
		local, _, err := s.CloudCredentials()
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Authorization", "Bearer "+local)
	}
	s.Handler().ServeHTTP(w, r)
}

func intProvMachineRequest(t *testing.T, s *Server, r *http.Request) {
	t.Helper()
	_, machine, err := s.CloudCredentials()
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set(intProvMachineHeader, machine)
}

func intProvDevice(t *testing.T, s *Server, caps auth.Caps) string {
	t.Helper()
	g := httptransport.GateForConfig(s.cfg, httptransport.GateOptions{})
	_, token, err := g.Authority().AddDeviceWithPermission("fixture", !caps.Has(auth.Send))
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func intProvPlaceRequest(t *testing.T, s *Server, w http.ResponseWriter, r *http.Request, place, verb, value, persona string) {
	t.Helper()
	path := "/v1/places/" + url.PathEscape(place) + "/" + verb
	if value != "" {
		path += "/" + url.PathEscape(value)
	}
	if persona != "" {
		path += "/as/" + url.PathEscape(persona)
	}
	r.URL.Path, r.URL.RawPath = path, ""
	if r.Method == http.MethodPost {
		r.Header.Set("Idempotency-Key", httptransport.RequestID())
	}
	intProvServe(t, s, w, r)
}

func intProvSessionInfo(t *testing.T, s *Server, w http.ResponseWriter, r *http.Request, id string) {
	t.Helper()
	r.URL.Path, r.URL.RawPath = "/v1/sessions/"+id+"/info", ""
	intProvServe(t, s, w, r)
}

func intProvSetFixtureProjectPlaces(t *testing.T, paths ...string) {
	t.Helper()
	data, err := json.Marshal(paths)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "places.json")
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(projects.FixtureEnv, file)
}

func intProvMountSessionFeatures(t *testing.T, s *Server, opts sessionfeatures.Options) *sessionfeatures.Service {
	t.Helper()
	opts.StateDir = s.cfg.Dir
	features := sessionfeatures.New(opts)
	features.BindRuntime(SessionFeaturesRuntimeFor(s))
	s.ext.sessionFeatures = features.Hooks()
	s.sessionService().(*sessions.Service).BindRuntime(SessionRuntimeFor(s))
	return features
}

func intProvSnapshotRow(t *testing.T, s *Server, item session.Session) daemonports.SessionRowWire {
	t.Helper()
	inv := session.Inventory{Complete: true, Sessions: []session.Session{item}}
	rows := s.sessionsPayloadFrom(t.Context(), inv).Sessions
	if len(rows) != 1 {
		t.Fatalf("fixture Session did not reach the list: %+v", rows)
	}
	return rows[0]
}

func intProvAct(t *testing.T, s *Server, verb, id, key, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/v1/sessions/"+url.PathEscape(id)+"/"+verb, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	rec := httptest.NewRecorder()
	intProvServe(t, s, rec, req)
	return rec
}

func intProvPinned(method, target, generation string) *http.Request {
	req := httptest.NewRequest(method, target, nil)
	req.Header.Set("X-Clawdline-Target-Machine", "mac_a")
	req.Header.Set("X-Clawdline-Execution-Generation", generation)
	return req
}

type intProvCloudLine struct{ machine string }

func (l intProvCloudLine) Status() cloudtransport.Status {
	return cloudtransport.Status{MachineID: l.machine}
}

type intProvPane struct {
	mu     sync.Mutex
	s      session.Session
	screen string
	acts   []string
	onKey  func(*intProvPane, []byte)
}

func (p *intProvPane) Name() string { return "tmux" }

func (p *intProvPane) Inventory(context.Context) (session.Inventory, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return session.Inventory{Provenance: "tmux", Complete: true, Sessions: []session.Session{p.s}}, nil
}

func (p *intProvPane) Open(context.Context, ports.OpenRequest) (session.Session, error) {
	return session.Session{}, errors.New("fixture cannot open another pane")
}

func (p *intProvPane) Send(_ context.Context, _ session.Session, text string) error {
	p.intProvRecord("send:" + text)
	return nil
}

func (p *intProvPane) Interrupt(context.Context, session.Session) error {
	p.intProvRecord("interrupt")
	return nil
}

func (p *intProvPane) Close(context.Context, session.Session) error {
	p.intProvRecord("close")
	return nil
}

func (p *intProvPane) Type(context.Context, session.Session, string) error { return nil }
func (p *intProvPane) Reveal(context.Context, session.Session, bool) error { return nil }

func (p *intProvPane) Screen(ctx context.Context, item session.Session, _ int) (string, bool) {
	return p.Capture(ctx, item)
}

func (p *intProvPane) Capture(context.Context, session.Session) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.screen, p.screen != ""
}

func (p *intProvPane) Keystroke(_ context.Context, _ session.Session, key []byte) error {
	p.intProvRecord("key:" + string(key))
	if p.onKey != nil {
		p.onKey(p, key)
	}
	return nil
}

func (p *intProvPane) intProvRecord(action string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.acts = append(p.acts, action)
}

func (p *intProvPane) intProvShow(screen string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.screen = screen
}

func (p *intProvPane) intProvDone() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.acts...)
}

func intProvWaitingPane(id, screen string) *intProvPane {
	return &intProvPane{s: session.Session{
		ID: id, Backend: session.BackendTmux, Assistant: session.AssistantClaude, State: session.StateWaiting,
		ConversationID: "00000000-0000-4000-8000-000000000004",
	}, screen: screen}
}

func intProvPaneServer(t *testing.T, p *intProvPane) *Server {
	t.Helper()
	s := intProvNew(t, config.Config{})
	intProvConfigureInventory(s, app.Inventory{Terminals: []ports.TerminalHost{p}, Screen: p})
	return s
}

type intProvCall struct {
	method, path, body string
	headers            map[string]string
}

func (c intProvCall) intProvDo(h http.Handler) *httptest.ResponseRecorder {
	method := c.method
	if method == "" {
		method = http.MethodPost
	}
	req := httptest.NewRequest(method, "http://127.0.0.1:7757"+c.path, strings.NewReader(c.body))
	for k, v := range c.headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func intProvTranscriptPage(t *testing.T, s *Server, id string, limit int) contract.TranscriptPage {
	t.Helper()
	return intProvTranscriptPageBefore(t, s, id, limit, 0)
}

func intProvTranscriptPageBefore(t *testing.T, s *Server, id string, limit int, before int64, revision ...string) contract.TranscriptPage {
	t.Helper()
	return intProvTranscriptPageBeforeProjection(t, s, id, limit, before, false, false, revision...)
}

func intProvTranscriptPageBeforeProjection(t *testing.T, s *Server, id string, limit int, before int64, compact, lazy bool, revision ...string) contract.TranscriptPage {
	t.Helper()
	q := url.Values{"session": {id}, "limit": {strconv.Itoa(limit)}}
	if before > 0 {
		q.Set("before", strconv.FormatInt(before, 10))
	}
	if compact {
		q.Set("view", "tools-v1")
	}
	if lazy {
		q.Set("view", "tools-v2")
	}
	if len(revision) > 0 {
		q.Set("revision", revision[0])
	}
	s.freshReading(t.Context())
	rec := httptest.NewRecorder()
	intProvServe(t, s, rec, httptest.NewRequest(http.MethodGet, "/v1/transcript?"+q.Encode(), nil))
	var page contract.TranscriptPage
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &page) != nil {
		page.Note = strings.TrimSpace(rec.Body.String())
	}
	return page
}

func intProvPrompt(command string, caret int) string {
	row := func(n int, label string) string {
		mark := "  "
		if n == caret {
			mark = "❯ "
		}
		return fmt.Sprintf("│ %s%d. %-40s│\n", mark, n, label)
	}
	return "✻ Working…\n\n" +
		"╭──────────────────────────────────────────────╮\n" +
		"│ Bash command                                 │\n" +
		"│                                              │\n" +
		"│   " + fmt.Sprintf("%-43s", command) + "│\n" +
		"│                                              │\n" +
		"│ Do you want to proceed?                      │\n" +
		row(1, "Yes") +
		row(2, "Yes, and don't ask again for rm") +
		row(3, "No, and tell Claude what to do (esc)") +
		"╰──────────────────────────────────────────────╯\n"
}

func intProvFingerprintOf(t *testing.T, screen string) string {
	t.Helper()
	m, ok := session.ReadMenu(screen, session.AssistantClaude, true)
	if !ok {
		t.Fatalf("not a menu:\n%s", screen)
	}
	return session.MenuFingerprint(m)
}

func intProvCodeOf(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Error any `json:"error"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	switch e := body.Error.(type) {
	case string:
		return e
	case map[string]any:
		code, _ := e["code"].(string)
		return code
	}
	return ""
}
