package botsvc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// AdmissionBoard reads the Board registration used for cross-checking a task.
type AdmissionBoard interface {
	WorkV2Item(context.Context, string) (work.ItemV2, error)
}

// AdmissionChecks are the validations shared with ordinary broker dispatch.
type AdmissionChecks struct {
	Persona         func(pa.WorkRequest) error
	ModelNotOffered func(string, string) ([]string, bool)
	Board           AdmissionBoard
	Claims          func([]string) ([]string, error)
}

// RecheckTurn verifies live ownership at the durable write boundary.
func (b *Service[R]) RecheckTurn(ctx context.Context, actor pa.AssistantExecutionActor) error {
	if id, _ := actor.TurnBinding(); id == "" {
		return nil
	}
	_, err := b.CurrentAssistantAuthority().Verify(ctx, actor, pa.DispatchWork)
	return err
}

func (b *Service[R]) CheckRequest(ctx context.Context, q pa.WorkRequest, checks AdmissionChecks) (AssistantCurrent, error) {
	auth := b.CurrentAssistantAuthority()
	c, err := auth.Verify(ctx, q.Actor, pa.DispatchWork)
	if err != nil {
		return c, err
	}
	if err = pa.CheckWorkRequest(q, c.Fence, auth.o.Clock()); err != nil {
		return c, err
	}
	if q.TurnID != c.ActiveTurnID {
		return c, assistantFailure(pa.StaleVersion, "work_turn")
	}
	if q.OwnerTurnID != "" || q.OwnerFence != (pa.Fence{}) {
		// Only a private thread worker hands its work to the main chat the
		// host resolved for it, and only inside that Project: another
		// Project still needs the person's own turn and its card.
		owner := c.WorkOwner
		if owner.Key.BotID == "" || q.OwnerTurnID == "" || q.OwnerFence.Key != owner.Key || q.OwnerFence.Project != owner.Project ||
			q.OwnerFence.ConversationID != owner.ConversationID || q.TargetProject != (pa.ProjectScope{}) {
			return c, assistantFailure(pa.ScopeDenied, "work_owner")
		}
	}
	if err = checks.Persona(q); err != nil {
		return c, assistantFailure(pa.Invalid, "persona")
	}
	// The source fence owns the receipt. Resolve the destination separately
	// for each admission check, including the check before durable creation.
	if target := q.TargetProject; target != (pa.ProjectScope{}) {
		if !c.ProjectDispatchAllowed && !(c.ProjectDispatchAskable && slices.Contains(c.ApprovedProjects, target.ProjectID)) || auth.o.ResolveProject == nil {
			return c, assistantFailure(pa.ScopeDenied, "dispatch_project")
		}
		selection := pa.ProjectSelection{MachineID: target.MachineID, ProjectID: target.ProjectID}
		destination, err := auth.o.ResolveProject(ctx, selection)
		if err != nil {
			return c, err
		}
		if err = pa.ValidateTarget(selection, destination); err != nil {
			return c, err
		}
		if destination.Scope != target {
			return c, assistantFailure(pa.StaleVersion, "dispatch_project")
		}
		c.Project = destination
	} else if !c.DispatchAllowed || c.Fence.Project.Kind != pa.RepositoryProject {
		return c, assistantFailure(pa.ScopeDenied, "dispatch_policy")
	}
	if q.RequireKind {
		if err := pa.RequireDispatchKind(c.SharedSettings, c.Project.Scope.ProjectID, q.Choice); err != nil {
			return c, err
		}
	}
	resolved, err := pa.ResolveDispatch(c.SharedSettings, c.DispatchAgents, c.Project.Scope.ProjectID, c.Assistant, q.Choice)
	if err != nil {
		return c, err
	}
	c.Resolved = resolved
	c.Assistant = resolved.Assistant
	// Refused before the Bridge writes its preparation receipt, naming what
	// the assistant offers, so the Bot can correct the choice in one step.
	if available, refused := checks.ModelNotOffered(c.Assistant, resolved.Model); refused {
		return c, &pa.Failure{Code: pa.Invalid, Field: "model_not_offered", Allowed: strings.Join(available, ", ")}
	}
	if q.BoardItemID != "" {
		if !model.IsTaskID(q.BoardItemID) {
			return c, assistantFailure(pa.Invalid, "board_item_id")
		}
		item, err := checks.Board.WorkV2Item(ctx, q.BoardItemID)
		if err != nil || item.ProjectID != c.Project.Scope.ProjectID || item.ProjectPath != c.Project.Directory {
			return c, assistantFailure(pa.ScopeDenied, "board_item_id")
		}
	}
	claims, err := checks.Claims(q.Claims)
	if err != nil {
		return c, assistantFailure(pa.ScopeDenied, "claims")
	}
	if err := checkClaimPaths(c, claims); err != nil {
		return c, err
	}
	return c, b.RecheckTurn(ctx, q.Actor)
}

func checkClaimPaths(c AssistantCurrent, claims []string) error {
	for _, claim := range claims {
		// Exact relative files only. Ordinary broker callers retain their
		// existing path contract; a Bot cannot request directories or globs.
		if claim != filepath.ToSlash(filepath.Clean(claim)) || claim == "." || strings.ContainsAny(claim, "\\*?[]:") || filepath.IsAbs(claim) || !c.AnyProjectFile && !slices.Contains(c.AllowedClaims, claim) {
			return assistantFailure(pa.ScopeDenied, "claims")
		}
		// Reject existing symlink components, including symlinked directories.
		// New files are allowed only beneath a real in-repository ancestor.
		root, e := filepath.EvalSymlinks(c.Project.Directory)
		if e != nil {
			return assistantFailure(pa.ScopeDenied, "project_directory")
		}
		info, e := os.Stat(filepath.Join(root, filepath.FromSlash(claim)))
		if e == nil && info.IsDir() || e != nil && !errors.Is(e, os.ErrNotExist) {
			return assistantFailure(pa.ScopeDenied, "claims_file")
		}
		for path := filepath.Join(root, filepath.FromSlash(claim)); path != root; path = filepath.Dir(path) {
			resolved, e := filepath.EvalSymlinks(path)
			if e == nil && resolved != path {
				return assistantFailure(pa.ScopeDenied, "claims_symlink")
			}
			if e != nil && !errors.Is(e, os.ErrNotExist) {
				return assistantFailure(pa.ScopeDenied, "claims_symlink")
			}
		}
	}
	return nil
}
