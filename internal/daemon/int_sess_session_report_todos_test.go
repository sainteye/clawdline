package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"github.com/sainteye/clawdline/internal/adapters/sqlitedb"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// reportServer is a Server whose broker sees one live assistant Session.
func intSessReportServer(t *testing.T) (*Server, session.Session) {
	t.Helper()
	p := &intSessPane{s: session.Session{ID: "pane-9", Backend: session.BackendTmux, Assistant: session.AssistantClaude,
		ConversationID: "10000000-0000-4000-8000-000000000009", State: session.StateIdle}}
	s := intSessPaneServer(t, p)
	s.broker.Host.Live = func(context.Context) []session.Session { return []session.Session{p.s} }
	return s, p.s
}

func intSessReportTurn(t *testing.T, s *Server, terminal string) contract.BrokerSessionDelivery {
	t.Helper()
	rec := httptest.NewRecorder()
	s.intSessBrokerRoute(rec, intSessRequest(http.MethodPost, "/v1/orchestrator/sessions/"+terminal+"/complete",
		`{"summary":"Fixed and deployed."}`, ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("complete: %d %s", rec.Code, rec.Body)
	}
	var answer contract.BrokerSessionDelivery
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
		t.Fatal(err)
	}
	if !answer.OK || !answer.Created {
		t.Fatalf("the receipt was not recorded: %s", rec.Body)
	}
	return answer
}

// The turn receipt lists the to-dos the person sent that the Session has not
// checked off — sent or read, never one still unsent or already done — and
// reading them for the answer does not count as the Session reading them.
func TestIntSessTurnReceiptListsTheSentToDosStillOpen(t *testing.T) {
	s, sess := intSessReportServer(t)
	ctx := context.Background()
	w := workV2(s)
	mk := func(text string) string {
		td, err := w.CreateDirectTodo(ctx, app.NewDirectTodoV2{SessionID: sess.ConversationID, Text: text, Actor: "device:phone"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return td.ID
	}
	sentFirst := mk("Fix the login page\nand deploy it " + strings.Repeat("x", 200))
	unsent := mk("Not sent yet")
	done := mk("Sent and finished")
	sentSecond := mk("Rename the button")
	at := time.Now().Add(-time.Hour)
	for _, id := range []string{sentFirst, done, sentSecond} {
		if _, err := w.MarkDirectTodoSent(ctx, id, sess.ConversationID, at); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := w.CompleteDirectTodo(ctx, done, sess.ConversationID, sess.ConversationID, false, nil); err != nil {
		t.Fatal(err)
	}

	answer := intSessReportTurn(t, s, sess.ID)
	if answer.OpenTodosUnknown || answer.OpenTodosTruncated {
		t.Fatalf("flags: %+v", answer)
	}
	if len(answer.OpenTodos) != 2 || answer.OpenTodos[0].ID != sentFirst || answer.OpenTodos[1].ID != sentSecond {
		t.Fatalf("open to-dos (want %s then %s, not %s or %s): %+v", sentFirst, sentSecond, unsent, done, answer.OpenTodos)
	}
	first := answer.OpenTodos[0]
	if first.SentAt == nil || *first.SentAt != at.Unix() || first.ReadAt != nil {
		t.Fatalf("times: %+v", first)
	}
	if strings.Contains(first.Text, "\n") || !strings.HasPrefix(first.Text, "Fix the login page and deploy it") ||
		len([]rune(first.Text)) != 120 {
		t.Fatalf("preview: %q (%d runes)", first.Text, len([]rune(first.Text)))
	}
	rows, _, err := w.DirectTodos(ctx, sess.ConversationID, false, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, td := range rows {
		if !td.ReadAt.IsZero() {
			t.Fatalf("the report marked %s read", td.ID)
		}
	}
}

// With nothing sent the list is empty, not absent.
func TestIntSessTurnReceiptWithNothingSentListsAnEmptyArray(t *testing.T) {
	s, sess := intSessReportServer(t)
	rec := httptest.NewRecorder()
	s.intSessBrokerRoute(rec, intSessRequest(http.MethodPost, "/v1/orchestrator/sessions/"+sess.ID+"/complete",
		`{"summary":"Nothing to check off."}`, ""))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"open_todos":[]`) ||
		!strings.Contains(rec.Body.String(), `"open_todos_unknown":false`) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}

// When the to-dos cannot be read the receipt still stands, and the answer says
// unknown rather than an empty list that would read as none.
func TestIntSessTurnReceiptSaysUnknownWhenTheToDosCannotBeRead(t *testing.T) {
	s, sess := intSessReportServer(t)
	intSessHideTable(t, s, "session_direct_todos")
	answer := intSessReportTurn(t, s, sess.ID)
	if !answer.OpenTodosUnknown || len(answer.OpenTodos) != 0 {
		t.Fatalf("unknown: %+v", answer)
	}
}

// A reported turn carries whether one of the Session's Board items reached
// deploying or done and waits for the person: none, then pending once its item
// deploys, then none again once the person opens it in that phase.
func TestIntSessReportedTurnSaysWhichBoardItemAwaitsAcceptance(t *testing.T) {
	// A delivery is drawn only on the process that reported it, so this pane
	// has a real process behind it: the test's own.
	p := &intSessPane{s: session.Session{ID: "pane-9", Backend: session.BackendTmux, Assistant: session.AssistantClaude,
		ConversationID: "10000000-0000-4000-8000-000000000009", State: session.StateIdle, PID: os.Getpid()}}
	s := intSessPaneServer(t, p)
	s.broker.Host.Live = func(context.Context) []session.Session { return []session.Session{p.s} }
	sess := p.s
	ctx := context.Background()
	acceptance := func() *contract.SessionAcceptance {
		t.Helper()
		for _, row := range sessionsPayload(s, ctx).Sessions {
			if row.ID == sess.ID {
				if row.Disposition == nil || row.Disposition.Scope != "session" {
					t.Fatalf("no Session receipt on the row: %s %+v", row.WorkState, row.Disposition)
				}
				return row.Acceptance
			}
		}
		t.Fatalf("no row for %s", sess.ID)
		return nil
	}
	intSessReportTurn(t, s, sess.ID)
	if got := acceptance(); got == nil || got.State != "none" {
		t.Fatalf("a report with no owned item: %+v", got)
	}

	at := time.Now().Add(-time.Minute).Truncate(time.Second)
	item := work.ItemV2{ID: "10000000-0000-4000-8000-0000000000d1", ProjectID: "project-a", ProjectPath: "/project-a",
		Kind: work.KindFeature, Title: "Ship the receipt", Description: "d", Phase: work.PhaseMerging,
		DeploymentPolicy: work.DeployAgentDecides, OwnerSession: sess.ConversationID, CreatedBy: "local",
		CreatedAt: at, UpdatedAt: at, Cycle: 1, Version: 1}
	next := item
	next.Phase, next.UpdatedAt = work.PhaseDeploying, at.Add(time.Second)
	if err := s.store.Work.Items.WriteWorkV2(ctx, func(tx *store.WorkV2Tx) error {
		if err := tx.Items().CreateItem(item, "local", `{}`); err != nil {
			return err
		}
		return tx.Items().PutItem(item, next, "item.phase_changed", sess.ConversationID, `{}`)
	}); err != nil {
		t.Fatal(err)
	}
	got := acceptance()
	if got == nil || got.State != "pending" || got.WorkID != item.ID || got.Title != "Ship the receipt" ||
		got.Phase != "deploying" || got.Count != 1 || got.Since != next.UpdatedAt.Unix() {
		t.Fatalf("deployed item: %+v", got)
	}

	seen := func(body string) (int, string) {
		rec := httptest.NewRecorder()
		s.intSessWorkRoute(rec, intSessRequest(http.MethodPost, "/v1/work/v2/items/"+item.ID+"/seen", body, ""))
		return rec.Code, rec.Body.String()
	}
	for _, phase := range []string{"later", "implementing", "cancelled"} {
		if code, body := seen(`{"phase":"` + phase + `"}`); code != http.StatusBadRequest {
			t.Fatalf("a phase that awaits no acceptance (%s): %d %s", phase, code, body)
		}
	}
	if code, body := seen(`{"phase":"done"}`); code != http.StatusOK || !strings.Contains(body, `"marked":false`) {
		t.Fatalf("a view of another phase: %d %s", code, body)
	}
	if got := acceptance(); got == nil || got.State != "pending" {
		t.Fatalf("a stale view cleared it: %+v", got)
	}
	if code, body := seen(`{"phase":"deploying"}`); code != http.StatusOK || !strings.Contains(body, `"marked":true`) {
		t.Fatalf("seen: %d %s", code, body)
	}
	if got := acceptance(); got == nil || got.State != "none" {
		t.Fatalf("an opened item still awaits: %+v", got)
	}
	// A Session cannot mark the person's receipt.
	rec := httptest.NewRecorder()
	s.intSessBrokerRoute(rec, intSessRequest(http.MethodPost, "/v1/work/v2/items/"+item.ID+"/seen", `{"phase":"deploying"}`, ""))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("a Session marked it seen: %d %s", rec.Code, rec.Body)
	}
}

func TestIntSessNewMessageSupersedesOnlyTheEarlierSessionReceipt(t *testing.T) {
	p := &intSessPane{s: session.Session{ID: "pane-9", Backend: session.BackendTmux, Assistant: session.AssistantClaude,
		ConversationID: "10000000-0000-4000-8000-000000000009", State: session.StateIdle, PID: os.Getpid()}}
	s := intSessPaneServer(t, p)
	s.broker.Host.Live = func(context.Context) []session.Session { return []session.Session{p.s} }
	ctx := context.Background()
	state := func() (contract.WorkState, *contract.WorkDisposition) {
		t.Helper()
		for _, row := range sessionsPayload(s, ctx).Sessions {
			if row.ID == p.s.ID {
				return row.WorkState, row.Disposition
			}
		}
		t.Fatal("session row missing")
		return "", nil
	}
	intSessReportTurn(t, s, p.s.ID)
	if got, receipt := state(); got != contract.WorkStateMilestoneComplete || receipt == nil {
		t.Fatalf("first report: %s %+v", got, receipt)
	}
	if _, err := runs(s).Issue(ctx, p.s, "local", "Deploy this too"); err != nil {
		t.Fatal(err)
	}
	if got, receipt := state(); got != contract.WorkStateReady || receipt != nil {
		t.Fatalf("new work after report: %s %+v", got, receipt)
	}
	intSessReportTurn(t, s, p.s.ID)
	if got, receipt := state(); got != contract.WorkStateMilestoneComplete || receipt == nil {
		t.Fatalf("new report after work: %s %+v", got, receipt)
	}
	resumed := p.s
	resumed.ID = "previous-pane"
	if _, err := runs(s).Issue(ctx, resumed, "local", "One more task after resuming"); err != nil {
		t.Fatal(err)
	}
	if got, receipt := state(); got != contract.WorkStateReady || receipt != nil {
		t.Fatalf("message from another terminal in the same conversation: %s %+v", got, receipt)
	}
	intSessReportTurn(t, s, p.s.ID)
	if got, receipt := state(); got != contract.WorkStateMilestoneComplete || receipt == nil {
		t.Fatalf("resumed conversation reported again: %s %+v", got, receipt)
	}
}

// A Board that cannot be read is unknown on the row, never none.

func TestIntSessUnreadBoardIsUnknownAcceptanceNotNone(t *testing.T) {
	p := &intSessPane{s: session.Session{ID: "pane-9", Assistant: session.AssistantClaude, Backend: session.BackendTmux,
		State: session.StateIdle, PID: os.Getpid()}}
	s := intSessPaneServer(t, p)
	if got := intSessRow(t, s, p.s).Acceptance; got != nil {
		t.Fatalf("unreported row: %+v", got)
	}
	p.s.ConversationID = "conversation"
	s.intSessConfigureInventory(*s.Inventory())
	intSessReportTurn(t, s, p.s.ID)
	check := func(want string) {
		t.Helper()
		got := intSessRow(t, s, p.s).Acceptance
		if got == nil || string(got.State) != want {
			t.Fatalf("acceptance=%+v, want %s", got, want)
		}
	}
	check("none")
	intSessHideTable(t, s, "work_v2_phase_receipts")
	check("unknown")
}

// Hide a table in the fixture database while leaving the report ledger open.
func intSessHideTable(t *testing.T, s *Server, table string) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(s.cfg.Dir, sqlitedb.DBFile))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.ExecContext(t.Context(), "ALTER TABLE "+table+" RENAME TO "+table+"_hidden"); err != nil {
		t.Fatal(err)
	}
}
