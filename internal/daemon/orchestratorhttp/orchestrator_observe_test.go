package orchestratorhttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/brokerfs"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/orchestrator/beatsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// The open health route says the beat stopped, within three ticks of it
// stopping — the one thing the Swift app's could not say (§2.6: `ok: true`
// with the heartbeat stopped).
func TestHealthSaysTheBeatStalled(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	entered, release := make(chan struct{}), make(chan struct{})
	b := orchestrator.New(orchestrator.Config{
		Ledger: &brokerstate.TaskLedger{
			Store:     daemonports.NewBrokerStoreRepos(st),
			Resources: resourcesvc.Service{Projects: projects.BrokerProjects{}, FS: brokerfs.Resources{}, Tasks: taskdir.New(dir)},
			Dir:       dir,
		},
		Beat: beatsvc.Options{
			Fault: func(pass int64) {
				if pass == 2 {
					close(entered)
					<-release
				}
			},
		},
	})
	svc := New(Runtime{Broker: b, Store: st})
	core := daemonports.NewHTTPServer(config.Config{Dir: t.TempDir()}, httptransport.WithHealthHook(svc.PopulateHealth))
	handler := core.Handler()
	read := func() contract.Health {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7727/v1/health", nil)
		req.RemoteAddr = "127.0.0.1:12345"
		handler.ServeHTTP(rec, req)
		var h contract.Health
		if err := json.Unmarshal(rec.Body.Bytes(), &h); err != nil {
			t.Fatal(err)
		}
		if rec.Code != 200 {
			t.Fatalf("health answered %d; the answer is the JSON, not the status", rec.Code)
		}
		return h
	}
	if h := read(); !h.OK || h.Reason != "" {
		t.Fatalf("a daemon with no beat started reads %+v", h)
	}
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		b.Beat.Run(ctx, 20*time.Millisecond, nil)
	}()
	defer func() {
		cancel()
		close(release)
		<-stopped
	}()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("second heartbeat never entered its blocking fixture")
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		h := read()
		if !h.OK {
			if h.Reason != reasonBeatStalled {
				t.Fatalf("health is not ok for the wrong reason: %+v", h)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("health never said the beat stalled")
		}
		time.Sleep(10 * time.Millisecond)
	}
	diag := svc.Diagnostics(ctx)
	if !diag.Beat.Stalled || !diag.Beat.InPass || diag.Beat.Passes != 2 || diag.Store.Status != contract.BrokerStoreStatusReady {
		t.Fatalf("diagnostics = %+v", diag.Beat)
	}
}
