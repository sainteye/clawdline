package projectsops

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/app/issuesync"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

type fakeJira struct {
	status      daemonports.JiraStatus
	connectErr  error
	connected   []string
	disconnects int
}

func (f *fakeJira) Status() daemonports.JiraStatus { return f.status }
func (f *fakeJira) ConnectedSite() (string, bool) {
	return f.status.Site, f.status.State == "connected"
}
func (f *fakeJira) Connect(_ context.Context, site, email, _ string) (daemonports.JiraStatus, error) {
	if f.connectErr != nil {
		return daemonports.JiraStatus{}, f.connectErr
	}
	f.connected = append(f.connected, site)
	f.status = daemonports.JiraStatus{State: "connected", Site: site, Email: email}
	return f.status, nil
}
func (f *fakeJira) Disconnect() error {
	f.disconnects++
	f.status = daemonports.JiraStatus{State: "disconnected"}
	return nil
}
func (f *fakeJira) Projects(context.Context) (string, any, error) {
	if f.status.State != "connected" {
		return "", nil, errors.New("not connected")
	}
	return f.status.Site, []string{"AB"}, nil
}
func (f *fakeJira) ClassifyError(err error) daemonports.JiraErrorKind {
	if err != nil && err.Error() == "not connected" {
		return daemonports.JiraErrorNotConnected
	}
	if err != nil && err.Error() == "unauthorized" {
		return daemonports.JiraErrorUnauthorized
	}
	return daemonports.JiraErrorUnreachable
}
func (f *fakeJira) Tracker() issuesync.Tracker { return nil }

func jiraRouter(t *testing.T, jira daemonports.JiraPort) (http.Handler, string, string) {
	t.Helper()
	dir := t.TempDir()
	handler, gate, err := httptransport.NewRouter(config.Config{Dir: dir, Port: 7757}, newTestService(t, Options{StateDir: dir, Jira: jira}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gate.Close)
	local, err := gate.LocalToken()
	if err != nil {
		t.Fatal(err)
	}
	_, reader, err := gate.Authority().AddDeviceWithPermission("reader", true)
	if err != nil {
		t.Fatal(err)
	}
	return handler, local, reader
}

func call(h http.Handler, method, path, body, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "http://127.0.0.1:7757"+path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestJiraRoutesServeThroughTheRealGateWithoutAServer(t *testing.T) {
	jira := &fakeJira{status: daemonports.JiraStatus{State: "disconnected"}}
	h, local, reader := jiraRouter(t, jira)

	if rec := call(h, http.MethodGet, "/v1/integrations/jira", "", reader); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"disconnected"`) {
		t.Fatalf("read: %d %s", rec.Code, rec.Body.String())
	}
	if rec := call(h, http.MethodGet, "/v1/integrations/jira/projects", "", local); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "issue_sync_authorization_required") {
		t.Fatalf("projects before connecting: %d %s", rec.Code, rec.Body.String())
	}
	body := `{"site":"https://example.atlassian.net/","email":"a@example.com","token":"t"}`
	if rec := call(h, http.MethodPost, "/v1/integrations/jira", body, reader); rec.Code != http.StatusForbidden {
		t.Fatalf("a read-only device connected Jira: %d %s", rec.Code, rec.Body.String())
	}
	if len(jira.connected) != 0 {
		t.Fatalf("refused write reached the port: %v", jira.connected)
	}
	if rec := call(h, http.MethodPost, "/v1/integrations/jira", body, local); rec.Code != http.StatusOK {
		t.Fatalf("connect: %d %s", rec.Code, rec.Body.String())
	}
	if len(jira.connected) != 1 || jira.connected[0] != "https://example.atlassian.net" {
		t.Fatalf("site not normalised: %v", jira.connected)
	}
	if rec := call(h, http.MethodGet, "/v1/integrations/jira/projects", "", local); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"AB"`) {
		t.Fatalf("projects: %d %s", rec.Code, rec.Body.String())
	}
	if rec := call(h, http.MethodDelete, "/v1/integrations/jira", "", local); rec.Code != http.StatusOK || jira.disconnects != 1 {
		t.Fatalf("disconnect: %d %s", rec.Code, rec.Body.String())
	}
}

func TestJiraConnectionRefusesBadInputAndRejectedTokens(t *testing.T) {
	jira := &fakeJira{status: daemonports.JiraStatus{State: "disconnected"}, connectErr: errors.New("unauthorized")}
	h, local, _ := jiraRouter(t, jira)
	if rec := call(h, http.MethodPost, "/v1/integrations/jira", `{"site":"nope","email":"","token":""}`, local); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "jira_connection_invalid") {
		t.Fatalf("invalid: %d %s", rec.Code, rec.Body.String())
	}
	if rec := call(h, http.MethodPost, "/v1/integrations/jira", `{"site":"https://example.atlassian.net","email":"a@example.com","token":"t"}`, local); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "jira_unauthorized") {
		t.Fatalf("unauthorized: %d %s", rec.Code, rec.Body.String())
	}
}

func TestJiraRoutesWithoutAPortReportAnUnreadableCredential(t *testing.T) {
	h, local, _ := jiraRouter(t, nil)
	if rec := call(h, http.MethodGet, "/v1/integrations/jira", "", local); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "jira_credential_unreadable") {
		t.Fatalf("unwired: %d %s", rec.Code, rec.Body.String())
	}
}
