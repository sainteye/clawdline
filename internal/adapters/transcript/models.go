package transcript

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// AntigravityFacts uses only the exact model supplied by a validated hook
// observation. A native JSONL record does not name a model. Attaching this
// observation never enables a guessed price or a context window.
func AntigravityFacts(path, observedModel string) (Facts, error) {
	info, err := ReadAntigravityInfo(path)
	if err != nil {
		return Facts{}, err
	}
	facts := Facts{Usage: info.Usage}
	if strings.TrimSpace(observedModel) == observedModel && !strings.ContainsAny(observedModel, "\r\n\t\x00") {
		facts.Model = observedModel
		if facts.Usage != nil {
			facts.Usage.Model = observedModel
		}
	}
	return facts, nil
}

var claudeModelPattern = regexp.MustCompile(`claude-(fable|opus|sonnet|haiku)-([0-9]+)(?:-([0-9]+))?`)

type claudeVersion struct {
	family       string
	major, minor int
}

func (v claudeVersion) id() string {
	id := fmt.Sprintf("claude-%s-%d", v.family, v.major)
	if v.minor > 0 {
		id += fmt.Sprintf("-%d", v.minor)
	}
	return id
}

func (v claudeVersion) label() string {
	name := map[string]string{"fable": "Fable", "opus": "Opus", "sonnet": "Sonnet", "haiku": "Haiku"}[v.family]
	if v.minor == 0 {
		return fmt.Sprintf("%s %d", name, v.major)
	}
	return fmt.Sprintf("%s %d.%d", name, v.major, v.minor)
}

func compareClaudeVersion(a, b claudeVersion) int {
	if a.major != b.major {
		return a.major - b.major
	}
	return a.minor - b.minor
}

// claudeModelsMemo keeps the one last answer of claudeModels. Reading it
// scans the whole Claude Code executable, so every session-info and model
// picker read used to pay for that scan; the answer only changes when
// ~/.claude.json or the executable does, so their identity is the key.
var claudeModelsMemo struct {
	sync.Mutex
	key    claudeModelsKey
	models []Model
}

type claudeBinaryKey struct {
	executable string
	binaryAt   time.Time
	binSize    int64
}

// claudeBinaryMemo caches the expensive binary scan independently from
// ~/.claude.json so frequent Claude Code state writes do not trigger a full
// executable scan unless the binary itself changed.
var claudeBinaryMemo struct {
	sync.Mutex
	key      claudeBinaryKey
	versions map[claudeVersion]struct{}
	has      bool
}

var claudeBinaryScanner = readClaudeVersions

func cachedClaudeBinaryVersions(executable string, modTime time.Time, size int64) (map[claudeVersion]struct{}, bool) {
	if executable == "" {
		return map[claudeVersion]struct{}{}, true
	}
	bkey := claudeBinaryKey{executable: executable, binaryAt: modTime, binSize: size}
	claudeBinaryMemo.Lock()
	if claudeBinaryMemo.has && claudeBinaryMemo.key == bkey {
		cached := claudeBinaryMemo.versions
		claudeBinaryMemo.Unlock()
		return cached, true
	}
	claudeBinaryMemo.Unlock()

	scanned, ok := claudeBinaryScanner(executable)
	if !ok {
		return map[claudeVersion]struct{}{}, false
	}
	claudeBinaryMemo.Lock()
	claudeBinaryMemo.key = bkey
	claudeBinaryMemo.versions = scanned
	claudeBinaryMemo.has = true
	claudeBinaryMemo.Unlock()
	return scanned, true
}

type claudeModelsKey struct {
	state, executable  string
	stateAt, binaryAt  time.Time
	stateSize, binSize int64
}

func claudeStatePath(home string) string {
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		return filepath.Join(dir, ".claude.json")
	}
	return filepath.Join(home, ".claude.json")
}

func cachedClaudeModels(home string) []Model {
	key := claudeModelsKey{state: claudeStatePath(home), executable: claudeExecutable(home)}
	if info, err := os.Stat(key.state); err == nil {
		key.stateAt, key.stateSize = info.ModTime(), info.Size()
	}
	if key.executable != "" {
		if info, err := os.Stat(key.executable); err == nil {
			key.binaryAt, key.binSize = info.ModTime(), info.Size()
		}
	}
	claudeModelsMemo.Lock()
	defer claudeModelsMemo.Unlock()
	if claudeModelsMemo.models != nil && claudeModelsMemo.key == key {
		return append([]Model(nil), claudeModelsMemo.models...)
	}
	installed, scanOK := cachedClaudeBinaryVersions(key.executable, key.binaryAt, key.binSize)
	models := claudeModelsWithInstalled(home, installed)
	if scanOK {
		claudeModelsMemo.key, claudeModelsMemo.models = key, append([]Model{}, models...)
	}
	return models
}

// claudeModels reconstructs the versioned rows Claude Code's /model picker
// can select without starting a second assistant or making a provider call.
// The account cache says which newest family versions are actually exposed;
// the installed executable supplies the legacy rows that cache omits.
func claudeModels(home, executable string) []Model {
	installed, _ := readClaudeVersions(executable)
	return claudeModelsWithInstalled(home, installed)
}

func claudeModelsWithInstalled(home string, installed map[claudeVersion]struct{}) []Model {
	account := readClaudeAccountVersions(claudeStatePath(home))
	if len(account) == 0 && len(installed) == 0 {
		return []Model{
			{Name: "Opus", Command: "opus"},
			{Name: "Fable", Command: "fable"},
			{Name: "Sonnet", Command: "sonnet"},
			{Name: "Haiku", Command: "haiku"},
		}
	}

	all := make(map[claudeVersion]struct{}, len(account)+len(installed))
	for version := range account {
		all[version] = struct{}{}
	}
	for version := range installed {
		all[version] = struct{}{}
	}

	latest := make(map[string]claudeVersion, 4)
	for _, family := range []string{"opus", "fable", "sonnet", "haiku"} {
		source := account
		if !hasClaudeFamily(source, family) {
			source = installed
		}
		for version := range source {
			if version.family != family {
				continue
			}
			if current, ok := latest[family]; !ok || compareClaudeVersion(version, current) > 0 {
				latest[family] = version
			}
		}
	}

	out := make([]Model, 0, len(all))
	for _, family := range []string{"opus", "fable", "sonnet", "haiku"} {
		if version, ok := latest[family]; ok {
			out = append(out, Model{ID: version.id(), Name: version.label(), Command: family})
		}
	}
	for _, family := range []string{"fable", "opus"} {
		current, ok := latest[family]
		if !ok {
			continue
		}
		legacy := make([]claudeVersion, 0)
		for version := range all {
			if version.family != family || compareClaudeVersion(version, current) >= 0 || !shownClaudeLegacy(version) {
				continue
			}
			legacy = append(legacy, version)
		}
		sort.Slice(legacy, func(i, j int) bool { return compareClaudeVersion(legacy[i], legacy[j]) > 0 })
		for _, version := range legacy {
			command := version.id()
			if family == "opus" {
				command = "opus" + strconv.Itoa(version.major)
				if version.minor > 0 {
					command += strconv.Itoa(version.minor)
				}
			}
			out = append(out, Model{ID: version.id(), Name: version.label(), Command: command})
		}
	}
	return out
}

// readClaudeAccountVersions only accepts model-bearing fields in Claude
// Code's state. Scanning every string would let an unrelated project name or
// announcement that merely mentions a future model become a picker choice.
func readClaudeAccountVersions(path string) map[claudeVersion]struct{} {
	out := map[claudeVersion]struct{}{}
	f, err := os.Open(path)
	if err != nil {
		return out
	}
	defer f.Close()

	decoder := json.NewDecoder(f)
	var walk func([]string) error
	walk = func(path []string) error {
		token, err := decoder.Token()
		if err != nil {
			return err
		}
		if delim, ok := token.(json.Delim); ok {
			switch delim {
			case '{':
				for decoder.More() {
					key, err := decoder.Token()
					if err != nil {
						return err
					}
					if err := walk(append(path, key.(string))); err != nil {
						return err
					}
				}
				_, err = decoder.Token()
				return err
			case '[':
				for decoder.More() {
					if err := walk(path); err != nil {
						return err
					}
				}
				_, err = decoder.Token()
				return err
			}
		}
		value, ok := token.(string)
		if !ok || !claudeAccountModelField(path) {
			return nil
		}
		addClaudeVersions(out, []byte(value))
		return nil
	}
	if err := walk(nil); err != nil {
		return map[claudeVersion]struct{}{}
	}
	return out
}

func claudeAccountModelField(path []string) bool {
	if len(path) == 0 {
		return false
	}
	last := path[len(path)-1]
	if last == "model" && (len(path) == 1 || path[0] == "clientDataCacheSlots") {
		return true
	}
	if last == "requiresModel" && path[0] == "cachedGrowthBookFeatures" {
		return true
	}
	return (path[0] == "additionalModelOptionsCache" && last == "value") ||
		path[0] == "modelAccessCache" || path[0] == "orgModelDefaultCache"
}

func hasClaudeFamily(versions map[claudeVersion]struct{}, family string) bool {
	for version := range versions {
		if version.family == family {
			return true
		}
	}
	return false
}

func shownClaudeLegacy(version claudeVersion) bool {
	switch version.family {
	case "fable":
		return version.major >= 5
	case "opus":
		return version.major > 4 || version.major == 4 && version.minor >= 5
	default:
		return false
	}
}

// readClaudeVersions scans in fixed memory because the native Claude Code
// executable is large. The overlap keeps an identifier split across reads.
// ok is false only on transient I/O failures so callers do not cache a broken read.
func readClaudeVersions(path string) (map[claudeVersion]struct{}, bool) {
	out := map[claudeVersion]struct{}{}
	if path == "" {
		return out, true
	}
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return out, true
		}
		return out, false
	}
	defer f.Close()

	buf := make([]byte, 256<<10)
	var overlap []byte
	for {
		n, readErr := f.Read(buf)
		if n > 0 {
			window := make([]byte, len(overlap)+n)
			copy(window, overlap)
			copy(window[len(overlap):], buf[:n])
			addClaudeVersions(out, window)
			keep := 96
			if keep > len(window) {
				keep = len(window)
			}
			overlap = append(overlap[:0], window[len(window)-keep:]...)
		}
		if readErr != nil {
			if readErr != io.EOF {
				return map[claudeVersion]struct{}{}, false
			}
			break
		}
	}
	return out, true
}

func addClaudeVersions(out map[claudeVersion]struct{}, data []byte) {
	for _, match := range claudeModelPattern.FindAllSubmatch(data, -1) {
		major, errMajor := strconv.Atoi(string(match[2]))
		minor := 0
		var errMinor error
		if len(match[3]) > 0 {
			minor, errMinor = strconv.Atoi(string(match[3]))
		}
		// A date-stamped major model such as claude-opus-4-20250514 is
		// Opus 4, not a fictional version 4.20250514.
		if minor > 99 {
			minor = 0
		}
		if errMajor == nil && errMinor == nil {
			out[claudeVersion{family: string(match[1]), major: major, minor: minor}] = struct{}{}
		}
	}
}

// ClaudeExecutable is the Claude Code binary this machine would run: PATH
// first, then the installer's usual places; "" when none is there.
func ClaudeExecutable(home string) string { return claudeExecutable(home) }

func claudeExecutable(home string) string {
	var candidates []string
	if found, err := exec.LookPath("claude"); err == nil {
		candidates = append(candidates, found)
	}
	candidates = append(candidates,
		filepath.Join(home, ".local", "bin", "claude"),
		filepath.Join(home, ".local", "bin", "claude.exe"),
		filepath.Join(home, "AppData", "Roaming", "npm", "claude.cmd"),
	)
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
	}
	return ""
}

// AntigravityExecutable is the Antigravity CLI (agy) binary this machine would run:
// PATH first, then ~/.local/bin/agy; "" when none is there.
func AntigravityExecutable(home string) string { return antigravityExecutable(home) }

func antigravityExecutable(home string) string {
	var candidates []string
	if found, err := exec.LookPath("agy"); err == nil {
		candidates = append(candidates, found)
	}
	candidates = append(candidates,
		filepath.Join(home, ".local", "bin", "agy"),
		filepath.Join(home, ".local", "bin", "agy.exe"),
	)
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			if runtime.GOOS == "windows" || info.Mode()&0111 != 0 {
				return candidate
			}
		}
	}
	return ""
}

var (
	antigravityModelsMu    sync.Mutex
	antigravityModelsCache []Model
	antigravityModelsTime  time.Time
	antigravityModelsExe   string
	antigravityModelsErr   bool
)

func parseAntigravityModels(output []byte) []Model {
	var models []Model
	lines := strings.Split(string(output), "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 2)
		if len(parts) < 2 {
			continue
		}
		slug := strings.TrimSpace(parts[0])
		if !validAntigravityModelSlug(slug) {
			continue
		}
		name := strings.TrimSpace(parts[1])
		if name == "" {
			name = slug
		}
		models = append(models, Model{
			ID:      slug,
			Name:    name,
			Command: slug,
		})
	}
	return models
}

func validAntigravityModelSlug(raw string) bool {
	if raw == "" || len(raw) > 64 || strings.HasPrefix(raw, "-") {
		return false
	}
	for _, r := range raw {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}

// AntigravityModels queries the models available through the installed CLI.
// An uninstalled or failing CLI returns nil without faking models.
func AntigravityModels(home string) []Model {
	exe := antigravityExecutable(home)
	if exe == "" {
		return nil
	}
	antigravityModelsMu.Lock()
	if exe == antigravityModelsExe {
		if !antigravityModelsErr && time.Since(antigravityModelsTime) < 5*time.Minute && len(antigravityModelsCache) > 0 {
			cached := append([]Model(nil), antigravityModelsCache...)
			antigravityModelsMu.Unlock()
			return cached
		}
		if antigravityModelsErr && time.Since(antigravityModelsTime) < 1*time.Minute {
			antigravityModelsMu.Unlock()
			return nil
		}
	}
	antigravityModelsMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, exe, "models")
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err == nil {
		parsed := parseAntigravityModels(stdout.Bytes())
		if len(parsed) > 0 {
			antigravityModelsMu.Lock()
			antigravityModelsCache = parsed
			antigravityModelsTime = time.Now()
			antigravityModelsExe = exe
			antigravityModelsErr = false
			antigravityModelsMu.Unlock()
			return append([]Model(nil), parsed...)
		}
	}

	antigravityModelsMu.Lock()
	antigravityModelsCache = nil
	antigravityModelsTime = time.Now()
	antigravityModelsExe = exe
	antigravityModelsErr = true
	antigravityModelsMu.Unlock()
	return nil
}
