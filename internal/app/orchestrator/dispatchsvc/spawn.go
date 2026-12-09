package dispatchsvc

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/app/tmuxview"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/domain/project"
	"github.com/sainteye/clawdline/internal/domain/terminal"
)

// Spawn opens the child's tab and types the one line that briefs it.
//
// The answer is always a record: a tab that would not open is `spawn_failed`
// with the terminal's own sentence, not an error thrown back at the dispatcher.
// The dispatch succeeded — the task exists and is recorded — and what failed is
// the machine's ability to put a session in front of it, which is a fact about
// the task rather than about the request.
func (b *Service) Spawn(ctx context.Context, r brokerstate.Record, cwd, secret string, opened func()) brokerstate.Record {
	defer opened()
	if err := b.prepareChildTaskFiles(ctx, r, secret); err != nil {
		r.State, r.SpawnError, r.FinishedAt = model.StateSpawnFailed, err.Error(), b.tasks.Now()
		return r
	}
	if r.Model == "" {
		r.Model = b.host.DefaultModel(r.Assistant)
	}
	if (r.Assistant == project.AssistantCodex || r.Assistant == project.AssistantAntigravity) && r.ReasoningEffort == "" {
		r.ReasoningEffort = b.host.DefaultReasoningEffort(r.Assistant)
	}
	if project.OwnedAssistant(r.Assistant) {
		return b.spawnOwnedChild(ctx, r, cwd, opened)
	}
	preflightPersona := r.Persona
	if b.Squad != nil && b.Squad.SupportsResolveSnapshot() && r.Persona != "" {
		preflightPersona = ""
	}
	memory := b.coordination.MemoryFor(cwd)
	parent := ""
	if r.Root != nil {
		parent = r.Root.SessionID
	}
	preparedWorkflow, err := b.prepareWorkflowForAudience(ctx, cwd, parent, RecordAudience(r))
	if err != nil {
		r.State = model.StateSpawnFailed
		r.SpawnError = err.Error()
		r.FinishedAt = b.tasks.Now()
		return r
	}
	workflowOpened := false
	defer func() {
		if !workflowOpened {
			preparedWorkflow.Fail(ctx)
		}
	}()
	integrations := ""
	if b.host.SupportsWorkflow() {
		integrations = preparedWorkflow.Text
	} else {
		integrations, err = b.integrationInstructions(ctx, cwd)
	}
	if err != nil {
		r.State, r.SpawnError, r.FinishedAt = model.StateSpawnFailed, err.Error(), b.tasks.Now()
		return r
	}
	taskRoot, claudeTaskDir := b.childLaunchDirectories(r)
	request := project.LaunchRequest{
		Audience:    RecordAudience(r),
		ProjectRoot: cwd,
		Assistant:   r.Assistant,
		Model:       r.Model,
		// Revalidate the selected provider's vocabulary at the command-line
		// boundary, including defaults read after brief admission.
		ReasoningEffort:           r.ReasoningEffort,
		Language:                  b.host.SessionLanguage(r.Assistant),
		ClaudeAdditionalDirectory: claudeTaskDir,
		// Admitted by name with the brief, and admitted again here for the
		// reason the effort is.
		Persona:                 preflightPersona,
		PersonaDir:              b.coordination.PersonaDir(),
		Memory:                  memory,
		IntegrationInstructions: integrations,
	}
	launch, err := b.tasks.Resources.Projects.Admit(request)
	if err != nil {
		r.State = model.StateSpawnFailed
		r.SpawnError = err.Error()
		r.FinishedAt = b.tasks.Now()
		return r
	}
	prepared, err := b.prepareSquadLaunch(ctx, r.Persona, cwd, r.Claims)
	if err != nil {
		r.State = model.StateSpawnFailed
		r.SpawnError = err.Error()
		r.FinishedAt = b.tasks.Now()
		return r
	}
	if prepared.files.PromptPath != "" {
		request.Persona = r.Persona
		request.PersonaDir = ""
		request.SquadPromptPath = prepared.files.PromptPath
		launch, err = b.tasks.Resources.Projects.Admit(request)
		if err != nil {
			_ = b.tasks.Store.Launches.FailSquadLaunch(ctx, prepared.launch.ID)
			r.State = model.StateSpawnFailed
			r.SpawnError = err.Error()
			r.FinishedAt = b.tasks.Now()
			return r
		}
	}
	// A schedule's run works in the project folder the person set the
	// schedule up for, and Claude Code asks whether to trust a folder it has
	// never been told about before it draws a composer. Unanswered, that
	// dialog is all the briefing ever sees: a daily schedule in a project
	// nobody had opened Claude Code in ended spawn_failed ("the child is
	// showing a dialog") at its first run, and pressing Run did the same. The person
	// decided (2026-09-26) that a schedule they made answers the question for
	// its folder, as asking for a new Session does (openSession). Only a
	// scheduled run, and never a disposable worktree; a task a session
	// dispatched is not the person's answer. A folder that could not be
	// recorded still opens, and the briefing reports the dialog as before.
	if launch.Assistant == project.AssistantClaude && r.ScheduleID != "" && r.Worktree == nil {
		if err := b.TrustClaudeProject(cwd); err != nil {
			log.Printf("broker: %s was not recorded as a folder Claude Code trusts: %v", cwd, err)
		}
	}
	r.AutoCompactWindow = b.AutoCompactFor(r.Assistant, r.AutoCompactRequested)
	var launchEnv []string
	if prepared.files.PromptPath != "" {
		launchEnv = append(launchEnv, prepared.files.PrivateEnv())
	}
	command := preparedWorkflow.Wrap(ShellCommandWithExecutable(launch, r, taskRoot, cwd, b.TaskExecutable(), launchEnv...))
	line := "cd " + project.ShellQuoted(cwd) + " && " + command

	// The same decision the dispatch was admitted on (capability.go), read
	// again: the facts may have moved since.
	plan := b.planChild(ctx)
	var (
		terminalID string
		backend    string
		openErr    error
	)
	if err := outboxsvc.Outside(); err != nil {
		if prepared.launch.ID != "" {
			_ = b.tasks.Store.Launches.FailSquadLaunch(ctx, prepared.launch.ID)
		}
		opened()
		r.State = model.StateSpawnFailed
		r.SpawnError = err.Error()
		r.FinishedAt = b.tasks.Now()
		return r
	}
	switch plan.Kind {
	case project.PlanITerm:
		terminalID, openErr = b.host.Launcher.NewITermTab(ctx, line)
		backend = "iterm"
	case project.PlanTmux, project.PlanTmuxDetached:
		// A **new detached session per child**, never a window on whichever
		// session tmux happens to have used last. `new-window` with no target
		// lands in the most recently used session, which on this machine is one
		// somebody is working in — a broker that can put a child in front of
		// your keyboard is a broker that can take it. This is the tmux
		// equivalent of the iTerm tab above: its own place, named after the
		// task, easy to find and easy to close.
		terminalID, openErr = b.host.Launcher.NewTmuxSession(ctx, cwd, brokerstate.ChildSessionName(r.ID), command)
		backend = "tmux"
	case project.PlanITermTmux:
		// The same session as above, and an iTerm2 tab that shows it. The
		// child is the pane: its screen is read, its briefing typed and its
		// close made through tmux, never through the tab.
		var viewed tmuxview.Opened
		viewed, openErr = tmuxview.Open(ctx, b.host.Launcher, cwd, brokerstate.ChildSessionName(r.ID), command)
		terminalID, backend = viewed.PaneID, tmuxview.Backend
	default:
		openErr = terminal.Failure{Message: plan.failure(runtime.GOOS)}
	}
	// The tab is open, or will not be: the opening's turn ends here.
	opened()
	if openErr != nil {
		if prepared.launch.ID != "" {
			_ = b.tasks.Store.Launches.FailSquadLaunch(ctx, prepared.launch.ID)
		}
		r.State = model.StateSpawnFailed
		r.SpawnError = openErr.Error()
		r.FinishedAt = b.tasks.Now()
		return r
	}
	b.recordSquadTerminal(ctx, prepared, terminalID)
	workflowOpened = true
	if err := preparedWorkflow.Record(ctx, terminalID); err != nil {
		log.Printf("workflow terminal binding pending recovery: %v", err)
	}

	r.ChildTerminalID = terminalID
	r.ChildBackend = backend
	r.SpawnedAt = b.tasks.Now()
	r.State = model.StateSpawning

	// The composer needs the assistant to have drawn one before it can be
	// typed into. Waiting here rather than in the watch beat keeps the whole
	// spawn in one place; the beat's own 4-minute clock is the backstop.
	err = b.coordination.briefIfLive(ctx, r)
	r.Briefing = brokerstate.BriefingStages(err, b.tasks.Now())
	if err != nil {
		// A dialog is not a failure to brief yet: the tab stays open for a
		// person to answer it, and the beat types the briefing once the
		// composer is up (dialog.go). Nothing was typed.
		var waiting awaitingDialog
		if errors.As(err, &waiting) {
			r.AwaitingDialogSince = b.tasks.Now()
			return r
		}
		// A briefing whose typing may have landed is not `spawn_failed`: the
		// keystrokes may be in the child, and the beat decides that with
		// evidence. One that was never typed — never tried, or refused before
		// its first byte every time — is decided already: Dispatch settles it.
		r.SpawnError = brokerstate.SpawnErrorOf(err)
		var never unbriefed
		r.Unbriefed = errors.As(err, &never)
	}
	return r
}

func (b *Service) prepareChildTaskFiles(ctx context.Context, r brokerstate.Record, secret string) error {
	if r.Dir != "" {
		if err := b.tasks.Resources.Tasks.WriteCredential(r.ID, secret); err != nil {
			return brokerstate.CredentialUnavailable()
		}
	}
	if r.Gate == nil {
		return nil
	}
	// Seal the checker's task directory after creating its credential.
	if err := b.coordination.PrepareGateReadonly(r); err != nil {
		return fmt.Errorf("Could not make the verification checker read-only: %w", err)
	}
	if err := b.runtime.ResourceService().RegisterGateGoCache(ctx, brokerstate.ResourceTask(r)); err != nil {
		return fmt.Errorf("Could not register the verification checker Go cache: %w", err)
	}
	return nil
}

// unbriefed is brief giving up without ever having typed the line. It is the
// one failure to brief that is a fact rather than a reading.
type unbriefed struct{ why error }

func (u unbriefed) Error() string { return u.why.Error() }

func (u unbriefed) Unwrap() error { return u.why }

// ShellCommand is the one line the child's shell runs.
func ShellCommand(l project.Launch, r brokerstate.Record, taskRoot, cwd string) string {
	return ShellCommandWithExecutable(l, r, taskRoot, cwd, "")
}

func ShellCommandWithExecutable(l project.Launch, r brokerstate.Record, taskRoot, cwd, taskExecutable string, launchEnv ...string) string {
	args := append([]string{}, l.Arguments...)
	if taskRoot != "" && r.Gate == nil && r.Kind != brokerstate.TaskKindSupportAnswer && l.Assistant != project.AssistantAntigravity {
		args = append(args, "--add-dir", project.ShellQuoted(taskRoot))
	}
	args = append(args, PermissionArgs(r, taskRoot, cwd, taskExecutable)...)
	args = append(args, trustArgs(r.Assistant, cwd)...)
	args = append(args, project.UpdateCheckArgs(r.Assistant)...)
	// The window was decided for this record at spawn; a Codex record never
	// has one, and the assistant is checked here again because this line is
	// the gate between a record and what a machine executes.
	var set []string
	if r.Kind == brokerstate.TaskKindSupportAnswer {
		set = append(set, "CODEX_HOME="+project.ShellQuoted(filepath.Join(cwd, ".codex-runtime")))
	}
	if l.Assistant == project.AssistantClaude {
		set = autoCompactEnv(r.AutoCompactWindow)
	}
	if r.Gate != nil {
		root := filepath.Join(r.Dir, "work")
		q := func(name, value string) string { return name + "=" + project.ShellQuoted(value) }
		set = append(set,
			q("CLAWDLINE_GATE_BUILD_DIR", filepath.Join(root, "build")),
			q("CLAWDLINE_GATE_CACHE_DIR", filepath.Join(root, "cache")),
			q("CLAWDLINE_GATE_TMP_DIR", filepath.Join(root, "tmp")),
			q("TMPDIR", filepath.Join(root, "tmp")),
			q("GOCACHE", filepath.Join(root, "cache")),
			q("GOMODCACHE", filepath.Join(root, "cache", "go-mod")),
			q("XDG_CACHE_HOME", filepath.Join(root, "cache")),
			q("npm_config_cache", filepath.Join(root, "cache", "npm")),
			q("CARGO_TARGET_DIR", filepath.Join(root, "build")))
	} else if r.SharedGoCache != nil {
		build := r.SharedGoCache.BuildPath
		set = append(set, "GOCACHE="+project.ShellQuoted(build),
			"GOMODCACHE="+project.ShellQuoted(filepath.Join(filepath.Dir(build), "go-mod")))
	}
	set = append(set, launchEnv...)
	if l.Assistant == project.AssistantAntigravity {
		l.Arguments = args
		return l.ShellCommandWithEnv(set, filepath.Join(config.Dir(), "bin"))
	}
	return EnvPrefix(l.Assistant, set) + strings.Join(append([]string{l.Assistant}, args...), " ")
}

func (b *Service) childLaunchDirectories(r brokerstate.Record) (addDir, settingsDir string) {
	if r.Assistant != project.AssistantClaude || r.Gate != nil || r.Kind == brokerstate.TaskKindSupportAnswer {
		return resourcesvc.TaskRoot(b.tasks.Resources.Tasks), ""
	}
	if dir := b.claudeTaskDirectory(r.ID); dir != "" {
		return "", dir
	}
	return b.tasks.Resources.Tasks.Path(r.ID), ""
}

// PermissionArgs is the ceiling the dispatcher asked for, spelled the way each
// CLI spells it.
func PermissionArgs(r brokerstate.Record, taskRoot, cwd, taskExecutable string) []string {
	if r.Kind == brokerstate.TaskKindSupportAnswer {
		return brokerstate.SupportPermissionArgs(r, cwd, taskExecutable)
	}
	if r.Gate != nil {
		if r.Assistant == "codex" {
			return gatePermissionArgs(r, cwd, taskExecutable)
		}
		return nil
	}
	switch r.Assistant {
	case "claude":
		switch r.PermissionMode {
		case "auto":
			return []string{"--permission-mode", "auto"}
		case "edits":
			return []string{"--permission-mode", "acceptEdits"}
		case "full":
			return []string{"--permission-mode", "bypassPermissions"}
		}
	case "codex":
		switch r.PermissionMode {
		case "edits":
			if profile := workspaceProfileArgs(r, taskRoot, cwd, false); profile != nil {
				return append(profile, "--ask-for-approval", "on-request")
			}
			return []string{"--ask-for-approval", "on-request", "--sandbox", "workspace-write"}
		case "full":
			// Keep automatic execution and the workspace boundary, but let a
			// sandboxed browser launch request review. Never prevents the
			// request itself, so the reviewer cannot authorize even a launch
			// the person explicitly asked this task to perform.
			approval := []string{"--ask-for-approval", "on-request", "-c",
				project.ShellQuoted(`approvals_reviewer="auto_review"`)}
			if profile := workspaceProfileArgs(r, taskRoot, cwd, true); profile != nil {
				return append(profile, approval...)
			}
			return append(approval, "--sandbox", "workspace-write",
				"-c", "sandbox_workspace_write.network_access=true")
		}
	}
	return nil
}

// workspaceProfileArgs is workspace-write with the repository's own metadata
// writable.
//
// Codex's workspace sandbox keeps a workspace root's git metadata read-only,
// so a child could edit the files it was dispatched to change and then fail on
// `.git/index.lock: Operation not permitted` the moment it staged them. It
// follows a worktree's `.git` file, too: for a worktree child the protected
// metadata is the checkout's own gitdir (`<repo>/.git/worktrees/<name>`) and
// the common directory beside it. The documented way to lift that one rule is
// a permission profile that extends `:workspace` and names the paths, the more
// specific entry winning; everything else `:workspace` protects stays as it
// was.
//
// The metadata paths depend on whether the task owns a linked worktree and
// whether the platform can grant a file-level write (see codexGitWritePaths).
//
// The launch does not use --strict-config. It refuses the person's whole
// config.toml for any key that Codex version does not know: 0.161.0 stopped on
// `use_linux_sandbox_bwrap` before drawing a composer, so no edits child ever
// started there. Instead a `-c sandbox_mode="workspace-write"` (with the
// legacy network switch for full) is the fallback a Codex that cannot read the
// profile lands on, rather than the file's own sandbox_mode. On 0.161.0,
// `/status` read "Profile clawdline-workspace" with that fallback present; the
// `--sandbox` flag, by contrast, replaced the profile ("Custom"), so it is not
// used.
func workspaceProfileArgs(r brokerstate.Record, taskRoot, cwd string, network bool) []string {
	writable := CodexGitWritePaths(r, cwd)
	if len(writable) == 0 {
		return nil
	}
	if taskRoot != "" && filepath.IsAbs(taskRoot) {
		// --add-dir already names it; the profile says so too rather than
		// depend on the two spellings composing.
		writable = append(writable, taskRoot)
	}
	if r.SharedGoCache != nil {
		build := r.SharedGoCache.BuildPath
		writable = append(writable, build, filepath.Join(filepath.Dir(build), "go-mod"))
	}
	entries := make([]string, 0, len(writable))
	for _, path := range writable {
		entries = append(entries, strconv.Quote(path)+"="+strconv.Quote("write"))
	}
	profile := "clawdline-workspace"
	config := []string{
		"default_permissions=" + strconv.Quote(profile),
		"permissions." + profile + ".extends=" + strconv.Quote(":workspace"),
		"permissions." + profile + ".filesystem={" + strings.Join(entries, ",") + "}",
	}
	config = append(config, "sandbox_mode="+strconv.Quote("workspace-write"))
	if network {
		// The legacy full mode's sandbox_workspace_write.network_access=true,
		// once for the profile and once for the fallback.
		config = append(config, "permissions."+profile+".network.enabled=true",
			"sandbox_workspace_write.network_access=true")
	}
	args := make([]string, 0, 2*len(config))
	for _, value := range config {
		args = append(args, "-c", project.ShellQuoted(value))
	}
	return args
}

func CodexGitWritePaths(r brokerstate.Record, cwd string) []string {
	if !filepath.IsAbs(r.Repository) {
		return nil
	}
	metadata := filepath.Join(r.Repository, ".git")
	if info, err := os.Lstat(metadata); err != nil || !info.IsDir() {
		return nil
	}
	w := r.Worktree
	if w == nil {
		paths := []string{metadata}
		if gitdir := WorktreeGitdir(cwd, metadata); gitdir != "" {
			paths = append(paths, gitdir)
		}
		return paths
	}
	if w.Detached || !model.IsTaskID(r.ID) || w.Branch != resourcesvc.BranchName(r.ID) {
		return nil
	}
	// The launch can start below the worktree root, where there is no .git file.
	gitdir := WorktreeGitdir(w.Path, metadata)
	if gitdir == "" {
		return nil
	}
	refName := "refs/heads/" + w.Branch
	head, err := os.ReadFile(filepath.Join(gitdir, "HEAD"))
	if err != nil || strings.TrimSpace(string(head)) != "ref: "+refName {
		return nil
	}
	if runtime.GOOS != "darwin" {
		// Preserve the existing directory profile. Codex 0.166.0 on Linux
		// treats a writable file as a mount root, failing before Git runs.
		return []string{metadata, gitdir}
	}
	return MacOSWorktreeGitPaths(metadata, gitdir, filepath.FromSlash(refName))
}

func MacOSWorktreeGitPaths(metadata, gitdir, refName string) []string {
	objects := filepath.Join(metadata, "objects")
	ref := filepath.Join(metadata, refName)
	reflog := filepath.Join(metadata, "logs", refName)
	for _, dir := range []string{gitdir, objects, filepath.Dir(ref)} {
		resolved, err := filepath.EvalSymlinks(dir)
		if err != nil || resolved != dir {
			return nil
		}
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			return nil
		}
	}
	// A loose ref is replaced atomically by renaming its adjacent lock.
	paths := []string{gitdir, objects, ref, ref + ".lock"}
	if resolved, err := filepath.EvalSymlinks(filepath.Dir(reflog)); err == nil && resolved == filepath.Dir(reflog) {
		paths = append(paths, reflog)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil
	}
	for _, path := range paths[2:] {
		info, err := os.Lstat(path)
		if !errors.Is(err, os.ErrNotExist) && (err != nil || !info.Mode().IsRegular()) {
			return nil
		}
	}
	return paths
}

// WorktreeGitdir is the gitdir a linked worktree's `.git` file names, when it
// is a directory under metadata/worktrees; anything else is "".
func WorktreeGitdir(cwd, metadata string) string {
	if cwd == "" || !filepath.IsAbs(cwd) {
		return ""
	}
	raw, err := os.ReadFile(filepath.Join(cwd, ".git"))
	if err != nil {
		return ""
	}
	line, ok := strings.CutPrefix(strings.TrimSpace(string(raw)), "gitdir:")
	if !ok {
		return ""
	}
	gitdir := strings.TrimSpace(line)
	if !filepath.IsAbs(gitdir) {
		gitdir = filepath.Join(cwd, gitdir)
	}
	gitdir = filepath.Clean(gitdir)
	rel, err := filepath.Rel(filepath.Join(metadata, "worktrees"), gitdir)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") || strings.ContainsRune(rel, filepath.Separator) {
		return ""
	}
	if info, err := os.Lstat(gitdir); err != nil || !info.IsDir() {
		return ""
	}
	return gitdir
}

// gatePermissionArgs gives the checker a closed capability set. Codex's
// legacy read-only sandbox cannot be extended with --add-dir: writable roots
// only extend workspace-write. A custom permission profile instead starts at
// Codex's minimal runtime, then grants the immutable checkout, this one task,
// its repository metadata and the exact receipt executable read access. The
// three broker-owned scratch directories are the only writable paths.
// --strict-config makes an unsupported or malformed profile stop the launch
// instead of silently falling back to broader ambient settings.
func gatePermissionArgs(r brokerstate.Record, cwd, taskExecutable string) []string {
	root := filepath.Join(r.Dir, "work")
	if taskExecutable == "" {
		if self, err := os.Executable(); err == nil {
			taskExecutable = self
			if resolved, err := filepath.EvalSymlinks(self); err == nil {
				taskExecutable = resolved
			}
		}
	}
	repositoryMetadata := ""
	if r.Repository != "" {
		repositoryMetadata = filepath.Join(r.Repository, ".git")
	}
	readRoots := []string{":minimal", cwd, r.Dir, repositoryMetadata, taskExecutable}
	entries := make([]string, 0, len(readRoots)+3)
	seen := map[string]bool{}
	for _, path := range readRoots {
		if path == "" || (path != ":minimal" && !filepath.IsAbs(path)) || seen[path] {
			continue
		}
		seen[path] = true
		entries = append(entries, strconv.Quote(path)+"="+strconv.Quote("read"))
	}
	for _, name := range []string{"build", "cache", "tmp"} {
		path := filepath.Join(root, name)
		entries = append(entries, strconv.Quote(path)+"="+strconv.Quote("write"))
	}
	profile := "clawdline-gate"
	config := []string{
		"default_permissions=" + strconv.Quote(profile),
		"permissions." + profile + ".filesystem={" + strings.Join(entries, ",") + "}",
		// The child needs only the loopback receipt routes. The proxy is part
		// of the boundary: network.enabled without it would allow every host.
		"features.network_proxy=true",
		"permissions." + profile + ".network.enabled=true",
		"permissions." + profile + `.network.domains={"127.0.0.1"="allow","localhost"="allow"}`,
	}
	args := []string{"--strict-config"}
	for _, value := range config {
		args = append(args, "--config", project.ShellQuoted(value))
	}
	return append(args, "--ask-for-approval", "never")
}

// trustArgs says, for this one run only, that the directory the child is
// opened in is one to work in.
//
// Codex asks before it will work anywhere it has not been told about —
//
//	Do you trust the contents of this directory? …
//	› 1. Yes, continue
//	  2. No, quit
//
// — and it asks on the first screen, before it draws a composer. A child's cwd
// is a checkout this broker made minutes ago, or the project directory the
// dispatcher named, so that question is new every time and no Codex child ever
// got past it: the dialog sat there for the whole 90 seconds and the task was
// recorded as one that never reached a prompt.
//
// The answer is not to press 1. That is exactly the keystroke composer.go
// exists to refuse, and the option under the highlight is somebody's decision
// about somebody's files. It is to not raise the question: the directory was
// named by the dispatch, so the launch carries the answer for that one path and
// nothing else.
//
// `-c` overrides in memory and writes nothing, which is the point — answering
// the dialog by hand records the path in the person's `~/.codex/config.toml`
// for ever, and a broker that dispatches fifty children would fill it with
// worktrees that no longer exist. The whole `projects` table is replaced rather
// than one key added, because a dotted path cannot hold a directory: `-c
// project."/a/b".trust_level=trusted` is read as four keys and leaves the
// dialog up (measured against codex-cli 0.155.1, 2026-09-20).
func trustArgs(assistant, cwd string) []string {
	if assistant != "codex" || cwd == "" {
		return nil
	}
	table := fmt.Sprintf("projects={%q={trust_level=%q}}", cwd, "trusted")
	return []string{"-c", project.ShellQuoted(table)}
}
