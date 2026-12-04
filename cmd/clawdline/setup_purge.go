package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/sainteye/clawdline/internal/adapters/install"
)

func purgeReasonCopy(reason string) string {
	switch reason {
	case "downloaded_by_clawdline_shared_cache":
		return cliCopy("setup", "purge_reason_whisper_shared", "downloaded by Clawdline into shared Whisper cache")
	case "not_recorded_by_clawdline":
		return cliCopy("setup", "purge_reason_not_recorded", "not recorded as created by Clawdline")
	case "content_modified":
		return cliCopy("setup", "purge_reason_modified", "content changed after Clawdline installed it")
	case "symlink_or_non_regular":
		return cliCopy("setup", "purge_reason_non_regular", "symlink or non-regular file")
	case "unexpected_location":
		return cliCopy("setup", "purge_reason_unexpected_location", "outside allowed external artifact locations")
	case "unreadable":
		return cliCopy("setup", "purge_reason_unreadable", "could not be verified")
	default:
		return cliCopy("setup", "purge_reason_verify_failed", "verification or removal failed")
	}
}

// purgeStateAndExternal prints a grouped preview before deleting external
// artifacts, removes only verified Clawdline-exclusive external artifacts while
// install-ownership.json is still readable, then removes the state directory
// while preserving open tmux sockets, and returns whether all requested
// removals succeeded.
func purgeStateAndExternal(h setupHost, stateDir string, removed, kept *[]string) bool {
	plan := install.ClassifyPurgeArtifacts(stateDir, h.home, h.goos, h.getenv)

	if len(plan.AutoRemove) > 0 || len(plan.ManualReview) > 0 || plan.ManifestUnreadable {
		fmt.Fprintln(h.out, cliCopy("setup", "purge_preview_heading", "purge plan:"))
		for _, item := range plan.AutoRemove {
			fmt.Fprintf(h.out, cliCopy("setup", "purge_preview_auto", "  [auto-remove] %s (verified Clawdline ownership)\n"), tilde(h, item.Path))
		}
		for _, item := range plan.ManualReview {
			fmt.Fprintf(h.out, cliCopy("setup", "purge_preview_manual", "  [manual-review] %s (%s)\n"), tilde(h, item.Path), purgeReasonCopy(item.Reason))
		}
		if plan.ManifestUnreadable {
			fmt.Fprintln(h.out, cliCopy("setup", "purge_manifest_unreadable", "  [manual-review] install-ownership.json could not be read; no external files will be auto-removed"))
		}
		fmt.Fprintln(h.out, "  "+cliCopy("setup", "purge_codegraph_note", "Repository .codegraph/ index directories are never touched by uninstall."))
	}

	okAll := true
	for _, item := range plan.AutoRemove {
		ok, err := install.RemoveOwnedArtifact(stateDir, item)
		if err == nil && ok {
			*removed = append(*removed, fmt.Sprintf(
				cliCopy("setup", "purge_external_removed", "%s (--purge, verified Clawdline ownership)"),
				tilde(h, item.Path),
			))
			continue
		}
		okAll = false
		*kept = append(*kept, fmt.Sprintf(
			cliCopy("setup", "purge_external_kept", "%s (%s — kept for manual review; remove manually if no longer needed)"),
			tilde(h, item.Path),
			purgeReasonCopy("verification_or_remove_failed"),
		))
	}

	// The terminals the daemon started outlive it, and their tmux server
	// listens in the state directory: that part stays while one is open.
	if sock, open := openTerminals(h, stateDir); open {
		if err := purgeAllBut(stateDir, filepath.Dir(sock)); err == nil {
			*removed = append(*removed, stateDir+" (--purge), all but "+filepath.Dir(sock))
		} else {
			okAll = false
			*kept = append(*kept, fmt.Sprintf(cliCopy("setup", "purge_state_failed", "%s (could not remove completely: %v)"), tilde(h, stateDir), err))
		}
		*kept = append([]string{filepath.Dir(sock) + ": the terminals the daemon started are still open; they end when you exit them (tmux -S " + sock + " ls), and then it can go"}, *kept...)
	} else if _, err := os.Stat(stateDir); err == nil {
		if err := os.RemoveAll(stateDir); err == nil {
			*removed = append(*removed, stateDir+" (--purge)")
		} else {
			okAll = false
			*kept = append(*kept, fmt.Sprintf(cliCopy("setup", "purge_state_failed", "%s (could not remove completely: %v)"), tilde(h, stateDir), err))
		}
	}

	if plan.ManifestUnreadable {
		*kept = append(*kept, cliCopy("setup", "purge_manifest_unreadable_kept", "install-ownership.json was unreadable; external files were left for manual review"))
	}
	for _, item := range plan.ManualReview {
		*kept = append(*kept, fmt.Sprintf(
			cliCopy("setup", "purge_external_kept", "%s (%s — kept for manual review; remove manually if no longer needed)"),
			tilde(h, item.Path),
			purgeReasonCopy(item.Reason),
		))
	}
	return okAll
}
