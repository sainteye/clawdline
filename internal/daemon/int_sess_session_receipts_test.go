package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/antigravityprocess"
	"github.com/sainteye/clawdline/internal/adapters/antigravitysession"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// A session's writes — typing a message, answering its menu, closing it — are
// the ones a caller is least sure about: across Clawdline Cloud the answer can
// be lost after the Mac acted, and "try again" is then the second message. So
// a write that names an Idempotency-Key is answered once per key, as starting
// a session already was (start.go): the same key gets the first answer back
// and nothing is typed twice.

// pane is one tmux pane this daemon can type at, with a picker on it.
type intSessPane struct {
	mu         sync.Mutex
	s          session.Session
	screen     string
	acts       []string
	failKey    bool
	onKey      func(p *intSessPane, b []byte)
	closeErr   error
	closeCalls int
}

func (p *intSessPane) Name() string { return "tmux" }
func (p *intSessPane) Inventory(ctx context.Context) (session.Inventory, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return session.Inventory{Complete: true, Provenance: "tmux", Sessions: []session.Session{p.s}}, nil
}
func (p *intSessPane) Open(ctx context.Context, req ports.OpenRequest) (session.Session, error) {
	return session.Session{}, errors.New("no")
}
func (p *intSessPane) Send(ctx context.Context, s session.Session, text string) error {
	p.intSessAct("send:" + text)
	return nil
}
func (p *intSessPane) Interrupt(ctx context.Context, s session.Session) error { return nil }
func (p *intSessPane) Close(ctx context.Context, s session.Session) error {
	p.mu.Lock()
	p.closeCalls++
	err := p.closeErr
	p.mu.Unlock()
	if err != nil {
		return err
	}
	p.intSessAct("close")
	return nil
}
func (p *intSessPane) Type(ctx context.Context, s session.Session, text string) error { return nil }
func (p *intSessPane) Reveal(ctx context.Context, s session.Session, activate bool) error {
	return nil
}
func (p *intSessPane) Screen(ctx context.Context, s session.Session, lines int) (string, bool) {
	return p.Capture(ctx, s)
}
func (p *intSessPane) Capture(ctx context.Context, s session.Session) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.screen, p.screen != ""
}
func (p *intSessPane) Keystroke(ctx context.Context, s session.Session, b []byte) error {
	if p.failKey {
		return errors.New("the pane went away mid-answer")
	}
	p.intSessAct("key:" + string(b))
	p.mu.Lock()
	hook := p.onKey
	p.mu.Unlock()
	if hook != nil {
		hook(p, b)
	}
	return nil
}
func (p *intSessPane) intSessAct(a string) {
	p.mu.Lock()
	p.acts = append(p.acts, a)
	p.mu.Unlock()
}
func (p *intSessPane) intSessShow(screen string) {
	p.mu.Lock()
	p.screen = screen
	p.mu.Unlock()
}
func (p *intSessPane) intSessDone() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.acts...)
}

// prompt is a Claude Code permission dialog for one command.
func intSessPrompt(command string, caret int) string {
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

func intSessFingerprintOf(t *testing.T, screen string) string {
	t.Helper()
	m, ok := session.ReadMenu(screen, session.AssistantClaude, true)
	if !ok {
		t.Fatalf("not a menu:\n%s", screen)
	}
	return session.MenuFingerprint(m)
}

// paneServer is a daemon with one pane on it and a real store for receipts.
func intSessPaneServer(t *testing.T, p *intSessPane) *Server {
	t.Helper()
	return intSessPaneServerWithHome(t, p, t.TempDir())
}

func intSessPaneServerWithHome(t *testing.T, p *intSessPane, home string) *Server {
	t.Helper()
	s := intSessNewWithHome(t, filepath.Join(t.TempDir(), "state"), home)
	s.intSessConfigureInventory(app.Inventory{Terminals: []ports.TerminalHost{p}, Screen: p})
	intSessBindSessions(s, func(*daemonports.SessionRuntime) {})
	return s
}

// act posts one session action as a device that may send.
func intSessAct(t *testing.T, s *Server, verb, id, key, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/v1/sessions/"+strings.ReplaceAll(id, "%", "%25")+"/"+verb,
		strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	rec := httptest.NewRecorder()
	s.intSessReadRoute(rec, req)
	return rec
}

func intSessCodeOf(t *testing.T, rec *httptest.ResponseRecorder) string {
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

func intSessWaitingPane(id, screen string) *intSessPane {
	return &intSessPane{s: session.Session{ID: id, Backend: session.BackendTmux, Assistant: session.AssistantClaude,
		State: session.StateWaiting}, screen: screen}
}

// F2: a message whose answer was lost is sent again under the same key. The
// second request is answered with the first one's answer, and the words are
// typed once.
func TestIntSessASendRetriedUnderItsKeyIsTypedOnce(t *testing.T) {
	p := intSessWaitingPane("%4", "")
	s := intSessPaneServer(t, p)
	first := intSessAct(t, s, "send", "%4", "card-1", `{"text":"delete the build directory"}`)
	again := intSessAct(t, s, "send", "%4", "card-1", `{"text":"delete the build directory"}`)
	if first.Code != 200 || again.Code != 200 {
		t.Fatalf("answers %d %s / %d %s", first.Code, first.Body, again.Code, again.Body)
	}
	if got := p.intSessDone(); len(got) != 1 {
		t.Fatalf("typed %q; the retry typed the words a second time", got)
	}
	if again.Header().Get("Idempotent-Replayed") != "true" || again.Body.String() != first.Body.String() {
		t.Fatalf("the retry was not answered with the first answer: %q vs %q", again.Body, first.Body)
	}
	// Another key is another message.
	if other := intSessAct(t, s, "send", "%4", "card-2", `{"text":"delete the build directory"}`); other.Code != 200 {
		t.Fatalf("a new key: %d %s", other.Code, other.Body)
	}
	if got := p.intSessDone(); len(got) != 2 {
		t.Fatalf("typed %q after a second card", got)
	}
}

// The key names one request. The same key with other words is not a retry,
// and is refused rather than answered with the first message's answer.
func TestIntSessAKeyReusedForOtherWordsIsRefused(t *testing.T) {
	p := intSessWaitingPane("%4", "")
	s := intSessPaneServer(t, p)
	intSessAct(t, s, "send", "%4", "card-1", `{"text":"yes"}`)
	rec := intSessAct(t, s, "send", "%4", "card-1", `{"text":"no"}`)
	if rec.Code != http.StatusConflict || intSessCodeOf(t, rec) != "idempotency_key_reused" {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if got := p.intSessDone(); len(got) != 1 {
		t.Fatalf("typed %q", got)
	}
}

// A refusal decided before anything was typed is not filed: it is about that
// moment, and the retry under the same key is carried out. Filing it would
// make one busy terminal refuse the card for a day.
func TestIntSessARefusalBeforeTypingIsNotFiled(t *testing.T) {
	p := intSessWaitingPane("%4", "")
	s := intSessPaneServer(t, p)
	if rec := intSessAct(t, s, "send", "%9", "card-1", `{"text":"hello"}`); rec.Code != http.StatusNotFound {
		t.Fatalf("a missing session: %d %s", rec.Code, rec.Body)
	}
	// The same card, the session found this time (the id was the only thing
	// that differed, so the digest does too: a new request under that key).
	p2 := intSessWaitingPane("%9", "")
	s.intSessConfigureInventory(app.Inventory{Terminals: []ports.TerminalHost{p2}, Screen: p2})
	if rec := intSessAct(t, s, "send", "%9", "card-1", `{"text":"hello"}`); rec.Code != 200 {
		t.Fatalf("the retry after a refusal was not carried out: %d %s", rec.Code, rec.Body)
	}
	if got := p2.intSessDone(); len(got) != 1 {
		t.Fatalf("typed %q", got)
	}
}

// A terminal that failed part-way may have taken some of the bytes. That
// answer is filed: a retry is told what happened the first time, and is not
// a second go at a half-typed message.
func TestIntSessAFailureThatMayHaveTypedIsFiled(t *testing.T) {
	p := intSessWaitingPane("%4", intSessPrompt("rm -rf build", 1))
	p.failKey = true
	s := intSessPaneServer(t, p)
	first := intSessAct(t, s, "key", "%4", "press-1", `{"key":"1"}`)
	if first.Code != http.StatusBadGateway || intSessCodeOf(t, first) != "terminal_io_failed" {
		t.Fatalf("%d %s", first.Code, first.Body)
	}
	p.failKey = false
	again := intSessAct(t, s, "key", "%4", "press-1", `{"key":"1"}`)
	if again.Header().Get("Idempotent-Replayed") != "true" || intSessCodeOf(t, again) != "terminal_io_failed" {
		t.Fatalf("the retry was carried out again: %d %s", again.Code, again.Body)
	}
	if got := p.intSessDone(); len(got) != 0 {
		t.Fatalf("typed %q", got)
	}
}

// A menu answer retried under its key is pressed once: the second press would
// be a stray digit in whatever question came next.
func TestIntSessAnAnswerRetriedUnderItsKeyIsPressedOnce(t *testing.T) {
	p := intSessWaitingPane("%4", intSessPrompt("rm -rf build", 1))
	p.onKey = func(p *intSessPane, b []byte) {
		if string(b) == "\r" {
			p.intSessShow(intSessPrompt("rm -rf /", 1))
		}
	}
	s := intSessPaneServer(t, p)
	expect := intSessFingerprintOf(t, intSessPrompt("rm -rf build", 1))
	body := `{"key":"1","expect":"` + expect + `"}`
	if rec := intSessAct(t, s, "key", "%4", "press-1", body); rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	again := intSessAct(t, s, "key", "%4", "press-1", body)
	if again.Code != 200 || again.Header().Get("Idempotent-Replayed") != "true" {
		t.Fatalf("%d %s", again.Code, again.Body)
	}
	if got := p.intSessDone(); len(got) != 2 || got[0] != "key:1" || got[1] != "key:\r" {
		t.Fatalf("pressed %q", got)
	}
}

// F1 over this route: the answer names the question it was chosen for, and a
// screen now asking about another command gets nothing typed at it.
func TestIntSessTheKeyRouteRefusesAnAnswerForAnotherQuestion(t *testing.T) {
	p := intSessWaitingPane("%4", intSessPrompt("rm -rf /", 1))
	s := intSessPaneServer(t, p)
	body := `{"key":"1","expect":"` + intSessFingerprintOf(t, intSessPrompt("rm -rf build", 1)) + `"}`
	rec := intSessAct(t, s, "key", "%4", "press-1", body)
	if rec.Code != http.StatusConflict || intSessCodeOf(t, rec) != "menu_moved" {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if got := p.intSessDone(); len(got) != 0 {
		t.Fatalf("typed %q at another question", got)
	}
	// Refused before typing, so not filed: a press of the same key once the
	// question is back is carried out.
	p.intSessShow(intSessPrompt("rm -rf build", 1))
	if rec := intSessAct(t, s, "key", "%4", "press-1", body); rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if bad := intSessAct(t, s, "key", "%4", "", `{"key":"1","expect":"zz"}`); bad.Code != http.StatusBadRequest {
		t.Fatalf("a malformed expectation: %d %s", bad.Code, bad.Body)
	}
}

// A close retried under its key closes once.
func TestIntSessACloseRetriedUnderItsKeyClosesOnce(t *testing.T) {
	p := intSessWaitingPane("%4", "")
	p.s.State = session.StateIdle
	p.s.TTY = "ttys004"
	p.s.PID = os.Getpid()
	p.s.ConversationID = "00000000-0000-4000-8000-000000000004"
	s := intSessPaneServer(t, p)
	first := intSessAct(t, s, "close", "%4", "end-1", `{"force":false}`)
	again := intSessAct(t, s, "close", "%4", "end-1", `{"force":false}`)
	if first.Code != 200 || again.Code != 200 || again.Header().Get("Idempotent-Replayed") != "true" {
		t.Fatalf("%d %s / %d %s", first.Code, first.Body, again.Code, again.Body)
	}
	if got := p.intSessDone(); len(got) != 1 || got[0] != "close" {
		t.Fatalf("acts %q", got)
	}
}

func TestIntSessACloseBusyBeforeWriteCanRetryItsKeyButAnUncertainCloseCannot(t *testing.T) {
	for _, tc := range []struct {
		name     string
		delivery antigravityprocess.Delivery
		status   int
		calls    int
	}{
		{"not written", antigravityprocess.NotWritten, http.StatusTooManyRequests, 2},
		{"uncertain", antigravityprocess.Uncertain, http.StatusInternalServerError, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := intSessWaitingPane("%4", "")
			p.s.State = session.StateIdle
			p.s.TTY, p.s.PID = "ttys004", os.Getpid()
			p.s.ConversationID = "00000000-0000-4000-8000-000000000004"
			p.closeErr = &antigravitysession.Error{Code: "busy", Delivery: tc.delivery}
			s := intSessPaneServer(t, p)
			first := intSessAct(t, s, "close", "%4", "end-busy", `{"force":false}`)
			if first.Code != tc.status {
				t.Fatalf("first: %d %s", first.Code, first.Body)
			}
			p.mu.Lock()
			p.closeErr = nil
			p.mu.Unlock()
			again := intSessAct(t, s, "close", "%4", "end-busy", `{"force":false}`)
			want := tc.status
			if tc.calls == 2 {
				want = http.StatusOK
			}
			if again.Code != want {
				t.Fatalf("retry: %d %s", again.Code, again.Body)
			}
			replay := intSessAct(t, s, "close", "%4", "end-busy", `{"force":false}`)
			if replay.Code != want || replay.Header().Get("Idempotent-Replayed") != "true" {
				t.Fatalf("replay: %d %s", replay.Code, replay.Body)
			}
			p.mu.Lock()
			calls := p.closeCalls
			p.mu.Unlock()
			if calls != tc.calls {
				t.Fatalf("close attempts %d, want %d", calls, tc.calls)
			}
			if got := len(p.intSessDone()); got != tc.calls-1 {
				t.Fatalf("successful closes %d", got)
			}
		})
	}
}

// Without a key, a write is what it always was: carried out every time it is
// asked. Old pages send none.
func TestIntSessAWriteWithoutAKeyIsCarriedOutEachTime(t *testing.T) {
	p := intSessWaitingPane("%4", "")
	s := intSessPaneServer(t, p)
	intSessAct(t, s, "send", "%4", "", `{"text":"again"}`)
	intSessAct(t, s, "send", "%4", "", `{"text":"again"}`)
	if got := p.intSessDone(); len(got) != 2 {
		t.Fatalf("typed %q", got)
	}
}
