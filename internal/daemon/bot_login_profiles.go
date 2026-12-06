package daemon

import (
	"context"
	"database/sql"

	"github.com/sainteye/clawdline/internal/adapters/botloginprofiles"
	"github.com/sainteye/clawdline/internal/adapters/projectassistantacp"
	"github.com/sainteye/clawdline/internal/app/ports"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// NewBotLoginProfilesFactory wires botloginprofiles.New with the installed native
// ACP resolver so internal/transport/http does not import internal/adapters/botloginprofiles.
func NewBotLoginProfilesFactory() httptransport.BotLoginProfilesFactory {
	return func(ctx context.Context, db *sql.DB, stateDir, account, machine string, shellEnv ports.BotShellEnvironment) (app.LoginProfiles, error) {
		return botloginprofiles.New(ctx, db, stateDir, account, machine, projectassistantacp.InstalledLoginNative{ShellEnv: shellEnv})
	}
}
