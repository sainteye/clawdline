package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGeneratedOutputLineLimitRunsBeforeWritingOrChecking(t *testing.T) {
	root := t.TempDir()
	paths := []string{
		filepath.Join(root, contractGoDir, "zz_generated_common.go"),
		filepath.Join(root, contractTSDir, "common.ts"),
		filepath.Join(root, cloudDecoderDir, "zz_decode_index_generated.go"),
		filepath.Join(root, contractBarrel),
	}
	for _, path := range paths {
		t.Run(filepath.Base(path), func(t *testing.T) {
			limit := maxGeneratedLines
			if path == filepath.Join(root, contractBarrel) {
				limit = 99
			}
			atLimit := bytes.Repeat([]byte("line\n"), limit)
			want := map[string][]byte{path: atLimit}
			if err := syncGeneratedFiles(root, want, false); err != nil {
				t.Fatal(err)
			}
			if err := syncGeneratedFiles(root, want, true); err != nil {
				t.Fatal(err)
			}
			// A final line without a trailing newline also counts.
			want[path] = append(bytes.Clone(atLimit), 'x')
			for _, check := range []bool{false, true} {
				if err := syncGeneratedFiles(root, want, check); err == nil || !strings.Contains(err.Error(), path+": ") || !strings.Contains(err.Error(), "exceeds") {
					t.Errorf("check = %v, over-limit result = %v", check, err)
				}
			}
			body, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(body, atLimit) {
				t.Fatalf("over-limit run changed %s: %v", path, err)
			}
		})
	}
}

func TestGeneratedOutputCheckRejectsStaleFilesAndWriteRemovesThem(t *testing.T) {
	root := t.TempDir()
	want := map[string][]byte{
		filepath.Join(root, contractGoDir, "zz_generated_common.go"):         []byte("current Go\n"),
		filepath.Join(root, contractTSDir, "common.ts"):                      []byte("current TypeScript\n"),
		filepath.Join(root, cloudDecoderDir, "zz_decode_index_generated.go"): []byte("current Cloud index\n"),
	}
	if err := syncGeneratedFiles(root, want, false); err != nil {
		t.Fatal(err)
	}
	stale := []string{
		filepath.Join(root, contractGoDir, "zz_generated.go"),
		filepath.Join(root, contractGoDir, "zz_generated_removed.go"),
		filepath.Join(root, contractTSDir, "removed.ts"),
		filepath.Join(root, cloudDecoderDir, "zz_decode_generated.go"),
		filepath.Join(root, cloudDecoderDir, "zz_decode_removed_generated.go"),
	}
	unmanaged := []string{
		filepath.Join(root, contractGoDir, "zz_generated_common_test.go"),
		filepath.Join(root, contractTSDir, "common.test.ts"),
		filepath.Join(root, cloudDecoderDir, "zz_decode_index_generated_test.go"),
		filepath.Join(root, cloudDecoderDir, "decode_generated_support.go"),
	}
	for _, path := range append(stale, unmanaged...) {
		if err := os.WriteFile(path, []byte("old\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	err := syncGeneratedFiles(root, want, true)
	for _, path := range stale {
		if err == nil || !strings.Contains(err.Error(), "stale generated file: "+path) {
			t.Errorf("check should identify stale file %s, got %v", path, err)
		}
		if _, err := os.Stat(path); err != nil {
			t.Errorf("check should leave %s on disk: %v", path, err)
		}
	}
	for _, path := range unmanaged {
		if err != nil && strings.Contains(err.Error(), "stale generated file: "+path) {
			t.Errorf("check flagged hand-written file %s: %v", path, err)
		}
	}
	if err := syncGeneratedFiles(root, want, false); err != nil {
		t.Fatal(err)
	}
	for _, path := range stale {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("write should remove stale file %s, got %v", path, err)
		}
	}
	for _, path := range unmanaged {
		if body, err := os.ReadFile(path); err != nil || string(body) != "old\n" {
			t.Errorf("write changed hand-written file %s: %q, %v", path, body, err)
		}
	}
	if err := syncGeneratedFiles(root, want, true); err != nil {
		t.Fatal(err)
	}
}
