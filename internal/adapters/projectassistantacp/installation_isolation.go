package projectassistantacp

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// nativePath is the existing safe fallback when the account shell cannot
// supply PATH. The agent's other variables are assembled explicitly.
const nativePath = "/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin"

const (
	// RuntimeOrphanGraceSecondsLimit keeps a newly created Bot runtime scratch
	// directory for one hour before an unheld lease lock may be swept as an orphan.
	RuntimeOrphanGraceSecondsLimit = 60 * 60
	// AdapterPreviousVersionsKeptLimit retains one prior rollback version per
	// sealed adapter name in addition to the active version recorded in the manifest.
	AdapterPreviousVersionsKeptLimit = 1
)

func (i ClaudeInstallation) isolated(ctx context.Context, state string, b pa.Bot) (Configuration, func(), error) {
	resolved, e := filepath.EvalSymlinks(state)
	if e != nil {
		return Configuration{}, func() {}, refusal(pa.Invalid, "native_state")
	}
	return i.isolatedWithHistory(ctx, resolved, b, "")
}

// isolatedWithHistory prepares one execution, following Codync: the native
// CLI runs as the person, with their own Claude Code configuration, tools and
// login, in the Bot's Project. history, when given, is the feature-owned
// directory holding this Bot's native-ID owner records. The scratch directory
// is new and removed by the returned cleanup.
func (i ClaudeInstallation) isolatedWithHistory(ctx context.Context, state string, b pa.Bot, history string) (Configuration, func(), error) {
	none := func() {}
	if e := ctx.Err(); e != nil {
		return Configuration{}, none, e
	}
	// The native CLI names its keychain account from USER.
	home, account, e := nativeAccount()
	if e != nil {
		return Configuration{}, none, e
	}
	if i.tools.Node == "" || i.tools.CLI == "" {
		return Configuration{}, none, refusal(pa.CLINotInstalled, "native_cli")
	}
	if history != "" {
		native := filepath.Join(state, "project-assistants", "native")
		rel, e := filepath.Rel(native, history)
		if e != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return Configuration{}, none, refusal(pa.ScopeDenied, "native_history")
		}
		info, e := os.Lstat(history)
		if e != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return Configuration{}, none, refusal(pa.ScopeDenied, "native_history")
		}
	}
	_, tmp, cleanup, e := allocateRuntimeDir(state, b)
	if e != nil {
		return Configuration{}, none, e
	}
	environment := []string{
		"HOME=" + home, "USER=" + account, "PATH=" + nativeToolPath(ctx, ""), "LANG=C", "LC_ALL=C", "TMPDIR=" + tmp,
		"CLAUDE_CODE_EXECUTABLE=" + i.tools.CLI, "CLAUDE_AGENT_ACP_PROTOCOL=v1", "CLAUDE_CODE_DISABLE_AUTO_MEMORY=1",
		// Keep crash reporting and auto-updates off, but do not force
		// DISABLE_TELEMETRY or CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC:
		// either causes Claude Code to skip its feature-flagged model list
		// and hide versioned models such as claude-opus-5-5 from ACP.
		"DISABLE_ERROR_REPORTING=1", "DISABLE_AUTOUPDATER=1",
	}
	// As in Codync, the native CLI uses the person's own Claude Code
	// configuration and login (decided 2026-11-14): their settings, skills,
	// permission rules and the Project's CLAUDE.md load; only native auto
	// memory is off (CLAUDE_CODE_DISABLE_AUTO_MEMORY and the session
	// settings). history only holds this feature's native-ID owner records.
	environment = append(environment, i.profileEnv...)
	return Configuration{Executable: i.tools.Node, Arguments: []string{i.Adapter}, Environment: environment}, cleanup, nil
}

type isolatedNativeSession struct {
	app.ProviderSession
	cleanup func()
	once    sync.Once
}

func (s *isolatedNativeSession) NativeContext() app.NativeContextState {
	if reader, ok := s.ProviderSession.(app.NativeContextReader); ok {
		return reader.NativeContext()
	}
	return app.NativeContextState{}
}

func (s *isolatedNativeSession) BeginCompaction(ctx context.Context, fence pa.Fence) (app.PendingNativeCompaction, error) {
	if compactor, ok := s.ProviderSession.(app.NativeCompactor); ok {
		return compactor.BeginCompaction(ctx, fence)
	}
	return nil, refusal(pa.Unsupported, "native_compaction")
}

func (s *isolatedNativeSession) SupportsSteering(images bool) bool {
	steerer, ok := s.ProviderSession.(app.SteeringSession)
	return ok && steerer.SupportsSteering(images)
}

// Steer forwards Send now to the client when it can steer.
func (s *isolatedNativeSession) Steer(ctx context.Context, q app.PromptRequest) (app.SteerOutcome, error) {
	if steerer, ok := s.ProviderSession.(app.SteeringSession); ok {
		return steerer.Steer(ctx, q)
	}
	return "", refusal(pa.Unsupported, "steering")
}

func (s *isolatedNativeSession) UsesHookSteering() bool {
	steerer, ok := s.ProviderSession.(app.HookSteeringSession)
	return ok && steerer.UsesHookSteering()
}

func (s *isolatedNativeSession) SetSteerPuller(fn func(context.Context) ([]app.PromptRequest, error)) {
	if steerer, ok := s.ProviderSession.(app.HookSteeringSession); ok {
		steerer.SetSteerPuller(fn)
	}
}

func (s *isolatedNativeSession) Close(ctx context.Context) error {
	if e := s.ProviderSession.Close(ctx); e != nil {
		return e
	}
	s.once.Do(s.cleanup)
	return nil
}

var _ app.HookSteeringSession = (*isolatedNativeSession)(nil)
