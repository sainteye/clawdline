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
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func TestDeliveredChildCanAcceptThroughHTTPAfterWaitingForApproval(t *testing.T) {
	const id = "d1a10008-0000-4000-8000-000000000008"
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	broker := orchestrator.New(orchestrator.Config{
		Ledger: &brokerstate.TaskLedger{
			Store:     daemonports.NewBrokerStoreRepos(st),
			Resources: resourcesvc.Service{Projects: projects.BrokerProjects{}, FS: brokerfs.Resources{}, Tasks: taskdir.New(dir)},
			Dir:       dir,
		},
	})
	s := New(Runtime{Broker: broker})
	const screen = "Bash command\nclawdline task accept\n\nDo you want to proceed?\n❯ 1. Yes\n  2. No\nEnter to confirm · Esc to cancel\n"
	pane := session.Session{ID: "%71", Backend: session.BackendTmux, Assistant: session.AssistantClaude, State: session.StateWorking}
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	broker.Ledger.Clock = func() time.Time { return now }
	broker.Beat.Reading = func(context.Context) session.Inventory {
		return session.Inventory{Complete: true, Sources: map[string]bool{"tmux": true}, Sessions: []session.Session{pane}}
	}
	typed := 0
	broker.Host.TerminalIO = &brokerstate.TerminalPortFuncs{
		OnScreen: func(context.Context, string) (string, bool) { return screen, true },
		OnType:   func(context.Context, string, string) error { typed++; return nil },
	}
	r := brokerstate.Record{Protocol: brokerstate.Protocol, ID: id, Kind: "custom", Assistant: "claude",
		Title: "Wait for tool approval", State: model.StateSpawning, Claims: []string{},
		ProjectDir: t.TempDir(), CreatedAt: now, SpawnedAt: now, TimeoutMinutes: 60,
		ChildTerminalID: pane.ID, ChildBackend: "tmux"}
	if _, err := st.Tasks.Broker.CreateBrokerTask(context.Background(), ledger.BrokerRow{ID: id, Project: r.ProjectDir,
		Assistant: r.Assistant, State: string(r.State), CreatedAt: now, UpdatedAt: now,
		SecretHash: brokerstate.HashSecret("fixture-secret"), Record: r.Encode()}, nil); err != nil {
		t.Fatal(err)
	}
	// Use real loopback HTTP and the production lifecycle handlers. The task
	// secret is checked by acceptance; no native provider or model is started.
	handler, gate, err := daemonports.NewRouter(config.Config{Dir: dir}, s)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gate.Close)
	machineToken, err := gate.MachineToken()
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	defer server.Close()
	now = now.Add(5 * time.Minute)
	broker.Beat.Pass(context.Background())
	check := func(want string) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL+"/v1/orchestrator/tasks/"+id, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set(beatsvc.HeaderMachine, machineToken)
		response, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		var detail struct {
			Task struct {
				State string `json:"state"`
			} `json:"task"`
		}
		if err := json.NewDecoder(response.Body).Decode(&detail); err != nil || response.StatusCode != 200 || detail.Task.State != want {
			t.Fatalf("task HTTP read: status=%d state=%q error=%v; want %q", response.StatusCode, detail.Task.State, err, want)
		}
	}
	check("spawning")
	for _, secret := range []string{"wrong-secret", "fixture-secret"} {
		req, err := http.NewRequest(http.MethodPost, server.URL+"/v1/orchestrator/tasks/"+id+"/accepted", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-Clawdline-Task-Secret", secret)
		response, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if secret == "wrong-secret" {
			if response.StatusCode < 400 {
				t.Fatalf("wrong secret accepted: %d", response.StatusCode)
			}
			check("spawning")
		} else if response.StatusCode != http.StatusOK {
			t.Fatalf("signed acceptance: %d", response.StatusCode)
		}
	}
	check("briefed")
	if typed != 0 {
		t.Fatalf("broker typed %d times", typed)
	}
}
