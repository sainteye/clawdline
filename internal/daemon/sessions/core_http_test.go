package sessions

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

type actionTerminal struct {
	ports.TerminalHost
	effects []string
}

func (*actionTerminal) Name() string { return "tmux" }
func (*actionTerminal) Inventory(context.Context) (session.Inventory, error) {
	return session.Inventory{Complete: true, Sessions: []session.Session{
		{ID: "%4", Backend: session.BackendTmux, Assistant: session.AssistantClaude,
			State: session.StateIdle, Label: "Fixture Session", ConversationID: "fixture"},
	}}, nil
}
func (p *actionTerminal) Send(_ context.Context, s session.Session, text string) error {
	p.effects = append(p.effects, "send:"+s.ID+":"+text)
	return nil
}
func (p *actionTerminal) Interrupt(_ context.Context, s session.Session) error {
	p.effects = append(p.effects, "interrupt:"+s.ID)
	return nil
}

func sessionTestStore(t *testing.T, dir string) *store.Store {
	t.Helper()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func sessionHTTP(h http.Handler, method, path, token, key, body string) *httptest.ResponseRecorder {
	req := withBearer(httptest.NewRequest(method, path, strings.NewReader(body)), token)
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestSessionActionRoutesKeepAdmissionAndReceipts(t *testing.T) {
	dir := t.TempDir()
	st := sessionTestStore(t, dir)
	svc := New(Options{StateDir: dir})
	pane := &actionTerminal{}
	svc.Providers().ConfigureInventory(app.Inventory{Terminals: []ports.TerminalHost{pane}})
	h, gate := newSessionRouter(t, config.Config{Dir: dir}, svc, Runtime{
		Store: st, Key: func(_ context.Context, id, key, expect string) (session.Session, error) {
			pane.effects = append(pane.effects, "menu:"+id+":"+key)
			return session.Session{}, nil
		},
	})
	local, err := gate.LocalToken()
	if err != nil {
		t.Fatal(err)
	}
	_, reader, err := gate.Authority().AddDeviceWithPermission("reader", true)
	if err != nil {
		t.Fatal(err)
	}
	const row = "/v1/sessions/%254/"
	if r := sessionHTTP(h, http.MethodPost, row+"send", reader, "denied", `{"text":"hello"}`); r.Code != http.StatusForbidden {
		t.Fatalf("read-only send: %d %s", r.Code, r.Body)
	}
	if r := sessionHTTP(h, http.MethodGet, row+"interrupt", local, "", ""); r.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET interrupt: %d %s", r.Code, r.Body)
	}
	if r := sessionHTTP(h, http.MethodPost, row+"key", local, "invalid", `{"key":"x"}`); r.Code != http.StatusBadRequest {
		t.Fatalf("invalid menu key: %d %s", r.Code, r.Body)
	}

	for _, tc := range []struct{ route, key, body, action string }{
		{"send", "send", `{"text":"hello"}`, "typed"},
		{"interrupt", "stop", `{}`, "interrupted"},
		{"key", "approve", `{"key":"1"}`, "keyed"},
		{"key", "choose", `{"key":"2"}`, "keyed"},
	} {
		first := sessionHTTP(h, http.MethodPost, row+tc.route, local, tc.key, tc.body)
		again := sessionHTTP(h, http.MethodPost, row+tc.route, local, tc.key, tc.body)
		var reply contract.ActionResult
		if first.Code != http.StatusOK || json.Unmarshal(first.Body.Bytes(), &reply) != nil ||
			!reply.OK || reply.ID != "%4" || reply.Action != tc.action || again.Code != first.Code || again.Body.String() != first.Body.String() {
			t.Fatalf("%s original/replay: %d %s / %d %s", tc.key, first.Code, first.Body, again.Code, again.Body)
		}
	}
	if r := sessionHTTP(h, http.MethodPost, row+"send", local, "send", `{"text":"changed"}`); r.Code != http.StatusConflict {
		t.Fatalf("receipt for different body: %d %s", r.Code, r.Body)
	}
	want := []string{"send:%4:hello", "interrupt:%4", "menu:%4:1", "menu:%4:2"}
	if !reflect.DeepEqual(pane.effects, want) {
		t.Fatalf("terminal effects = %q, want %q", pane.effects, want)
	}
}

func TestSessionListAndCloudReuseOneSnapshot(t *testing.T) {
	dir := t.TempDir()
	st := sessionTestStore(t, dir)
	svc := New(Options{StateDir: dir})
	var scans atomic.Int64
	inv := session.Inventory{Complete: true, Sources: map[string]bool{"tmux": true}, Sessions: []session.Session{
		{ID: "%4", Backend: session.BackendTmux, Assistant: session.AssistantClaude, State: session.StateIdle, Label: "Fixture Session"},
		{ID: "%5", Backend: session.BackendTmux},
	}}
	h, gate := newSessionRouter(t, config.Config{Dir: dir}, svc, Runtime{Store: st, Reading: func(context.Context) session.Inventory {
		scans.Add(1)
		return inv
	}})
	local, err := gate.LocalToken()
	if err != nil {
		t.Fatal(err)
	}
	full := sessionHTTP(h, http.MethodGet, "/v1/sessions", local, "", "")
	compact := sessionHTTP(h, http.MethodGet, "/v1/sessions?parts=list", local, "", "")
	cloud, ok := svc.CloudSessions(t.Context())
	held, present := svc.Products().PeekSnapshot()
	if full.Code != http.StatusOK || compact.Code != http.StatusOK || !ok || !present ||
		strings.TrimSpace(full.Body.String()) != strings.TrimSpace(string(cloud)) || scans.Load() != 1 {
		t.Fatalf("session list products: full=%d %s compact=%d %s cloud=%v held=%v scans=%d",
			full.Code, full.Body, compact.Code, compact.Body, ok, present, scans.Load())
	}
	if !held.Scan.Complete || len(held.Sessions) != 1 || held.Sessions[0].ID != "%4" {
		t.Fatalf("snapshot: %+v", held)
	}
	var brief struct {
		Complete bool
		Sessions []struct{ ID, Title string }
	}
	if err := json.Unmarshal(compact.Body.Bytes(), &brief); err != nil || !brief.Complete ||
		len(brief.Sessions) != 1 || brief.Sessions[0].ID != "%4" || brief.Sessions[0].Title != "Fixture Session" {
		t.Fatalf("compact response: %s (%v)", compact.Body, err)
	}
	fresh := sessionHTTP(h, http.MethodGet, "/v1/sessions?parts=list&fresh=1", local, "", "")
	if fresh.Code != http.StatusOK || scans.Load() != 2 {
		t.Fatalf("fresh response: %d %s scans=%d", fresh.Code, fresh.Body, scans.Load())
	}
}

type ownedStartFixture struct{ starts int }

func (*ownedStartFixture) OwnedModel(app.Starter, string, string) string { return "fixture-model" }
func (f *ownedStartFixture) OpenOwnedAssistant(_ context.Context, _ app.Starter, place projects.Place, persona, model string, _ []string, assistant string) (session.Session, error) {
	f.starts++
	return session.Session{ID: "owned-fixture", CWD: place.Path, Persona: persona, Assistant: session.Assistant(assistant)}, nil
}
func (*ownedStartFixture) OwnedStartRefusal(_ string, err error) app.StartRefusal {
	return app.StartRefusal{Status: http.StatusInternalServerError, Code: "internal", Message: err.Error()}
}

type historyFixture struct {
	daemonports.SessionOwnedHistory
}

type sessionStartRoutes struct{ *Service }

func (s sessionStartRoutes) Routes() []httptransport.RouteSpec {
	return []httptransport.RouteSpec{
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/places/"}, Handle: s.ServePlace, Policy: httptransport.PolicyDeviceDefault},
	}
}

func TestRegisteredSessionStartReplaysWithoutDiscovery(t *testing.T) {
	dir := t.TempDir()
	st := sessionTestStore(t, dir)
	svc := New(Options{StateDir: dir})
	h, gate, err := httptransport.NewRouter(config.Config{Dir: dir}, sessionStartRoutes{svc})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gate.Close)
	t.Cleanup(func() { _ = svc.Close() })
	local, err := gate.LocalToken()
	if err != nil {
		t.Fatal(err)
	}
	var scans int
	place := projects.Place{ID: "fixture-project", Path: dir}
	owned := &ownedStartFixture{}
	svc.BindRuntime(Runtime{
		Store: st, FreshReading: func(context.Context) session.Inventory { scans++; return session.Inventory{} },
		Core: daemonports.SessionCoreRuntime{SessionLaunchRuntime: daemonports.SessionLaunchRuntime{
			RegisteredPlaceForStart: func(id string) (projects.Place, bool) { return place, id == place.ID },
			OwnedStart:              owned,
		}},
		Media: daemonports.SessionMediaRuntime{
			OwnedHistory: func(session.Assistant) daemonports.SessionOwnedHistory { return historyFixture{} },
		},
	})
	path := "/v1/places/" + place.ID + "/start/antigravity"
	if r := sessionHTTP(h, http.MethodPost, path, local, "", ""); r.Code != http.StatusBadRequest || owned.starts != 0 {
		t.Fatalf("start without a receipt key: %d %s", r.Code, r.Body)
	}
	first := sessionHTTP(h, http.MethodPost, path, local, "start-fixture", "")
	replay := sessionHTTP(h, http.MethodPost, path, local, "start-fixture", "")
	var result contract.PlaceStarted
	if err := json.Unmarshal(first.Body.Bytes(), &result); err != nil || first.Code != http.StatusOK ||
		!result.OK || result.ID != "owned-fixture" || result.Place != place.ID ||
		replay.Code != first.Code || replay.Body.String() != first.Body.String() || owned.starts != 1 || scans != 0 {
		t.Fatalf("start/replay: %d %s / %d %s launches=%d scans=%d error=%v",
			first.Code, first.Body, replay.Code, replay.Body, owned.starts, scans, err)
	}
}

func TestSessionCapacityReadsRetainedRecordContext(t *testing.T) {
	dir := t.TempDir()
	svc := New(Options{StateDir: dir})
	t.Cleanup(func() { _ = svc.Close() })
	record := filepath.Join(dir, "fixture.jsonl")
	svc.BindRuntime(Runtime{
		Store: sessionTestStore(t, dir),
		Media: daemonports.SessionMediaRuntime{RecordPath: func(session.Session) string { return record }},
	})
	sessionMeasures := svc.SessionCapacityMeasures()
	sessionsMeasures := svc.SessionsCapacityMeasures()
	row := sessionsMeasures["sessions.live_context_rows"]
	if got := row(); !got.Known || got.Used != 0 {
		t.Fatalf("empty context occupancy: %+v", got)
	}
	item := session.Session{ID: "%4", Assistant: session.AssistantCodex}
	if got := svc.contextPercent(item); got != nil {
		t.Fatalf("unknown record had context usage: %v", *got)
	}
	if got := row(); !got.Known || got.Used != 1 {
		t.Fatalf("retained context occupancy: %+v", got)
	}
	for _, key := range []string{"session.message_board_boards", "session.message_board_members", "session.message_board_posts"} {
		read := sessionMeasures[key]
		if read == nil {
			t.Fatalf("%s has no reader", key)
		}
		if got := read(); !got.Known || got.Used != 0 {
			t.Fatalf("%s empty reading: %+v", key, got)
		}
	}
	// A new record is picked up after the cache interval.
	now := time.Now()
	svc.liveContext.now = func() time.Time { return now }
	raw := `{"type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"total_tokens":38},"model_context_window":100}}}` + "\n"
	if err := os.WriteFile(record, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := svc.contextPercent(item); got != nil {
		t.Fatalf("context renewed within the interval: %v", *got)
	}
	now = now.Add((daemonports.LiveContextRefreshSecondsLimit + 1) * time.Second)
	if got := svc.contextPercent(item); got == nil || *got != 38 {
		t.Fatalf("renewed context = %v, want 38%%", got)
	}
	if got := row(); got.Used != 1 {
		t.Fatalf("repeated context reading added a cache entry: %+v", got)
	}
}
