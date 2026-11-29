package http

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func agentCloseCode(t *testing.T, s *Server, method, path, body string) (int, string, []byte) {
	t.Helper()
	rec := httptest.NewRecorder()
	s.workV2Route(rec, agentWorkV2Request(method, path, body, ""))
	var refusal struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &refusal)
	return rec.Code, refusal.Error, rec.Body.Bytes()
}

func TestAnAgentCannotForceAClose(t *testing.T) {
	s, _ := ownTodoServer(t)
	status, code, _ := agentCloseCode(t, s, http.MethodPost, "/v1/work/v2/agent/sessions/pane-4/close",
		`{"session_id":"10000000-0000-4000-8000-000000000004","force":true}`)
	if status != http.StatusUnprocessableEntity || code != "force_refused" {
		t.Fatalf("force: %d %s", status, code)
	}
}

// Another agent reads a Session's closeability as "agent" and may close it
// only with that exact reading; a working, unproven Session stays open.
func TestAnotherAgentClosesOnlyWhatItsAuditRead(t *testing.T) {
	s, _ := ownTodoServer(t)
	status, _, body := agentCloseCode(t, s, http.MethodGet,
		"/v1/work/v2/agent/sessions/pane-4/closeability?session_id=20000000-0000-4000-8000-000000000009", "")
	var audit agentCloseAudit
	if status != http.StatusOK || json.Unmarshal(body, &audit) != nil || audit.Authority != "agent" || audit.State == "safe" {
		t.Fatalf("another Session's audit: %d %s", status, body)
	}
	status, code, _ := agentCloseCode(t, s, http.MethodPost, "/v1/work/v2/agent/sessions/pane-4/close",
		`{"session_id":"20000000-0000-4000-8000-000000000009"}`)
	if status != http.StatusConflict || (code != "close_not_proven" && code != "closeability_unknown") {
		t.Fatalf("close without the read version: %d %s", status, code)
	}
	request, _ := json.Marshal(agentCloseRequest{SessionID: "20000000-0000-4000-8000-000000000009", ExpectedCloseabilityVersion: audit.Version})
	status, code, _ = agentCloseCode(t, s, http.MethodPost, "/v1/work/v2/agent/sessions/pane-4/close", string(request))
	if status != http.StatusConflict || (code != "close_blocked" && code != "closeability_unknown") {
		t.Fatalf("close of a working Session: %d %s", status, code)
	}
}

func TestAnAgentCloseOfAGoneSessionSaysSo(t *testing.T) {
	s, _ := ownTodoServer(t)
	status, code, _ := agentCloseCode(t, s, http.MethodPost, "/v1/work/v2/agent/sessions/pane-99/close",
		`{"session_id":"10000000-0000-4000-8000-000000000004"}`)
	if status != http.StatusNotFound || code != "session_not_found" {
		t.Fatalf("gone: %d %s", status, code)
	}
}

func TestAnAgentReadsItsOwnCloseability(t *testing.T) {
	s, _ := ownTodoServer(t)
	status, _, body := agentCloseCode(t, s, http.MethodGet,
		"/v1/work/v2/agent/sessions/pane-4/closeability?session_id=10000000-0000-4000-8000-000000000004", "")
	if status != http.StatusOK {
		t.Fatalf("own closeability: %d %s", status, body)
	}
	var audit agentCloseAudit
	if err := json.Unmarshal(body, &audit); err != nil || audit.Authority != "self" || audit.State == "" {
		t.Fatalf("audit: %s", body)
	}
}

func TestAnAgentsCloseStateNeverReadsSafeOverWhatItAdded(t *testing.T) {
	safe := contract.CloseabilityStateSafe
	if got := agentCloseState(safe, nil); got != safe {
		t.Fatalf("nothing owed: %s", got)
	}
	owed := []contract.CloseReason{{Code: "completion_unacknowledged", Kind: "obligation"}}
	if got := agentCloseState(safe, owed); got != contract.CloseabilityStateBlocked {
		t.Fatalf("unacknowledged completion: %s", got)
	}
	unread := []contract.CloseReason{{Code: "completion_notices_unreadable", Kind: "evidence"}}
	if got := agentCloseState(safe, unread); got != contract.CloseabilityStateUnknown {
		t.Fatalf("unreadable ledger: %s", got)
	}
}

func ownCloseAudit(t *testing.T, s *Server) agentCloseAudit {
	t.Helper()
	status, _, body := agentCloseCode(t, s, http.MethodGet,
		"/v1/work/v2/agent/sessions/pane-4/closeability?session_id=10000000-0000-4000-8000-000000000004", "")
	if status != http.StatusOK {
		t.Fatalf("closeability: %d %s", status, body)
	}
	var audit agentCloseAudit
	if err := json.Unmarshal(body, &audit); err != nil {
		t.Fatal(err)
	}
	return audit
}

func hasCloseReason(audit agentCloseAudit, code, subject string) bool {
	for _, r := range audit.Reasons {
		if r.Code == code && r.SubjectID == subject {
			return true
		}
	}
	return false
}

// A running child, then its unacknowledged completion, each keeps its root
// from closing itself; neither is on the Session list's own projection.
func TestAnAgentCloseWaitsForItsChildrenAndTheirNotices(t *testing.T) {
	s, p := ownTodoServer(t)
	ctx := context.Background()
	const id = "c6f30000-0000-4000-8000-0000000000c1"
	r := orchestrator.Record{Protocol: orchestrator.Protocol, ID: id, Kind: "custom", Assistant: "claude",
		Title: "a child", ProjectDir: "/p", State: orchestrator.StateBriefed, CreatedAt: time.Now(),
		Root: &orchestrator.RootRef{SessionID: p.s.ConversationID, Assistant: "claude"}}
	body, _ := json.Marshal(r)
	if _, err := s.store.CreateBrokerTask(ctx, store.BrokerRow{ID: id, Project: "/p", Assistant: "claude",
		State: string(r.State), CreatedAt: r.CreatedAt, SecretHash: orchestrator.HashSecret("s"),
		Record: body}, nil); err != nil {
		t.Fatal(err)
	}
	audit := ownCloseAudit(t, s)
	if !hasCloseReason(audit, "child_task_running", id) || audit.State == string(contract.CloseabilityStateSafe) {
		t.Fatalf("a running child does not block: %+v", audit)
	}
	status, code, _ := agentCloseCode(t, s, http.MethodPost, "/v1/work/v2/agent/sessions/pane-4/close",
		`{"session_id":"10000000-0000-4000-8000-000000000004"}`)
	if status != http.StatusConflict || code == "" {
		t.Fatalf("a close past a running child: %d %s", status, code)
	}

	done, err := s.broker.Settle(ctx, id, orchestrator.StateSuccess, "done", &taskdir.Result{Status: "success", Summary: "done"})
	if err != nil || done.Notice == nil {
		t.Fatalf("settle: %v", err)
	}
	audit = ownCloseAudit(t, s)
	if hasCloseReason(audit, "child_task_running", id) || !hasCloseReason(audit, "completion_unacknowledged", id) ||
		audit.State == string(contract.CloseabilityStateSafe) {
		t.Fatalf("an unacknowledged completion does not block: %+v", audit)
	}
	if _, err := s.broker.Acknowledge(ctx, id, done.Notice.ID); err != nil {
		t.Fatal(err)
	}
	if audit = ownCloseAudit(t, s); hasCloseReason(audit, "completion_unacknowledged", id) {
		t.Fatalf("an acknowledged completion still blocks: %+v", audit)
	}
}

// A ledger row that cannot be decoded may be a child of this Session, so the
// close reads unknown and refuses rather than closing on a list it never saw.
func TestAnAgentCloseWithUnreadableChildrenIsUnknown(t *testing.T) {
	s, _ := ownTodoServer(t)
	const id = "c6f30000-0000-4000-8000-0000000000c2"
	if _, err := s.store.CreateBrokerTask(context.Background(), store.BrokerRow{ID: id, Project: "/p",
		Assistant: "claude", State: "briefed", CreatedAt: time.Now(), SecretHash: orchestrator.HashSecret("s"),
		Record: []byte(`{"not a record"`)}, nil); err != nil {
		t.Fatal(err)
	}
	audit := ownCloseAudit(t, s)
	if audit.State != string(contract.CloseabilityStateUnknown) || !hasCloseReason(audit, "child_tasks_unreadable", "") {
		t.Fatalf("unreadable children: %+v", audit)
	}
	status, code, _ := agentCloseCode(t, s, http.MethodPost, "/v1/work/v2/agent/sessions/pane-4/close",
		`{"session_id":"10000000-0000-4000-8000-000000000004"}`)
	if status != http.StatusConflict || code != "closeability_unknown" {
		t.Fatalf("a close on an unknown list: %d %s", status, code)
	}
}

// A tmux pane is named `%84`, and the command escapes it to `%2584` in the
// path. The route must read the name it was given, not its spelling: on
// 2026-10-02 a Feature Root asking about its own pane `%84` was told its
// Session was not on this machine.
func TestAnAgentClosesAPaneWhoseNameNeedsEscaping(t *testing.T) {
	s, p := ownTodoServer(t)
	p.s.ID = "%84"
	status, _, body := agentCloseCode(t, s, http.MethodGet,
		"/v1/work/v2/agent/sessions/"+url.PathEscape("%84")+"/closeability?session_id=10000000-0000-4000-8000-000000000004", "")
	if status != http.StatusOK {
		t.Fatalf("closeability of an escaped pane: %d %s", status, body)
	}
	var audit agentCloseAudit
	if err := json.Unmarshal(body, &audit); err != nil || audit.TerminalID != "%84" || audit.Authority != "self" {
		t.Fatalf("audit: %s", body)
	}
}

type peerCloseHost struct {
	*pane
	peer session.Session
}

func (h *peerCloseHost) Inventory(context.Context) (session.Inventory, error) {
	return session.Inventory{Complete: true, Sessions: []session.Session{h.s, h.peer}}, nil
}

// Any agent may close a finished Session, with no board, Epic or Lead
// relation to it: the audit decides, rechecked inside the terminal lane.
func TestAnyAgentClosesAnAuditedSafeSession(t *testing.T) {
	s, target, _ := sessionItemServer(t)
	target.s.PID = os.Getpid()
	peer := target.s
	peer.ID = "pane-5"
	peer.ConversationID = "20000000-0000-4000-8000-000000000009"
	host := &peerCloseHost{pane: target, peer: peer}
	hosts := []ports.TerminalHost{host}
	s.terminals, s.inventory.Terminals, s.inventory.Screen = hosts, hosts, host

	const base = "/v1/work/v2/agent/sessions/pane-4"
	status, code, payload := agentCloseCode(t, s, http.MethodGet, base+"/closeability?session_id="+peer.ConversationID, "")
	var current agentCloseAudit
	if status != http.StatusOK || json.Unmarshal(payload, &current) != nil || current.Authority != "agent" || current.State != "safe" {
		t.Fatalf("peer audit: %d %s %s", status, code, payload)
	}
	close := func(version string, wantStatus int, wantCode string) {
		t.Helper()
		request, err := json.Marshal(agentCloseRequest{SessionID: peer.ConversationID, ExpectedCloseabilityVersion: version})
		if err != nil {
			t.Fatal(err)
		}
		status, code, payload := agentCloseCode(t, s, http.MethodPost, base+"/close", string(request))
		if status != wantStatus || code != wantCode {
			t.Fatalf("close returned %d %s, want %d %s: %s", status, code, wantStatus, wantCode, payload)
		}
	}
	close("stale-audit", http.StatusConflict, "close_not_proven")
	target.s.State, target.screen = session.StateWorking, "✻ Working…"
	close(current.Version, http.StatusConflict, "close_blocked")
	target.s.State, target.screen = session.StateIdle, ""
	if target.closeCalls != 0 || s.closes.count() != 0 {
		t.Fatal("a refused peer close closed or scheduled a close")
	}
	close(current.Version, http.StatusOK, "")
	if target.closeCalls != 1 || s.closes.count() != 0 {
		t.Fatalf("safe peer close: close calls = %d", target.closeCalls)
	}
}

// Every refused request leaves a daemon log line with its code, so a
// permission rule can be checked afterwards, even through a wrapping writer.
func TestARefusalIsLoggedWithItsCode(t *testing.T) {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	rec := httptest.NewRecorder()
	cw := &countingWriter{ResponseWriter: rec, stats: &routeStats{}}
	writeRefusal(wrappedWriter{cw}, http.StatusConflict, "close_blocked", "This Session still has unfinished work.")
	logRefusal(httptest.NewRequest(http.MethodPost, "/x", nil), "POST /x", "local", cw.statusOr(), cw.refusal)
	logRefusal(httptest.NewRequest(http.MethodGet, "/y", nil), "GET /y", "device", http.StatusForbidden, "")
	logRefusal(httptest.NewRequest(http.MethodGet, "/z", nil), "GET /z", "local", http.StatusOK, "")
	got := buf.String()
	for _, want := range []string{"refusal: 409 close_blocked POST POST /x caller=local", "refusal: 403 - GET GET /y caller=device"} {
		if !strings.Contains(got, want) {
			t.Errorf("log lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "/z") {
		t.Errorf("an answered request was logged as a refusal:\n%s", got)
	}
}

type wrappedWriter struct{ http.ResponseWriter }

func (w wrappedWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
