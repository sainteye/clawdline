package projectassistantacp

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/openrouter"
	"github.com/sainteye/clawdline/internal/app/ports"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/modelcatalog"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// InstalledProvider is the production factory for installed Bot agents. Construction is inert.
func InstalledProvider(state string) app.Provider {
	return InstalledProviderWithProfiles(state, nil, nil)
}

type installedAgents struct {
	shellEnv ports.BotShellEnvironment
	claude   *installedClaude
	codex    *installedCodex
	grok     *installedGrok
	gemini   *installedGemini
}

func (p *installedAgents) pick(agent pa.Agent) (app.Provider, error) {
	switch agent {
	case pa.ClaudeCode:
		return p.claude, nil
	case pa.Codex:
		return p.codex, nil
	case pa.Grok:
		return p.grok, nil
	case pa.Gemini:
		return p.gemini, nil
	}
	return nil, refusal(pa.AdapterNotFound, "native_provider")
}

func (p *installedAgents) Capabilities(ctx context.Context, b pa.Bot) (pa.Capabilities, error) {
	provider, e := p.pick(b.Agent)
	if e != nil {
		return pa.Capabilities{Key: b.Key, Project: b.Project, Agent: b.Agent, NativeMemory: pa.NativeMemoryUnknown}, e
	}
	return provider.Capabilities(withToolPath(ctx, p.shellEnv), b)
}

func (p *installedAgents) Open(ctx context.Context, q app.OpenRequest, sink func(context.Context, app.ProtocolEvent) error) (app.ProviderSession, error) {
	provider, e := p.pick(q.Bot.Agent)
	if e != nil {
		return nil, e
	}
	return provider.Open(withToolPath(ctx, p.shellEnv), q, sink)
}

// installedCodex follows CodyNC as installedClaude does: the person's codex
// runs as the person, in the Bot's Project, with its own tools and login.
// Codex keeps its ChatGPT login in $CODEX_HOME/auth.json, so its home is not
// replaced; native memory is admitted only while codex itself reports its
// memories feature off. Native history is admitted only through feature-owned
// records scoped to this agent, Bot, Project and privacy epoch.
type installedCodex struct {
	state    string
	profiles app.LoginProfiles
	cache    adapterVerifyCache
}

func (p *installedCodex) Capabilities(ctx context.Context, b pa.Bot) (pa.Capabilities, error) {
	_, caps, cleanup, e := p.prepareWithAdapterFor(ctx, b, p.cache.ensureAdapter, false)
	defer cleanup()
	return caps, e
}

func (p *installedCodex) Open(ctx context.Context, q app.OpenRequest, sink func(context.Context, app.ProtocolEvent) error) (app.ProviderSession, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if q.Bot.Agent != pa.Codex {
		return nil, refusal(pa.AdapterNotFound, "native_provider")
	}
	if q.Directory != "" {
		directory, e := filepath.EvalSymlinks(q.Directory)
		if e != nil {
			return nil, refusal(pa.ScopeDenied, "native_project")
		}
		state, e := filepath.EvalSymlinks(p.state)
		if e != nil {
			return nil, refusal(pa.Invalid, "native_state")
		}
		rel, e := filepath.Rel(directory, state)
		if e != nil || rel == "." || rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return nil, refusal(pa.ScopeDenied, "native_state_project_overlap")
		}
	}
	state, e := filepath.EvalSymlinks(p.state)
	if e != nil {
		return nil, refusal(pa.Invalid, "native_state")
	}
	history, e := historyForRequest(state, q)
	if e == nil {
		e = privateDirectory(state, history.Owners)
	}
	if e == nil && q.Resume {
		e = history.verifyID(q.Binding.NativeSessionID)
	}
	if e != nil {
		return nil, e
	}
	q.PersistNativeSession = true
	config, caps, cleanup, e := p.prepare(ctx, q.Bot)
	if e != nil {
		cleanup()
		return nil, e
	}
	provider, e := NewProvider(ProviderOptions{Configurations: map[pa.Agent]Configuration{pa.Codex: config}, Limits: nativeLimits(), Verify: func(ctx context.Context, b pa.Bot, _ Configuration) (pa.Capabilities, error) {
		if b.Key != q.Bot.Key || b.Project != q.Bot.Project {
			return caps, refusal(pa.ScopeDenied, "native_configuration")
		}
		if _, e := p.cache.readAdapter(withProfileEnvironment(ctx, nativeProfileOnly(config.Environment)), p.state, codexSpec); e != nil {
			return caps, e
		}
		return caps, nil
	}})
	if e != nil {
		cleanup()
		return nil, e
	}
	session, e := provider.Open(ctx, q, sink)
	if session != nil && e == nil {
		e = history.recordID(session.SessionID())
	}
	if session == nil {
		cleanup()
		return nil, e
	}
	if e != nil {
		ctx, cancel := context.WithTimeout(context.Background(), nativeLimits().CleanupTimeout)
		defer cancel()
		if closeErr := session.Close(ctx); closeErr != nil {
			return &isolatedNativeSession{ProviderSession: session, cleanup: cleanup}, errors.Join(e, closeErr)
		}
		cleanup()
		return nil, e
	}
	return &isolatedNativeSession{ProviderSession: session, cleanup: cleanup}, nil
}

func (p *installedCodex) prepare(ctx context.Context, b pa.Bot) (Configuration, pa.Capabilities, func(), error) {
	return p.prepareWithAdapterFor(ctx, b, p.cache.ensureAdapter, true)
}

type codexAdapterLoader func(context.Context, string, adapterSpec) (ClaudeInstallation, error)

func (p *installedCodex) prepareWithAdapter(ctx context.Context, b pa.Bot, load codexAdapterLoader) (Configuration, pa.Capabilities, func(), error) {
	return p.prepareWithAdapterFor(ctx, b, load, true)
}

func (p *installedCodex) prepareWithAdapterFor(ctx context.Context, b pa.Bot, load codexAdapterLoader, allocateDir bool) (Configuration, pa.Capabilities, func(), error) {
	none := func() {}
	caps := pa.Capabilities{Key: b.Key, Project: b.Project, Agent: b.Agent, NativeMemory: pa.NativeMemoryUnknown}
	if b.Agent != pa.Codex {
		return Configuration{}, caps, none, refusal(pa.AdapterNotFound, "native_provider")
	}
	_, viaRouter := modelcatalog.RouterChoice(b.RuntimeSettings.Model)
	if viaRouter {
		b.LoginProfile = ""
	}
	ctx, env, release, e := profileHold(ctx, p.profiles, b)
	if e != nil {
		return Configuration{}, caps, none, e
	}
	ok := false
	defer func() {
		if !ok {
			release()
		}
	}()
	if viaRouter {
		home, err := openrouter.BotHome(p.state)
		if err != nil {
			return Configuration{}, caps, none, refusal(pa.AuthRequired, "openrouter_key")
		}
		env = []string{"CODEX_HOME=" + home, "CODEX_ACP_PROMPT_SUGGESTIONS=false"}
		ctx = withProfileEnvironment(ctx, env)
	}
	i, e := load(ctx, p.state, codexSpec)
	if e != nil {
		return Configuration{}, caps, none, e
	}
	state, e := filepath.EvalSymlinks(p.state)
	if e != nil {
		return Configuration{}, caps, none, refusal(pa.Invalid, "native_state")
	}
	home, account, e := nativeAccount()
	if e != nil {
		return Configuration{}, caps, none, e
	}
	path := nativeToolPath(ctx, filepath.Dir(i.tools.Node))
	base := []string{"HOME=" + home, "USER=" + account, "PATH=" + path, "LANG=C", "LC_ALL=C"}
	base = append(base, env...)
	on, e := codexMemoriesOn(ctx, i.tools.CLI, base)
	if e != nil {
		return Configuration{}, caps, none, e
	}
	if on {
		return Configuration{}, caps, none, refusal(pa.MemoryIsolationUnverified, "codex_memories_enabled")
	}
	var environment []string
	cleanup := none
	if allocateDir {
		var tmp string
		_, tmp, cleanup, e = allocateRuntimeDir(state, b)
		if e != nil {
			return Configuration{}, caps, none, e
		}
		environment = append(base, "TMPDIR="+tmp, "CODEX_PATH="+i.tools.CLI)
	}
	caps.CLIVersion, caps.AdapterVersion = i.tools.CLIVersion, CodexAdapterVersion
	caps.Evidence = "installed codex at or above the supported floor; supplied adapter sealed by digest; codex reports its memories feature off; the person's own Codex home and login"
	if b.LoginProfile != "" {
		caps.Evidence = "selected managed Codex account; sealed supplied adapter; that account reports its memories feature off"
	}
	caps.NativeMemory, caps.NativeMemoryVerified = pa.NativeMemoryDisabled, true
	caps.Resume = true
	caps.SendMessage = true
	if viaRouter {
		caps.Evidence = "OpenRouter via Codex ACP, protected machine key and dedicated Codex home"
	}
	ok = true
	return Configuration{Executable: i.tools.Node, Arguments: []string{i.Adapter}, Environment: environment}, caps, func() { cleanup(); release() }, nil
}

// codexMemoriesOn reads codex's own effective feature state rather than
// parsing its configuration file: `codex features list` prints one line per
// feature with its stage and effective state.
func codexMemoriesOn(ctx context.Context, cli string, env []string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(capacity.MaximumBotToolProbeMilliseconds)*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(ctx, cli, "features", "list")
	cmd.Env, cmd.Stdin = env, nil
	var out bytes.Buffer
	limited := &limitedBuffer{b: &out, left: capacity.MaximumBotFeatureProbeBytes}
	cmd.Stdout = limited
	if e := cmd.Run(); e != nil || limited.over {
		return false, refusal(pa.MemoryIsolationUnverified, "codex_features")
	}
	scanner := bufio.NewScanner(&out)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) >= 2 && fields[0] == "memories" {
			switch fields[len(fields)-1] {
			case "false":
				return false, nil
			case "true":
				return true, nil
			}
		}
	}
	return false, refusal(pa.MemoryIsolationUnverified, "codex_features")
}

// CheckCodexInstallation verifies the supplied Codex adapter and the person's
// codex and Node, as CheckClaudeInstallation does for Claude.
func CheckCodexInstallation(ctx context.Context, state string) error {
	_, e := readAdapter(ctx, state, codexSpec)
	return e
}
