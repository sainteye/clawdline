package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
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
		if len(parts) != 1 || args["label"] == nil {
			fmt.Fprintln(errOut, cliCopy("core", "browser.upload_required", "Give --label and exactly one local file path."))
			return true, false
		}
		name, data, mediaType, err := browserUploadFile(parts[0])
		args["name"], args["data"], args["mime"] = name, data, mediaType
		encoded, encodeErr := json.Marshal(args)
		if err != nil || encodeErr != nil || len(encoded) > browserbridge.MaxArgBytes {
			fmt.Fprintln(errOut, cliCopy("core", "browser.upload_unreadable", "Choose a readable regular file that fits the browser command size limit."))
			return true, false
		}
	default:
		return false, true
	}
	return true, true
}

const maxBrowserUploadBytes = browserbridge.MaxArgBytes / 4 * 3

func browserUploadFile(path string) (name, encoded, mediaType string, err error) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxBrowserUploadBytes {
		return "", "", "", errors.New("file is unavailable or too large")
	}
	file, err := os.Open(path)
	if err != nil {
		return "", "", "", err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxBrowserUploadBytes+1))
	if err != nil || len(data) > maxBrowserUploadBytes {
		return "", "", "", errors.New("file is unavailable or too large")
	}
	mediaType = mime.TypeByExtension(filepath.Ext(path))
	if mediaType == "" {
		mediaType = http.DetectContentType(data)
	}
	return filepath.Base(path), base64.StdEncoding.EncodeToString(data), mediaType, nil
}
