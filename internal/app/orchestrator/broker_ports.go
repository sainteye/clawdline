package orchestrator

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/sainteye/clawdline/internal/app/taskresources"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/project"
	"github.com/sainteye/clawdline/internal/domain/repository"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/squad"
	"github.com/sainteye/clawdline/internal/domain/task"
	"github.com/sainteye/clawdline/internal/domain/taskresource"
	"github.com/sainteye/clawdline/internal/domain/workflow"
)

var (
	errTerminalPortUnavailable   = errors.New("broker terminal port does not support requested operation")
	errOwnedChildPortUnavailable = errors.New("broker owned-child port does not support requested operation")
)

// TerminalOp names an optional capability on TerminalPort so callers can check
// whether a host supports an operation before attempting it (matching the
// prior nil-callback semantics for partial test doubles).
type TerminalOp uint8

const (
	TerminalOpType TerminalOp = iota + 1
	TerminalOpTypeBoundWork
	TerminalOpSubmitHeld
	TerminalOpTypePrepared
	TerminalOpScreen
)

// TerminalPort encapsulates all terminal input/screen interactions the broker
// performs through the daemon's terminal lanes and live readings.
type TerminalPort interface {
	HoldsTyped(screen, typed string) bool
	Supports(op TerminalOp) bool
	Type(ctx context.Context, terminalID, text string) error
	TypeBoundWork(ctx context.Context, target session.Session, text string, before func(context.Context, session.Session) error) error
	SubmitHeld(ctx context.Context, terminalID, typed string) error
	TypePrepared(ctx context.Context, terminalID, text string, prepare Prepare) error
	StashRebound() bool
	Choosing(ctx context.Context, terminalID string) bool
	Screen(ctx context.Context, terminalID string) (string, bool)
}

// TerminalPortFuncs adapts function callbacks to TerminalPort for tests and
// lightweight callers. Any nil callback reports Supports(op) == false and fails
// closed when invoked.
type TerminalPortFuncs struct {
	OnHoldsTyped    func(screen, typed string) bool
	OnType          func(ctx context.Context, terminalID, text string) error
	OnTypeBoundWork func(ctx context.Context, target session.Session, text string, before func(context.Context, session.Session) error) error
	OnSubmitHeld    func(ctx context.Context, terminalID, typed string) error
	OnTypePrepared  func(ctx context.Context, terminalID, text string, prepare Prepare) error
	OnStashRebound  func() bool
	OnChoosing      func(ctx context.Context, terminalID string) bool
	OnScreen        func(ctx context.Context, terminalID string) (string, bool)
}

func (f TerminalPortFuncs) Supports(op TerminalOp) bool {
	switch op {
	case TerminalOpType:
		return f.OnType != nil
	case TerminalOpTypeBoundWork:
		return f.OnTypeBoundWork != nil
	case TerminalOpSubmitHeld:
		return f.OnSubmitHeld != nil
	case TerminalOpTypePrepared:
		return f.OnTypePrepared != nil
	case TerminalOpScreen:
		return f.OnScreen != nil
	default:
		return false
	}
}

func (f TerminalPortFuncs) Type(ctx context.Context, terminalID, text string) error {
	if f.OnType == nil {
		return errTerminalPortUnavailable
	}
	return f.OnType(ctx, terminalID, text)
}

func (f TerminalPortFuncs) TypeBoundWork(ctx context.Context, target session.Session, text string, before func(context.Context, session.Session) error) error {
	if f.OnTypeBoundWork == nil {
		return errTerminalPortUnavailable
	}
	return f.OnTypeBoundWork(ctx, target, text, before)
}

func (f TerminalPortFuncs) SubmitHeld(ctx context.Context, terminalID, typed string) error {
	if f.OnSubmitHeld == nil {
		return errTerminalPortUnavailable
	}
	return f.OnSubmitHeld(ctx, terminalID, typed)
}

func (f TerminalPortFuncs) TypePrepared(ctx context.Context, terminalID, text string, prepare Prepare) error {
	if f.OnTypePrepared == nil {
		return errTerminalPortUnavailable
	}
	return f.OnTypePrepared(ctx, terminalID, text, prepare)
}

func (f TerminalPortFuncs) StashRebound() bool {
	if f.OnStashRebound == nil {
		return false
	}
	return f.OnStashRebound()
}

func (f TerminalPortFuncs) Choosing(ctx context.Context, terminalID string) bool {
	if f.OnChoosing == nil {
		return false
	}
	return f.OnChoosing(ctx, terminalID)
}

func (f TerminalPortFuncs) Screen(ctx context.Context, terminalID string) (string, bool) {
	if f.OnScreen == nil {
		return "", false
	}
	return f.OnScreen(ctx, terminalID)
}

// OwnedChildOp names an optional capability on OwnedChildPort.
type OwnedChildOp uint8

const (
	OwnedChildOpOpenChild OwnedChildOp = iota + 1
	OwnedChildOpOpenSession
	OwnedChildOpOpenSessionFor
	OwnedChildOpCloseChild
)

// OwnedChildPort manages protocol-owned assistant sessions and child lifecycles
// (such as Antigravity and Grok) on behalf of the broker.
type OwnedChildPort interface {
	Supports(op OwnedChildOp) bool
	Available(ctx context.Context) bool
	ProviderAvailable(ctx context.Context, assistant string) bool
	OpenChild(ctx context.Context, r Record, cwd, launchID string, files squad.LaunchFiles, workflow workflow.Prepared) (OwnedChild, error)
	OpenSession(ctx context.Context, cwd, name, model, persona string, addDirs []string) (session.Session, error)
	OpenSessionFor(ctx context.Context, cwd, name, model, persona string, addDirs []string, assistant string) (session.Session, error)
	CloseChild(ctx context.Context, pane, nativeID, cwd string) error
}

// OwnedChildPortFuncs adapts function callbacks to OwnedChildPort for tests.
type OwnedChildPortFuncs struct {
	OnAvailable         func(context.Context) bool
	OnProviderAvailable func(context.Context, string) bool
	OnOpenChild         func(context.Context, Record, string, string, squad.LaunchFiles, workflow.Prepared) (OwnedChild, error)
	OnOpenSession       func(ctx context.Context, cwd, name, model, persona string, addDirs []string) (session.Session, error)
	OnOpenSessionFor    func(ctx context.Context, cwd, name, model, persona string, addDirs []string, assistant string) (session.Session, error)
	OnCloseChild        func(ctx context.Context, pane, nativeID, cwd string) error
}

func (f OwnedChildPortFuncs) Supports(op OwnedChildOp) bool {
	switch op {
	case OwnedChildOpOpenChild:
		return f.OnOpenChild != nil
	case OwnedChildOpOpenSession:
		return f.OnOpenSession != nil
	case OwnedChildOpOpenSessionFor:
		return f.OnOpenSessionFor != nil
	case OwnedChildOpCloseChild:
		return f.OnCloseChild != nil
	default:
		return false
	}
}

func (f OwnedChildPortFuncs) Available(ctx context.Context) bool {
	return f.OnAvailable != nil && f.OnOpenChild != nil && f.OnAvailable(ctx)
}

func (f OwnedChildPortFuncs) ProviderAvailable(ctx context.Context, assistant string) bool {
	return f.OnProviderAvailable != nil && f.OnOpenChild != nil && f.OnProviderAvailable(ctx, assistant)
}

func (f OwnedChildPortFuncs) OpenChild(ctx context.Context, r Record, cwd, launchID string, files squad.LaunchFiles, workflow workflow.Prepared) (OwnedChild, error) {
	if f.OnOpenChild == nil {
		return OwnedChild{}, errOwnedChildPortUnavailable
	}
	return f.OnOpenChild(ctx, r, cwd, launchID, files, workflow)
}

func (f OwnedChildPortFuncs) OpenSession(ctx context.Context, cwd, name, model, persona string, addDirs []string) (session.Session, error) {
	if f.OnOpenSession == nil {
		return session.Session{}, errOwnedChildPortUnavailable
	}
	return f.OnOpenSession(ctx, cwd, name, model, persona, addDirs)
}

func (f OwnedChildPortFuncs) OpenSessionFor(ctx context.Context, cwd, name, model, persona string, addDirs []string, assistant string) (session.Session, error) {
	if f.OnOpenSessionFor == nil {
		return session.Session{}, errOwnedChildPortUnavailable
	}
	return f.OnOpenSessionFor(ctx, cwd, name, model, persona, addDirs, assistant)
}

func (f OwnedChildPortFuncs) CloseChild(ctx context.Context, pane, nativeID, cwd string) error {
	if f.OnCloseChild == nil {
		return errOwnedChildPortUnavailable
	}
	return f.OnCloseChild(ctx, pane, nativeID, cwd)
}

// LaunchPort provides project-level launch preparation: Claude workspace trust,
// shared memory text, integration instructions, and workflow preparation.
type LaunchPort interface {
	TrustClaudeProject(dir string) error
	Memory(dir string) string
	IntegrationInstructions(ctx context.Context, root string) (string, error)
	SupportsWorkflow() bool
	PrepareWorkflow(ctx context.Context, root, model, parent string, audience project.LaunchAudience) (workflow.Prepared, error)
}

// LaunchPortFuncs adapts function callbacks to LaunchPort for tests.
type LaunchPortFuncs struct {
	OnTrustClaudeProject         func(dir string) error
	OnMemory                     func(dir string) string
	OnIntegrationInstructions    func(ctx context.Context, root string) (string, error)
	OnPrepareWorkflow            func(ctx context.Context, root, model, parent string) (workflow.Prepared, error)
	OnPrepareWorkflowForAudience func(ctx context.Context, root, model, parent string, audience project.LaunchAudience) (workflow.Prepared, error)
}

func (f LaunchPortFuncs) TrustClaudeProject(dir string) error {
	if f.OnTrustClaudeProject == nil {
		return nil
	}
	return f.OnTrustClaudeProject(dir)
}

func (f LaunchPortFuncs) Memory(dir string) string {
	if f.OnMemory == nil {
		return ""
	}
	return f.OnMemory(dir)
}

func (f LaunchPortFuncs) IntegrationInstructions(ctx context.Context, root string) (string, error) {
	if f.OnIntegrationInstructions == nil {
		return "", nil
	}
	return f.OnIntegrationInstructions(ctx, root)
}

func (f LaunchPortFuncs) SupportsWorkflow() bool {
	return f.OnPrepareWorkflowForAudience != nil || f.OnPrepareWorkflow != nil
}

func (f LaunchPortFuncs) PrepareWorkflow(ctx context.Context, root, model, parent string, audience project.LaunchAudience) (workflow.Prepared, error) {
	if f.OnPrepareWorkflowForAudience != nil {
		return f.OnPrepareWorkflowForAudience(ctx, root, model, parent, audience)
	}
	if f.OnPrepareWorkflow != nil {
		return f.OnPrepareWorkflow(ctx, root, model, parent)
	}
	return workflow.Prepared{}, nil
}

// Nil-safe broker accessors over TerminalIO, OwnedChildren, and Launch.

func (b *Broker) canType() bool {
	return b.TerminalIO != nil && b.TerminalIO.Supports(TerminalOpType)
}

func (b *Broker) canTypeBoundWork() bool {
	return b.TerminalIO != nil && b.TerminalIO.Supports(TerminalOpTypeBoundWork)
}

func (b *Broker) canSubmitHeld() bool {
	return b.TerminalIO != nil && b.TerminalIO.Supports(TerminalOpSubmitHeld)
}

func (b *Broker) canTypePrepared() bool {
	return b.TerminalIO != nil && b.TerminalIO.Supports(TerminalOpTypePrepared)
}

func (b *Broker) canReadScreen() bool {
	return b.TerminalIO != nil && b.TerminalIO.Supports(TerminalOpScreen)
}

func (b *Broker) isChoosing(ctx context.Context, terminalID string) bool {
	return b.TerminalIO != nil && b.TerminalIO.Choosing(ctx, terminalID)
}

func (b *Broker) stashRebound() bool {
	return b.TerminalIO != nil && b.TerminalIO.StashRebound()
}

func (b *Broker) captureScreen(ctx context.Context, terminalID string) (string, bool) {
	if !b.canReadScreen() {
		return "", false
	}
	return b.TerminalIO.Screen(ctx, terminalID)
}

func (b *Broker) canOpenOwnedChild() bool {
	return b.OwnedChildren != nil && b.OwnedChildren.Supports(OwnedChildOpOpenChild)
}

func (b *Broker) canOpenOwnedSession() bool {
	return b.OwnedChildren != nil && b.OwnedChildren.Supports(OwnedChildOpOpenSession)
}

func (b *Broker) canOpenOwnedSessionFor() bool {
	return b.OwnedChildren != nil && b.OwnedChildren.Supports(OwnedChildOpOpenSessionFor)
}

func (b *Broker) canCloseOwnedChild() bool {
	return b.OwnedChildren != nil && b.OwnedChildren.Supports(OwnedChildOpCloseChild)
}

func (b *Broker) supportsWorkflow() bool {
	return b.Launch != nil && b.Launch.SupportsWorkflow()
}

func (b *Broker) trustClaudeProject(dir string) error {
	if b.Launch == nil {
		return nil
	}
	return b.Launch.TrustClaudeProject(dir)
}

func (f TerminalPortFuncs) HoldsTyped(screen, typed string) bool {
	return f.OnHoldsTyped != nil && f.OnHoldsTyped(screen, typed)
}

// GitPort performs repository and worktree operations for the broker.
type GitPort interface {
	AddDetachedWorktree(ctx context.Context, repo, path, commit string) error
	AddWorktree(ctx context.Context, repo, path, branch, base string) error
	AdvanceBranch(ctx context.Context, repo, branch, from, to string) error
	ApplyToTree(ctx context.Context, repo, base string, patch []byte) (string, error)
	BinaryDiff(ctx context.Context, repo, from, to string) ([]byte, error)
	BranchExists(ctx context.Context, repo, branch string) (exists bool, known bool)
	BranchesContaining(ctx context.Context, repo, commit string) ([]string, error)
	CleanForClose(ctx context.Context, checkout string) (clean, known bool)
	CommitMessage(ctx context.Context, repo, commit string) (string, error)
	CommitTree(ctx context.Context, repo, tree, parent, message string) (string, error)
	Commits(ctx context.Context, repo, base, branch string) (int, bool)
	CreateRef(ctx context.Context, repo, ref, commit string) error
	DeleteRefCAS(ctx context.Context, repo, ref, expectedCommit string) error
	DeliveryPresence(ctx context.Context, repo, base, head, at string) (repository.Presence, error)
	Dirty(ctx context.Context, worktree string) (dirty bool, known bool)
	Filtered(ctx context.Context, checkout string) (bool, error)
	IsAncestor(ctx context.Context, repo, commit, branch string) (bool, error)
	Merged(ctx context.Context, repo, branch, target string) (merged bool, known bool)
	PatchesIn(ctx context.Context, repo, upstream, head, base string) (missing, total int, err error)
	PruneWorktrees(ctx context.Context, repo string) error
	ReadBranchPresence(ctx context.Context, repo string, branches []string) (map[string]bool, error)
	RefCommit(ctx context.Context, repo, ref string) (string, error)
	RemoveCleanWorktree(ctx context.Context, repo, path string) error
	RemoveWorktree(ctx context.Context, repo, path string) error
	ResolveCommit(ctx context.Context, repo, rev string) (string, error)
	SnapshotCheckout(ctx context.Context, checkout string) (repository.Snapshot, error)
	SnapshotWorkerCheckout(ctx context.Context, checkout string) (repository.Snapshot, string, error)
	Toplevel(ctx context.Context, dir string) (string, error)
	Tree(ctx context.Context, repo, commit string) (string, error)
	UpstreamEquivalents(ctx context.Context, repo, upstream, head, base string) ([]string, error)
	ValidBranchName(ctx context.Context, name string) bool
	WorktreeActivity(ctx context.Context, cwd string) (string, error)
	WorktreeCommitSince(ctx context.Context, dir string, since int64) (string, error)
	Worktrees(ctx context.Context, repo string) ([]repository.WorktreeEntry, error)
	NestedRepository(checkout string) (string, error)
}

// ProjectsPort resolves filesystem-backed project identity and admits launches.
type ProjectsPort interface {
	Admit(project.LaunchRequest) (project.Launch, error)
	CanonicalProjectKey(dir string) (string, bool)
	ResolveScope(dir string) (project.Scope, bool)
	VerifyProjectWorkspace(ctx context.Context, root, workspace string) error
}

// TaskDirPort publishes task briefings and reads their durable results.
type TaskDirPort interface {
	AdoptReady(id string, body []byte) error
	GateEvidenceUsage(id string) ([]string, int64, error)
	MatchesScheduledBrief(id string, brief map[string]any) bool
	Path(id string) string
	PurgeGateSubmissions(id string) error
	ReadAccepted(id string) (task.Progress, bool)
	ReadGateEvidence(id, artifactID string) (contract.WorkGateEvidenceReceipt, []byte, error)
	ReadGateResult(id string) (contract.WorkGateResultReceipt, []byte, error)
	ReadProgress(id string) (task.Progress, os.FileInfo, bool)
	ReadReady(id string) (task.Result, []byte, bool)
	ReadReport(id string, round int) (task.Result, []byte, error)
	ReadResult(id string) (task.Result, []byte, error)
	StoreGateEvidence(id, key string, meta contract.WorkGateEvidenceSubmission, src io.Reader, at time.Time) (contract.WorkGateEvidenceReceipt, error)
	StoreGateResult(id, key string, body []byte, verdict contract.WorkGateVerdict, at time.Time) (contract.WorkGateResultReceipt, error)
	Write(brief task.Brief, childMD string) (string, error)
	WriteCredential(id, secret string) error
	WriteInvestigationEvidence(id string, body []byte) (string, error)
	Directory() string
	ReadCredential(id, digest string) (string, error)
}

// ResourceFSPort opens managed resources and inspects legacy directories
// without adopting them.
type ResourceFSPort interface {
	OpenManaged(path string) (*taskresources.Service, error)
	InspectLegacyScratch(ctx context.Context, path string) (taskresource.Snapshot, error)
	LegacySize(ctx context.Context, path string) (int64, error)
	Manifest(ctx context.Context, path string) (taskresource.Snapshot, error)
	RemoveLegacyScratchRooted(parentDir, name string) error
	UsePresence(ctx context.Context, path string) string
}

func taskRoot(tasks TaskDirPort) string {
	if tasks == nil {
		return ""
	}
	return tasks.Directory()
}

// Claude Code 2.1.326 and later ask for workspace trust on --add-dir, which
// can also load configuration from that directory. This task's directory only
// supplies files, so pass it as a per-launch additionalDirectories setting.
// Leave other or redirected directories to Claude Code's trust dialog.
func (b *Broker) claudeTaskDirectory(id string) string {
	if !filepath.IsAbs(b.Dir) || taskRoot(b.Tasks) != filepath.Join(b.Dir, "tasks") {
		return ""
	}
	state, err := filepath.EvalSymlinks(b.Dir)
	if err != nil {
		return ""
	}
	root := filepath.Join(state, "tasks")
	for _, dir := range []string{root, filepath.Join(root, id)} {
		if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
			return ""
		}
	}
	return filepath.Join(root, id)
}
