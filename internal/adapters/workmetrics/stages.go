package workmetrics

import (
	"context"
	"os/exec"
	"path/filepath"
	"regexp"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/release"
	"github.com/sainteye/clawdline/internal/app/workmetrics"
	"github.com/sainteye/clawdline/internal/contract"
)

var fullHash = regexp.MustCompile(`^(?:[a-f0-9]{40}|[a-f0-9]{64})$`)

func resolver(ctx context.Context, update contract.UpdateStatus) workmetrics.Resolve {
	devAt := healthyDevTime(update)
	onMain := map[workmetrics.Commit]bool{}
	return func(l workmetrics.Landing) (main, dev time.Time) {
		if !fullHash.MatchString(l.SHA) {
			return main, dev
		}
		if l.Verified {
			main = l.RecordedAt
		} else if filepath.IsAbs(l.Repository) {
			// A Root report supplies a claim and its observation time. Check
			// containment in local main before including that claim.
			verified, cached := onMain[l.Commit]
			if !cached {
				cmd := exec.CommandContext(ctx, "git", "--no-replace-objects", "-c", "protocol.allow=never",
					"-C", l.Repository, "merge-base", "--is-ancestor", l.SHA, "refs/heads/main")
				cmd.Env = append(cmd.Environ(), "GIT_NO_LAZY_FETCH=1")
				verified = cmd.Run() == nil
				onMain[l.Commit] = verified
			}
			if verified {
				main = l.RecordedAt
			}
		}
		// The updater keeps only the latest healthy apply. An ancestor of that
		// build may have shipped earlier, so only an exact stamp is dated.
		if l.SHA == update.Running.Stamp {
			dev = devAt
		}
		return main, dev
	}
}

func healthyDevTime(update contract.UpdateStatus) time.Time {
	version, err := release.ParseVersion(update.Running.Version)
	if err != nil || !version.IsDev() || update.Apply == nil ||
		update.Apply.State != contract.UpdateApplyStateHealthy || update.Apply.To != update.Running.Version {
		return time.Time{}
	}
	at, err := time.Parse(time.RFC3339, update.Apply.At)
	if err != nil {
		return time.Time{}
	}
	return at
}
