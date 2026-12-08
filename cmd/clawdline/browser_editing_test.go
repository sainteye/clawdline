package main

import (
	"bytes"
	"io"
	"mime/multipart"
	"os"
	"path/filepath"
	"testing"
)

func TestBrowserUploadAcceptsLargeLocalFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "large fixture.pdf")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	truncateErr := file.Truncate(20 << 20)
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if truncateErr != nil {
		t.Fatal(truncateErr)
	}
	var stderr bytes.Buffer
	args, _, code := browserArgs("upload", []string{"--label", "Supporting file", path}, nil, &stderr)
	if code != 0 {
		t.Fatalf("a 20 MiB local file should be accepted: %s", &stderr)
	}
	paths, valid := args["paths"].([]string)
	if !valid || len(paths) != 1 || paths[0] != path || args["data"] != nil {
		t.Fatalf("upload should send only the requested path, got keys and values: %v", args)
	}
}

type uploadReplacingWriter struct {
	bytes.Buffer
	replace func()
}

func (w *uploadReplacingWriter) Write(p []byte) (int, error) {
	if w.replace != nil {
		w.replace()
		w.replace = nil
	}
	return w.Buffer.Write(p)
}

func TestSessionUploadStreamsTheAlreadyOpenedFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "document.txt")
	if err := os.WriteFile(path, []byte("first contents"), 0o600); err != nil {
		t.Fatal(err)
	}
	writer := &uploadReplacingWriter{replace: func() {
		if err := os.Rename(path, filepath.Join(dir, "original.txt")); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("other contents"), 0o600); err != nil {
			t.Fatal(err)
		}
	}}
	parts := multipart.NewWriter(writer)
	if err := writeBrowserUploadFile(parts, path); err != nil {
		t.Fatal(err)
	}
	if err := parts.Close(); err != nil {
		t.Fatal(err)
	}
	part, err := multipart.NewReader(bytes.NewReader(writer.Bytes()), parts.Boundary()).NextPart()
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(part)
	if err != nil || part.FileName() != "document.txt" || string(data) != "first contents" {
		t.Fatalf("file name and contents after source replacement: %q %q %v", part.FileName(), data, err)
	}
}
