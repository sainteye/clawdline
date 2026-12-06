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

func newBotLoginProfilesFactory() httptransport.BotLoginProfilesFactory {
	return func(ctx context.Context, db *sql.DB, stateDir, account, machine string, shellEnv ports.BotShellEnvironment) (app.LoginProfiles, error) {
		return botloginprofiles.New(ctx, db, stateDir, account, machine, projectassistantacp.InstalledLoginNative{ShellEnv: shellEnv})
	}
}
