package agentdesktop

import (
	"encoding/hex"
	"testing"
)

func TestPinnedManifestIsComplete(t *testing.T) {
	m := pinnedRelease()
	if m.Version == "" || m.Tag == "" {
		t.Fatalf("empty version/tag: %+v", m)
	}
	wantTargets := []string{
		"darwin-arm64", "darwin-amd64",
		"linux-arm64", "linux-amd64",
		"windows-arm64", "windows-amd64",
	}
	for _, key := range wantTargets {
		tgt, ok := m.Targets[key]
		if !ok {
			t.Fatalf("missing target %q", key)
		}
		if tgt.Asset == "" || len(tgt.Files) == 0 {
			t.Fatalf("incomplete target %q: %+v", key, tgt)
		}
		if b, err := hex.DecodeString(tgt.SHA256); err != nil || len(b) != 32 {
			t.Fatalf("bad archive sha256 for %q: %q", key, tgt.SHA256)
		}
		for _, f := range tgt.Files {
			d := tgt.BinarySHA256[f]
			if b, err := hex.DecodeString(d); err != nil || len(b) != 32 {
				t.Fatalf("bad binary sha256 for %q/%q: %q", key, f, d)
			}
		}
	}
}
