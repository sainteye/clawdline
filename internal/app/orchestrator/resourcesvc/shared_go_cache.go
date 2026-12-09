package resourcesvc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/taskresources"
	"github.com/sainteye/clawdline/internal/domain/project"
	"github.com/sainteye/clawdline/internal/domain/taskresource"
)

type ChildGoCache struct {
	ID        string `json:"id"`
	Project   string `json:"project"`
	BuildPath string `json:"build_path"`
}

func (s *Service) PrepareChildGoCache(ctx context.Context, r Task, cwd string, mut MutateTask, gitWrites func() bool) (Task, error) {
	// Verification and support launches have a closed writable filesystem.
	// Provider-owned and ask-mode Sessions keep their configured permissions.
	if s.Managed == nil || r.Gate != nil || r.Kind == "support_answer" {
		return r, nil
	}
	switch r.Assistant {
	case project.AssistantCodex:
		if (r.PermissionMode != "edits" && r.PermissionMode != "full") || !gitWrites() {
			return r, nil
		}
	case project.AssistantClaude:
		if r.PermissionMode != "full" {
			return r, nil
		}
	default:
		return r, nil
	}
	// Avoid allocating a resource for a project without a Go workspace.
	for dir := cwd; filepath.IsAbs(dir); dir = filepath.Dir(dir) {
		for _, name := range []string{"go.mod", "go.work"} {
			if info, err := os.Stat(filepath.Join(dir, name)); err == nil && info.Mode().IsRegular() {
				return s.AttachSharedGoCache(ctx, r, true, mut)
			}
		}
		if dir == r.Repository || (r.Worktree != nil && dir == r.Worktree.Path) || dir == filepath.Dir(dir) {
			break
		}
	}
	return r, nil
}

func (s *Service) AttachSharedGoCache(ctx context.Context, r Task, beforeStart bool, mut MutateTask) (Task, error) {
	project := r.Repository
	if project == "" {
		project = r.ProjectDir
	}
	project, ok := s.Projects.CanonicalProjectKey(project)
	if !ok {
		return r, errors.New("resource_project_unknown")
	}
	var next Task
	err := s.Managed.UseSharedGo(ctx, ResourceOwnerScope(), project, func(resource taskresource.Resource, path string) error {
		var err error
		next, err = mut(ctx, r.ID, "task.shared_go_cache_attached", func(x *Task) error {
			if x.Callback == nil && x.State == model.StateQueued && beforeStart {
				cache := ChildGoCache{ID: resource.ID, Project: project, BuildPath: path}
				if x.SharedGoCache != nil && *x.SharedGoCache != cache {
					return errors.New("resource_identity_changed")
				}
				x.SharedGoCache = &cache
				return nil
			}
			if x.Callback == nil || x.State.Terminal() || (beforeStart && !x.Callback.StartedAt.IsZero()) {
				return errors.New("resource_owner_already_started")
			}
			if x.Callback.GoCacheID != "" && (x.Callback.GoCacheID != resource.ID || x.Callback.GoCachePath != path) {
				return errors.New("resource_identity_changed")
			}
			x.Callback.GoCacheID, x.Callback.GoCachePath, x.Callback.GoCacheProject = resource.ID, path, project
			return nil
		})
		return err
	})
	return next, err
}

// The durable consumer records identify which processes must have stopped.
// Their output publication is relevant only to their individual resources.
func (s *Service) sharedGoOwner(ctx context.Context, id string) (taskresources.OwnerState, error) {
	out := taskresources.OwnerState{Presence: "unknown", UsePresence: "unknown"}
	resources, next, err := s.store().Resources.TaskResourcesByOwnerPage(ctx, "shared_go", id, "")
	if err != nil || next != "" || len(resources) != 1 {
		return out, errors.New("resource_shared_cache_unknown")
	}
	resource := resources[0]
	out.Owner = resource.Owner
	// Each owner check, including the recheck at removal, gets fresh readings.
	// Read lazily so callback-only caches never scan child terminals or CWDs.
	read := sync.OnceValue(func() TabEvidence { return s.ownership.ChildTabs(ctx) })
	occupied := s.ownership.OccupancySnapshot(ctx)
	proofs := sha256.New()
	consumers := 0
	after := ""
	for {
		rows, next, err := s.store().Resources.TaskResourceSourcePage(ctx, after)
		if err != nil {
			return out, err
		}
		for _, row := range rows {
			r, err := s.source.DecodeTask(row.Record)
			if err != nil || r.ID != row.ID {
				return out, errors.New("resource_source_unknown")
			}
			use := r.SharedGoCache
			if r.Callback != nil && r.Callback.GoCacheID != "" {
				use = &ChildGoCache{ID: r.Callback.GoCacheID, Project: r.Callback.GoCacheProject, BuildPath: r.Callback.GoCachePath}
			}
			if use == nil || use.ID != resource.ID {
				continue
			}
			if use.Project != resource.Owner.Project || use.BuildPath != filepath.Join(s.Managed.FS.Path(), resource.ID, "go-build") {
				return out, errors.New("resource_shared_use_unverified")
			}
			if !r.State.Terminal() || r.FinishedAt.IsZero() {
				return out, nil
			}
			if !OwnedPath(TaskRoot(s.Tasks), r.Dir, r.ID) {
				return out, errors.New("resource_shared_use_unverified")
			}
			presence, err := s.sharedGoConsumerPresence(r, read, occupied)
			if err != nil {
				return out, err
			}
			if presence != "absent" {
				out.Presence, out.UsePresence = presence, presence
				return out, nil
			}
			out.CompletedAt = max(out.CompletedAt, r.FinishedAt.Unix())
			proofs.Write([]byte(evidenceDigest(struct {
				ID, Terminal, Backend string
				State                 model.State
				Spawned, Finished     time.Time
				Callback              *model.Callback
			}{r.ID, r.ChildTerminalID, r.ChildBackend, r.State, r.SpawnedAt, r.FinishedAt, r.Callback})))
			consumers++
		}
		if next == "" {
			break
		}
		after = next
	}
	if consumers == 0 {
		return out, errors.New("resource_shared_use_missing")
	}
	out.Presence, out.UsePresence = "absent", "absent"
	out.Complete, out.OutputsSaved = true, true
	out.EvidenceDigest = hex.EncodeToString(proofs.Sum(nil))
	return out, nil
}

func (s *Service) sharedGoConsumerPresence(r Task, read func() TabEvidence, occupied func(...string) (string, error)) (string, error) {
	if r.Callback != nil {
		return s.ownership.CallbackPresence(r), nil
	}
	paths := []string{r.Dir}
	if r.Worktree != nil {
		paths = append(paths, r.Worktree.Path)
	}
	return childResourcePresence(r, read(), occupied, paths...)
}

// UseCallbackGoCache lets trusted check tooling attach before its first Go
// command. Scheduling intent does not decide whether compilation data is shared.
// The source callback and canonical Project still own every consumer fact.
func (s *Service) UseCallbackGoCache(ctx context.Context, id string, mut MutateTask) (taskresources.Allocation, error) {
	if s.Managed == nil {
		return taskresources.Allocation{}, errors.New("resource_service_unavailable")
	}
	r, err := s.source.ReadTask(ctx, id)
	if err != nil {
		return taskresources.Allocation{}, err
	}
	if r.Callback == nil || r.State.Terminal() || r.Callback.StartedAt.IsZero() {
		return taskresources.Allocation{}, errors.New("resource_owner_not_allocatable")
	}
	if r.Callback.GoCacheID == "" {
		r, err = s.AttachSharedGoCache(ctx, r, false, mut)
		if err != nil {
			return taskresources.Allocation{}, err
		}
	}
	resource, err := s.store().Resources.TaskResource(ctx, r.Callback.GoCacheID)
	if err != nil {
		return taskresources.Allocation{}, err
	}
	if err = s.Managed.FS.Verify(resource); err != nil {
		return taskresources.Allocation{}, err
	}
	path := filepath.Join(s.Managed.FS.Path(), resource.ID, "go-build")
	sourceProject := r.Repository
	if sourceProject == "" {
		sourceProject = r.ProjectDir
	}
	project, ok := s.Projects.CanonicalProjectKey(sourceProject)
	if !ok || resource.Owner.Kind != "shared_go" || resource.Owner.Project != project || r.Callback.GoCacheProject != project || r.Callback.GoCachePath != path || (resource.LastOutcome != "" && resource.LastOutcome != "kept") {
		return taskresources.Allocation{}, errors.New("resource_shared_use_unverified")
	}
	return taskresources.Allocation{Resource: resource, Path: path, Artifacts: filepath.Join(r.Dir, "artifacts")}, nil
}
