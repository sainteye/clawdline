package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/workflowlaunch"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/skills"
)

func TestBrokerUsesMachineIntegrationsForChildrenAndOpenedSessions(t *testing.T) {
	for _, assistant := range []string{"claude", "codex"} {
		b, ctx := newTestBroker(t)
		calls := 0
		launchIO(b).OnIntegrationInstructions = func(context.Context, string) (string, error) {
			calls++
			return "MACHINE-INTEGRATION", nil
		}
		_, line := dispatchWith(t, b, "c2800021-0000-4000-8000-000000000021", assistant, nil)
		if calls != 1 || !strings.Contains(line, "MACHINE-INTEGRATION") {
			t.Fatalf("child %s missed machine integration: calls=%d %s", assistant, calls, line)
		}
		launcher := &recordingLauncher{pane: "%93"}
		b.Host.Launcher = launcher
		if _, err := b.Coordination.OpenSession(ctx, t.TempDir(), "clawdline-integration-test", assistant, "", "", nil); err != nil || calls != 2 || !strings.Contains(launcher.line(), "MACHINE-INTEGRATION") {
			t.Fatalf("opened %s missed opt-in: calls=%d err=%v %s", assistant, calls, err, launcher.line())
		}
		launchIO(b).OnIntegrationInstructions = func(context.Context, string) (string, error) {
			return "", errors.New("unreadable opt-in")
		}
		if _, err := b.Coordination.OpenSession(ctx, t.TempDir(), "clawdline-integration-refused", assistant, "", "", nil); err == nil {
			t.Fatal("opened despite unreadable opt-in")
		}
	}
}

func TestChildInheritsTheParentsWorkflowInsteadOfTheMachineChoice(t *testing.T) {
	for _, assistant := range []string{"claude", "codex"} {
		b, ctx := newTestBroker(t)
		dir := t.TempDir()
		snap, err := skills.ResolveWorkflow("superpowers", false)
		if err != nil {
			t.Fatal(err)
		}
		parent, err := testSQLite(b.Ledger.Store).Work.Workflow.PrepareWorkflowLaunch(ctx, snap)
		if err != nil {
			t.Fatal(err)
		}
		if err := testSQLite(b.Ledger.Store).Work.Workflow.RecordWorkflowTerminal(ctx, parent.ID, "%1"); err != nil {
			t.Fatal(err)
		}
		if err := testSQLite(b.Ledger.Store).Work.Workflow.BindWorkflowConversation(ctx, parent.ID, "%1", rootConversation); err != nil {
			t.Fatal(err)
		}
		if _, err := nextconfig.Open(dir).Set(map[string]any{"workflow_profile": "poteto", "codegraph_enabled": true}); err != nil {
			t.Fatal(err)
		}
		service := workflowlaunch.Service{Store: testSQLite(b.Ledger.Store), Dir: dir, Resolve: skills.ResolveWorkflow}
		launchIO(b).OnPrepareWorkflow = service.Prepare
		launchIO(b).OnIntegrationInstructions = func(context.Context, string) (string, error) {
			t.Fatal("child consulted mutable legacy settings")
			return "", nil
		}
		record, line := dispatchWith(t, b, "c2800022-0000-4000-8000-000000000022", assistant, nil)
		if record.State == model.StateSpawnFailed || !strings.Contains(line, "Evidence-led debugging") || strings.Contains(line, "Poteto workflow") || strings.Contains(line, "ordinary source search") {
			t.Fatalf("wrong child workflow: %+v %s", record, line)
		}
		matches := regexp.MustCompile(`clawdline-workflow:([A-Za-z0-9_-]{22})`).FindStringSubmatch(line)
		if len(matches) != 2 {
			t.Fatalf("no durable launch identity: %s", line)
		}
		launch, found, err := testSQLite(b.Ledger.Store).Work.Workflow.WorkflowLaunchByID(ctx, matches[1])
		if err != nil || !found || launch.SnapshotID != snap.Digest || launch.TerminalID != record.ChildTerminalID {
			t.Fatalf("child snapshot/terminal receipt mismatch: %+v %v", launch, err)
		}
	}
}

func TestChildInheritsBeforeTheInventoryObserverBindsItsParent(t *testing.T) {
	for _, assistant := range []string{"claude", "codex"} {
		b, ctx := newTestBroker(t)
		dir := t.TempDir()
		snap, err := skills.ResolveWorkflow("superpowers", false)
		if err != nil {
			t.Fatal(err)
		}
		parent, err := testSQLite(b.Ledger.Store).Work.Workflow.PrepareWorkflowLaunch(ctx, snap)
		if err != nil {
			t.Fatal(err)
		}
		if err := testSQLite(b.Ledger.Store).Work.Workflow.RecordWorkflowTerminal(ctx, parent.ID, "%1"); err != nil {
			t.Fatal(err)
		}
		if _, err := nextconfig.Open(dir).Set(map[string]any{"workflow_profile": "poteto", "codegraph_enabled": true}); err != nil {
			t.Fatal(err)
		}
		service := workflowlaunch.Service{Store: testSQLite(b.Ledger.Store), Dir: dir, Resolve: skills.ResolveWorkflow}
		launchIO(b).OnPrepareWorkflow = service.Prepare
		launchIO(b).OnIntegrationInstructions = func(context.Context, string) (string, error) {
			t.Fatal("child consulted mutable legacy settings")
			return "", nil
		}
		record, line := dispatchWith(t, b, "c2800022-0000-4000-8000-000000000022", assistant, nil, parent.ID)
		if record.State == model.StateSpawnFailed || !strings.Contains(line, "Evidence-led debugging") || strings.Contains(line, "Poteto workflow") || strings.Contains(line, "ordinary source search") {
			t.Fatalf("wrong child workflow: %+v %s", record, line)
		}
		matches := regexp.MustCompile(`clawdline-workflow:([A-Za-z0-9_-]{22})`).FindStringSubmatch(line)
		if len(matches) != 2 {
			t.Fatalf("no durable launch identity: %s", line)
		}
		launch, found, err := testSQLite(b.Ledger.Store).Work.Workflow.WorkflowLaunchByID(ctx, matches[1])
		if err != nil || !found || launch.SnapshotID != snap.Digest || launch.TerminalID != record.ChildTerminalID {
			t.Fatalf("child snapshot/terminal receipt mismatch: %+v %v", launch, err)
		}
	}
}

func TestChildrenReceiveImageReviewOnlyWhenTheirNewLaunchOptsIn(t *testing.T) {
	for _, assistant := range []string{"claude", "codex"} {
		b, _ := newTestBroker(t)
		dir := t.TempDir()
		launchIO(b).OnPrepareWorkflow = (workflowlaunch.Service{Store: testSQLite(b.Ledger.Store), Dir: dir, Resolve: skills.ResolveWorkflow}).Prepare
		for i, on := range []bool{false, true, false} {
			if _, err := nextconfig.Open(dir).Set(map[string]any{"space_saving_images": on}); err != nil {
				t.Fatal(err)
			}
			id := fmt.Sprintf("c280003%d-0000-4000-8000-000000000030", i)
			record, line := dispatchWith(t, b, id, assistant, nil)
			if record.State == model.StateSpawnFailed || strings.Contains(line, "# Space-saving image review") != on {
				t.Fatalf("%s enabled=%v: %+v %s", assistant, on, record, line)
			}
		}
	}
}

func TestChildrenAreToldAboutTheBrowserOnlyWhenTheirNewLaunchHasItOn(t *testing.T) {
	for _, assistant := range []string{"claude", "codex"} {
		b, _ := newTestBroker(t)
		dir := t.TempDir()
		launchIO(b).OnPrepareWorkflow = (workflowlaunch.Service{Store: testSQLite(b.Ledger.Store), Dir: dir, Resolve: skills.ResolveWorkflow}).Prepare
		for i, on := range []bool{false, true, false} {
			if _, err := nextconfig.Open(dir).Set(map[string]any{"browser_enabled": on}); err != nil {
				t.Fatal(err)
			}
			id := fmt.Sprintf("c280004%d-0000-4000-8000-000000000040", i)
			record, line := dispatchWith(t, b, id, assistant, nil)
			if record.State == model.StateSpawnFailed || strings.Contains(line, "# Browser use through Clawdline") != on {
				t.Fatalf("%s enabled=%v: %+v %s", assistant, on, record, line)
			}
		}
	}
}

func TestDispatchedChildrenOmitInteractiveToolSuggestionsAndNoteInstructions(t *testing.T) {
	for _, assistant := range []string{"claude", "codex"} {
		b, _ := newTestBroker(t)
		dir := t.TempDir()
		svc := workflowlaunch.Service{Store: testSQLite(b.Ledger.Store), Dir: dir, Resolve: skills.ResolveWorkflow}
		launchIO(b).OnPrepareWorkflow = svc.Prepare
		launchIO(b).OnPrepareWorkflowForAudience = svc.PrepareForAudience
		b.Host.Language = "zh-Hant-TW"
		launchIO(b).OnMemory = func(string) string { return "Synthetic project memory" }
		if _, err := nextconfig.Open(dir).Set(map[string]any{
			"tool_library_suggestions_enabled": true,
			"space_saving_images":              true,
		}); err != nil {
			t.Fatal(err)
		}
		record, line := dispatchWith(t, b, "c2800051-0000-4000-8000-000000000051", assistant, nil)
		if record.State == model.StateSpawnFailed {
			t.Fatalf("%s spawn failed: %+v", assistant, record)
		}
		if strings.Contains(line, "tool_library") || strings.Contains(line, "Clawdline tool library") {
			t.Fatalf("%s child received tool library suggestions: %s", assistant, line)
		}
		if strings.Contains(line, "clawdline guide note") || strings.Contains(line, "answer Note") {
			t.Fatalf("%s child received Note instruction: %s", assistant, line)
		}
		if assistant == "codex" && strings.Contains(line, "Clawdline Board item title") {
			t.Fatalf("codex child received Board authoring language instruction: %s", line)
		}
		if !strings.Contains(line, "# Space-saving image review") {
			t.Fatalf("%s child lost space-saving image review: %s", assistant, line)
		}
	}
}

func TestBrokerPrepareWorkflowDefaultsToRootAudienceForHandoffs(t *testing.T) {
	b, _ := newTestBroker(t)
	dir := t.TempDir()
	svc := workflowlaunch.Service{Store: testSQLite(b.Ledger.Store), Dir: dir, Resolve: skills.ResolveWorkflow}
	launchIO(b).OnPrepareWorkflow = svc.Prepare
	launchIO(b).OnPrepareWorkflowForAudience = svc.PrepareForAudience
	if _, err := nextconfig.Open(dir).Set(map[string]any{
		"tool_library_suggestions_enabled": true,
	}); err != nil {
		t.Fatal(err)
	}
	prepared, err := b.Dispatch.PrepareWorkflow(context.Background(), t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(prepared.Text, "tool library") {
		t.Fatalf("Root handoff prepareWorkflow lost tool library suggestions: %q", prepared.Text)
	}
}
