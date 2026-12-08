package main

import (
	"context"
	"slices"
	"sync"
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

func TestServingTeardownWaitsForTheCloudStopAndRunsOnce(t *testing.T) {
	cancelled := make(chan struct{})
	var order []string
	stop, bindCloudLineStop := newServingTeardown(func() {
		order = append(order, "hosts")
	}, func() {
		order = append(order, "cloud context")
		close(cancelled)
	}, func() {
		order = append(order, "background")
	}, func() {
		order = append(order, "modules")
	})
	var callers sync.WaitGroup
	callers.Go(stop)
	<-cancelled
	callers.Go(stop)
	bindCloudLineStop(func() { order = append(order, "cloud line") })
	callers.Wait()
	want := []string{"hosts", "cloud context", "cloud line", "background", "modules"}
	if !slices.Equal(order, want) {
		t.Fatalf("stop order = %v, want %v", order, want)
	}
}
