package workv2

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/productcopy"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func TestWorkErrorPreservesFixedAndRuntimeMessageOrigins(t *testing.T) {
	const detail = "This device may read, and not send."
	if productcopy.HTTPRefusalKey(detail) == "" {
		t.Fatal("collision probe must use a catalogued sentence")
	}
	for _, tc := range []struct {
		name string
		raw  bool
		v1   bool
	}{
		{"v2 fixed", false, false},
		{"v2 raw collision", true, false},
		{"v1 current fixed", false, true},
		{"v1 current raw collision", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ref := &app.WorkError{Status: http.StatusForbidden, Code: "forbidden",
				Message: detail, RawMessage: tc.raw}
			w := httptest.NewRecorder()
			if tc.v1 {
				ref.Current = &app.WorkView{}
				writeWorkError(w, ref)
			} else {
				httptransport.WriteWorkV2Error(w, ref)
			}
			var body map[string]any
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if w.Code != http.StatusForbidden || body["error"] != "forbidden" || body["detail"] != detail {
				t.Fatalf("wire refusal = %d %#v", w.Code, body)
			}
			key, hasKey := body["detail_key"]
			if hasKey == tc.raw || hasKey && key != productcopy.HTTPRefusalKey(detail) {
				t.Fatalf("message origin lost: %#v", body)
			}
		})
	}
}
