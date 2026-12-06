package daemon

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"errors"

	adapter "github.com/sainteye/clawdline/internal/adapters/botnetwork"
	"github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/adapters/peerstore"
	appnet "github.com/sainteye/clawdline/internal/app/botnetwork"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

type botNetworkAdapter struct{}

func newBotNetworkAdapter() httptransport.BotNetworkPort { return botNetworkAdapter{} }

func (botNetworkAdapter) NewStore(ctx context.Context, db *sql.DB, machine string) (httptransport.BotNetworkStore, error) {
	st, err := adapter.NewStore(ctx, db, machine)
	if err != nil || st == nil {
		return nil, err
	}
	return st, nil
}

func (botNetworkAdapter) NewAuthority(
	client *cloud.BotNetworkClient,
	st httptransport.BotNetworkStore,
	pairs *peerstore.Store,
	signer ed25519.PrivateKey,
	current func(context.Context) error,
) (httptransport.BotNetworkAuthority, error) {
	concrete, ok := st.(*adapter.Store)
	if !ok || concrete == nil {
		return nil, errors.New("botnetwork store type mismatch")
	}
	return &adapter.CloudAuthority{
		Client:  client,
		Store:   concrete,
		Pairs:   pairs,
		Signer:  signer,
		Current: current,
	}, nil
}

func (botNetworkAdapter) NewCloudRail(
	ctx context.Context,
	socket *cloud.Transport,
	service *appnet.Service,
	st httptransport.BotNetworkStore,
	signer ed25519.PrivateKey,
	account, machine string,
	current func(context.Context) error,
) (httptransport.BotNetworkRail, error) {
	concrete, ok := st.(*adapter.Store)
	if !ok || concrete == nil {
		return nil, errors.New("botnetwork store type mismatch")
	}
	rail, err := adapter.NewCloudRail(ctx, socket, service, concrete, signer, account, machine, current)
	if err != nil || rail == nil {
		return nil, err
	}
	return rail, nil
}

func (botNetworkAdapter) NewAssistantStore(ctx context.Context, db *sql.DB, account, machine string) (httptransport.BotAssistantStore, error) {
	st, err := adapter.NewAssistantStore(ctx, db, account, machine)
	if err != nil || st == nil {
		return nil, err
	}
	return st, nil
}

func (botNetworkAdapter) NewAssistantSealedSource(account, machine string, secret []byte, service *appnet.AssistantService) (httptransport.BotAssistantSealedSource, error) {
	src, err := adapter.NewAssistantSealedSource(account, machine, secret, service)
	if err != nil || src == nil {
		return nil, err
	}
	return src, nil
}
