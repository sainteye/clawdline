package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/resourcefs"
)

type rootAssignmentEntry struct {
	ID       string `json:"id"`
	Bytes    int64  `json:"bytes"`
	Files    int    `json:"files"`
	Modified string `json:"modified_at"`
	Closed   bool   `json:"closed"`
}

func inspectRootAssignments(stdout, stderr io.Writer, stateDir string) int {
	base := filepath.Join(stateDir, "root-assignments")
	info, err := os.Lstat(base)
	if err != nil {
		if os.IsNotExist(err) {
			fmt.Fprintln(stdout, "root-assignments: empty (0 directories, 0 bytes)")
			return 0
		}
		fmt.Fprintf(stderr, "inspect-root-assignments: %v\n", err)
		return 1
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		fmt.Fprintf(stderr, "inspect-root-assignments: %s is not a regular directory\n", base)
		return 1
	}
	entries, err := os.ReadDir(base)
	if err != nil {
		fmt.Fprintf(stderr, "inspect-root-assignments: %v\n", err)
		return 1
	}
	var list []rootAssignmentEntry
	var totalBytes int64
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		full := filepath.Join(base, name)
		st, err := os.Lstat(full)
		if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			continue
		}
		bytes, files := measureDirShallowSafe(full)
		closed := hasClosedRootAssignmentReceipt(full)
		list = append(list, rootAssignmentEntry{
			ID:       name,
			Bytes:    bytes,
			Files:    files,
			Modified: st.ModTime().UTC().Format(time.RFC3339),
			Closed:   closed,
		})
		totalBytes += bytes
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].Bytes == list[j].Bytes {
			return list[i].ID < list[j].ID
		}
		return list[i].Bytes > list[j].Bytes
	})
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(map[string]any{
		"root":        base,
		"count":       len(list),
		"total_bytes": totalBytes,
		"items":       list,
	})
	return 0
}

func reclaimRootAssignment(stdout, stderr io.Writer, stateDir string, args []string) int {
	apply := false
	var id string
	for _, a := range args {
		switch a {
		case "--apply":
			apply = true
		case "--dry-run":
			apply = false
		default:
			if strings.HasPrefix(a, "-") || id != "" {
				fmt.Fprintln(stderr, "usage: clawdline resources reclaim-root-assignment <id> [--dry-run|--apply]")
				return 2
			}
			id = a
		}
	}
	if id == "" || id == "." || id == ".." || filepath.Base(id) != id || strings.ContainsAny(id, `/\`) {
		fmt.Fprintln(stderr, "usage: clawdline resources reclaim-root-assignment <id> [--dry-run|--apply]")
		return 2
	}
	base := filepath.Join(stateDir, "root-assignments")
	target := filepath.Join(base, id)
	st, err := os.Lstat(target)
	if err != nil {
		fmt.Fprintf(stderr, "reclaim-root-assignment: %v\n", err)
		return 1
	}
	if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		fmt.Fprintf(stderr, "reclaim-root-assignment: refusing non-directory or symlink %s\n", id)
		return 1
	}
	bytes, files := measureDirShallowSafe(target)
	if !apply {
		fmt.Fprintf(stdout, "dry-run: would remove root-assignment %s (%d files, %d bytes); pass --apply to remove\n", id, files, bytes)
		return 0
	}
	if err := resourcefs.RemoveLegacyScratchRooted(base, id); err != nil {
		fmt.Fprintf(stderr, "reclaim-root-assignment: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "removed root-assignment %s (%d files, %d bytes)\n", id, files, bytes)
	return 0
}

func measureDirShallowSafe(rootPath string) (int64, int) {
	var total int64
	var files int
	_ = filepath.WalkDir(rootPath, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if !d.IsDir() {
			files++
			if info, err := d.Info(); err == nil && info.Size() > 0 {
				total += info.Size()
			}
		}
		return nil
	})
	return total, files
}

func hasClosedRootAssignmentReceipt(dir string) bool {
	raw, err := os.ReadFile(filepath.Join(dir, "receipt.json"))
	if err != nil {
		return false
	}
	var rec struct {
		State  string `json:"state"`
		Closed bool   `json:"closed"`
		Forced bool   `json:"forced"`
	}
	if json.Unmarshal(raw, &rec) != nil {
		return false
	}
	return (rec.Closed || rec.State == "closed") && !rec.Forced
}
