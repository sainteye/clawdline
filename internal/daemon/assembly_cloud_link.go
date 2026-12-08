package daemon

import (
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func cloudTerminalLine(s *Server) httptransport.CloudTerminalLine {
	return daemonports.CloudTerminalLineFor(s.cfg.Dir)
}

// noteTaskListChanged is the broker's Broker.TaskListChanged: it tells the
// wired Cloud publisher that a task row was written, so the publisher reads
// the list again on its next pass instead of reading it on every pass.
//
// It must return at once — the broker calls it on the goroutine that has just
// committed — so it sets an atomic flag.
func noteTaskListChanged(s *Server) {
	lists(s).tasks.invalidate()
	workViewerChanged(s)
	if s.ext != nil && s.ext.cloudPublish != nil {
		s.ext.cloudPublish.TaskListChanged()
	}
}
