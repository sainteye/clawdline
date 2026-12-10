package daemon

import (
	"context"
	"errors"
	"log"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/workflowlaunch"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	orchmodel "github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/task"
	"github.com/sainteye/clawdline/internal/domain/work"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
	"github.com/sainteye/clawdline/skills"
)

func (a *orchestratorAssembly) runs() *app.Runs {
	return a.ext.runs
}

func (a *orchestratorAssembly) runsOrNil() *app.Runs {
	if a.host.storeHandle() == nil {
		return nil
	}
	return a.runs()
}

// issueRun records the run of a message a person just had typed into sess.
// The bytes are already typed, so a run that could not be recorded is
// logged and the send still succeeds; the session then has no run to relay
// that message under, which is the refusal side, never the believing one.
func (a *orchestratorAssembly) issueRun(ctx context.Context, r *http.Request, sess session.Session, text string) {
	if a.host.storeHandle() == nil {
		return
	}
	if _, err := a.runs().Issue(context.WithoutCancel(ctx), sess, httptransport.PersonPrincipal(r), text); err != nil {
		log.Printf("runs: the run of a message to %s was not recorded: %v", sess.ID, err)
	}
}

// relayRun is the run a session's relay names, found and checked as a
// relay's run; nil for a write a person made as themselves. Its refusals are
// the board's (*app.WorkError), answered by the route that asked.
func (a *orchestratorAssembly) relayRun(ctx context.Context, id string) (*work.Run, error) {
	if id == "" {
		return nil, nil
	}
	if a.host.storeHandle() == nil {
		return nil, &app.WorkError{Status: http.StatusServiceUnavailable, Code: "store_unavailable",
			Message: "This daemon keeps no runs."}
	}
	run, err := a.runs().Relay(ctx, id)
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
func (a *orchestratorAssembly) owed(ctx context.Context, sessions []session.Session) ([]task.Obligation, error) {
	return a.host.brokerHandle().Maintenance.Owed(ctx, sessions)
}

func (a *orchestratorAssembly) liveSession(ctx context.Context, conversation string) (session.Session, error) {
	broker := a.host.brokerHandle()
	if broker == nil {
		return session.Session{}, errors.New("session registry unavailable")
	}
	return broker.LiveSession(ctx, conversation)
}

func (a *orchestratorAssembly) readTaskRecord(ctx context.Context, id string) (brokerstate.Record, error) {
	record, _, err := a.host.brokerHandle().Ledger.Record(ctx, id)
	return record, err
}

func (a *orchestratorAssembly) openRootAssignment(ctx context.Context, key string, req brokerstate.RootAssignmentRequest) (orchmodel.RootAssignment, bool, error) {
	return a.host.brokerHandle().Coordination.OpenRootAssignment(ctx, key, req)
}

func (a *orchestratorAssembly) machineCoordinator() *app.Coordinator {
	var broker *app.CoordinatorBroker
	if b := a.host.brokerHandle(); b != nil {
		broker = &app.CoordinatorBroker{}
		if b.Ledger != nil {
			broker.Ledger = b.Ledger
		}
		if b.Maintenance != nil {
			broker.Maintenance = b.Maintenance
		}
		if b.Coordination != nil {
			broker.Coordination = b.Coordination
		}
	}
	return &app.Coordinator{
		Store:           a.host.storeHandle(),
		MachineStateDir: a.host.config().Dir,
		Read:            func(ctx context.Context) session.Inventory { return a.host.sessionProviders().Reading(ctx) },
		ProcessStart:    ownrecords.ProcessStart,
		Broker:          broker,
	}
}

func (a *orchestratorAssembly) closeTaskResources() error {
	broker := a.host.brokerHandle()
	if broker == nil || broker.Ledger == nil || broker.Ledger.Resources.Managed == nil {
		return nil
	}
	return broker.ResourceService().Close()
}

func (a *orchestratorAssembly) prepareWorkflow(ctx context.Context, root, resume, parent string) (workflowlaunch.Prepared, error) {
	return a.prepareWorkflowForAudience(ctx, root, resume, parent, projects.AudienceRoot)
}

func (a *orchestratorAssembly) prepareWorkflowForAudience(ctx context.Context, root, resume, parent string, audience projects.LaunchAudience) (workflowlaunch.Prepared, error) {
	if a.ext != nil && a.ext.orchestrator.PrepareWorkflow != nil {
		return a.ext.orchestrator.PrepareWorkflow(ctx, root, resume, parent, audience)
	}
	return (workflowlaunch.Service{Store: a.host.storeHandle(), Dir: a.host.config().Dir, Resolve: skills.ResolveWorkflow}).PrepareForAudience(ctx, root, resume, parent, audience)
}

func (a *orchestratorAssembly) openMachineSession(ctx context.Context, inv session.Inventory, workspace, assistant string) (app.Started, error) {
	st := a.sessions.starter(inv)
	place := projects.Place{Path: workspace}
	if projects.OwnedAssistant(assistant) {
		row, err := a.integrations.openOwnedAssistant(ctx, st, place, "", "", nil, assistant)
		return app.Started{ID: row.ID, Backend: string(row.Backend)}, err
	}
	return st.Start(ctx, place, assistant, "", "", "")
}

func (a *orchestratorAssembly) serveSessionSubroute(w http.ResponseWriter, r *http.Request, id, action string) {
	// The to-do list is named by conversation id, not by terminal (todos.go).
	if action == "todos" && r.Method == http.MethodGet {
		if a.ext != nil && a.ext.work.SessionTodos != nil {
			a.ext.work.SessionTodos(w, r, id)
		} else {
			httptransport.WriteNoSuchRoute(w, r)
		}
		return
	}
	// Smart naming for the Session that asks (`clawdline session smart-title`):
	// the same turn as Session info's button, which a paired device reaches
	// through /v1/sessions/<id>/smart-title. An agent's token cannot use that
	// route, so a Session told to "use smart naming" had no way to.
	if action == "smart-title" && r.Method == http.MethodPost {
		if a.ext != nil && a.ext.sessionFeatures.MachineTitleRoute != nil {
			a.ext.sessionFeatures.MachineTitleRoute(w, r, id)
		} else {
			httptransport.WriteNoSuchRoute(w, r)
		}
		return
	}
	if action != "complete" || r.Method != http.MethodPost {
		httptransport.WriteNoSuchRoute(w, r)
		return
	}
	lc := a.host.lifecycleSvc()
	if lc == nil {
		httptransport.WriteNoSuchRoute(w, r)
		return
	}
	lc.SessionDelivery(w, r, id)
}

// itemLandings is GET /v1/orchestrator/landings?work_id=<item>: every landing
// recorded for one Board item, read by the same code and projected by the
// same function as the item's own `landings`.
func (a *orchestratorAssembly) itemLandings(w http.ResponseWriter, r *http.Request, id string) {
	if !daemonports.IsWorkID(id) {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "invalid_work_id", "work_id names no Board item id.")
		return
	}
	rows, err := a.work.workV2().ItemLandings(r.Context(), id)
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
	if s.ext != nil && s.ext.orchestrator.StartBroker != nil {
		s.ext.orchestrator.StartBroker(ctx)
	}
}

// StartWorkGateCoordinator starts the coordinator bound by the daemon.
func (s *Server) StartWorkGateCoordinator(ctx context.Context) {
	if s.ext != nil && s.ext.orchestrator.StartWorkGateCoordinator != nil {
		s.ext.orchestrator.StartWorkGateCoordinator(ctx)
	}
}
