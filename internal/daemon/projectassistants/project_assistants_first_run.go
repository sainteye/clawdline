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

// This reads only the local default logins. In particular, it does not start
// an ACP adapter, install dependencies or ask a model to check credentials.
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
	probe := s.projectAssistants.firstRunStatus
	nativeACP := s.projectAssistants.nativeACP
	if probe == nil && nativeACP {
		probe = func(ctx context.Context, agent pa.Agent) (string, error) {
			native := projectassistantacp.InstalledLoginNative{ShellEnv: s.botShellEnv}
			return native.Status(ctx, agent, nil)
		}
	}
	agents := []pa.Agent{pa.ClaudeCode, pa.Codex}
	rows := make([]contract.ProjectAssistantFirstRunAgent, len(agents))
	var workers sync.WaitGroup
	for i, agent := range agents {
		workers.Go(func() {
			row := contract.ProjectAssistantFirstRunAgent{Agent: contract.ProjectAssistantAgent(agent)}
			if (!nativeACP || !projectassistantacp.SupportsInstalledAdapters()) && s.projectAssistants.firstRunStatus == nil {
				row.State = contract.ProjectAssistantFirstRunStateUnsupported
			} else {
				row.State = firstRunAgentState(r.Context(), agent, probe)
			}
			rows[i] = row
		})
	}
	workers.Wait()
	if !s.validBotSetupAccess(r, a) {
		paWriteHTTPFailure(w, paHTTPFailure(pa.Revoked, "first_run_local"))
		return
	}
	httptransport.WriteJSON(w, contract.ProjectAssistantFirstRun{Agents: rows})
}

func (s *botHTTP) validBotSetupAccess(r *http.Request, a httptransport.RequestAccess) bool {
	if !a.FromGate(s.gate()) || a.IsMachine() || cloudtransport.ViaCloud(r.Context()) {
		return false
	}
	verdict := a.Revalidate()
	return verdict.Allowed && verdict.Caps.Has(auth.Send) &&
		(verdict.Local || httptransport.LoopbackHost(r.Host) && httptransport.LoopbackPeer(r.RemoteAddr))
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
