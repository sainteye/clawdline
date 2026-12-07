package sessionlifecycle

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func TestSessionDeliveryRejectsOversizedBodyWith413(t *testing.T) {
	s, _ := newDeliveryFixture(t)
	oversized := `{"summary":"` + strings.Repeat("a", int(httptransport.SessionDeliveryBodyBytes())+1024) + `"}`
	req := localRequest(http.MethodPost, "/v1/orchestrator/sessions/pane-4/complete", oversized)
	rec := httptest.NewRecorder()
	s.serve(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized delivery status = %d, want 413; body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "request_too_large") {
		t.Fatalf("oversized delivery body = %s, want request_too_large", rec.Body.String())
	}
}
