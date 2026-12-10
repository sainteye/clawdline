package projectassistanthost

import (
	"context"
	"testing"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestNewHostRejectsIncompleteBrokerPort(t *testing.T) {
	f := newHostFixture(t)
	opts := f.o
	opts.Broker = &BrokerPort{Work: &app.WorkBrokerPort{}}
	_, err := New(context.Background(), opts)
	if pa.Code(err) != pa.Invalid {
		t.Fatalf("expected pa.Invalid for missing HostBrokerBots, got %v", err)
	}
	opts.Broker = &BrokerPort{Bots: f.rawBroker.Bots}
	_, err = New(context.Background(), opts)
	if pa.Code(err) != pa.Invalid {
		t.Fatalf("expected pa.Invalid for missing WorkBrokerPort, got %v", err)
	}
}
