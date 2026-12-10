// Package cloudhttp serves Cloud management, pairing, and remote machine work.
package cloudhttp

import (
	"context"
	"sync"
	"time"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/adapters/store"
	peerapp "github.com/sainteye/clawdline/internal/app/agenthandoff"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/agenthandoff"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/transport/cloud/enrollment"
	cloudpeer "github.com/sainteye/clawdline/internal/transport/cloud/peer"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// Enrollment holds the wired pairing, browser-invite, and rekey services
// injected directly by the daemon without forwarding through cloud.Link.
type Enrollment struct {
	Pairing  *enrollment.Pairing
	Identity *enrollment.IdentityPairing
	Invites  *enrollment.BrowserInvites
	Rekey    *enrollment.RekeyController
}

// PublishService is the wired snapshot publisher injected directly by the
// daemon without forwarding through cloud.Link.
type PublishService interface {
	TaskListChanged()
	TaskListReading() capacity.Reading
	MayHaveSessionViewer(id string, maxAge time.Duration) bool
	ProbeSessionViewer(ctx context.Context, id string, maxAge time.Duration)
}

// TerminalService is the wired terminal and direct-carrier subsystem injected
// directly by the daemon without forwarding through cloud.Link.
type TerminalService interface {
	Capacity(name string) capacity.Reading
}

// PeerService is the wired machine-peer subsystem injected directly by the
// daemon without forwarding through cloud.Link.
type PeerService interface {
	PublishPeer(context.Context, agenthandoff.Request, []byte) (peerapp.Result, error)
	ControlPeer(context.Context, cloudpeer.PeerControlInput) (cloudpeer.PeerControlResult, error)
	PublishTaskStart(context.Context, agenthandoff.TaskStart, []byte) (cloudpeer.TaskStartSubmission, error)
	RetryTaskStart(context.Context, string) (cloudpeer.TaskStartSubmission, error)
	PublishTaskEvent(context.Context, agenthandoff.TaskEvent, []byte) error
	InspectPeer(context.Context, agenthandoff.Endpoint, string, string) ([]byte, error)
	IngressUsage() (int, bool)
}

// Options locates the module's persistent state.
type Options struct {
	StateDir string
}

// BrokerLedger is the narrow task-record lookup Cloud pairing routes use.
type BrokerLedger interface {
	Record(ctx context.Context, id string) (brokerstate.Record, string, error)
}

// BrokerActions is the narrow remote-task and pairing-dispatch surface Cloud routes use.
type BrokerActions interface {
	RemoteTaskNotice(ctx context.Context, sessionID, text, key string) (outboxsvc.Relayed, error)
	DispatchPairingAgent(ctx context.Context, run outboxsvc.PairingAgentRun) (dispatchsvc.Dispatched, error)
	OpenRemoteTask(ctx context.Context, taskID, projectDir string, body agenthandoff.TaskBody) (string, error)
}

// BrokerPort scopes cloudhttp to the exact broker methods it uses.
type BrokerPort struct {
	Ledger  BrokerLedger
	Actions BrokerActions
}

// Runtime connects Cloud routes and ingress to shared daemon services.
type Runtime struct {
	Store                *store.Store
	Broker               *BrokerPort
	DispatchPairingAgent func(context.Context, outboxsvc.PairingAgentRun) (dispatchsvc.Dispatched, error)
	ReadPairingTask      func(context.Context, string) (brokerstate.Record, error)
	AssistantInstalled   func(string, time.Time) bool
	Version              func() string
	ProjectDir           func(context.Context, string) (string, bool)
	AdmitExecution       func(context.Context, string, string, string) error
	FreshReading         func(context.Context) session.Inventory
	ObserveExecutions    func(context.Context, session.Inventory, []session.Session) map[string]string
	Inventory            func(context.Context) (projects, sessions any, assistants []contract.StartAssistant)
}

// Service owns Cloud route handling, onboarding, and the local viewer client.
type Service struct {
	stateDir string
	runtime  Runtime

	viewerMu        sync.Mutex
	viewer          *adaptercloud.ViewerClient
	viewerSignature string
	viewerCancel    context.CancelFunc
	viewerClosed    bool

	cloudReload  func() error
	cloudLoginMu sync.Mutex
	cloudLogin   cloudLoginAttempt

	peerMu sync.RWMutex
	peer   PeerService

	enrollmentMu sync.RWMutex
	enroll       *Enrollment

	publishMu sync.RWMutex
	publish   PublishService

	terminalMu sync.RWMutex
	terminal   TerminalService
}

// SetTerminalService binds or clears the live terminal subsystem for this daemon.
func (s *Service) SetTerminalService(t TerminalService) {
	s.terminalMu.Lock()
	s.terminal = t
	s.terminalMu.Unlock()
}

func (s *Service) terminalService() TerminalService {
	s.terminalMu.RLock()
	t := s.terminal
	s.terminalMu.RUnlock()
	return t
}

// SetPublishService binds or clears the live snapshot publisher for this daemon.
func (s *Service) SetPublishService(p PublishService) {
	s.publishMu.Lock()
	s.publish = p
	s.publishMu.Unlock()
}

func (s *Service) publishService() PublishService {
	s.publishMu.RLock()
	p := s.publish
	s.publishMu.RUnlock()
	return p
}

// TaskListChanged notifies the active snapshot publisher that a task row moved.
func (s *Service) TaskListChanged() {
	if pub := s.publishService(); pub != nil {
		pub.TaskListChanged()
	}
}

// MayHaveSessionViewer reports whether a Cloud viewer may be watching id.
// Disabled, unconfigured, or update-gated lines report (false, true); an
// enabled, configured line with no wired publisher (reload or wire failure)
// fails closed with (true, true).
func (s *Service) MayHaveSessionViewer(id string, maxAge time.Duration) (bool, bool) {
	if pub := s.publishService(); pub != nil {
		return pub.MayHaveSessionViewer(id, maxAge), true
	}
	line, ok := httptransport.RegisteredCloudLine(s.stateDir)
	if !ok || httptransport.CloudRuntimeBlocked(line) {
		return false, true
	}
	st := line.Status()
	if !st.Enabled || !st.Configured {
		return false, true
	}
	return true, true
}

// ProbeSessionViewer refreshes one Session's rich-row audience receipt when a
// snapshot publisher is wired.
func (s *Service) ProbeSessionViewer(ctx context.Context, id string, maxAge time.Duration) {
	if pub := s.publishService(); pub != nil {
		pub.ProbeSessionViewer(ctx, id, maxAge)
	}
}

// SetEnrollment binds or clears the live Cloud enrollment services for this daemon,
// cancelling any superseded in-flight pairing attempts.
func (s *Service) SetEnrollment(e *Enrollment) {
	s.enrollmentMu.Lock()
	prev := s.enroll
	s.enroll = e
	s.enrollmentMu.Unlock()
	if prev != nil && prev != e {
		if prev.Pairing != nil {
			prev.Pairing.Close()
		}
		if prev.Identity != nil {
			prev.Identity.Cancel()
		}
		if prev.Invites != nil {
			prev.Invites.CancelAll()
		}
	}
}

func (s *Service) enrollment() *Enrollment {
	s.enrollmentMu.RLock()
	e := s.enroll
	s.enrollmentMu.RUnlock()
	return e
}

// SetPeerService binds or clears the live machine-peer service for this daemon.
func (s *Service) SetPeerService(p PeerService) {
	s.peerMu.Lock()
	s.peer = p
	s.peerMu.Unlock()
}

func (s *Service) peerService() PeerService {
	s.peerMu.RLock()
	p := s.peer
	s.peerMu.RUnlock()
	return p
}

// New constructs a standalone Cloud module.
func New(opts Options) *Service {
	return &Service{stateDir: opts.StateDir}
}

// BindRuntime attaches shared daemon dependencies before serving requests.
func (s *Service) BindRuntime(runtime Runtime) {
	s.runtime = runtime
}

// Close cancels the viewer and prevents new viewer operations during shutdown.
func (s *Service) Close() error {
	s.viewerMu.Lock()
	defer s.viewerMu.Unlock()
	s.viewerClosed = true
	if s.viewerCancel != nil {
		s.viewerCancel()
		s.viewer.Stop()
		s.viewerCancel, s.viewer = nil, nil
	}
	return nil
}

func (s *Service) executionMachine() string {
	if line, ok := httptransport.RegisteredCloudLine(s.stateDir); ok {
		return line.Status().MachineID
	}
	return ""
}

func (s *Service) version() string {
	if s.runtime.Version != nil {
		return s.runtime.Version()
	}
	return ""
}

func (s *Service) assistantInstalled(assistant string, now time.Time) bool {
	return s.runtime.AssistantInstalled != nil && s.runtime.AssistantInstalled(assistant, now)
}
