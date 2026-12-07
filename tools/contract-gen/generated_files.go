package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	contractGoDir     = "internal/contract"
	contractTSDir     = "web/contract/src/generated"
	contractBarrel    = "web/contract/src/generated.ts"
	cloudDecoderDir   = "internal/app/cloudops"
	maxGeneratedLines = 2500
)

type generatedFiles struct {
	dir     string
	pattern string
	legacy  string
}

func (g generatedFiles) matches(name string) bool {
	if strings.HasSuffix(name, "_test.go") || strings.HasSuffix(name, ".test.ts") {
		return false
	}
	match, _ := filepath.Match(g.pattern, name)
	return match || name == g.legacy
}

var generatedFileSets = []generatedFiles{
	{dir: contractGoDir, pattern: "zz_generated_*.go", legacy: "zz_generated.go"},
	{dir: contractTSDir, pattern: "*.ts"},
	{dir: cloudDecoderDir, pattern: "zz_decode_*_generated.go", legacy: "zz_decode_generated.go"},
}

func checkOutputSizes(root string, want map[string][]byte) error {
	barrel := filepath.Join(root, contractBarrel)
	for _, path := range sortedKeys(want) {
		if path == barrel {
			if err := checkLineLimit(path, want[path], 99); err != nil {
				return err
			}
		}
		for _, set := range generatedFileSets {
			if filepath.Dir(path) == filepath.Join(root, set.dir) && set.matches(filepath.Base(path)) {
				if err := checkLineLimit(path, want[path], maxGeneratedLines); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func checkLineLimit(path string, body []byte, limit int) error {
	lines := bytes.Count(body, []byte("\n"))
	if len(body) > 0 && body[len(body)-1] != '\n' {
		lines++
	}
	if lines > limit {
		return fmt.Errorf("%s: %d lines exceeds the %d-line limit", path, lines, limit)
	}
	return nil
}

func staleGeneratedFiles(root string, want map[string][]byte) ([]string, error) {
	var stale []string
	for _, set := range generatedFileSets {
		dir := filepath.Join(root, set.dir)
		entries, err := os.ReadDir(dir)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			if !set.matches(entry.Name()) {
				continue
			}
			path := filepath.Join(dir, entry.Name())
			if _, expected := want[path]; !expected {
				if entry.IsDir() {
					return nil, fmt.Errorf("expected a generated file at %s, found a directory", path)
				}
				stale = append(stale, path)
			}
		}
	}
	return stale, nil
}

func syncGeneratedFiles(root string, want map[string][]byte, check bool) error {
	if err := checkOutputSizes(root, want); err != nil {
		return err
	}
	stale, err := staleGeneratedFiles(root, want)
	if err != nil {
		return err
	}
	var drift []string
	for _, path := range sortedKeys(want) {
		body := want[path]
		if check {
			have, err := os.ReadFile(path)
			if err != nil && !os.IsNotExist(err) {
				return err
			}
			if err != nil || !bytes.Equal(have, body) {
				drift = append(drift, "out of date: "+path)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, body, 0o644); err != nil {
			return err
		}
	}
	for _, path := range stale {
		if check {
			drift = append(drift, "stale generated file: "+path)
			continue
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	if len(drift) != 0 {
		return fmt.Errorf("%d generated file(s) do not match generator output; run: go run ./tools/contract-gen\n%s",
			len(drift), strings.Join(drift, "\n"))
	}
	return nil
}
