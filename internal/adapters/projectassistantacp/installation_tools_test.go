package projectassistantacp

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/shellenv"
	"github.com/sainteye/clawdline/internal/adapters/terminal/owned"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestSupportedFloorsCompareNumerically(t *testing.T) {
	for _, c := range []struct {
		have, floor string
		want        bool
	}{
		{"2.1.325 (Claude Code)", "2.1.323", true}, {"2.1.323", "2.1.323", true}, {"2.1.322", "2.1.323", false},
		{"2.10.0", "2.9.9", true}, {"v24.1.0", "22.0.0", true}, {"v20.19.0", "22.0.0", false}, {"unknown", "22.0.0", false},
	} {
		if got := versionAtLeast(c.have, c.floor); got != c.want {
			t.Errorf("versionAtLeast(%q, %q) = %v", c.have, c.floor, got)
		}
	}
}

func fakeTool(t *testing.T, dir, name, output string) {
	t.Helper()
	if e := os.MkdirAll(dir, 0700); e != nil {
		t.Fatal(e)
	}
	script := "#!/bin/sh\necho '" + output + "'\n"
	if e := os.WriteFile(filepath.Join(dir, name), []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
}

func TestClaudeBotLaunchesToolsFromZshRC(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("installed Bot agents require macOS or Linux")
	}
	shell, err := exec.LookPath("zsh")
	if err != nil || inventoryUnavailable() {
		t.Skip("requires zsh and process inventory")
	}
	home, state := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAWDLINE_NEXT_DIR", state)
	t.Setenv("CLAWDLINE_ISOLATED", "1")
	tools := filepath.Join(home, "custom-toolchain")
	fakeTool(t, tools, "node", "v24.1.0")
	fakeTool(t, tools, "npm", "10.0.0")
	fakeTool(t, tools, "npx", "npx-fixture")
	fakeTool(t, tools, "playwright", "playwright-fixture")
	fakeTool(t, tools, "claude", MinimumClaudeCLIVersion)
	rc := fmt.Sprintf("export PATH=%q:\"$PATH\"\nexport NODE_OPTIONS=fixture CLAUDE_CODE_DISABLE_AUTO_MEMORY=0\n", tools)
	if err := os.WriteFile(filepath.Join(home, ".zshrc"), []byte(rc), 0600); err != nil {
		t.Fatal(err)
	}
	values := map[string]string{"HOME": home, "USER": "fixture", "LOGNAME": "fixture", "SHELL": shell, "PATH": "/usr/bin:/bin"}
	resolver := shellenv.New(owned.Machine{
		Getenv: func(k string) string { return values[k] },
		Shells: func() ([]byte, error) { return []byte(shell + "\n"), nil },
	})
	ctx := withToolPath(t.Context(), resolver)
	wantNode, err := filepath.EvalSymlinks(filepath.Join(tools, "node"))
	if err != nil {
		t.Fatal(err)
	}
	found, err := findTools(ctx, home, "fixture", installedToolDirectories(ctx, home))
	if err != nil || found.Node != wantNode {
		t.Fatalf("tool discovery missed the account shell PATH: %v", err)
	}
	adapter := filepath.Join(state, "fixture.sh")
	body := "set -eu\n[ -z \"${NODE_OPTIONS+x}\" ]\n[ \"$CLAUDE_CODE_DISABLE_AUTO_MEMORY\" = 1 ]\nnode\nnpm\nnpx\nplaywright\n"
	if err := os.WriteFile(adapter, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	// A shell stands in for the ACP adapter so this starts real child
	// commands without installing dependencies or using a model account.
	found.Node = "/bin/sh"
	i := ClaudeInstallation{Adapter: adapter, tools: found}
	config, cleanup, err := i.isolated(ctx, state, pa.Bot{Agent: pa.ClaudeCode})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	process, err := StartProcess(ctx, ProcessOptions{Configuration: config, Directory: t.TempDir(), Limits: testLimits()})
	if err != nil {
		t.Fatal(err)
	}
	defer process.Close(context.Background())
	output, err := io.ReadAll(process.stdout)
	if err != nil || string(output) != "v24.1.0\n10.0.0\nnpx-fixture\nplaywright-fixture\n" {
		t.Fatalf("Bot subprocess did not run the shell's tools with its own settings: %q (%v)", output, err)
	}
}

func TestToolsAreTheInstalledOnesAtOrAboveTheirFloors(t *testing.T) {
	ctx := context.Background()
	root, _ := filepath.EvalSymlinks(t.TempDir())
	old, current, cliOld, cliNew := filepath.Join(root, "old"), filepath.Join(root, "current"), filepath.Join(root, "cli-old"), filepath.Join(root, "cli-new")
	fakeTool(t, old, "node", "v20.0.0")
	fakeTool(t, old, "npm", "10.0.0")
	if _, e := findTools(ctx, root, "person", []string{old}); pa.Code(e) != pa.ProviderVersionUnsupported || !strings.Contains(e.Error(), "native_node_version") {
		t.Fatalf("old Node was not reported as unsupported: %v", e)
	}
	fakeTool(t, current, "node", "v24.1.0")
	if _, e := findTools(ctx, root, "person", []string{current}); pa.Code(e) != pa.CLINotInstalled || !strings.Contains(e.Error(), "native_node") {
		t.Fatalf("Node without npm was accepted: %v", e)
	}
	fakeTool(t, current, "npm", "11.3.0")
	if _, e := findTools(ctx, root, "person", []string{old, current}); pa.Code(e) != pa.CLINotInstalled || !strings.Contains(e.Error(), "native_cli") {
		t.Fatalf("missing Claude Code was not reported: %v", e)
	}
	fakeTool(t, cliOld, "claude", "2.1.322 (Claude Code)")
	if _, e := findTools(ctx, root, "person", []string{old, current, cliOld}); pa.Code(e) != pa.ProviderVersionUnsupported || !strings.Contains(e.Error(), "native_cli_version") {
		t.Fatalf("old Claude Code was not reported as unsupported: %v", e)
	}
	fakeTool(t, cliNew, "claude", "2.1.325 (Claude Code)")
	tools, e := findTools(ctx, root, "person", []string{old, current, cliOld, cliNew})
	if e != nil {
		t.Fatal(e)
	}
	if tools.Node != filepath.Join(current, "node") || tools.CLI != filepath.Join(cliNew, "claude") || tools.CLIVersion != "2.1.325" || tools.NodeVersion != "24.1.0" {
		t.Fatalf("wrong tools: %+v", tools)
	}
}

func TestAnUpdatedClaudeLauncherIsFollowed(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	bin, versions := filepath.Join(root, "bin"), filepath.Join(root, "versions")
	fakeTool(t, bin, "node", "v24.1.0")
	fakeTool(t, bin, "npm", "11.3.0")
	fakeTool(t, versions, "2.1.323", "2.1.323 (Claude Code)")
	fakeTool(t, versions, "2.1.330", "2.1.330 (Claude Code)")
	launcher := filepath.Join(bin, "claude")
	if e := os.Symlink(filepath.Join(versions, "2.1.323"), launcher); e != nil {
		t.Fatal(e)
	}
	first, e := findTools(context.Background(), root, "person", []string{bin})
	if e != nil || first.CLIVersion != "2.1.323" {
		t.Fatal(first, e)
	}
	// Claude Code's updater repoints its launcher; nothing here was pinned to it.
	if e = os.Remove(launcher); e != nil {
		t.Fatal(e)
	}
	if e = os.Symlink(filepath.Join(versions, "2.1.330"), launcher); e != nil {
		t.Fatal(e)
	}
	second, e := findTools(context.Background(), root, "person", []string{bin})
	if e != nil || second.CLIVersion != "2.1.330" || second.CLI != filepath.Join(versions, "2.1.330") {
		t.Fatal(second, e)
	}
}

func TestVersionOutputOverItsBoundIsRefused(t *testing.T) {
	dir := t.TempDir()
	long := strings.Repeat("x", capacity.MaximumBotToolProbeBytes) + " 2.1.325"
	script := "#!/bin/sh\nprintf '%s' '" + long + "'\n"
	if e := os.WriteFile(filepath.Join(dir, "claude"), []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	if _, e := probeVersion(context.Background(), filepath.Join(dir, "claude"), []string{"PATH=/usr/bin:/bin"}); e == nil {
		t.Fatal("unbounded version output was accepted")
	}
}

func TestAnAdapterBuildThatDiffersFromTheSealIsDiscarded(t *testing.T) {
	state, bin := t.TempDir(), t.TempDir()
	fakeTool(t, bin, "node", "v24.1.0")
	// A stand-in npm writes a tree that is not the bundled lockfile's.
	npm := "#!/bin/sh\ntest -f package-lock.json || exit 3\nmkdir -p node_modules/@agentclientprotocol/claude-agent-acp/dist\necho changed > node_modules/@agentclientprotocol/claude-agent-acp/dist/index.js\n"
	if e := os.WriteFile(filepath.Join(bin, "npm"), []byte(npm), 0700); e != nil {
		t.Fatal(e)
	}
	tools := nativeTools{Node: filepath.Join(bin, "node"), NPM: filepath.Join(bin, "npm")}
	if _, e := installAdapter(context.Background(), state, tools, state, "person"); pa.Code(e) != pa.ProviderVersionUnsupported || !strings.Contains(e.Error(), "native_adapter_digest") {
		t.Fatalf("unsealed adapter tree was accepted: %v", e)
	}
	entries, e := os.ReadDir(filepath.Dir(adapterDirectory(state)))
	if e != nil {
		t.Fatal(e)
	}
	if len(entries) != 0 {
		t.Fatalf("a refused build left files: %v", entries)
	}
}

func TestTheBundledLockfileOmitsNoPackageTheSealCovers(t *testing.T) {
	data, e := claudeAdapterAssets.ReadFile("assets/claude-agent-acp/package-lock.json")
	if e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(string(data), `"node_modules/@agentclientprotocol/claude-agent-acp": {`) || !strings.Contains(string(data), `"version": "`+ClaudeAdapterVersion+`"`) {
		t.Fatal("bundled lockfile does not name the supplied adapter version")
	}
}
