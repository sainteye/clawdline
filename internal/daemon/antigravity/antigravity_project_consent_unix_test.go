//go:build darwin || linux

package antigravity

import (
	"github.com/sainteye/clawdline/internal/adapters/usagestore"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestAntigravityConsentReadAfterCleanupFailureRemainsRevoked(t *testing.T) {
	s, project, _ := projectConsentService(t)
	stop, err := s.StartAntigravityProjectConsent(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	owner := s.antigravityProjectOwner.Load()
	p, err := owner.Preview(t.Context(), project)
	if err != nil {
		t.Fatal(err)
	}
	out, err := owner.Enable(t.Context(), p, "device", "enable", "operation")
	if err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(project, ".agents", "hooks.json")
	if err := os.WriteFile(settings, []byte("malformed"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := owner.Disable(t.Context(), project, out.Consent.Revision, "device", "disable", "revoke"); err == nil {
		t.Fatal("malformed cleanup accepted")
	}
	status, err := owner.Status(t.Context(), project)
	if err != nil || status.Consent.Phase != usagestore.AntigravityConsentDisabled || status.Hooks != "unknown" || status.Preview != nil {
		t.Fatal(status, err)
	}
	stop()
	request := httptest.NewRequest("GET", "/project/antigravity-consent", nil)
	response := httptest.NewRecorder()
	_, ok := s.ProjectConsent(response, request, project, nil, func(w http.ResponseWriter, status int, _, _ string) { w.WriteHeader(status) })
	if ok || response.Code != 503 {
		t.Fatal("stopped owner", response.Code)
	}
}
