package projectassistantacp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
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
