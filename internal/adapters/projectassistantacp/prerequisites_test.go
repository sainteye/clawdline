package projectassistantacp

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/antigravity"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func fakeCLIScript(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body), 0700); err != nil {
		t.Fatal(err)
	}
}

func TestProbeLocalReadinessReportsEveryPrerequisiteAndVersionWithoutShortCircuiting(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("installed Bot probes require macOS or Linux")
	}
	ctx := context.Background()
	root, _ := filepath.EvalSymlinks(t.TempDir())
	oldNode, noNPMNode, claudeDir, codexDir := filepath.Join(root, "node-old"), filepath.Join(root, "node-nonpm"), filepath.Join(root, "claude"), filepath.Join(root, "codex")

	// 1. Old Node (v20.11.0) alongside ready signed-in Claude and outdated Codex:
	// Node failure must NOT hide the CLI results.
	fakeTool(t, oldNode, "node", "v20.11.0")
	fakeTool(t, oldNode, "npm", "10.2.0")
	fakeCLIScript(t, claudeDir, "claude", `if [ "$1" = "--version" ]; then echo "2.1.330 (Claude Code)"; exit 0; fi
if [ "$1" = "auth" ] && [ "$2" = "status" ]; then echo '{"loggedIn":true}'; exit 0; fi
exit 1
`)
	fakeTool(t, codexDir, "codex", "codex-cli 0.160.0")

	got := probeLocalReadinessInDirs(ctx, root, "person", []string{oldNode, claudeDir, codexDir}, []pa.Agent{pa.ClaudeCode, pa.Codex}, nil, nil)
	if got.Node.Status != PrereqTooOld || got.Node.DetectedVersion != "20.11.0" || got.Node.MinimumVersion != MinimumNodeVersion {
		t.Fatalf("node check = %+v, want too_old 20.11.0 >= %s", got.Node, MinimumNodeVersion)
	}
	if got.Agents[0].CLI.Status != PrereqReady || got.Agents[0].CLI.DetectedVersion != "2.1.330" || got.Agents[0].SignIn == nil || got.Agents[0].SignIn.Status != PrereqReady {
		t.Fatalf("claude readiness = %+v, want ready CLI 2.1.330 and signed in", got.Agents[0])
	}
	if got.Agents[1].CLI.Status != PrereqTooOld || got.Agents[1].CLI.DetectedVersion != "0.160.0" || got.Agents[1].CLI.MinimumVersion != MinimumCodexCLIVersion {
		t.Fatalf("codex readiness = %+v, want too_old 0.160.0 >= %s", got.Agents[1], MinimumCodexCLIVersion)
	}

	// 2. Node >= 22 without npm reports missing_npm with its detected version.
	fakeTool(t, noNPMNode, "node", "v22.14.0")
	got = probeLocalReadinessInDirs(ctx, root, "person", []string{noNPMNode}, []pa.Agent{pa.ClaudeCode}, nil, nil)
	if got.Node.Status != PrereqMissingNPM || got.Node.DetectedVersion != "22.14.0" {
		t.Fatalf("node without npm = %+v, want missing_npm 22.14.0", got.Node)
	}
	if got.Agents[0].CLI.Status != PrereqMissing || got.Agents[0].CLI.MinimumVersion != MinimumClaudeCLIVersion {
		t.Fatalf("missing claude = %+v, want missing >= %s", got.Agents[0].CLI, MinimumClaudeCLIVersion)
	}

	// 3. Ready Node + signed-out Codex + ready external Gemini + missing external Grok.
	fakeTool(t, noNPMNode, "npm", "10.9.0")
	fakeCLIScript(t, codexDir, "codex", `if [ "$1" = "--version" ]; then echo "codex-cli 0.170.0"; exit 0; fi
if [ "$1" = "login" ] && [ "$2" = "status" ]; then exit 1; fi
exit 2
`)
	geminiBin := filepath.Join(root, "gemini-bin")
	fakeTool(t, geminiBin, "agy", "1.9.0")
	geminiResolver := antigravity.NewResolverWithFingerprint(
		[]string{filepath.Join(geminiBin, "agy")},
		func(_ context.Context, _, arg string) ([]byte, error) {
			if arg == "--version" {
				return []byte("1.9.0\n"), nil
			}
			return []byte("acp\n"), nil
		},
		func(_, help string) bool { return help == "acp\n" },
	)
	grokResolver := antigravity.NewResolver([]string{filepath.Join(root, "absent", "grok")}, nil)

	got = probeLocalReadinessInDirs(ctx, root, "person", []string{noNPMNode, codexDir}, []pa.Agent{pa.Codex, pa.Gemini, pa.Grok}, geminiResolver, grokResolver)
	if got.Node.Status != PrereqReady || got.Node.DetectedVersion != "22.14.0" {
		t.Fatalf("ready node = %+v", got.Node)
	}
	if got.Agents[0].CLI.Status != PrereqReady || got.Agents[0].CLI.DetectedVersion != "0.170.0" || got.Agents[0].SignIn == nil || got.Agents[0].SignIn.Status != PrereqNeedsSignIn {
		t.Fatalf("signed-out codex = %+v", got.Agents[0])
	}
	if got.Agents[1].RequiresNode || got.Agents[1].CLI.Status != PrereqReady || got.Agents[1].CLI.DetectedVersion != "1.9.0" {
		t.Fatalf("gemini readiness = %+v", got.Agents[1])
	}
	if got.Agents[2].RequiresNode || got.Agents[2].CLI.Status != PrereqMissing {
		t.Fatalf("grok readiness = %+v", got.Agents[2])
	}

	// 4. An unreadable Node executable (fails --version) matches findToolsFor
	// and reports missing rather than staying silently unknown.
	brokenNode := filepath.Join(root, "node-broken")
	fakeCLIScript(t, brokenNode, "node", "exit 1\n")
	fakeTool(t, brokenNode, "npm", "10.0.0")
	got = probeLocalReadinessInDirs(ctx, root, "person", []string{brokenNode}, []pa.Agent{pa.ClaudeCode}, nil, nil)
	if got.Node.Status != PrereqMissing {
		t.Fatalf("unreadable node = %+v, want missing to match runtime findToolsFor", got.Node)
	}
}
