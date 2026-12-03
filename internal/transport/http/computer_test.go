package http

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/adapters/cloudkeys"
	"github.com/sainteye/clawdline/internal/app/cloudops"
	"github.com/sainteye/clawdline/internal/app/computerbridge"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/domain/auth"
	"github.com/sainteye/clawdline/internal/domain/computer"
	"github.com/sainteye/clawdline/internal/domain/session"
	cloudtransport "github.com/sainteye/clawdline/internal/transport/cloud"
)

// fakeComputerDriver answers like a cua-driver that lists two apps and
// captures a small picture.
type fakeComputerDriver struct {
	mu    sync.Mutex
	calls []string
}

func (d *fakeComputerDriver) ListTools(context.Context) ([]string, error) {
	return computer.AllowedTools, nil
}

func (d *fakeComputerDriver) Call(_ context.Context, req computer.CallRequest) (computer.CallResponse, error) {
	d.mu.Lock()
	d.calls = append(d.calls, req.Tool)
	d.mu.Unlock()
	switch req.Tool {
	case computer.ToolListApps:
		return computer.CallResponse{Result: json.RawMessage(`{"apps":[{"app_id":"com.example.notes","name":"Notes","pid":42},{"app_id":"com.example.bank","name":"Bank","pid":43}]}`)}, nil
	case computer.ToolGetDesktopState:
		return computer.CallResponse{Result: json.RawMessage(`{}`), Image: []byte("png"), Width: 10, Height: 10}, nil
	}
	return computer.CallResponse{Result: json.RawMessage(`{}`)}, nil
}

func (d *fakeComputerDriver) Close() error                         { return nil }
func (d *fakeComputerDriver) QuarantineKill(context.Context) error { return nil }
func (d *fakeComputerDriver) Status(context.Context) computer.DriverStatus {
	return computer.DriverStatus{State: computer.DriverStopped}
}

func (d *fakeComputerDriver) called() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string{}, d.calls...)
}

type computerFixture struct {
	s        *Server
	h        http.Handler
	driver   *fakeComputerDriver
	local    string
	machine  string
	operate  string
	readonly string
	revoked  string
	browser  string
	conv     string
	pane     *pane
	writable bool
}

const computerConv = "20000000-0000-4000-8000-0000000000c1"

func newComputerFixture(t *testing.T) *computerFixture {
	t.Helper()
	live := session.Session{ID: "pane-computer", Backend: session.BackendTmux, Assistant: session.AssistantClaude,
		ConversationID: computerConv, State: session.StateWorking, Label: "Computer test", PID: 7,
		Observation: session.Observation{ObservedAt: time.Now(), Freshness: session.FreshnessCurrent}}
	p := &pane{s: live}
	s := paneServer(t, p)
	s.broker.Live = func(context.Context) []session.Session {
		p.mu.Lock()
		defer p.mu.Unlock()
		return []session.Session{p.s}
	}
	dir := filepath.Join(t.TempDir(), "state")
	s.cfg = config.Config{Dir: dir, Port: 7757}
	t.Cleanup(func() { gates.Delete(dir) })
	i := cloud.Identity{AccountID: "synthetic-account", MachineID: "synthetic-machine", MachineCredential: "synthetic-credential", APIBase: "https://invalid.example"}
	if err := cloud.NewIdentityStore(filepath.Join(dir, cloudkeys.DirName)).Save(i); err != nil {
		t.Fatal(err)
	}
	d := &fakeComputerDriver{}
	s.computerCtl.driver = d
	s.computerCtl.platform = func() (json.RawMessage, bool) {
		return json.RawMessage(`{"supported":true,"platform":"test"}`), true
	}
	// Never download a driver or open System Settings from a test.
	s.computerCtl.install = func(context.Context, string, computer.DriverKind) error { return errors.New("test install") }
	s.computerCtl.permission = func(context.Context, string) error { return nil }
	// Existing route tests run without the person's pre-run approval;
	// computer_approval_test.go covers the gate a real daemon always has.
	s.computerCtl.skipApproval = true
	f := &computerFixture{s: s, h: s.Handler(), driver: d, conv: computerConv, pane: p}
	var err error
	if f.local, f.machine, err = s.CloudCredentials(); err != nil {
		t.Fatal(err)
	}
	a := s.gate().auth
	if _, f.operate, err = a.AddDevice("phone", auth.NewCaps(auth.Read, auth.Send), false); err != nil {
		t.Fatal(err)
	}
	if _, f.readonly, err = a.AddDeviceWithPermission("reader", true); err != nil {
		t.Fatal(err)
	}
	// What `clawdline open` mints: a read-and-operate browser device.
	if _, f.browser, err = a.AddDeviceWithPermission("browser", false); err != nil {
		t.Fatal(err)
	}
	var revokedID string
	if revokedID, f.revoked, err = a.AddDevice("old", auth.NewCaps(auth.Read, auth.Send), false); err != nil {
		t.Fatal(err)
	}
	if err := a.Revoke(revokedID); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestComputerSessionLivenessRequiresAFreshObservation(t *testing.T) {
	f := newComputerFixture(t)
	actor := computer.Actor{Kind: computer.ActorSession, ID: f.conv, Incarnation: sessionIncarnation("pane-computer", 7)}
	liveness := computerLiveness{f.s}
	if !liveness.IsLive(actor) {
		t.Fatal("the fresh working Session was not live")
	}
	const lapse = computerbridge.HolderLapseSeconds * time.Second
	for _, obs := range []session.Observation{
		{ObservedAt: time.Now().Add(-lapse - time.Second), Freshness: session.FreshnessCurrent},
		{ObservedAt: time.Now(), Freshness: session.FreshnessUnverified},
		{Freshness: session.FreshnessCurrent},
	} {
		f.pane.mu.Lock()
		f.pane.s.Observation = obs
		f.pane.mu.Unlock()
		if liveness.IsLive(actor) {
			t.Errorf("working Session with observation %+v was live", obs)
		}
	}
}

func TestComputerStaleObservationLetsTheNextSessionAcquireTheLock(t *testing.T) {
	f := newComputerFixture(t)
	first := computer.Actor{Kind: computer.ActorSession, ID: f.conv, Incarnation: sessionIncarnation("pane-computer", 7)}
	second := computer.Actor{Kind: computer.ActorSession, ID: "20000000-0000-4000-8000-0000000000c2", Incarnation: sessionIncarnation("pane-next", 8)}
	f.pane.mu.Lock()
	next := f.pane.s
	f.pane.mu.Unlock()
	next.ID, next.PID, next.ConversationID = "pane-next", 8, second.ID
	f.s.broker.Live = func(context.Context) []session.Session {
		f.pane.mu.Lock()
		defer f.pane.mu.Unlock()
		return []session.Session{f.pane.s, next}
	}
	b := f.s.computer()
	settings := b.Settings()
	settings.Enabled = true
	if err := b.UpdateSettings(settings); err != nil {
		t.Fatal(err)
	}
	listed, err := b.Call(context.Background(), first, computer.ToolListApps, json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	f.pane.mu.Lock()
	f.pane.s.Observation.ObservedAt = time.Now().Add(-(computerbridge.HolderLapseSeconds + 1) * time.Second)
	f.pane.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	replacement, err := b.Call(ctx, second, computer.ToolListApps, json.RawMessage(`{}`))
	if err != nil || replacement.LockEpoch <= listed.LockEpoch {
		t.Fatalf("fresh Session did not acquire a new epoch: %d -> %d, %v", listed.LockEpoch, replacement.LockEpoch, err)
	}
}

func TestComputerNotePersistsForALiveSession(t *testing.T) {
	f := newComputerFixture(t)
	const path = "/v1/work/v2/agent/human-interventions"
	created := f.do(t, func(r *http.Request) {
		f.asMachine()(r)
		r.Header.Set("Idempotency-Key", "create-computer-note")
	}, http.MethodPost, path, map[string]string{
		"source_conversation": f.conv, "target_session": "pane-computer", "kind": "computer",
		"title": "Take over the desktop", "summary": "A desktop dialog is open.",
		"action": "Review the dialog and hand back control.", "reason": "The dialog needs a decision.",
	})
	var answer struct {
		Note humanInterventionWire `json:"note"`
	}
	if created.Code != http.StatusCreated || json.Unmarshal(created.Body.Bytes(), &answer) != nil ||
		answer.Note.ID == "" || answer.Note.Kind != "computer" || answer.Note.TargetConversation != f.conv {
		t.Fatalf("create computer Note: %d %s", created.Code, created.Body)
	}
	listed := f.do(t, f.asConsole(), http.MethodGet, "/v1/work/v2/human-interventions/conversation:"+f.conv, nil)
	var page struct {
		Rows []humanInterventionWire `json:"rows"`
	}
	if listed.Code != http.StatusOK || json.Unmarshal(listed.Body.Bytes(), &page) != nil || len(page.Rows) != 1 ||
		page.Rows[0].ID != answer.Note.ID || page.Rows[0].Kind != "computer" {
		t.Fatalf("list computer Note: %d %s", listed.Code, listed.Body)
	}
}

type computerCaller func(r *http.Request)

func (f *computerFixture) bearer(token string) computerCaller {
	return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token) }
}

func (f *computerFixture) asMachine() computerCaller {
	return func(r *http.Request) { r.Header.Set(machineHeader, f.machine) }
}

// asConsole is this machine's console page opened by `clawdline open`: a
// paired browser device's token in the HttpOnly cookie.
func (f *computerFixture) asConsole() computerCaller {
	return f.cookie(f.browser)
}

// asLocalCookie is this machine's desktop shell window (shell/darwin/Pairing.swift),
// which installs <state>/local-token into WebKit's HttpOnly session cookie.
func (f *computerFixture) asLocalCookie() computerCaller {
	return f.cookie(f.local)
}

func (f *computerFixture) cookie(token string) computerCaller {
	return func(r *http.Request) {
		r.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
		r.Header.Set("Origin", "http://127.0.0.1")
	}
}

func (f *computerFixture) do(t *testing.T, who computerCaller, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var raw string
	if body != nil {
		b, _ := json.Marshal(body)
		raw = string(b)
	}
	req := httptest.NewRequest(method, path, strings.NewReader(raw))
	req.Host = "127.0.0.1"
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if who != nil {
		who(req)
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, req)
	return w
}

// cloud asks through the in-process Cloud router as a verified viewer whose
// grant is read or operate; grantErr makes the grant unresolvable (revoked).
func (f *computerFixture) cloud(t *testing.T, writable bool, grantErr error, method, path string, body any) cloudops.LocalResponse {
	t.Helper()
	var raw []byte
	if body != nil {
		raw, _ = json.Marshal(body)
	}
	resp, err := f.cloudRouter(writable, grantErr).Do(context.Background(), cloudops.LocalRequest{Method: method, Path: path, Body: raw, Viewer: "web_viewer-01"})
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func (f *computerFixture) cloudRouter(writable bool, grantErr error) cloudtransport.Router {
	return cloudtransport.Router{Handler: f.h, Authorize: cloudtransport.LocalAuthorizer(f.local, f.machine),
		ViewerGrant: func(context.Context, string, string, ed25519.PublicKey) (cloud.AssistantViewerGrant, error) {
			if grantErr != nil {
				return cloud.AssistantViewerGrant{}, grantErr
			}
			return cloud.AssistantViewerGrant{PrincipalID: "principal:viewer", ReaderID: "reader:viewer", Writable: writable}, nil
		}}
}

func TestComputerCloudCarriesSnapshotAndLocalPermissionRefusal(t *testing.T) {
	f := newComputerFixture(t)
	bridge := cloudops.Bridge{MachineID: "machine-test", Router: f.cloudRouter(true, nil), AllowCommands: func() bool { return true }}
	ask := func(word, item string) cloudops.Answer {
		t.Helper()
		raw, err := json.Marshal(map[string]any{"type": word, "item": json.RawMessage(item), "session": cloudops.MachineReplySession, "request": word})
		if err != nil {
			t.Fatal(err)
		}
		return bridge.Handle(context.Background(), cloudops.Command{Channel: "ctl/machine-test", Class: cloudops.ClassCtl, Sender: "web_viewer-01", Plaintext: raw})
	}
	for _, call := range []struct{ word, item string }{
		{"computer-settings-write", `{"enabled":true}`},
		{"computer-control", `{"action":"takeover","panel_id":"panel-cloud"}`},
	} {
		if reply := ask(call.word, call.item); !reply.OK() {
			t.Fatalf("%s: %d %s", call.word, reply.Status, reply.Payload)
		}
	}
	snapshot := ask("computer-person-snapshot", `{"panel_id":"panel-cloud"}`)
	var reply struct {
		Body struct {
			Image  string `json:"image_base64"`
			Media  string `json:"media_type"`
			Width  int    `json:"width"`
			Height int    `json:"height"`
			Epoch  uint64 `json:"snapshot_epoch"`
		} `json:"body"`
	}
	if !snapshot.OK() || json.Unmarshal(snapshot.Payload, &reply) != nil || reply.Body.Image != "cG5n" ||
		reply.Body.Media != "image/png" || reply.Body.Width != 10 || reply.Body.Height != 10 || reply.Body.Epoch == 0 {
		t.Fatalf("Cloud snapshot: %d %s", snapshot.Status, snapshot.Payload)
	}
	denied := ask("computer-setup-request-permission", `{"permission":"accessibility"}`)
	if denied.Status != http.StatusForbidden || denied.Code != string(computer.CodeLocalActionRequired) || !denied.LocalRefused {
		t.Fatalf("Cloud permission refusal: %d %s", denied.Status, denied.Payload)
	}
}

func computerCode(t *testing.T, body []byte) string {
	t.Helper()
	var out struct {
		Code  string `json:"code"`
		Error any    `json:"error"`
	}
	_ = json.Unmarshal(body, &out)
	if out.Code == "" {
		if m, ok := out.Error.(map[string]any); ok {
			out.Code, _ = m["code"].(string)
		}
	}
	return out.Code
}

func wantComputer(t *testing.T, w *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if w.Code != status || (code != "" && computerCode(t, w.Body.Bytes()) != code) {
		t.Fatalf("got %d %s, want %d %s", w.Code, w.Body, status, code)
	}
}

var computerHumanRoutes = []struct{ method, path string }{
	{"GET", "/v1/computer/settings"},
	{"POST", "/v1/computer/settings"},
	{"POST", "/v1/computer/control"},
	{"POST", "/v1/computer/resume"},
	{"POST", "/v1/computer/person/snapshot"},
	{"POST", "/v1/computer/person/input"},
	{"POST", "/v1/computer/setup/request-permission"},
	{"POST", "/v1/computer/setup/install-driver"},
}

func computerBody(method string) any {
	if method == "GET" {
		return nil
	}
	return map[string]any{}
}

// TestComputerHumanRoutesRefuseEveryoneButThePerson is the local half of the
// principal matrix.
func TestComputerHumanRoutesRefuseEveryoneButThePerson(t *testing.T) {
	f := newComputerFixture(t)
	forged := func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+f.local)
		r.Header.Set(actorHeader, actorDevice)
	}
	for _, rt := range computerHumanRoutes {
		for name, who := range map[string]computerCaller{
			"bare local token": f.bearer(f.local), "machine token": f.asMachine(),
			"revoked device": f.bearer(f.revoked), "forged actor header": forged, "nobody": nil,
		} {
			w := f.do(t, who, rt.method, rt.path, computerBody(rt.method))
			if w.Code != http.StatusForbidden && w.Code != http.StatusUnauthorized {
				t.Errorf("%s %s as %s: %d %s", rt.method, rt.path, name, w.Code, w.Body)
			}
		}
		if rt.method == "POST" {
			// A read-only device is refused at the gate or by the handler.
			if w := f.do(t, f.bearer(f.readonly), rt.method, rt.path, computerBody(rt.method)); w.Code != http.StatusForbidden {
				t.Errorf("%s as read-only: %d %s", rt.path, w.Code, w.Body)
			}
		}
	}
	wantComputer(t, f.do(t, f.bearer(f.readonly), "GET", "/v1/computer/settings", nil), 200, "")
	wantComputer(t, f.do(t, f.asConsole(), "GET", "/v1/computer/settings", nil), 200, "")
	wantComputer(t, f.do(t, f.asLocalCookie(), "GET", "/v1/computer/settings", nil), 200, "")
	wantComputer(t, f.do(t, f.bearer(f.operate), "POST", "/v1/computer/settings", map[string]any{"enabled": true}), 200, "")
}

// TestComputerDesktopShellCookieIsAcceptedWhileLocalBearerIsRefused: the
// desktop shell window (local-token HttpOnly cookie with same-origin Origin)
// can read and change computer settings, whereas a bare local-token Bearer
// header or cross-origin cookie POST is refused.
func TestComputerDesktopShellCookieIsAcceptedWhileLocalBearerIsRefused(t *testing.T) {
	f := newComputerFixture(t)
	for _, rt := range computerHumanRoutes {
		w := f.do(t, f.bearer(f.local), rt.method, rt.path, computerBody(rt.method))
		if w.Code != http.StatusForbidden {
			t.Errorf("%s %s with bare local bearer: %d %s", rt.method, rt.path, w.Code, w.Body)
		}
	}
	// Missing Origin on a cookie POST must still be refused by the CSRF gate.
	noOriginCookie := func(r *http.Request) {
		r.AddCookie(&http.Cookie{Name: sessionCookie, Value: f.local})
	}
	if w := f.do(t, noOriginCookie, "POST", "/v1/computer/settings", map[string]any{"enabled": true}); w.Code != http.StatusForbidden {
		t.Fatalf("cookie POST without Origin: %d %s; want 403", w.Code, w.Body)
	}
	wantComputer(t, f.do(t, f.asLocalCookie(), "GET", "/v1/computer/settings", nil), 200, "")
	wantComputer(t, f.do(t, f.asLocalCookie(), "POST", "/v1/computer/settings", map[string]any{"enabled": true}), 200, "")
	wantComputer(t, f.do(t, f.asConsole(), "GET", "/v1/computer/settings", nil), 200, "")
	if len(f.driver.called()) != 0 {
		t.Fatalf("settings calls reached the driver: %v", f.driver.called())
	}
}

func TestComputerAgentRoutesTakeOnlyALiveSession(t *testing.T) {
	f := newComputerFixture(t)
	cmd := map[string]any{"conversation": f.conv, "tool": "list_apps", "args": map[string]any{}}
	for name, who := range map[string]computerCaller{"operate device": f.bearer(f.operate), "console": f.asConsole(), "local token": f.bearer(f.local)} {
		if w := f.do(t, who, "POST", "/v1/computer/commands", cmd); w.Code < 400 {
			t.Errorf("commands as %s: %d", name, w.Code)
		}
	}
	other := map[string]any{"conversation": "20000000-0000-4000-8000-0000000000ff", "tool": "list_apps", "args": map[string]any{}}
	wantComputer(t, f.do(t, f.asMachine(), "POST", "/v1/computer/commands", other), 400, string(computer.CodeBadRequest))
	if len(f.driver.called()) != 0 {
		t.Fatalf("a refused caller reached the driver: %v", f.driver.called())
	}
}

func TestComputerCloudGrantDecidesEveryRemoteCall(t *testing.T) {
	f := newComputerFixture(t)
	for _, p := range []string{"/v1/computer/status", "/v1/computer/settings", "/v1/computer/audit"} {
		if resp := f.cloud(t, false, nil, "GET", p, nil); resp.Status != 200 {
			t.Errorf("read grant GET %s: %d %s", p, resp.Status, resp.Body)
		}
	}
	if resp := f.cloud(t, false, nil, "POST", "/v1/computer/settings", map[string]any{"enabled": true}); resp.Status != 403 {
		t.Errorf("read grant changed settings: %d %s", resp.Status, resp.Body)
	}
	if resp := f.cloud(t, false, nil, "POST", "/v1/computer/stop", map[string]any{}); resp.Status != 403 {
		t.Errorf("read grant stopped: %d %s", resp.Status, resp.Body)
	}
	if resp := f.cloud(t, true, nil, "POST", "/v1/computer/settings", map[string]any{"enabled": true}); resp.Status != 200 {
		t.Errorf("operate grant: %d %s", resp.Status, resp.Body)
	}
	if resp := f.cloud(t, true, errors.New("revoked"), "GET", "/v1/computer/status", nil); resp.Status != 403 {
		t.Errorf("revoked grant read status: %d %s", resp.Status, resp.Body)
	}
	resp := f.cloud(t, true, nil, "POST", "/v1/computer/setup/request-permission", map[string]any{"permission": "accessibility"})
	if resp.Status != 403 || computerCode(t, resp.Body) != string(computer.CodeLocalActionRequired) {
		t.Errorf("remote permission request: %d %s", resp.Status, resp.Body)
	}
}

func TestComputerEndToEndThroughTheRoutes(t *testing.T) {
	f := newComputerFixture(t)
	person := f.bearer(f.operate)
	cmd := func(tool string) map[string]any {
		return map[string]any{"conversation": f.conv, "tool": tool, "args": map[string]any{}}
	}
	// Off by default.
	wantComputer(t, f.do(t, f.asMachine(), "POST", "/v1/computer/commands", cmd("list_apps")), 403, string(computer.CodeDisabled))
	wantComputer(t, f.do(t, person, "POST", "/v1/computer/settings", map[string]any{
		"enabled": true, "app_policy_mode": "allowlist", "allowed_apps": []string{"com.example.notes"}, "grant_duration_minutes": 60}), 200, "")

	w := f.do(t, f.asMachine(), "POST", "/v1/computer/commands", cmd("list_apps"))
	wantComputer(t, w, 200, "")
	var listed struct {
		LockEpoch uint64           `json:"lock_epoch"`
		Result    computer.AppList `json:"result"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &listed); err != nil || len(listed.Result.Apps) != 1 || listed.Result.Apps[0].AppID != "com.example.notes" {
		t.Fatalf("the allowlist did not filter the listing: %s", w.Body)
	}
	st := f.do(t, f.asMachine(), "GET", "/v1/computer/status?conversation="+f.conv, nil)
	if !strings.Contains(st.Body.String(), `"holder"`) || !strings.Contains(st.Body.String(), `"enabled":true`) {
		t.Fatalf("status: %s", st.Body)
	}
	wantComputer(t, f.do(t, f.asMachine(), "POST", "/v1/computer/release", map[string]any{"conversation": f.conv, "lock_epoch": listed.LockEpoch}), 200, "")
	wantComputer(t, f.do(t, f.asMachine(), "POST", "/v1/computer/release", map[string]any{"conversation": f.conv, "lock_epoch": listed.LockEpoch}), 409, string(computer.CodeEpochMismatch))

	// Secret input fails closed on a platform that cannot verify a field.
	wantComputer(t, f.do(t, f.asMachine(), "POST", "/v1/computer/preflight-secret", map[string]any{"conversation": f.conv, "element_token": "snap:1"}), 409, string(computer.CodeTargetStale))

	// A Session may stop; only the person resumes.
	wantComputer(t, f.do(t, f.asMachine(), "POST", "/v1/computer/stop", map[string]any{"conversation": f.conv}), 200, "")
	wantComputer(t, f.do(t, f.asMachine(), "POST", "/v1/computer/commands", cmd("list_apps")), 409, string(computer.CodeStopped))
	if w := f.do(t, f.asMachine(), "POST", "/v1/computer/resume", map[string]any{}); w.Code != 403 {
		t.Fatalf("a Session resumed: %d", w.Code)
	}
	wantComputer(t, f.do(t, person, "POST", "/v1/computer/resume", map[string]any{}), 200, "")

	// Takeover, the person's snapshot and input, handback.
	tk := f.do(t, person, "POST", "/v1/computer/control", map[string]any{"action": "takeover", "panel_id": "panel-1"})
	wantComputer(t, tk, 200, "")
	var took struct {
		Control computer.HumanControl `json:"control"`
	}
	_ = json.Unmarshal(tk.Body.Bytes(), &took)
	wantComputer(t, f.do(t, f.asMachine(), "POST", "/v1/computer/commands", cmd("get_desktop_state")), 409, string(computer.CodePersonControlling))
	snap := f.do(t, person, "POST", "/v1/computer/person/snapshot", map[string]any{"panel_id": "panel-1"})
	wantComputer(t, snap, 200, "")
	var shot struct {
		Image         string `json:"image_base64"`
		SnapshotEpoch uint64 `json:"snapshot_epoch"`
	}
	_ = json.Unmarshal(snap.Body.Bytes(), &shot)
	if shot.Image != "cG5n" || shot.SnapshotEpoch == 0 {
		t.Fatalf("snapshot: %s", snap.Body)
	}
	wantComputer(t, f.do(t, person, "POST", "/v1/computer/person/input", map[string]any{"panel_id": "panel-1",
		"control_epoch": took.Control.ControlEpoch, "snapshot_epoch": shot.SnapshotEpoch, "tool": "type_text", "args": map[string]any{"text": "private words"}}), 200, "")
	wantComputer(t, f.do(t, person, "POST", "/v1/computer/control", map[string]any{"action": "handback", "panel_id": "panel-1", "control_epoch": took.Control.ControlEpoch}), 200, "")

	// The person's audit holds every actor; the Session's holds only its own
	// rows; neither holds the typed words.
	human := f.do(t, person, "GET", "/v1/computer/audit?limit=500", nil)
	wantComputer(t, human, 200, "")
	if strings.Contains(human.Body.String(), "private words") || !strings.Contains(human.Body.String(), `"person":true`) {
		t.Fatalf("human audit: %s", human.Body)
	}
	agent := f.do(t, f.asMachine(), "GET", "/v1/computer/audit?conversation="+f.conv, nil)
	wantComputer(t, agent, 200, "")
	if strings.Contains(agent.Body.String(), `"person":true`) || !strings.Contains(agent.Body.String(), f.conv) {
		t.Fatalf("a Session's audit is not its own: %s", agent.Body)
	}

	// A Session that stopped working loses the computer.
	f.pane.mu.Lock()
	f.pane.s.State = session.StateIdle
	f.pane.mu.Unlock()
	if (computerLiveness{f.s}).IsLive(computer.Actor{Kind: computer.ActorSession, ID: f.conv, Incarnation: sessionIncarnation("pane-computer", 7)}) {
		t.Fatal("an idle Session is live")
	}
}
