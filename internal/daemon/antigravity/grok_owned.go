package antigravity

import (
	"context"
	"errors"
	"log"
	"net/http"
	"path/filepath"
	"sync"

	"github.com/sainteye/clawdline/internal/adapters/antigravity"
	"github.com/sainteye/clawdline/internal/adapters/antigravitysession"
	"github.com/sainteye/clawdline/internal/adapters/grok"
	"github.com/sainteye/clawdline/internal/adapters/providerquota"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/session"
)

var grokResolver = sync.OnceValue(func() *antigravity.Resolver { return grok.NewResolver(grok.DefaultCandidates(), nil) })

func (s *Service) OwnedHost(assistant session.Assistant) *antigravitysession.Host {
	switch assistant {
	case session.AssistantAntigravity:
		return s.antigravitySessions.Load()
	case session.AssistantGrok:
		return s.grokSessions.Load()
	default:
		return nil
	}
}

// CompareAndSwapOwnedHost publishes or withdraws a provider host without
// letting a stale owner replace a newer one.
func (s *Service) CompareAndSwapOwnedHost(assistant session.Assistant, previous, next *antigravitysession.Host) bool {
	switch assistant {
	case session.AssistantAntigravity:
		return s.antigravitySessions.CompareAndSwap(previous, next)
	case session.AssistantGrok:
		return s.grokSessions.CompareAndSwap(previous, next)
	default:
		return false
	}
}

func (s *Service) OwnedHosts() []*antigravitysession.Host {
	var hosts []*antigravitysession.Host
	if h := s.antigravitySessions.Load(); h != nil {
		hosts = append(hosts, h)
	}
	if h := s.grokSessions.Load(); h != nil {
		hosts = append(hosts, h)
	}
	return hosts
}

func grokStartAssistant(info antigravity.Installation) contract.StartAssistant {
	state := contract.StartIntegrationStateMissing
	if info.Installed && info.Reason == "provider_cli_incompatible" {
		state = contract.StartIntegrationStateIncompatible
	}
	var installed *bool
	if info.InstalledKnown {
		installed = &info.Installed
	}
	return contract.StartAssistant{ID: "grok", Label: "Grok", Installed: installed, Version: info.Version,
		Availability: contract.StartAvailabilityUnknown, AuthState: contract.StartAuthStateUnknown,
		IntegrationState: state, Capabilities: &contract.StartCapabilities{}}
}

// StartGrokSessions installs a dormant source. Only a person's open or admitted
// dispatch starts the coding CLI; inventory never authenticates or prompts it.
func (s *Service) StartGrokSessions(ctx context.Context) (func(), error) {
	installation := grokResolver().Snapshot(ctx)
	if !installation.Compatible {
		return func() {}, nil
	}
	h, err := antigravitysession.New(ctx, s.GrokHostOptions(installation.Path, grok.AccountDir(), nil))
	if err != nil {
		return nil, err
	}
	if !s.CompareAndSwapOwnedHost(session.AssistantGrok, nil, h) {
		h.Shutdown()
		return nil, ownedAntigravityUnavailable()
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			if err := h.Shutdown(); err != nil {
				log.Print("grok: owned_session_cleanup_failed")
			}
			s.CompareAndSwapOwnedHost(session.AssistantGrok, h, nil)
		})
	}, nil
}

// GrokHostOptions configures the protocol host with shared Session callbacks.
func (s *Service) GrokHostOptions(executable, accountDir string, args []string) antigravitysession.Options {
	return antigravitysession.Options{Assistant: session.AssistantGrok, Executable: executable, AccountDir: accountDir,
		Args: args, StateDir: filepath.Join(s.cfg.Dir, "grok-sessions"),
		TurnComplete: s.runtime.Title, PromptAccepted: s.runtime.Title}
}

func ownedLabel(assistant string) string {
	if assistant == "grok" {
		return "Grok"
	}
	return "Gemini"
}

// RenewGrokSignIn runs the verified CLI's silent refresh.
func (s *Service) RenewGrokSignIn(ctx context.Context) error {
	installation := grokResolver().Snapshot(ctx)
	if installation.Reason == "provider_cli_busy" || installation.Reason == "provider_cli_unreadable" {
		return providerquota.ErrRenewalUnavailable
	}
	if !installation.Compatible || installation.Path == "" {
		return errors.New("grok CLI is not installed")
	}
	return grok.Renew(ctx, installation.Path)
}

// OwnedStartRefusal maps provider failures onto the Session start response.
func (s *Service) OwnedStartRefusal(assistant string, err error) app.StartRefusal {
	name := ownedLabel(assistant)
	if ownedAuthRequired(err) {
		return app.StartRefusal{Status: http.StatusConflict, Code: "assistant_sign_in_required", Message: name + " is installed but not signed in. Sign in on this machine, then retry this Session.", App: name}
	}
	return app.StartRefusal{Status: http.StatusConflict, Code: "provider_start_failed", Message: err.Error(), App: name}
}

func ownedAuthRequired(err error) bool {
	var coded interface{ ProcessErrorCode() string }
	return errors.As(err, &coded) && coded.ProcessErrorCode() == "auth_required"
}
