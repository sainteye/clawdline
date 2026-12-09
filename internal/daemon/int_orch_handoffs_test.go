package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/proposalstore"

	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// intOrchAsJSON is a value as the generic JSON a client decodes.
func intOrchAsJSON(t *testing.T, v any) map[string]any {
	t.Helper()
	body, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]any{}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

type intOrchOrchestratorOpened struct {
	TerminalID string `json:"terminal_id"`
	Backend    string `json:"backend"`
	OpenedAt   int64  `json:"opened_at"`
	// The window a session was opened with (orchestrator compact.go).
	AutoCompactWindow *int64 `json:"auto_compact_window"`
}

func TestPersonCloseRecordsOnlyTheBoundRootExecutor(t *testing.T) {
	start := ownrecords.ProcessStart(os.Getpid())
	if start.IsZero() {
		t.Skip("this platform has no process-start reader for exact Root binding")
	}
	p := &intOrchPane{item: session.Session{ID: "%4", Backend: session.BackendTmux, Assistant: session.AssistantClaude,
		State: session.StateIdle, PID: os.Getpid(), TTY: "ttys004", ConversationID: "20000000-0000-4000-8000-000000000002"}}
	s := intOrchPaneServer(t, p)
	a := model.RootAssignment{ID: "10000000-0000-4000-8000-000000000001", State: model.AssignmentBriefed,
		Assistant: "claude", ProjectDir: t.TempDir(), BriefedAt: start.Unix() + 1,
		BriefPath: s.broker.Coordination.AssignmentRoot() + "/brief/ASSIGNMENT.md"}
	withExecutor := intOrchAsJSON(t, a)
	withExecutor["executor"] = intOrchOrchestratorOpened{TerminalID: "%4", Backend: "tmux", OpenedAt: start.Unix()}
	body, _ := json.Marshal(withExecutor)
	if err := proposalstore.NewHandover(s.store.DB()).CreateOpened(context.Background(), ledger.TableRootAssignments, ledger.Opened{ID: a.ID,
		State: a.State, Record: body, CreatedAt: time.Now(), UpdatedAt: time.Now()}, nil); err != nil {
		t.Fatal(err)
	}
	first := intOrchSessionAction(t, s, "%4", "close", "root-end-1", `{"force":false}`)
	again := intOrchSessionAction(t, s, "%4", "close", "root-end-1", `{"force":false}`)
	if first.Code != http.StatusOK || again.Code != http.StatusOK || again.Header().Get("Idempotent-Replayed") != "true" {
		t.Fatalf("close/replay: %d %s / %d %s", first.Code, first.Body, again.Code, again.Body)
	}
	got, err := s.broker.Coordination.RootAssignmentByID(context.Background(), a.ID)
	if err != nil || got.Closure == nil || !got.Closure.Safe || got.Closure.TerminalID != "%4" ||
		got.Closure.ConversationID != p.item.ConversationID {
		t.Fatalf("Root receipt: %+v %v", got, err)
	}
	if n, err := s.store.EventCount(context.Background(), "root_assignment.closed"); err != nil || n != 1 {
		t.Fatalf("Root close events: %d %v", n, err)
	}
}

func TestAuditedRootCloseRejectsAReusedTerminal(t *testing.T) {
	s := intOrchServer(t)
	audit := daemonports.WorkCloseAudit{RootAssignment: "10000000-0000-4000-8000-000000000001",
		Target: session.Session{ID: "%4", Backend: session.BackendTmux, Assistant: session.AssistantCodex,
			PID: 100, ConversationID: "20000000-0000-4000-8000-000000000002"}}
	closed := audit.Target
	closed.PID = 101
	if err := recordAuditedRootClosure(s, context.Background(), audit, closed, "scheduled"); err == nil {
		t.Fatal("a reused terminal recorded the previous Root's close")
	}
	closed = audit.Target
	closed.ConversationID = "20000000-0000-4000-8000-000000000003"
	if err := recordAuditedRootClosure(s, context.Background(), audit, closed, "close"); err == nil {
		t.Fatal("another conversation recorded the previous Root's close")
	}
}
