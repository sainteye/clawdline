package browserbridge

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

type uploadPreparation struct {
	tab    int
	cancel context.CancelFunc
}

// The caller reserves the Session's browser choice under its admission fence.
// Filesystem work holds neither fence. The caller rechecks the original tab,
// ownership and permission epochs before handing the snapshot to Chrome.
func (b *Bridge) stageUploadUnlocked(ctx, lifetime context.Context, command Command, owner string, files uploadSource, snapshot string, release func()) (json.RawMessage, error) {
	copyContext, cancel := context.WithCancel(ctx)
	b.inflight[command.ID] = owner
	b.uploading[command.ID] = uploadPreparation{tab: command.Tab, cancel: cancel}
	b.mu.Unlock()
	if release != nil {
		release()
	}
	if lifetime != nil {
		stop := context.AfterFunc(lifetime, cancel)
		defer stop()
	}
	args, err := b.stageUpload(copyContext, command.Args, files, snapshot)
	cancel()
	b.mu.Lock()
	delete(b.inflight, command.ID)
	delete(b.uploading, command.ID)
	return args, err
}

func (b *Bridge) cancelUploadPreparations(tab int) {
	for _, upload := range b.uploading {
		if tab == 0 || tab == upload.tab {
			upload.cancel()
		}
	}
}

func (b *Bridge) withholdUpload(c Command) {
	if c.Op == "upload" && b.waiting[c.ID] != nil {
		b.withheld[c.ID] = true
	}
}

// PruneUploadSnapshots reclaims this daemon's local handoffs outside the
// admission locks. Browser File objects can still read their bytes until expiry.
func (b *Bridge) PruneUploadSnapshots(now time.Time) {
	entries, err := os.ReadDir(b.uploadDirectory)
	if err != nil {
		return
	}
	cutoff := now.Add(-UploadSnapshotRetentionSecondsLimit * time.Second)
	for _, entry := range entries {
		if !entry.IsDir() || !validUploadDirectory(entry.Name()) {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.ModTime().Before(cutoff) {
			continue
		}
		b.mu.Lock()
		_, active := b.uploading[entry.Name()]
		b.mu.Unlock()
		if active {
			continue
		}
		directory := filepath.Join(b.uploadDirectory, entry.Name())
		marker, err := os.Lstat(filepath.Join(directory, uploadSnapshotMarker))
		if err != nil || !marker.Mode().IsRegular() {
			continue
		}
		info, err = os.Lstat(directory)
		if err == nil && info.IsDir() && info.ModTime().Before(cutoff) {
			_ = os.RemoveAll(directory)
		}
	}
}

func validUploadDirectory(name string) bool {
	// The directory is named by newID(), the browser command identity.
	if len(name) != hex.EncodedLen(commandIDBytes) {
		return false
	}
	for _, r := range name {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

// UploadPreparations reports the largest current per-profile preparation count.
func (h *Profiles) UploadPreparations() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	var count int
	for _, b := range h.channels {
		b.mu.Lock()
		count = max(count, len(b.uploading))
		b.mu.Unlock()
	}
	return count
}

// stageCommandUploadLocked prepares files outside the bridge lock and checks
// that the command still has permission to use the selected tab on return.
// A nonempty snapshot is owned by the caller, including when revalidation fails.
func (b *Bridge) stageCommandUploadLocked(ctx context.Context, files uploadSource, c *Command, scope commandTabState, admitted func()) (string, error) {
	if b.uploadDirectory == "" {
		return "", StateWriteFailed
	}
	if len(b.uploading) >= MaxUploadPreparations {
		return "", QueueFull
	}
	snapshot := filepath.Join(b.uploadDirectory, c.ID)
	args, err := b.stageUploadUnlocked(ctx, c.lifetime, *c, c.conversation, files, snapshot, admitted)
	if err == nil {
		c.Args = args
	} else {
		snapshot = ""
	}
	switch {
	case b.disabled || b.permissionEpoch != scope.permissionEpoch:
		return snapshot, Disabled
	case b.stopped || b.stopEpoch != scope.stopEpoch:
		return snapshot, Stopped
	case b.person[c.Tab] || b.controlEpoch[c.Tab] != scope.controlEpoch:
		return snapshot, PersonControlling
	case b.stateErr != nil:
		return snapshot, StateWriteFailed
	case b.owner[c.Tab] != scope.owner:
		return snapshot, NoTab
	case b.closing[c.Tab] != "":
		return snapshot, Closing
	case !b.hostConnected():
		return snapshot, HostMissing
	case len(b.queue) >= MaxPendingCommands:
		return snapshot, QueueFull
	}
	return snapshot, err
}
