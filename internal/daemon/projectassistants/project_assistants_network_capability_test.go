package projectassistants

import (
	"errors"
	"testing"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestNetworkCapabilityReasonKeepsTheSourceField(t *testing.T) {
	if got := networkCapabilityReason(paHTTPFailure(pa.Unsupported, "bot_cloud_disabled")); got != "bot_cloud_disabled" {
		t.Fatalf("disabled field: %s", got)
	}
	if got := networkCapabilityReason(errors.New("offline")); got != "bot_cloud_unavailable" {
		t.Fatalf("plain error: %s", got)
	}
}
