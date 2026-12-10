package orchestratorhttp

import (
	"context"
	"errors"
	"log"
	"os"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/brokerfs"
	"github.com/sainteye/clawdline/internal/adapters/git"
	"github.com/sainteye/clawdline/internal/adapters/limits"
	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/adapters/terminal"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/orchestrator/beatsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// outboxFault is CLAWDLINE_NEXT_OUTBOX_FAULT: the name of an effect point
// (orchestrator effects.go — "committed", "started") at which this daemon
// kills itself, so that "the process died after the commit and before the
// effect" can be made to happen on the real daemon rather than argued about.
// Unset in every ordinary run.
func outboxFault() func(point string, e ledger.Effect) {
	want := os.Getenv("CLAWDLINE_NEXT_OUTBOX_FAULT")
	if want == "" {
		return nil
	}
	return func(point string, e ledger.Effect) {
		if point != want {
			return
		}
		log.Printf("orchestrator: CLAWDLINE_NEXT_OUTBOX_FAULT=%s: killing this daemon at effect %d", point, e.ID)
		if self, err := os.FindProcess(os.Getpid()); err == nil {
			_ = self.Kill()
		}
		select {}
	}
}

// NewBroker constructs the broker and binds the daemon-owned adapters.
func (s *Service) NewBroker(st *store.Store, dir string, port int, bind func(*orchestrator.Broker)) *orchestrator.Broker {
	b := orchestrator.New(orchestrator.Config{
		Ledger: &brokerstate.TaskLedger{
			Store: daemonports.NewBrokerStoreRepos(st),
			Resources: resourcesvc.Service{
				Projects:       projects.BrokerProjects{},
				FS:             brokerfs.Resources{},
				Tasks:          taskdir.New(dir),
				Git:            git.New(),
				AsyncAdmission: true,
				ReclaimAuto:    os.Getenv("CLAWDLINE_NEXT_RECLAIM") != "off",
				ReclaimGrace:   reclaimGrace(),
			},
			Outbox: outboxsvc.Service[brokerstate.Record]{
				EffectFault: outboxFault(),
				// A scheduled Codex conversation leaves its list after its tab
				// closes when the schedule asks for archiving.
				ArchiveConversation: func(ctx context.Context, assistant, conversation string) error {
					if assistant != projects.AssistantCodex {
						return errors.New("archiving is supported for Codex conversations only")
					}
					return projects.CodexArchive(ctx, conversation)
				},
			},
			Dir: dir,
		},
		Bots: &botsvc.Service[brokerstate.Record]{BotPresence: &orchestrator.BotPresence{}},
		Dispatch: dispatchsvc.LaunchOptions{
			SquadActorRequired:   true,
			AssistantQuotas:      s.assistantQuotas,
			TerminalCapabilities: terminal.NewLauncher().Capabilities,
			Lanes:                app.TerminalLanes(),
			Port:                 port,
			MaxChildren:          brokerMaxChildren(dir),
		},
		Beat: beatsvc.Options{
			Fault: beatFault(),
		},
		Host: brokerstate.SessionHost{
			Settings:  SettingsPort{StateDir: dir},
			Processes: ProcessPort{},
			Language:  daemonports.AgentLanguage(dir),
		},
		Coordination: dispatchsvc.CoordinationOptions{
			LeaseLine: int(httptransport.CapacityLimit(capacity.LeasesQueue)),
			OpenWaits: int(httptransport.CapacityLimit(capacity.WaitsOpen)),
		},
	})

	if bind != nil {
		bind(b)
	}
	if err := b.ResourceService().Enable(b.Ledger.Dir); err != nil {
		log.Print("task resources: ownership root unavailable; new heavy work remains fenced")
	}
	return b
}

// brokerDefaultModel reads one assistant's machine-wide launch default. A
// broken or hand-edited invalid value is provider default, never a failed
// launch; the settings route refuses such a value before it reaches the file.
func brokerDefaultModel(dir, assistant string) string {
	values, err := nextconfig.Open(dir).Read()
	if err != nil {
		return ""
	}
	return nextconfig.DefaultModel(values, assistant)
}

// claudeSetsLanguage is whether the person's Claude Code settings file names a
// response language. A home that cannot be found counts as one that does, so
// nothing is overridden on a guess.
func claudeSetsLanguage() bool {
	path, err := projects.ClaudeSettingsPath()
	if err != nil {
		return true
	}
	return projects.ClaudeSetsLanguage(path)
}

// brokerChildLinger is the `orchestrator_child_linger` setting in seconds;
// -1 leaves a finished child open for good, and absent is the Swift app's
// three minutes.
func brokerChildLinger(dir string) time.Duration {
	values, err := nextconfig.Open(dir).Read()
	if err == nil {
		if n, ok := values.Number("orchestrator_child_linger"); ok {
			if n < 0 {
				return -1
			}
			return time.Duration(n) * time.Second
		}
	}
	return beatsvc.LingerDefault
}

// AutoCompactWindow reads the `claude_auto_compact_window` setting: the
// window Claude sessions this daemon opens compact at, 0 for none. Absent,
// unreadable or not a whole number is none, the setting's default; the broker
// reads a value out of range as none too.
func AutoCompactWindow(dir string) int64 {
	values, err := nextconfig.Open(dir).Read()
	if err != nil {
		return 0
	}
	n, ok := values.Number("claude_auto_compact_window")
	if !ok || n != float64(int64(n)) {
		return 0
	}
	return int64(n)
}

// reclaimGrace is CLAWDLINE_NEXT_RECLAIM_GRACE, for a disposable daemon's
// walk of the sweep: a Go duration, where "0s" is no grace at all. Unset is
// the broker's default of twenty-four hours.
func reclaimGrace() time.Duration {
	raw := os.Getenv("CLAWDLINE_NEXT_RECLAIM_GRACE")
	if raw == "" {
		return 0
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d < 0 {
		log.Printf("orchestrator: CLAWDLINE_NEXT_RECLAIM_GRACE=%q is not a duration; the default grace stands", raw)
		return 0
	}
	if d == 0 {
		return -1
	}
	return d
}

// dispatchPolicy is this Mac's house rules, read at every dispatch so that a
// person editing them does not have to restart anything: the base and the
// person's local file, apart, because only the broker's composition knows
// which of the two may be cut (orchestrator.ComposePolicy, D23 ①).
//
// The base is this daemon's own, shipped in the repository and projected into
// its directory at start (orchestrator.ProjectPolicy, D23 ③). The local file
// is the person's and is never written here. The retired Swift app's copy
// under ~/.config/clawdline is no longer a fallback (docs/cutover.md §7). A
// file that cannot be read is an empty one, which was the Swift app's reading
// too: the policy is advice to a child.
func dispatchPolicy(dir string) (base, local string) {
	base, local, _ = dispatchsvc.ReadPolicy(dir)
	return base, local
}

func brokerMaxChildren(dir string) int {
	values, err := nextconfig.Open(dir).Read()
	if err == nil {
		if n, ok := values.Number("orchestrator_max_children"); ok && n > 0 {
			return int(n)
		}
	}
	return 5
}

// StartBroker runs the beat that collects results and pumps notices, under
// the supervisor that recovers it when it panics (orchestrator/observe.go).
//
// It is started by the daemon rather than by the first request, because a child
// that finished while nobody was looking has still finished, and its root is
// waiting for a line in its own tab.
func (s *Service) StartBroker(ctx context.Context) {
	rt := s.snapshot()
	if rt.Broker == nil {
		return
	}
	dir := rt.StateDir
	// The shipped house rules, where a person can read them (D23 ③).
	if wrote, err := dispatchsvc.ProjectPolicy(dir); err != nil {
		log.Printf("orchestrator: the dispatch policy could not be projected into %s: %v", dir, err)
	} else if wrote {
		log.Printf("orchestrator: projected the shipped dispatch policy into %s", dir)
	}
	tick := 5 * time.Second
	if v := os.Getenv("CLAWDLINE_NEXT_BEAT"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			tick = d
		}
	}
	// A Board assignment whose Root was settled while no daemon listened.
	if settle := rt.SettleAssignments; settle != nil {
		go settle(ctx)
	}
	go rt.Broker.Beat.Run(ctx, tick, nil)
	// A Session's own close waiting for its turn to end, on the same beat;
	// a pass with nothing waiting reads nothing.
	if closeScheduled := rt.RunScheduledCloses; closeScheduled != nil {
		go closeScheduled(ctx, tick)
	}
	if closeWork := rt.RunWorkAutoClose; closeWork != nil {
		go closeWork(ctx, tick)
	}
}

// StartWorkGateCoordinator starts after StartBroker so every durable checker
// intent has a running broker to reconcile with. One pass is bounded by the
// contract; errors delay only the next tick and never discard a due row.
func (s *Service) StartWorkGateCoordinator(ctx context.Context) {
	rt := s.snapshot()
	if rt.Broker == nil {
		return
	}
	gateBroker := &app.WorkGateBroker{}
	if rt.Broker.Ledger != nil {
		gateBroker.Ledger = rt.Broker.Ledger
	}
	if rt.Broker.Dispatch != nil {
		gateBroker.Dispatch = rt.Broker.Dispatch
	}
	if rt.Broker.Coordination != nil {
		gateBroker.Coordination = rt.Broker.Coordination
	}
	coordinator := &app.WorkGateCoordinator{Store: daemonports.NewWorkV2Repository(rt.Store), Broker: gateBroker,
		SendFeedback: rt.SendGateFeedback,
		OwnerLive:    rt.GateOwnerLive,
		NotifyUser: func(ctx context.Context, title, body string) error {
			_, err := rt.Broker.MachineNotify(ctx, title, body, "")
			return err
		}}
	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			if _, err := coordinator.Pass(ctx); err != nil && !errors.Is(err, context.Canceled) {
				log.Printf("verification coordinator: %v", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

func (s *Service) assistantQuotas(now time.Time) ([]brokerstate.AssistantQuotaSnapshot, error) {
	rows := make([]brokerstate.AssistantQuotaSnapshot, 0, len(limits.Assistants))
	for _, id := range limits.Assistants {
		q := s.quota(id, now)
		row := brokerstate.AssistantQuotaSnapshot{
			ID: id, Label: assistantLabel(id), Installed: q.Installed,
			Availability: string(q.Availability), ObservedAt: q.ObservedAt,
			Stale: q.Stale, ResetsAt: q.ResetsAt, Detail: q.Detail,
			LastKnown: string(q.LastKnown), UnknownReason: string(q.Reason),
			Windows: []brokerstate.AssistantQuotaWindow{},
		}
		if q.ObservedAt != nil {
			row.AgeSeconds = daemonports.AgeSeconds(*q.ObservedAt, now)
		}
		if q.FreshFor > 0 {
			fresh := q.FreshFor
			row.FreshForSeconds = &fresh
		}
		for _, window := range q.Windows {
			row.Windows = append(row.Windows, brokerstate.AssistantQuotaWindow{
				Name: window.Name, UsedPercent: window.UsedPercent,
				ResetsAt: window.ResetsAt, Hit: window.Hit,
			})
		}
		rows = append(rows, row)
	}
	return rows, nil
}
