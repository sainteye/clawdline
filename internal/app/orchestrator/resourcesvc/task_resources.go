package resourcesvc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/taskresources"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/task"
	"github.com/sainteye/clawdline/internal/domain/taskresource"
)

type managedResourceStore struct {
	ReceiptStore
	taskresources.ResourceRepository
}

// Enable refuses to adopt an existing unmarked directory. Failure
// leaves the service unavailable and new heavy work fenced, not silently unmanaged.
func (s *Service) Enable(stateDir string) error {
	s.ServiceRequired = true
	s.cleanup.pending = true
	service, err := s.FS.OpenManaged(filepath.Join(stateDir, "task-resources-v1"))
	if err != nil {
		return err
	}
	if s.store == nil {
		return errors.New("resource store unavailable")
	}
	st := s.store()
	if st.Receipts == nil || st.Resources == nil {
		return errors.New("resource store unavailable")
	}
	service.Store = managedResourceStore{ReceiptStore: st.Receipts, ResourceRepository: st.Resources}
	service.Clock, service.Owner, service.OtherUsage = s.timing.Now, s.Owner, s.LegacyUsage
	service.Uses = func(ctx context.Context, r taskresource.Resource) string {
		return s.UsePresence(ctx, filepath.Join(service.FS.Path(), r.ID))
	}
	service.FreeSpace = func() (int64, error) {
		r := s.store().Events.Reading(stateDir)
		if !r.HasDiskFree {
			return 0, errors.New("resource_disk_space_unknown")
		}
		return r.DiskFree, nil
	}
	s.Managed = service
	return nil
}

func (s *Service) UsePresence(ctx context.Context, path string) string {
	if presence, available := s.ownership.Uses(ctx, path); available {
		return presence
	}
	return s.FS.UsePresence(ctx, path)
}

func ResourceOwnerScope() taskresources.Scope {
	return taskresources.Scope{Actor: "daemon", AllProjects: true, Inspect: true, Reclaim: true, Publish: true}
}

func evidenceDigest(v any) string {
	raw, _ := json.Marshal(v)
	return digestBytes(raw)
}

func (s *Service) Owner(ctx context.Context, kind, id string) (taskresources.OwnerState, error) {
	out := taskresources.OwnerState{Presence: "unknown", UsePresence: "unknown"}
	switch kind {
	case "task":
		r, err := s.source.ReadTask(ctx, id)
		if err != nil {
			return out, err
		}
		project := r.Repository
		if project == "" {
			project = r.ProjectDir
		}
		out.Owner = taskresource.Owner{Kind: kind, ID: id, Project: project}
		out.Complete = r.State.Terminal() && !r.FinishedAt.IsZero()
		out.CompletedAt = r.FinishedAt.Unix()
		out.OutputRoot = filepath.Join(s.Tasks.Path(id), "artifacts")
		// Store results survive scratch and raw-log expiry. On-disk child results
		// must still agree with the result accepted by the broker.
		if out.Complete && OwnedPath(TaskRoot(s.Tasks), r.Dir, id) {
			if r.Callback != nil {
				out.OutputsSaved = r.Callback.Exit != nil || r.Callback.Signal != "" || r.Verdict != ""
				out.EvidenceDigest = evidenceDigest(struct {
					State    model.State
					Verdict  string
					Callback *model.Callback
				}{r.State, r.Verdict, r.Callback})
			} else if r.Gate != nil && r.Result != nil && r.Result.GateVerdict != nil {
				// Gate collectors persist a typed result outside ordinary result.json.
				out.OutputRoot, out.EvidenceDigest, out.OutputsSaved = s.savedGateOutput(r)
			} else if r.Result != nil {
				stored := *r.Result
				var (
					disk task.Result
					raw  []byte
					e    error
				)
				if stored.ReportRound > 0 && r.HasReview {
					disk, raw, e = s.Tasks.ReadReport(id, stored.ReportRound)
				} else {
					disk, raw, e = s.Tasks.ReadResult(id)
				}
				disk.Secret = ""
				stored.Secret = ""
				out.OutputsSaved = e == nil && sameSavedResult(disk, stored)
				out.EvidenceDigest = evidenceDigest(struct {
					Accepted any
					Raw      string
				}{stored, digestBytes(raw)})
				// Expired artifacts are a recorded removal, not unsaved output.
				_, expired := s.ArtifactsExpired(ctx, id)
				for _, name := range stored.Artifacts {
					if expired {
						break
					}
					path := name
					if !filepath.IsAbs(path) {
						path = filepath.Join(r.Dir, path)
					}
					rel, e := filepath.Rel(out.OutputRoot, path)
					if e != nil || rel == ".." || filepath.IsAbs(rel) || len(rel) > 3 && rel[:3] == ".."+string(filepath.Separator) {
						out.OutputsSaved = false
						break
					}
					if _, e := os.Lstat(path); e != nil {
						out.OutputsSaved = false
						break
					}
				}
			} else if r.ReviewEndReason != "" && r.Verdict != "" {
				out.OutputsSaved = true
				out.EvidenceDigest = evidenceDigest(struct {
					State   model.State
					Verdict string
				}{r.State, r.Verdict})
			}
		}
		if !out.Complete {
			return out, nil
		}
		if r.Callback != nil {
			out.Presence = s.ownership.CallbackPresence(r)
		} else {
			out.Presence, err = childResourcePresence(r, s.ownership.ChildTabs(ctx), func(paths ...string) (string, error) {
				return s.ownership.Occupied(ctx, paths...)
			}, r.Dir)
			if err != nil {
				return out, err
			}
		}
	case "root":
		a, err := s.source.ReadRoot(ctx, id)
		if err != nil {
			return out, err
		}
		out.Owner = taskresource.Owner{Kind: kind, ID: id, Project: a.ProjectDir}
		out.OutputRoot = filepath.Join(s.source.RootDirectory(), id, "artifacts")
		complete, presence, processErr := s.ownership.RootPresence(ctx, a)
		var failure taskresources.Failure
		if errors.As(processErr, &failure) && taskresource.IsProcessTableFailure(failure.Code) {
			return out, failure
		}
		out.Complete, out.Presence = complete, presence
		if a.Closure != nil {
			out.CompletedAt = a.Closure.ClosedAt
		}
		// A safe close is completion, not proof that outcomes were saved. Require
		// a durable delivery from that exact conversation during this assignment.
		if out.Complete && a.Closure.ConversationID != "" {
			events, e := s.store().Events.LatestEvents(ctx, "session.delivered", []string{a.Closure.TerminalID})
			if e == nil {
				if event, ok := events[a.Closure.TerminalID]; ok {
					var receipt struct {
						Conversation string `json:"conversation"`
						At           int64  `json:"at"`
						Summary      string `json:"summary"`
					}
					if json.Unmarshal(event.Payload, &receipt) == nil && receipt.Conversation == a.Closure.ConversationID && receipt.At >= a.Executor.OpenedAt && receipt.At <= a.Closure.ClosedAt && receipt.Summary != "" {
						out.OutputsSaved = true
						out.EvidenceDigest = evidenceDigest(json.RawMessage(event.Payload))
					}
				}
			}
		}
	case "shared_go":
		return s.sharedGoOwner(ctx, id)
	default:
		return out, errors.New("resource_owner_unknown")
	}
	if out.Presence == "absent" {
		out.UsePresence = "absent"
	}
	return out, nil
}

func childResourcePresence(r Task, tabs TabEvidence, occupied func(...string) (string, error), paths ...string) (string, error) {
	_, why, _ := tabs(r)
	if why == WhyOwnerPresent {
		return "present", nil
	}
	if why != "" {
		return "unknown", nil
	}
	inside, err := occupied(paths...)
	if err != nil {
		if taskresource.IsProcessTableFailure(ProcessTableReclaimReason(err)) {
			return "unknown", err
		}
		return "unknown", nil
	}
	if inside != "" {
		return "present", nil
	}
	return "absent", nil
}

// Seal only from source-owned publication facts. Retries after a restart never
// replace an existing manifest; changed output requires explicit owner review.
func (s *Service) sealResourcePage(ctx context.Context, after string) error {
	rows, _, err := s.store().Resources.TaskResourcePage(ctx, after, taskresource.PageRowsLimit, true)
	if err != nil {
		return err
	}
	for _, r := range rows {
		if r.Manifest == "" && r.LastOutcome != "removing" {
			_, _ = s.Managed.Seal(ctx, ResourceOwnerScope(), r.ID)
		}
	}
	return nil
}

func (s *Service) Sweep(ctx context.Context, after string) (taskresources.Result, string, error) {
	if s.Managed == nil {
		return taskresources.Result{}, after, errors.New("resource_service_unavailable")
	}
	if err := s.sealResourcePage(ctx, after); err != nil {
		return taskresources.Result{}, after, err
	}
	return s.Managed.Sweep(ctx, after)
}

// Callback resources are allocated before a process can start. Their paths are
// daemon-owned record fields, not environment variables accepted from a client.
func (s *Service) PrepareCallback(ctx context.Context, r Task, mutate MutateTask) (Task, error) {
	ctx = taskresources.WithCaller(ctx, "callback.start", r.ID)
	if s.Managed == nil {
		if s.ServiceRequired && r.Callback.Intent == model.CallbackIntentHeavy {
			return r, s.AdmitHeavy(ctx)
		}
		return r, nil // read/wait paths remain available; isolated brokers opt in.
	}
	if r.Callback.Intent == model.CallbackIntentHeavy {
		if err := s.AdmitHeavy(ctx); err != nil {
			return r, err
		}
	}
	if err := os.MkdirAll(filepath.Join(r.Dir, "artifacts"), 0o700); err != nil {
		return r, err
	}
	rows, _, err := s.store().Resources.TaskResourcesByOwnerPage(ctx, "task", r.ID, "")
	if err != nil {
		return r, err
	}
	paths := map[taskresource.Class]string{}
	for _, res := range rows {
		if err := s.Managed.FS.Verify(res); err == nil && res.LastOutcome != "removed" {
			paths[res.Class] = filepath.Join(s.Managed.FS.Path(), res.ID)
		}
	}
	for _, class := range []taskresource.Class{taskresource.Scratch, taskresource.Cache} {
		if paths[class] == "" {
			a, err := s.Managed.Allocate(ctx, ResourceOwnerScope(), "task", r.ID, class)
			if err != nil {
				return r, err
			}
			paths[class] = a.Path
		}
	}
	next, err := mutate(ctx, r.ID, "task.resources_allocated", func(x *Task) error {
		if x.State.Terminal() || !x.Callback.StartedAt.IsZero() {
			return errors.New("resource_owner_already_started")
		}
		x.Callback.ScratchPath = paths[taskresource.Scratch]
		x.Callback.CachePath = paths[taskresource.Cache]
		return nil
	})
	if err != nil {
		return next, err
	}
	if r.Callback.Intent != model.CallbackIntentHeavy {
		return next, nil
	}
	return s.AttachSharedGoCache(ctx, next, true, mutate)
}

// New compile admission is distinct from lease renewal: pressure cannot revoke
// a running command's lease or grant permission to delete its inputs.
func (s *Service) AdmitHeavy(ctx context.Context) error {
	if s.Managed == nil {
		return model.Refuse(507, "resource_service_unavailable", "Managed resource service is unavailable.")
	}
	err := s.Managed.Admit(ctx)
	if err == nil {
		return nil
	}
	var failure taskresources.Failure
	pressure := errors.As(err, &failure) && failure.Code == "disk_reserve_unavailable"
	if pressure {
		// Only measured reserve pressure puts cleanup on the compile
		// path. Optional cache maintenance belongs to the periodic sweeper.
		s.pressure.mu.Lock()
		after := s.pressure.after
		s.pressure.mu.Unlock()
		_, next, sweepErr := s.Sweep(ctx, after)
		var sweepFailure taskresources.Failure
		if errors.As(sweepErr, &sweepFailure) && taskresource.IsProcessTableFailure(sweepFailure.Code) {
			err = sweepErr
		} else {
			if sweepErr == nil {
				s.pressure.mu.Lock()
				s.pressure.after = next
				s.pressure.mu.Unlock()
			}
			if s.recovery.ProcessTableStalled() {
				err = taskresources.Failure{Code: taskresource.ProcessTableStalled}
			} else {
				_ = s.recovery.Reclaim(ctx)
				err = s.Managed.Admit(ctx)
				if err == nil {
					return nil
				}
			}
		}
	}
	failure = taskresources.Explain(ctx, err, "admission")
	diagnostic := failure.Diagnostic()
	extra := diagnostic.Fields()
	extra["policy"] = taskresource.DefaultPolicy()
	// Client cancellation does not erase the server's refusal. This records
	// a decision, not proof that its response reached the caller.
	rec, cancel := s.timing.Record(ctx)
	defer cancel()
	raw, _ := json.Marshal(diagnostic)
	subject := diagnostic.CallerID
	if diagnostic.CallbackTaskID != "" {
		subject = diagnostic.CallbackTaskID
	}
	if subject == "" {
		subject = diagnostic.Caller
	}
	recordErr := s.store().Events.Append(rec, ledger.Event{Kind: "resource.admission_refused", Subject: subject, Payload: raw})
	extra["resource_diagnostic_recorded"] = recordErr == nil
	if recordErr != nil {
		log.Printf("resource.admission_refused diagnostic not recorded: code=%s phase=%s", diagnostic.Code, diagnostic.Phase)
	}
	message := "Managed storage could not be verified. Inspect resource diagnostics before retrying."
	switch failure.Code {
	case taskresource.MeasurementChangedCode:
		ref := model.RefuseWith(http.StatusServiceUnavailable, failure.Code, "Storage information changed during measurement. Try again shortly.", extra)
		ref.RetryAfterSeconds = taskresource.MeasurementRetrySecondsLimit
		return ref
	case taskresource.ProcessTableStalled:
		return model.RefuseWith(503, failure.Code, "The process-table read is stuck. End the stuck lsof process or restart the daemon to recover.", extra)
	case taskresource.ProcessTableTimeout:
		return model.RefuseWith(503, failure.Code, "The process-table read timed out. Retry after the process table responds.", extra)
	case "disk_reserve_unavailable":
		message = "Storage limits prevent a new build. Finish or preserve work, then reclaim eligible temporary data and retry."
	}
	return model.RefuseWith(507, failure.Code, message, extra)
}

func CallbackResourceFailure(ctx context.Context, taskID string, err error) string {
	ctx = taskresources.WithCaller(ctx, "callback.start", taskID)
	var diagnostic taskresources.Diagnostic
	code := "resource_preparation_failed"
	if ref, ok := err.(model.Refusal); ok {
		code = ref.Code
		diagnostic, _ = ref.Extra["resource_diagnostic"].(taskresources.Diagnostic)
		if diagnostic.Code == "" {
			diagnostic = (taskresources.Failure{Code: ref.Code}).WithContext(ctx, "callback.prepare", "").Diagnostic()
		}
	}
	if diagnostic.Code == "" {
		failure := taskresources.Explain(ctx, err, "callback.prepare")
		diagnostic, code = failure.Diagnostic(), failure.Code
	}
	raw, _ := json.Marshal(diagnostic)
	return "resource_admission_refused: " + code + "; resource_diagnostic=" + string(raw)
}

// Keep these facts when callback resources still depend on process-group and
// lock evidence. Raw output alone can expire independently.
func (s *Service) CallbackMetadataNeeded(ctx context.Context, id string) bool {
	rows, _, err := s.store().Resources.TaskResourcesByOwnerPage(ctx, "task", id, "")
	if err != nil || len(rows) > 0 {
		return true
	}
	r, err := s.source.ReadTask(ctx, id)
	if err != nil {
		return true
	}
	if r.Callback != nil {
		if _, err := os.Lstat(filepath.Join(r.Dir, "work")); !os.IsNotExist(err) {
			return true // Legacy scratch still needs the callback's lock proof.
		}
		if r.Callback.GoCacheID != "" {
			cache, err := s.store().Resources.TaskResource(ctx, r.Callback.GoCacheID)
			return err != nil || cache.LastOutcome != "removed"
		}
	}
	return false
}

// Use the gate collector's actual durable protocol. A malformed ordinary
// result.json has no gate authority and must not strand all completed caches.
func (s *Service) savedGateOutput(r Task) (string, string, bool) {
	root := filepath.Join(filepath.Dir(TaskRoot(s.Tasks)), "gate-submissions", r.ID)
	receipt, body, err := s.Tasks.ReadGateResult(r.ID)
	if err != nil {
		return root, "", false
	}
	result, err := contract.DecodeWorkGateResult(body)
	if err != nil || receipt.TaskID != r.ID || receipt.Sha256 != digestBytes(body) || receipt.Verdict != result.Verdict {
		return root, "", false
	}
	if !GateResultMatches(r.ID, r.Gate, result) || !reflect.DeepEqual(result, *r.Result.GateVerdict) || !s.source.GateArtifactsVerified(r.ID, result) {
		return root, "", false
	}
	return root, evidenceDigest(struct {
		Accepted any
		Raw      string
	}{r.Result, digestBytes(body)}), true
}

// sameSavedResult compares a result as the store would encode it. A child's
// `"symbols": []` decodes as an empty slice while the stored copy, written
// with omitempty, decodes as nil; both are the same accepted result.
func sameSavedResult(disk, stored task.Result) bool {
	a, ea := json.Marshal(disk)
	b, eb := json.Marshal(stored)
	return ea == nil && eb == nil && bytes.Equal(a, b)
}

// Task artifacts expire. The person decided on 2026-11-23 that a finished
// task keeps artifacts/ for taskresource.ArtifactRetentionSecondsLimit (30
// days) after it ended and its landing settled. Only artifacts/ goes: the
// brief, result.json and the landing stay, so `task show` still has the
// summary, and the standing reclaim row says the files expired rather than
// that there never were any.
const (
	// ReclaimTaskArtifacts is a finished task's artifacts/ directory.
	ReclaimTaskArtifacts = "task_artifacts"
	// WhyArtifactRetention: removed because the retention elapsed.
	WhyArtifactRetention = "artifact_retention_expired"
	// WhyLandingUnsettled: the task still owes a landing, or has a branch
	// and no landing record at all.
	WhyLandingUnsettled = "landing_unsettled"
	// WhyPinned: a registered resource of this task is pinned.
	WhyPinned = "pinned"
	// WhyEndUnknown: the task's end time cannot be read.
	WhyEndUnknown = "ended_at_unknown"
)

// ArtifactRetention is the bound as a duration.
func ArtifactRetention() time.Duration {
	return time.Duration(taskresource.ArtifactRetentionSecondsLimit) * time.Second
}

// ArtifactRetentionState is whether a terminal state is one the person named:
// success, failure, cancelled or spawn_failed. A timeout's child may still be
// working, so its files stay.
func ArtifactRetentionState(s model.State) bool {
	switch s {
	case model.StateSuccess, model.StateFailure, model.StateCancelled, model.StateSpawnFailed:
		return true
	}
	return false
}

// LandingSettled is whether nothing is still owed: landed, incorporated,
// nothing to land or abandoned. A task with no landing record is settled only
// when it never had a branch to land.
func LandingSettled(r Task) bool {
	if r.Landing == nil {
		return r.Worktree == nil
	}
	switch r.Landing.State {
	case model.LandingLanded, model.LandingIncorporated, model.LandingNothingToLand, model.LandingAbandoned:
		return true
	}
	return false
}

// taskPinned answers whether any registered resource of the task is pinned.
// A page that cannot be read, or more than one page, is not a "no".
func (s *Service) taskPinned(ctx context.Context, id string) (pinned bool, known bool) {
	rows, next, err := s.store().Resources.TaskResourcesByOwnerPage(ctx, "task", id, "")
	if err != nil || next != "" {
		return false, false
	}
	for _, r := range rows {
		if r.Pinned {
			return true, true
		}
	}
	return false, true
}

// ReclaimArtifacts decides about one task's artifacts/. Within the
// retention it says nothing at all: a young directory is not a decision worth
// a row. Past it, a removal rests on the same positive answers ReclaimScratch
// needs — owned path, owner gone, nothing reading the files, a stable tree —
// plus a settled landing and no pin, all asked again after the intent is
// recorded.
func (s *Service) ReclaimArtifacts(ctx context.Context, tabs TabEvidence, r Task, now time.Time, dryRun bool) ReclaimDecision {
	dir := filepath.Join(r.Dir, "artifacts")
	if !r.State.Terminal() || !DirExists(dir) {
		return ReclaimDecision{}
	}
	if !ArtifactRetentionState(r.State) {
		return kept(r, ReclaimTaskArtifacts, dir, WhyLive, nil)
	}
	if r.FinishedAt.IsZero() {
		return kept(r, ReclaimTaskArtifacts, dir, WhyEndUnknown, nil)
	}
	retention := ArtifactRetention()
	at := ended(r)
	if now.Sub(at) < retention {
		return ReclaimDecision{}
	}
	evidence := map[string]any{"ended_at": at.Unix(), "retention_seconds": int(retention.Seconds())}
	if !LandingSettled(r) {
		if r.Landing != nil {
			evidence["landing"] = string(r.Landing.State)
		}
		return kept(r, ReclaimTaskArtifacts, dir, WhyLandingUnsettled, evidence)
	}
	if !OwnedPath(TaskRoot(s.Tasks), r.Dir, r.ID) || !OwnedPath(r.Dir, dir, "artifacts") {
		evidence["root"] = TaskRoot(s.Tasks)
		return kept(r, ReclaimTaskArtifacts, dir, WhyPathNotOwned, evidence)
	}
	if pinned, known := s.taskPinned(ctx, r.ID); !known {
		return kept(r, ReclaimTaskArtifacts, dir, WhyUnreadable, evidence)
	} else if pinned {
		return kept(r, ReclaimTaskArtifacts, dir, WhyPinned, evidence)
	}
	checkout := ""
	if r.Worktree != nil {
		checkout = r.Worktree.Path
	}
	gone, why, owner := s.taskOwnerGone(ctx, tabs, r, checkout)
	if !gone {
		evidence["owner"] = owner
		return kept(r, ReclaimTaskArtifacts, dir, why, evidence)
	}
	evidence["owner"] = owner
	snapshot, err := s.FS.InspectLegacyScratch(ctx, dir)
	if err != nil {
		evidence["tree"] = "unverified"
		return kept(r, ReclaimTaskArtifacts, dir, WhyUnreadable, evidence)
	}
	if presence := s.UsePresence(ctx, dir); presence != "absent" {
		why := WhyOwnerUnknown
		if presence == "present" {
			why = WhyOwnerPresent
		}
		evidence["open_files"] = presence
		return kept(r, ReclaimTaskArtifacts, dir, why, evidence)
	}
	bytes := snapshot.Logical
	if snapshot.AllocationKnown {
		bytes = snapshot.Allocated
	}
	d := ReclaimDecision{Task: r.ID, Subject: ReclaimTaskArtifacts, Path: dir, Reason: WhyArtifactRetention,
		Bytes: bytes, Evidence: evidence}
	if dryRun {
		d.Outcome = ReclaimWouldRemove
		return d
	}
	intent := d
	intent.Outcome = ReclaimRemoving
	if err := MarkReclaim(ctx, s.store().Handovers, intent, s.timing.Now()); err != nil {
		evidence["intent"] = err.Error()
		return kept(r, ReclaimTaskArtifacts, dir, WhyUnrecorded, evidence)
	}
	// Every proof again, after the intent: the record, the landing, the
	// pins, the owner, the tree and the readers.
	current, err := s.source.ReadTask(ctx, r.ID)
	if err != nil || !current.State.Terminal() || !LandingSettled(current) || ended(current) != at {
		return kept(r, ReclaimTaskArtifacts, dir, WhyChanged, evidence)
	}
	if pinned, known := s.taskPinned(ctx, r.ID); !known || pinned {
		return kept(r, ReclaimTaskArtifacts, dir, WhyChanged, evidence)
	}
	if gone, why, _ := s.taskOwnerGone(ctx, s.ownership.ChildTabs(ctx), current, checkout); !gone {
		return kept(r, ReclaimTaskArtifacts, dir, why, evidence)
	}
	tree, err := s.FS.InspectLegacyScratch(ctx, dir)
	if err != nil || tree.Digest != snapshot.Digest {
		return kept(r, ReclaimTaskArtifacts, dir, WhyChanged, evidence)
	}
	if s.UsePresence(ctx, dir) != "absent" {
		return kept(r, ReclaimTaskArtifacts, dir, WhyOwnerUnknown, evidence)
	}
	if err := RemoveOwned(s.FS, r.Dir, dir, "artifacts"); err != nil {
		evidence["remove"] = err.Error()
		return kept(r, ReclaimTaskArtifacts, dir, WhyRemoveFailed, evidence)
	}
	d.Outcome = ReclaimRemoved
	return d
}

// taskOwnerGone is ownerGone for a child, and for a callback — which has
// no tab — its own lock and process-group answer followed by the same kernel
// reading of who works inside the directory.
func (s *Service) taskOwnerGone(ctx context.Context, tabs TabEvidence, r Task, checkout string) (bool, string, map[string]any) {
	if r.Callback == nil {
		return OwnerGone(tabs, r, func(paths ...string) (string, error) {
			return s.ownership.Occupied(ctx, paths...)
		}, r.Dir, checkout)
	}
	evidence := map[string]any{"callback": s.ownership.CallbackPresence(r)}
	switch evidence["callback"] {
	case "absent":
	case "present":
		return false, WhyOwnerPresent, evidence
	default:
		return false, WhyOwnerUnknown, evidence
	}
	inside, err := s.ownership.Occupied(ctx, r.Dir, checkout)
	if err != nil {
		evidence["process_table"] = err.Error()
		return false, ProcessTableReclaimReason(err), evidence
	}
	if inside != "" {
		evidence["working_inside"] = inside
		return false, WhyOwnerPresent, evidence
	}
	return true, "", evidence
}

// ArtifactsExpired is the standing record that a task's artifacts/ was
// removed because its retention elapsed, and whether there is one. A read
// that fails is "no record", never a claim that the files expired.
func (s *Service) ArtifactsExpired(ctx context.Context, id string) (ledger.Reclaim, bool) {
	row, err := s.store().Handovers.ReclaimOf(ctx, id, ReclaimTaskArtifacts)
	if err != nil || row.Outcome != ReclaimRemoved || row.Reason != WhyArtifactRetention {
		return ledger.Reclaim{}, false
	}
	return row, true
}

func digestBytes(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
