package main

import "sync"

// stopServing is the order every path that stops serving uses. Owned Gemini
// and Grok workers run under the Cloud context; their hosts must stop first so
// Shutdown marks a running turn for the restart continuation before that
// context kills its worker (2026-11-11, docs/antigravity-acp-client.md).
func stopServing(stopOwnedHosts, stopCloud, stopBackground, closeModules func()) {
	stopOwnedHosts()
	stopCloud()
	stopBackground()
	closeModules()
}

// newServingTeardown joins the Cloud line even if a signal arrives while it
// is starting. Cancel its parent before waiting for the stop function.
func newServingTeardown(stopOwnedHosts, stopCloud, stopBackground, closeModules func()) (stop func(), bindCloudLineStop func(func())) {
	cloudLine := make(chan func(), 1)
	stop = sync.OnceFunc(func() {
		stopServing(stopOwnedHosts, func() {
			stopCloud()
			(<-cloudLine)()
		}, stopBackground, closeModules)
	})
	return stop, func(stopLine func()) { cloudLine <- stopLine }
}
