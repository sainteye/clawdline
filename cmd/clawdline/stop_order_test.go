package main

import (
	"context"
	"slices"
	"testing"
)

// The owned hosts must still see a live Cloud context while they stop.
func TestOwnedHostsStopWhileTheCloudContextIsStillAlive(t *testing.T) {
	cloudCtx, stopCloud := context.WithCancel(context.Background())
	var order []string
	aliveWhileHostsStopped := false
	stopServing(func() {
		aliveWhileHostsStopped = cloudCtx.Err() == nil
		order = append(order, "hosts")
	}, func() {
		stopCloud()
		order = append(order, "cloud")
	}, func() {
		order = append(order, "codegraph")
	}, func() {
		order = append(order, "modules")
	})
	if !aliveWhileHostsStopped {
		t.Fatal("the Cloud context was cancelled before the owned hosts stopped")
	}
	if !slices.Equal(order, []string{"hosts", "cloud", "codegraph", "modules"}) {
		t.Fatalf("stop order = %v", order)
	}
}
