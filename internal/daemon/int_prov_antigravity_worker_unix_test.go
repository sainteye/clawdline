//go:build darwin || linux

package daemon

import (
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
)

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/antigravitysession"
	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/squadstore"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func TestOwnedWorkerCallbacksReusePublishedRoleAndNativeSettings(t *testing.T) {
	t.Setenv("CLW_HTTP_PEER", "yes")
	fixtureSecret := strings.Repeat("6a", 32)
	t.Setenv("CLAWDLINE_TASK_SECRET", fixtureSecret)
	s := intProvNew(t, config.Config{})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	profile := t.TempDir()
	if err := os.MkdirAll(filepath.Join(profile, "antigravity-acp"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(profile, "antigravity-acp", "settings.json"), []byte(`{"auth":{"type":"oauth-personal"},"useG1Credits":false}`), 0600); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	h, err := antigravitysession.New(ctx, antigravitysession.Options{Executable: exe, Args: []string{"-test.run=^TestOwnedHTTPPeer$"}, AccountDir: profile, StateDir: filepath.Join(t.TempDir(), "history")})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Shutdown()
	intProvSetOwnedFixtureHost(s, session.AssistantAntigravity, h)
	intProvConfigureInventory(s, app.Inventory{Terminals: []ports.TerminalHost{intProvMountAntigravityFixture(s).Terminal()}})

	resolved := 0
	starter := app.Starter{Squad: squadstore.NewLaunch(s.store.DB()), SquadDir: s.cfg.Dir, ResolveSquadSnapshot: func(context.Context, string, string) (json.RawMessage, error) {
		resolved++
		return json.RawMessage(`{"definition_id":"clawdline.persona.backend","scope_id":"global","definition":{"version":"1","body":"Synthetic worker role"}}`), nil
	}}
	place := projects.Place{Path: profile, Label: "Synthetic worker"}
	published, err := starter.PrepareOwnedContext(ctx, place, "backend")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := nextconfig.Open(s.cfg.Dir).Set(map[string]any{"codegraph_enabled": true, "workflow_profile": "poteto"}); err != nil {
		t.Fatal(err)
	}
	workflow, err := prepareWorkflow(s, ctx, profile, "", "")
	if err != nil {
		t.Fatal(err)
	}
	r := brokerstate.Record{
		ID:             "ca820000-0000-4000-8000-000000000000",
		Dir:            profile,
		Assistant:      projects.AssistantAntigravity,
		Title:          place.Label,
		PermissionMode: "edits",
		RecordLaunchOptions: brokerstate.RecordLaunchOptions{
			Persona:         "backend",
			Model:           "synthetic-pro",
			ReasoningEffort: "high",
		},
	}
	child, err := s.broker.Host.OwnedChildren.OpenChild(ctx, r, profile, published.LaunchID, published.Files, workflow)
	if err != nil {
		t.Fatal(err)
	}
	if resolved != 1 || child.Model != "synthetic-pro" || child.ReasoningEffort != "high" {
		t.Fatalf("snapshot/facts=%d %+v", resolved, child)
	}
	if child.Row.WorkflowLaunchID != workflow.ID {
		t.Fatal("native row lost workflow identity")
	}
	if err := workflow.Bind(ctx, child.Row.ID, child.Row.ConversationID); err != nil {
		t.Fatal(err)
	}
	if snapshot, found, err := s.store.Work.Workflow.WorkflowSnapshotForConversation(ctx, child.Row.ConversationID); err != nil || !found || !snapshot.CodeGraphEnabled {
		t.Fatal("Gemini workflow receipt missing", err)
	}
	if _, err := os.Stat(filepath.Join(profile, "last-prompt.json")); !os.IsNotExist(err) {
		t.Fatal("worker configuration sent a prompt")
	}
	writes, err := os.ReadFile(filepath.Join(profile, "config-writes"))
	if err != nil || string(writes) != "mode=auto_edit\nmodel=synthetic-pro\nthinking_level=high\n" {
		t.Fatalf("native ACK order=%q %v", writes, err)
	}
	if err := h.Send(ctx, child.Row, dispatchsvc.FirstLine(r, "en")); err != nil {
		t.Fatal(err)
	}
	for {
		rd, _ := h.Inventory(ctx)
		if len(rd.Sessions) == 1 && rd.Sessions[0].State == session.StateIdle {
			break
		}
		if ctx.Err() != nil {
			t.Fatal(ctx.Err())
		}
		time.Sleep(time.Millisecond)
	}
	intProvPrompt, err := os.ReadFile(filepath.Join(profile, "last-prompt.json"))
	if err != nil || !strings.Contains(string(intProvPrompt), "Synthetic worker role") {
		t.Fatal("published role did not reach native prompt")
	}
	if !strings.Contains(string(intProvPrompt), "clawdline codegraph query") || !strings.Contains(string(intProvPrompt), "Poteto workflow") {
		t.Fatal("frozen workflow did not reach actual native prompt")
	}
	if !strings.Contains(string(intProvPrompt), r.ID) || strings.Contains(string(intProvPrompt), fixtureSecret) {
		t.Fatal("native prompt lost its task identity or exposed its credential")
	}
	capPath, err := os.ReadFile(filepath.Join(profile, "last-capability-path"))
	if err != nil || string(capPath) != published.Files.CapabilityPath {
		t.Fatal("worker received another launch capability")
	}
	if err := s.broker.Host.OwnedChildren.CloseChild(ctx, child.Row.ID, "another-native", profile); err == nil {
		t.Fatal("wrong native binding stopped worker")
	}
	if err := s.broker.Host.OwnedChildren.CloseChild(ctx, child.Row.ID, child.Row.ConversationID, profile); err != nil {
		t.Fatal(err)
	}
	if count, _ := h.Stats(); count != 0 {
		t.Fatal("native worker still active")
	}
	page, err := h.Transcript(child.Row, 100)
	if err != nil {
		t.Fatal("stopping worker discarded history", err)
	}
	history, err := json.Marshal(page.Entries)
	if err != nil || !strings.Contains(string(history), r.ID) || strings.Contains(string(history), fixtureSecret) {
		t.Fatal("native history lost its task identity or exposed its credential")
	}
}
