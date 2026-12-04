package projectassistantacp

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

const runtimeLeaseFileName = ".lease.lock"

type runtimeLeaseMetadata struct {
	Kind      string `json:"kind"`
	PID       int    `json:"pid"`
	CreatedAt int64  `json:"created_at"`
}

// RuntimeSweepReport summarizes one orphan sweep pass over project-assistants/runtime.
type RuntimeSweepReport struct {
	Removed         int
	KeptActive      int
	KeptGrace       int
	LegacyUnleased  int
	KeptUnsupported int
	KeptUnsafe      int
}

func allocateRuntimeDir(state string, b pa.Bot) (owned, tmp string, cleanup func(), err error) {
	none := func() {}
	root := filepath.Join(state, "project-assistants", "runtime")
	if err = os.MkdirAll(root, 0o700); err != nil {
		return "", "", none, refusal(pa.Invalid, "native_state")
	}
	scope, _ := json.Marshal(struct {
		Key     pa.BotKey
		Project pa.ProjectScope
	}{b.Key, b.Project})
	sum := sha256.Sum256(scope)
	owned, err = os.MkdirTemp(root, hex.EncodeToString(sum[:])+"-")
	if err != nil {
		return "", "", none, refusal(pa.Invalid, "native_state")
	}
	leasePath := filepath.Join(owned, runtimeLeaseFileName)
	leaseFile, err := os.OpenFile(leasePath, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		_ = os.RemoveAll(owned)
		return "", "", none, refusal(pa.Invalid, "native_state")
	}
	locked, supported, lockErr := acquireRuntimeLeaseLock(leaseFile)
	if lockErr != nil || (supported && !locked) {
		_ = leaseFile.Close()
		_ = os.RemoveAll(owned)
		return "", "", none, refusal(pa.Invalid, "native_state")
	}
	meta, _ := json.Marshal(runtimeLeaseMetadata{
		Kind:      "bot_runtime",
		PID:       os.Getpid(),
		CreatedAt: time.Now().Unix(),
	})
	if _, err = leaseFile.Write(meta); err != nil {
		releaseRuntimeLeaseLock(leaseFile)
		_ = leaseFile.Close()
		_ = os.RemoveAll(owned)
		return "", "", none, refusal(pa.Invalid, "native_state")
	}
	cleanup = func() {
		releaseRuntimeLeaseLock(leaseFile)
		_ = leaseFile.Close()
		_ = os.RemoveAll(owned)
	}
	tmp = filepath.Join(owned, "tmp")
	if err = os.Mkdir(tmp, 0o700); err != nil {
		cleanup()
		return "", "", none, refusal(pa.Invalid, "native_state")
	}
	return owned, tmp, cleanup, nil
}

// SweepOrphanRuntimeDirs reclaims crashed Bot runtime directories under
// <state>/project-assistants/runtime whose OS lease lock is no longer held and
// whose grace period has elapsed. Legacy directories without a lease lock file
// are counted as LegacyUnleased and left untouched.
func SweepOrphanRuntimeDirs(state string, now time.Time) RuntimeSweepReport {
	var rep RuntimeSweepReport
	rootPath := filepath.Join(state, "project-assistants", "runtime")
	info, err := os.Lstat(rootPath)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return rep
	}
	rootDir, err := os.OpenRoot(rootPath)
	if err != nil {
		return rep
	}
	defer rootDir.Close()
	dirFile, err := rootDir.Open(".")
	if err != nil {
		return rep
	}
	entries, err := dirFile.ReadDir(-1)
	_ = dirFile.Close()
	if err != nil {
		return rep
	}
	for _, entry := range entries {
		name := entry.Name()
		st, err := rootDir.Lstat(name)
		if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			rep.KeptUnsafe++
			continue
		}
		leaseRel := name + "/" + runtimeLeaseFileName
		leaseSt, err := rootDir.Lstat(leaseRel)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				rep.LegacyUnleased++
			} else {
				rep.KeptUnsafe++
			}
			continue
		}
		if !leaseSt.Mode().IsRegular() {
			rep.KeptUnsafe++
			continue
		}
		leaseFile, err := rootDir.OpenFile(leaseRel, os.O_RDWR, 0)
		if err != nil {
			rep.KeptUnsafe++
			continue
		}
		locked, supported, lockErr := acquireRuntimeLeaseLock(leaseFile)
		if lockErr != nil {
			_ = leaseFile.Close()
			rep.KeptUnsafe++
			continue
		}
		if !supported {
			_ = leaseFile.Close()
			rep.KeptUnsupported++
			continue
		}
		if !locked {
			_ = leaseFile.Close()
			rep.KeptActive++
			continue
		}
		var meta runtimeLeaseMetadata
		raw, readErr := io.ReadAll(io.LimitReader(leaseFile, 4096))
		if readErr != nil || json.Unmarshal(raw, &meta) != nil || meta.Kind != "bot_runtime" || meta.CreatedAt <= 0 {
			releaseRuntimeLeaseLock(leaseFile)
			_ = leaseFile.Close()
			rep.KeptUnsafe++
			continue
		}
		if meta.PID == os.Getpid() {
			releaseRuntimeLeaseLock(leaseFile)
			_ = leaseFile.Close()
			rep.KeptActive++
			continue
		}
		if now.Unix()-meta.CreatedAt < RuntimeOrphanGraceSecondsLimit {
			releaseRuntimeLeaseLock(leaseFile)
			_ = leaseFile.Close()
			rep.KeptGrace++
			continue
		}
		// Recheck both directory and locked lease inode identities inside rootDir.
		recheck, err := rootDir.Lstat(name)
		leaseCur, lErr := rootDir.Lstat(leaseRel)
		leaseOpened, oErr := leaseFile.Stat()
		if err != nil || lErr != nil || oErr != nil ||
			!os.SameFile(st, recheck) || recheck.Mode()&os.ModeSymlink != 0 ||
			!os.SameFile(leaseOpened, leaseCur) || !leaseCur.Mode().IsRegular() {
			releaseRuntimeLeaseLock(leaseFile)
			_ = leaseFile.Close()
			rep.KeptUnsafe++
			continue
		}
		rmErr := rootDir.RemoveAll(name)
		releaseRuntimeLeaseLock(leaseFile)
		_ = leaseFile.Close()
		if rmErr != nil {
			rep.KeptUnsafe++
			continue
		}
		rep.Removed++
	}
	return rep
}
