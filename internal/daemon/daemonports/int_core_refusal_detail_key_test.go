package daemonports

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/productcopy"
)

func TestForwardedCoordinatorRefusalsKeepMessageOrigins(t *testing.T) {
	const detail = "This device may read, and not send."
	for _, tc := range []struct {
		name string
		raw  bool
		send func(*httptest.ResponseRecorder, bool)
	}{
		{"coordinator fixed", false, func(w *httptest.ResponseRecorder, raw bool) {
			writeCoordinatorError(w, app.RoleRefusal{Status: 403, Code: "forbidden", Message: detail, RawMessage: raw})
		}},
		{"coordinator raw collision", true, func(w *httptest.ResponseRecorder, raw bool) {
			writeCoordinatorError(w, app.RoleRefusal{Status: 403, Code: "forbidden", Message: detail, RawMessage: raw})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			tc.send(w, tc.raw)
			var body struct {
				Error map[string]any `json:"error"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if w.Code != 403 || body.Error["code"] != "forbidden" || body.Error["message"] != detail {
				t.Fatalf("wire refusal = %d %#v", w.Code, body.Error)
			}
			key, hasKey := body.Error["detail_key"]
			if hasKey == tc.raw || hasKey && key != productcopy.HTTPRefusalKey(detail) {
				t.Fatalf("message origin lost: %#v", body.Error)
			}
		})
	}
}
