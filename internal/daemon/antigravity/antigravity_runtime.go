package antigravity

import (
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/sainteye/clawdline/internal/adapters/antigravity"
	"github.com/sainteye/clawdline/internal/adapters/process"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/terminal"
	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/session"
)

type AntigravityRuntimeOptions struct {
	Admit                 antigravity.HookAdmission
	PreInvocationResponse antigravity.HookResponse
	PreToolUseResponse    antigravity.HookResponse
	AfterObservation      antigravity.HookObservation
}

type antigravityRuntimePort struct{ server *Service }

func (p antigravityRuntimePort) VerifyAntigravityProcess(ctx context.Context, pid int) (ports.AntigravityProcess, error) {
	if b := p.server.antigravityBridge.Load(); b != nil {
		return b.VerifyAntigravityProcess(ctx, pid)
	}
	return ports.AntigravityProcess{}, &antigravity.BridgeError{Code: "antigravity_runtime_inactive"}
}
func (p antigravityRuntimePort) AntigravityBinding(ctx context.Context, s session.Session) (ports.AntigravityBinding, error) {
	if b := p.server.antigravityBridge.Load(); b != nil {
		return b.AntigravityBinding(ctx, s)
	}
	return ports.AntigravityBinding{}, &antigravity.BridgeError{Code: "antigravity_runtime_inactive"}
}

// wireAntigravity installs indirections before inventory's method value is
// captured. Start only publishes one bridge; no copied inventory becomes stale.
func (s *Service) wireAntigravity(processes *process.PS) {
	port := antigravityRuntimePort{s}
	if processes != nil {
		processes.Antigravity = port
	}
	if s.identity != nil {
		s.identity.SetAntigravityBindings(port)
	}
	for _, h := range s.terminals {
		if t, ok := h.(*terminal.Tmux); ok {
			t.Antigravity = func(ctx context.Context, id, tty string) (ports.AntigravityProcess, error) {
				// Before Start there is no native listener or provider reader.
				if s.antigravityBridge.Load() == nil {
					return ports.AntigravityProcess{}, &antigravity.BridgeError{Code: "antigravity_runtime_inactive"}
				}
				return t.AntigravityPaneProcess(ctx, id, tty, port)
			}
		}
	}
}

type normalizedAntigravityReader struct {
	native *antigravity.NativeProcessReader
}

func (r normalizedAntigravityReader) ReadAntigravityProcess(ctx context.Context, pid int) (ports.AntigravityProcess, error) {
	p, err := r.native.ReadAntigravityProcess(ctx, pid)
	if err == nil {
		p.TTY = strings.TrimPrefix(p.TTY, "/dev/")
	}
	return p, err
}

func (r normalizedAntigravityReader) ReadAntigravityExecutionPlan(ctx context.Context, pid int) (antigravity.NativeExecutionPlan, error) {
	plan, err := r.native.ReadAntigravityExecutionPlan(ctx, pid)
	if err == nil {
		plan.Process.TTY = strings.TrimPrefix(plan.Process.TTY, "/dev/")
	}
	return plan, err
}

func (s *Service) installation(ctx context.Context) antigravity.Installation {
	if s.antigravityInstallation != nil {
		return s.antigravityInstallation(ctx)
	}
	return antigravityResolver().Snapshot(ctx)
}

// StartAntigravity owns cancellation, Close and the Serve join. Construction
// and inactive installation checks start no listener or background goroutine.
// stop is concurrent-safe and idempotent. No stale socket is ever unlinked.
func (s *Service) StartAntigravity(ctx context.Context, options AntigravityRuntimeOptions) (func(), error) {
	s.antigravityRuntimeMu.Lock()
	defer s.antigravityRuntimeMu.Unlock()
	if ctx.Err() != nil {
		return nil, &antigravity.BridgeError{Code: "antigravity_runtime_cancelled"}
	}
	if s.antigravityRuntimeStarted {
		return nil, &antigravity.BridgeError{Code: "antigravity_runtime_started"}
	}
	info := s.installation(ctx)
	if !info.InstalledKnown {
		return nil, &antigravity.BridgeError{Code: "antigravity_runtime_installation_unavailable"}
	}
	if !info.Installed {
		return nil, &antigravity.BridgeError{Code: "antigravity_runtime_inactive"}
	}
	if !info.Compatible {
		return nil, &antigravity.BridgeError{Code: "antigravity_runtime_incompatible"}
	}
	dir, err := antigravity.ProviderStateDir(s.cfg.Dir)
	if err != nil {
		return nil, err
	}
	native := antigravity.NewNativeProcessReader(func(ctx context.Context, pid int, tty string) (string, error) {
		for _, host := range s.terminals {
			resolver, ok := host.(interface {
				ExactAntigravityTerminal(context.Context, int, string) (string, error)
			})
			if !ok {
				continue
			}
			mapped, err := resolver.ExactAntigravityTerminal(ctx, pid, tty)
			// Unreadable supported backends cannot be treated as absence.
			if err != nil {
				return "", err
			}
			if mapped != "" {
				return mapped, nil
			}
		}
		return "", nil
	})
	home, err := s.antigravityRecordHome()
	if err != nil {
		return nil, &antigravity.BridgeError{Code: "antigravity_configuration_invalid"}
	}
	bridge, err := antigravity.NewBridge(home, filepath.Join(dir, "observations.json"), info.Path, normalizedAntigravityReader{native}, transcript.AntigravityPath)
	if err != nil {
		return nil, err
	}
	service, err := antigravity.ListenHookService(antigravity.HookServiceConfig{StateDir: dir, Bridge: bridge, Admit: options.Admit, PreInvocationResponse: options.PreInvocationResponse, PreToolUseResponse: options.PreToolUseResponse, AfterObservation: options.AfterObservation})
	if err != nil {
		return nil, err
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	s.antigravityRuntimeStarted = true
	s.antigravityBridge.Store(bridge)
	withdrawPolicy := s.publishAntigravityPolicy(runCtx)
	go func() {
		defer close(done)
		defer s.antigravityBridge.CompareAndSwap(bridge, nil)
		defer withdrawPolicy()
		if err := service.Serve(runCtx); err != nil && runCtx.Err() == nil {
			var typed *antigravity.BridgeError
			if errors.As(err, &typed) {
				log.Printf("antigravity: %s", typed.Code)
			} else {
				log.Print("antigravity: antigravity_hook_failed")
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			withdrawPolicy()
			cancel()
			service.Close()
			<-done
			s.antigravityRuntimeMu.Lock()
			s.antigravityRuntimeStarted = false
			s.antigravityRuntimeMu.Unlock()
		})
	}, nil
}

// Runtime identity and private proof use the same native record home. Tests
// supply an isolated transcript Host; production never guesses from a payload.
func (s *Service) antigravityRecordHome() (string, error) {
	if s.identity != nil && s.identity.Home != "" {
		return s.identity.Home, nil
	}
	return os.UserHomeDir()
}

var antigravityResolver = sync.OnceValue(func() *antigravity.Resolver {
	return antigravity.NewResolver(antigravity.DefaultCandidates(), nil)
})

func antigravityStartAssistant(info antigravity.Installation) contract.StartAssistant {
	state := contract.StartIntegrationStateMissing
	if info.Installed && info.Reason == "provider_cli_incompatible" {
		state = contract.StartIntegrationStateIncompatible
	}
	var installed *bool
	if info.InstalledKnown {
		installed = &info.Installed
	}
	return contract.StartAssistant{ID: projects.AssistantAntigravity, Label: "Gemini",
		Availability: contract.StartAvailabilityUnknown, Installed: installed,
		Version: info.Version, AuthState: contract.StartAuthState(info.AuthState),
		IntegrationState: state, Capabilities: &contract.StartCapabilities{}}
}
