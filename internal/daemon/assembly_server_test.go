package daemon

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/daemon/sessions"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func TestDaemonCloseCancelsWorkersAndClosesStoreOnce(t *testing.T) {
	cfg := config.Config{Dir: t.TempDir()}
	sess := sessions.New(sessions.Options{StateDir: cfg.Dir})
	started := make(chan struct{})
	done := make(chan struct{})
	srv, err := newAssembly(cfg, &featureBindings{
		sessions: sess,
		sessionFeatures: daemonports.SessionFeaturesHooks{
			StartWaiting: func(ctx context.Context) {
				close(started)
				<-ctx.Done()
				close(done)
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	reader := srv.store.DB().Reader()
	closeErr := errors.New("module cleanup failed")
	var closes int
	srv.Server = httptransport.New(cfg, httptransport.WithCloseHook("test module", func() error {
		closes++
		if srv.BackgroundContext().Err() != context.Canceled {
			t.Error("module cleanup started before worker cancellation")
		}
		if err := reader.PingContext(t.Context()); err != nil {
			t.Errorf("module cleanup could not use its store: %v", err)
		}
		return closeErr
	}))
	t.Cleanup(func() { _ = sess.Close(); _ = srv.Close() })
	srv.StartWaiting(srv.BackgroundContext())
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("waiting worker did not start")
	}
	if err := srv.Close(); !errors.Is(err, closeErr) {
		t.Fatalf("Close() = %v, want module error", err)
	}
	if err := srv.Close(); !errors.Is(err, closeErr) || closes != 1 {
		t.Fatalf("second Close() = %v with %d module calls, want original error and one call", err, closes)
	}
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("waiting worker did not exit")
	}
	if err := reader.PingContext(t.Context()); err == nil {
		t.Fatal("store still accepts queries after Close")
	}
}

type stubAntigravityLifecycle struct {
	daemonports.AntigravityService
	started int
	closed  int
}

func (s *stubAntigravityLifecycle) Start(context.Context) { s.started++ }
func (s *stubAntigravityLifecycle) Close() error          { s.closed++; return nil }

func TestStartAntigravityRuntimeStopClosesStartedInstanceEvenWhenCleared(t *testing.T) {
	first := &stubAntigravityLifecycle{}
	second := &stubAntigravityLifecycle{}
	srv := &Server{ext: &featureBindings{antigravity: first}}

	stop := srv.StartAntigravityRuntime(t.Context())
	if first.started != 1 {
		t.Fatalf("first.started = %d, want 1", first.started)
	}
	// Clear ext.antigravity to nil: stop must not panic and must close first.
	srv.ext.antigravity = nil
	stop()
	if first.closed != 1 {
		t.Fatalf("first.closed after nil clear = %d, want 1", first.closed)
	}

	// Replace ext.antigravity with another instance: stop must close the started instance.
	srv.ext.antigravity = first
	stop2 := srv.StartAntigravityRuntime(t.Context())
	srv.ext.antigravity = second
	stop2()
	if first.closed != 2 || second.closed != 0 {
		t.Fatalf("after swap: first.closed=%d second.closed=%d, want 2 and 0", first.closed, second.closed)
	}
}

func TestReadingCallbacksTrackReplacedSessionProviders(t *testing.T) {
	cfg := config.Config{Dir: t.TempDir()}
	sessA := sessions.New(sessions.Options{StateDir: cfg.Dir})
	sessB := sessions.New(sessions.Options{StateDir: cfg.Dir})
	t.Cleanup(func() { _ = sessA.Close(); _ = sessB.Close() })
	paneOld := intSessWaitingPane("%11", "")
	paneNew := intSessWaitingPane("%22", "")
	sessA.Providers().ConfigureInventory(app.Inventory{Terminals: []ports.TerminalHost{paneOld}})
	sessB.Providers().ConfigureInventory(app.Inventory{Terminals: []ports.TerminalHost{paneNew}})

	srv, err := newAssembly(cfg, &featureBindings{sessions: sessA})
	if err != nil {
		t.Fatal(err)
	}
	srv.Server = httptransport.New(cfg)
	t.Cleanup(func() { _ = srv.Close() })

	workRT := srv.work.runtime()
	projRT := srv.projects.runtime()
	sessRT := srv.sessions.runtime()
	lcRT := srv.sessionLifecycle.runtime()
	featRT := srv.sessionLifecycle.featuresRuntime()

	// Replace SessionProviders after runtimes were bound.
	srv.SessionProviders = sessB.Providers()

	checks := []struct {
		name string
		inv  session.Inventory
	}{
		{"srv.reading", srv.reading(t.Context())},
		{"srv.freshReading", srv.freshReading(t.Context())},
		{"work.Reading", workRT.Reading(t.Context())},
		{"work.FreshReading", workRT.FreshReading(t.Context())},
		{"projects.ReadInventory", projRT.ReadInventory(t.Context())},
		{"sessions.Reading", sessRT.Reading(t.Context())},
		{"sessions.FreshReading", sessRT.FreshReading(t.Context())},
		{"lifecycle.Reading", lcRT.Reading(t.Context())},
		{"lifecycle.FreshReading", lcRT.FreshReading(t.Context())},
		{"features.FreshReading", featRT.FreshReading(t.Context())},
	}
	for _, tc := range checks {
		if len(tc.inv.Sessions) != 1 || tc.inv.Sessions[0].ID != "%22" {
			t.Errorf("%s read %+v, want single session %q", tc.name, tc.inv.Sessions, "%22")
		}
	}
}
