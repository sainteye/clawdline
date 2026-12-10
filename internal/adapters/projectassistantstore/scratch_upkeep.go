package projectassistantstore

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/domain/capacity"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type ScratchUsage struct {
	Known    bool
	Bytes    int64
	OldestAt time.Time
	Removed  int64
}

type scratchFile struct {
	path string
	info fs.FileInfo
}

// MaintainScratch scans the daemon's Bot directories and returns the remaining
// usage. Pressure is handled here so native writers need no quota handshake.
func (s Outputs) MaintainScratch(ctx context.Context, now time.Time) (map[string]ScratchUsage, error) {
	return s.maintainScratch(ctx, now.Add(-time.Duration(capacity.BotScratchRetentionSecondsLimit)*time.Second), capacity.BotScratchBytesLimit)
}

func (s Outputs) maintainScratch(ctx context.Context, expireBefore time.Time, byteLimit int64) (map[string]ScratchUsage, error) {
	usage := make(map[string]ScratchUsage)
	if s.ScratchDir == "" {
		return usage, nil
	}
	parent, _, err := s.openScratchParent(false)
	if errors.Is(err, os.ErrNotExist) {
		return usage, nil
	}
	if err != nil {
		return usage, err
	}
	defer parent.Close()
	bots, err := fs.ReadDir(parent.FS(), ".")
	if err != nil {
		return usage, err
	}
	var sweepErr error
	for _, bot := range bots {
		if err := ctx.Err(); err != nil {
			return usage, err
		}
		if !bot.IsDir() || !validDigest(bot.Name()) {
			continue
		}
		dir, err := openPrivate(parent, bot.Name())
		if err != nil {
			sweepErr = errors.Join(sweepErr, err)
			continue
		}
		reading, err := maintainBotScratch(ctx, dir, expireBefore, byteLimit)
		reading.Known = err == nil
		dir.Close()
		usage[bot.Name()] = reading
		sweepErr = errors.Join(sweepErr, err)
	}
	return usage, sweepErr
}

func maintainBotScratch(ctx context.Context, dir *os.Root, expireBefore time.Time, byteLimit int64) (ScratchUsage, error) {
	recoveryErr := recoverScratchClaims(dir)
	files, usage, err := scanBotScratch(ctx, dir)
	if err != nil {
		return usage, errors.Join(recoveryErr, err)
	}
	slices.SortFunc(files, func(a, b scratchFile) int {
		if byTime := a.info.ModTime().Compare(b.info.ModTime()); byTime != 0 {
			return byTime
		}
		return strings.Compare(a.path, b.path)
	})

	// An updated candidate invalidates the byte inventory. Still expire the
	// other old files, which can be checked independently of total usage.
	pressureSafe := recoveryErr == nil
	var sweepErr error
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return usage, err
		}
		expired := !file.info.ModTime().After(expireBefore)
		if !expired && (!pressureSafe || usage.Bytes <= byteLimit) {
			usage.noteOldest(file.info.ModTime())
			continue
		}
		action, err := claimScratchFile(dir, file)
		switch action {
		case scratchRemoved:
			usage.Removed++
			usage.Bytes -= file.info.Size()
		case scratchGone:
			usage.Bytes -= file.info.Size()
		case scratchKept:
			pressureSafe = false
			current, statErr := dir.Lstat(file.path)
			if statErr == nil && current.Mode().IsRegular() {
				usage.Bytes += current.Size() - file.info.Size()
				usage.noteOldest(current.ModTime())
			}
		}
		sweepErr = errors.Join(sweepErr, err)
	}
	return usage, errors.Join(recoveryErr, sweepErr)
}

func (u *ScratchUsage) noteOldest(at time.Time) {
	if u.OldestAt.IsZero() || at.Before(u.OldestAt) {
		u.OldestAt = at
	}
}

func scanBotScratch(ctx context.Context, dir *os.Root) ([]scratchFile, ScratchUsage, error) {
	var usage ScratchUsage
	var files []scratchFile
	err := fs.WalkDir(dir.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if entry.IsDir() && path == entry.Name() && strings.HasPrefix(path, scratchClaimPrefix) {
			return fs.SkipDir
		}
		if !entry.Type().IsRegular() {
			return ctx.Err()
		}
		// Anchor metadata reads to the open root, including on Go versions
		// whose directory entries use a relative child name.
		info, err := dir.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode().IsRegular() {
			usage.Bytes += info.Size()
			files = append(files, scratchFile{path, info})
		}
		return ctx.Err()
	})
	return files, usage, err
}

func (s Outputs) RemoveScratch(key pa.BotKey) error {
	if s.ScratchDir == "" {
		return nil
	}
	parent, _, err := s.openScratchParent(false)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer parent.Close()
	return parent.RemoveAll(ScratchIdentity(key))
}
