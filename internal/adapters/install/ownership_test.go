package install

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOwnershipManifestClassifiesOwnedModifiedSharedAndSymlinks(t *testing.T) {
	home := t.TempDir()
	stateDir := filepath.Join(home, ".config", "clawdline-next")
	whisperDir := filepath.Join(home, ".cache", "whisper")
	chromeHosts := filepath.Join(home, "Library", "Application Support", "Google", "Chrome", "NativeMessagingHosts")
	if err := os.MkdirAll(whisperDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(chromeHosts, 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. Owned Whisper model with matching SHA-256 -> AutoRemove.
	ownedModel := filepath.Join(whisperDir, "ggml-owned.bin")
	ownedBytes := []byte("clawdline-downloaded-model")
	if err := os.WriteFile(ownedModel, ownedBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := RecordExternalArtifact(stateDir, ArtifactWhisperModel, ownedModel, SHA256Bytes(ownedBytes)); err != nil {
		t.Fatal(err)
	}

	// 2. Shared pre-existing Whisper model not recorded -> ManualReview.
	sharedModel := filepath.Join(whisperDir, "ggml-shared.bin")
	if err := os.WriteFile(sharedModel, []byte("user-own-model"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 3. Recorded NativeMessaging manifest that the user later edited -> ManualReview (content_modified).
	hostManifest := filepath.Join(chromeHosts, "com.clawdline.browser.json")
	origManifest := []byte(`{"name":"com.clawdline.browser","path":"/orig"}`)
	if err := os.WriteFile(hostManifest, origManifest, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := RecordExternalArtifact(stateDir, ArtifactNativeMessaging, hostManifest, SHA256Bytes(origManifest)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hostManifest, []byte(`{"name":"com.clawdline.browser","path":"/user-edited"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	// 4. Recorded path replaced by a symlink -> ManualReview (symlink_or_non_regular).
	target := filepath.Join(home, "important.txt")
	if err := os.WriteFile(target, []byte("precious"), 0o600); err != nil {
		t.Fatal(err)
	}
	symlinkModel := filepath.Join(whisperDir, "ggml-symlink.bin")
	if err := os.Symlink(target, symlinkModel); err != nil {
		t.Fatal(err)
	}
	if err := RecordExternalArtifact(stateDir, ArtifactWhisperModel, symlinkModel, SHA256Bytes([]byte("precious"))); err != nil {
		t.Fatal(err)
	}

	plan := ClassifyPurgeArtifacts(stateDir, home, "darwin", func(string) string { return "" })
	if len(plan.AutoRemove) != 1 || plan.AutoRemove[0].Path != ownedModel {
		t.Fatalf("AutoRemove = %+v, want only %s", plan.AutoRemove, ownedModel)
	}
	reasonsByPath := map[string]string{}
	for _, m := range plan.ManualReview {
		reasonsByPath[m.Path] = m.Reason
	}
	if reasonsByPath[sharedModel] != "not_recorded_by_clawdline" {
		t.Errorf("sharedModel reason = %q, want not_recorded_by_clawdline", reasonsByPath[sharedModel])
	}
	if reasonsByPath[hostManifest] != "content_modified" {
		t.Errorf("hostManifest reason = %q, want content_modified", reasonsByPath[hostManifest])
	}
	if reasonsByPath[symlinkModel] != "symlink_or_non_regular" {
		t.Errorf("symlinkModel reason = %q, want symlink_or_non_regular", reasonsByPath[symlinkModel])
	}

	// RemoveOwnedArtifact removes only the verified owned file and never touches target or modified files.
	removed, err := RemoveOwnedArtifact(stateDir, plan.AutoRemove[0])
	if err != nil || !removed {
		t.Fatalf("RemoveOwnedArtifact(ownedModel) = (%v, %v), want (true, nil)", removed, err)
	}
	if _, err := os.Stat(ownedModel); !os.IsNotExist(err) {
		t.Fatalf("ownedModel still exists after RemoveOwnedArtifact")
	}
	for _, kept := range []string{sharedModel, hostManifest, target} {
		if _, err := os.Stat(kept); err != nil {
			t.Fatalf("kept file %s disappeared: %v", kept, err)
		}
	}
}
