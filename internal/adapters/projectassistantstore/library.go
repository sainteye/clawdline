package projectassistantstore

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// pictureGate orders storing a picture against reclaiming one. A picture is
// stored once by its digest, so a send that finds it already stored refreshes
// its time under this lock, and a reclaim removes it only if that time is
// older than the reclaim's start: a picture being sent again is never lost.
var pictureGate sync.Mutex

// applyLibraryDeletion marks every file of the named messages deleted.
func applyLibraryDeletion(a *aggregate, m app.Mutation) error {
	if len(m.DeleteLibraryFiles) == 0 {
		return nil
	}
	if m.Command.Operation != pa.LibraryPruneOperation || len(m.DeleteLibraryFiles) > pa.MaxLibraryPruneMessages {
		return failure(pa.Invalid, "library_prune")
	}
	want := map[string]bool{}
	for _, id := range m.DeleteLibraryFiles {
		want[id] = true
	}
	a.Messages = append([]pa.Message(nil), a.Messages...)
	found := 0
	for i := range a.Messages {
		if !want[a.Messages[i].ID] {
			continue
		}
		next, changed := pa.DeleteLibraryFiles(a.Messages[i])
		if !changed {
			return failure(pa.StaleVersion, "library_prune")
		}
		a.Messages[i] = next
		found++
		if a.dirtyFacts != nil {
			a.dirtyFacts[factKey{factMessages, next.ID}] = true
		}
	}
	if found != len(want) {
		return failure(pa.NotFound, "library_prune_message")
	}
	return nil
}

// Library measures and reclaims the bytes one Bot stores for its messages:
// pictures in its directory, and its outputs/ and inputs/ beneath it.
type Library struct {
	Dir string
	// remove is os.Remove; tests replace it to inject a failure.
	remove func(string) error
}

// LibraryUsage is what the Bot's stored files take on disk.
type LibraryUsage struct {
	Bytes int64
	Files int
}

// LibraryReclaim says what one reclaim freed and what it could not remove.
type LibraryReclaim struct {
	Bytes  int64
	Failed int
}

// Usage sums the regular files under the Bot's directory. Temporary files a
// write has not finished (named with a leading dot) and upload records are
// not counted as files the person keeps.
func (s Library) Usage(ctx context.Context, key pa.BotKey) (LibraryUsage, error) {
	var u LibraryUsage
	root := (Attachments{Dir: s.Dir}).botDir(key)
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if e := ctx.Err(); e != nil {
			return e
		}
		if d.IsDir() || !d.Type().IsRegular() || strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		info, e := d.Info()
		if e != nil {
			if errors.Is(e, fs.ErrNotExist) {
				return nil
			}
			return e
		}
		u.Bytes += info.Size()
		if !strings.HasSuffix(d.Name(), ".json") {
			u.Files++
		}
		return nil
	})
	if err != nil {
		return LibraryUsage{}, failure(pa.Invalid, "library_usage")
	}
	return u, nil
}

// Measure is the bytes Reclaim would free now: stored files every deleted
// reference names and no shown reference does, each counted once.
func (s Library) Measure(key pa.BotKey, dead, live []pa.LibraryFile) int64 {
	var total int64
	for _, f := range s.orphans(dead, live) {
		if size, ok := s.size(key, f); ok {
			total += size
		}
	}
	return total
}

// Reclaim removes the stored files only deleted references name. A file it
// cannot remove is counted in Failed and stays named by a deleted reference,
// so the next deletion the person starts tries it again.
func (s Library) Reclaim(ctx context.Context, key pa.BotKey, dead, live []pa.LibraryFile, started time.Time) (LibraryReclaim, error) {
	var r LibraryReclaim
	for _, f := range s.orphans(dead, live) {
		if err := ctx.Err(); err != nil {
			return r, err
		}
		size, ok := s.size(key, f)
		if !ok {
			continue
		}
		var err error
		switch f.Kind {
		case pa.LibraryPicture:
			err = s.removePicture(key, f.Picture.ID, started)
		case pa.LibraryOutput:
			err = s.removeFile(filepath.Join((Outputs{Dir: s.Dir}).botDir(key), outputName(f.Output)))
		case pa.LibraryInput:
			file := f.Input
			file.Deleted = false
			err = Inputs{Dir: s.Dir}.Remove(ctx, f.Fence, file)
		}
		if errors.Is(err, errPictureInUse) {
			continue
		}
		if err != nil {
			r.Failed++
			continue
		}
		r.Bytes += size
	}
	return r, nil
}

var errPictureInUse = errors.New("picture stored again after the reclaim started")

func (s Library) removePicture(key pa.BotKey, id string, started time.Time) error {
	if !validDigest(id) {
		return failure(pa.Invalid, "attachment")
	}
	pictureGate.Lock()
	defer pictureGate.Unlock()
	path := filepath.Join((Attachments{Dir: s.Dir}).botDir(key), id)
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.ModTime().Before(started) {
		return errPictureInUse
	}
	return s.removeFile(path)
}

func (s Library) removeFile(path string) error {
	remove := s.remove
	if remove == nil {
		remove = os.Remove
	}
	if err := remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// orphans are the distinct stored files deleted references name that no
// shown reference also names.
func (s Library) orphans(dead, live []pa.LibraryFile) []pa.LibraryFile {
	kept := map[string]bool{}
	for _, f := range live {
		kept[f.Stored()] = true
	}
	seen := map[string]bool{}
	var out []pa.LibraryFile
	for _, f := range dead {
		id := f.Stored()
		if kept[id] || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, f)
	}
	return out
}

// size is the stored file's size on disk, and false when it is already gone.
func (s Library) size(key pa.BotKey, f pa.LibraryFile) (int64, bool) {
	var path string
	switch f.Kind {
	case pa.LibraryPicture:
		if !validDigest(f.Picture.ID) {
			return 0, false
		}
		path = filepath.Join((Attachments{Dir: s.Dir}).botDir(key), f.Picture.ID)
	case pa.LibraryOutput:
		name := outputName(f.Output)
		if !pa.OutputName(name) {
			return 0, false
		}
		path = filepath.Join((Outputs{Dir: s.Dir}).botDir(key), name)
	case pa.LibraryInput:
		if !pa.ValidUploadID(f.Input.ID) || !pa.OutputName(f.Input.Name) {
			return 0, false
		}
		dir := (Inputs{Dir: s.Dir}).botDir(key)
		info, err := os.Lstat(filepath.Join(dir, f.Input.ID, f.Input.Name))
		if err == nil && info.Mode().IsRegular() {
			return info.Size(), true
		}
		// The bytes are gone but an upload record may remain to remove.
		if _, err = os.Lstat(filepath.Join(dir, f.Input.ID+".json")); err == nil {
			return 0, true
		}
		return 0, false
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return 0, false
	}
	return info.Size(), true
}

func outputName(o pa.Output) string {
	if o.SnapshotID != "" {
		return o.SnapshotID
	}
	return o.SHA256
}
