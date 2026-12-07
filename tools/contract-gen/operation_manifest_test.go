package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVerifyTargetOperationManifest(t *testing.T) {
	relative := filepath.Join("internal", "domain", "manifest", "operations.json")
	original, err := os.ReadFile(filepath.Join("..", "..", relative))
	if err != nil {
		t.Fatal(err)
	}
	invalidScope := bytes.Replace(original, []byte(`"scope": "device"`), []byte(`"scope": "invalid"`), 1)
	for _, tc := range []struct {
		name string
		raw  []byte
		want string
	}{
		{"matching checkout", original, ""},
		{"invalid scope", invalidScope, `has scope "invalid"`},
		{"valid but different bytes", append(bytes.Clone(original), '\n'), "Run go run ./tools/contract-gen from the target checkout"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, relative)
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, tc.raw, 0o644); err != nil {
				t.Fatal(err)
			}
			err := verifyTargetOperationManifest(root)
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v; want %q for %s", err, tc.want, path)
			}
		})
	}
}
