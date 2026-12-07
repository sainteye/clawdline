package daemon

import (
	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
)

// settingsFile is this daemon's own config.json. The retired Swift app's
// directory is refused, spelled as the fixed path that app always used.
func (part *machineAssembly) settingsFile() *nextconfig.File {
	s := part.server
	return daemonports.SettingsFile(s.cfg.Dir)
}
