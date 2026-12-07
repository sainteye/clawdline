package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/lane"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/auth"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func TestDirectPermissionManagementAndForgedGrants(t *testing.T) {
	f := intCoreNewAuthenticatedFixture(t)
	id, token := f.intCoreDevice("phone", true)
	path := "/v1/auth/devices/" + id + "/permission"
	for _, caller := range []string{"", token} {
		if got := f.do(http.MethodPost, path, caller, `{"permission":"read-and-operate"}`); got.Code != 401 && got.Code != 403 {
			t.Fatalf("remote grant: %d %s", got.Code, got.Body)
		}
	}
	for _, permission := range []string{"read-only", "read-and-operate", "read-only"} {
		if got := f.do(http.MethodPost, path, f.local, `{"permission":"`+permission+`"}`); got.Code != 200 {
			t.Fatalf("grant: %d %s", got.Code, got.Body)
		}
		if got := f.do(http.MethodPost, "/v1/sessions/%254/send", token, `{"text":"synthetic"}`); (got.Code == 200) != (permission == "read-and-operate") {
			t.Fatalf("send %s: %d %s", permission, got.Code, got.Body)
		}
	}
	if got := f.do(http.MethodPost, path, token, `{"permission":"read-and-operate"}`); got.Code != 403 {
		t.Fatalf("reader self-promotion: %d %s", got.Code, got.Body)
	}
	if daemonports.GateForConfig(f.s.cfg).Authority().Verify(token).Caps.Has(auth.Send) {
		t.Fatal("reader promoted itself")
	}
	for _, path := range []string{"/v1/sessions", "/v1/board", "/v1/voice", "/v1/projects"} {
		if got := f.do(http.MethodPost, path, token, `{}`); got.Code != 403 {
			t.Fatalf("reader effect %s: %d %s", path, got.Code, got.Body)
		}
	}
	if got := f.do(http.MethodPost, path, f.local, `{"permission":"admin"}`); got.Code != 400 {
		t.Fatal(got.Code, got.Body)
	}
	if got := f.do(http.MethodPost, "/v1/auth/devices/missing/permission", f.local, `{"permission":"read-only"}`); got.Code != 404 {
		t.Fatal(got.Code, got.Body)
	}
}

func TestDirectPendingPairingScopeCannotBeForged(t *testing.T) {
	f := intCoreNewAuthenticatedFixture(t)
	started, err := daemonports.GateForConfig(f.s.cfg).Authority().BeginPairing("synthetic")
	if err != nil {
		t.Fatal(err)
	}
	notices, cancel := daemonports.GateForConfig(f.s.cfg).Authority().Watch()
	defer cancel()
	var noticeCode string
	select {
	case notice := <-notices:
		noticeCode = notice.Code
	case <-time.After(time.Second):
		t.Fatal("no pending pairing notice")
	}
	path := "/v1/auth/pairings/" + started.ID + "/permission"
	if got := f.do(http.MethodPost, path, "", `{"permission":"read-and-operate"}`); got.Code != 401 {
		t.Fatal(got.Code, got.Body)
	}
	if got := f.do(http.MethodPost, path, f.local, `{"permission":"read-only"}`); got.Code != 200 {
		t.Fatal(got.Code, got.Body)
	}
	body, _ := json.Marshal(map[string]string{"pairing_id": started.ID, "code": noticeCode, "permission": "read-and-operate", "caps": "read,send"})
	got := f.do(http.MethodPost, "/v1/auth/pair/confirm", "", string(body))
	if got.Code != 200 {
		t.Fatal(got.Code, got.Body)
	}
	var signed struct{ Token string }
	if err := json.Unmarshal(got.Body.Bytes(), &signed); err != nil {
		t.Fatal(err)
	}
	if v := daemonports.GateForConfig(f.s.cfg).Authority().Verify(signed.Token); !v.Allowed || v.Caps.Has(auth.Send) {
		t.Fatalf("forged scope: %+v", v)
	}
}

func TestDirectQueuedSessionSendRechecksRequestGrant(t *testing.T) {
	p := intSessWaitingPane("%4", "")
	s, h, _, _ := intSessWholeServer(t, intSessTouchPane{p}, intSessTouchPane{p})
	id, token, err := daemonports.GateForConfig(s.cfg).Authority().AddDevice("phone", auth.NewCaps(auth.Read, auth.Send), false)
	if err != nil {
		t.Fatal(err)
	}
	lanes := app.TerminalLanes()
	release, err := lanes.Acquire(context.Background(), lane.TerminalKey(string(session.BackendTmux), "%4"))
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	admitted := lanes.Stats().Admitted
	done := make(chan int, 1)
	go func() {
		done <- intCoreCall{method: http.MethodPost, path: "/v1/sessions/%254/send", body: `{"text":"never typed"}`, headers: map[string]string{"Authorization": "Bearer " + token, "Content-Type": "application/json"}}.do(h).Code
	}()
	deadline := time.Now().Add(time.Second)
	for lanes.Stats().Admitted <= admitted && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if lanes.Stats().Admitted <= admitted {
		t.Fatal("send did not queue")
	}
	if err := daemonports.GateForConfig(s.cfg).Authority().SetPermission(id, true); err != nil {
		t.Fatal(err)
	}
	release()
	select {
	case code := <-done:
		if code != 403 {
			t.Fatalf("queued send: %d", code)
		}
	case <-time.After(time.Second):
		t.Fatal("queued send did not finish")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, effect := range p.acts {
		if effect == "send:never typed" {
			t.Fatal("downgraded queued send reached the host")
		}
	}
}

func TestDirectBrowserPermissionAndLegacyBody(t *testing.T) {
	f := intCoreNewAuthenticatedFixture(t)
	for _, body := range []string{`{}`, `{"permission":"read-only"}`} {
		got := f.do(http.MethodPost, "/v1/auth/devices/browser", f.local, body)
		if got.Code != 200 {
			t.Fatal(got.Code, got.Body)
		}
		var browser struct{ Token string }
		if err := json.Unmarshal(got.Body.Bytes(), &browser); err != nil {
			t.Fatal(err)
		}
		v := daemonports.GateForConfig(f.s.cfg).Authority().Verify(browser.Token)
		if !v.Allowed || v.Caps.Has(auth.Send) != (body == `{}`) {
			t.Fatalf("body %s: %+v", body, v)
		}
	}
}
