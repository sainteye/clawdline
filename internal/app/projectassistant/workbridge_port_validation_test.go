package projectassistant

import (
	"testing"
	"time"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestNewWorkBridgeRejectsIncompleteBrokerPort(t *testing.T) {
	_, err := NewWorkBridge(WorkBridgeOptions{
		Repository: stubWorkBridgeRepo{},
		Broker:     &WorkBrokerPort{},
		Clock:      time.Now,
	})
	if pa.Code(err) != pa.Invalid {
		t.Fatalf("expected pa.Invalid for incomplete WorkBrokerPort, got %v", err)
	}
}

type stubWorkBridgeRepo struct{ Repository }
