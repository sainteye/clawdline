package orchestratorhttp

import (
	"context"

	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/workflowlaunch"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/skills"
)

// PrepareWorkflowForAudience freezes the instructions for a Session launch.
func (s *Service) PrepareWorkflowForAudience(ctx context.Context, root, resume, parent string, audience projects.LaunchAudience) (workflowlaunch.Prepared, error) {
	return s.workflowLaunch().PrepareForAudience(ctx, root, resume, parent, audience)
}

// FillWorkflowInfo projects the instructions recorded for this Session.
func (s *Service) FillWorkflowInfo(ctx context.Context, item session.Session, info *contract.SessionInfo) {
	info.Workflow = &contract.SessionWorkflow{State: "legacy_unsnapshotted"}
	st := s.snapshot().Store
	if st == nil {
		return
	}
	snap, found, err := st.Work.Workflow.WorkflowSnapshotForConversation(ctx, item.ConversationID)
	if err != nil {
		info.Workflow.State = "unavailable"
		return
	}
	if !found && item.WorkflowLaunchID != "" && item.Observation.Freshness != session.FreshnessUnverified && item.Observation.Freshness != session.FreshnessMissing {
		// Inventory readers are answered before background observers bind the
		// conversation. A live process and its terminal receipt already prove
		// which instructions launched; this read never creates a binding.
		launch, exists, readErr := st.Work.Workflow.WorkflowLaunchByID(ctx, item.WorkflowLaunchID)
		if readErr != nil {
			info.Workflow.State = "unavailable"
			return
		}
		if exists && launch.TerminalID == item.ID && launch.State != "failed" &&
			(launch.ConversationID == "" || launch.ConversationID == item.ConversationID) {
			snap, found = launch.Snapshot, true
		}
	}
	if !found {
		return
	}
	value := &contract.SessionWorkflow{State: "recorded", ProfileID: snap.ProfileID, Version: snap.Version, Source: snap.Source, Digest: snap.Digest, CodegraphEnabled: &snap.CodeGraphEnabled, Stages: []contract.WorkflowStage{}}
	for _, stage := range snap.Stages {
		value.Stages = append(value.Stages, contract.WorkflowStage{ID: stage.ID, Title: stage.Title, Output: stage.Output, Acceptance: stage.Acceptance})
	}
	info.Workflow = value
}

func (s *Service) workflowLaunch() workflowlaunch.Service {
	rt := s.snapshot()
	return workflowlaunch.Service{Store: rt.Store, Dir: rt.StateDir, Resolve: skills.ResolveWorkflow}
}
