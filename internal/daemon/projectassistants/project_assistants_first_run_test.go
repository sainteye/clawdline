package projectassistants

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/projectassistantacp"
	"github.com/sainteye/clawdline/internal/contract"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestProjectAssistantFirstRunChecksLocalLoginsOnly(t *testing.T) {
	f := newPAServerFixture(t, false)
	var signedIn atomic.Bool
	var probes atomic.Int32
	f.s.projectAssistants.firstRunStatus = func(_ context.Context, agent pa.Agent) (string, error) {
		probes.Add(1)
		if agent == pa.ClaudeCode {
			return "", &pa.Failure{Code: pa.CLINotInstalled, Field: "native_cli"}
		}
		if signedIn.Load() {
			return "signed_in", nil
		}
		return "signed_out", nil
	}
	if err := f.s.StartProjectAssistants(t.Context()); err != nil {
		t.Fatal(err)
	}
	const path = "/v1/project-assistants/first-run"
	paAssertHTTPFailure(t, f.request(t, "GET", path, f.lan, nil), http.StatusForbidden, pa.ScopeDenied)
	if probes.Load() != 0 {
		t.Fatal("remote device invoked the local provider probe")
	}
	localBrowser := func() contract.ProjectAssistantFirstRun {
		t.Helper()
		request := httptest.NewRequest("GET", path, nil)
		request.Host = "localhost"
		request.RemoteAddr = "127.0.0.1:44000"
		request.Header.Set("Authorization", "Bearer "+f.lan)
		response := httptest.NewRecorder()
		f.h.ServeHTTP(response, request)
		paServerOK(t, response)
		var readiness contract.ProjectAssistantFirstRun
		if err := json.Unmarshal(response.Body.Bytes(), &readiness); err != nil || len(readiness.Agents) != 2 {
			t.Fatalf("first-run response: %s", response.Body)
		}
		return readiness
	}
	if before := localBrowser(); before.Agents[0].State != contract.ProjectAssistantFirstRunStateNeedsAgent ||
		before.Agents[1].State != contract.ProjectAssistantFirstRunStateNeedsSignIn {
		t.Fatalf("initial readiness: %+v", before)
	}
	signedIn.Store(true)
	if after := localBrowser(); after.Agents[1].State != contract.ProjectAssistantFirstRunStateReady {
		t.Fatalf("updated readiness: %+v", after)
	}
	f.s.projectAssistants.firstRunStatus = func(context.Context, pa.Agent) (string, error) {
		return "", &pa.Failure{Code: pa.CLINotInstalled, Field: "native_node"}
	}
	for _, row := range localBrowser().Agents {
		if row.State != contract.ProjectAssistantFirstRunStateNeedsNode {
			t.Fatalf("%s first-run state = %s, want needs_node", row.Agent, row.State)
		}
	}
	f.s.projectAssistants.firstRunStatus = nil
	f.s.projectAssistants.nativeACP = false
	for _, row := range localBrowser().Agents {
		if row.State != contract.ProjectAssistantFirstRunStateUnsupported {
			t.Fatalf("%s first-run state = %s, want unsupported", row.Agent, row.State)
		}
	}
	if f.providerCalls.Load() != 0 {
		t.Fatal("checking sign-in initialized a model provider")
	}
}

func TestProjectAssistantFirstRunStructuredReadinessAndIncludeAll(t *testing.T) {
	f := newPAServerFixture(t, false)
	f.s.projectAssistants.firstRunReadiness = func(_ context.Context, agents []pa.Agent) projectassistantacp.LocalReadiness {
		out := projectassistantacp.LocalReadiness{
			Node: projectassistantacp.PrerequisiteCheck{
				Status:          projectassistantacp.PrereqTooOld,
				DetectedVersion: "20.11.0",
				MinimumVersion:  projectassistantacp.MinimumNodeVersion,
			},
			Agents: make([]projectassistantacp.AgentReadiness, 0, len(agents)),
		}
		for _, agent := range agents {
			switch agent {
			case pa.ClaudeCode:
				signIn := projectassistantacp.PrerequisiteCheck{Status: projectassistantacp.PrereqReady}
				out.Agents = append(out.Agents, projectassistantacp.AgentReadiness{
					Agent:        pa.ClaudeCode,
					RequiresNode: true,
					CLI:          projectassistantacp.PrerequisiteCheck{Status: projectassistantacp.PrereqReady, DetectedVersion: "2.1.330", MinimumVersion: projectassistantacp.MinimumClaudeCLIVersion},
					SignIn:       &signIn,
				})
			case pa.Codex:
				out.Agents = append(out.Agents, projectassistantacp.AgentReadiness{
					Agent:        pa.Codex,
					RequiresNode: true,
					CLI:          projectassistantacp.PrerequisiteCheck{Status: projectassistantacp.PrereqTooOld, DetectedVersion: "0.160.0", MinimumVersion: projectassistantacp.MinimumCodexCLIVersion},
				})
			case pa.Grok:
				out.Agents = append(out.Agents, projectassistantacp.AgentReadiness{
					Agent:        pa.Grok,
					RequiresNode: false,
					CLI:          projectassistantacp.PrerequisiteCheck{Status: projectassistantacp.PrereqMissing},
				})
			case pa.Gemini:
				out.Agents = append(out.Agents, projectassistantacp.AgentReadiness{
					Agent:        pa.Gemini,
					RequiresNode: false,
					CLI:          projectassistantacp.PrerequisiteCheck{Status: projectassistantacp.PrereqReady, DetectedVersion: "1.9.0"},
				})
			}
		}
		return out
	}
	if err := f.s.StartProjectAssistants(t.Context()); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "/v1/project-assistants/first-run?include=all", nil)
	req.Host = "localhost"
	req.RemoteAddr = "127.0.0.1:44000"
	req.Header.Set("Authorization", "Bearer "+f.lan)
	res := httptest.NewRecorder()
	f.h.ServeHTTP(res, req)
	paServerOK(t, res)
	var got contract.ProjectAssistantFirstRun
	if err := json.Unmarshal(res.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode structured first-run: %v %s", err, res.Body)
	}
	if got.Node == nil || got.Node.Status != contract.ProjectAssistantPrerequisiteStatusTooOld || got.Node.DetectedVersion != "20.11.0" || got.Node.MinimumVersion != projectassistantacp.MinimumNodeVersion {
		t.Fatalf("node = %+v", got.Node)
	}
	if len(got.Agents) != 4 {
		t.Fatalf("include=all agents = %d, want 4", len(got.Agents))
	}
	if got.Agents[0].State != contract.ProjectAssistantFirstRunStateNeedsNode || got.Agents[0].Cli == nil || got.Agents[0].Cli.DetectedVersion != "2.1.330" {
		t.Fatalf("claude row = %+v", got.Agents[0])
	}
	if got.Agents[1].State != contract.ProjectAssistantFirstRunStateNeedsNode || got.Agents[1].Cli == nil || got.Agents[1].Cli.Status != contract.ProjectAssistantPrerequisiteStatusTooOld {
		t.Fatalf("codex row = %+v", got.Agents[1])
	}
	if got.Agents[2].State != contract.ProjectAssistantFirstRunStateNeedsAgent || got.Agents[2].RequiresNode {
		t.Fatalf("grok row = %+v", got.Agents[2])
	}
	if got.Agents[3].State != contract.ProjectAssistantFirstRunStateReady || got.Agents[3].RequiresNode {
		t.Fatalf("gemini row = %+v", got.Agents[3])
	}
}
