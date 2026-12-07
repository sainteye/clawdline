package cloudhttp

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/peerstore"
	"github.com/sainteye/clawdline/internal/adapters/store"
)

// MaintainPeerStore retires terminal peer records on the daemon's maintenance clock.
func (s *Service) MaintainPeerStore(ctx context.Context) {
	if s.stateDir == "" {
		return
	}
	wait := time.NewTimer(2 * time.Minute)
	defer wait.Stop()
	select {
	case <-ctx.Done():
		return
	case <-wait.C:
	}
	dir := s.peerStoreDir()
	prunePeerStoreIfPresent(ctx, dir)
	ticker := time.NewTicker(store.ReferenceImageSweepIntervalLimit)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			prunePeerStoreIfPresent(ctx, dir)
		}
	}
}

func prunePeerStoreIfPresent(ctx context.Context, dir string) {
	if _, err := os.Lstat(filepath.Join(dir, "machine-peers-v1.sqlite")); err != nil {
		return
	}
	st, err := peerstore.Open(dir)
	if err != nil {
		log.Printf("peerstore prune open failed: %v", err)
		return
	}
	defer st.Close()
	rep, err := st.PruneTerminal(ctx, time.Now().UTC())
	if err != nil {
		log.Printf("peerstore prune failed: %v", err)
		return
	}
	total := rep.InboxRetired + rep.OutboxRetired + rep.TaskStartsRetired + rep.RemoteTasksRetired
	if total > 0 || rep.TombstonesEvicted > 0 {
		log.Printf("peerstore prune: inbox=%d outbox=%d task_starts=%d remote_tasks=%d events=%d tombstones_evicted=%d",
			rep.InboxRetired, rep.OutboxRetired, rep.TaskStartsRetired, rep.RemoteTasksRetired, rep.EventsRetired, rep.TombstonesEvicted)
	}
}
