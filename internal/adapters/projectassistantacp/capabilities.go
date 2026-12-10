// Package projectassistantacp implements a bounded ACP subprocess transport.
// The pending/incoming split is adapted from Codync host/src/agent/acp.rs at
// 234219cef2d3f991f0f7225ba89e3c99cdd34177; see third_party/codync/NOTICE.
package projectassistantacp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"

	"github.com/sainteye/clawdline/internal/adapters/antigravity"
	"github.com/sainteye/clawdline/internal/adapters/squadfiles"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/config"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// Configuration comes exclusively from the trusted host. There is no registry
// resolution, shell expansion, automatic installation or npx fallback.
type Configuration struct {
	Executable     string
	Arguments      []string
	Environment    []string
	geminiSettings string
	steerHooksPath string
	steerStateDir  string
	steerHelper    string
}

type ProviderOptions struct {
	Configurations map[pa.Agent]Configuration
	Limits         Limits
	// Verify supplies exact local version/auth/sandbox/memory evidence. It must
	// not initiate a model request. Missing evidence is a typed refusal.
	Verify func(context.Context, pa.Bot, Configuration) (pa.Capabilities, error)
	// ReadOnlyPermission classifies the actual native tool payload. A missing
	// classifier denies allow options; option labels are never authority.
	ReadOnlyPermission func([]byte) bool
	// OpenMCP optionally overrides the built-in bounded loopback server.
	// Without an override, Open requires host-bound OpenRequest.Tools.
	// Metadata reads/Capabilities never allocate a listener.
	OpenMCP func(context.Context, app.OpenRequest) (OwnedMCP, error)
}
type Provider struct{ o ProviderOptions }

var _ app.Provider = (*Provider)(nil)

func refusal(code pa.ErrorCode, field string) error { return &pa.Failure{Code: code, Field: field} }

func NewProvider(o ProviderOptions) (*Provider, error) {
	if err := o.Limits.Validate(); err != nil {
		return nil, err
	}
	configs := make(map[pa.Agent]Configuration, len(o.Configurations))
	for agent, c := range o.Configurations {
		if !agent.Valid() {
			return nil, refusal(pa.Unsupported, "agent")
		}
		if !filepath.IsAbs(c.Executable) {
			return nil, refusal(pa.Invalid, "trusted_executable")
		}
		c.Arguments = append([]string(nil), c.Arguments...)
		c.Environment = append([]string(nil), c.Environment...)
		configs[agent] = c
	}
	o.Configurations = configs
	return &Provider{o: o}, nil
}

func (p *Provider) Capabilities(ctx context.Context, bot pa.Bot) (pa.Capabilities, error) {
	_, caps, err := p.admit(ctx, bot)
	return caps, err
}

func (p *Provider) admit(ctx context.Context, bot pa.Bot) (Configuration, pa.Capabilities, error) {
	caps := pa.Capabilities{Key: bot.Key, Project: bot.Project, Agent: bot.Agent, NativeMemory: pa.NativeMemoryUnknown}
	c, ok := p.o.Configurations[bot.Agent]
	if !ok {
		return c, caps, refusal(pa.AdapterNotFound, "trusted_executable")
	}
	info, err := os.Stat(c.Executable)
	if err != nil || !info.Mode().IsRegular() {
		return c, caps, refusal(pa.AdapterNotFound, "trusted_executable")
	}
	if p.o.Verify == nil {
		return c, caps, refusal(pa.ReadOnlyUnverified, "native_evidence")
	}
	caps, err = p.o.Verify(ctx, bot, c)
	if err != nil {
		return c, caps, err
	}
	if caps.Agent != bot.Agent || caps.Key != bot.Key || caps.Project != bot.Project {
		return c, caps, refusal(pa.ScopeDenied, "capability_scope")
	}
	if err = pa.CheckCapabilities(caps); err != nil {
		return c, caps, err
	}
	return c, caps, nil
}

func (p *Provider) Open(ctx context.Context, q app.OpenRequest, sink func(context.Context, app.ProtocolEvent) error) (app.ProviderSession, error) {
	notStarted := func(err error) (app.ProviderSession, error) { return nil, &app.OpenNotStarted{Cause: err} }
	if sink == nil {
		return notStarted(refusal(pa.Invalid, "acp_client"))
	}
	if err := pa.CheckFence(q.Binding.Fence, q.Binding.Fence); err != nil {
		return notStarted(err)
	}
	c, caps, err := p.admit(ctx, q.Bot)
	if err != nil {
		return notStarted(err)
	}
	if err = pa.CheckExecutionCapabilities(caps, q.Binding.Fence); err != nil {
		return notStarted(err)
	}
	if q.Binding.Revoked || q.Binding.Agent != q.Bot.Agent || q.Binding.LoginProfile != q.Bot.LoginProfile || q.Binding.Fence.ConversationID != q.Bot.ConversationID || q.Binding.InstructionRevision != q.Bot.Instructions.Revision {
		return notStarted(refusal(pa.ScopeDenied, "execution_binding"))
	}
	if q.Resume && (!caps.Resume || q.Binding.NativeSessionID == "") {
		return nil, refusal(pa.ResumeUnsupported, "native_session")
	}
	if (caps.SendMessage || len(q.Extensions.Connectors) > 0) && (p.o.Limits.RPCPending < 2 || q.Tools == nil && p.o.OpenMCP == nil) {
		return notStarted(refusal(pa.AdapterNotFound, "owned_mcp"))
	}
	assets, err := prepareExtensionFiles(&q)
	if err != nil {
		return notStarted(err)
	}
	if assets != "" {
		guidance, e := squadfiles.PublishBotSkills(assets, q.Extensions.Folders)
		if e != nil {
			_ = os.RemoveAll(assets)
			return notStarted(refusal(pa.Invalid, "skill_materialization"))
		}
		q.Extensions.Skills += guidance
	}
	var steerSrv *antigravity.SteerHookServer
	var steerClient atomic.Pointer[Client]
	if c.steerHooksPath != "" && c.steerHelper != "" {
		if srv, sErr := antigravity.ListenSteerHook(c.steerStateDir, func(ctx context.Context, req antigravity.SteerHookRequest) ([]string, error) {
			if cl := steerClient.Load(); cl != nil {
				return cl.handleHookSteer(ctx, req)
			}
			return nil, nil
		}); sErr == nil {
			if wErr := antigravity.WriteSteerHooksFile(c.steerHooksPath, c.steerHelper, srv.SocketPath()); wErr == nil {
				steerSrv = srv
			} else {
				srv.Close()
			}
		}
	}
	c.Environment = append(slices.Clip(c.Environment),
		config.BotNativeProcessEnv+"=1", config.BotCallbackBindingEnv+"="+q.Binding.Fence.BindingID)
	if q.ScratchDir != "" {
		c.Environment = append(c.Environment, "CLAWDLINE_BOT_SCRATCH="+q.ScratchDir)
	}
	proc, err := StartProcess(ctx, ProcessOptions{Configuration: c, Directory: q.Directory, Limits: p.o.Limits})
	if err != nil {
		if steerSrv != nil {
			steerSrv.Close()
			_ = os.Remove(c.steerHooksPath)
		}
		// StartProcess can fail after an uncertain startup cleanup. Preserve
		// materialized files unless startup is known to have had no effect.
		return nil, err
	}
	// The default classifier binds host-verified identity, never identity
	// asserted inside a permission payload. Explicit host classifiers remain
	// responsible for their separately verified enforcement boundary.
	classify := p.o.ReadOnlyPermission
	if classify == nil {
		classify = NewReadOnlyPermissionClassifier(caps.Agent, caps.AdapterVersion)
	}
	client, err := newClient(proc, p.o.Limits, q.Binding.Fence, sink, classify, q.Bot.Agent)
	if err != nil {
		if steerSrv != nil {
			steerSrv.Close()
			_ = os.Remove(c.steerHooksPath)
		}
		cleanup, cancel := context.WithTimeout(context.Background(), p.o.Limits.CleanupTimeout)
		defer cancel()
		return nil, errors.Join(err, proc.Close(cleanup))
	}
	if steerSrv != nil {
		client.steer.server = steerSrv
		client.steer.hooksPath = c.steerHooksPath
		steerClient.Store(client)
	}
	client.caps.adapterVersion = caps.AdapterVersion
	client.caps.geminiSettings = c.geminiSettings
	client.caps.extensionFiles = assets
	if caps.SendMessage || len(q.Extensions.Connectors) > 0 {
		var lease OwnedMCP
		if p.o.OpenMCP != nil {
			lease, err = p.o.OpenMCP(ctx, q)
		} else {
			lease, err = client.openMCP(ctx, q)
		}
		// A partial allocation remains owned even when its factory fails.
		if lease.Revoke != nil || lease.URL != "" || lease.BearerToken != "" {
			client.mcp.owned = &lease
		}
		if err == nil {
			err = lease.validate(q.Binding.Fence)
		}
	}
	if err == nil {
		err = client.initialize(ctx, q)
	}
	if err != nil {
		cleanup, cancel := context.WithTimeout(context.Background(), p.o.Limits.CleanupTimeout)
		defer cancel()
		if cleanupErr := client.Close(cleanup); cleanupErr != nil {
			// Engine retains this handle and slot until an explicit cleanup
			// succeeds. Returning nil would discard the partial resource.
			return client, errors.Join(refusal(pa.ExecutionEffectUnknown, "owned_cleanup"), err, cleanupErr)
		}
		if pa.Code(err) == pa.ResumeUnsupported {
			return nil, err
		}
		if client.SessionID() == "" {
			return notStarted(err)
		}
		// Return the closed handle so the runtime can release its slot
		// without treating an unclassified Open as safe to replay.
		return client, err
	}
	return client, nil
}
