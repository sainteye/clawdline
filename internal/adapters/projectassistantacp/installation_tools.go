package projectassistantacp

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// Following CodyNC, a Bot uses the Claude Code and Node the person already
// installed; Claude Code updates itself, so only a supported floor is checked.
// The ACP adapter is the one part Clawdline supplies: its lockfile ships in
// the binary, npm installs exactly that tree, and the tree digest seals it.
const (
	MinimumClaudeCLIVersion = "2.1.323"
	MinimumNodeVersion      = "22.0.0"
	// claudeAdapterTreeSHA is adapterTreeDigest of the tree `npm ci
	// --omit=dev --omit=optional --ignore-scripts` builds from the bundled
	// lockfile. The optional platform package would carry a second Claude
	// binary; the person's own CLI is used instead.
	claudeAdapterTreeSHA = "af65d60f6040c8f2f19791a3381c300391f54a481cfc1524c83289cc7d919f83"

	// The Codex adapter, driving the person's codex 0.166.0 or newer.
	CodexAdapterVersion    = "2.6.0"
	MinimumCodexCLIVersion = "0.166.0"
	codexAdapterTreeSHA    = "e568140f7e0b4672565802ed68cea1cc1660b41a8af19a43b4f207cdca3e6320"
	codexEntrySHA          = "733b7521c2a437a34ed016d45a6f46bebff2bac123a172467574ee827db98b99"
)

//go:embed assets/claude-agent-acp/package.json assets/claude-agent-acp/package-lock.json assets/codex-acp/package.json assets/codex-acp/package-lock.json
var claudeAdapterAssets embed.FS

// adapterSpec is one ACP adapter Clawdline supplies and the person's CLI it
// drives. Both adapters are installed and sealed the same way.
type adapterSpec struct {
	Name      string            // package directory under @agentclientprotocol
	Version   string            // the supplied adapter version
	TreeSHA   string            // adapterTreeDigest of `npm ci --omit=optional`
	EntrySHAs map[string]string // files below the package directory with their own digest
	CLI       string            // the person's CLI executable name
	CLIFloor  string            // the oldest CLI version the adapter supports
	Manifest  string            // state file recording the seal
}

var claudeSpec = adapterSpec{Name: "claude-agent-acp", Version: ClaudeAdapterVersion, TreeSHA: claudeAdapterTreeSHA,
	EntrySHAs: map[string]string{"dist/index.js": claudeEntrySHA, "dist/v1/acp-agent.js": claudeAgentSHA},
	CLI:       "claude", CLIFloor: MinimumClaudeCLIVersion, Manifest: "claude-installation.json"}

// codexSpec: codex-acp bundles its code in dist/index.js and starts the
// person's codex through CODEX_PATH. Its @openai/codex dependency stays
// without the optional platform binaries.
var codexSpec = adapterSpec{Name: "codex-acp", Version: CodexAdapterVersion, TreeSHA: codexAdapterTreeSHA,
	EntrySHAs: map[string]string{"dist/index.js": codexEntrySHA},
	CLI:       "codex", CLIFloor: MinimumCodexCLIVersion, Manifest: "codex-installation.json"}

func (a adapterSpec) dir(state string) string {
	return filepath.Join(state, "project-assistants", "adapters", a.Name+"-"+a.Version)
}

func (a adapterSpec) entry(dir string) string {
	return filepath.Join(dir, "node_modules", "@agentclientprotocol", a.Name, "dist", "index.js")
}

// nativeTools are the person's executables found for one execution. Paths
// are resolved through links, so a launcher that Claude Code repoints after an
// update is followed on the next start.
type nativeTools struct {
	Node, NPM, CLI          string
	NodeVersion, CLIVersion string
}

var versionPattern = regexp.MustCompile(`(\d+)\.(\d+)\.(\d+)`)

func parseVersion(text string) ([3]int, bool) {
	var v [3]int
	m := versionPattern.FindStringSubmatch(text)
	if m == nil {
		return v, false
	}
	for i := range v {
		n, e := strconv.Atoi(m[i+1])
		if e != nil {
			return v, false
		}
		v[i] = n
	}
	return v, true
}

func versionAtLeast(have, floor string) bool {
	h, ok := parseVersion(have)
	f, okFloor := parseVersion(floor)
	if !ok || !okFloor {
		return false
	}
	for i := range h {
		if h[i] != f[i] {
			return h[i] > f[i]
		}
	}
	return true
}

// probeVersion runs `<path> --version` with a fixed environment, a bounded
// time and bounded output. It is a local process observation, not a login or
// model request.
func probeVersion(ctx context.Context, path string, env []string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(capacity.MaximumBotToolProbeMilliseconds)*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "--version")
	cmd.Env, cmd.Stdin = env, nil
	var out bytes.Buffer
	limited := &limitedBuffer{b: &out, left: capacity.MaximumBotToolProbeBytes}
	cmd.Stdout = limited
	if e := cmd.Run(); e != nil {
		return "", e
	}
	if limited.over {
		return "", errors.New("version output over its bound")
	}
	v, ok := parseVersion(out.String())
	if !ok {
		return "", errors.New("no version")
	}
	return strconv.Itoa(v[0]) + "." + strconv.Itoa(v[1]) + "." + strconv.Itoa(v[2]), nil
}

type limitedBuffer struct {
	b    *bytes.Buffer
	left int
	over bool
}

func (w *limitedBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if len(p) > w.left {
		p, w.over = p[:w.left], true
	}
	w.left -= len(p)
	w.b.Write(p)
	return n, nil
}

func executable(path string) (string, bool) {
	resolved, e := filepath.EvalSymlinks(path)
	if e != nil || !filepath.IsAbs(resolved) {
		return "", false
	}
	info, e := os.Stat(resolved)
	if e != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return "", false
	}
	return resolved, true
}

// SearchDirectories is where the person's tools are looked for. Hermetic test
// binaries replace it before any test runs so that no test can find, probe or
// run npm from a developer's real installation.
var SearchDirectories = toolDirectories

type toolPathKey struct{}

func withToolPath(ctx context.Context, resolver ports.BotShellEnvironment) context.Context {
	if resolver == nil {
		return ctx
	}
	if path := resolver.Path(ctx); path != "" {
		return context.WithValue(ctx, toolPathKey{}, path)
	}
	return ctx
}

func nativeToolPath(ctx context.Context, first string) string {
	path, _ := ctx.Value(toolPathKey{}).(string)
	if path == "" {
		path = nativePath
	}
	if first != "" {
		return first + string(os.PathListSeparator) + path
	}
	return path
}

func installedToolDirectories(ctx context.Context, home string) []string {
	path, _ := ctx.Value(toolPathKey{}).(string)
	dirs := filepath.SplitList(path)
	seen := make(map[string]bool, len(dirs))
	for _, dir := range dirs {
		seen[dir] = true
	}
	for _, dir := range SearchDirectories(home) {
		if !seen[dir] {
			dirs = append(dirs, dir)
			seen[dir] = true
		}
	}
	return dirs
}

// toolDirectories lists where installers put these programs. The daemon may
// start from launchd with a minimal PATH, so the common per-user locations are
// named explicitly; the person's PATH, when present, comes first.
func toolDirectories(home string) []string {
	var out []string
	out = append(out, filepath.SplitList(os.Getenv("PATH"))...)
	out = append(out, filepath.Join(home, ".local", "bin"), filepath.Join(home, ".claude", "local"),
		"/opt/homebrew/bin", "/usr/local/bin", filepath.Join(home, ".volta", "bin"))
	// Version managers keep one directory per version; prefer the newest.
	for _, pattern := range []string{
		filepath.Join(home, ".nvm", "versions", "node", "*", "bin"),
		filepath.Join(home, ".local", "share", "mise", "installs", "node", "*", "bin"),
		filepath.Join(home, ".asdf", "installs", "nodejs", "*", "bin"),
		filepath.Join(home, ".local", "share", "fnm", "node-versions", "*", "installation", "bin"),
	} {
		found, _ := filepath.Glob(pattern)
		sort.Slice(found, func(i, j int) bool {
			a, _ := parseVersion(found[i])
			b, _ := parseVersion(found[j])
			for k := range a {
				if a[k] != b[k] {
					return a[k] > b[k]
				}
			}
			return found[i] > found[j]
		})
		out = append(out, found...)
	}
	out = append(out, "/usr/bin", "/bin")
	seen := map[string]bool{}
	var unique []string
	for _, d := range out {
		if d == "" || !filepath.IsAbs(d) || seen[d] {
			continue
		}
		seen[d] = true
		unique = append(unique, d)
	}
	return unique
}

// findTools chooses the first Node with its npm and the first Claude Code
// that meet the supported floors. A program below its floor is reported as
// unsupported rather than silently skipped when nothing better exists.
func findTools(ctx context.Context, home, user string, dirs []string) (nativeTools, error) {
	return findToolsFor(ctx, home, user, dirs, claudeSpec)
}

func findToolsFor(ctx context.Context, home, user string, dirs []string, spec adapterSpec) (nativeTools, error) {
	var t nativeTools
	env := func(dir string) []string {
		return append([]string{"HOME=" + home, "USER=" + user, "PATH=" + nativeToolPath(ctx, dir), "LANG=C", "LC_ALL=C"}, profileEnvironment(ctx)...)
	}
	nodeOld, cliOld := false, false
	for _, d := range dirs {
		if t.Node != "" {
			break
		}
		node, ok := executable(filepath.Join(d, "node"))
		if !ok {
			continue
		}
		if _, ok := executable(filepath.Join(d, "npm")); !ok {
			continue
		}
		v, e := probeVersion(ctx, node, env(d))
		if e != nil {
			continue
		}
		if !versionAtLeast(v, MinimumNodeVersion) {
			nodeOld = true
			continue
		}
		t.Node, t.NPM, t.NodeVersion = node, filepath.Join(d, "npm"), v
	}
	for _, d := range dirs {
		if t.CLI != "" {
			break
		}
		cli, ok := executable(filepath.Join(d, spec.CLI))
		if !ok {
			continue
		}
		// A CLI may be a Node script (codex from npm): its launcher's directory
		// and the chosen Node's directory both stay on PATH.
		dir := d
		if t.Node != "" {
			dir += string(os.PathListSeparator) + filepath.Dir(t.Node)
		}
		v, e := probeVersion(ctx, cli, env(dir))
		if e != nil {
			continue
		}
		if !versionAtLeast(v, spec.CLIFloor) {
			cliOld = true
			continue
		}
		t.CLI, t.CLIVersion = cli, v
	}
	if e := ctx.Err(); e != nil {
		return t, e
	}
	switch {
	case t.Node == "" && nodeOld:
		return t, refusal(pa.ProviderVersionUnsupported, "native_node_version")
	case t.Node == "":
		return t, refusal(pa.CLINotInstalled, "native_node")
	case t.CLI == "" && cliOld:
		return t, refusal(pa.ProviderVersionUnsupported, "native_cli_version")
	case t.CLI == "":
		return t, refusal(pa.CLINotInstalled, "native_cli")
	}
	return t, nil
}

// adapterTreeDigest is one digest over every file below a node_modules root,
// by relative path and content. npm's own `.package-lock.json` cache record
// is excluded; it is regenerated and is not imported by the adapter.
func adapterTreeDigest(ctx context.Context, root string) (string, map[string]string, error) {
	files := map[string]string{}
	var rows []string
	root, e := filepath.EvalSymlinks(root)
	if e != nil {
		return "", nil, refusal(pa.AdapterNotFound, "native_dependencies")
	}
	e = filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		if walkErr != nil {
			return refusal(pa.AdapterNotFound, "native_dependencies")
		}
		if d.IsDir() {
			return nil
		}
		resolved, e := filepath.EvalSymlinks(path)
		if e != nil {
			return refusal(pa.Invalid, "native_dependency_link")
		}
		rel, e := filepath.Rel(root, resolved)
		if e != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return refusal(pa.ScopeDenied, "native_dependency_link")
		}
		name, _ := filepath.Rel(root, path)
		if name == ".package-lock.json" {
			return nil
		}
		digest, e := fileDigest(path)
		if e != nil {
			return e
		}
		files[path] = digest
		rows = append(rows, filepath.ToSlash(name)+"\x00"+digest)
		return nil
	})
	if e != nil {
		return "", nil, e
	}
	sort.Strings(rows)
	sum := sha256.Sum256([]byte(strings.Join(rows, "\n")))
	return hex.EncodeToString(sum[:]), files, nil
}

func adapterDirectory(state string) string { return claudeSpec.dir(state) }

func adapterEntry(dir string) string { return claudeSpec.entry(dir) }

var provisionLock sync.Mutex

// installAdapter returns the sealed adapter directory, building it with the
// person's npm from the bundled lockfile when absent or changed. Scripts and
// optional packages are not installed; the npm cache is private to the build
// and removed with it. A build that does not reproduce the digest is removed.
func installAdapter(ctx context.Context, state string, t nativeTools, home, user string) (string, error) {
	return installAdapterFor(ctx, state, t, home, user, claudeSpec)
}

func installAdapterFor(ctx context.Context, state string, t nativeTools, home, user string, spec adapterSpec) (string, error) {
	provisionLock.Lock()
	defer provisionLock.Unlock()
	dir := spec.dir(state)
	if digest, _, e := adapterTreeDigest(ctx, filepath.Join(dir, "node_modules")); e == nil && digest == spec.TreeSHA {
		recordAndPruneAdapterManifestLocked(filepath.Dir(dir), spec.Name, filepath.Base(dir))
		return dir, nil
	}
	if e := ctx.Err(); e != nil {
		return "", e
	}
	parent := filepath.Dir(dir)
	if e := os.MkdirAll(parent, 0700); e != nil {
		return "", refusal(pa.Invalid, "native_state")
	}
	build, e := os.MkdirTemp(parent, ".build-")
	if e != nil {
		return "", refusal(pa.Invalid, "native_state")
	}
	defer os.RemoveAll(build)
	for _, name := range []string{"package.json", "package-lock.json"} {
		data, e := claudeAdapterAssets.ReadFile("assets/" + spec.Name + "/" + name)
		if e != nil || os.WriteFile(filepath.Join(build, name), data, 0600) != nil {
			return "", refusal(pa.Invalid, "native_state")
		}
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(capacity.MaximumBotAdapterInstallSeconds)*time.Second)
	defer cancel()
	cache := filepath.Join(build, ".npm-cache")
	cmd := exec.CommandContext(ctx, t.NPM, "ci", "--ignore-scripts", "--omit=dev", "--omit=optional",
		"--no-audit", "--no-fund", "--loglevel=error", "--cache", cache)
	cmd.Dir = build
	cmd.Env = []string{"HOME=" + home, "USER=" + user, "PATH=" + nativeToolPath(ctx, filepath.Dir(t.Node)),
		"LANG=C", "LC_ALL=C", "TMPDIR=" + build, "npm_config_update_notifier=false"}
	var stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = nil, &limitedBuffer{b: &stderr, left: capacity.MaximumBotStderrBytes}
	if e := cmd.Run(); e != nil {
		if ctx.Err() != nil {
			return "", refusal(pa.AdapterNotFound, "native_adapter_install_timeout")
		}
		return "", refusal(pa.AdapterNotFound, "native_adapter_install")
	}
	_ = os.RemoveAll(cache)
	digest, _, e := adapterTreeDigest(ctx, filepath.Join(build, "node_modules"))
	if e != nil {
		return "", e
	}
	if digest != spec.TreeSHA {
		return "", refusal(pa.ProviderVersionUnsupported, "native_adapter_digest")
	}
	_ = os.RemoveAll(dir)
	if e := os.Rename(build, dir); e != nil {
		return "", refusal(pa.Invalid, "native_state")
	}
	recordAndPruneAdapterManifestLocked(parent, spec.Name, filepath.Base(dir))
	return dir, nil
}

const adapterManifestFileName = "manifest.json"

type adapterVersionRecord struct {
	Active   string   `json:"active"`
	Previous []string `json:"previous,omitempty"`
}

type adapterVersionManifest struct {
	Adapters map[string]adapterVersionRecord `json:"adapters"`
}

// recordAndPruneAdapterManifestLocked records the active sealed adapter
// directory in manifest.json inside os.Root and removes older versions for the
// same adapter name beyond AdapterPreviousVersionsKeptLimit. Callers must hold
// provisionLock. Corrupted or unwritable manifests abort pruning safely, and
// first-time upgrades seed previous from the newest existing sibling version.
func recordAndPruneAdapterManifestLocked(parent, name, activeBase string) {
	if parent == "" || name == "" || activeBase == "" {
		return
	}
	info, err := os.Lstat(parent)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return
	}
	rootDir, err := os.OpenRoot(parent)
	if err != nil {
		return
	}
	defer rootDir.Close()

	manifest := adapterVersionManifest{Adapters: map[string]adapterVersionRecord{}}
	if raw, ok, err := readRootRegularFile(rootDir, adapterManifestFileName, 64<<10); err != nil {
		return
	} else if ok {
		if err := json.Unmarshal(raw, &manifest); err != nil {
			return
		}
		if manifest.Adapters == nil {
			manifest.Adapters = map[string]adapterVersionRecord{}
		}
	}

	dirFile, err := rootDir.Open(".")
	if err != nil {
		return
	}
	entries, err := dirFile.ReadDir(-1)
	_ = dirFile.Close()
	if err != nil {
		return
	}
	prefix := name + "-"

	rec := manifest.Adapters[name]
	if rec.Active == "" {
		// First upgrade onto manifest tracking: seed rollback copies from the
		// newest existing sibling directories so the prior version is never wiped.
		rec.Previous = newestExistingSiblingDirs(rootDir, entries, prefix, activeBase, AdapterPreviousVersionsKeptLimit)
	} else if rec.Active != activeBase {
		nextPrev := []string{rec.Active}
		for _, prev := range rec.Previous {
			if prev != "" && prev != activeBase && prev != rec.Active {
				nextPrev = append(nextPrev, prev)
			}
		}
		if len(nextPrev) > AdapterPreviousVersionsKeptLimit {
			nextPrev = nextPrev[:AdapterPreviousVersionsKeptLimit]
		}
		rec.Previous = nextPrev
	}
	rec.Active = activeBase
	manifest.Adapters[name] = rec

	encoded, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil || writeRootFileAtomic(rootDir, adapterManifestFileName, append(encoded, '\n')) != nil {
		return
	}

	keep := map[string]bool{activeBase: true}
	for _, prev := range rec.Previous {
		if prev != "" {
			keep[prev] = true
		}
	}
	for _, entry := range entries {
		entryName := entry.Name()
		if !strings.HasPrefix(entryName, prefix) || keep[entryName] {
			continue
		}
		st, err := rootDir.Lstat(entryName)
		if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			continue
		}
		_ = rootDir.RemoveAll(entryName)
	}
}

func newestExistingSiblingDirs(rootDir *os.Root, entries []os.DirEntry, prefix, activeBase string, limit int) []string {
	if limit <= 0 {
		return nil
	}
	type sibling struct {
		name  string
		mtime int64
	}
	var list []sibling
	for _, entry := range entries {
		n := entry.Name()
		if !strings.HasPrefix(n, prefix) || n == activeBase {
			continue
		}
		st, err := rootDir.Lstat(n)
		if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			continue
		}
		list = append(list, sibling{name: n, mtime: st.ModTime().UnixNano()})
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].mtime == list[j].mtime {
			return list[i].name > list[j].name
		}
		return list[i].mtime > list[j].mtime
	})
	if len(list) > limit {
		list = list[:limit]
	}
	out := make([]string, 0, len(list))
	for _, s := range list {
		out = append(out, s.name)
	}
	return out
}

func readRootRegularFile(rootDir *os.Root, name string, maxBytes int64) ([]byte, bool, error) {
	st, err := rootDir.Lstat(name)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, err
	}
	if !st.Mode().IsRegular() {
		return nil, false, errors.New("manifest is not a regular file")
	}
	f, err := rootDir.Open(name)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(st, opened) {
		return nil, false, errors.New("manifest identity changed")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil || int64(len(data)) > maxBytes {
		return nil, false, errors.New("manifest unreadable or oversized")
	}
	return data, true, nil
}

func writeRootFileAtomic(rootDir *os.Root, name string, data []byte) error {
	if st, err := rootDir.Lstat(name); err == nil && !st.Mode().IsRegular() {
		return errors.New("manifest destination is not a regular file")
	}
	var rnd [8]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return err
	}
	tmpName := "." + name + ".tmp-" + hex.EncodeToString(rnd[:])
	f, err := rootDir.OpenFile(tmpName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = rootDir.Remove(tmpName)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = rootDir.Remove(tmpName)
		return err
	}
	if err := f.Close(); err != nil {
		_ = rootDir.Remove(tmpName)
		return err
	}
	if err := rootDir.Rename(tmpName, name); err != nil {
		_ = rootDir.Remove(tmpName)
		return err
	}
	return nil
}
