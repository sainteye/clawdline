package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const devOwnerFileName = "owner.json"

type devScratchOwner struct {
	CommonDir string `json:"common_dir"`
	Src       string `json:"src"`
	Commit    string `json:"commit"`
	PID       int    `json:"pid"`
	CreatedAt int64  `json:"created_at"`
}

func gitCommonDir(top string) string {
	raw, err := gitOutput(top, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(raw); err == nil {
		return resolved
	}
	return filepath.Clean(raw)
}

func writeDevScratchOwner(scratch, commonDir, src, commit string) {
	if scratch == "" || commonDir == "" {
		return
	}
	raw, err := json.Marshal(devScratchOwner{
		CommonDir: commonDir,
		Src:       src,
		Commit:    commit,
		PID:       os.Getpid(),
		CreatedAt: time.Now().Unix(),
	})
	if err != nil {
		return
	}
	_ = os.WriteFile(filepath.Join(scratch, devOwnerFileName), raw, 0o600)
}

// reclaimStaleDevScratches cleans orphaned clawdline-dev-* directories under
// baseDir (default os.TempDir()) belonging to top's Git common-dir whose owning
// process is provably dead and whose detached worktree is clean.
func reclaimStaleDevScratches(top, baseDir string) int {
	commonDir := gitCommonDir(top)
	if commonDir == "" {
		return 0
	}
	if baseDir == "" {
		baseDir = os.TempDir()
	}
	entries, err := os.ReadDir(baseDir)
	if err != nil {
		return 0
	}
	reclaimed := 0
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, "clawdline-dev-") {
			continue
		}
		scratch := filepath.Join(baseDir, name)
		st, err := os.Lstat(scratch)
		if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			continue
		}
		ownerPath := filepath.Join(scratch, devOwnerFileName)
		ost, err := os.Lstat(ownerPath)
		if err != nil || !ost.Mode().IsRegular() {
			continue
		}
		raw, err := os.ReadFile(ownerPath)
		if err != nil {
			continue
		}
		var meta devScratchOwner
		if json.Unmarshal(raw, &meta) != nil || meta.CommonDir != commonDir || meta.PID <= 0 || meta.PID == os.Getpid() {
			continue
		}
		if !devProcessGone(meta.PID) {
			continue
		}
		src := filepath.Join(scratch, "src")
		if _, err := os.Lstat(src); err == nil {
			statusOut, err := exec.Command("git", "-C", src, "status", "--porcelain").Output()
			if err != nil || strings.TrimSpace(string(statusOut)) != "" {
				continue
			}
			if err := exec.Command("git", "-C", top, "worktree", "remove", src).Run(); err != nil {
				continue
			}
		}
		if err := os.RemoveAll(scratch); err == nil {
			reclaimed++
		}
	}
	return reclaimed
}
