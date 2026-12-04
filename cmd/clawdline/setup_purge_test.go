package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/install"
)

func TestUninstallPurgeRemovesOnlyVerifiedOwnedExternalArtifacts(t *testing.T) {
	h := newFakeHost(t, "darwin")
	state := filepath.Join(h.home, "state")
	t.Setenv("CLAWDLINE_NEXT_INSTALL_ROOT", filepath.Join(h.home, "root"))
	t.Setenv("CLAWDLINE_NEXT_DIR", state)
	t.Setenv("CLAWDLINE_NEXT_BIN_DIR", filepath.Join(h.home, "bin"))

	whisperDir := filepath.Join(h.home, ".cache", "whisper")
	chromeHosts := filepath.Join(h.home, "Library", "Application Support", "Google", "Chrome", "NativeMessagingHosts")
	repoCodegraph := filepath.Join(h.home, "my-repo", ".codegraph")
	for _, d := range []string{state, whisperDir, chromeHosts, repoCodegraph} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	ownedModel := filepath.Join(whisperDir, "ggml-owned.bin")
	ownedModelData := []byte("owned-whisper-model-bytes")
	if err := os.WriteFile(ownedModel, ownedModelData, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := install.RecordExternalArtifact(state, install.ArtifactWhisperModel, ownedModel, install.SHA256Bytes(ownedModelData)); err != nil {
		t.Fatal(err)
	}

	sharedModel := filepath.Join(whisperDir, "ggml-shared.bin")
	if err := os.WriteFile(sharedModel, []byte("shared-user-model"), 0o600); err != nil {
		t.Fatal(err)
	}

	hostManifest := filepath.Join(chromeHosts, "com.clawdline.browser.json")
	origHost := []byte(`{"name":"com.clawdline.browser","path":"/a"}`)
	if err := os.WriteFile(hostManifest, origHost, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := install.RecordExternalArtifact(state, install.ArtifactNativeMessaging, hostManifest, install.SHA256Bytes(origHost)); err != nil {
		t.Fatal(err)
	}
	// Simulate user modifying the Chrome NativeMessaging manifest after install.
	if err := os.WriteFile(hostManifest, []byte(`{"name":"com.clawdline.browser","path":"/custom"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	codegraphFile := filepath.Join(repoCodegraph, "index.db")
	if err := os.WriteFile(codegraphFile, []byte("codegraph"), 0o600); err != nil {
		t.Fatal(err)
	}

	code := runUninstall(h.setupHost, setupOptions{port: 17812, purge: true})
	if code != 0 {
		t.Fatalf("runUninstall exit=%d:\n%s", code, h.out.String())
	}

	out := h.out.String()
	if _, err := os.Stat(ownedModel); !os.IsNotExist(err) {
		t.Fatalf("verified owned Whisper model should have been removed:\n%s", out)
	}
	if _, err := os.Stat(state); !os.IsNotExist(err) {
		t.Fatalf("state dir should have been removed:\n%s", out)
	}
	for _, kept := range []string{sharedModel, hostManifest, codegraphFile} {
		if _, err := os.Stat(kept); err != nil {
			t.Fatalf("expected %s to remain untouched: %v\n%s", kept, err, out)
		}
	}
	if !strings.Contains(out, "ggml-owned.bin") || !strings.Contains(out, "verified Clawdline ownership") {
		t.Errorf("expected owned removal notice in output:\n%s", out)
	}
	if !strings.Contains(out, "ggml-shared.bin") || !strings.Contains(out, "not_recorded_by_clawdline") {
		t.Errorf("expected shared Whisper manual review notice in output:\n%s", out)
	}
	if !strings.Contains(out, "com.clawdline.browser.json") || !strings.Contains(out, "content_modified") {
		t.Errorf("expected modified NativeMessaging manual review notice in output:\n%s", out)
	}
	if !strings.Contains(out, ".codegraph/") {
		t.Errorf("expected .codegraph/ untouched note in output:\n%s", out)
	}
}
