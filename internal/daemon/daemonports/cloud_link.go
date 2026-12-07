package daemonports

import (
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func CloudTerminalLineFor(dir string) httptransport.CloudTerminalLine {
	line, ok := httptransport.RegisteredCloudLine(dir)
	if !ok {
		return nil
	}
	terminalLine, _ := line.(httptransport.CloudTerminalLine)
	return terminalLine
}
