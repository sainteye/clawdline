package http

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSessionDeliveryRejectsOversizedBodyWith413(t *testing.T) {
	s, _, _, _, _ := autoCloseFixture(t)
	oversized := `{"summary":"` + strings.Repeat("a", sessionDeliveryRequestBodyBytesLimit+1024) + `"}`
	req := w8Request(http.MethodPost, "/v1/orchestrator/sessions/pane-4/complete", oversized, true, nil)
	rec := httptest.NewRecorder()
	s.brokerSessionRoute(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized delivery status = %d, want 413; body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "request_too_large") {
		t.Fatalf("oversized delivery body = %s, want request_too_large", rec.Body.String())
	}
}
