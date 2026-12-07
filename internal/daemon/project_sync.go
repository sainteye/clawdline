package daemon

import (
	"context"
	"errors"

	psync "github.com/sainteye/clawdline/internal/adapters/projectsync"
	domain "github.com/sainteye/clawdline/internal/domain/projectsync"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// mappedProjectSyncError tags an adapter error with its transport sentinel
// without rewriting or duplicating the underlying error text (which HTTP
// refusal bodies and translation-key lookups rely on verbatim).
type mappedProjectSyncError struct {
	sentinel error
	err      error
}

func (e mappedProjectSyncError) Error() string {
	return e.err.Error()
}

func (e mappedProjectSyncError) Unwrap() []error {
	return []error{e.sentinel, e.err}
}

type projectSyncAdapter struct {
	svc *psync.Service
}

func newProjectSyncFactory() httptransport.ProjectSyncFactory {
	return func(deps httptransport.ProjectSyncDeps) httptransport.ProjectSyncPort {
		svc := &psync.Service{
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
		}
		return projectSyncAdapter{svc: svc}
	}
}

func (a projectSyncAdapter) Manifest(ctx context.Context) domain.Manifest {
	return a.svc.Manifest(ctx)
}

func (a projectSyncAdapter) Entry(ctx context.Context, repo string) (domain.Entry, error) {
	entry, err := a.svc.Entry(ctx, repo)
	return entry, mapProjectSyncError(err)
}

func (a projectSyncAdapter) State() any {
	return a.svc.State()
}

func (a projectSyncAdapter) Detach(repo string) (bool, error) {
	return a.svc.Detach(repo)
}

func (a projectSyncAdapter) Apply(ctx context.Context, req httptransport.ProjectSyncApplyRequest) (any, error) {
	result, err := a.svc.Apply(ctx, psync.ApplyRequest{
		Source:        req.Source,
		Project:       req.Project,
		Clone:         req.Clone,
		ReplaceSource: req.ReplaceSource,
	})
	return result, mapProjectSyncError(err)
}

func (a projectSyncAdapter) MirrorCount() (int64, bool) {
	if a.svc == nil || a.svc.Mirror == nil {
		return 0, false
	}
	return a.svc.Mirror.Count(), true
}

func (a projectSyncAdapter) CloneCount() int64 {
	if a.svc == nil {
		return 0
	}
	return int64(len(a.svc.State().Clones))
}

func mapProjectSyncError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, psync.ErrNotOffered):
		return mappedProjectSyncError{sentinel: httptransport.ErrProjectSyncNotOffered, err: err}
	case errors.Is(err, psync.ErrSourceMismatch):
		return mappedProjectSyncError{sentinel: httptransport.ErrProjectSyncSourceMismatch, err: err}
	case errors.Is(err, psync.ErrCloneTarget):
		return mappedProjectSyncError{sentinel: httptransport.ErrProjectSyncCloneTarget, err: err}
	case errors.Is(err, psync.ErrCloneBusy):
		return mappedProjectSyncError{sentinel: httptransport.ErrProjectSyncCloneBusy, err: err}
	case errors.Is(err, psync.ErrInvalid):
		return mappedProjectSyncError{sentinel: httptransport.ErrProjectSyncInvalid, err: err}
	case errors.Is(err, psync.ErrNoCloneRoot):
		return mappedProjectSyncError{sentinel: httptransport.ErrProjectSyncNoCloneRoot, err: err}
	default:
		return err
	}
}
