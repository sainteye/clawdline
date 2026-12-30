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

type symlinkFileStamp struct {
	lstat      fileStatStamp
	linkTarget string
	resolved   string
	targetStat fileStatStamp
}

type toolCandidateStamp struct {
	path       string
	exists     bool
	lstat      fileStatStamp
	resolved   string
	targetStat fileStatStamp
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

func captureToolCandidate(path string) toolCandidateStamp {
	ls, ok := statStamp(path, true)
	if !ok {
		return toolCandidateStamp{path: path, exists: false}
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return toolCandidateStamp{path: path, exists: true, lstat: ls}
	}
	ts, _ := statStamp(resolved, false)
	return toolCandidateStamp{path: path, exists: true, lstat: ls, resolved: resolved, targetStat: ts}
}

func captureToolWatch(dirs []string, spec adapterSpec, t nativeTools) ([]toolCandidateStamp, bool) {
	var watch []toolCandidateStamp
	nodeFound, npmFound, cliFound := false, false, false
	for _, d := range dirs {
		if !nodeFound {
			nodeCand := captureToolCandidate(filepath.Join(d, "node"))
			watch = append(watch, nodeCand)
			if nodeCand.exists && nodeCand.resolved == t.Node {
				nodeFound = true
			}
		}
		if !npmFound {
			npmCand := captureToolCandidate(filepath.Join(d, "npm"))
			watch = append(watch, npmCand)
			if npmCand.exists && npmCand.path == t.NPM {
				npmFound = true
			}
		}
		if nodeFound && npmFound {
			break
		}
	}
	for _, d := range dirs {
		cliCand := captureToolCandidate(filepath.Join(d, spec.CLI))
		watch = append(watch, cliCand)
		if cliCand.exists && cliCand.resolved == t.CLI {
			cliFound = true
			break
		}
	}
	return watch, nodeFound && npmFound && cliFound
}

type verifiedAdapterSnapshot struct {
	manifestPath  string
	manifestStamp fileStatStamp
	root          string
	dirStamps     map[string]int64
	fileStamps    map[string]fileStatStamp
	symlinkStamps map[string]symlinkFileStamp
	home          string
	account       string
	dirsKey       string
	profileKey    string
	toolWatch     []toolCandidateStamp
	installation  ClaudeInstallation
}

// adapterVerifyCache keeps the last full verification of this machine's single
// sealed adapter and its probed tools for read-only Capabilities probes. Open
// still runs full uncached SHA-256 verification before launching any process.
// A hit checks the manifest, moduleRoot symlink resolution, every directory
// mtime, every file's lstat metadata, the sealed entry file digests, and every
// PATH candidate up to the chosen node/npm/cli launchers (including symlinks).
// Any mismatch or verification error invalidates the cache and falls back to
// full verification.
type adapterVerifyCache struct {
	mu   sync.Mutex
	last *verifiedAdapterSnapshot
}

func (c *adapterVerifyCache) clear() {
	c.mu.Lock()
	c.last = nil
	c.mu.Unlock()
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
	rawRoot, err := snap.installation.moduleRoot()
	if err != nil {
		return ClaudeInstallation{}, false
	}
	resolvedRoot, err := filepath.EvalSymlinks(rawRoot)
	if err != nil || resolvedRoot != snap.root {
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
	for path, want := range snap.symlinkStamps {
		if ctx.Err() != nil {
			return ClaudeInstallation{}, false
		}
		gotLink, ok := statStamp(path, true)
		if !ok || gotLink.mode&os.ModeSymlink == 0 || gotLink != want.lstat {
			return ClaudeInstallation{}, false
		}
		linkTarget, err := os.Readlink(path)
		if err != nil || linkTarget != want.linkTarget {
			return ClaudeInstallation{}, false
		}
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil || resolved != want.resolved {
			return ClaudeInstallation{}, false
		}
		gotTarget, ok := statStamp(resolved, true)
		if !ok || !gotTarget.mode.IsRegular() || gotTarget != want.targetStat {
			return ClaudeInstallation{}, false
		}
	}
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
	for _, want := range snap.toolWatch {
		if captureToolCandidate(want.path) != want {
			return ClaudeInstallation{}, false
		}
	}
	if _, ok := statStamp(snap.installation.tools.Node, false); !ok {
		return ClaudeInstallation{}, false
	}
	if _, ok := statStamp(snap.installation.tools.CLI, false); !ok {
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

// store records a snapshot only after re-verifying every file's lstat metadata
// tightly around its sealed SHA-256 digest in one walk, preventing TOCTOU drift
// between hashing and metadata capture. It also refuses to cache if the
// manifest changed during verification or if the chosen tool binaries no longer
// match PATH resolution (e.g. during a concurrent CLI auto-update).
func (c *adapterVerifyCache) store(ctx context.Context, state string, spec adapterSpec, i ClaudeInstallation, manifestBefore fileStatStamp, hadManifestBefore bool) {
	manifest := manifestPath(state, spec)
	ms, ok := statStamp(manifest, true)
	if !ok || !ms.mode.IsRegular() {
		return
	}
	if hadManifestBefore && ms != manifestBefore {
		return
	}
	rawRoot, err := i.moduleRoot()
	if err != nil {
		return
	}
	root, err := filepath.EvalSymlinks(rawRoot)
	if err != nil {
		return
	}
	dirStamps := map[string]int64{}
	fileStamps := make(map[string]fileStatStamp, len(i.Files))
	symlinkStamps := map[string]symlinkFileStamp{}
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if walkErr != nil {
			return walkErr
		}
		before, ok := statStamp(path, true)
		if !ok {
			return fs.ErrInvalid
		}
		if before.mode.IsDir() {
			dirStamps[path] = before.modNano
			return nil
		}
		name, _ := filepath.Rel(root, path)
		if name == ".package-lock.json" {
			return nil
		}
		wantDigest, sealed := i.Files[path]
		if !sealed {
			return fs.ErrInvalid
		}
		if before.mode&os.ModeSymlink != 0 {
			linkTarget, err := os.Readlink(path)
			if err != nil {
				return fs.ErrInvalid
			}
			resolved, err := filepath.EvalSymlinks(path)
			if err != nil {
				return fs.ErrInvalid
			}
			rel, err := filepath.Rel(root, resolved)
			if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return fs.ErrInvalid
			}
			targetBefore, ok := statStamp(resolved, true)
			if !ok || !targetBefore.mode.IsRegular() {
				return fs.ErrInvalid
			}
			gotDigest, err := fileDigest(resolved)
			if err != nil || gotDigest != wantDigest {
				return fs.ErrInvalid
			}
			afterLink, ok := statStamp(path, true)
			if !ok || afterLink != before {
				return fs.ErrInvalid
			}
			afterLinkTarget, err := os.Readlink(path)
			if err != nil || afterLinkTarget != linkTarget {
				return fs.ErrInvalid
			}
			afterTarget, ok := statStamp(resolved, true)
			if !ok || afterTarget != targetBefore {
				return fs.ErrInvalid
			}
			symlinkStamps[path] = symlinkFileStamp{
				lstat:      before,
				linkTarget: linkTarget,
				resolved:   resolved,
				targetStat: targetBefore,
			}
			return nil
		}
		if !before.mode.IsRegular() {
			return fs.ErrInvalid
		}
		gotDigest, err := fileDigest(path)
		if err != nil || gotDigest != wantDigest {
			return fs.ErrInvalid
		}
		after, ok := statStamp(path, true)
		if !ok || after != before {
			return fs.ErrInvalid
		}
		fileStamps[path] = before
		return nil
	})
	if err != nil || len(fileStamps)+len(symlinkStamps) != len(i.Files) {
		return
	}
	home, account, err := nativeAccount()
	if err != nil {
		return
	}
	dirs := installedToolDirectories(ctx, home)
	watch, watchOK := captureToolWatch(dirs, spec, i.tools)
	if !watchOK {
		return
	}
	if msAfter, ok := statStamp(manifest, true); !ok || msAfter != ms {
		return
	}
	saved := i
	saved.profileEnv = nil
	saved.Files = make(map[string]string, len(i.Files))
	for k, v := range i.Files {
		saved.Files[k] = v
	}
	snap := &verifiedAdapterSnapshot{
		manifestPath:  manifest,
		manifestStamp: ms,
		root:          root,
		dirStamps:     dirStamps,
		fileStamps:    fileStamps,
		symlinkStamps: symlinkStamps,
		home:          home,
		account:       account,
		dirsKey:       strings.Join(dirs, "\x00"),
		profileKey:    strings.Join(slices.Clone(profileEnvironment(ctx)), "\x00"),
		toolWatch:     watch,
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
	manifestBefore, hadBefore := statStamp(manifestPath(state, spec), true)
	i, err := readAdapter(ctx, state, spec)
	if err != nil {
		c.clear()
		return i, err
	}
	c.store(ctx, state, spec, i, manifestBefore, hadBefore)
	return i, nil
}

func (c *adapterVerifyCache) ensureAdapter(ctx context.Context, state string, spec adapterSpec) (ClaudeInstallation, error) {
	if hit, ok := c.match(ctx, state, spec); ok {
		return hit, nil
	}
	manifestBefore, hadBefore := statStamp(manifestPath(state, spec), true)
	i, err := ensureAdapter(ctx, state, spec)
	if err != nil {
		c.clear()
		return i, err
	}
	c.store(ctx, state, spec, i, manifestBefore, hadBefore)
	return i, nil
}
