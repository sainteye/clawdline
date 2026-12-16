package browser

import (
	"context"
	"log"
	"os"
	"runtime"
	"strings"

	"github.com/sainteye/clawdline/internal/app/browserbridge"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"syscall"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/browserlaunch"
	"github.com/sainteye/clawdline/internal/domain/browserpolicy"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// Extension upkeep (docs/browser.md, "Updating the extension"). Chrome reads
// an unpacked extension's files when it starts; an extension cannot reload
// itself into new files (chrome.runtime.reload removed it in every measured
// case, 2026-11-14). So a new release only has to be in the stable folder:
//
//   - the person's usual Chrome picks it up at its next start, or at once
//     from the reload arrow in chrome://extensions;
//   - Clawdline's own test Chrome is relaunched here, once per release, when
//     its channel is quiet, since closing it closes only its own tabs.
const (
	browserUpkeepTick  = 30 * time.Second
	browserQuietPeriod = 2 * time.Minute
	browserStopWait    = 10 * time.Second
)

// StartBrowserUpkeep writes this build's extension into the stable folder and
// then watches the test Chrome until ctx ends.
func (s *Service) StartBrowserUpkeep(ctx context.Context) {
	if s.cfg.Dir == "" {
		return
	}
	if changed, err := browserlaunch.WriteStableExtension(s.cfg.Dir); err != nil {
		log.Printf("browser: the stable extension folder could not be written: %v", err)
	} else if changed {
		log.Printf("browser: the stable extension folder now holds %s", browserlaunch.EmbeddedVersion())
	}
	if reaped := browserlaunch.ReapOrphanedTestBrowsers(); reaped > 0 {
		log.Printf("browser: initial upkeep reaped %d orphaned test browser(s)", reaped)
	}
	s.pruneBrowserFiles(time.Now())
	lastFilePrune := time.Now()
	go func() {
		tick := time.NewTicker(browserUpkeepTick)
		defer tick.Stop()
		s.pruneSessionChoices(ctx)
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				s.pruneSessionChoices(ctx)
				browserlaunch.ReapOrphanedTestBrowsers()
				now := time.Now()
				if now.Sub(lastFilePrune) >= time.Hour {
					s.pruneBrowserFiles(now)
					lastFilePrune = now
				}
				s.relaunchStaleTestChrome(now)
			}
		}
	}()
}

func (s *Service) pruneBrowserFiles(now time.Time) {
	browserlaunch.PruneOldShots(s.cfg.Dir, now)
	for _, mode := range []string{browserpolicy.Isolated, browserpolicy.UserChrome} {
		if bridge, err := s.Profiles().Channel(mode); err == nil {
			bridge.PruneUploadSnapshots(now)
		}
	}
}

// relaunchStaleTestChrome restarts Clawdline's test Chrome when it runs an
// older extension than this build carries and nothing is using it. One
// attempt per release: a Chrome that comes back still old is left alone.
func (s *Service) relaunchStaleTestChrome(now time.Time) {
	want := browserlaunch.EmbeddedVersion()
	if want == "" || runtime.GOOS == "windows" {
		return
	}
	b, err := s.Profiles().Channel(browserpolicy.Isolated)
	if err != nil || b == nil {
		return
	}
	st := b.Status()
	if !st.Connected || !browserlaunch.ExtensionOlder(st.Host.Version, want) {
		return
	}
	// Tabs a restart already closed must not count as in use.
	pruneCtx, cancel := context.WithTimeout(context.Background(), browserStopWait)
	if err := b.ForgetClosedTabs(pruneCtx); err != nil {
		cancel()
		return
	}
	cancel()
	s.browserMu.Lock()
	tried := s.browserRelaunched == want
	if !tried {
		s.browserRelaunched = want
	}
	s.browserMu.Unlock()
	if tried || !b.Quiet(now, browserQuietPeriod) {
		if !tried {
			// Not quiet yet: allow another attempt on a later tick.
			s.browserMu.Lock()
			s.browserRelaunched = ""
			s.browserMu.Unlock()
		}
		return
	}
	pid := browserlaunch.RunningPID(s.cfg.Dir)
	if pid <= 0 {
		return
	}
	process, err := os.FindProcess(pid)
	if err != nil || process.Signal(syscall.SIGTERM) != nil {
		log.Printf("browser: the test Chrome (pid %d) could not be asked to quit: %v", pid, err)
		return
	}
	for deadline := time.Now().Add(browserStopWait); browserlaunch.Running(s.cfg.Dir) && time.Now().Before(deadline); {
		time.Sleep(200 * time.Millisecond)
	}
	b.ForgetAll()
	if _, err := browserlaunch.Launch(browserlaunch.Options{Dir: s.cfg.Dir, Port: s.cfg.Port, Browser: findChromium()}); err != nil {
		log.Printf("browser: the test Chrome could not be started with extension %s: %v", want, err)
		return
	}
	log.Printf("browser: relaunched the test Chrome to load extension %s (was %s)", want, st.Host.Version)
}

func (s *Service) pruneSessionChoices(ctx context.Context) {
	if s.readSessions == nil {
		return
	}
	err := s.Profiles().PruneSessionChoices(func(owners []string) map[string]bool {
		inventory := s.readSessions(ctx)
		if ctx.Err() != nil {
			return nil
		}
		live := make(map[string]bool)
		present := make(map[string]bool)
		unbound := make(map[string]bool)
		for _, row := range inventory.Sessions {
			live[row.ConversationID] = true
			present[row.ID] = true
			if row.IsAssistant() && row.ConversationID == "" {
				unbound[session.OwningSource(row)] = true
			}
		}
		absent := make(map[string]bool)
		var bots []string
		for _, owner := range owners {
			if strings.HasPrefix(owner, browserbridge.BotOwnerPrefix) {
				bots = append(bots, owner)
				continue
			}
			if live[owner] {
				continue
			}
			if (inventory.Complete && len(unbound) == 0) || s.finishedChildGone(ctx, owner, inventory, present, unbound) {
				absent[owner] = true
			}
		}
		if len(bots) != 0 && s.botChoiceOwners != nil {
			if current, err := s.botChoiceOwners(ctx, bots); err == nil {
				for _, owner := range bots {
					if _, exists := current[owner]; !exists {
						absent[owner] = true
					}
				}
			}
		}
		if ctx.Err() != nil {
			return nil
		}
		return absent
	})
	if err != nil {
		log.Printf("browser: could not prune old Session choices: %v", err)
	}
}

// A child record names the terminal that owned the conversation. An unrelated
// scanner outage does not invalidate a complete reading of that terminal's
// source. Open tasks and terminals with an unbound conversation are retained.
func (s *Service) finishedChildGone(ctx context.Context, owner string, inventory session.Inventory, present, unbound map[string]bool) bool {
	if s.store == nil {
		return false
	}
	rows, err := s.store.Tasks.Broker.BrokerTasksForWorker(ctx, owner)
	if err != nil || len(rows) == 0 {
		return false
	}
	for _, row := range rows {
		task, err := brokerstate.Decode(row.Record)
		if err != nil || !task.State.Terminal() || task.ChildTerminalID == "" || present[task.ChildTerminalID] {
			return false
		}
		source := session.OwningSource(session.Session{Backend: session.Backend(task.ChildBackend), ID: task.ChildTerminalID})
		if proved, _ := inventory.ProvesAbsence(source); !proved || unbound[""] || unbound[source] {
			return false
		}
	}
	return true
}
