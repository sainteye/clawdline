package workv2

import (
	"errors"
	"testing"

	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/productcopy"
)

func TestAssignmentErrorKeepsExistingFieldsAndProvenance(t *testing.T) {
	const detail = "This device may read, and not send."
	for _, tc := range []struct {
		name string
		err  error
		code string
		raw  bool
	}{
		{"fixed", &app.WorkError{Code: "forbidden", Message: detail}, "forbidden", false},
		{"typed raw collision", &app.WorkError{Code: "forbidden", Message: detail, RawMessage: true}, "forbidden", true},
		{"external collision", errors.New(detail), "assignment_failed", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := assignmentErrorWire(tc.err)
			if body["code"] != tc.code || body["message"] != detail {
				t.Fatalf("existing fields changed: %#v", body)
			}
			key, hasKey := body["detail_key"]
			if hasKey == tc.raw || hasKey && key != productcopy.HTTPRefusalKey(detail) {
				t.Fatalf("message origin lost: %#v", body)
			}
		})
	}
}
