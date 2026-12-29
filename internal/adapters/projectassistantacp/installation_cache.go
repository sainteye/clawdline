package projectassistantacp

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

type fileStatStamp struct {
	size    int64
	modNano int64
	mode    fs.FileMode
}

func statStamp(path string, lstat bool) (fileStatStamp, bool) {
	var info os.FileInfo
	var err error
	if lstat {
		info, err = os.Lstat(path)
	} else {
		info, err = os.Stat(path)
	}
	if err != nil {
		return fileStatStamp{}, false
	}
	return fileStatStamp{size: info.Size(), modNano: info.ModTime().UnixNano(), mode: info.Mode()}, true
}

type verifiedAdapterSnapshot struct {
	manifestPath  string
	manifestStamp fileStatStamp
	dirStamps     map[string]int64
	fileStamps    map[string]fileStatStamp
	home          string
	account       string
	dirsKey       string
	profileKey    string
	nodeStamp     fileStatStamp
	npmStamp      fileStatStamp
	cliStamp      fileStatStamp
	installation  ClaudeInstallation
}

// adapterVerifyCache keeps the last full SHA-256 verification of this machine's
// single sealed adapter and its probed tools. A hit still checks every cached
// directory mtime, every file's lstat metadata, the entry file digests, and the
// resolved tool executables' stat metadata; any mismatch falls back to the full
// readAdapter verification. Errors are never cached.
type adapterVerifyCache struct {
	mu   sync.Mutex
	last *verifiedAdapterSnapshot
}

func (c *adapterVerifyCache) match(ctx context.Context, state string, spec adapterSpec) (ClaudeInstallation, bool) {
	if ctx.Err() != nil {
		return ClaudeInstallation{}, false
	}
	c.mu.Lock()
	snap := c.last
	c.mu.Unlock()
	if snap == nil {
		return ClaudeInstallation{}, false
	}
	manifest := manifestPath(state, spec)
	if manifest != snap.manifestPath {
		return ClaudeInstallation{}, false
	}
	ms, ok := statStamp(manifest, true)
	if !ok || !ms.mode.IsRegular() || ms != snap.manifestStamp {
		return ClaudeInstallation{}, false
	}
	for dir, wantMod := range snap.dirStamps {
		if ctx.Err() != nil {
			return ClaudeInstallation{}, false
		}
		info, err := os.Lstat(dir)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.ModTime().UnixNano() != wantMod {
			return ClaudeInstallation{}, false
		}
	}
	for path, want := range snap.fileStamps {
		if ctx.Err() != nil {
			return ClaudeInstallation{}, false
		}
		got, ok := statStamp(path, true)
		if !ok || !got.mode.IsRegular() || got != want {
			return ClaudeInstallation{}, false
		}
	}
	// Always re-hash the sealed entry files themselves; they are small and
	// catch same-tick in-place rewrites of the entry points immediately.
	pkg := filepath.Dir(filepath.Dir(snap.installation.Adapter))
	for rel, want := range spec.EntrySHAs {
		actual, err := fileDigest(filepath.Join(pkg, filepath.FromSlash(rel)))
		if err != nil || actual != want {
			return ClaudeInstallation{}, false
		}
	}
	home, account, err := nativeAccount()
	if err != nil || home != snap.home || account != snap.account {
		return ClaudeInstallation{}, false
	}
	dirs := installedToolDirectories(ctx, home)
	if strings.Join(dirs, "\x00") != snap.dirsKey {
		return ClaudeInstallation{}, false
	}
	if strings.Join(profileEnvironment(ctx), "\x00") != snap.profileKey {
		return ClaudeInstallation{}, false
	}
	if got, ok := statStamp(snap.installation.tools.Node, false); !ok || got != snap.nodeStamp {
		return ClaudeInstallation{}, false
	}
	if got, ok := statStamp(snap.installation.tools.NPM, false); !ok || got != snap.npmStamp {
		return ClaudeInstallation{}, false
	}
	if got, ok := statStamp(snap.installation.tools.CLI, false); !ok || got != snap.cliStamp {
		return ClaudeInstallation{}, false
	}
	out := snap.installation
	out.spec = &spec
	out.profileEnv = nil
	if len(snap.installation.Files) > 0 {
		out.Files = make(map[string]string, len(snap.installation.Files))
		for k, v := range snap.installation.Files {
			out.Files[k] = v
		}
	}
	return out, true
}

func (c *adapterVerifyCache) store(ctx context.Context, state string, spec adapterSpec, i ClaudeInstallation) {
	manifest := manifestPath(state, spec)
	ms, ok := statStamp(manifest, true)
	if !ok || !ms.mode.IsRegular() {
		return
	}
	root, err := i.moduleRoot()
	if err != nil {
		return
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return
	}
	dirStamps := map[string]int64{}
	fileStamps := make(map[string]fileStatStamp, len(i.Files))
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		info, e := os.Lstat(path)
		if e != nil {
			return e
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fs.ErrInvalid
		}
		if info.IsDir() {
			dirStamps[path] = info.ModTime().UnixNano()
			return nil
		}
		name, _ := filepath.Rel(root, path)
		if name == ".package-lock.json" {
			return nil
		}
		if !info.Mode().IsRegular() {
			return fs.ErrInvalid
		}
		fileStamps[path] = fileStatStamp{size: info.Size(), modNano: info.ModTime().UnixNano(), mode: info.Mode()}
		return nil
	})
	if err != nil || len(fileStamps) != len(i.Files) {
		return
	}
	home, account, err := nativeAccount()
	if err != nil {
		return
	}
	ns, ok1 := statStamp(i.tools.Node, false)
	npms, ok2 := statStamp(i.tools.NPM, false)
	cs, ok3 := statStamp(i.tools.CLI, false)
	if !ok1 || !ok2 || !ok3 {
		return
	}
	dirs := installedToolDirectories(ctx, home)
	saved := i
	saved.profileEnv = nil
	saved.Files = make(map[string]string, len(i.Files))
	for k, v := range i.Files {
		saved.Files[k] = v
	}
	snap := &verifiedAdapterSnapshot{
		manifestPath:  manifest,
		manifestStamp: ms,
		dirStamps:     dirStamps,
		fileStamps:    fileStamps,
		home:          home,
		account:       account,
		dirsKey:       strings.Join(dirs, "\x00"),
		profileKey:    strings.Join(slices.Clone(profileEnvironment(ctx)), "\x00"),
		nodeStamp:     ns,
		npmStamp:      npms,
		cliStamp:      cs,
		installation:  saved,
	}
	c.mu.Lock()
	c.last = snap
	c.mu.Unlock()
}

func (c *adapterVerifyCache) readAdapter(ctx context.Context, state string, spec adapterSpec) (ClaudeInstallation, error) {
	if hit, ok := c.match(ctx, state, spec); ok {
		return hit, nil
	}
	i, err := readAdapter(ctx, state, spec)
	if err != nil {
		return i, err
	}
	c.store(ctx, state, spec, i)
	return i, nil
}

func (c *adapterVerifyCache) ensureAdapter(ctx context.Context, state string, spec adapterSpec) (ClaudeInstallation, error) {
	if hit, ok := c.match(ctx, state, spec); ok {
		return hit, nil
	}
	i, err := ensureAdapter(ctx, state, spec)
	if err != nil {
		return i, err
	}
	c.store(ctx, state, spec, i)
	return i, nil
}
