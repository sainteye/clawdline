package projects

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/sainteye/clawdline/internal/domain/project"
)

// Which language a Claude Code session this machine opens answers in.
//
// Claude Code answers in English unless its `language` setting says
// otherwise, and nothing about the machine moves it: on a Linux server whose
// locale is `C`, a person who reads Traditional Chinese got English in every
// session Clawdline opened (measured 2026-09-26 against claude 2.1.283, whose
// /config reads "Default (English)" when the key is absent). The setting is
// honoured when passed as `--settings '{"language":…}'` on the command line —
// a fresh `claude -p` with an empty settings file answered an English prompt
// in English without it and in Traditional Chinese with it.
//
// So a Claude session this machine opens is given Clawdline's own language
// (its `language` setting, then the machine's, then the catalog it ships),
// unless the person already chose one in Claude Code's settings file: flag
// settings outrank the user's file, and a choice made there is theirs.

const ()

func ClaudeLanguage(tag string) string { return project.ClaudeLanguage(tag) }

func CodexBoardLanguage(tag string) string { return project.CodexBoardLanguage(tag) }

func BoardLanguageInstruction(tag string) string { return project.BoardLanguageInstruction(tag) }

func knownClaudeLanguage(name string) bool { return project.KnownClaudeLanguage(name) }

// ClaudeSettingsPath is the person's own Claude Code settings file, where
// Claude Code looks for it.
func ClaudeSettingsPath() (string, error) {
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		return filepath.Join(dir, "settings.json"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".claude", "settings.json"), nil
}

// ClaudeSetsLanguage is whether the settings file at path already names a
// language. A missing file names none. A file that cannot be read or parsed
// answers true: what it says is unknown, and a launch that overrode it could
// be overriding the person's choice.
func ClaudeSetsLanguage(path string) bool {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return false
	}
	if err != nil {
		return true
	}
	var settings map[string]any
	if err := json.Unmarshal(raw, &settings); err != nil {
		return true
	}
	language, ok := settings["language"].(string)
	return ok && strings.TrimSpace(language) != ""
}

// Claude Code accepts one --settings value. Combine launch-specific settings
// before quoting the JSON for the shell.
func claudeSettingsArgs(language, additionalDirectory string) []string {
	settings := map[string]any{}
	if language != "" {
		settings["language"] = language
	}
	if additionalDirectory != "" {
		settings["permissions"] = map[string][]string{"additionalDirectories": {additionalDirectory}}
	}
	raw, _ := json.Marshal(settings)
	return []string{"--settings", ShellQuoted(string(raw))}
}
