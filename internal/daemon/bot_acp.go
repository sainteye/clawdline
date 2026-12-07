package daemon

import (
	"context"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/projectassistantacp"
	"github.com/sainteye/clawdline/internal/app/ports"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

type botACPAdapter struct{}

func newBotACPAdapter() httptransport.BotACPPort { return botACPAdapter{} }

func (botACPAdapter) SweepOrphanRuntimeDirs(stateDir string, now time.Time) httptransport.BotOrphanSweepReport {
	rep := projectassistantacp.SweepOrphanRuntimeDirs(stateDir, now)
	return httptransport.BotOrphanSweepReport{
		Removed:        rep.Removed,
		KeptActive:     rep.KeptActive,
		KeptGrace:      rep.KeptGrace,
		LegacyUnleased: rep.LegacyUnleased,
	}
}

func (botACPAdapter) SourceTCPReaders() int {
	return projectassistantacp.SourceTCPReaders()
}

func (botACPAdapter) SupportsInstalledAdapters() bool {
	return projectassistantacp.SupportsInstalledAdapters()
}

func (botACPAdapter) FirstRunLoginStatus(ctx context.Context, shellEnv ports.BotShellEnvironment, agent pa.Agent) (string, error) {
	native := projectassistantacp.InstalledLoginNative{ShellEnv: shellEnv}
	return native.Status(ctx, agent, nil)
}

func (botACPAdapter) InstalledProviderWithProfiles(stateDir string, profiles app.LoginProfiles, shellEnv ports.BotShellEnvironment) app.Provider {
	return projectassistantacp.InstalledProviderWithProfiles(stateDir, profiles, shellEnv)
}

func (botACPAdapter) LocalRules() app.RuleStore {
	return projectassistantacp.ClaudeLocalRules{}
}

func (botACPAdapter) RegisterToolRefusalObserver(fn func(botID, tool, code, field string)) func() {
	return projectassistantacp.RegisterToolRefusalObserver(fn)
}
