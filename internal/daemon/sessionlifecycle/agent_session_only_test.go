package sessionlifecycle

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/cloudops"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/transport/cloud"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func guardedSessionRoute(svc *Service, action http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !svc.RefuseOrdinaryShell(w, r) {
			action(w, r)
		}
	}
}

func TestSessionGuardRefusesShellsBeforeCallingTheAction(t *testing.T) {
	testMethods := []string{http.MethodGet, http.MethodHead, http.MethodPost}
	for _, assistant := range []session.Assistant{"", session.AssistantClaude} {
		svc := New()
		row := session.Session{ID: "%0", Backend: session.BackendTmux, Assistant: assistant}
		svc.BindRuntime(daemonports.SessionLifecycleRuntime{Actions: func() daemonports.SessionLifecycleActions {
			return testActions{read: func(context.Context) session.Inventory {
				return session.Inventory{Complete: true, Sessions: []session.Session{row}}
			}}
		}})
		called := 0
		route := guardedSessionRoute(svc, func(w http.ResponseWriter, _ *http.Request) {
			called++
			w.WriteHeader(http.StatusOK)
		})
		for _, method := range testMethods {
			w := httptest.NewRecorder()
			route(w, localRequest(method, "/v1/sessions/%250/send", "{}"))
			if assistant == "" && (w.Code != http.StatusConflict || codeOf(t, w) != "not_an_agent_session") {
				t.Fatalf("%s accepted a shell: %d %s", method, w.Code, w.Body)
			}
			if assistant != "" && w.Code != http.StatusOK {
				t.Fatalf("%s refused an assistant: %d %s", method, w.Code, w.Body)
			}
		}
		if (assistant == "" && called != 0) || (assistant != "" && called != len(testMethods)) {
			t.Fatalf("action called %d times for %q", called, assistant)
		}
	}
}

func TestACloudSendToAnOrdinaryShellIsRefused(t *testing.T) {
	svc := New()
	svc.BindRuntime(daemonports.SessionLifecycleRuntime{Actions: func() daemonports.SessionLifecycleActions {
		return testActions{read: func(context.Context) session.Inventory {
			return session.Inventory{Complete: true, Sessions: []session.Session{{ID: "%0", Backend: session.BackendTmux}}}
		}}
	}})
	handler, gate := mountRoute(t, "/v1/sessions/", httptransport.MustPolicyForRoute("/v1/sessions/"),
		guardedSessionRoute(svc, func(http.ResponseWriter, *http.Request) { t.Fatal("a shell reached the write") }))
	local, err := gate.LocalToken()
	if err != nil {
		t.Fatal(err)
	}
	machine, err := gate.MachineToken()
	if err != nil {
		t.Fatal(err)
	}
	router := cloud.Router{Handler: handler, Authorize: cloud.LocalAuthorizer(local, machine)}
	got, err := router.Do(t.Context(), cloudops.LocalRequest{Method: http.MethodPost,
		Path: "/v1/sessions/%250/send", Body: []byte(`{"text":"hello"}`)})
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != http.StatusConflict || !strings.Contains(string(got.Body), "not_an_agent_session") {
		t.Fatalf("a Cloud send to a shell answered %d %s", got.Status, got.Body)
	}
}

func TestSessionGuardLeavesUnknownTerminalsToTheRoute(t *testing.T) {
	svc := New()
	svc.BindRuntime(daemonports.SessionLifecycleRuntime{Actions: func() daemonports.SessionLifecycleActions {
		return testActions{
			read: func(context.Context) session.Inventory { return session.Inventory{} },
			readKnown: func(context.Context, string) (session.Session, error) {
				return session.Session{}, app.Refusal{Code: "session_unknown"}
			},
		}
	}})
	w := httptest.NewRecorder()
	if svc.RefuseOrdinaryShell(w, localRequest(http.MethodGet, "/v1/sessions/%250/agents/reviewer", "")) {
		t.Fatalf("an unreadable terminal was called a shell: %d %s", w.Code, w.Body)
	}
}
