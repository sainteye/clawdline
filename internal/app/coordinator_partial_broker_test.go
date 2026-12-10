package app

import (
	"context"
	"slices"
	"testing"
)

func TestCoordinatorBearingsHandlesPartialBrokerPort(t *testing.T) {
	c := &Coordinator{Broker: &CoordinatorBroker{}}
	got := c.Bearings(context.Background(), State{})
	if got.TasksFresh != "missing" || got.LandingsFresh != "missing" || got.WaitsFresh != "missing" {
		t.Fatalf("expected missing freshness for empty CoordinatorBroker, got %+v", got)
	}
	for _, want := range []string{"tasks", "landings", "waits", "leases"} {
		if !slices.Contains(got.Unknown, want) {
			t.Fatalf("expected %q in Unknown, got %v", want, got.Unknown)
		}
	}
}
