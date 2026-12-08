package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/sainteye/clawdline/internal/app/browserbridge"
)

func browserEditingArgs(op string, parts []string, args map[string]any, errOut io.Writer) (handled, ok bool) {
	words := strings.Join(parts, " ")
	switch op {
	case "fill", "paste":
		if _, supplied := args["text"]; !supplied {
			if words == "" {
				fmt.Fprintln(errOut, cliCopy("core", "browser.edit_text_required", "Give --text with the replacement or paste text."))
				return true, false
			}
			args["text"] = words
		}
	case "copy", "cut":
		if words != "" {
			args["label"] = words
		}
	case "select":
		if strings.TrimSpace(words) == "" {
			fmt.Fprintln(errOut, cliCopy("core", "browser.option_required", "Give the option label."))
			return true, false
		}
		args["option"] = words
	case "check":
		if words != "true" && words != "false" {
			fmt.Fprintln(errOut, cliCopy("core", "browser.checked_required", "Give true or false for the desired checked state."))
			return true, false
		}
		args["checked"] = words == "true"
	case "wait":
		if words != "" {
			args["text"] = words
		}
	case "upload":
		if len(parts) == 0 || args["label"] == nil {
			fmt.Fprintln(errOut, cliCopy("core", "browser.upload_required", "Give --label and one or more local file paths."))
			return true, false
		}
		paths := make([]string, 0, len(parts))
		for i, part := range parts {
			path, err := filepath.Abs(part)
			if err != nil || part == "" {
				fmt.Fprintf(errOut, "paths[%d] %s\n", i, cliCopy("core", "browser.upload_invalid_path", "Choose a readable, non-sensitive regular file on this machine."))
				return true, false
			}
			paths = append(paths, path)
		}
		args["paths"] = paths
	default:
		return false, true
	}
	return true, true
}

func runBrowserUpload(b *broker, command, args map[string]any, out, errOut io.Writer) int {
	paths := args["paths"].([]string)
	names := make([]string, 0, len(paths))
	for i, path := range paths {
		name := filepath.Base(path)
		if strings.ContainsAny(name, "/\\\x00\r\n") {
			fmt.Fprintf(errOut, "paths[%d] %s\n", i, cliCopy("core", "browser.upload_invalid_path", "Choose a readable, non-sensitive regular file on this machine."))
			return 2
		}
		names = append(names, name)
	}
	args["paths"] = names
	stream, pipe := io.Pipe()
	defer stream.Close()
	parts := multipart.NewWriter(pipe)
	go func() { _ = pipe.CloseWithError(writeBrowserUploadParts(parts, command, paths)) }()
	client := *b.client
	// The file may take longer than a normal command to hand to the daemon.
	// The daemon applies the browser operation deadline after preparation.
	client.Timeout = 0
	b.client = &client
	a, err := b.requestBody(context.Background(), http.MethodPost, "/v1/browser/commands", nil, stream, parts.FormDataContentType(), "")
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	return report(out, errOut, "browser upload", a)
}

func writeBrowserUploadParts(parts *multipart.Writer, command map[string]any, paths []string) error {
	metadata, err := parts.CreateFormField("command")
	if err != nil {
		return err
	}
	if err := json.NewEncoder(metadata).Encode(command); err != nil {
		return err
	}
	for i, path := range paths {
		if err := writeBrowserUploadFile(parts, path); err != nil {
			return fmt.Errorf("paths[%d]: %w", i, err)
		}
	}
	return parts.Close()
}

func writeBrowserUploadFile(parts *multipart.Writer, path string) error {
	file, before, err := browserbridge.OpenSessionUploadPath(path)
	if err != nil {
		return err
	}
	defer file.Close()
	part, err := parts.CreateFormFile("file", filepath.Base(path))
	if err != nil {
		return err
	}
	size, err := io.Copy(part, file)
	if err != nil {
		return err
	}
	after, err := file.Stat()
	if err != nil || size != before.Size() || size != after.Size() || !after.ModTime().Equal(before.ModTime()) {
		return fmt.Errorf("%s", cliCopy("core", "browser.upload_source_changed", "The file changed during the handoff. Choose a stable copy and try again."))
	}
	return nil
}
