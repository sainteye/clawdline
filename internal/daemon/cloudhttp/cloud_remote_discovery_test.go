package cloudhttp

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/brokerfs"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/agenthandoff"
	"github.com/sainteye/clawdline/internal/domain/session"
	cloudtransport "github.com/sainteye/clawdline/internal/transport/cloud"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

type peerMessageFixture struct {
	routes   *routeHarness
	current  bool
	messages []string
}

type peerMachineLine struct{}

func (peerMachineLine) Status() cloudtransport.Status {
	return cloudtransport.Status{Enabled: true, MachineID: "target-machine"}
}

func peerMessageService(t *testing.T) (*Service, *peerMessageFixture, agenthandoff.Request) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	s := New(Options{StateDir: dir})
	f := &peerMessageFixture{routes: newRouteHarness(t, s), current: true}
	httptransport.SetCloudLine(dir, peerMachineLine{})
	t.Cleanup(func() { httptransport.SetCloudLine(dir, nil) })
	item := session.Session{ID: "%19", Assistant: session.AssistantCodex, Backend: session.BackendTmux,
		PID: 1, State: session.StateIdle, ConversationID: "10000000-0000-4000-8000-000000000001",
		Observation: session.Observation{Freshness: session.FreshnessCurrent}}
	target := agenthandoff.Endpoint{MachineID: "target-machine", SessionID: item.ID, ExecutionGeneration: strings.Repeat("a", 32)}
	broker := orchestrator.New(orchestrator.Config{
		Ledger: &brokerstate.TaskLedger{
			Store:     daemonports.NewBrokerStoreRepos(st),
			Resources: resourcesvc.Service{Projects: projects.BrokerProjects{}, FS: brokerfs.Resources{}},
			Dir:       dir,
		},
		Host: brokerstate.SessionHost{
			Live: func(context.Context) []session.Session {
				return []session.Session{item}
			},
			TerminalIO: &brokerstate.TerminalPortFuncs{
				OnType: func(_ context.Context, terminal, text string) error {
					if terminal != item.ID {
						t.Fatalf("woke %s, want %s", terminal, item.ID)
					}
					f.messages = append(f.messages, text)
					return nil
				},
			},
		},
	})
	s.BindRuntime(Runtime{
		Store:  st,
		Broker: &BrokerPort{Ledger: broker.Ledger, Actions: broker},
		AdmitExecution: func(_ context.Context, machine, id, generation string) error {
			if f.current && machine == target.MachineID && id == target.SessionID && generation == target.ExecutionGeneration {
				return nil
			}
			return errors.New("execution_generation_changed")
		},
		FreshReading: func(context.Context) session.Inventory {
			return session.Inventory{Sessions: []session.Session{item}}
		},
		ObserveExecutions: func(context.Context, session.Inventory, []session.Session) map[string]string {
			if f.current {
				return map[string]string{item.ID: target.ExecutionGeneration}
			}
			return nil
		},
	})
	return s, f, agenthandoff.Request{RequestID: "message-1", Kind: agenthandoff.Message, GrantID: "pair-1",
		Source: agenthandoff.Endpoint{MachineID: "source-machine", SessionID: "%20", ExecutionGeneration: strings.Repeat("b", 32)}, Target: target}
}

func TestPairedMessageWakesTheExactSessionOnceAndReadsItsExactInbox(t *testing.T) {
	s, f, request := peerMessageService(t)
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		if err := s.PeerExecute(ctx, request, []byte("continue the task")); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.messages) != 1 || !strings.Contains(f.messages[0], "clawdline remote inbox message-1") {
		t.Fatalf("wake: %v", f.messages)
	}
	read := func() *httptest.ResponseRecorder {
		return f.routes.do(http.MethodGet, "/v1/remote/inbox/message-1?session_id=%2519", f.routes.local, "")
	}
	if rec := read(); rec.Code != 200 || !strings.Contains(rec.Body.String(), "continue the task") {
		t.Fatalf("read: %d %s", rec.Code, rec.Body.String())
	}
	f.current = false
	if rec := read(); rec.Code == 200 || strings.Contains(rec.Body.String(), "continue the task") {
		t.Fatalf("stale read: %d %s", rec.Code, rec.Body.String())
	}
	if err := s.PeerExecute(ctx, request, []byte("continue the task")); err == nil {
		t.Fatal("stale target received a wake")
	}
	if len(f.messages) != 1 {
		t.Fatalf("stale target woke: %v", f.messages)
	}
}

func TestPairedMessageDoesNotRepeatAnUncertainComposerEffect(t *testing.T) {
	s, _, request := peerMessageService(t)
	attempts := 0
	s.runtime.Broker.Actions.(*orchestrator.Broker).Host.TerminalIO = &brokerstate.TerminalPortFuncs{
		OnType: func(context.Context, string, string) error {
			attempts++
			return errors.New("connection lost after typing")
		},
	}
	for i := 0; i < 2; i++ {
		if err := s.PeerExecute(context.Background(), request, []byte("continue")); err == nil {
			t.Fatal("uncertain delivery claimed success")
		}
	}
	if attempts != 1 {
		t.Fatalf("uncertain effect retried %d times", attempts)
	}
}
