package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/browserlaunch"
	"github.com/sainteye/clawdline/internal/adapters/install"
)

func TestUninstallPurgeRemovesOnlyVerifiedOwnedExternalArtifacts(t *testing.T) {
	h := newFakeHost(t, "darwin")
	state := filepath.Join(h.home, "state")
	t.Setenv("CLAWDLINE_NEXT_INSTALL_ROOT", filepath.Join(h.home, "root"))
	t.Setenv("CLAWDLINE_NEXT_DIR", state)
	t.Setenv("CLAWDLINE_NEXT_BIN_DIR", filepath.Join(h.home, "bin"))

	whisperDir := filepath.Join(h.home, ".cache", "whisper")
	chromeDir := filepath.Join(h.home, "Library", "Application Support", "Google", "Chrome")
	chromeHosts := filepath.Join(chromeDir, "NativeMessagingHosts")
	customChromeDir := filepath.Join(h.home, "CustomChrome")
	customHosts := filepath.Join(customChromeDir, "NativeMessagingHosts")
	repoCodegraph := filepath.Join(h.home, "my-repo", ".codegraph")
	for _, d := range []string{state, whisperDir, chromeHosts, customHosts, repoCodegraph} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Fresh user_chrome install records ownership -> AutoRemove.
	host, err := browserlaunch.InstallHostForMode(state, 7727, "/usr/local/bin/clawdline", strings.Repeat("a", 32), chromeDir, "user_chrome")
	if err != nil {
		t.Fatal(err)
	}

	// 2. Pre-existing custom manifest reconnected via InstallHostForMode must NOT become AutoRemove.
	customManifest := filepath.Join(customHosts, browserlaunch.HostName+".json")
	if err := os.WriteFile(customManifest, []byte(`{"name":"com.clawdline.browser","path":"/custom/existing"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := browserlaunch.InstallHostForMode(state, 7727, "/usr/local/bin/clawdline", strings.Repeat("a", 32), customChromeDir, "user_chrome"); err != nil {
		t.Fatal(err)
	}

	// 3. Clawdline-downloaded Whisper model in shared cache -> kept for manual review.
	ownedModel := filepath.Join(whisperDir, "ggml-owned.bin")
	ownedModelData := []byte("owned-whisper-model-bytes")
	if err := os.WriteFile(ownedModel, ownedModelData, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := install.RecordExternalArtifact(state, install.ArtifactWhisperModel, ownedModel, install.SHA256Bytes(ownedModelData)); err != nil {
		t.Fatal(err)
	}

	// 4. Shared pre-existing Whisper model -> kept for manual review.
	sharedModel := filepath.Join(whisperDir, "ggml-shared.bin")
	if err := os.WriteFile(sharedModel, []byte("shared-user-model"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 5. Repository .codegraph/ must never be touched.
	codegraphFile := filepath.Join(repoCodegraph, "index.db")
	if err := os.WriteFile(codegraphFile, []byte("codegraph"), 0o600); err != nil {
		t.Fatal(err)
	}

	code := runUninstall(h.setupHost, setupOptions{port: 17812, purge: true})
	if code != 0 {
		t.Fatalf("runUninstall exit=%d:\n%s", code, h.out.String())
	}

	out := h.out.String()
	if _, err := os.Stat(host.Manifest); !os.IsNotExist(err) {
		t.Fatalf("verified owned NativeMessaging manifest should have been removed:\n%s", out)
	}
	if _, err := os.Stat(state); !os.IsNotExist(err) {
		t.Fatalf("state dir should have been removed:\n%s", out)
	}
	for _, kept := range []string{ownedModel, sharedModel, customManifest, codegraphFile} {
		if _, err := os.Stat(kept); err != nil {
			t.Fatalf("expected %s to remain untouched: %v\n%s", kept, err, out)
		}
	}
	previewIdx := strings.Index(out, "purge plan:")
	removedIdx := strings.Index(out, "removed ")
	if previewIdx < 0 || removedIdx < 0 || previewIdx > removedIdx {
		t.Errorf("expected grouped purge preview before removed lines:\n%s", out)
	}
	if !strings.Contains(out, "[auto-remove]") || !strings.Contains(out, browserlaunch.HostName+".json") {
		t.Errorf("expected verified NativeMessaging auto-remove preview in output:\n%s", out)
	}
	if !strings.Contains(out, "ggml-owned.bin") || !strings.Contains(out, "shared Whisper cache") {
		t.Errorf("expected shared Whisper manual review notice in output:\n%s", out)
	}
	if !strings.Contains(out, "ggml-shared.bin") || !strings.Contains(out, "not recorded as created by Clawdline") {
		t.Errorf("expected unrecorded Whisper manual review notice in output:\n%s", out)
	}
	if !strings.Contains(out, ".codegraph/") {
		t.Errorf("expected .codegraph/ untouched note in output:\n%s", out)
	}
}
