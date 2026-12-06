package projectassistantacp

import (
	"context"
	"encoding/json"
	"testing"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type allMCPToolsStub struct {
	discoveryWorker bool
	leadCharter     bool
	app.NativeTools
	app.DevServerTools
	app.BackgroundTools
	app.DiscoveryTools
	app.TeamTools
	app.LeadBotTools
	app.SharedMemoryTools
	app.LeadCharterTools
	app.LeadProjectMemoryTools
	app.CharterWorkflowTools
	app.PlaybookTools
	app.CharterConflictTools
	app.ComputerTools
}

func (s allMCPToolsStub) DiscoveryAvailable(worker bool) bool     { return worker == s.discoveryWorker }
func (allMCPToolsStub) DevServersAvailable(context.Context) error { return nil }
func (allMCPToolsStub) BackgroundAvailable() bool                 { return true }
func (allMCPToolsStub) TeamAvailable(context.Context) error       { return nil }
func (allMCPToolsStub) LeadBotAvailable(context.Context) error    { return nil }
func (s allMCPToolsStub) SharedMemoryAvailable() bool             { return s.leadCharter }
func (s allMCPToolsStub) LeadCharterAvailable(context.Context) error {
	if s.leadCharter {
		return nil
	}
	return refusal(pa.ScopeDenied, "lead_charter")
}
func (allMCPToolsStub) LeadProjectMemoryAvailable(context.Context) error { return nil }
func (allMCPToolsStub) CharterProposalAvailable(context.Context) error   { return nil }
func (allMCPToolsStub) PlaybooksAvailable(context.Context) error         { return nil }
func (allMCPToolsStub) CharterConflictAvailable(context.Context) error   { return nil }

func TestMCPToolRegistryCoversEveryListedToolWithoutDuplicates(t *testing.T) {
	t.Parallel()
	index := buildMCPToolIndex(mcpToolRegistry)
	if len(index) == 0 {
		t.Fatal("expected registered MCP tools")
	}

	seenAll := map[string]bool{}
	for _, cfg := range []struct {
		discoveryWorker bool
		leadCharter     bool
	}{{false, true}, {true, false}} {
		server := &ownedMCPServer{tools: allMCPToolsStub{discoveryWorker: cfg.discoveryWorker, leadCharter: cfg.leadCharter}}
		catalog := server.listMCPTools(context.Background())
		if len(catalog) < 50 {
			t.Fatalf("cfg=%+v: expected complete tool catalog from listMCPTools, got %d", cfg, len(catalog))
		}
		seen := map[string]bool{}
		for _, item := range catalog {
			entry, ok := item.(map[string]any)
			if !ok {
				continue
			}
			name, _ := entry["name"].(string)
			if name == "" {
				t.Fatalf("listed tool without name: %+v", entry)
			}
			if seen[name] {
				t.Fatalf("duplicate listed MCP tool %q", name)
			}
			seen[name] = true
			seenAll[name] = true
			if hostBound(name) {
				continue
			}
			if _, registered := index[name]; !registered {
				t.Errorf("listed MCP tool %q is missing from mcpToolRegistry", name)
			}
		}
	}

	// Verify every registered handler corresponds to an actual listed tool.
	for name := range index {
		if !seenAll[name] {
			t.Errorf("registered MCP tool %q is never listed by listMCPTools", name)
		}
	}
}

func TestMCPToolRegistryRejectsUnknownTool(t *testing.T) {
	t.Parallel()
	server := &ownedMCPServer{}
	_, err := server.callTool(context.Background(), "nonexistent_tool_name", json.RawMessage(`{}`))
	if pa.Code(err) != pa.Unsupported {
		t.Fatalf("got code %q, want %q (err=%v)", pa.Code(err), pa.Unsupported, err)
	}
}
