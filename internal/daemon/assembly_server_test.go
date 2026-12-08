package daemon

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/daemon/sessions"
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
