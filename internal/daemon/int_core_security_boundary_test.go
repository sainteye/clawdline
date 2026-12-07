package daemon

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/artifacts"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/auth"
)

func intCoreStoredSecurityFixtureImage(t *testing.T, store *artifacts.Store) string {
	t.Helper()
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 3, 2))); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "fixture.png")
	if err := os.WriteFile(path, data.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	stored, err := store.ImportPaths(context.Background(), []string{path}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return stored[0].Artifact.ID
}

// Exercise the actual route registration with existing synthetic documents
// and image bytes as well as a pane that records reads and sends. The gate
// spy above separately proves no handler invocation, even for handlers whose
// filesystem reader has no spy seam.
func TestSecurityBoundaryRouterDeniesContentAndSessionSideEffects(t *testing.T) {
	p := intSessWaitingPane("%4", "synthetic-private-screen")
	p.s.CWD = t.TempDir()
	if err := os.Mkdir(filepath.Join(p.s.CWD, "artifacts"), 0700); err != nil {
		t.Fatal(err)
	}
	const content = "synthetic-private-document"
	if err := os.WriteFile(filepath.Join(p.s.CWD, "artifacts", "report.md"), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	s, _, local, _ := intSessWholeServer(t, intSessTouchPane{p}, intSessTouchPane{p})
	imageID := intCoreStoredSecurityFixtureImage(t, artifacts.NewStore(s.cfg.Dir))
	h := s.Handler()
	authority := daemonports.GateForConfig(s.cfg).Authority()
	id, token, err := authority.AddDevice("synthetic browser", auth.NewCaps(auth.Read, auth.Send), false)
	if err != nil {
		t.Fatal(err)
	}
	document := "/v1/sessions/%254/documents/project/report.md"
	image := "/v1/artifacts/images/" + imageID
	// Actual file and image reads must succeed before exercising denial.
	for _, path := range []string{document, image} {
		rec := intCoreCall{method: http.MethodGet, path: path, headers: map[string]string{"Authorization": "Bearer " + token}}.do(h)
		if rec.Code != http.StatusOK || (path == document && rec.Body.String() != content) ||
			(path == image && !bytes.HasPrefix(rec.Body.Bytes(), []byte("\x89PNG"))) {
			t.Fatalf("admitted content control %s: %d", path, rec.Code)
		}
	}
	if err := authority.Revoke(id); err != nil {
		t.Fatal(err)
	}
	before := len(p.intSessDone())
	for _, route := range []struct{ method, path string }{
		{http.MethodGet, document},
		{http.MethodGet, image},
		{http.MethodGet, "/v1/transcript?session=%254"},
		{http.MethodPost, "/v1/sessions/%254/send"},
	} {
		for _, credential := range []string{"", "synthetic-invalid-credential", token} {
			for _, cookie := range []bool{false, true} {
				headers := map[string]string{"Content-Type": "application/json", "Origin": "http://127.0.0.1:7757"}
				if credential != "" {
					if cookie {
						headers["Cookie"] = "clawdline-next" + "=" + credential
					} else {
						headers["Authorization"] = "Bearer " + credential
					}
				}
				rec := intCoreCall{method: route.method, path: route.path, body: `{"text":"synthetic-command"}`, headers: headers}.do(h)
				if rec.Code != http.StatusUnauthorized || strings.Contains(rec.Body.String(), content) ||
					bytes.HasPrefix(rec.Body.Bytes(), []byte("\x89PNG")) || len(p.intSessDone()) != before {
					t.Fatalf("%s %s cookie=%v: status=%d pane calls=%d", route.method, route.path, cookie, rec.Code, len(p.intSessDone())-before)
				}
			}
		}
	}
	// A different valid paired browser's cookie still cannot submit a send
	// from another local port, even though cookies are shared across ports.
	_, active, err := authority.AddDevice("synthetic active browser", auth.NewCaps(auth.Read, auth.Send), false)
	if err != nil {
		t.Fatal(err)
	}
	rec := intCoreCall{path: "/v1/sessions/%254/send", body: `{"text":"synthetic-command"}`, headers: map[string]string{
		"Cookie": "clawdline-next" + "=" + active, "Origin": "http://127.0.0.1:9999", "Content-Type": "application/json",
	}}.do(h)
	if rec.Code != http.StatusForbidden || len(p.intSessDone()) != before {
		t.Fatal("cross-origin send reached the Session host")
	}
	if !authority.Verify(local).Allowed {
		t.Fatal("revoking a browser removed the local credential")
	}
}
