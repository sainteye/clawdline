package sessions

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func TestDocumentRouteReceivesRawPathAfterAuthentication(t *testing.T) {
	cwd := t.TempDir()
	root := filepath.Join(cwd, "artifacts")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	const report = "synthetic document"
	if err := os.WriteFile(filepath.Join(root, "report.md"), []byte(report), 0600); err != nil {
		t.Fatal(err)
	}
	svc := newMediaTestService(t, session.Session{ID: "%19", CWD: cwd})
	svc.runtime.RefuseShell = func(http.ResponseWriter, *http.Request) bool { return false }
	handler, gate := newSessionRouter(t, config.Config{Dir: svc.dir}, svc, svc.runtime)
	_, token, err := gate.Authority().AddDeviceWithPermission("reader", true)
	if err != nil {
		t.Fatal(err)
	}
	const documents = "/v1/sessions/%2519/documents/project/"
	for _, tc := range []struct {
		path, token, body string
		status            int
	}{
		{documents + "report.md", "", "", http.StatusUnauthorized},
		{documents + "report.md", token, report, http.StatusOK},
		{documents + "/report.md", token, "document_not_found", http.StatusNotFound},
	} {
		req := withBearer(httptest.NewRequest(http.MethodGet, tc.path, nil), tc.token)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != tc.status || !strings.Contains(rec.Body.String(), tc.body) || rec.Header().Get("Location") != "" {
			t.Errorf("%s: %d %s, want %d with %q", tc.path, rec.Code, rec.Body, tc.status, tc.body)
		}
	}
}

func TestDocumentRouteRefusesWhenShellCheckIsUnavailable(t *testing.T) {
	svc := newMediaTestService(t)
	svc.runtime.FindForRead = func(context.Context, string) (session.Session, error) {
		t.Fatal("document route looked up a Session without a shell check")
		return session.Session{}, nil
	}
	handler, gate := newSessionRouter(t, config.Config{Dir: svc.dir}, svc, svc.runtime)
	_, token, err := gate.Authority().AddDeviceWithPermission("reader", true)
	if err != nil {
		t.Fatal(err)
	}
	req := withBearer(httptest.NewRequest(http.MethodGet, "/v1/sessions/%2519/documents", nil), token)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "execution_check_unavailable") {
		t.Fatalf("missing shell check returned %d %s", rec.Code, rec.Body)
	}
}

func TestHTMLDocumentResponseIsSanitizedAndSandboxed(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "report.html"), []byte(`<meta http-equiv="refresh" content="0;url=https://evil.invalid"><script>alert(1)</script><details><summary>Report</summary>safe</details>`), 0600); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	serveDocument(w, root, "report.html")
	if w.Code != 200 || w.Header().Get("Content-Type") != "text/html; charset=utf-8" {
		t.Fatalf("response: %d %v", w.Code, w.Header())
	}
	if w.Header().Get("Content-Security-Policy") != "sandbox; default-src 'none'; script-src 'none'; img-src data:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'" {
		t.Fatal(w.Header())
	}
	if w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatal(w.Header())
	}
	if strings.Contains(w.Body.String(), "evil.invalid") || strings.Contains(w.Body.String(), "<script") || !strings.Contains(w.Body.String(), "<details>") {
		t.Fatal(w.Body.String())
	}
}
