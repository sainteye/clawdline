package sessionlifecycle

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func agentCloseCode(t *testing.T, s *closeFixture, method, path, body string) (int, string, []byte) {
	t.Helper()
	rec := httptest.NewRecorder()
	r := localRequest(method, path, body)
	rest := strings.TrimPrefix(httptransport.RoutePath(r), "/v1/work/v2/agent/")
	s.AgentSessions(rec, r, strings.Split(rest, "/"))
	var refusal struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &refusal)
	return rec.Code, refusal.Error, rec.Body.Bytes()
}

func TestAnAgentCannotForceAClose(t *testing.T) {
	s := newCloseFixture(t)
	status, code, _ := agentCloseCode(t, s, http.MethodPost, "/v1/work/v2/agent/sessions/pane-4/close",
		`{"session_id":"10000000-0000-4000-8000-000000000004","force":true}`)
	if status != http.StatusUnprocessableEntity || code != "force_refused" {
		t.Fatalf("force: %d %s", status, code)
	}
}

// Another agent reads a Session's closeability as "agent" and may close it
// only with that exact reading; a working, unproven Session stays open.
func TestAnotherAgentClosesOnlyWhatItsAuditRead(t *testing.T) {
	s := newCloseFixture(t)
	s.evidence.Closeability.State = contract.CloseabilityStateBlocked
	s.evidence.Closeability.Reasons = []contract.CloseReason{working(s.row.ID)}
	status, _, body := agentCloseCode(t, s, http.MethodGet,
		"/v1/work/v2/agent/sessions/pane-4/closeability?session_id=20000000-0000-4000-8000-000000000009", "")
	var audit agentCloseAudit
	if status != http.StatusOK || json.Unmarshal(body, &audit) != nil || audit.Authority != "agent" || audit.State == "safe" {
		t.Fatalf("another Session's audit: %d %s", status, body)
	}
	status, code, _ := agentCloseCode(t, s, http.MethodPost, "/v1/work/v2/agent/sessions/pane-4/close",
		`{"session_id":"20000000-0000-4000-8000-000000000009"}`)
	if status != http.StatusConflict || code != "close_blocked" {
		t.Fatalf("close without the read version: %d %s", status, code)
	}
	request, _ := json.Marshal(agentCloseRequest{SessionID: "20000000-0000-4000-8000-000000000009", ExpectedCloseabilityVersion: audit.Version})
	status, code, _ = agentCloseCode(t, s, http.MethodPost, "/v1/work/v2/agent/sessions/pane-4/close", string(request))
	if status != http.StatusConflict || code != "close_blocked" {
		t.Fatalf("close of a working Session: %d %s", status, code)
	}
}

func TestAnAgentCloseOfAGoneSessionSaysSo(t *testing.T) {
	s := newCloseFixture(t)
	status, code, _ := agentCloseCode(t, s, http.MethodPost, "/v1/work/v2/agent/sessions/pane-99/close",
		`{"session_id":"10000000-0000-4000-8000-000000000004"}`)
	if status != http.StatusNotFound || code != "session_not_found" {
		t.Fatalf("gone: %d %s", status, code)
	}
}

func TestAnAgentReadsItsOwnCloseability(t *testing.T) {
	s := newCloseFixture(t)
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

func ownCloseAudit(t *testing.T, s *closeFixture) agentCloseAudit {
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
	s := newCloseFixture(t)
	ctx := context.Background()
	const id = "c6f30000-0000-4000-8000-0000000000c1"
	r := brokerstate.Record{Protocol: brokerstate.Protocol, ID: id, Kind: "custom", Assistant: "claude",
		Title: "a child", ProjectDir: "/p", State: model.StateBriefed, CreatedAt: time.Now(),
		Root: &model.RootRef{SessionID: s.row.ConversationID, Assistant: "claude"}}
	body, _ := json.Marshal(r)
	if _, err := s.store.Tasks.Broker.CreateBrokerTask(ctx, ledger.BrokerRow{ID: id, Project: "/p", Assistant: "claude",
		State: string(r.State), CreatedAt: r.CreatedAt, SecretHash: brokerstate.HashSecret("s"),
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

	done, err := s.broker.Dispatch.Settle(ctx, id, model.StateSuccess, "done", &taskdir.Result{Status: "success", Summary: "done"})
	if err != nil || done.Notice == nil {
		t.Fatalf("settle: %v", err)
	}
	audit = ownCloseAudit(t, s)
	if hasCloseReason(audit, "child_task_running", id) || !hasCloseReason(audit, "completion_unacknowledged", id) ||
		audit.State == string(contract.CloseabilityStateSafe) {
		t.Fatalf("an unacknowledged completion does not block: %+v", audit)
	}
	if _, err := s.broker.Beat.Acknowledge(ctx, id, done.Notice.ID); err != nil {
		t.Fatal(err)
	}
	if audit = ownCloseAudit(t, s); hasCloseReason(audit, "completion_unacknowledged", id) {
		t.Fatalf("an acknowledged completion still blocks: %+v", audit)
	}
}

// A ledger row that cannot be decoded may be a child of this Session, so the
// close reads unknown and refuses rather than closing on a list it never saw.
func TestAnAgentCloseWithUnreadableChildrenIsUnknown(t *testing.T) {
	s := newCloseFixture(t)
	const id = "c6f30000-0000-4000-8000-0000000000c2"
	if _, err := s.store.Tasks.Broker.CreateBrokerTask(context.Background(), ledger.BrokerRow{ID: id, Project: "/p",
		Assistant: "claude", State: "briefed", CreatedAt: time.Now(), SecretHash: brokerstate.HashSecret("s"),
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
	s := newCloseFixture(t)
	s.row.ID = "%84"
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

func TestAnyAgentClosesAnAuditedSafeSession(t *testing.T) {
	s := newCloseFixture(t)
	s.row.PID = os.Getpid()
	const caller = "20000000-0000-4000-8000-000000000009"
	const base = "/v1/work/v2/agent/sessions/pane-4"
	status, code, payload := agentCloseCode(t, s, http.MethodGet, base+"/closeability?session_id="+caller, "")
	var current agentCloseAudit
	if status != http.StatusOK || json.Unmarshal(payload, &current) != nil || current.Authority != "agent" || current.State != "safe" {
		t.Fatalf("peer audit: %d %s %s", status, code, payload)
	}
	closeWith := func(version string, wantStatus int, wantCode string) {
		t.Helper()
		request, err := json.Marshal(agentCloseRequest{SessionID: caller, ExpectedCloseabilityVersion: version})
		if err != nil {
			t.Fatal(err)
		}
		status, code, payload := agentCloseCode(t, s, http.MethodPost, base+"/close", string(request))
		if status != wantStatus || code != wantCode {
			t.Fatalf("close returned %d %s, want %d %s: %s", status, code, wantStatus, wantCode, payload)
		}
	}
	closeWith("stale-audit", http.StatusConflict, "close_not_proven")
	s.evidence.Closeability.State = contract.CloseabilityStateBlocked
	s.evidence.Closeability.Reasons = []contract.CloseReason{working(s.row.ID)}
	closeWith(current.Version, http.StatusConflict, "close_blocked")
	s.evidence.Closeability.State = contract.CloseabilityStateSafe
	s.evidence.Closeability.Reasons = nil
	if len(s.closed) != 0 || s.closes.count() != 0 {
		t.Fatal("a refused peer close closed or scheduled a close")
	}
	closeWith(current.Version, http.StatusOK, "")
	if len(s.closed) != 1 || s.closed[0].ID != s.row.ID || s.closed[0].PID != s.row.PID || s.closes.count() != 0 {
		t.Fatalf("safe peer close: %+v", s.closed)
	}
}
