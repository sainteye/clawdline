package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/sessions"
	"github.com/sainteye/clawdline/internal/domain/session"
)

type intOrchPane struct {
	ports.TerminalHost
	item    session.Session
	mu      sync.Mutex
	screen  string
	actions []string
	keyErr  error
	onKey   func([]byte)
	asked   atomic.Int32
	delay   time.Duration
}

func (p *intOrchPane) Name() string { return string(p.item.Backend) }

func (p *intOrchPane) Inventory(ctx context.Context) (session.Inventory, error) {
	p.asked.Add(1)
	if p.delay > 0 {
		select {
		case <-time.After(p.delay):
		case <-ctx.Done():
		}
	}
	return session.Inventory{Complete: true, Provenance: p.Name(), Sessions: []session.Session{p.item}}, nil
}

func (p *intOrchPane) Open(context.Context, ports.OpenRequest) (session.Session, error) {
	return session.Session{}, errors.New("unexpected terminal open")
}

func (p *intOrchPane) Send(_ context.Context, _ session.Session, text string) error {
	p.intOrchRecord("send:" + text)
	return nil
}

func (p *intOrchPane) Close(context.Context, session.Session) error {
	p.intOrchRecord("close")
	return nil
}

func (p *intOrchPane) Interrupt(context.Context, session.Session) error {
	p.intOrchRecord("interrupt")
	return nil
}

func (p *intOrchPane) Capture(context.Context, session.Session) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.screen, p.screen != ""
}

func (p *intOrchPane) Screen(ctx context.Context, item session.Session, _ int) (string, bool) {
	return p.Capture(ctx, item)
}

func (p *intOrchPane) Keystroke(_ context.Context, _ session.Session, key []byte) error {
	if p.keyErr != nil {
		return p.keyErr
	}
	p.intOrchRecord("key:" + string(key))
	if p.onKey != nil {
		p.onKey(key)
	}
	return nil
}

func (p *intOrchPane) intOrchShow(screen string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.screen = screen
}

func (p *intOrchPane) intOrchRecord(action string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.actions = append(p.actions, action)
}

func (p *intOrchPane) intOrchRecorded() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.actions...)
}

func intOrchPaneServer(t *testing.T, panes ...*intOrchPane) *Server {
	t.Helper()
	s := intOrchServer(t)
	hosts := make([]ports.TerminalHost, len(panes))
	for i, pane := range panes {
		hosts[i] = pane
	}
	s.ConfigureInventory(app.Inventory{Terminals: hosts, Screen: panes[0]})
	s.sessionService().(*sessions.Service).BindRuntime(SessionRuntimeFor(s))
	return s
}

func intOrchSessionAction(t *testing.T, s *Server, terminal, action, key, body string) *httptest.ResponseRecorder {
	t.Helper()
	local, _ := intOrchTokens(t, s)
	return intOrchServe(s.Handler(), intOrchRequest(http.MethodPost, "/v1/sessions/"+url.PathEscape(terminal)+"/"+action, body, local, "", key))
}

func intOrchSessionRow(t *testing.T, s *Server, terminal string) contract.SessionRow {
	t.Helper()
	local, _ := intOrchTokens(t, s)
	rec := intOrchServe(s.Handler(), intOrchRequest(http.MethodGet, "/v1/sessions", "", local, "", ""))
	var payload struct{ Sessions []contract.SessionRow }
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("sessions HTTP %d: %s (%v)", rec.Code, rec.Body, err)
	}
	for _, row := range payload.Sessions {
		if row.ID == terminal {
			return row
		}
	}
	t.Fatalf("missing terminal %s in %s", terminal, strings.TrimSpace(rec.Body.String()))
	return contract.SessionRow{}
}
