package projectassistants

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/contract"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestSessionBotManagementUsesTheConsoleStoreThroughTheGate(t *testing.T) {
	f := newPAServerFixture(t, true)
	f.enable(t)
	request := func(method, path, token, key, body string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Host = "127.0.0.1"
		r.RemoteAddr = "127.0.0.1:12345"
		r.Header.Set(machineHeader, token)
		if key != "" {
			r.Header.Set("Idempotency-Key", key)
		}
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		f.h.ServeHTTP(w, r)
		return w
	}

	listPath := sessionBotsPath + "?cursor=&query=&page_size=1"
	for _, token := range []string{"", "wrong-token"} {
		if w := request(http.MethodGet, listPath, token, "", ""); w.Code != http.StatusUnauthorized {
			t.Fatalf("unauthorized list returned %d: %s", w.Code, w.Body)
		}
	}
	remote := httptest.NewRequest(http.MethodGet, listPath, nil)
	remote.Host = "127.0.0.1"
	remote.Header.Set(machineHeader, f.machine)
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, remote)
	paAssertHTTPFailure(t, w, http.StatusForbidden, pa.ScopeDenied)
	for _, device := range []string{f.readonly, f.lan, f.local} {
		paAssertHTTPFailure(t, f.request(t, http.MethodGet, listPath, device, nil), http.StatusForbidden, pa.ScopeDenied)
	}
	if w := request(http.MethodGet, "/v1/project-assistants/status", f.machine, "", ""); w.Code != http.StatusForbidden {
		t.Fatalf("console status exposed to machine token: %d, %s", w.Code, w.Body)
	}
	createBody := `{"name":"Synthetic personal Bot","agent":"codex","project_id":"","instructions":"Synthetic private instructions"}`
	paAssertHTTPFailure(t, request(http.MethodPost, sessionBotsPath, f.machine, "", createBody), http.StatusBadRequest, pa.Invalid)
	paAssertHTTPFailure(t, request(http.MethodPost, sessionBotsPath, f.machine, "invalid-policy",
		strings.TrimSuffix(createBody, "}")+`,"permission_policy":"approve"}`), http.StatusBadRequest, pa.Invalid)
	create := func(key, body string) contract.SessionBotResult {
		t.Helper()
		w := request(http.MethodPost, sessionBotsPath, f.machine, key, body)
		paServerOK(t, w)
		return paHTTPDecode[contract.SessionBotResult](t, w)
	}
	created := create("personal", createBody)
	if created.Bot.Project.Kind != contract.ProjectAssistantProjectKindPersonal || created.Bot.Key.MachineID != f.key.MachineID || created.ReceiptID == "" {
		t.Fatalf("unexpected create result: %+v", created)
	}
	if replay := create("personal", createBody); replay != created {
		t.Fatalf("create replay: %+v; original: %+v", replay, created)
	}
	paAssertHTTPFailure(t, request(http.MethodPost, sessionBotsPath, f.machine, "personal", strings.Replace(createBody, "Synthetic personal Bot", "Different name", 1)),
		http.StatusConflict, pa.IdempotencyConflict)

	projectID := projects.PlaceID(f.project)
	projectBody, err := json.Marshal(contract.SessionBotCreate{Name: "Synthetic Project Bot", Agent: contract.ProjectAssistantAgentCodex, ProjectID: projectID})
	if err != nil {
		t.Fatal(err)
	}
	registered := create("project", string(projectBody))
	if registered.Bot.Project.ProjectID != projectID {
		t.Fatalf("created into wrong Project: %+v", registered.Bot.Project)
	}

	first := request(http.MethodGet, listPath, f.machine, "", "")
	paServerOK(t, first)
	page := paHTTPDecode[contract.SessionBotPage](t, first)
	if page.MachineID != created.Bot.Key.MachineID || len(page.Items) != 1 || page.NextCursor == "" {
		t.Fatalf("unexpected Bot page: %+v", page)
	}
	next := request(http.MethodGet, sessionBotsPath+"?query=&page_size=1&cursor="+url.QueryEscape(page.NextCursor), f.machine, "", "")
	paServerOK(t, next)
	following := paHTTPDecode[contract.SessionBotPage](t, next)
	if len(following.Items) != 1 || following.Items[0].Key == page.Items[0].Key {
		t.Fatalf("unexpected next page: %+v", following)
	}
	result := request(http.MethodGet, sessionBotsPath+"?cursor=&query=Synthetic&page_size=10", f.machine, "", "")
	paServerOK(t, result)
	if found := paHTTPDecode[contract.SessionBotPage](t, result); len(found.Items) != 2 || strings.Contains(result.Body.String(), "Synthetic private instructions") {
		t.Fatalf("unexpected filtered page: %s", result.Body)
	}

	id := created.Bot.Key.BotID
	botPath := sessionBotsPath + "?bot_id=" + url.QueryEscape(id)
	consolePath := "/v1/project-assistants/" + id
	consoleRead := consolePath + "?machine_id=" + url.QueryEscape(f.key.MachineID)
	shown := request(http.MethodGet, botPath, f.machine, "", "")
	paServerOK(t, shown)
	if strings.Contains(shown.Body.String(), "Synthetic private instructions") || paHTTPDecode[contract.SessionBotResult](t, shown).Bot != created.Bot {
		t.Fatalf("unexpected show: %s", shown.Body)
	}
	rename := `{"name":"Renamed synthetic Bot","expected_version":1}`
	w = request(http.MethodPatch, botPath, f.machine, "rename", rename)
	paServerOK(t, w)
	renamed := paHTTPDecode[contract.SessionBotResult](t, w)
	w = request(http.MethodPatch, botPath, f.machine, "rename", rename)
	paServerOK(t, w)
	if replay := paHTTPDecode[contract.SessionBotResult](t, w); replay != renamed {
		t.Fatalf("rename replay: %+v; original: %+v", replay, renamed)
	}
	paAssertHTTPFailure(t, request(http.MethodPatch, botPath, f.machine, "stale-rename", rename), http.StatusConflict, pa.StaleVersion)

	w = f.request(t, http.MethodGet, consoleRead, f.local, nil)
	paServerOK(t, w)
	observed := paHTTPDecode[contract.ProjectAssistantGetResponse](t, w).Bot
	if observed.Name != "Renamed synthetic Bot" || observed.Version != 2 || observed.Instructions.Text != "Synthetic private instructions" ||
		observed.Instructions.Revision != 1 || observed.Appearance.Color != pa.EntryColor || observed.PermissionPolicy != contract.ProjectAssistantPermissionPolicyAsk {
		t.Fatalf("rename did not preserve console settings: %+v", observed)
	}
	for _, hidden := range []bool{true, false} {
		body, _ := json.Marshal(contract.SessionBotVisibility{Hidden: hidden})
		w = request(http.MethodPut, botPath, f.machine, "visibility-"+string(body), string(body))
		paServerOK(t, w)
		if result := paHTTPDecode[contract.SessionBotResult](t, w); result.Bot.Hidden != hidden {
			t.Fatalf("unexpected visibility: %+v", result)
		}
	}
	if w := request(http.MethodGet, consolePath+"/messages?machine_id="+f.key.MachineID, f.machine, "", ""); w.Code != http.StatusForbidden {
		t.Fatalf("history exposed to machine token: %d, %s", w.Code, w.Body)
	}

	paServerOK(t, request(http.MethodDelete, botPath, f.machine, "delete", ""))
	paAssertHTTPFailure(t, f.request(t, http.MethodGet, consoleRead, f.local, nil), http.StatusNotFound, pa.NotFound)
	paAssertHTTPFailure(t, request(http.MethodGet, botPath, f.machine, "", ""), http.StatusNotFound, pa.NotFound)
	paServerOK(t, f.request(t, http.MethodPost, "/v1/settings/project-assistants", f.local, `{"enabled":false}`))
	paAssertHTTPFailure(t, request(http.MethodPost, sessionBotsPath, f.machine, "disabled", createBody), http.StatusForbidden, pa.ReadOnly)
	if f.providerCalls.Load() != 0 {
		t.Fatal("management started a provider")
	}
}
