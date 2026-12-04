package install

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestOwnershipManifestClassifiesOwnedModifiedSharedOutOfPolicyAndSymlinks(t *testing.T) {
	home := t.TempDir()
	stateDir := filepath.Join(home, ".config", "clawdline-next")
	whisperDir := filepath.Join(home, ".cache", "whisper")
	chromeHosts := filepath.Join(home, "Library", "Application Support", "Google", "Chrome", "NativeMessagingHosts")
	altHosts := filepath.Join(home, "alt-chrome", "NativeMessagingHosts")
	repoCodegraph := filepath.Join(home, "my-repo", ".codegraph")
	for _, d := range []string{whisperDir, chromeHosts, altHosts, repoCodegraph} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Owned Clawdline NativeMessaging manifest with matching SHA-256 -> AutoRemove.
	ownedHost := filepath.Join(chromeHosts, "com.clawdline.browser.json")
	ownedHostBytes := []byte(`{"name":"com.clawdline.browser","path":"/launcher"}`)
	if err := os.WriteFile(ownedHost, ownedHostBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := RecordExternalArtifact(stateDir, ArtifactNativeMessaging, ownedHost, SHA256Bytes(ownedHostBytes)); err != nil {
		t.Fatal(err)
	}

	// 2. Owned Whisper model in shared ~/.cache/whisper -> ManualReview (downloaded_by_clawdline_shared_cache).
	ownedModel := filepath.Join(whisperDir, "ggml-owned.bin")
	ownedModelBytes := []byte("clawdline-downloaded-model")
	if err := os.WriteFile(ownedModel, ownedModelBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := RecordExternalArtifact(stateDir, ArtifactWhisperModel, ownedModel, SHA256Bytes(ownedModelBytes)); err != nil {
		t.Fatal(err)
	}

	// 3. Shared pre-existing Whisper model not recorded -> ManualReview (not_recorded_by_clawdline).
	sharedModel := filepath.Join(whisperDir, "ggml-shared.bin")
	if err := os.WriteFile(sharedModel, []byte("user-own-model"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 4. Recorded NativeMessaging manifest that user later edited -> ManualReview (content_modified).
	editedHost := filepath.Join(altHosts, "com.clawdline.browser.json")
	origHost := []byte(`{"name":"com.clawdline.browser","path":"/orig"}`)
	if err := os.WriteFile(editedHost, origHost, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := RecordExternalArtifact(stateDir, ArtifactNativeMessaging, editedHost, SHA256Bytes(origHost)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(editedHost, []byte(`{"name":"com.clawdline.browser","path":"/user-edited"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	// 5. Recorded path replaced by a symlink -> ManualReview (symlink_or_non_regular).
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

	// 6. Attempt to record an out-of-policy file (e.g. inside .codegraph/) must be refused.
	codegraphFile := filepath.Join(repoCodegraph, "index.db")
	if err := os.WriteFile(codegraphFile, []byte("graph"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := RecordExternalArtifact(stateDir, ArtifactNativeMessaging, codegraphFile, SHA256Bytes([]byte("graph"))); err == nil {
		t.Fatalf("expected RecordExternalArtifact to reject out-of-policy path %s", codegraphFile)
	}

	// Even if a tampered manifest injects an arbitrary path, Classify & Remove refuse AutoRemove.
	m, err := ReadOwnershipManifest(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	m.Records = append(m.Records, OwnershipRecord{
		Kind:   ArtifactNativeMessaging,
		Path:   codegraphFile,
		SHA256: SHA256Bytes([]byte("graph")),
	})
	raw, _ := json.MarshalIndent(m, "", "  ")
	if err := os.WriteFile(filepath.Join(stateDir, OwnershipFile), raw, 0o600); err != nil {
		t.Fatal(err)
	}

	plan := ClassifyPurgeArtifacts(stateDir, home, "darwin", func(string) string { return "" })
	if len(plan.AutoRemove) != 1 || plan.AutoRemove[0].Path != ownedHost {
		t.Fatalf("AutoRemove = %+v, want only %s", plan.AutoRemove, ownedHost)
	}
	reasonsByPath := map[string]string{}
	for _, item := range plan.ManualReview {
		reasonsByPath[item.Path] = item.Reason
	}
	if reasonsByPath[ownedModel] != "downloaded_by_clawdline_shared_cache" {
		t.Errorf("ownedModel reason = %q, want downloaded_by_clawdline_shared_cache", reasonsByPath[ownedModel])
	}
	if reasonsByPath[sharedModel] != "not_recorded_by_clawdline" {
		t.Errorf("sharedModel reason = %q, want not_recorded_by_clawdline", reasonsByPath[sharedModel])
	}
	if reasonsByPath[editedHost] != "content_modified" {
		t.Errorf("editedHost reason = %q, want content_modified", reasonsByPath[editedHost])
	}
	if reasonsByPath[symlinkModel] != "symlink_or_non_regular" {
		t.Errorf("symlinkModel reason = %q, want symlink_or_non_regular", reasonsByPath[symlinkModel])
	}
	if reasonsByPath[codegraphFile] != "unexpected_location" {
		t.Errorf("codegraphFile reason = %q, want unexpected_location", reasonsByPath[codegraphFile])
	}

	// RemoveOwnedArtifact removes only verified NativeMessaging manifest and refuses Whisper or out-of-policy paths.
	if removed, err := RemoveOwnedArtifact(stateDir, PurgeArtifact{Kind: ArtifactNativeMessaging, Path: codegraphFile}); err != nil || removed {
		t.Fatalf("RemoveOwnedArtifact(codegraphFile) = (%v, %v), want (false, nil)", removed, err)
	}
	if removed, err := RemoveOwnedArtifact(stateDir, PurgeArtifact{Kind: ArtifactWhisperModel, Path: ownedModel}); err != nil || removed {
		t.Fatalf("RemoveOwnedArtifact(ownedModel) = (%v, %v), want (false, nil)", removed, err)
	}
	if removed, err := RemoveOwnedArtifact(stateDir, plan.AutoRemove[0]); err != nil || !removed {
		t.Fatalf("RemoveOwnedArtifact(ownedHost) = (%v, %v), want (true, nil)", removed, err)
	}
	if _, err := os.Stat(ownedHost); !os.IsNotExist(err) {
		t.Fatalf("ownedHost still exists after RemoveOwnedArtifact")
	}
	for _, kept := range []string{ownedModel, sharedModel, editedHost, target, codegraphFile} {
		if _, err := os.Stat(kept); err != nil {
			t.Fatalf("kept file %s disappeared: %v", kept, err)
		}
	}
}

func TestOwnershipManifestRejectsUnsupportedVersionAndCorruptJSON(t *testing.T) {
	home := t.TempDir()
	stateDir := filepath.Join(home, "state")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, OwnershipFile), []byte(`{"version":99,"records":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	plan := ClassifyPurgeArtifacts(stateDir, home, "darwin", func(string) string { return "" })
	if !plan.ManifestUnreadable || len(plan.AutoRemove) != 0 {
		t.Fatalf("expected ManifestUnreadable=true and 0 AutoRemove, got %+v", plan)
	}
}
