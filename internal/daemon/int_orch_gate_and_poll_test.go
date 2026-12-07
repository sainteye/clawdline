package daemon

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/app/terminals"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func TestAFullTerminalLaneLeavesAgentSessionsAlone(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Setenv("TMPDIR", "/tmp")
	}
	p := intOrchWaitingPane("")
	s := intOrchPaneServer(t, p)
	svc, err := s.sessionService().TerminalService()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < terminals.LaneLimit; i++ {
		release, err := svc.Lanes().Acquire(t.Context(), "filler-"+string(rune('a'+i)))
		if err != nil {
			t.Fatalf("terminal lane slot %d: %v", i, err)
		}
		defer release()
	}
	rec := intOrchSessionAction(t, s, p.item.ID, "send", "agent-send", `{"text":"hello"}`)
	if rec.Code != http.StatusOK || len(p.intOrchRecorded()) != 1 {
		t.Fatalf("agent send with terminal lane full: %d %s, terminal %q", rec.Code, rec.Body, p.intOrchRecorded())
	}
}

func TestEverySessionRouteRefusesAnOrdinaryShell(t *testing.T) {
	p := &intOrchPane{item: session.Session{ID: "%0", Backend: session.BackendTmux, State: session.StateIdle, CWD: t.TempDir()},
		screen: "bash-3.2$ "}
	s := intOrchPaneServer(t, p)
	local, _ := intOrchTokens(t, s)
	h := s.Handler()
	for _, shape := range []string{
		"send", "key", "interrupt", "close", "archive", "smart-title", "title", "screen", "info", "git", "git/diff",
		"focus", "todos", "skills", "links", "agents", "shells", "documents", "outputs", "native-terminal", "codegraph-guidance",
	} {
		for _, path := range []string{shape, shape + "/x"} {
			for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPost} {
				req := intOrchRequest(method, "/v1/sessions/%250/"+path, `{"text":"fixture","key":"1"}`, local, "", "probe-"+path)
				rec := intOrchServe(h, req)
				if rec.Code != http.StatusConflict || method != http.MethodHead && intOrchRefusal(rec) != "not_an_agent_session" {
					t.Errorf("%s %s = %d %s", method, path, rec.Code, rec.Body)
				}
			}
		}
	}
	if got := p.intOrchRecorded(); len(got) != 0 {
		t.Fatalf("ordinary shell received %q", got)
	}
}

func TestBotMetadataExceptionCrossesOnlyItsExactGateRoutes(t *testing.T) {
	s := intOrchServer(t)
	_, reader, err := daemonports.GateForConfig(s.cfg).Authority().AddDeviceWithPermission("reader", true)
	if err != nil {
		t.Fatal(err)
	}
	h := s.Handler()
	for _, tc := range []struct {
		method, path string
		allowed      bool
	}{
		{"POST", "/v1/project-assistants/bot/read", true},
		{"POST", "/v1/project-assistants/bot/observed", true},
		{"POST", "/v1/project-assistants/bot/messages", false},
		{"PATCH", "/v1/project-assistants/bot/read", false},
		{"DELETE", "/v1/project-assistants/bot/observed", false},
		{"POST", "/v1/other/bot/read", false},
		{"POST", "/v1/project-assistants/status/read", false},
		{"POST", "/v1/project-assistants/bot/%72ead", false},
		{"POST", "/v1/project-assistants/bot/read/", false},
		{"POST", "/v1/project-assistants//bot/read", false},
		{"POST", "/v1/project-assistants/a%2Fb/read", false},
		{"POST", "/v1/project-assistants/%2e/read", false},
		{"POST", "/v1/project-assistants/bot/nested/read", false},
	} {
		rec := intOrchServe(h, intOrchRequest(tc.method, tc.path, `{}`, reader, "", ""))
		blocked := (rec.Code == http.StatusForbidden && strings.Contains(rec.Body.String(), "may read, and not send")) ||
			(rec.Code == http.StatusBadRequest && (strings.Contains(tc.path, "%2F") || strings.Contains(tc.path, "%2e")))
		if blocked == tc.allowed {
			t.Errorf("%s %s = %d %s, want gate admission %v", tc.method, tc.path, rec.Code, rec.Body, tc.allowed)
		}
	}
}

type intOrchBrokenPollBody struct{}

func (intOrchBrokenPollBody) Read([]byte) (int, error) {
	time.Sleep(550 * time.Millisecond)
	return 0, errors.New("synthetic broken body")
}

func TestBrowserHostPollRouteExcludesIdleWaitAndKeepsRealWork(t *testing.T) {
	s := intOrchServer(t)
	t.Cleanup(s.StartAPIPerformance(t.Context()))
	_, machine := intOrchTokens(t, s)
	h := s.Handler()
	rt := s.APIPerformanceRuntime()
	ctx, cancel := context.WithTimeout(t.Context(), 600*time.Millisecond)
	defer cancel()
	path := "/v1/browser/host/poll"
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		done <- intOrchServe(h, intOrchRequest(http.MethodPost, path, `{"mode":"isolated","version":"1.0"}`, "", machine, "").WithContext(ctx))
	}()
	time.Sleep(150 * time.Millisecond)
	during, err := rt.Query(t.Context(), 1, time.Now())
	if err != nil || len(during.Inflight) != 0 {
		t.Fatalf("idle poll appeared as in-flight work: %+v (%v)", during.Inflight, err)
	}
	if rec := <-done; rec.Code != http.StatusOK {
		t.Fatalf("idle poll HTTP %d: %s", rec.Code, rec.Body)
	}
	idle, err := rt.Query(t.Context(), 1, time.Now())
	if err != nil || len(idle.RecentSlow) != 0 {
		t.Fatalf("idle poll appeared as slow work: %+v (%v)", idle.RecentSlow, err)
	}
	req := intOrchRequest(http.MethodPost, path, "{}", "", machine, "")
	req.ContentLength, req.Body = -1, io.NopCloser(intOrchBrokenPollBody{})
	if rec := intOrchServe(h, req); rec.Code != http.StatusRequestEntityTooLarge && rec.Code != http.StatusBadRequest {
		t.Fatalf("failed poll HTTP %d: %s", rec.Code, rec.Body)
	}
	slow, err := rt.Query(t.Context(), 1, time.Now())
	if err != nil || len(slow.RecentSlow) != 1 || slow.RecentSlow[0].Route != "POST "+path {
		t.Fatalf("slow poll was lost: %+v (%v)", slow.RecentSlow, err)
	}
}

func TestRoutePolicyMatrix(t *testing.T) {
	t.Setenv("CLAWDLINE_NEXT_WEB", filepath.Join("..", "..", "web", "console", "public"))
	s := intOrchServer(t)
	local, machine := intOrchTokens(t, s)
	auth := daemonports.GateForConfig(s.cfg).Authority()
	_, reader, err := auth.AddDeviceWithPermission("reader", true)
	if err != nil {
		t.Fatal(err)
	}
	_, sender, err := auth.AddDeviceWithPermission("sender", false)
	if err != nil {
		t.Fatal(err)
	}
	h := s.Handler()
	for _, tc := range []struct {
		method, path, bearer, machine, refusal string
	}{
		{"GET", "/v1/health", "", "", ""},
		{"GET", "/v1/strings", "", "", ""},
		{"GET", "/v1/auth/open", "", "", ""},
		{"GET", "/v1/diagnostics", "", "", "unauthorized"},
		{"GET", "/v1/orchestrator/inventory", "", machine, "bad_request"},
		{"GET", "/v1/orchestrator/unregistered-future-route", "", machine, "not_implemented"},
		{"GET", "/v1/browser/unregistered-future-route", "", machine, "not_implemented"},
		{"GET", "/v1/computer/unregistered-future-route", "", machine, "not_implemented"},
		{"GET", "/v1/sessions/%251/info", "", machine, "forbidden"},
		{"GET", "/v1/squad/events", "", machine, "forbidden"},
		{"POST", "/v1/intents", reader, "", "forbidden"},
		{"POST", "/v1/push/other", reader, "", "forbidden"},
		{"POST", "/v1/next/coordinator", local, "", "forbidden"},
		{"POST", "/v1/settings", sender, "", "forbidden"},
		{"POST", "/v1/setting%73", sender, "", "forbidden"},
		{"POST", "/v1/settings/project-assistants", sender, "", "forbidden"},
		{"POST", "/v1/squad/events", "", machine, "forbidden"},
		{"POST", "/v1/orchestrator/future", local, "", "forbidden"},
	} {
		rec := intOrchServe(h, intOrchRequest(tc.method, tc.path, `{}`, tc.bearer, tc.machine, ""))
		if got := intOrchRefusal(rec); got != tc.refusal {
			t.Errorf("%s %s = %d (%q), want %q: %s", tc.method, tc.path, rec.Code, got, tc.refusal, rec.Body)
		}
	}
	const dispatchPolicy = "/v1/settings/dispatch%2Dpolicy"
	for _, device := range []string{reader, sender} {
		rec := intOrchServe(h, intOrchRequest(http.MethodGet, dispatchPolicy, "", device, "", ""))
		if rec.Code != http.StatusForbidden || intOrchRefusal(rec) != "forbidden" ||
			!strings.Contains(rec.Body.String(), "Only this machine may read its dispatch policy.") {
			t.Errorf("paired dispatch-policy read did not hit the local-read gate: %d %s", rec.Code, rec.Body)
		}
	}
	if rec := intOrchServe(h, intOrchRequest(http.MethodGet, dispatchPolicy, "", local, "", "")); rec.Code != http.StatusOK {
		t.Errorf("local dispatch-policy read: %d %s", rec.Code, rec.Body)
	}
	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, "/v1/orchestrator/proposals"},
		{http.MethodPost, "/v1/orchestrator/tasks/t1/complete"},
		{http.MethodPost, "/v1/orchestrator/tasks/t1/gate-evidence"},
		{http.MethodGet, "/v1/orchestrator/tasks/t1/inflight"},
	} {
		req := intOrchRequest(tc.method, tc.path, `{}`, "", "", "")
		req.Header.Set("X-Clawdline-Task-Secret", "synthetic-secret")
		if rec := intOrchServe(h, req); rec.Code == http.StatusUnauthorized &&
			!(tc.path == "/v1/orchestrator/proposals" && strings.Contains(rec.Body.String(), "with its task_id")) {
			t.Errorf("task credential did not reach %s %s: %s", tc.method, tc.path, rec.Body)
		}
	}
}
