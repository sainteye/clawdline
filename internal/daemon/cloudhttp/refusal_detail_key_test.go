package cloudhttp

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/sainteye/clawdline/internal/productcopy"
	cloudtransport "github.com/sainteye/clawdline/internal/transport/cloud"
)

func TestRotationConfirmationKeepsExistingFieldsAndProvenance(t *testing.T) {
	const confirm = "post {\"confirm\": true} to rotate anyway"
	repair := map[string]string{"action": "review_devices"}
	for _, tc := range []struct {
		name string
		err  error
		raw  bool
	}{
		{"fixed sentinel", cloudtransport.ErrRotationUnconfirmed, false},
		{"wrapped external", fmt.Errorf("%w", cloudtransport.ErrRotationUnconfirmed), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := rotationConfirmationWire(tc.err, repair)
			refusal := body["error"].(map[string]any)
			if refusal["code"] != "confirm_required" || refusal["message"] != tc.err.Error() || body["confirm"] != confirm || !reflect.DeepEqual(body["repair"], repair) {
				t.Fatalf("existing fields changed: %#v", body)
			}
			key, hasKey := refusal["detail_key"]
			expected := productcopy.HTTPRefusalKey(tc.err.Error())
			if hasKey != (!tc.raw && expected != "") || hasKey && key != expected {
				t.Fatalf("message origin lost: %#v", body)
			}
		})
	}
}
