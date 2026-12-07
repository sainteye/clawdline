package app

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/squadstore"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/workflowlaunch"
	"github.com/sainteye/clawdline/skills"
)

func TestOwnedGrokUsesItsLanguageWithoutGeminiPreferences(t *testing.T) {
	place := projects.Place{Path: t.TempDir()}
	s := Starter{Memory: func(path string) string {
		if path != place.Path {
			t.Fatal("wrong project")
		}
		return "Synthetic project rules"
	}, Language: func(provider string) string {
		if provider != "grok" {
			t.Fatalf("language provider=%q", provider)
		}
		return "zh-Hant-TW"
	}, GeminiStepExplanations: func() bool { t.Fatal("Grok read a Gemini-only preference"); return true }}
	got, err := s.PrepareOwnedContextFor(t.Context(), place, "", "grok")
	if err != nil {
		t.Fatal(err)
	}
	text := got.Context.Instructions()
	if !strings.Contains(text, "zh-Hant-TW") || !strings.Contains(text, "Synthetic project rules") || got.Context.ShouldExplainSteps() || strings.Contains(text, "progress step-by-step") {
		t.Fatalf("provider context=%s", text)
	}
	if _, err := s.PrepareOwnedContextFor(t.Context(), place, "", "unrecognized"); err == nil {
		t.Fatal("unknown provider accepted")
	}
}

func TestOwnedGeminiFreezesCodeGraphConsentAndWorkflowReceipt(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(map[bool]string{false: "off", true: "on"}[enabled], func(t *testing.T) {
			st, err := store.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			dir := t.TempDir()
			if _, err := nextconfig.Open(dir).Set(map[string]any{"workflow_profile": "poteto", "codegraph_enabled": enabled}); err != nil {
				t.Fatal(err)
			}
			service := workflowlaunch.Service{Store: st, Dir: dir, Resolve: skills.ResolveWorkflow}
			s := Starter{PrepareWorkflow: service.Prepare}
			place := projects.Place{Path: t.TempDir()}
			owned, err := s.PrepareOwnedContext(t.Context(), place, "")
			if err != nil {
				t.Fatal(err)
			}
			if owned.Workflow.ID == "" || !strings.Contains(owned.Context.Instructions(), "Poteto workflow") || strings.Contains(owned.Context.Instructions(), "clawdline codegraph query") != enabled {
				t.Fatalf("workflow consent was not carried into Gemini context: %+v", owned)
			}
			if err := owned.Workflow.Bind(t.Context(), "owned:acp:fixture", "native-parent"); err != nil {
				t.Fatal(err)
			}
			snapshot, found, err := st.Work.Workflow.WorkflowSnapshotForConversation(t.Context(), "native-parent")
			if err != nil || !found || snapshot.CodeGraphEnabled != enabled {
				t.Fatalf("receipt=%+v found=%v err=%v", snapshot, found, err)
			}
			// A changed machine setting cannot change a child's inherited choice.
			nextconfig.Open(dir).Set(map[string]any{"codegraph_enabled": !enabled, "workflow_profile": "off"})
			child, err := service.Prepare(t.Context(), place.Path, "", "native-parent")
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(child.Text, "clawdline codegraph query") != enabled || !strings.Contains(child.Text, "Poteto workflow") {
				t.Fatal("child adopted new machine consent")
			}
			document, digest, err := owned.Context.Document()
			if err != nil {
				t.Fatal(err)
			}
			restored, err := projects.RestoreAntigravityContext(document, digest)
			if err != nil || restored.Instructions() != owned.Context.Instructions() {
				t.Fatal("resume changed frozen Gemini context", err)
			}
			resume, err := service.Prepare(t.Context(), place.Path, "native-parent", "")
			if err != nil || resume.Text != "" {
				t.Fatal("resume reread/injected current settings", err)
			}
		})
	}
}

func TestOwnedContextUsesPublishedRoleSkillsAndProjectMemory(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	place := projects.Place{Path: t.TempDir()}
	resolutions := 0
	s := Starter{Squad: squadstore.NewLaunch(st.DB()), SquadDir: t.TempDir(),
		ResolveSquadSnapshot: func(_ context.Context, id, path string) (json.RawMessage, error) {
			resolutions++
			if id != "backend" || path != place.Path {
				t.Fatal("role preparation changed Project or persona")
			}
			return json.Marshal(map[string]any{
				"definition_id": "clawdline.persona.backend", "scope_id": "project-test",
				"definition": map[string]string{"version": "1", "body": "Original backend instructions"},
				"handbook":   map[string]string{"text": "Original shared handbook"},
				"skills": []any{map[string]any{"id": "example.skill.source", "version": "1", "enabled": true,
					"name": map[string]string{"en": "Source check"}, "purpose": map[string]string{"en": "Check sources"}, "content": "Read the actual source before deciding."}},
			})
		},
		Memory: func(path string) string {
			if path != place.Path {
				t.Fatal("memory from another Project")
			}
			return "Original Project memory"
		},
		Language: func(assistant string) string {
			if assistant != projects.AssistantAntigravity {
				t.Fatal("wrong language provider")
			}
			return "zh-Hant-TW"
		},
	}
	got, err := s.PrepareOwnedContext(context.Background(), place, "backend")
	if err != nil {
		t.Fatal(err)
	}
	if got.LaunchID == "" || got.Persona != "backend" || got.Context.Validate() != nil {
		t.Fatal("missing immutable role identity")
	}
	for _, want := range []string{"Original backend instructions", "Original shared handbook", "example.skill.source", "Original Project memory", "zh-Hant-TW"} {
		if !strings.Contains(got.Context.Instructions(), want) {
			t.Fatalf("context missing %q", want)
		}
	}
	if data, err := os.ReadFile(got.Files.CapabilityPath); err != nil || strings.Contains(got.Context.Instructions(), string(data)) {
		t.Fatal("missing capability or secret included in instructions")
	}
	reused, err := s.OwnedContextFromPublished(context.Background(), place, got.Persona, got.LaunchID, got.Files)
	if err != nil || resolutions != 1 || reused.Context.Instructions() != got.Context.Instructions() || reused.LaunchID != got.LaunchID || reused.Files.CapabilityPath != got.Files.CapabilityPath {
		t.Fatal("published role was prepared again or changed", err)
	}
	plain, err := s.PrepareOwnedContext(context.Background(), place, "")
	if err != nil || plain.LaunchID != "" || plain.Files.CapabilityPath != "" || !strings.Contains(plain.Context.Instructions(), "Original Project memory") {
		t.Fatal("no-role memory acquired a role or disappeared", err)
	}
	if _, err := (Starter{}).PrepareOwnedContext(context.Background(), place, "backend"); err == nil {
		t.Fatal("requested role silently launched without a snapshot")
	}
}
