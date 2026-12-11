package browser

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/sainteye/clawdline/internal/app/browserbridge"
	"github.com/sainteye/clawdline/internal/domain/session"
)

const nativeFirstBrowserPolicy = `{"browser_policy":{"order":["native","isolated","user_chrome"],"automatic":{"native":true,"isolated":false,"user_chrome":false}}}`
const testFirstBrowserPolicy = `{"browser_policy":{"order":["isolated","native","user_chrome"],"automatic":{"native":true,"isolated":true,"user_chrome":false}}}`

func TestBrowserPolicySettingsRequireRealReadiness(t *testing.T) {
	s := newTestBrowser(t)
	f := newBrowserFixture(t, s)
	const path = "/v1/browser/settings"
	send := func(method, body string) *responseForBrowserPolicy {
		a := (call{method: method, path: path, body: body, headers: map[string]string{"Authorization": "Bearer " + f.send, "Content-Type": "application/json", actorHeader: actorDevice}}).do(f.h)
		return &responseForBrowserPolicy{code: a.Code, body: a.Body.Bytes()}
	}
	if a := send("POST", testFirstBrowserPolicy); a.code != 409 {
		t.Fatalf("unconfigured profile enabled: %d %s", a.code, a.body)
	}
	if a := send("POST", nativeFirstBrowserPolicy); a.code != 200 {
		t.Fatalf("native preference: %d %s", a.code, a.body)
	}
	probe, cancel := context.WithCancel(t.Context())
	cancel()
	b, _ := s.Profiles().Channel("isolated")
	b.Poll(probe, browserbridge.HostInfo{Mode: "isolated", Version: "fixture", ManagedTabs: "1"})
	if a := send("POST", testFirstBrowserPolicy); a.code != 200 {
		t.Fatalf("connected profile refused: %d %s", a.code, a.body)
	}
	a := send("GET", "")
	var got struct {
		Policy struct {
			Order     []string        `json:"order"`
			Automatic map[string]bool `json:"automatic"`
		} `json:"browser_policy"`
	}
	if json.Unmarshal(a.body, &got) != nil || len(got.Policy.Order) != 3 || got.Policy.Order[0] != "isolated" || !got.Policy.Automatic["native"] || !got.Policy.Automatic["isolated"] || got.Policy.Automatic["user_chrome"] {
		t.Fatalf("policy not round-tripped: %d %s", a.code, a.body)
	}
	denied := (call{method: "POST", path: path, body: nativeFirstBrowserPolicy, headers: map[string]string{"X-Clawdline-Orchestrator": f.machine, "Content-Type": "application/json"}}).do(f.h)
	if denied.Code != 403 {
		t.Fatalf("agent changed automatic selection: %d %s", denied.Code, denied.Body)
	}
}

type responseForBrowserPolicy struct {
	code int
	body []byte
}

func TestExplicitBrowserChoiceUsesTheLiveSessionAndPreservesMachinePolicy(t *testing.T) {
	const conversation = "20000000-0000-4000-8000-000000000051"
	live := session.Session{ID: "pane-browser-policy", Backend: session.BackendTmux, Assistant: session.AssistantClaude, ConversationID: conversation, State: session.StateWorking}
	s := newTestBrowser(t)
	s.BindRuntime(Runtime{Broker: browserTestBroker(t, s.cfg.Dir, live)})
	if _, err := s.settings.Set(map[string]any{"browser_policy": json.RawMessage(`{"order":["native","isolated","user_chrome"],"automatic":{"native":true,"isolated":false,"user_chrome":false}}`)}); err != nil {
		t.Fatal(err)
	}
	f := newBrowserFixture(t, s)
	command := func(c, mode string, explicit bool) int {
		raw, _ := json.Marshal(map[string]any{"conversation": c, "browser_mode": mode, "explicit": explicit, "op": "tabs", "args": map[string]any{}})
		answer := (call{method: "POST", path: "/v1/browser/commands", body: string(raw), headers: map[string]string{"X-Clawdline-Orchestrator": f.machine, "Content-Type": "application/json"}}).do(f.h)
		return answer.Code
	}
	if code := command(conversation, "isolated", true); code != 409 {
		t.Fatalf("explicit request bypassed missing setup: %d", code)
	}
	probe, cancel := context.WithCancel(t.Context())
	cancel()
	bridge, _ := s.Profiles().Channel("isolated")
	bridge.Poll(probe, browserbridge.HostInfo{Mode: "isolated", Version: "fixture", ManagedTabs: "1"})
	if code := command(conversation, "isolated", false); code != 403 {
		t.Fatalf("named request bypassed automatic switch: %d", code)
	}
	hostCtx, stop := context.WithCancel(t.Context())
	defer stop()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for hostCtx.Err() == nil {
			for _, c := range bridge.Poll(hostCtx, browserbridge.HostInfo{Mode: "isolated", Version: "fixture", ManagedTabs: "1"}) {
				_ = s.Profiles().Deliver("isolated", []browserbridge.Result{{ID: c.ID, OK: true, Value: json.RawMessage(`[]`)}})
			}
		}
	}()
	if code := command(conversation, "isolated", true); code != 200 {
		t.Fatalf("explicit ready request refused: %d", code)
	}
	if code := command("20000000-0000-4000-8000-000000000099", "isolated", true); code == 200 {
		t.Fatal("unknown Session used the browser")
	}
	values, err := s.settings.Read()
	if err != nil {
		t.Fatal(err)
	}
	policy, err := values.BrowserPolicy()
	if err != nil || policy.Automatic["isolated"] || policy.Order[0] != "native" {
		t.Fatalf("explicit request changed machine policy: %+v %v", policy, err)
	}
	mode, _, _ := s.Profiles().SelectedStatus(conversation, policy)
	if mode != "isolated" {
		t.Fatal("choice was not remembered for this Session")
	}
	other, _, _ := s.Profiles().SelectedStatus("other", policy)
	if other != "native" {
		t.Fatal("choice leaked to another Session")
	}
	stop()
	<-done
}
