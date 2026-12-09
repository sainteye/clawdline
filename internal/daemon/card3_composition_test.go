package daemon

import ()

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/contract"
)

func TestSavedProviderEffortReachesBothLaunchCompositionsWithoutRestart(t *testing.T) {
	srv := intSessNew(t)
	readers := map[string]func(string) string{
		"console": starter(srv, startReading{}).DefaultReasoningEffort,
		"broker":  OrchestratorBroker(srv).Host.Settings.DefaultReasoningEffort,
	}
	for _, update := range []struct{ body, native string }{
		{`{"codex_default_effort":"xhigh","antigravity_default_effort":"medium"}`, "medium"},
		{`{"antigravity_default_effort":"max"}`, "max"},
		{`{"antigravity_default_effort":""}`, ""},
	} {
		rec := httptest.NewRecorder()
		srv.intSessReadRoute(rec, intSessRequest(http.MethodPost, "/v1/settings/default-models", update.body, ""))
		if rec.Code != http.StatusOK {
			t.Fatalf("save provider defaults: %d %s", rec.Code, rec.Body)
		}
		for source, read := range readers {
			for assistant, want := range map[string]string{"antigravity": update.native, "codex": "xhigh", "claude": "", "foreign": ""} {
				if got := read(assistant); got != want {
					t.Errorf("%s/%s got %q, want %q", source, assistant, got, want)
				}
			}
		}
	}
}

func TestQueuedOpsResolveRequestCanBeSentToTheAskedSession(t *testing.T) {
	root := intSessProjectHome(t)
	pane := intSessWaitingPane("%4", "")
	pane.s.CWD = root
	pane.s.ConversationID = "10000000-0000-4000-8000-000000000004"
	srv, handler, local, _ := intSessWholeServer(t, pane, pane)
	places, err := ProjectRegistry(srv).Add([]string{root}, time.Now())
	if err != nil || len(places) != 1 {
		t.Fatalf("register Project: %+v (%v)", places, err)
	}
	post := func(path, body, key string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := intSessRequest(http.MethodPost, path, body, key)
		req.Header.Set("Authorization", "Bearer "+local)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("POST %s: %d %s", path, rec.Code, rec.Body)
		}
		return rec
	}
	base := "/v1/projects/" + projects.PlaceID(places[0].Path) + "/ops"
	added := post(base, `{"kind":"link","url":"https://docs.google.com/document/d/FIXTURE/edit"}`, "add", http.StatusCreated)
	var entry contract.OpsEntryAnswer
	if err := json.Unmarshal(added.Body.Bytes(), &entry); err != nil || entry.Entry.ID == "" {
		t.Fatalf("added entry: %s (%v)", added.Body, err)
	}
	asked := post(base+"/"+entry.Entry.ID+"/resolve-request", `{"terminal":"%4"}`, "ask", http.StatusOK)
	var todo contract.OpsResolveRequested
	if err := json.Unmarshal(asked.Body.Bytes(), &todo); err != nil || todo.Todo.ID == "" ||
		todo.Entry.Resolve == nil || todo.Entry.Resolve.TodoState != contract.OpsTodoStateUnsent {
		t.Fatalf("queued resolve request: %s (%v)", asked.Body, err)
	}
	if got := pane.intSessDone(); len(got) != 0 {
		t.Fatalf("creating the to-do typed into the pane: %q", got)
	}
	post("/v1/work/v2/session-todos/%254/"+todo.Todo.ID+"/send", `{}`, "send", http.StatusOK)
	command := "clawdline ops resolve " + entry.Entry.ID + " --todo " + todo.Todo.ID
	if got := pane.intSessDone(); len(got) != 1 || !strings.HasPrefix(got[0], "send:") || !strings.Contains(got[0], command) {
		t.Fatalf("asked pane received %q, want one send containing %q", got, command)
	}
}
