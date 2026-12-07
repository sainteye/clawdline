package orchestratorhttp

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/skills"
)

func TestWorkflowInfoUsesTheLaunchSnapshotAndPreservesKnownOff(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	snap, err := skills.ResolveWorkflow("poteto", false)
	if err != nil {
		t.Fatal(err)
	}
	launch, err := st.Work.Workflow.PrepareWorkflowLaunch(ctx, snap)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Work.Workflow.RecordWorkflowTerminal(ctx, launch.ID, "%1"); err != nil {
		t.Fatal(err)
	}
	if err := st.Work.Workflow.BindWorkflowConversation(ctx, launch.ID, "%1", "original"); err != nil {
		t.Fatal(err)
	}
	s := New(Runtime{Store: st, StateDir: t.TempDir()})
	if _, err := nextconfig.Open(s.snapshot().StateDir).Set(map[string]any{"workflow_profile": "clawdline", "codegraph_enabled": true}); err != nil {
		t.Fatal(err)
	}
	info := contract.SessionInfo{}
	s.FillWorkflowInfo(ctx, session.Session{ID: "%1", ConversationID: "original"}, &info)
	if info.Workflow == nil || info.Workflow.State != "recorded" || info.Workflow.ProfileID != "poteto" || info.Workflow.Digest != snap.Digest || info.Workflow.CodegraphEnabled == nil || *info.Workflow.CodegraphEnabled {
		t.Fatalf("machine setting substituted for snapshot: %+v", info.Workflow)
	}
	encoded, err := json.Marshal(info.Workflow)
	if err != nil {
		t.Fatal(err)
	}
	var wire map[string]any
	if err := json.Unmarshal(encoded, &wire); err != nil {
		t.Fatal(err)
	}
	if known, ok := wire["codegraph_enabled"]; !ok || known != false {
		t.Fatalf("known off became absent/unknown: %s", encoded)
	}
	s.FillWorkflowInfo(ctx, session.Session{ID: "%old", ConversationID: "legacy"}, &info)
	if info.Workflow.State != "legacy_unsnapshotted" || info.Workflow.ProfileID != "" || info.Workflow.CodegraphEnabled != nil {
		t.Fatalf("legacy session acquired current settings: %+v", info.Workflow)
	}
	st.Close()
	s.FillWorkflowInfo(ctx, session.Session{ID: "%1", ConversationID: "original"}, &info)
	if info.Workflow.State != "unavailable" {
		t.Fatalf("unreadable store became legacy/default: %+v", info.Workflow)
	}
}

func TestWorkflowInfoCanReadTheProvenLaunchBeforeObserverBinding(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	snap, err := skills.ResolveWorkflow("poteto", false)
	if err != nil {
		t.Fatal(err)
	}
	launch, err := st.Work.Workflow.PrepareWorkflowLaunch(ctx, snap)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Work.Workflow.RecordWorkflowTerminal(ctx, launch.ID, "%1"); err != nil {
		t.Fatal(err)
	}
	s := New(Runtime{Store: st})
	for _, conversation := range []string{"", "not-yet-bound"} {
		var info contract.SessionInfo
		s.FillWorkflowInfo(ctx, session.Session{ID: "%1", ConversationID: conversation, WorkflowLaunchID: launch.ID}, &info)
		if info.Workflow.State != "recorded" || info.Workflow.Digest != snap.Digest {
			t.Fatalf("early info lost launch: %+v", info.Workflow)
		}
	}
	if _, found, err := st.Work.Workflow.WorkflowSnapshotForConversation(ctx, "not-yet-bound"); err != nil || found {
		t.Fatalf("GET unexpectedly bound a conversation: %v %v", found, err)
	}
	var info contract.SessionInfo
	s.FillWorkflowInfo(ctx, session.Session{ID: "%other", WorkflowLaunchID: launch.ID}, &info)
	if info.Workflow.State == "recorded" {
		t.Fatal("a different terminal borrowed the launch")
	}
	for _, freshness := range []session.Freshness{session.FreshnessUnverified, session.FreshnessMissing} {
		s.FillWorkflowInfo(ctx, session.Session{ID: "%1", WorkflowLaunchID: launch.ID, Observation: session.Observation{Freshness: freshness}}, &info)
		if info.Workflow.State == "recorded" {
			t.Fatal("a retained row was treated as live proof")
		}
	}
	if err := st.Work.Workflow.FailWorkflowLaunch(ctx, launch.ID); err != nil {
		t.Fatal(err)
	}
	s.FillWorkflowInfo(ctx, session.Session{ID: "%1", WorkflowLaunchID: launch.ID}, &info)
	if info.Workflow.State == "recorded" {
		t.Fatal("failed launch was shown as recorded")
	}
}
