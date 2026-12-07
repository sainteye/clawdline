package http

import (
	"context"
	"errors"

	"github.com/sainteye/clawdline/internal/adapters/projectlinks"
	psync "github.com/sainteye/clawdline/internal/adapters/projectsync"
	"github.com/sainteye/clawdline/internal/contract"
	domain "github.com/sainteye/clawdline/internal/domain/projectsync"
)

type testDeploySetup struct{ ProjectsOpsService }

func (a testDeploySetup) ReadDeploySetup(statusDir, cwd, key string, now float64) (contract.ProjectDeploySetup, contract.ProjectDeployActivity) {
	status := projectlinks.ReadStatus(statusDir, cwd, key, now)
	switch {
	case status.Deploy != nil:
		switch status.Deploy.State {
		case "running":
			return contract.ProjectDeploySetupReady, contract.ProjectDeployActivityRunning
		case "ok":
			return contract.ProjectDeploySetupReady, contract.ProjectDeployActivitySucceeded
		case "fail":
			return contract.ProjectDeploySetupReady, contract.ProjectDeployActivityFailed
		default:
			return contract.ProjectDeploySetupReady, contract.ProjectDeployActivityUnknown
		}
	case status.DeployQuiet == nil:
		return contract.ProjectDeploySetupMissing, contract.ProjectDeployActivityUnknown
	case status.DeployQuiet.Kind == projectlinks.DeployQuietStateNotDrawn:
		return contract.ProjectDeploySetupReady, contract.ProjectDeployActivityIdle
	case status.DeployQuiet.Kind == projectlinks.DeployQuietNoFile:
		return contract.ProjectDeploySetupMissing, contract.ProjectDeployActivityUnknown
	default:
		return contract.ProjectDeploySetupAttention, contract.ProjectDeployActivityUnknown
	}
}

type testProjectSyncPort struct {
	svc *psync.Service
}

func testProjectSyncFactory() ProjectSyncFactory {
	return func(deps ProjectSyncDeps) ProjectSyncPort {
		return testProjectSyncPort{svc: &psync.Service{
			Mirror:    deps.Mirror,
			Icon:      deps.Icon,
			CloneRoot: deps.CloneRoot,
			Register:  deps.Register,
			Checkouts: func(ctx context.Context) []psync.Checkout {
				rows := deps.Checkouts(ctx)
				out := make([]psync.Checkout, len(rows))
				for i, row := range rows {
					out[i] = psync.Checkout{Path: row.Path, Label: row.Label}
				}
				return out
			},
		}}
	}
}

type mappedTestProjectSyncError struct {
	sentinel error
	err      error
}

func (e mappedTestProjectSyncError) Error() string   { return e.err.Error() }
func (e mappedTestProjectSyncError) Unwrap() []error { return []error{e.sentinel, e.err} }

func mapTestProjectSyncError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, psync.ErrNotOffered):
		return mappedTestProjectSyncError{sentinel: ErrProjectSyncNotOffered, err: err}
	case errors.Is(err, psync.ErrSourceMismatch):
		return mappedTestProjectSyncError{sentinel: ErrProjectSyncSourceMismatch, err: err}
	case errors.Is(err, psync.ErrCloneTarget):
		return mappedTestProjectSyncError{sentinel: ErrProjectSyncCloneTarget, err: err}
	case errors.Is(err, psync.ErrCloneBusy):
		return mappedTestProjectSyncError{sentinel: ErrProjectSyncCloneBusy, err: err}
	case errors.Is(err, psync.ErrInvalid):
		return mappedTestProjectSyncError{sentinel: ErrProjectSyncInvalid, err: err}
	case errors.Is(err, psync.ErrNoCloneRoot):
		return mappedTestProjectSyncError{sentinel: ErrProjectSyncNoCloneRoot, err: err}
	default:
		return err
	}
}

func (a testProjectSyncPort) Manifest(ctx context.Context) domain.Manifest {
	return a.svc.Manifest(ctx)
}
func (a testProjectSyncPort) Entry(ctx context.Context, repo string) (domain.Entry, error) {
	entry, err := a.svc.Entry(ctx, repo)
	return entry, mapTestProjectSyncError(err)
}
func (a testProjectSyncPort) State() any                       { return a.svc.State() }
func (a testProjectSyncPort) Detach(repo string) (bool, error) { return a.svc.Detach(repo) }
func (a testProjectSyncPort) MirrorCount() (int64, bool) {
	if a.svc == nil || a.svc.Mirror == nil {
		return 0, false
	}
	return a.svc.Mirror.Count(), true
}
func (a testProjectSyncPort) CloneCount() int64 { return int64(len(a.svc.State().Clones)) }
func (a testProjectSyncPort) Apply(ctx context.Context, req ProjectSyncApplyRequest) (any, error) {
	res, err := a.svc.Apply(ctx, psync.ApplyRequest{
		Source:        req.Source,
		Project:       req.Project,
		Clone:         req.Clone,
		ReplaceSource: req.ReplaceSource,
	})
	return res, mapTestProjectSyncError(err)
}
