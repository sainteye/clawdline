package projectassistants

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"testing"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/contract"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func paSearchPath(machine, query, bot string) string {
	v := url.Values{"machine_id": {machine}, "query": {query}}
	if bot != "" {
		v.Set("bot_id", bot)
	}
	return "/v1/project-assistant-message-search?" + v.Encode()
}

func paSearchAnswer(t *testing.T, w *httptest.ResponseRecorder) contract.ProjectAssistantMessageSearchResponse {
	t.Helper()
	paServerOK(t, w)
	var out contract.ProjectAssistantMessageSearchResponse
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if w.Header().Get("Cache-Control") != "no-store" || out.ContractVersion != pa.ContractVersion {
		t.Fatalf("missing envelope or private response policy: %s", w.Body)
	}
	return out
}

func TestProjectAssistantMessageSearchDefaultOff(t *testing.T) {
	f := newPAServerFixture(t, true)
	paAssertHTTPFailure(t, f.request(t, "GET", paSearchPath(f.key.MachineID, "synthetic", ""), f.local, nil), 403, pa.Disabled)
	var tables int
	if err := f.s.Store.ProjectAssistantDatabase().QueryRow(`SELECT count(*) FROM sqlite_schema WHERE name LIKE 'project_assistant_%'`).Scan(&tables); err != nil || tables != 0 {
		t.Fatalf("a default-off search installed feature tables: %d %v", tables, err)
	}
}

func TestProjectAssistantMessageSearchFindsThePersonsMessage(t *testing.T) {
	f := newPAServerFixture(t, true)
	f.s.projectAssistants.provider = func() (app.Provider, error) {
		return paServerProvider{open: func(context.Context, app.OpenRequest) (app.ProviderSession, error) {
			return nil, paHTTPFailure(pa.AdapterNotFound, "fixture")
		}}, nil
	}
	f.enable(t)
	paServerOK(t, f.request(t, "POST", "/v1/project-assistants", f.local, f.create()))
	paServerOK(t, f.send(t, f.local, "send-one"))

	for _, token := range []string{f.local, f.readonly} {
		got := paSearchAnswer(t, f.request(t, "GET", paSearchPath(f.key.MachineID, "FIRST input", ""), token, nil))
		if got.MachineID != f.key.MachineID || len(got.Terms) != 2 || len(got.Bots) != 1 || got.Bots[0].Key.BotID != f.key.BotID || got.Bots[0].Count != 1 {
			t.Fatalf("search across Bots: %+v", got)
		}
		hit := got.Bots[0].Hits[0]
		if hit.Kind != contract.ProjectAssistantMessageKind(pa.UserMessage) || hit.Snippet != "Synthetic first input" || hit.MessageID == "" || hit.At == "" {
			t.Fatalf("hit: %+v", hit)
		}
	}
	one := paSearchAnswer(t, f.request(t, "GET", paSearchPath(f.key.MachineID, "synthetic", f.key.BotID), f.local, nil))
	if len(one.Bots) != 1 || len(one.Bots[0].Hits) != 1 {
		t.Fatalf("search within one Bot: %+v", one)
	}
	none := paSearchAnswer(t, f.request(t, "GET", paSearchPath(f.key.MachineID, "nothing like it", ""), f.local, nil))
	if none.Bots == nil || len(none.Bots) != 0 || none.Truncated {
		t.Fatalf("no match answers an empty list: %+v", none)
	}

	paAssertHTTPFailure(t, f.request(t, "GET", paSearchPath(f.key.MachineID, "s", ""), f.local, nil), 400, pa.Invalid)
	paAssertHTTPFailure(t, f.request(t, "GET", paSearchPath(f.key.MachineID, "synthetic", "../x"), f.local, nil), 400, pa.Invalid)
	paAssertHTTPFailure(t, f.request(t, "GET", paSearchPath("another-machine", "synthetic", ""), f.local, nil), 403, pa.ScopeDenied)
	paAssertHTTPFailure(t, f.request(t, "GET", paSearchPath(f.key.MachineID, "synthetic", "")+"&extra=1", f.local, nil), 400, pa.Invalid)
}
