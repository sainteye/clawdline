package schedules

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	appschedules "github.com/sainteye/clawdline/internal/app/schedules"
	"github.com/sainteye/clawdline/internal/productcopy"
)

func TestForwardedScheduleRefusalsKeepMessageOrigins(t *testing.T) {
	const detail = "This device may read, and not send."
	for _, tc := range []struct {
		name  string
		reply appschedules.ScheduleReply
	}{
		{"schedule fixed", appschedules.ScheduleReply{Status: 403, Code: "forbidden", Message: detail}},
		{"schedule raw collision", appschedules.ScheduleReply{Status: 403, Code: "forbidden", Message: detail, RawMessage: true,
			Extra: map[string]any{"retry_after": 1}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			writeScheduleReply(w, tc.reply)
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
			if hasKey == tc.reply.RawMessage || hasKey && key != productcopy.HTTPRefusalKey(detail) {
				t.Fatalf("message origin lost: %#v", body.Error)
			}
		})
	}
}
