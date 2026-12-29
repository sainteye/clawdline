// Package openrouter supplies the same protected machine credential and
// Responses configuration to Codex terminal sessions and Bot adapters.
package openrouter

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/sainteye/clawdline/internal/adapters/botprofilevault"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/modelcatalog"
	"github.com/sainteye/clawdline/internal/domain/project"
)

const provider = "clawdline_openrouter"
const keyID = "00000000000000000000000000000001"

var mu sync.Mutex
var ErrInvalid = errors.New("openrouter_key_invalid")

func directory(state string) string { return filepath.Join(state, "openrouter") }

func Save(state, value string) error {
	mu.Lock()
	defer mu.Unlock()
	dir := directory(state)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	vault := botprofilevault.New(dir)
	if value == "" {
		return vault.Remove(keyID)
	}
	value = strings.TrimSpace(value)
	if value == "" || len(value) > capacity.DefaultModelsBodyBytes || strings.IndexFunc(value, func(r rune) bool { return r < '!' || r > '~' }) >= 0 {
		return ErrInvalid
	}
	key := []byte(value)
	defer botprofilevault.Wipe(key)
	return vault.Put(keyID, []byte(provider), key, capacity.DefaultModelsBodyBytes)
}

func Credential(state string, out io.Writer) error {
	mu.Lock()
	defer mu.Unlock()
	dir := directory(state)
	if _, err := os.Lstat(filepath.Join(dir, "key-vault-v1")); os.IsNotExist(err) {
		return modelcatalog.ErrOpenRouterKeyMissing
	}
	key, err := botprofilevault.New(dir).Get(keyID, []byte(provider), capacity.DefaultModelsBodyBytes)
	if errors.Is(err, botprofilevault.ErrMissing) {
		return modelcatalog.ErrOpenRouterKeyMissing
	}
	if err != nil {
		return err
	}
	defer botprofilevault.Wipe(key)
	_, err = out.Write(key)
	return err
}

func Ready(state string) bool { return Credential(state, io.Discard) == nil }

// The auth command runs in Codex, keeping the key out of shell text, tool
// environments, model catalogs and command history. The helper's output is
// consumed by Codex only when the provider needs a bearer token.
func settings(state string) ([]string, error) {
	if err := Credential(state, io.Discard); err != nil {
		return nil, err
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	catalog := filepath.Join(directory(state), "models.json")
	if err = writeCatalog(catalog); err != nil {
		return nil, err
	}
	return []string{
		"model_provider = " + strconv.Quote(provider),
		"model_catalog_json = " + strconv.Quote(catalog),
		"model_providers." + provider + " = { name = \"OpenRouter\", base_url = \"https://openrouter.ai/api/v1\", wire_api = \"responses\", requires_openai_auth = false, auth = { command = " + strconv.Quote(exe) + ", args = [\"openrouter-auth\", " + strconv.Quote(state) + "] } }",
	}, nil
}

func LaunchArgs(state string, model modelcatalog.RouterModel) ([]string, error) {
	cfg, err := settings(state)
	if err != nil {
		return nil, err
	}
	args := []string{"--model", model.ID}
	for _, v := range cfg {
		args = append(args, "-c", project.ShellQuoted(v))
	}
	return args, nil
}

// A machine that has never launched OpenRouter needs no transcript lookup.
func HasCatalog(state string) bool {
	_, err := os.Stat(filepath.Join(directory(state), "models.json"))
	return !os.IsNotExist(err)
}

func BotHome(state string) (string, error) {
	cfg, err := settings(state)
	if err != nil {
		return "", err
	}
	home := filepath.Join(directory(state), "bots")
	if err = os.MkdirAll(home, 0700); err != nil {
		return "", err
	}
	cfg = append(cfg, "features.memories = false", "analytics.enabled = false", "check_for_update_on_startup = false")
	return home, writeConfig(filepath.Join(home, "config.toml"), []byte(strings.Join(cfg, "\n")+"\n"))
}

func writeConfig(path string, data []byte) error {
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, data) {
		return nil
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".config-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if closing := f.Close(); err != nil {
		return err
	} else if closing != nil {
		return closing
	}
	return os.Rename(f.Name(), path)
}

func writeCatalog(path string) error {
	var rows []map[string]any
	for i, m := range modelcatalog.RouterModels {
		rows = append(rows, map[string]any{
			"slug": m.ID, "display_name": m.Name, "description": m.Name + " · OpenRouter",
			"default_reasoning_level": "low", "supported_reasoning_levels": []map[string]string{{"effort": "low", "description": "Low"}, {"effort": "high", "description": "High"}},
			"shell_type": "shell_command", "visibility": "list", "supported_in_api": true, "priority": i,
			"base_instructions": "", "supports_reasoning_summaries": false, "default_reasoning_summary": "none", "support_verbosity": false,
			"truncation_policy": map[string]any{"mode": "bytes", "limit": 10000},
			"context_window":    1000000, "max_context_window": 1000000, "effective_context_window_percent": 95,
			"supports_parallel_tool_calls": true, "experimental_supported_tools": []string{}, "input_modalities": []string{"text", "image"},
		})
	}
	raw, err := json.Marshal(map[string]any{"models": rows})
	if err != nil {
		return err
	}
	return writeConfig(path, raw)
}
