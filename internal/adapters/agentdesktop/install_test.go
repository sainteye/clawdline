package agentdesktop

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func makeTarGz(t *testing.T, files map[string][]byte) ([]byte, string, map[string]string) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	digests := map[string]string{}
	for name, body := range files {
		sum := sha256.Sum256(body)
		digests[name] = hex.EncodeToString(sum[:])
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	raw := buf.Bytes()
	archSum := sha256.Sum256(raw)
	return raw, hex.EncodeToString(archSum[:]), digests
}

func TestInstallVerifyAndTamperDetection(t *testing.T) {
	raw, archHash, binHashes := makeTarGz(t, map[string][]byte{
		"agent-desktop":        []byte("#!/bin/sh\necho ok\n"),
		"agent-desktop-helper": []byte("helper-bytes"),
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1.4.0/ad.tar.gz" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(raw)
	}))
	defer srv.Close()

	manifest := releaseManifest{
		Version: "1.4.0",
		Tag:     "v1.4.0",
		Targets: map[string]releaseTarget{
			"test-target": {
				Asset:        "ad.tar.gz",
				SHA256:       archHash,
				Files:        []string{"agent-desktop", "agent-desktop-helper"},
				BinarySHA256: binHashes,
			},
		},
	}

	dir := t.TempDir()
	if installedFor(dir, manifest, "test-target") {
		t.Fatal("reported installed before Install")
	}
	if err := installRelease(context.Background(), InstallOptions{StateDir: dir, BaseURL: srv.URL}, manifest, "test-target"); err != nil {
		t.Fatalf("installRelease failed: %v", err)
	}
	if !installedFor(dir, manifest, "test-target") {
		t.Fatal("expected installed after Install")
	}
	exe, err := verifyFor(dir, manifest, "test-target")
	if err != nil {
		t.Fatalf("verifyFor failed: %v", err)
	}
	if filepath.Base(exe) != "agent-desktop" {
		t.Fatalf("unexpected exe: %s", exe)
	}

	// Tampering with the helper must fail integrity verification.
	if err := os.WriteFile(filepath.Join(dir, driverBinDirName, "agent-desktop-helper"), []byte("tampered"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := verifyFor(dir, manifest, "test-target"); !errors.Is(err, ErrDriverIntegrityFailed) {
		t.Fatalf("got %v, want ErrDriverIntegrityFailed", err)
	}
}

func TestValidateArchiveEntryNameAndLimitedBuffer(t *testing.T) {
	for _, bad := range []string{"", "/etc/passwd", "../evil", "a/../b", `dir\evil`, "bad\x00name"} {
		if _, err := validateArchiveEntryName(bad); !errors.Is(err, ErrDriverIntegrityFailed) {
			t.Fatalf("validateArchiveEntryName(%q) = %v, want ErrDriverIntegrityFailed", bad, err)
		}
	}
	if base, err := validateArchiveEntryName("pkg/agent-desktop"); err != nil || base != "agent-desktop" {
		t.Fatalf("validateArchiveEntryName valid = (%q, %v)", base, err)
	}

	b := limitedBuffer{limit: 4}
	n, err := b.Write([]byte("abcdef"))
	if err != nil || n != 6 || !b.overflow || b.buf.String() != "abcd" {
		t.Fatalf("limitedBuffer overflow = (n=%d err=%v overflow=%v buf=%q)", n, err, b.overflow, b.buf.String())
	}
}

func TestVerifyRejectsSymlinkedBinary(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, driverBinDirName)
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	realBin := filepath.Join(dir, "outside-bin")
	if err := os.WriteFile(realBin, []byte("fake"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realBin, filepath.Join(bin, "agent-desktop")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	sum := sha256.Sum256([]byte("fake"))
	manifest := releaseManifest{
		Version: "1.4.0", Tag: "v1.4.0",
		Targets: map[string]releaseTarget{
			"test-target": {
				Asset: "a.tar.gz", SHA256: "abc", Files: []string{"agent-desktop"},
				BinarySHA256: map[string]string{"agent-desktop": hex.EncodeToString(sum[:])},
			},
		},
	}
	rec, _ := json.Marshal(recordFor(manifest, "test-target", manifest.Targets["test-target"]))
	if err := os.WriteFile(filepath.Join(bin, installedRecordName), rec, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := verifyFor(dir, manifest, "test-target"); !errors.Is(err, ErrDriverIntegrityFailed) {
		t.Fatalf("symlinked binary verifyFor = %v, want ErrDriverIntegrityFailed", err)
	}
}
