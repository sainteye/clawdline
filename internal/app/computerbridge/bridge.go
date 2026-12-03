package computerbridge

import (
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/domain/computer"
)

// Options configure a Bridge. Zero durations take the registered bounds.
type Options struct {
	StateDir    string
	Driver      computer.Driver
	Liveness    computer.LivenessChecker
	Secret      computer.SecretFieldVerifier
	BotPolicy   func(botID string) (computer.BotPolicy, bool)
	Now         func() time.Time
	FS          FileSystem
	Platform    Platform
	CallTimeout time.Duration
	LockWait    time.Duration
	HolderLapse time.Duration
	PersonLease time.Duration
	// ApprovalWait bounds the wait for the person's approval.
	ApprovalWait time.Duration
	// RequireApproval makes every agent call wait for the person's approval
	// unless its lock epoch or a temporary window is already approved.
	RequireApproval bool
	// ScreenLocked reports whether the interactive screen is locked right now.
	// Nil means unlocked or unknown on this platform.
	ScreenLocked func() bool
}

// Platform is what the platform driver can guarantee.
type Platform struct {
	// BackgroundPixelVerified is true where a coordinate action is proven to
	// reach only the bound window; false (e.g. Sway) makes pixel-targeted
	// actions under an allowlist fail closed.
	BackgroundPixelVerified bool
}

type panelSnap struct {
	deviceID, panelID string
	epoch             uint64
}

type holder struct {
	actor          computer.Actor
	lockEpoch      uint64
	acquiredAt     time.Time
	lastActivityAt time.Time
	released       bool
	approved       bool
}

// Bridge is the single governor of computer control on this machine.
type Bridge struct {
	opts Options

	mu            sync.Mutex
	changed       chan struct{}
	settings      computer.Settings
	stateError    bool
	lockEpoch     uint64
	controlEpoch  uint64
	snapshotEpoch uint64
	// controlSnap is the snapshot epoch last issued to the controlling
	// panel; only that panel's own snapshots move it, so a watching panel
	// never invalidates the controller's aim. lastSnap remembers which panel
	// took the newest snapshot so a takeover can keep it.
	controlSnap uint64
	lastSnap    panelSnap
	holder      *holder
	human       *computer.HumanControl
	waiters     int
	queued      int
	inFlight    int
	quarantined bool
	quarGen     uint64
	targets     *targets
	audit       *auditLog
	// pending is the one approval request waiting for the person;
	// approvedUntil is a temporary window in which every call is approved.
	pending       *pendingApproval
	approvedUntil time.Time
	lastView      *LastView
	viewSeq       uint64
}

// New loads settings and the audit. A corrupt settings file leaves the
// bridge disabled and stopped, never silently re-enabled.
func New(opts Options) *Bridge {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.FS == nil {
		opts.FS = osFS{}
	}
	if opts.Secret == nil {
		opts.Secret = computer.FailClosedSecretVerifier{}
	}
	if opts.CallTimeout <= 0 {
		opts.CallTimeout = CallTimeoutSeconds * time.Second
	}
	if opts.LockWait <= 0 {
		opts.LockWait = LockWaitSeconds * time.Second
	}
	if opts.HolderLapse <= 0 {
		opts.HolderLapse = HolderLapseSeconds * time.Second
	}
	if opts.ApprovalWait <= 0 {
		opts.ApprovalWait = ApprovalWaitSeconds * time.Second
	}
	if opts.PersonLease <= 0 {
		opts.PersonLease = PersonLeaseSeconds * time.Second
	}
	b := &Bridge{opts: opts, changed: make(chan struct{}), targets: newTargets()}
	b.settings, b.stateError = loadSettings(opts.FS, opts.StateDir)
	b.syncDriverKindLocked()
	b.audit = openAudit(opts.FS, opts.StateDir)
	return b
}

type driverKindSetter interface {
	SetKind(computer.DriverKind)
}

func (b *Bridge) syncDriverKindLocked() {
	if s, ok := b.opts.Driver.(driverKindSetter); ok {
		s.SetKind(b.settings.Driver.Effective())
	}
}

// broadcastLocked wakes every waiter; callers hold mu.
func (b *Bridge) broadcastLocked() {
	close(b.changed)
	b.changed = make(chan struct{})
}

// advanceControlLocked is the shared start of every transition: a new
// control epoch cancels whatever was queued under the old one.
func (b *Bridge) advanceControlLocked() {
	b.controlEpoch++
	b.broadcastLocked()
}

// Status is a snapshot for diagnostics.
type Status struct {
	Settings      computer.Settings      `json:"settings"`
	StateError    bool                   `json:"state_error"`
	LockEpoch     uint64                 `json:"lock_epoch"`
	ControlEpoch  uint64                 `json:"control_epoch"`
	Holder        *computer.Actor        `json:"holder,omitempty"`
	Human         *computer.HumanControl `json:"human,omitempty"`
	Waiters       int                    `json:"waiters"`
	Queued        int                    `json:"queued"`
	Dispatched    int                    `json:"dispatched"`
	Quarantined   bool                   `json:"quarantined"`
	AuditRows     int                    `json:"audit_rows"`
	AuditPruned   int                    `json:"audit_pruned"`
	AuditFailed   bool                   `json:"audit_write_failed"`
	TargetWindows int                    `json:"target_windows"`
	TargetSnaps   int                    `json:"target_snapshots"`

	PendingApproval *computer.ApprovalRequest `json:"pending_approval,omitempty"`
	ApprovedUntil   *time.Time                `json:"approved_until,omitempty"`
	LastView        *computer.LastViewMeta    `json:"last_view,omitempty"`
}

// Status reports the bridge's state.
func (b *Bridge) Status() Status {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := Status{Settings: b.settings, StateError: b.stateError, LockEpoch: b.lockEpoch,
		ControlEpoch: b.controlEpoch, Waiters: b.waiters, Queued: b.queued, Dispatched: b.inFlight,
		Quarantined: b.quarantined, TargetWindows: len(b.targets.windows) + len(b.targets.apps),
		TargetSnaps: len(b.targets.snaps)}
	if b.holder != nil && !b.holder.released {
		a := b.holder.actor
		s.Holder = &a
	}
	if b.human != nil {
		h := *b.human
		s.Human = &h
	}
	b.approvalStatusLocked(&s)
	s.AuditRows, s.AuditPruned, s.AuditFailed = b.audit.stats()
	return s
}
