package daemon

import (
	"context"
	"log"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/workflowlaunch"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/task"
	"github.com/sainteye/clawdline/internal/domain/work"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
	"github.com/sainteye/clawdline/skills"
)

// OrchestratorBroker is the broker the coordination route modules bind to.
func OrchestratorBroker(s *Server) *orchestrator.Broker {
	return s.broker
}

// runs is this server's run keeper.
func runs(s *Server) *app.Runs {
	return s.ext.runs
}

// issueRun records the run of a message a person just had typed into sess.
// The bytes are already typed, so a run that could not be recorded is
// logged and the send still succeeds; the session then has no run to relay
// that message under, which is the refusal side, never the believing one.
func issueRun(s *Server, ctx context.Context, r *http.Request, sess session.Session, text string) {
	if s.store == nil {
		return
	}
	if _, err := runs(s).Issue(context.WithoutCancel(ctx), sess, httptransport.PersonPrincipal(r), text); err != nil {
		log.Printf("runs: the run of a message to %s was not recorded: %v", sess.ID, err)
	}
}

// relayRun is the run a session's relay names, found and checked as a
// relay's run; nil for a write a person made as themselves. Its refusals are
// the board's (*app.WorkError), answered by the route that asked.
func relayRun(s *Server, ctx context.Context, id string) (*work.Run, error) {
	if id == "" {
		return nil, nil
	}
	if s.store == nil {
		return nil, &app.WorkError{Status: http.StatusServiceUnavailable, Code: "store_unavailable",
			Message: "This daemon keeps no runs."}
	}
	run, err := runs(s).Relay(ctx, id)
	if err != nil {
		return nil, err
	}
	return &run, nil
}

// owed is what every session on the machine still owes, against one reading of
// the sessions: the broker's pending landings, each named against the terminal
// its root is in now (orchestrator.Owed). The session list, the close action
// and this route all ask it, so a row that reads blocked is the close that
// refuses, for the same reason.
func owed(s *Server, ctx context.Context, sessions []session.Session) ([]task.Obligation, error) {
	return s.broker.Owed(ctx, sessions)
}

func machineCoordinator(s *Server) *app.Coordinator {
	return &app.Coordinator{
		Store:           s.store,
		MachineStateDir: s.cfg.Dir,
		Read: func(ctx context.Context) session.Inventory {
			return s.reading(ctx)
		},
		ProcessStart: ownrecords.ProcessStart,
		Broker:       s.broker,
	}
}

func CloseTaskResources(s *Server) error {
	if s == nil || s.broker == nil || s.broker.TaskLedger == nil || s.broker.Resources.Managed == nil {
		return nil
	}
	return s.broker.ResourceService().Close()
}

func orchestratorHooks(s *Server) daemonports.OrchestratorHooks {
	if s.ext == nil {
		return daemonports.OrchestratorHooks{}
	}
	return s.ext.orchestrator
}

func startCoordinator(s *Server, w http.ResponseWriter, r *http.Request, assistant string) {
	if start := orchestratorHooks(s).StartCoordinator; start != nil {
		start(w, r, assistant)
		return
	}
	httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "store_unavailable", "The machine coordinator is unavailable.")
}

func prepareWorkflow(s *Server, ctx context.Context, root, resume, parent string) (workflowlaunch.Prepared, error) {
	return prepareWorkflowForAudience(s, ctx, root, resume, parent, projects.AudienceRoot)
}

func prepareWorkflowForAudience(s *Server, ctx context.Context, root, resume, parent string, audience projects.LaunchAudience) (workflowlaunch.Prepared, error) {
	if prepare := orchestratorHooks(s).PrepareWorkflow; prepare != nil {
		return prepare(ctx, root, resume, parent, audience)
	}
	return (workflowlaunch.Service{Store: s.store, Dir: s.cfg.Dir, Resolve: skills.ResolveWorkflow}).PrepareForAudience(ctx, root, resume, parent, audience)
}

func fillWorkflowInfo(s *Server, ctx context.Context, item session.Session, info *contract.SessionInfo) {
	if fill := orchestratorHooks(s).FillWorkflowInfo; fill != nil {
		fill(ctx, item, info)
		return
	}
	info.Workflow = &contract.SessionWorkflow{State: "legacy_unsnapshotted"}
}

// OrchestratorRuns shares the run keeper used by sends, reads, and work relays.
func OrchestratorRuns(s *Server) *app.Runs {
	if s.store == nil {
		return nil
	}
	return runs(s)
}

// NameOrchestratorHandoff supplies smart names to untitled milestone handoffs.
func NameOrchestratorHandoff(s *Server, h brokerstate.Handoff) {
	nameUntitledHandoff(s, h)
}

// OpenMachineSession opens a Session using the same terminal path as ordinary starts.
func OpenMachineSession(s *Server, ctx context.Context, inv session.Inventory, workspace, assistant string) (app.Started, error) {
	starter := starter(s, inv)
	place := projects.Place{Path: workspace}
	if projects.OwnedAssistant(assistant) {
		row, err := openOwnedAssistant(s, ctx, starter, place, "", "", nil, assistant)
		return app.Started{ID: row.ID, Backend: string(row.Backend)}, err
	}
	return starter.Start(ctx, place, assistant, "", "", "")
}

// ServeOrchestratorSessionSubroute handles core Session actions on the orchestrator prefix.
func ServeOrchestratorSessionSubroute(s *Server, w http.ResponseWriter, r *http.Request, id, action string) {
	// The to-do list is named by conversation id, not by terminal (todos.go).
	if action == "todos" && r.Method == http.MethodGet {
		sessionTodos(s, w, r, id)
		return
	}
	// Smart naming for the Session that asks (`clawdline session smart-title`):
	// the same turn as Session info's button, which a paired device reaches
	// through /v1/sessions/<id>/smart-title. An agent's token cannot use that
	// route, so a Session told to "use smart naming" had no way to.
	if action == "smart-title" && r.Method == http.MethodPost {
		if title := sessionFeaturesHooks(s).MachineTitleRoute; title != nil {
			title(w, r, id)
		} else {
			httptransport.WriteNoSuchRoute(w, r)
		}
		return
	}
	if action != "complete" || r.Method != http.MethodPost {
		httptransport.WriteNoSuchRoute(w, r)
		return
	}
	if s.lifecycle == nil {
		httptransport.WriteNoSuchRoute(w, r)
		return
	}
	s.lifecycle.SessionDelivery(w, r, id)
}

// itemLandings is GET /v1/orchestrator/landings?work_id=<item>: every landing
// recorded for one Board item, read by the same code and projected by the
// same function as the item's own `landings`.
func itemLandings(s *Server, w http.ResponseWriter, r *http.Request, id string) {
	if !daemonports.IsWorkID(id) {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "invalid_work_id", "work_id names no Board item id.")
		return
	}
	rows, err := workV2(s).ItemLandings(r.Context(), id)
	if err != nil {
		daemonports.WriteWorkV2Error(w, err)
		return
	}
	out := contract.ItemLandingList{WorkID: id, Landings: daemonports.RecordedLandingsWire(rows), At: time.Now().Unix()}
	if out.Landings == nil {
		out.Landings = []contract.RecordedLanding{}
	}
	httptransport.WriteJSON(w, out)
}

// StartBroker starts the coordination beat bound by the daemon.
func (s *Server) StartBroker(ctx context.Context) {
	if start := orchestratorHooks(s).StartBroker; start != nil {
		start(ctx)
	}
}

// StartWorkGateCoordinator starts the coordinator bound by the daemon.
func (s *Server) StartWorkGateCoordinator(ctx context.Context) {
	if start := orchestratorHooks(s).StartWorkGateCoordinator; start != nil {
		start(ctx)
	}
}
