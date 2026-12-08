package daemon

import (
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func cloudTerminalLine(s *Server) httptransport.CloudTerminalLine {
	return daemonports.CloudTerminalLineFor(s.cfg.Dir)
}

// noteTaskListChanged is the broker's Broker.TaskListChanged: it tells the
// registered Cloud link that a task row was written, so the link's publisher
// reads the list again on its next pass instead of reading it on every pass
// (internal/transport/cloud tasklist.go).
//
// It must return at once — the broker calls it on the goroutine that has just
// committed — so it looks one key up and hands over a flag.
func noteTaskListChanged(s *Server) {
	lists(s).tasks.invalidate()
	workViewerChanged(s)
	if s.ext != nil && s.ext.cloudPublish != nil {
		s.ext.cloudPublish.TaskListChanged()
	}
	line, ok := httptransport.RegisteredCloudLine(s.cfg.Dir)
	if !ok {
		return
	}
	if tasks, ok := line.(httptransport.CloudTaskLine); ok {
		tasks.TaskListChanged()
	}
}
