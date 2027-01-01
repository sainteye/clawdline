package orchestratorhttp

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// The hand-over plane's routes (docs/design-decisions.md §6 W6): handoffs,
// Root Assignments, task graphs and the reclamation sweep. Every one of them
// is this machine's orchestrator token's, reads included — a handoff names
// another session's conversation, and a sweep names every checkout on the
// machine — as the Swift app's are (RemoteServer.swift:2653-2679).

func machineOnly(w http.ResponseWriter, r *http.Request) bool {
	if httptransport.MachineAuthed(r) {
		return true
	}
	httptransport.WriteAuthRefusal(w, http.StatusForbidden, "forbidden", "That needs the orchestrator token.")
	return false
}

// handoffsRoute is /v1/orchestrator/handoffs and /v1/orchestrator/handoffs/<id>.
func (s *Service) handoffsRoute(w http.ResponseWriter, r *http.Request) {
	if !machineOnly(w, r) {
		return
	}
	id := strings.Trim(strings.TrimPrefix(httptransport.RoutePath(r), "/v1/orchestrator/handoffs"), "/")
	switch {
	case id == "" && r.Method == http.MethodGet:
		list, err := s.broker().Coordination.Handoffs(r.Context())
		if err != nil {
			daemonports.WriteBrokerError(w, err)
			return
		}
		out := contract.BrokerHandoffList{Handoffs: []contract.BrokerHandoff{}, PackageRoot: s.broker().Coordination.HandoffRoot(),
			At: time.Now().Unix()}
		for _, h := range list {
			out.Handoffs = append(out.Handoffs, wireHandoff(h))
		}
		httptransport.WriteJSON(w, out)
	case id == "" && r.Method == http.MethodPost:
		var body dispatchsvc.HandoffRequest
		if !daemonports.DecodeClosed(w, r, &body, "handoff_id", "project_dir", "assistant", "model", "title",
			"from_session", "coordinator_plain_handoff", "milestone", "summary") {
			return
		}
		// Opening a tab and waiting for its prompt outlives an impatient
		// caller; a handoff stopped halfway is a tab nobody recorded.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 4*time.Minute)
		defer cancel()
		h, replayed, err := s.broker().Coordination.OpenHandoff(ctx, body)
		if err != nil {
			daemonports.WriteBrokerError(w, err)
			return
		}
		httptransport.WriteJSON(w, contract.BrokerHandoffResult{OK: true, Replayed: replayed, Handoff: wireHandoff(h)})
		if !replayed {
			if name := s.snapshot().NameHandoff; name != nil {
				go name(h)
			}
		}
	case id != "" && r.Method == http.MethodGet:
		h, err := s.broker().Coordination.HandoffByID(r.Context(), httptransport.DecodeSegment(id))
		if err != nil {
			daemonports.WriteBrokerError(w, err)
			return
		}
		httptransport.WriteJSON(w, contract.BrokerHandoffEnvelope{Handoff: wireHandoff(h)})
	default:
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "Handoffs are read with GET and opened with POST.")
	}
}

// rootAssignmentsRoute is /v1/orchestrator/root-assignments[/<id>].
func (s *Service) rootAssignmentsRoute(w http.ResponseWriter, r *http.Request) {
	if !machineOnly(w, r) {
		return
	}
	id := strings.Trim(strings.TrimPrefix(httptransport.RoutePath(r), "/v1/orchestrator/root-assignments"), "/")
	switch {
	case id == "" && r.Method == http.MethodGet:
		list, err := s.broker().Coordination.RootAssignments(r.Context())
		if err != nil {
			daemonports.WriteBrokerError(w, err)
			return
		}
		s.broker().Beat.ProjectRootCleanup(r.Context(), list)
		out := contract.BrokerRootAssignmentList{RootAssignments: []contract.BrokerRootAssignment{}, At: time.Now().Unix()}
		for _, a := range list {
			out.RootAssignments = append(out.RootAssignments, wireAssignment(a))
		}
		httptransport.WriteJSON(w, out)
	case id == "" && r.Method == http.MethodPost:
		var body brokerstate.RootAssignmentRequest
		if !daemonports.DecodeClosed(w, r, &body, "request_id", "assistant", "model", "project_dir", "label", "assignment", "persona") {
			return
		}
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 4*time.Minute)
		defer cancel()
		a, replayed, err := s.broker().Coordination.OpenRootAssignment(ctx, r.Header.Get("Idempotency-Key"), body)
		if err != nil {
			daemonports.WriteBrokerError(w, err)
			return
		}
		httptransport.WriteJSON(w, contract.BrokerRootAssignmentResult{OK: true, Replayed: replayed, RootAssignment: wireAssignment(a)})
	case id != "" && r.Method == http.MethodGet:
		a, err := s.broker().Coordination.RootAssignmentByID(r.Context(), httptransport.DecodeSegment(id))
		if err != nil {
			daemonports.WriteBrokerError(w, err)
			return
		}
		projected := []model.RootAssignment{a}
		s.broker().Beat.ProjectRootCleanup(r.Context(), projected)
		a = projected[0]
		httptransport.WriteJSON(w, contract.BrokerRootAssignmentEnvelope{RootAssignment: wireAssignment(a)})
	default:
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed",
			"Root Assignments are read with GET and opened with POST.")
	}
}

// graphsRoute is GET /v1/orchestrator/graphs: every graph this broker's tasks
// name, with each node's state as its tasks say it is now.
func (s *Service) graphsRoute(w http.ResponseWriter, r *http.Request) {
	if !machineOnly(w, r) {
		return
	}
	if r.Method != http.MethodGet {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "Graphs are read with GET.")
		return
	}
	graphs, err := s.broker().Ledger.Graphs(r.Context())
	if err != nil {
		daemonports.WriteBrokerError(w, err)
		return
	}
	out := contract.BrokerGraphList{Graphs: []contract.BrokerGraph{}, At: time.Now().Unix()}
	for _, g := range graphs {
		var wire contract.BrokerGraph
		recast(g, &wire)
		out.Graphs = append(out.Graphs, wire)
	}
	httptransport.WriteJSON(w, out)
}

// reclaimRoute is /v1/orchestrator/reclaim: GET is the last sweep and every
// standing decision; POST runs one sweep — a dry run unless the body says
// `"dry_run": false`, because the request that removes files is the one that
// has to say so.
func (s *Service) reclaimRoute(w http.ResponseWriter, r *http.Request) {
	if !machineOnly(w, r) {
		return
	}
	switch r.Method {
	case http.MethodGet:
		rows, err := s.broker().Maintenance.Reclaims(r.Context())
		if err != nil {
			daemonports.WriteBrokerError(w, err)
			return
		}
		out := contract.BrokerReclaimState{Decisions: []contract.BrokerReclaimStanding{},
			WorktreeRoot: s.broker().Ledger.WorktreeRoot(), ReclaimedRoot: s.broker().Maintenance.ReclaimedDir(), At: time.Now().Unix()}
		if last := s.broker().Maintenance.LastReclaim(); last != nil {
			rep := wireReclaim(*last)
			out.Last = &rep
		}
		for _, row := range rows {
			var evidence map[string]any
			_ = json.Unmarshal(row.Detail, &evidence)
			out.Decisions = append(out.Decisions, contract.BrokerReclaimStanding{
				Task: row.Task, Subject: contract.BrokerReclaimSubject(row.Subject),
				Outcome: contract.BrokerReclaimOutcome(row.Outcome), Reason: row.Reason, Bytes: row.Bytes,
				Since: row.FirstAt.Unix(), LastSeen: row.LastAt.Unix(), Evidence: wireEvidence(evidence),
			})
		}
		httptransport.WriteJSON(w, out)
	case http.MethodPost:
		body := struct {
			DryRun *bool `json:"dry_run"`
		}{}
		if r.ContentLength != 0 && !daemonports.DecodeClosed(w, r, &body, "dry_run") {
			return
		}
		dry := body.DryRun == nil || *body.DryRun
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 10*time.Minute)
		defer cancel()
		rep, err := s.broker().Maintenance.Reclaim(ctx, dry)
		if err != nil {
			daemonports.WriteBrokerError(w, err)
			return
		}
		httptransport.WriteJSON(w, wireReclaim(rep))
	default:
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "The sweep is read with GET and run with POST.")
	}
}

// recast moves a value into its contract type through the JSON both spell
// the same way. The broker's types carry the wire names as their tags; the
// test beside this file holds each pair to losing nothing on the way.
func recast(from, into any) {
	body, err := json.Marshal(from)
	if err == nil {
		_ = json.Unmarshal(body, into)
	}
}

func wireHandoff(h brokerstate.Handoff) contract.BrokerHandoff {
	var out contract.BrokerHandoff
	recast(h, &out)
	return out
}

func wireAssignment(a model.RootAssignment) contract.BrokerRootAssignment {
	var out contract.BrokerRootAssignment
	recast(a, &out)
	return out
}

func wireReclaim(rep resourcesvc.ReclaimReport) contract.BrokerReclaimReport {
	out := contract.BrokerReclaimReport{
		At: rep.At.Unix(), DryRun: rep.DryRun, Decisions: []contract.BrokerReclaimDecision{},
		Foreign: rep.Foreign, ForeignCount: int64(rep.ForeignCount), Removed: int64(rep.Removed),
		Preserved: int64(rep.Preserved), Kept: int64(rep.Kept), BytesFreed: rep.BytesFreed,
		Deferred: int64(rep.Deferred), Unreadable: int64(rep.Unreadable),
	}
	if out.Foreign == nil {
		out.Foreign = []string{}
	}
	for _, d := range rep.Decisions {
		out.Decisions = append(out.Decisions, contract.BrokerReclaimDecision{
			Task: d.Task, Subject: contract.BrokerReclaimSubject(d.Subject), Path: d.Path,
			Outcome: contract.BrokerReclaimOutcome(d.Outcome), Reason: d.Reason, Bytes: d.Bytes,
			Evidence: wireEvidence(d.Evidence),
		})
	}
	return out
}

// problemKeys are the evidence keys that hold the error which left a question
// unanswered; the wire has one name for all of them.
var problemKeys = []string{"worktree_list", "snapshot", "walk", "attributes", "preserve", "remove", "intent",
	"second_snapshot", "landing_proof", "tree"}

// wireEvidence is a decision's evidence in its contract type: the owner's
// answers lifted beside the rest, and whichever error there was as `problem`.
func wireEvidence(ev map[string]any) *contract.BrokerReclaimEvidence {
	if len(ev) == 0 {
		return nil
	}
	flat := map[string]any{}
	for k, v := range ev {
		flat[k] = v
	}
	if owner, ok := ev["owner"].(map[string]any); ok {
		for k, v := range owner {
			if _, taken := flat[k]; !taken {
				flat[k] = v
			}
		}
	}
	if nested, ok := ev["evidence"].(map[string]any); ok {
		for k, v := range nested {
			if _, taken := flat[k]; !taken {
				flat[k] = v
			}
		}
	}
	for _, k := range problemKeys {
		if v, ok := ev[k].(string); ok && v != "" {
			flat["problem"] = k + ": " + v
			break
		}
	}
	var out contract.BrokerReclaimEvidence
	recast(flat, &out)
	return &out
}
