package daemon

import (
	"time"

	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// sessionLimits is what the Swift app's `/info` puts under `limits`: the
// account-level plan windows of the session's assistant
// (`AssistantQuota.machineLimits`), stamped with the moment they were read. A
// session with no assistant has none and no stamp.
//
// The windows come with the age of the record they were read from, the line
// that age is judged against, and — when there are none — which of the four
// kinds of nothing that was. A status line that draws a percentage without
// them draws a number from three hours ago as a number from now.
func (part *sessionAssembly) sessionLimits(assistant session.Assistant, now time.Time) *contract.SessionLimits {
	s := part.server
	out := &contract.SessionLimits{Windows: []contract.SessionLimitWindow{}}
	if assistant != session.AssistantClaude && assistant != session.AssistantCodex {
		return out
	}
	read := s.quotaReader().Machine(string(assistant), now)
	out.Windows = append(out.Windows, daemonports.WireWindows(read.Windows)...)
	if read.At != nil {
		out.At = *read.At
		out.AgeSeconds = daemonports.AgeSeconds(*read.At, now)
	}
	if read.FreshFor > 0 {
		fresh := read.FreshFor
		out.FreshForSeconds = &fresh
	}
	out.Stale = read.Stale
	out.Detail = read.Detail
	out.UnknownReason = contract.AssistantUnknownReason(read.Reason)
	out.CreditsInUse = read.CreditsInUse
	if read.CreditBalance != nil {
		out.CreditBalance = *read.CreditBalance
	}
	out.ReadAtMs = now.UnixMilli()
	return out
}
