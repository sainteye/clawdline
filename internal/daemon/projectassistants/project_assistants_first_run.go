package projectassistants

import (
	"context"
	"errors"
	"net/http"
	"sync"

	"github.com/sainteye/clawdline/internal/adapters/projectassistantacp"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/auth"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	cloudtransport "github.com/sainteye/clawdline/internal/transport/cloud"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// This reads only local prerequisites and default logins. In particular, it does
// not start an ACP adapter, install dependencies or ask a model to check credentials.
func (s *botHTTP) projectAssistantFirstRun(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	a := httptransport.AccessOf(r)
	if !s.validBotSetupAccess(r, a) {
		paWriteHTTPFailure(w, paHTTPFailure(pa.ScopeDenied, "first_run_local"))
		return
	}
	if !s.projectAssistants.firstRun.TryLock() {
		paWriteHTTPFailure(w, paHTTPFailure(pa.CapacityFull, "first_run"))
		return
	}
	defer s.projectAssistants.firstRun.Unlock()
	status, err := s.hostRuntime().projectAssistantFeature(r.Context())
	if err != nil || !status.Enabled {
		if err == nil {
			err = paHTTPFailure(pa.Disabled, "first_run")
		}
		paWriteHTTPFailure(w, err)
		return
	}
	agents := []pa.Agent{pa.ClaudeCode, pa.Codex}
	if r.URL.Query().Get("include") == "all" {
		agents = []pa.Agent{pa.ClaudeCode, pa.Codex, pa.Grok, pa.Gemini}
	}
	var response contract.ProjectAssistantFirstRun
	switch {
	case s.projectAssistants.firstRunReadiness != nil:
		response = wireLocalReadiness(s.projectAssistants.firstRunReadiness(r.Context(), agents))
	case s.projectAssistants.firstRunStatus != nil:
		response = legacyFirstRunReadiness(r.Context(), agents, s.projectAssistants.firstRunStatus)
	case !s.projectAssistants.nativeACP || !projectassistantacp.SupportsInstalledAdapters():
		response = unsupportedFirstRunReadiness(agents)
	default:
		response = wireLocalReadiness(projectassistantacp.ProbeLocalReadiness(r.Context(), s.botShellEnv, agents))
	}
	if !s.validBotSetupAccess(r, a) {
		paWriteHTTPFailure(w, paHTTPFailure(pa.Revoked, "first_run_local"))
		return
	}
	httptransport.WriteJSON(w, response)
}

func (s *botHTTP) validBotSetupAccess(r *http.Request, a httptransport.RequestAccess) bool {
	if !a.FromGate(s.gate()) || a.IsMachine() || cloudtransport.ViaCloud(r.Context()) {
		return false
	}
	verdict := a.Revalidate()
	return verdict.Allowed && verdict.Caps.Has(auth.Send) &&
		(verdict.Local || httptransport.LoopbackHost(r.Host) && httptransport.LoopbackPeer(r.RemoteAddr))
}

func wirePrerequisiteCheck(c projectassistantacp.PrerequisiteCheck) *contract.ProjectAssistantPrerequisiteCheck {
	return &contract.ProjectAssistantPrerequisiteCheck{
		Status:          contract.ProjectAssistantPrerequisiteStatus(c.Status),
		DetectedVersion: c.DetectedVersion,
		MinimumVersion:  c.MinimumVersion,
	}
}

func wireLocalReadiness(r projectassistantacp.LocalReadiness) contract.ProjectAssistantFirstRun {
	rows := make([]contract.ProjectAssistantFirstRunAgent, len(r.Agents))
	for i, item := range r.Agents {
		row := contract.ProjectAssistantFirstRunAgent{
			Agent:        contract.ProjectAssistantAgent(item.Agent),
			State:        summarizeFirstRunState(item.RequiresNode, r.Node, item.CLI, item.SignIn),
			RequiresNode: item.RequiresNode,
			Cli:          wirePrerequisiteCheck(item.CLI),
		}
		if item.SignIn != nil {
			row.SignIn = wirePrerequisiteCheck(*item.SignIn)
		}
		rows[i] = row
	}
	out := contract.ProjectAssistantFirstRun{Agents: rows}
	if r.Node.Status != "" {
		out.Node = wirePrerequisiteCheck(r.Node)
	}
	return out
}

func summarizeFirstRunState(requiresNode bool, node, cli projectassistantacp.PrerequisiteCheck, signIn *projectassistantacp.PrerequisiteCheck) contract.ProjectAssistantFirstRunState {
	if cli.Status == projectassistantacp.PrereqUnsupported || (requiresNode && node.Status == projectassistantacp.PrereqUnsupported) {
		return contract.ProjectAssistantFirstRunStateUnsupported
	}
	if requiresNode && (node.Status == projectassistantacp.PrereqMissing || node.Status == projectassistantacp.PrereqMissingNPM || node.Status == projectassistantacp.PrereqTooOld) {
		return contract.ProjectAssistantFirstRunStateNeedsNode
	}
	if cli.Status == projectassistantacp.PrereqMissing || cli.Status == projectassistantacp.PrereqTooOld {
		return contract.ProjectAssistantFirstRunStateNeedsAgent
	}
	if cli.Status == projectassistantacp.PrereqUnknown || (requiresNode && node.Status == projectassistantacp.PrereqUnknown) {
		return contract.ProjectAssistantFirstRunStateUnknown
	}
	if signIn != nil {
		switch signIn.Status {
		case projectassistantacp.PrereqReady:
			return contract.ProjectAssistantFirstRunStateReady
		case projectassistantacp.PrereqNeedsSignIn:
			return contract.ProjectAssistantFirstRunStateNeedsSignIn
		default:
			return contract.ProjectAssistantFirstRunStateUnknown
		}
	}
	if cli.Status == projectassistantacp.PrereqReady {
		return contract.ProjectAssistantFirstRunStateReady
	}
	return contract.ProjectAssistantFirstRunStateUnknown
}

func unsupportedFirstRunReadiness(agents []pa.Agent) contract.ProjectAssistantFirstRun {
	rows := make([]contract.ProjectAssistantFirstRunAgent, len(agents))
	for i, agent := range agents {
		requiresNode := agent == pa.ClaudeCode || agent == pa.Codex
		rows[i] = contract.ProjectAssistantFirstRunAgent{
			Agent:        contract.ProjectAssistantAgent(agent),
			State:        contract.ProjectAssistantFirstRunStateUnsupported,
			RequiresNode: requiresNode,
			Cli:          &contract.ProjectAssistantPrerequisiteCheck{Status: contract.ProjectAssistantPrerequisiteStatusUnsupported},
		}
	}
	return contract.ProjectAssistantFirstRun{
		Node:   &contract.ProjectAssistantPrerequisiteCheck{Status: contract.ProjectAssistantPrerequisiteStatusUnsupported, MinimumVersion: projectassistantacp.MinimumNodeVersion},
		Agents: rows,
	}
}

func legacyFirstRunReadiness(ctx context.Context, agents []pa.Agent, probe func(context.Context, pa.Agent) (string, error)) contract.ProjectAssistantFirstRun {
	rows := make([]contract.ProjectAssistantFirstRunAgent, len(agents))
	var workers sync.WaitGroup
	for i, agent := range agents {
		workers.Go(func() {
			rows[i] = contract.ProjectAssistantFirstRunAgent{
				Agent:        contract.ProjectAssistantAgent(agent),
				RequiresNode: agent == pa.ClaudeCode || agent == pa.Codex,
				State:        firstRunAgentState(ctx, agent, probe),
			}
		})
	}
	workers.Wait()
	return contract.ProjectAssistantFirstRun{Agents: rows}
}

func firstRunAgentState(ctx context.Context, agent pa.Agent, probe func(context.Context, pa.Agent) (string, error)) contract.ProjectAssistantFirstRunState {
	state, err := probe(ctx, agent)
	switch pa.Code(err) {
	case pa.CLINotInstalled, pa.ProviderVersionUnsupported:
		var failure *pa.Failure
		if errors.As(err, &failure) && (failure.Field == "native_node" || failure.Field == "native_node_version") {
			return contract.ProjectAssistantFirstRunStateNeedsNode
		}
		return contract.ProjectAssistantFirstRunStateNeedsAgent
	case "":
		switch state {
		case "signed_in":
			return contract.ProjectAssistantFirstRunStateReady
		case "signed_out":
			return contract.ProjectAssistantFirstRunStateNeedsSignIn
		}
	}
	return contract.ProjectAssistantFirstRunStateUnknown
}
