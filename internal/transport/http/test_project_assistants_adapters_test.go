package http

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"errors"

	"github.com/sainteye/clawdline/internal/adapters/botcapabilities"
	"github.com/sainteye/clawdline/internal/adapters/botconnectorvault"
	"github.com/sainteye/clawdline/internal/adapters/botloginprofiles"
	botnetworkadapter "github.com/sainteye/clawdline/internal/adapters/botnetwork"
	"github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/adapters/peerstore"
	"github.com/sainteye/clawdline/internal/adapters/projectassistantacp"
	"github.com/sainteye/clawdline/internal/adapters/projectassistantwebhook"
	"github.com/sainteye/clawdline/internal/adapters/updatecheck"
	appnet "github.com/sainteye/clawdline/internal/app/botnetwork"
	"github.com/sainteye/clawdline/internal/app/ports"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/squad"
)

// testProjectAssistantOptions wires the exact production project-assistant
// adapters into unit tests that construct *Server via httptransport.New directly.
func testProjectAssistantOptions() []Option {
	return []Option{
		WithRoutineWebhook(projectassistantwebhook.RoutinePort{}),
		WithBotExtensions(testBotExtensionsAdapter{}),
		WithBotLoginProfiles(func(ctx context.Context, db *sql.DB, stateDir, account, machine string, shellEnv ports.BotShellEnvironment) (app.LoginProfiles, error) {
			return botloginprofiles.New(ctx, db, stateDir, account, machine, projectassistantacp.InstalledLoginNative{ShellEnv: shellEnv})
		}),
		WithBotNetwork(testBotNetworkAdapter{}),
		WithProjectSync(testProjectSyncFactory()),
		WithProjectLinks(newTestProjectLinksPort()),
		WithUpdateChecker(func(webRoot string) UpdateCheckerPort { return updatecheck.New(webRoot) }),
	}
}

type testBotExtensionsAdapter struct{}

func (testBotExtensionsAdapter) Build(db *sql.DB, stateDir, account, machine string, skills func(context.Context) ([]squad.Skill, error)) app.ExtensionInventory {
	return botconnectorvault.AttachInventory(botcapabilities.Inventory{State: stateDir, Skills: skills}, db, account, machine)
}

func (testBotExtensionsAdapter) AttachCredentials(existing app.ExtensionInventory, db *sql.DB, account, machine string) app.ExtensionInventory {
	if inv, ok := existing.(botcapabilities.Inventory); ok {
		return botconnectorvault.AttachInventory(inv, db, account, machine)
	}
	return existing
}

type testBotNetworkAdapter struct{}

func (testBotNetworkAdapter) NewStore(ctx context.Context, db *sql.DB, machine string) (BotNetworkStore, error) {
	st, err := botnetworkadapter.NewStore(ctx, db, machine)
	if err != nil || st == nil {
		return nil, err
	}
	return st, nil
}

func (testBotNetworkAdapter) NewAuthority(
	client *cloud.BotNetworkClient,
	st BotNetworkStore,
	pairs *peerstore.Store,
	signer ed25519.PrivateKey,
	current func(context.Context) error,
) (BotNetworkAuthority, error) {
	concrete, ok := st.(*botnetworkadapter.Store)
	if !ok || concrete == nil {
		return nil, errors.New("botnetwork store type mismatch")
	}
	return &botnetworkadapter.CloudAuthority{
		Client:  client,
		Store:   concrete,
		Pairs:   pairs,
		Signer:  signer,
		Current: current,
	}, nil
}

func (testBotNetworkAdapter) NewCloudRail(
	ctx context.Context,
	socket *cloud.Transport,
	service *appnet.Service,
	st BotNetworkStore,
	signer ed25519.PrivateKey,
	account, machine string,
	current func(context.Context) error,
) (BotNetworkRail, error) {
	concrete, ok := st.(*botnetworkadapter.Store)
	if !ok || concrete == nil {
		return nil, errors.New("botnetwork store type mismatch")
	}
	rail, err := botnetworkadapter.NewCloudRail(ctx, socket, service, concrete, signer, account, machine, current)
	if err != nil || rail == nil {
		return nil, err
	}
	return rail, nil
}

func (testBotNetworkAdapter) NewAssistantStore(ctx context.Context, db *sql.DB, account, machine string) (BotAssistantStore, error) {
	st, err := botnetworkadapter.NewAssistantStore(ctx, db, account, machine)
	if err != nil || st == nil {
		return nil, err
	}
	return st, nil
}

func (testBotNetworkAdapter) NewAssistantSealedSource(account, machine string, secret []byte, service *appnet.AssistantService) (BotAssistantSealedSource, error) {
	src, err := botnetworkadapter.NewAssistantSealedSource(account, machine, secret, service)
	if err != nil || src == nil {
		return nil, err
	}
	return src, nil
}
