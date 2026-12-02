package cuadriver

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
)

type archiveEntry struct {
	name, contents string
}

func archiveFixture(t *testing.T, ext string, entries ...archiveEntry) []byte {
	t.Helper()
	var data bytes.Buffer
	if ext == ".zip" {
		writer := zip.NewWriter(&data)
		for _, entry := range entries {
			w, err := writer.Create(entry.name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := io.WriteString(w, entry.contents); err != nil {
				t.Fatal(err)
			}
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
	} else {
		gz := gzip.NewWriter(&data)
		writer := tar.NewWriter(gz)
		for _, entry := range entries {
			hdr := &tar.Header{Name: entry.name, Mode: 0o755, Size: int64(len(entry.contents))}
			if err := writer.WriteHeader(hdr); err != nil {
				t.Fatal(err)
			}
			if _, err := io.WriteString(writer, entry.contents); err != nil {
				t.Fatal(err)
			}
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		if err := gz.Close(); err != nil {
			t.Fatal(err)
		}
	}
	return data.Bytes()
}

func testRelease(asset string, archive []byte, binaries map[string]string) releaseManifest {
	target := releaseTarget{Asset: asset, SHA256: digest(archive), BinarySHA256: make(map[string]string)}
	for name, body := range binaries {
		target.Files = append(target.Files, name)
		target.BinarySHA256[name] = digest([]byte(body))
	}
	slices.Sort(target.Files)
	slices.Reverse(target.Files) // cua-driver.exe comes before its companion.
	return releaseManifest{Version: "test", Tag: "test-tag", Targets: map[string]releaseTarget{"fixture": target}}
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func serveArchive(t *testing.T, body []byte) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/test-tag/") {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(server.Close)
	return server
}

func TestInstallArchives(t *testing.T) {
	for _, ext := range []string{".tar.gz", ".zip"} {
		t.Run(ext, func(t *testing.T) {
			files := map[string]string{"cua-driver": "Unix fixture"}
			if ext == ".zip" {
				files = map[string]string{"cua-driver.exe": "Windows fixture", "cua-driver-uia.exe": "Windows UIA fixture"}
			}
			entries := []archiveEntry{{"release/LICENSE.txt", "license terms"}, {"release/excluded", "unused"}}
			for name, body := range files {
				entries = append(entries, archiveEntry{"release/" + name, body})
			}
			archive := archiveFixture(t, ext, entries...)
			server := serveArchive(t, archive)
			manifest := testRelease("release"+ext, archive, files)
			state := t.TempDir()
			opts := InstallOptions{StateDir: state, BaseURL: server.URL}
			for range 2 {
				if err := installRelease(t.Context(), opts, manifest, "fixture"); err != nil {
					t.Fatal(err)
				}
			}
			bin := filepath.Join(state, driverBinDirName)
			if runtime.GOOS != "windows" {
				stat, err := os.Stat(bin)
				if err != nil || stat.Mode().Perm() != 0o700 {
					t.Fatalf("bin has unexpected mode: %v, %v", stat, err)
				}
			}
			for name, body := range files {
				assertFile(t, filepath.Join(bin, name), body)
			}
			assertFile(t, filepath.Join(bin, licenseName), "license terms")
			target := manifest.Targets["fixture"]
			expected := recordFor(manifest, "fixture", target)
			if _, err := verifyInstallation(t.Context(), bin, expected, target.Files, false); err != nil {
				t.Fatal(err)
			}
			entriesInBin, err := os.ReadDir(bin)
			if err != nil || len(entriesInBin) != len(files)+3 {
				t.Fatalf("unexpected installed files: %v, %v", entriesInBin, err)
			}
		})
	}
}

func TestInstallRefusesUnsafeArchives(t *testing.T) {
	valid := archiveFixture(t, ".tar.gz", archiveEntry{"cua-driver", "fixture"})
	oversizedExtract := func(t *testing.T) []byte {
		var data bytes.Buffer
		gz := gzip.NewWriter(&data)
		writer := tar.NewWriter(gz)
		// A large declaration must be refused before reading its body.
		if err := writer.WriteHeader(&tar.Header{Name: "cua-driver", Mode: 0o755, Size: MaxExtractBytes + 1}); err != nil {
			t.Fatal(err)
		}
		if err := gz.Close(); err != nil {
			t.Fatal(err)
		}
		return data.Bytes()
	}
	for _, test := range []struct {
		name, ext   string
		body        []byte
		wrongDigest bool
		want        error
	}{
		{"digest", ".tar.gz", valid, true, ErrDriverIntegrityFailed},
		{"traversal-tar", ".tar.gz", archiveFixture(t, ".tar.gz", archiveEntry{"../cua-driver", "fixture"}), false, ErrDriverIntegrityFailed},
		{"traversal-zip", ".zip", archiveFixture(t, ".zip", archiveEntry{"..\\cua-driver", "fixture"}), false, ErrDriverIntegrityFailed},
		{"extract-size", ".tar.gz", oversizedExtract(t), false, ErrExtractTooLarge},
		{"binary-digest", ".tar.gz", archiveFixture(t, ".tar.gz", archiveEntry{"cua-driver", "corrupt"}), false, ErrDriverIntegrityFailed},
	} {
		t.Run(test.name, func(t *testing.T) {
			archive := test.body
			if test.wrongDigest {
				archive = []byte("wrong archive")
			}
			manifest := testRelease("release"+test.ext, archive, map[string]string{"cua-driver": "fixture"})
			state := t.TempDir()
			server := serveArchive(t, test.body)
			err := installRelease(t.Context(), InstallOptions{StateDir: state, BaseURL: server.URL}, manifest, "fixture")
			if !errors.Is(err, test.want) {
				t.Fatalf("install error = %v, want %v", err, test.want)
			}
			assertNothingInstalled(t, state)
		})
	}
}

func TestDownloadBounds(t *testing.T) {
	for _, chunked := range []bool{false, true} {
		t.Run(strconv.FormatBool(chunked), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !chunked {
					w.Header().Set("Content-Length", strconv.Itoa(MaxDownloadBytes+1))
					w.WriteHeader(http.StatusOK)
					return
				}
				w.(http.Flusher).Flush()
				chunk := make([]byte, 32<<10)
				for remaining := MaxDownloadBytes + 1; remaining > 0; {
					n := min(remaining, len(chunk))
					if _, err := w.Write(chunk[:n]); err != nil {
						return
					}
					remaining -= n
				}
			}))
			defer server.Close()
			if _, err := downloadArchive(t.Context(), server.URL, "", io.Discard); !errors.Is(err, ErrDownloadTooLarge) {
				t.Fatalf("download error = %v", err)
			}
		})
	}
}

func TestReceiptCannotMoveBinaryPin(t *testing.T) {
	active := "pinned"
	archive := archiveFixture(t, ".tar.gz", archiveEntry{"cua-driver", active})
	server := serveArchive(t, archive)
	manifest := testRelease("driver.tar.gz", archive, map[string]string{"cua-driver": active})
	state := t.TempDir()
	if err := installRelease(t.Context(), InstallOptions{StateDir: state, BaseURL: server.URL}, manifest, "fixture"); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(state, driverBinDirName)
	target := manifest.Targets["fixture"]
	expected := recordFor(manifest, "fixture", target)
	changed := "different executable"
	if err := os.WriteFile(filepath.Join(bin, "cua-driver"), []byte(changed), 0o700); err != nil {
		t.Fatal(err)
	}
	forged := expected
	forged.BinarySHA256 = map[string]string{"cua-driver": digest([]byte(changed))}
	content, err := json.Marshal(forged)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, installedRecordName), content, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := verifyInstallation(t.Context(), bin, expected, target.Files, false); !errors.Is(err, ErrDriverIntegrityFailed) {
		t.Fatalf("verify error = %v", err)
	}
}

func assertFile(t *testing.T, path, expected string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil || string(data) != expected {
		t.Fatalf("%s = %q, %v", filepath.Base(path), data, err)
	}
}

func assertNothingInstalled(t *testing.T, state string) {
	t.Helper()
	files, err := os.ReadDir(filepath.Join(state, driverBinDirName))
	if err != nil || len(files) != 0 {
		t.Fatalf("failed archive landed files: %v, %v", files, err)
	}
}
