package projectassistantacp

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/antigravity"
	"github.com/sainteye/clawdline/internal/adapters/grok"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// PrerequisiteStatus is the structured local readiness verdict for one tool or
// sign-in check, used to guide the person to the exact missing or outdated item.
type PrerequisiteStatus string

const (
	PrereqReady       PrerequisiteStatus = "ready"
	PrereqMissing     PrerequisiteStatus = "missing"
	PrereqMissingNPM  PrerequisiteStatus = "missing_npm"
	PrereqTooOld      PrerequisiteStatus = "too_old"
	PrereqNeedsSignIn PrerequisiteStatus = "needs_sign_in"
	PrereqUnsupported PrerequisiteStatus = "unsupported"
	PrereqUnknown     PrerequisiteStatus = "unknown"
)

// PrerequisiteCheck describes one local prerequisite without leaking paths or credentials.
type PrerequisiteCheck struct {
	Status          PrerequisiteStatus
	DetectedVersion string
	MinimumVersion  string
}

// AgentReadiness is one Bot agent's structured local readiness report.
type AgentReadiness struct {
	Agent        pa.Agent
	RequiresNode bool
	CLI          PrerequisiteCheck
	SignIn       *PrerequisiteCheck
}

// LocalReadiness is the machine's read-only prerequisite report for Bot runtimes.
type LocalReadiness struct {
	Node   PrerequisiteCheck
	Agents []AgentReadiness
}

type nodeProbeResult struct {
	Check   PrerequisiteCheck
	NodeDir string
}

// ProbeLocalReadiness inspects Node.js, npm, the requested agent CLIs, and local
// default logins without installing adapters, modifying files, or starting a model turn.
func ProbeLocalReadiness(ctx context.Context, shell ports.BotShellEnvironment, agents []pa.Agent) LocalReadiness {
	if !SupportsInstalledAdapters() {
		out := LocalReadiness{
			Node:   PrerequisiteCheck{Status: PrereqUnsupported, MinimumVersion: MinimumNodeVersion},
			Agents: make([]AgentReadiness, len(agents)),
		}
		for i, agent := range agents {
			out.Agents[i] = unsupportedAgentReadiness(agent)
		}
		return out
	}
	ctx = withToolPath(ctx, shell)
	home, account, err := nativeAccount()
	if err != nil {
		out := LocalReadiness{
			Node:   PrerequisiteCheck{Status: PrereqUnknown, MinimumVersion: MinimumNodeVersion},
			Agents: make([]AgentReadiness, len(agents)),
		}
		for i, agent := range agents {
			out.Agents[i] = unknownAgentReadiness(agent)
		}
		return out
	}
	dirs := installedToolDirectories(ctx, home)
	return probeLocalReadinessInDirs(ctx, home, account, dirs, agents, nil, nil)
}

func probeLocalReadinessInDirs(
	ctx context.Context,
	home, account string,
	dirs []string,
	agents []pa.Agent,
	geminiResolver *antigravity.Resolver,
	grokResolver *antigravity.Resolver,
) LocalReadiness {
	node := probeNodeInDirs(ctx, home, account, dirs)
	out := LocalReadiness{
		Node:   node.Check,
		Agents: make([]AgentReadiness, len(agents)),
	}
	var workers sync.WaitGroup
	for i, agent := range agents {
		workers.Go(func() {
			out.Agents[i] = probeAgentReadiness(ctx, home, account, dirs, node, agent, geminiResolver, grokResolver)
		})
	}
	workers.Wait()
	return out
}

func unsupportedAgentReadiness(agent pa.Agent) AgentReadiness {
	return AgentReadiness{
		Agent:        agent,
		RequiresNode: agentRequiresNode(agent),
		CLI:          PrerequisiteCheck{Status: PrereqUnsupported, MinimumVersion: minimumVersionForAgent(agent)},
	}
}

func unknownAgentReadiness(agent pa.Agent) AgentReadiness {
	return AgentReadiness{
		Agent:        agent,
		RequiresNode: agentRequiresNode(agent),
		CLI:          PrerequisiteCheck{Status: PrereqUnknown, MinimumVersion: minimumVersionForAgent(agent)},
	}
}

func agentRequiresNode(agent pa.Agent) bool {
	return agent == pa.ClaudeCode || agent == pa.Codex
}

func minimumVersionForAgent(agent pa.Agent) string {
	switch agent {
	case pa.ClaudeCode:
		return MinimumClaudeCLIVersion
	case pa.Codex:
		return MinimumCodexCLIVersion
	default:
		return ""
	}
}

func newerVersion(candidate, current string) string {
	if candidate == "" {
		return current
	}
	if current == "" || versionAtLeast(candidate, current) {
		return candidate
	}
	return current
}

func probeNodeInDirs(ctx context.Context, home, account string, dirs []string) nodeProbeResult {
	env := func(dir string) []string {
		return append([]string{"HOME=" + home, "USER=" + account, "PATH=" + nativeToolPath(ctx, dir), "LANG=C", "LC_ALL=C"}, profileEnvironment(ctx)...)
	}
	var (
		bestOldVersion        string
		bestOldDir            string
		bestNoNPMReadyVersion string
		bestNoNPMOldVersion   string
		bestNoNPMDir          string
	)
	for _, d := range dirs {
		if ctx.Err() != nil {
			return nodeProbeResult{Check: PrerequisiteCheck{Status: PrereqUnknown, MinimumVersion: MinimumNodeVersion}}
		}
		nodePath, ok := executable(filepath.Join(d, "node"))
		if !ok {
			continue
		}
		_, hasNPM := executable(filepath.Join(d, "npm"))
		v, err := probeVersion(ctx, nodePath, env(d))
		if err != nil {
			continue
		}
		resolvedDir := filepath.Dir(nodePath)
		if hasNPM {
			if versionAtLeast(v, MinimumNodeVersion) {
				return nodeProbeResult{
					Check:   PrerequisiteCheck{Status: PrereqReady, DetectedVersion: v, MinimumVersion: MinimumNodeVersion},
					NodeDir: resolvedDir,
				}
			}
			if newerVersion(v, bestOldVersion) == v {
				bestOldVersion = v
				bestOldDir = resolvedDir
			}
			continue
		}
		if bestNoNPMDir == "" {
			bestNoNPMDir = resolvedDir
		}
		if versionAtLeast(v, MinimumNodeVersion) {
			if newerVersion(v, bestNoNPMReadyVersion) == v {
				bestNoNPMReadyVersion = v
				bestNoNPMDir = resolvedDir
			}
		} else {
			bestNoNPMOldVersion = newerVersion(v, bestNoNPMOldVersion)
		}
	}
	switch {
	case bestNoNPMReadyVersion != "":
		return nodeProbeResult{
			Check:   PrerequisiteCheck{Status: PrereqMissingNPM, DetectedVersion: bestNoNPMReadyVersion, MinimumVersion: MinimumNodeVersion},
			NodeDir: bestNoNPMDir,
		}
	case bestOldVersion != "":
		return nodeProbeResult{
			Check:   PrerequisiteCheck{Status: PrereqTooOld, DetectedVersion: bestOldVersion, MinimumVersion: MinimumNodeVersion},
			NodeDir: bestOldDir,
		}
	case bestNoNPMOldVersion != "":
		return nodeProbeResult{
			Check:   PrerequisiteCheck{Status: PrereqTooOld, DetectedVersion: bestNoNPMOldVersion, MinimumVersion: MinimumNodeVersion},
			NodeDir: bestNoNPMDir,
		}
	default:
		return nodeProbeResult{Check: PrerequisiteCheck{Status: PrereqMissing, MinimumVersion: MinimumNodeVersion}}
	}
}

func probeAgentReadiness(
	ctx context.Context,
	home, account string,
	dirs []string,
	node nodeProbeResult,
	agent pa.Agent,
	geminiResolver *antigravity.Resolver,
	grokResolver *antigravity.Resolver,
) AgentReadiness {
	switch agent {
	case pa.ClaudeCode:
		return probeNativeAgentReadiness(ctx, home, account, dirs, node, agent, claudeSpec)
	case pa.Codex:
		return probeNativeAgentReadiness(ctx, home, account, dirs, node, agent, codexSpec)
	case pa.Gemini:
		if geminiResolver == nil {
			geminiResolver = antigravity.NewResolver(antigravity.DefaultCandidates(), nil)
		}
		return probeExternalCLIReadiness(ctx, agent, geminiResolver)
	case pa.Grok:
		if grokResolver == nil {
			grokResolver = grok.NewResolver(grok.DefaultCandidates(), nil)
		}
		return probeExternalCLIReadiness(ctx, agent, grokResolver)
	default:
		return unsupportedAgentReadiness(agent)
	}
}

func probeNativeAgentReadiness(
	ctx context.Context,
	home, account string,
	dirs []string,
	node nodeProbeResult,
	agent pa.Agent,
	spec adapterSpec,
) AgentReadiness {
	out := AgentReadiness{
		Agent:        agent,
		RequiresNode: true,
		CLI:          PrerequisiteCheck{Status: PrereqMissing, MinimumVersion: spec.CLIFloor},
	}
	env := func(dir string) []string {
		return append([]string{"HOME=" + home, "USER=" + account, "PATH=" + nativeToolPath(ctx, dir), "LANG=C", "LC_ALL=C"}, profileEnvironment(ctx)...)
	}
	var (
		readyCLI        string
		readyVersion    string
		bestOldVersion  string
		foundUnreadable bool
	)
	for _, d := range dirs {
		if ctx.Err() != nil {
			out.CLI.Status = PrereqUnknown
			return out
		}
		cliPath, ok := executable(filepath.Join(d, spec.CLI))
		if !ok {
			continue
		}
		dir := d
		if node.NodeDir != "" {
			dir += string(os.PathListSeparator) + node.NodeDir
		}
		v, err := probeVersion(ctx, cliPath, env(dir))
		if err != nil {
			foundUnreadable = true
			continue
		}
		if versionAtLeast(v, spec.CLIFloor) {
			readyCLI, readyVersion = cliPath, v
			break
		}
		bestOldVersion = newerVersion(v, bestOldVersion)
	}
	switch {
	case readyCLI != "":
		out.CLI = PrerequisiteCheck{Status: PrereqReady, DetectedVersion: readyVersion, MinimumVersion: spec.CLIFloor}
		signIn := probeCLISignIn(ctx, home, account, agent, readyCLI, node.NodeDir)
		out.SignIn = &signIn
	case bestOldVersion != "":
		out.CLI = PrerequisiteCheck{Status: PrereqTooOld, DetectedVersion: bestOldVersion, MinimumVersion: spec.CLIFloor}
	case foundUnreadable:
		out.CLI = PrerequisiteCheck{Status: PrereqUnknown, MinimumVersion: spec.CLIFloor}
	default:
		out.CLI = PrerequisiteCheck{Status: PrereqMissing, MinimumVersion: spec.CLIFloor}
	}
	return out
}

func probeCLISignIn(ctx context.Context, home, account string, agent pa.Agent, cliPath, nodeDir string) PrerequisiteCheck {
	probeCtx, cancel := context.WithTimeout(ctx, time.Duration(capacity.MaximumBotToolProbeMilliseconds)*time.Millisecond)
	defer cancel()
	firstDir := filepath.Dir(cliPath)
	if nodeDir != "" {
		firstDir += string(os.PathListSeparator) + nodeDir
	}
	args := []string{"auth", "status", "--json"}
	if agent == pa.Codex {
		args = []string{"login", "status"}
	}
	cfg := Configuration{
		Executable: cliPath,
		Arguments:  args,
		Environment: append([]string{
			"HOME=" + home, "USER=" + account, "PATH=" + nativeToolPath(ctx, firstDir),
			"LANG=C", "LC_ALL=C", "CLAUDE_CODE_DISABLE_AUTO_MEMORY=1",
		}, profileEnvironment(ctx)...),
	}
	data, exit, err := runLoginCommand(probeCtx, cfg, true)
	if err != nil {
		return PrerequisiteCheck{Status: PrereqUnknown}
	}
	status, err := parseCLILoginStatus(agent, data, exit)
	if err != nil {
		return PrerequisiteCheck{Status: PrereqUnknown}
	}
	switch status {
	case "signed_in":
		return PrerequisiteCheck{Status: PrereqReady}
	case "signed_out":
		return PrerequisiteCheck{Status: PrereqNeedsSignIn}
	default:
		return PrerequisiteCheck{Status: PrereqUnknown}
	}
}

func probeExternalCLIReadiness(ctx context.Context, agent pa.Agent, resolver *antigravity.Resolver) AgentReadiness {
	out := AgentReadiness{Agent: agent, RequiresNode: false}
	info := resolver.Snapshot(ctx)
	if ctx.Err() != nil || !info.InstalledKnown {
		out.CLI = PrerequisiteCheck{Status: PrereqUnknown}
		return out
	}
	if !info.Installed {
		out.CLI = PrerequisiteCheck{Status: PrereqMissing}
		return out
	}
	if !info.Compatible {
		out.CLI = PrerequisiteCheck{Status: PrereqTooOld, DetectedVersion: info.Version}
		return out
	}
	out.CLI = PrerequisiteCheck{Status: PrereqReady, DetectedVersion: info.Version}
	return out
}
