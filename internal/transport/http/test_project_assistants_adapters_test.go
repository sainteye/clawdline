package http

import (
	"context"
	"database/sql"
	"io"
	"net/http"
	"sync"

	"github.com/sainteye/clawdline/internal/adapters/botcapabilities"
	"github.com/sainteye/clawdline/internal/adapters/botconnectorvault"
	"github.com/sainteye/clawdline/internal/adapters/botloginprofiles"
	"github.com/sainteye/clawdline/internal/adapters/projectassistantacp"
	"github.com/sainteye/clawdline/internal/adapters/projectassistantwebhook"
	"github.com/sainteye/clawdline/internal/app/ports"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/squad"
)

func testProjectAssistantOptions() []Option {
	return []Option{
		WithRoutineWebhook(testRoutineWebhookAdapter{}),
		WithBotExtensions(testBotExtensionsAdapter{}),
		WithBotLoginProfiles(testBotLoginProfilesFactory()),
	}
}

type testRoutineWebhookAdapter struct{}

func testRoutineWebhookLimits() projectassistantwebhook.Limits {
	return projectassistantwebhook.Limits{
		BodyBytes:            pa.MaxRoutineWebhookBodyBytes,
		DeliveryIDBytes:      pa.MaxRoutineDeliveryIDBytes,
		GitHubEventNameBytes: pa.MaxRoutineGitHubEventNameBytes,
		SecretMinBytes:       pa.MaxRoutineWebhookSecretBytes,
	}
}

func (testRoutineWebhookAdapter) ReadBody(r io.Reader) ([]byte, error) {
	body, err := projectassistantwebhook.ReadBody(r, testRoutineWebhookLimits())
	if err != nil {
		return nil, mapTestRoutineWebhookFailure(err)
	}
	return body, nil
}

func (testRoutineWebhookAdapter) Receive(secret string, headers http.Header, body []byte) (app.RoutineDelivery, error) {
	in, err := projectassistantwebhook.Receive(secret, headers, body, testRoutineWebhookLimits())
	return app.RoutineDelivery{DeliveryID: in.DeliveryID, Event: in.Event, Ignored: in.Ignored}, mapTestRoutineWebhookFailure(err)
}

func mapTestRoutineWebhookFailure(err error) error {
	if f := projectassistantwebhook.FailureOf(err); f != nil {
		switch f.Code {
		case projectassistantwebhook.Unauthorized:
			return paHTTPFailure(pa.ScopeDenied, "routine_webhook_unauthorized")
		case projectassistantwebhook.Invalid:
			return paHTTPFailure(pa.Invalid, "routine_webhook_invalid")
		case projectassistantwebhook.TooLarge:
			return paHTTPFailure(pa.CapacityFull, "routine_webhook_body")
		case projectassistantwebhook.LimitsInvalid:
			return paHTTPFailure(pa.Unsupported, "routine_webhook_limits")
		}
	}
	return err
}

func testBotLoginProfilesFactory() BotLoginProfilesFactory {
	return func(ctx context.Context, db *sql.DB, stateDir, account, machine string, shellEnv ports.BotShellEnvironment) (app.LoginProfiles, error) {
		return botloginprofiles.New(ctx, db, stateDir, account, machine, projectassistantacp.InstalledLoginNative{ShellEnv: shellEnv})
	}
}

type testBotExtensionsAdapter struct{}

func (testBotExtensionsAdapter) Build(db *sql.DB, stateDir, account, machine string, skills func(context.Context) ([]squad.Skill, error)) app.ExtensionInventory {
	return attachTestConnectorCredentials(botcapabilities.Inventory{State: stateDir, Skills: skills}, db, account, machine)
}

func (testBotExtensionsAdapter) AttachCredentials(existing app.ExtensionInventory, db *sql.DB, account, machine string) app.ExtensionInventory {
	if inv, ok := existing.(botcapabilities.Inventory); ok {
		return attachTestConnectorCredentials(inv, db, account, machine)
	}
	return existing
}

func attachTestConnectorCredentials(i botcapabilities.Inventory, db *sql.DB, account, machine string) botcapabilities.Inventory {
	var mu sync.Mutex
	var registry *botconnectorvault.Registry
	get := func(ctx context.Context) (*botconnectorvault.Registry, error) {
		mu.Lock()
		defer mu.Unlock()
		if registry != nil {
			return registry, nil
		}
		r, err := botconnectorvault.New(ctx, db, i.State, account, machine)
		if err == nil {
			registry = r
		}
		return r, err
	}
	i.Credential = func(ctx context.Context, b pa.Bot, ref pa.ExtensionRef) ([]byte, error) {
		r, err := get(ctx)
		if err != nil {
			return nil, err
		}
		value, _, err := r.Get(ctx, botconnectorvault.Scope{Bot: b, Ref: ref})
		return value, err
	}
	i.CaptureCredentialWithCleanup = func(b pa.Bot, ref pa.ExtensionRef) (func(context.Context) ([]byte, error), func(context.Context) error, func(context.Context) error) {
		var lock sync.Mutex
		var revision int64
		var release, quarantine func(context.Context) error
		var released bool
		credential := func(ctx context.Context) ([]byte, error) {
			lock.Lock()
			defer lock.Unlock()
			if released {
				return nil, paHTTPFailure(pa.Revoked, "connector_credential")
			}
			r, err := get(ctx)
			if err != nil {
				return nil, err
			}
			scope := botconnectorvault.Scope{Bot: b, Ref: ref}
			if revision == 0 {
				value, now, done, unknown, err := r.Acquire(ctx, scope)
				if err != nil {
					return nil, err
				}
				revision, release, quarantine = now, done, unknown
				return value, nil
			}
			if err = r.Check(ctx, scope, revision); err != nil {
				return nil, err
			}
			value, now, err := r.Get(ctx, scope)
			if err != nil {
				return nil, err
			}
			if now != revision {
				for idx := range value {
					value[idx] = 0
				}
				return nil, paHTTPFailure(pa.Revoked, "connector_credential")
			}
			return value, nil
		}
		done := func(ctx context.Context) error {
			lock.Lock()
			defer lock.Unlock()
			if released {
				return nil
			}
			if release != nil {
				if err := release(ctx); err != nil {
					return err
				}
			}
			released = true
			return nil
		}
		unknown := func(ctx context.Context) error {
			lock.Lock()
			defer lock.Unlock()
			if quarantine != nil {
				return quarantine(ctx)
			}
			return nil
		}
		return credential, done, unknown
	}
	i.CredentialAction = func(ctx context.Context, b pa.Bot, q pa.ConnectorCredentialAction, value []byte, secret bool, admit func(context.Context) error) (pa.ConnectorCredential, error) {
		r, err := get(ctx)
		if err != nil {
			return pa.ConnectorCredential{}, err
		}
		scope := botconnectorvault.Scope{Bot: b, Ref: q.Ref, Authority: q.Authority}
		if q.Action == "status" {
			if err = admit(ctx); err != nil {
				return pa.ConnectorCredential{}, err
			}
			return r.Status(ctx, scope)
		}
		return r.Apply(ctx, scope, q, value, secret, admit)
	}
	i.SuspendCredentials = func(ctx context.Context) error {
		mu.Lock()
		r := registry
		mu.Unlock()
		if r != nil {
			return r.Suspend(ctx)
		}
		return nil
	}
	i.CredentialTargetUsage = func() (int, bool) {
		mu.Lock()
		r := registry
		mu.Unlock()
		if r == nil {
			return 0, true
		}
		return r.SecretTargetUsage(), true
	}
	return i
}
