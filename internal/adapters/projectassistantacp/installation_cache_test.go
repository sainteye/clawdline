package projectassistantacp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestAdapterVerifyCacheHitsAndInvalidatesOnChange(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("installed Bot agents require macOS or Linux")
	}
	state, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(state, "project-assistants", "test-adapter", "node_modules")
	pkg := filepath.Join(root, "@agentclientprotocol", "test-acp", "dist")
	if err := os.MkdirAll(pkg, 0700); err != nil {
		t.Fatal(err)
	}
	entry := filepath.Join(pkg, "index.js")
	dep := filepath.Join(root, "dep.js")
	if err := os.WriteFile(entry, []byte("console.log('entry')\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dep, []byte("module.exports = 1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	entrySHA, err := fileDigest(entry)
	if err != nil {
		t.Fatal(err)
	}
	treeSHA, files, err := adapterTreeDigest(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", state)
	toolsDir := filepath.Join(state, ".local", "bin")
	fakeTool(t, toolsDir, "node", "v24.1.0")
	fakeTool(t, toolsDir, "npm", "10.0.0")
	fakeTool(t, toolsDir, "testcli", "1.2.3")
	prevSearch := SearchDirectories
	SearchDirectories = func(string) []string { return []string{toolsDir} }
	t.Cleanup(func() { SearchDirectories = prevSearch })

	spec := adapterSpec{
		Name:      "test-acp",
		CLI:       "testcli",
		CLIFloor:  "1.0.0",
		Manifest:  "test-installation.json",
		EntrySHAs: map[string]string{"dist/index.js": entrySHA},
		TreeSHA:   treeSHA,
	}
	manifest := ClaudeInstallation{Format: installationFormat, Adapter: entry, Files: files}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath(state, spec), raw, 0600); err != nil {
		t.Fatal(err)
	}

	var cache adapterVerifyCache
	ctx := context.Background()
	first, err := cache.readAdapter(ctx, state, spec)
	if err != nil {
		t.Fatalf("initial readAdapter failed: %v", err)
	}
	if _, ok := cache.match(ctx, state, spec); !ok {
		t.Fatal("expected cache hit immediately after verified readAdapter")
	}
	second, err := cache.readAdapter(ctx, state, spec)
	if err != nil || second.tools.CLIVersion != first.tools.CLIVersion {
		t.Fatalf("cached readAdapter mismatch: %+v %v", second, err)
	}

	// Modifying a dependency file must invalidate the cache and fail digest check.
	future := time.Now().Add(2 * time.Second)
	if err := os.WriteFile(dep, []byte("module.exports = 2\n"), 0600); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(dep, future, future)
	if _, ok := cache.match(ctx, state, spec); ok {
		t.Fatal("cache matched after dependency file changed")
	}
	if _, err := cache.readAdapter(ctx, state, spec); err == nil {
		t.Fatal("tampered dependency was not refused")
	}

	// Restoring the dependency and adding an extra file must also invalidate via dir mtime.
	if err := os.WriteFile(dep, []byte("module.exports = 1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := cache.readAdapter(ctx, state, spec); err != nil {
		t.Fatalf("restored readAdapter failed: %v", err)
	}
	extra := filepath.Join(root, "extra.js")
	if err := os.WriteFile(extra, []byte("evil\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, ok := cache.match(ctx, state, spec); ok {
		t.Fatal("cache matched after unexpected file added to adapter tree")
	}
	if _, err := cache.readAdapter(ctx, state, spec); err == nil {
		t.Fatal("extra file in adapter tree was not refused")
	}
	if _, ok := cache.match(ctx, state, spec); ok {
		t.Fatal("cache stayed populated after failed verification")
	}

	// Clean up extra file and test launcher symlink retargeting + higher-priority PATH dir.
	if err := os.Remove(extra); err != nil {
		t.Fatal(err)
	}
	higherDir := filepath.Join(state, ".local", "higher")
	if err := os.MkdirAll(higherDir, 0700); err != nil {
		t.Fatal(err)
	}
	SearchDirectories = func(string) []string { return []string{higherDir, toolsDir} }
	if _, err := cache.readAdapter(ctx, state, spec); err != nil {
		t.Fatalf("readAdapter with two dirs failed: %v", err)
	}
	// Installing a newer CLI in an earlier PATH directory must invalidate the cache.
	fakeTool(t, higherDir, "testcli", "2.0.0")
	if _, ok := cache.match(ctx, state, spec); ok {
		t.Fatal("cache hit after higher-priority PATH directory gained a newer CLI")
	}
	upgraded, err := cache.readAdapter(ctx, state, spec)
	if err != nil || upgraded.tools.CLIVersion != "2.0.0" {
		t.Fatalf("expected upgraded CLI 2.0.0, got %+v %v", upgraded.tools, err)
	}
}

// Regression test: installedClaude.Configuration calls prepare(ctx, bot, nil)
// and launches StartProcess with the returned Configuration. Capabilities()
// skips runtime dir allocation, but prepare(..., nil) must still return an
// executable Configuration so agent/model discovery never fails with
// pa_invalid (process_configuration).
func TestInstalledClaudePrepareNilRequestBuildsExecutableConfiguration(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("installed Bot agents require macOS or Linux")
	}
	state, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(state, "project-assistants", "claude-test-acp", "node_modules")
	pkg := filepath.Join(root, "@agentclientprotocol", "claude-test-acp", "dist")
	if err := os.MkdirAll(pkg, 0700); err != nil {
		t.Fatal(err)
	}
	entry := filepath.Join(pkg, "index.js")
	if err := os.WriteFile(entry, []byte("console.log('claude')\n"), 0600); err != nil {
		t.Fatal(err)
	}
	entrySHA, err := fileDigest(entry)
	if err != nil {
		t.Fatal(err)
	}
	treeSHA, files, err := adapterTreeDigest(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", state)
	toolsDir := filepath.Join(state, ".local", "bin")
	fakeTool(t, toolsDir, "node", "v24.1.0")
	fakeTool(t, toolsDir, "npm", "10.0.0")
	fakeTool(t, toolsDir, "claude", "2.1.100")
	prevSearch := SearchDirectories
	SearchDirectories = func(string) []string { return []string{toolsDir} }
	t.Cleanup(func() { SearchDirectories = prevSearch })

	spec := adapterSpec{
		Name:      "claude-test-acp",
		CLI:       "claude",
		CLIFloor:  "2.0.0",
		Manifest:  "claude-test-installation.json",
		EntrySHAs: map[string]string{"dist/index.js": entrySHA},
		TreeSHA:   treeSHA,
	}
	prevSpec := claudeSpec
	claudeSpec = spec
	t.Cleanup(func() { claudeSpec = prevSpec })

	manifest := ClaudeInstallation{Format: installationFormat, Adapter: entry, Files: files}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath(state, spec), raw, 0600); err != nil {
		t.Fatal(err)
	}

	p := &installedClaude{state: state}
	bot := pa.Bot{
		Key:   pa.BotKey{MachineID: "m1", BotID: "b1"},
		Agent: pa.ClaudeCode,
	}
	ctx := context.Background()

	// Capabilities succeeds via cache and does not allocate a runtime dir.
	caps, err := p.Capabilities(ctx, bot)
	if err != nil {
		t.Fatalf("Capabilities: %v", err)
	}
	if !caps.SendMessage || caps.CLIVersion != "2.1.100" {
		t.Fatalf("unexpected capabilities: %+v", caps)
	}
	if entries, _ := os.ReadDir(filepath.Join(state, "project-assistants", "runtime")); len(entries) != 0 {
		t.Fatalf("Capabilities should not allocate runtime dirs, found %d", len(entries))
	}

	// prepare(ctx, bot, nil) (used by installedClaude.Configuration) must build
	// a valid executable Configuration for StartProcess.
	cfg, cfgCaps, cleanup, err := p.prepare(ctx, bot, nil)
	defer cleanup()
	if err != nil {
		t.Fatalf("prepare(nil): %v", err)
	}
	if !absoluteExecutable(cfg.Executable) {
		t.Fatalf("prepare(nil) returned non-executable Configuration.Executable = %q (would fail StartProcess with process_configuration)", cfg.Executable)
	}
	if len(cfg.Arguments) == 0 || cfg.Arguments[0] != entry {
		t.Fatalf("prepare(nil) Arguments = %v, want [%s]", cfg.Arguments, entry)
	}
	if !cfgCaps.SendMessage {
		t.Fatalf("prepare(nil) capabilities = %+v", cfgCaps)
	}
}

// Regression test: npm installs internal symlinks under node_modules/.bin/*
// pointing to files inside node_modules (allowed by adapterTreeDigest).
// adapterVerifyCache must cache verified trees containing such internal
// symlinks while still invalidating if the symlink target changes or escapes.
func TestAdapterVerifyCacheSupportsInternalNodeModulesSymlinks(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("installed Bot agents require macOS or Linux")
	}
	state, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(state, "project-assistants", "sym-adapter", "node_modules")
	pkg := filepath.Join(root, "@agentclientprotocol", "sym-acp", "dist")
	binDir := filepath.Join(root, ".bin")
	if err := os.MkdirAll(pkg, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(binDir, 0700); err != nil {
		t.Fatal(err)
	}
	entry := filepath.Join(pkg, "index.js")
	other := filepath.Join(pkg, "other.js")
	if err := os.WriteFile(entry, []byte("console.log('entry')\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, []byte("console.log('other')\n"), 0600); err != nil {
		t.Fatal(err)
	}
	binLink := filepath.Join(binDir, "sym-acp")
	if err := os.Symlink("../@agentclientprotocol/sym-acp/dist/index.js", binLink); err != nil {
		t.Fatal(err)
	}
	entrySHA, err := fileDigest(entry)
	if err != nil {
		t.Fatal(err)
	}
	treeSHA, files, err := adapterTreeDigest(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", state)
	toolsDir := filepath.Join(state, ".local", "bin")
	fakeTool(t, toolsDir, "node", "v24.1.0")
	fakeTool(t, toolsDir, "npm", "10.0.0")
	fakeTool(t, toolsDir, "symcli", "1.2.3")
	prevSearch := SearchDirectories
	SearchDirectories = func(string) []string { return []string{toolsDir} }
	t.Cleanup(func() { SearchDirectories = prevSearch })

	spec := adapterSpec{
		Name:      "sym-acp",
		CLI:       "symcli",
		CLIFloor:  "1.0.0",
		Manifest:  "sym-installation.json",
		EntrySHAs: map[string]string{"dist/index.js": entrySHA},
		TreeSHA:   treeSHA,
	}
	manifest := ClaudeInstallation{Format: installationFormat, Adapter: entry, Files: files}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath(state, spec), raw, 0600); err != nil {
		t.Fatal(err)
	}

	var cache adapterVerifyCache
	ctx := context.Background()
	if _, err := cache.readAdapter(ctx, state, spec); err != nil {
		t.Fatalf("initial readAdapter failed: %v", err)
	}
	if _, ok := cache.match(ctx, state, spec); !ok {
		t.Fatal("expected cache hit for verified adapter tree containing internal .bin symlink")
	}

	// Retargeting the symlink to another file inside node_modules must invalidate and refuse.
	if err := os.Remove(binLink); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../@agentclientprotocol/sym-acp/dist/other.js", binLink); err != nil {
		t.Fatal(err)
	}
	if _, ok := cache.match(ctx, state, spec); ok {
		t.Fatal("cache matched after internal symlink was retargeted")
	}
	if _, err := cache.readAdapter(ctx, state, spec); err == nil {
		t.Fatal("retargeted internal symlink was not refused")
	}

	// Restoring the symlink and then pointing it outside root must also be refused.
	if err := os.Remove(binLink); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../@agentclientprotocol/sym-acp/dist/index.js", binLink); err != nil {
		t.Fatal(err)
	}
	if _, err := cache.readAdapter(ctx, state, spec); err != nil {
		t.Fatalf("restored readAdapter failed: %v", err)
	}
	outside := filepath.Join(state, "outside.js")
	if err := os.WriteFile(outside, []byte("console.log('entry')\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(binLink); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, binLink); err != nil {
		t.Fatal(err)
	}
	if _, ok := cache.match(ctx, state, spec); ok {
		t.Fatal("cache matched after symlink escaped adapter root")
	}
	if _, err := cache.readAdapter(ctx, state, spec); err == nil {
		t.Fatal("escaped symlink was not refused")
	}

	// Regression (CLI auto-update race during store): if the CLI symlink is
	// retargeted and the old target removed after readAdapter verified tools but
	// before store captures toolWatch, store must refuse to cache the stale CLI.
	if err := os.Remove(binLink); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../@agentclientprotocol/sym-acp/dist/index.js", binLink); err != nil {
		t.Fatal(err)
	}
	verified, err := readAdapter(ctx, state, spec)
	if err != nil {
		t.Fatalf("readAdapter before swap: %v", err)
	}
	// Replace symcli with a symlink pointing to a brand-new binary version and remove the old one.
	newTarget := filepath.Join(state, "symcli-2.0.0")
	if err := os.WriteFile(newTarget, []byte("#!/bin/sh\necho 2.0.0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	cliPath := filepath.Join(toolsDir, "symcli")
	if err := os.Remove(cliPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(newTarget, cliPath); err != nil {
		t.Fatal(err)
	}
	var raceCache adapterVerifyCache
	msBefore, hadBefore := statStamp(manifestPath(state, spec), true)
	raceCache.store(ctx, state, spec, verified, msBefore, hadBefore)
	if _, ok := raceCache.match(ctx, state, spec); ok {
		t.Fatal("cache hit after CLI binary was swapped before store")
	}
}
