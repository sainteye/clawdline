package taskresources

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"time"

	"github.com/google/uuid"
	"github.com/sainteye/clawdline/internal/adapters/resourcefs"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/domain/taskresource"
)

const sharedGoBuildTrimScope = "resources.shared_go_build_trim"

// TrimSharedGoBuild performs online single-file LRU maintenance on a managed
// shared_go go-build cache without requiring every historical consumer to have
// exited or freezing a whole-tree digest. It preserves pinned resources, root
// verification, durable removing intent, admission invalidation, and go-mod.
func (s *Service) TrimSharedGoBuild(ctx context.Context, scope Scope, id, execution string) (Result, error) {
	if !s.ready() {
		return Result{}, fail("resource_service_unavailable")
	}
	if !scope.Reclaim {
		return Result{}, fail("resource_cleanup_not_allowed")
	}
	if u, err := uuid.Parse(execution); err != nil || u.String() != execution {
		return Result{}, fail("resource_execution_invalid")
	}
	r, err := s.resource(ctx, scope, id)
	if err != nil {
		return Result{}, err
	}
	if r.Owner.Kind != "shared_go" || r.Class != taskresource.Cache {
		return Result{}, fail("resource_class_not_disposable")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	r, err = s.resource(ctx, scope, id)
	if err != nil {
		return Result{}, err
	}
	if r.LastOutcome == "removing" {
		if err := s.recoverResourceLocked(ctx, r); err != nil {
			return Result{}, err
		}
		r, err = s.resource(ctx, scope, id)
		if err != nil {
			return Result{}, err
		}
	}

	policy := s.policy()
	target := policy.CacheBytes
	planDigest := digest(struct {
		Kind, ID, Generation, Identity string
		Target                         int64
	}{"shared_go_build_online", r.ID, r.Generation, r.Identity, target})

	key := store.ReceiptKey{Scope: sharedGoBuildTrimScope, Actor: scope.Actor, Key: execution}
	claim, err := s.Store.LookupReceipt(ctx, key)
	if err != nil {
		return Result{}, err
	}
	if claim.Outcome == store.ReceiptReplay {
		var out Result
		if json.Unmarshal(claim.Answer.Body, &out) != nil || out.Plan != planDigest {
			return Result{}, fail("resource_execution_conflict")
		}
		out.Replayed = true
		return out, nil
	}
	if claim.Outcome == store.ReceiptPending {
		return Result{}, fail("resource_execution_pending")
	}
	if claim.Outcome == store.ReceiptExpired {
		return Result{}, fail("resource_execution_expired")
	}

	claim, err = s.Store.ClaimReceipt(ctx, key, planDigest, store.ReceiptPolicy{}, s.now())
	if err != nil {
		return Result{}, err
	}
	if claim.Outcome != store.ReceiptNew && claim.Outcome != store.ReceiptOrphaned {
		return Result{}, fail("resource_execution_not_claimed")
	}

	out := Result{Execution: execution, Plan: planDigest, Items: []Receipt{}, OutcomeUnknown: claim.Outcome == store.ReceiptOrphaned}
	completed := false
	defer func() {
		if completed {
			return
		}
		unknown := Result{
			Execution:      execution,
			Plan:           planDigest,
			OutcomeUnknown: true,
			Items:          []Receipt{{Resource: r.ID, Outcome: "unknown", Reason: "interrupted_execution"}},
		}
		body, _ := json.Marshal(unknown)
		_ = s.Store.CompleteReceipt(context.WithoutCancel(ctx), key, store.ReceiptAnswer{Status: 200, Body: body})
	}()

	if out.OutcomeUnknown {
		out.Items = append(out.Items, Receipt{Resource: r.ID, Outcome: "unknown", Reason: "interrupted_execution"})
		body, _ := json.Marshal(out)
		if err := s.Store.CompleteReceipt(ctx, key, store.ReceiptAnswer{Status: 200, Body: body}); err != nil {
			return Result{}, fail("resource_receipt_unknown")
		}
		completed = true
		return out, nil
	}

	row := Receipt{Resource: r.ID, Outcome: "kept"}
	switch {
	case r.Pinned:
		row.Reason = "pinned"
	case r.LastOutcome == "removed":
		row.Outcome, row.Reason = "removed", r.LastReason
	case r.LastOutcome == "removing":
		row.Reason = "cleanup_in_progress"
	default:
		if err := s.FS.Verify(r); err != nil {
			if errors.Is(err, resourcefs.ErrChanged) {
				row.Reason = "identity_changed"
			} else {
				row.Reason = "path_not_owned"
			}
		} else {
			row, err = s.trimSharedGoBuildOnlineLocked(ctx, scope, r, planDigest, execution, policy)
			if err != nil {
				return Result{}, err
			}
		}
	}

	out.Items = append(out.Items, row)
	body, _ := json.Marshal(out)
	if err := s.Store.CompleteReceipt(ctx, key, store.ReceiptAnswer{Status: 200, Body: body}); err != nil {
		return Result{}, fail("resource_receipt_unknown")
	}
	completed = true
	return out, nil
}

func (s *Service) trimSharedGoBuildOnlineLocked(
	ctx context.Context,
	scope Scope,
	r taskresource.Resource,
	planDigest, execution string,
	policy taskresource.Policy,
) (Receipt, error) {
	row := Receipt{Resource: r.ID, Outcome: "kept"}
	target := policy.CacheBytes
	if s.FreeSpace != nil {
		if free, err := s.FreeSpace(); err == nil && free < policy.DiskReserve {
			if measured, mErr := s.FS.MeasureSharedGoBuild(ctx, r, taskresource.SharedGoBuildScanFilesLimit); mErr == nil {
				size := measured.Snapshot.Logical
				if measured.Snapshot.AllocationKnown {
					size = measured.Snapshot.Allocated
				}
				target = min(target, max(int64(0), size-(policy.DiskReserve-free)))
			}
		}
	}

	r.LastPlan, r.LastTargets = planDigest, r.ID
	var endChange func()
	defer func() {
		if endChange != nil {
			endChange()
		}
	}()
	var intentErr error
	protect := time.Duration(taskresource.SharedGoBuildProtectSecondsLimit) * time.Second
	rep, trimErr := s.FS.TrimSharedGoBuildOnline(ctx, r, target, protect, s.now(), taskresource.SharedGoBuildScanFilesLimit, func() (bool, error) {
		if s.Fault != nil {
			if err := s.Fault("before_intent", r.ID); err != nil {
				intentErr = err
				return false, err
			}
		}
		if _, err := s.mark(ctx, r, execution, scope.Actor, "removing", "shared_go_build_budget"); err != nil {
			intentErr = err
			return false, err
		}
		if s.Fault != nil {
			if err := s.Fault("after_intent", r.ID); err != nil {
				intentErr = err
				return false, err
			}
		}
		current, err := s.Store.TaskResource(ctx, r.ID)
		if err != nil || current.Pinned || current.Generation != r.Generation || current.Identity != r.Identity || s.FS.Verify(current) != nil {
			row.Reason = "resource_changed_before_remove"
			_, markErr := s.mark(ctx, r, execution, scope.Actor, "kept", row.Reason)
			intentErr = markErr
			return false, markErr
		}
		endChange = s.beginUsageChange()
		return true, nil
	})
	if intentErr != nil {
		return Receipt{}, intentErr
	}
	row.RemovedFiles = rep.RemovedFiles
	row.SkippedFiles = rep.SkippedFiles
	row.ProtectedFiles = rep.ProtectedFiles
	row.UnknownFiles = rep.UnknownFiles
	row.LowerBound = rep.LowerBound

	if endChange == nil {
		if row.Reason != "" {
			return row, nil
		}
		switch {
		case errors.Is(trimErr, resourcefs.ErrInventoryIncomplete):
			row.Reason = "shared_go_measurement_incomplete"
		case trimErr != nil:
			row.Reason = "shared_cache_trim_failed"
		case rep.ProtectedFiles > 0 || rep.UnknownFiles > 0 || rep.SkippedFiles > 0:
			row.Reason = "shared_cache_no_trim_candidates"
		default:
			row.Reason = "shared_cache_within_budget"
		}
		return row, nil
	}

	row.LogicalBytes = rep.Removed.Logical
	row.AllocatedBytes = rep.Removed.Allocated
	row.AllocationKnown = rep.Removed.AllocationKnown
	if trimErr != nil {
		row.Reason = "shared_cache_trim_failed"
	} else if rep.RemovedFiles == 0 {
		row.Reason = "shared_cache_no_trim_candidates"
	} else {
		row.Reason = "shared_cache_trimmed"
	}
	return row, s.finishRemovalLocked(ctx, r, execution, scope.Actor, row)
}

// UseSharedGo attaches a source-owned command before releasing the same fence
// used by plan/apply. A callback cannot start between the last idle observation
// and removal. This never adopts a user-selected GOCACHE.
func (s *Service) UseSharedGo(ctx context.Context, scope Scope, project string, attach func(taskresource.Resource, string) error) error {
	if !s.ready() || !scope.Publish || !filepath.IsAbs(project) {
		return fail("resource_publish_not_allowed")
	}
	owner := taskresource.Owner{Kind: "shared_go", ID: uuid.NewSHA1(uuid.NameSpaceURL, []byte(project)).String(), Project: project}
	probe := taskresource.Resource{Owner: owner}
	if !scope.allows(probe) {
		return fail("resource_scope_not_allowed")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, next, err := s.Store.TaskResourcesByOwnerPage(ctx, owner.Kind, owner.ID, "")
	if err != nil {
		return err
	}
	if next != "" {
		return fail("resource_shared_cache_ambiguous")
	}
	var selected taskresource.Resource
	for _, r := range rows {
		if r.Owner != owner || r.Class != taskresource.Cache {
			return fail("resource_identity_changed")
		}
		if r.LastOutcome == "removing" {
			// An interrupted trim must not strand a verified shared cache until
			// the next periodic sweep. Reconciliation preserves bytes and keeps
			// another live handle's pending execution fenced.
			if err := s.recoverResourceLocked(ctx, r); err != nil {
				return err
			}
			r, err = s.Store.TaskResource(ctx, r.ID)
			if err != nil {
				return err
			}
		}
		if r.LastOutcome != "" && r.LastOutcome != "kept" {
			return fail("resource_cleanup_in_progress")
		}
		if selected.ID != "" {
			return fail("resource_shared_cache_ambiguous")
		}
		if err := s.FS.Verify(r); err != nil {
			return err
		}
		selected = r
	}
	endChange := s.beginUsageChange()
	defer endChange()
	if selected.ID == "" {
		selected = taskresource.Resource{ID: uuid.NewString(), Generation: uuid.NewString(), Owner: owner, Class: taskresource.Cache, CreatedAt: s.now().Unix()}
		selected.RelativePath = selected.ID
		selected.Identity, err = s.FS.Allocate(selected.ID, selected.Generation)
		if err != nil {
			return err
		}
		if err := s.Store.RegisterTaskResource(ctx, selected); err != nil {
			return err
		}
	}
	path, err := s.FS.GoCachePath(selected)
	if err != nil {
		return err
	}
	// A previous publication belongs to the previous set of consumers. Only
	// the source-owned sealer may publish the expanded set after it finishes.
	if _, err := s.Store.UpdateTaskResource(ctx, selected.ID, "resource.shared_use", s.now(), func(r *taskresource.Resource) error {
		r.Manifest = ""
		return nil
	}); err != nil {
		return err
	}
	return attach(selected, path)
}

func (s *Service) populateSharedGoSnapshot(ctx context.Context, r taskresource.Resource, i *Inspection) {
	if r.Owner.Kind != "shared_go" || r.Class != taskresource.Cache {
		return
	}
	if m, err := s.FS.MeasureSharedGoBuild(ctx, r, taskresource.SharedGoBuildScanFilesLimit); err == nil {
		i.Snapshot = m.Snapshot
	}
}

func canOnlineTrimSharedGo(i Inspection) bool {
	if i.Resource.Owner.Kind != "shared_go" || i.Resource.Class != taskresource.Cache || i.Resource.Pinned {
		return false
	}
	switch i.Decision.Reason {
	case "completion_missing", "owner_present", "owner_unknown", "use_present", "use_unknown", "outputs_unsealed", "resource_tree_unverified":
		return true
	default:
		return false
	}
}

func collectSweepTargets(ctx context.Context, items []Inspection) (ids, onlineSharedGo []string, processErr error) {
	for _, i := range items {
		if i.Decision.Outcome == "eligible" {
			ids = append(ids, i.Resource.ID)
		} else if canOnlineTrimSharedGo(i) {
			onlineSharedGo = append(onlineSharedGo, i.Resource.ID)
		}
		if processErr == nil {
			processErr = processTableDecisionFailure(ctx, i.Decision.Reason, "cleanup.inspect", i.Resource.ID)
		}
	}
	return ids, onlineSharedGo, processErr
}

func (s *Service) sweepOnlineSharedGo(ctx context.Context, scope Scope, out Result, ids []string, next string, processErr error) (Result, string, error) {
	for _, id := range ids {
		if !s.sharedGoNeedsOnlineTrim(ctx, scope, id) {
			continue
		}
		trimResult, trimErr := s.TrimSharedGoBuild(ctx, scope, id, uuid.NewString())
		if trimErr != nil {
			return out, next, trimErr
		}
		out.Items = append(out.Items, trimResult.Items...)
	}
	return out, next, processErr
}

func (s *Service) sharedGoNeedsOnlineTrim(ctx context.Context, scope Scope, id string) bool {
	if ctx.Err() != nil {
		return true
	}
	r, err := s.resource(ctx, scope, id)
	if err != nil {
		return true
	}
	if r.Owner.Kind != "shared_go" || r.Class != taskresource.Cache || r.Pinned {
		return false
	}
	policy := s.policy()
	if s.FreeSpace != nil {
		if free, err := s.FreeSpace(); err != nil || free < policy.DiskReserve {
			return true
		}
	}
	m, err := s.FS.MeasureSharedGoBuild(ctx, r, taskresource.SharedGoBuildScanFilesLimit)
	if err != nil || m.LowerBound {
		// Fail closed: let TrimSharedGoBuild report incomplete scans or errors
		// rather than misclassifying them as within budget.
		return true
	}
	size := m.Snapshot.Logical
	if m.Snapshot.AllocationKnown {
		size = m.Snapshot.Allocated
	}
	return size > policy.CacheBytes
}

func (s *Service) lookupRecoveryReceipt(ctx context.Context, r taskresource.Resource) (store.ReceiptKey, store.ReceiptClaim, error) {
	key := store.ReceiptKey{Scope: "resources.cleanup", Actor: r.LastActor, Key: r.LastExecution}
	claim, err := s.Store.LookupReceipt(ctx, key)
	if err != nil {
		return key, claim, err
	}
	if claim.Outcome == store.ReceiptMissing && r.Owner.Kind == "shared_go" && r.Class == taskresource.Cache {
		onlineKey := store.ReceiptKey{Scope: sharedGoBuildTrimScope, Actor: r.LastActor, Key: r.LastExecution}
		onlineClaim, err := s.Store.LookupReceipt(ctx, onlineKey)
		if err != nil {
			return key, claim, err
		}
		if onlineClaim.Outcome != store.ReceiptMissing {
			return onlineKey, onlineClaim, nil
		}
	}
	return key, claim, nil
}

func (s *Service) trimSharedGoLocked(ctx context.Context, scope Scope, item Inspection, r taskresource.Resource, execution string) (Receipt, error) {
	row := Receipt{Resource: r.ID, Outcome: "kept"}
	// This read informs a trim while mu fences managed writers. It leaves the
	// published measurement and admission ticket alone.
	u, err := s.measureUsage(ctx)
	if err != nil {
		row.Reason = Explain(ctx, err, "cleanup.measure").Code
		return row, nil
	}
	size := item.Snapshot.Logical
	if item.Snapshot.AllocationKnown {
		size = item.Snapshot.Allocated
	}
	policy := s.policy()
	target := policy.CacheBytes
	if u.CacheTotal > policy.CacheTotal {
		target = min(target, max(int64(0), size-(u.CacheTotal-policy.CacheTotal)))
	}
	if u.Available < policy.DiskReserve {
		target = min(target, max(int64(0), size-(policy.DiskReserve-u.Available)))
	}
	if size <= target {
		row.Reason = "shared_cache_within_budget"
		return row, nil
	}

	var endChange func()
	defer func() {
		if endChange != nil {
			endChange()
		}
	}()
	var intentErr error
	row.Reason = "shared_cache_no_trim_candidates"
	removed, trimErr := s.FS.TrimGoCache(ctx, r, item.Snapshot.Digest, target, func() (bool, error) {
		reason, err := s.prepareRemovalLocked(ctx, scope, item, r, execution)
		intentErr = err
		if reason != "" || err != nil {
			row.Reason = reason
			return false, err
		}
		endChange = s.beginUsageChange()
		return true, nil
	})
	if intentErr != nil {
		return Receipt{}, intentErr
	}
	if trimErr != nil {
		row.Reason = "shared_cache_trim_failed"
	} else if endChange != nil {
		row.Reason = "shared_cache_trimmed"
	}
	if endChange == nil {
		return row, nil
	}
	row.LogicalBytes, row.AllocatedBytes, row.AllocationKnown = removed.Logical, removed.Allocated, removed.AllocationKnown
	return row, s.finishRemovalLocked(ctx, r, execution, scope.Actor, row)
}
