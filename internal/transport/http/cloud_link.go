package http

import (
	"context"
	"sync"

	cloudtransport "github.com/sainteye/clawdline/internal/transport/cloud"
)

// CloudLine is the half of a Cloud link this route reads. It is an interface so
// that a test can answer a fixed status without opening a settings file, a key
// store or a socket.
type CloudLine interface {
	Status() cloudtransport.Status
}

// CloudTerminalLine is the local terminal admission half of a running Cloud
// link. The HTTP grant route can recognize a locally pinned Cloud device, but
// only signed-envelope ingress can produce a Cloud terminal principal.
type CloudTerminalLine interface {
	PinnedTerminalViewer(device string) (name string, ok bool)
	// TerminalViewerAccess is nil, a terminal_forbidden refusal when a fact
	// the machine holds says no, or a retryable terminal_busy refusal when it
	// cannot verify the viewer right now (the account roster is unreadable).
	TerminalViewerAccess(device string) error
}

func (s *Server) cloudTerminalLine() CloudTerminalLine {
	return cloudTerminalLine(s.cfg.Dir)
}

func cloudTerminalLine(dir string) CloudTerminalLine {
	line, ok := cloudLines.Load(dir)
	if !ok {
		return nil
	}
	terminalLine, _ := line.(CloudTerminalLine)
	return terminalLine
}

// CloudTaskLine is the half of a Cloud link that is told this machine's task
// list has moved. A link that carries a task list on its machine descriptor
// implements it; one that does not is simply not told, and a build with no
// link at all is the same answer.
//
// It is separate from CloudLine for the reason CloudPairingLine is: a test
// line that answers only a status must stay a valid line.
type CloudTaskLine interface {
	TaskListChanged()
}

// noteTaskListChanged is the broker's Broker.TaskListChanged: it tells the
// registered Cloud link that a task row was written, so the link's publisher
// reads the list again on its next pass instead of reading it on every pass
// (internal/transport/cloud tasklist.go).
//
// It must return at once — the broker calls it on the goroutine that has just
// committed — so it looks one key up and hands over a flag.
func (s *Server) noteTaskListChanged() {
	s.lists().tasks.invalidate()
	s.workViewerChanged()
	line, ok := cloudLines.Load(s.cfg.Dir)
	if !ok {
		return
	}
	if tasks, ok := line.(CloudTaskLine); ok {
		tasks.TaskListChanged()
	}
}

var cloudLines sync.Map // dir -> CloudLine

type cloudUnavailable struct{}

func (cloudUnavailable) Status() cloudtransport.Status {
	return cloudtransport.Status{Enabled: false, State: cloudtransport.StateOff}
}

// SetCloudUnavailable keeps management routes closed while the executable's
// update has not been accepted. It never opens keys, pairing or a legacy link.
func SetCloudUnavailable(dir string) { cloudLines.Store(dir, cloudUnavailable{}) }

// SetCloudLine registers the link that answers for a state directory. Passing
// nil unregisters it, which is what a daemon whose switch is off does.
func SetCloudLine(dir string, line CloudLine) {
	if line == nil {
		cloudLines.Delete(dir)
		return
	}
	cloudLines.Store(dir, line)
}

// RegisteredCloudLine returns the current link for a daemon state directory.
func RegisteredCloudLine(dir string) (CloudLine, bool) {
	line, ok := cloudLines.Load(dir)
	if !ok {
		return nil, false
	}
	return line.(CloudLine), true
}

// CloudRuntimeBlocked reports whether the daemon's update prevents Cloud management.
func CloudRuntimeBlocked(line CloudLine) bool {
	_, blocked := line.(cloudUnavailable)
	return blocked
}

// CloudPairingLine is the half of a Cloud link the pairing routes drive. It is
// separate from CloudLine so that a build with a link but no identity — the
// switch is on and `cloud login` has never run — answers the status route and
// refuses these, which is the honest pair of answers.
type CloudPairingLine interface {
	CloudLine
	Pairing() *cloudtransport.Pairing
	RotationCost() []string
	RotateSigningKey(ctx context.Context, confirm bool) (cloudtransport.RotationOutcome, error)
}
