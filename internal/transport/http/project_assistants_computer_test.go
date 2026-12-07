package http

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/adapters/cloudkeys"
	"github.com/sainteye/clawdline/internal/adapters/projectassistanthost"
	"github.com/sainteye/clawdline/internal/app/computerbridge"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/auth"
	"github.com/sainteye/clawdline/internal/domain/computer"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
	cloudtransport "github.com/sainteye/clawdline/internal/transport/cloud"
)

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

type stubComputerService struct {
	mu      sync.Mutex
	s       *Server
	bridge  *computerbridge.Bridge
	driver  computer.Driver
	botLive func(computer.Actor) bool
}

func (c *stubComputerService) Bridge() *computerbridge.Bridge {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.bridge
}

func (c *stubComputerService) Driver() computer.Driver {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.driver
}

func (c *stubComputerService) SetBotLiveness(check func(computer.Actor) bool) {
	c.mu.Lock()
	c.botLive = check
	c.mu.Unlock()
}

func (c *stubComputerService) IsLive(actor computer.Actor) bool {
	if actor.Kind == computer.ActorBot {
		c.mu.Lock()
		check := c.botLive
		c.mu.Unlock()
		return check != nil && check(actor)
	}
	if actor.Kind == computer.ActorSession && c.s.broker != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		sess, err := c.s.broker.LiveSession(ctx, actor.ID)
		if err != nil {
			return false
		}
		if actor.Incarnation != "" && sess.ID+":"+strconv.Itoa(sess.PID) != actor.Incarnation {
			return false
		}
		age := time.Since(sess.Observation.ObservedAt)
		return sess.State == session.StateWorking && sess.Observation.Freshness == session.FreshnessCurrent &&
			age >= 0 && age <= computerbridge.HolderLapseSeconds*time.Second
	}
	return false
}

func (c *stubComputerService) PersonOperates(r *http.Request) bool {
	a := accessOf(r)
	if a.machine || a.gate == nil {
		return false
	}
	v := a.gate.auth.Revalidate(a.verdict)
	if !v.Allowed || !v.Caps.Has(auth.Read) {
		return false
	}
	if cloudtransport.ViaCloud(r.Context()) {
		return false
	}
	if v.Local {
		return !a.localBearer && v.Caps.Has(auth.Send)
	}
	if d, held := a.gate.auth.Holds(v.Device); !held || d.Local {
		return false
	}
	return v.Caps.Has(auth.Send)
}

func (c *stubComputerService) Close() error { return nil }

type computerFixture struct {
	s        *Server
	h        http.Handler
	driver   *fakeComputerDriver
	stub     *stubComputerService
	local    string
	machine  string
	operate  string
	readonly string
	revoked  string
	browser  string
	conv     string
	pane     *pane
}

const computerConv = "20000000-0000-4000-8000-0000000000c1"

func sessionIncarnation(id string, pid int) string { return id + ":" + strconv.Itoa(pid) }

func newComputerFixture(t *testing.T) *computerFixture {
	t.Helper()
	live := session.Session{
		ID: "pane-computer", Backend: session.BackendTmux, Assistant: session.AssistantClaude,
		ConversationID: computerConv, State: session.StateWorking, Label: "Computer test", PID: 7,
		Observation: session.Observation{ObservedAt: time.Now(), Freshness: session.FreshnessCurrent},
	}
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
	stub := &stubComputerService{s: s, driver: d}
	stub.bridge = computerbridge.New(computerbridge.Options{
		StateDir: filepath.Join(dir, "computer"), Driver: d, Liveness: stub,
		Secret: computer.FailClosedSecretVerifier{}, BotPolicy: s.computerBotPolicy,
		Platform: computerbridge.Platform{BackgroundPixelVerified: true}, RequireApproval: false,
	})
	WithComputerService(stub)(s)
	f := &computerFixture{s: s, h: s.Handler(), driver: d, stub: stub, conv: computerConv, pane: p}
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

type computerCaller func(r *http.Request)

func (f *computerFixture) bearer(token string) computerCaller {
	return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token) }
}
func (f *computerFixture) asMachine() computerCaller {
	return func(r *http.Request) { r.Header.Set(machineHeader, f.machine) }
}
func (f *computerFixture) asConsole() computerCaller     { return f.cookie(f.browser) }
func (f *computerFixture) asLocalCookie() computerCaller { return f.cookie(f.local) }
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

func TestComputerNotePersistsForALiveSession(t *testing.T) {
	f := newComputerFixture(t)
	bindTestWorkModule(f.s)
	f.h = f.s.Handler()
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

// botComputerFixture is the computer fixture with a bridge whose Bot grants
// the test controls, the Bot access the Host would get, and one Bot turn.
type botComputerFixture struct {
	*computerFixture
	bridge *computerbridge.Bridge
	access *projectassistanthost.ComputerAccess
	mu     sync.Mutex
	policy computer.BotPolicy
}

func newBotComputerFixture(t *testing.T, settings computer.Settings) *botComputerFixture {
	t.Helper()
	f := &botComputerFixture{computerFixture: newComputerFixture(t)}
	policy := func(id string) (computer.BotPolicy, bool) {
		if id != "bot-b1" {
			return computer.BotPolicy{}, false
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.policy, true
	}
	f.bridge = computerbridge.New(computerbridge.Options{
		StateDir: filepath.Join(f.s.cfg.Dir, "computer"), Driver: f.driver, Liveness: f.stub,
		Platform:  computerbridge.Platform{BackgroundPixelVerified: true},
		BotPolicy: policy, LockWait: 300 * time.Millisecond, HolderLapse: time.Minute,
	})
	f.stub.mu.Lock()
	f.stub.bridge = f.bridge
	f.stub.mu.Unlock()
	if err := f.bridge.UpdateSettings(settings); err != nil {
		t.Fatal(err)
	}
	f.access = f.s.projectAssistantComputerWith(policy)
	f.s.SetComputerBotLiveness(f.access.Live)
	return f
}

func (f *botComputerFixture) grant(p computer.BotPolicy) {
	f.mu.Lock()
	f.policy = p
	f.mu.Unlock()
}

func botTurn(t *testing.T, f *botComputerFixture, turnID string) (computer.Actor, context.CancelFunc) {
	t.Helper()
	bot := pa.Bot{Key: pa.BotKey{MachineID: "synthetic-machine", BotID: "b1"}, Name: "Helper"}
	actor := projectassistanthost.ComputerActor(bot, pa.Fence{Generation: 3}, turnID)
	sealed, end := context.WithCancel(t.Context())
	f.access.BeginTurn(actor, sealed)
	return actor, end
}

func botCall(t *testing.T, f *botComputerFixture, actor computer.Actor, tool, args string) (app.ComputerResult, string) {
	t.Helper()
	var raw json.RawMessage
	if args != "" {
		raw = json.RawMessage(args)
	}
	res, err := f.access.Call(t.Context(), actor, app.ComputerCall{Tool: tool, Args: raw})
	if err == nil {
		return res, ""
	}
	var typed *app.ComputerFailure
	if !errors.As(err, &typed) {
		t.Fatalf("%s: untyped failure %v", tool, err)
	}
	return res, typed.Code
}

func enabledAllowlist(apps ...string) computer.Settings {
	s := computer.DefaultSettings()
	s.Enabled, s.AllowedApps = true, apps
	return s
}

// Without a Bot Host no Bot is granted: the composed bridge's own BotPolicy
// refuses before the driver is reached.
func TestProjectAssistantComputerIsOffForABotByDefault(t *testing.T) {
	f := newComputerFixture(t)
	if err := f.s.computerBridge().UpdateSettings(enabledAllowlist("com.example.notes")); err != nil {
		t.Fatal(err)
	}
	access := f.s.projectAssistantComputer()
	actor := computer.Actor{Kind: computer.ActorBot, ID: "bot-b1", Incarnation: "turn-1"}
	_, err := access.Call(t.Context(), actor, app.ComputerCall{Tool: computer.ToolListApps})
	var typed *app.ComputerFailure
	if !errors.As(err, &typed) || typed.Code != string(computer.CodeDisabled) {
		t.Fatalf("an ungranted Bot: %v", err)
	}
	if got := f.driver.called(); len(got) != 0 {
		t.Fatalf("the driver was reached: %v", got)
	}
	status, _ := access.Status(t.Context(), actor)
	if !status.Enabled || status.BotEnabled {
		t.Fatalf("status = %+v", status)
	}
}

// The person's Bot grant narrows the global allowlist, and in all_apps mode
// it is the whole of what the Bot may use.
func TestProjectAssistantComputerBotGrantNarrowsTheApps(t *testing.T) {
	f := newBotComputerFixture(t, enabledAllowlist("com.example.notes", "com.example.bank"))
	actor, end := botTurn(t, f, "turn-1")
	defer end()
	if _, code := botCall(t, f, actor, computer.ToolListApps, ""); code != string(computer.CodeDisabled) {
		t.Fatalf("before the grant: %q", code)
	}
	f.grant(computer.BotPolicy{Enabled: true, AllowedApps: []string{"com.example.notes"}})
	if _, code := botCall(t, f, actor, computer.ToolListApps, ""); code != "" {
		t.Fatalf("list_apps: %q", code)
	}
	if _, code := botCall(t, f, actor, computer.ToolLaunchApp, `{"app_id":"com.example.notes"}`); code != "" {
		t.Fatalf("allowed app: %q", code)
	}
	if _, code := botCall(t, f, actor, computer.ToolLaunchApp, `{"app_id":"com.example.bank"}`); code != string(computer.CodeAppNotAllowed) {
		t.Fatalf("an app outside the Bot's grant: %q", code)
	}
	all := computer.DefaultSettings()
	all.Enabled, all.AppPolicyMode = true, computer.AppPolicyAllApps
	if err := f.bridge.UpdateSettings(all); err != nil {
		t.Fatal(err)
	}
	if _, code := botCall(t, f, actor, computer.ToolListApps, ""); code != "" {
		t.Fatalf("list_apps: %q", code)
	}
	if _, code := botCall(t, f, actor, computer.ToolLaunchApp, `{"app_id":"com.example.bank"}`); code != string(computer.CodeAppNotAllowed) {
		t.Fatalf("all_apps did not stay restricted to the Bot's list: %q", code)
	}
	status, _ := f.access.Status(t.Context(), actor)
	if !status.BotEnabled || status.AllApps || strings.Join(status.AllowedApps, ",") != "com.example.notes" || !status.HolderIsSelf {
		t.Fatalf("status = %+v", status)
	}
}

// A Session and a Bot share one lock: the Bot waits and is told who holds
// it, takes it once the Session lets go, and a stale release changes nothing.
func TestProjectAssistantComputerSharesTheLockWithASession(t *testing.T) {
	f := newBotComputerFixture(t, enabledAllowlist("com.example.notes"))
	f.grant(computer.BotPolicy{Enabled: true})
	session := computer.Actor{Kind: computer.ActorSession, ID: computerConv, DisplayName: "Computer test", Incarnation: sessionIncarnation("pane-computer", 7)}
	held, err := f.bridge.Call(t.Context(), session, computer.ToolListApps, nil)
	if err != nil {
		t.Fatal(err)
	}
	actor, end := botTurn(t, f, "turn-1")
	defer end()
	var busy *app.ComputerFailure
	_, err = f.access.Call(t.Context(), actor, app.ComputerCall{Tool: computer.ToolListApps})
	if !errors.As(err, &busy) || busy.Code != string(computer.CodeBusy) || busy.HolderName != "Computer test" {
		t.Fatalf("while the Session holds the lock: %v %+v", err, busy)
	}
	if err := f.bridge.Release(session, held.LockEpoch); err != nil {
		t.Fatal(err)
	}
	res, code := botCall(t, f, actor, computer.ToolListApps, "")
	if code != "" || res.LockEpoch <= held.LockEpoch {
		t.Fatalf("after the Session released: %q epoch %d", code, res.LockEpoch)
	}
	if err := f.bridge.Release(session, held.LockEpoch); computer.CodeOf(err) != computer.CodeEpochMismatch {
		t.Fatalf("a stale release: %v", err)
	}
	if h := f.bridge.Status().Holder; h == nil || h.ID != "bot-b1" {
		t.Fatalf("the stale release moved the lock: %+v", h)
	}
}

// A person's takeover demotes the Bot to metadata, and handing back lets it
// work again.
func TestProjectAssistantComputerTakeoverDemotesTheBot(t *testing.T) {
	all := computer.DefaultSettings()
	all.Enabled, all.AppPolicyMode = true, computer.AppPolicyAllApps
	f := newBotComputerFixture(t, all)
	f.grant(computer.BotPolicy{Enabled: true})
	actor, end := botTurn(t, f, "turn-1")
	defer end()
	control, err := f.bridge.TakeOver("device-1", "panel-1")
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range []string{computer.ToolGetDesktopState, computer.ToolLaunchApp} {
		args := ""
		if tool == computer.ToolLaunchApp {
			args = `{"app_id":"com.example.notes"}`
		}
		if _, code := botCall(t, f, actor, tool, args); code != string(computer.CodePersonControlling) {
			t.Fatalf("%s during a takeover: %q", tool, code)
		}
	}
	for _, tool := range []string{computer.ToolListApps, computer.ToolListWindows} {
		if _, code := botCall(t, f, actor, tool, ""); code != "" {
			t.Fatalf("%s during a takeover: %q", tool, code)
		}
	}
	if err := f.bridge.HandBack("device-1", "panel-1", control.ControlEpoch); err != nil {
		t.Fatal(err)
	}
	if res, code := botCall(t, f, actor, computer.ToolGetDesktopState, ""); code != "" || len(res.Image) == 0 {
		t.Fatalf("after hand back: %q", code)
	}
}

// The lock frees the moment the Bot's turn ends, and a takeover request
// releases it at once; a later turn of the same Bot is a different holder.
func TestProjectAssistantComputerReleasesWhenTheTurnEnds(t *testing.T) {
	f := newBotComputerFixture(t, enabledAllowlist("com.example.notes"))
	f.grant(computer.BotPolicy{Enabled: true})
	session := computer.Actor{Kind: computer.ActorSession, ID: computerConv, DisplayName: "Computer test", Incarnation: sessionIncarnation("pane-computer", 7)}
	actor, end := botTurn(t, f, "turn-1")
	if _, code := botCall(t, f, actor, computer.ToolListApps, ""); code != "" {
		t.Fatal(code)
	}
	if !f.access.Live(actor) {
		t.Fatal("a running turn is not live")
	}
	end()
	deadline := time.Now().Add(2 * time.Second)
	for f.bridge.Status().Holder != nil && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if h := f.bridge.Status().Holder; h != nil || f.access.Live(actor) {
		t.Fatalf("an ended turn still holds the lock: %+v", h)
	}
	started := time.Now()
	if _, err := f.bridge.Call(t.Context(), session, computer.ToolListApps, nil); err != nil || time.Since(started) > 200*time.Millisecond {
		t.Fatalf("the Session waited %s: %v", time.Since(started), err)
	}
	if err := f.bridge.Release(session, f.bridge.Status().LockEpoch); err != nil {
		t.Fatal(err)
	}
	next, endNext := botTurn(t, f, "turn-2")
	defer endNext()
	if _, code := botCall(t, f, next, computer.ToolListApps, ""); code != "" {
		t.Fatal(code)
	}
	if f.access.Live(actor) {
		t.Fatal("the earlier turn became live again")
	}
	f.access.ReleaseActor(next)
	if h := f.bridge.Status().Holder; h != nil {
		t.Fatalf("a takeover release kept the lock: %+v", h)
	}
}

// Private input keeps its text out of the audit, on disk and in memory.
func TestProjectAssistantComputerPrivateInputLeavesNoText(t *testing.T) {
	all := computer.DefaultSettings()
	all.Enabled, all.AppPolicyMode = true, computer.AppPolicyAllApps
	f := newBotComputerFixture(t, all)
	f.grant(computer.BotPolicy{Enabled: true})
	actor, end := botTurn(t, f, "turn-1")
	defer end()
	const secret = "words the Bot typed into a field"
	if _, code := botCall(t, f, actor, computer.ToolTypeText, `{"text":"`+secret+`"}`); code != "" {
		t.Fatalf("type_text: %q", code)
	}
	rows, _ := json.Marshal(f.bridge.Audit(nil, 0))
	disk, _ := os.ReadFile(filepath.Join(f.s.cfg.Dir, "computer", "computer-audit.jsonl"))
	if strings.Contains(string(rows), secret) || strings.Contains(string(disk), secret) || !strings.Contains(string(rows), `"text_length":32`) {
		t.Fatalf("audit rows %s disk %s", rows, disk)
	}
}

// Only the person, at operate grant, may change a Bot's computer fields;
// the rest of an edit is unaffected for every caller the route accepts.
func TestProjectAssistantComputerEditNeedsThePerson(t *testing.T) {
	f := newComputerFixture(t)
	h := &projectAssistantHTTP{options: projectAssistantHTTPOptions{Computer: projectAssistantComputerOptions{Person: f.s.computerPersonOperates}}}
	var mu sync.Mutex
	var gotEdit *pa.ComputerEdit
	var gotErr error
	var gotName string
	handler := f.s.gate().wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		request, edit, err := h.decodeEdit(w, r)
		mu.Lock()
		gotEdit, gotErr, gotName = edit, err, request.Settings.Name
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	body := func(extra string) string {
		return `{"command":{"idempotency_key":"k","contract_version":1},"settings":{"expected_version":1,"name":"Helper"` + extra + `}}`
	}
	send := func(who computerCaller, raw string) (*pa.ComputerEdit, error, string, int) {
		req := httptest.NewRequest(http.MethodPatch, "/v1/project-assistants/b1", strings.NewReader(raw))
		req.Host = "127.0.0.1"
		req.Header.Set("Content-Type", "application/json")
		who(req)
		w := httptest.NewRecorder()
		mu.Lock()
		gotEdit, gotErr, gotName = nil, errors.New("not reached"), ""
		mu.Unlock()
		handler.ServeHTTP(w, req)
		mu.Lock()
		defer mu.Unlock()
		return gotEdit, gotErr, gotName, w.Code
	}
	grant := body(`,"computer_enabled":true,"computer_allowed_apps":[" com.example.allowed ","com.example.allowed",""]`)
	for name, who := range map[string]computerCaller{"paired device": f.bearer(f.operate), "console": f.asConsole(), "desktop shell cookie": f.asLocalCookie()} {
		edit, err, _, _ := send(who, grant)
		if err != nil && !strings.Contains(err.Error(), "body") {
			t.Fatalf("%s: %v", name, err)
		}
		if edit == nil || edit.Enabled == nil || !*edit.Enabled || edit.AllowedApps == nil || strings.Join(*edit.AllowedApps, ",") != "com.example.allowed" {
			t.Fatalf("%s: edit = %+v", name, edit)
		}
	}
	for name, who := range map[string]computerCaller{"local bearer": f.bearer(f.local), "orchestrator": f.asMachine(), "read-only device": f.bearer(f.readonly), "revoked device": f.bearer(f.revoked)} {
		edit, err, _, code := send(who, grant)
		if code == http.StatusNoContent && (edit != nil || pa.Code(err) != pa.ScopeDenied) {
			t.Fatalf("%s changed computer control: %+v %v", name, edit, err)
		}
	}
	// The same caller's edit without computer fields is decoded untouched.
	edit, err, name, code := send(f.bearer(f.local), body(""))
	if code == http.StatusNoContent && (edit != nil || pa.Code(err) == pa.ScopeDenied || name != "Helper") {
		t.Fatalf("a plain edit: %+v %v %q", edit, err, name)
	}
	many := make([]string, computerbridge.MaxAllowlistApps+1)
	for i := range many {
		many[i] = "com.example.app" + strings.Repeat("x", i)
	}
	raw, _ := json.Marshal(many)
	if _, err, _, _ := send(f.bearer(f.operate), body(`,"computer_allowed_apps":`+string(raw))); pa.Code(err) != pa.Invalid {
		t.Fatalf("an allowlist over the bound: %v", err)
	}
}

func TestProjectAssistantComputerGrantIsInTheBotResponse(t *testing.T) {
	now := time.Now().UTC()
	bot := pa.Bot{Name: "Helper", CreatedAt: now, UpdatedAt: now, ComputerEnabled: true, ComputerAllowedApps: []string{"com.example.notes"}}
	out, err := paWireBot(bot)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(out)
	if !strings.Contains(string(raw), `"computer_enabled":true`) || !strings.Contains(string(raw), `"computer_allowed_apps":["com.example.notes"]`) {
		t.Fatalf("Bot response = %s", raw)
	}
	out, _ = paWireBot(pa.Bot{Name: "Off", CreatedAt: now, UpdatedAt: now})
	raw, _ = json.Marshal(out)
	if strings.Contains(string(raw), "computer_") {
		t.Fatalf("a Bot without a grant shows computer fields: %s", raw)
	}
}

// A saved edit that turns a Bot's computer grant off, or changes its app
// list, releases the Bot's lock at once; a refused or unrelated edit does not.
func TestProjectAssistantComputerRevokeReleasesTheLock(t *testing.T) {
	f := newPAHTTPFixture(t)
	f.create(t)
	var released []pa.BotKey
	f.handler = newProjectAssistantHTTP(projectAssistantHTTPOptions{
		Service: f.service, MachineID: f.key.MachineID,
		Status: func(context.Context) (pa.SourceStatus, error) { return f.source, nil },
		Computer: projectAssistantComputerOptions{
			Person:  func(*http.Request) bool { return true },
			Revoked: func(key pa.BotKey) { released = append(released, key) },
		},
	})
	edit := func(version int, extra string) int {
		req := contract.ProjectAssistantEditRequest{Command: f.command(pa.EditOperation), Settings: contract.ProjectAssistantEditSettings{ExpectedVersion: int64(version), Name: "Edited Bot", Appearance: f.createRequest().Settings.Appearance}}
		req.Command.IdempotencyKey = fmt.Sprintf("computer-edit-%d", version)
		raw, _ := json.Marshal(req)
		if extra != "" {
			raw = []byte(strings.Replace(string(raw), `"settings":{`, `"settings":{`+extra+`,`, 1))
		}
		return f.request(t, http.MethodPatch, "/v1/project-assistants/bot-a", json.RawMessage(raw)).Code
	}
	if code := edit(1, ""); code != http.StatusOK || len(released) != 0 {
		t.Fatalf("a plain edit: %d released %v", code, released)
	}
	if code := edit(2, `"computer_enabled":false`); code != http.StatusOK || len(released) != 1 || released[0] != f.key {
		t.Fatalf("revoking the grant: %d released %v", code, released)
	}
	if code := edit(3, `"computer_allowed_apps":["com.example.notes"]`); code != http.StatusOK || len(released) != 2 {
		t.Fatalf("narrowing the apps: %d released %v", code, released)
	}
	if code := edit(4, `"computer_enabled":true`); code != http.StatusOK || len(released) != 2 {
		t.Fatalf("granting released the lock: %d released %v", code, released)
	}
}

// releaseBotComputer frees the lock whichever turn of the Bot holds it.
func TestProjectAssistantComputerReleaseBotComputerEndsTheHolder(t *testing.T) {
	f := newBotComputerFixture(t, enabledAllowlist("com.example.notes"))
	f.grant(computer.BotPolicy{Enabled: true})
	actor, end := botTurn(t, f, "turn-1")
	defer end()
	if _, code := botCall(t, f, actor, computer.ToolListApps, ""); code != "" {
		t.Fatal(code)
	}
	if f.bridge.Status().Holder == nil {
		t.Fatal("the Bot does not hold the lock")
	}
	f.s.releaseBotComputer(pa.BotKey{MachineID: "synthetic-machine", BotID: "b1"})
	if h := f.bridge.Status().Holder; h != nil {
		t.Fatalf("a revoked Bot still holds the lock: %+v", h)
	}
}

// /team-settings follows /edit's computer rule: a person with operate grant
// may change a Bot's grant there, anyone else is refused, and a revocation
// saved there releases the Bot's lock.
func TestProjectAssistantComputerTeamSettingsCarriesTheGrant(t *testing.T) {
	f := newPAHTTPFixture(t)
	f.create(t)
	var released []pa.BotKey
	person := false
	f.handler = newProjectAssistantGroupsHTTP(projectAssistantHTTPOptions{
		Service: f.service, MachineID: f.key.MachineID,
		Status: func(context.Context) (pa.SourceStatus, error) { return f.source, nil },
		Computer: projectAssistantComputerOptions{
			Person:  func(*http.Request) bool { return person },
			Revoked: func(key pa.BotKey) { released = append(released, key) },
		},
	})
	team := func(version int, extra string) *httptest.ResponseRecorder {
		req := contract.ProjectAssistantTeamSettingsRequest{Command: f.command(pa.EditOperation), Settings: contract.ProjectAssistantTeamEditSettings{ExpectedVersion: int64(version), Name: "Edited Bot", Appearance: f.createRequest().Settings.Appearance}}
		req.Command.IdempotencyKey = fmt.Sprintf("team-computer-%d-%t", version, person)
		raw, _ := json.Marshal(req)
		raw = []byte(strings.Replace(string(raw), `"settings":{`, `"settings":{`+extra+`,`, 1))
		return f.request(t, http.MethodPost, "/v1/project-assistants/bot-a/team-settings", json.RawMessage(raw))
	}
	if w := team(1, `"computer_enabled":true`); w.Code != http.StatusForbidden || len(released) != 0 {
		t.Fatalf("a caller who is not the person: %d %s", w.Code, w.Body)
	}
	person = true
	w := team(1, `"computer_enabled":true,"computer_allowed_apps":[" com.example.notes "]`)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"computer_enabled":true`) || !strings.Contains(w.Body.String(), `"computer_allowed_apps":["com.example.notes"]`) {
		t.Fatalf("the person's grant: %d %s", w.Code, w.Body)
	}
	if len(released) != 1 {
		t.Fatalf("changing the app list released %v", released)
	}
	if w := team(2, `"computer_enabled":false`); w.Code != http.StatusOK || len(released) != 2 || released[1] != f.key {
		t.Fatalf("revoking through team settings: %d released %v %s", w.Code, released, w.Body)
	}
}
