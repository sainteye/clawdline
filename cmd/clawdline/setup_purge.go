package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/sainteye/clawdline/internal/adapters/install"
)

// purgeStateAndExternal removes verified Clawdline-owned external artifacts
// first (while install-ownership.json is still readable), then removes the
// state directory while preserving open tmux sockets, and records any shared,
// modified, or unrecorded external artifacts in kept for manual review.
func purgeStateAndExternal(h setupHost, stateDir string, removed, kept *[]string) {
	plan := install.ClassifyPurgeArtifacts(stateDir, h.home, h.goos, h.getenv)
	for _, item := range plan.AutoRemove {
		ok, err := install.RemoveOwnedArtifact(stateDir, item)
		if err == nil && ok {
			*removed = append(*removed, fmt.Sprintf(
				cliCopy("setup", "purge_external_removed", "%s (--purge, verified Clawdline ownership)"),
				tilde(h, item.Path),
			))
			continue
		}
		*kept = append(*kept, fmt.Sprintf(
			cliCopy("setup", "purge_external_kept", "%s (%s — kept for manual review; remove manually if no longer needed)"),
			tilde(h, item.Path),
			"verification_or_remove_failed",
		))
	}

	// The terminals the daemon started outlive it, and their tmux server
	// listens in the state directory: that part stays while one is open.
	if sock, open := openTerminals(h, stateDir); open {
		if purgeAllBut(stateDir, filepath.Dir(sock)) == nil {
			*removed = append(*removed, stateDir+" (--purge), all but "+filepath.Dir(sock))
		}
		*kept = append([]string{filepath.Dir(sock) + ": the terminals the daemon started are still open; they end when you exit them (tmux -S " + sock + " ls), and then it can go"}, *kept...)
	} else if _, err := os.Stat(stateDir); err == nil && os.RemoveAll(stateDir) == nil {
		*removed = append(*removed, stateDir+" (--purge)")
	}

	for _, item := range plan.ManualReview {
		*kept = append(*kept, fmt.Sprintf(
			cliCopy("setup", "purge_external_kept", "%s (%s — kept for manual review; remove manually if no longer needed)"),
			tilde(h, item.Path),
			item.Reason,
		))
	}
	if len(plan.AutoRemove) > 0 || len(plan.ManualReview) > 0 {
		*kept = append(*kept, cliCopy("setup", "purge_codegraph_note",
			"Repository .codegraph/ index directories are never touched by uninstall."))
	}
}
