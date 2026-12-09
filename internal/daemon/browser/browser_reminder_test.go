package browser

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func TestBrowserReminderIsDurableIdempotentAndDoesNotEnableUse(t *testing.T) {
	const conversation = "10000000-0000-4000-8000-000000000002"
	s := newTestBrowser(t)
	live := session.Session{ID: "pane-target", Backend: session.BackendTmux, Assistant: session.AssistantClaude, ConversationID: conversation, State: session.StateWorking}
	broker := browserTestBroker(t, s.cfg.Dir, live)
	s.BindRuntime(Runtime{Broker: broker, Store: broker.Ledger.Store.Events.(*store.Store)})
	f := newBrowserFixture(t, s)
	path := "/v1/browser/reminder"
	body := `{"conversation":"` + conversation + `"}`
	send := func() *httptest.ResponseRecorder {
		r := f.person(http.MethodPost, path, body, f.send)
		r.Header.Set("Idempotency-Key", "remind-once")
		return f.serve(r)
	}
	first := send()
	if first.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", first.Code, first.Body)
	}
	again := send()
	if again.Code != first.Code || again.Body.String() != first.Body.String() {
		t.Fatalf("replay: %d %s", again.Code, again.Body)
	}
	rows, _, err := app.NewHumanInterventions(&s.store.Work.Items, &s.store.Work.Workflow).List(context.Background(), conversation)
	if err != nil || len(rows) != 1 || rows[0].Kind != "browser" || rows[0].TargetSession != "pane-target" {
		t.Fatalf("reminder: %+v %v", rows, err)
	}
	if s.browserSetting("browser_enabled") {
		t.Fatal("a reminder enabled browser use")
	}
	denied := f.serve(f.agent(http.MethodPost, path, body))
	if denied.Code != http.StatusForbidden {
		t.Fatalf("agent reminder: %d %s", denied.Code, denied.Body)
	}
}
