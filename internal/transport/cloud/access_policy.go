package cloud

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/app/cloudops"
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	"github.com/sainteye/clawdline/internal/domain/terminal"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
)

type accessPolicy struct {
	enabledOnBoot    bool
	accountID        string
	readSettings     cloudport.SettingsReader
	pinned           cloudport.LinkPinnedStore
	roster           cloudport.Roster
	authenticatedKey func(device string) ed25519.PublicKey
	rosterFresh      func() error
	rosterFreshFor   func(ctx context.Context) error
	logf             func(format string, args ...any)
}

func (p accessPolicy) checkRosterFresh(ctx context.Context) error {
	if p.rosterFreshFor != nil {
		return p.rosterFreshFor(ctx)
	}
	if p.rosterFresh == nil {
		return errRosterReadWait
	}
	return p.rosterFresh()
}

func (p accessPolicy) log(format string, args ...any) {
	if p.logf != nil {
		p.logf(format, args...)
	}
}

func (p accessPolicy) operationAccess() (bool, bool) {
	if p.readSettings == nil {
		return false, false
	}
	settings, err := p.readSettings()
	if err != nil {
		return false, false
	}
	return settings.Enabled, true
}

func (p accessPolicy) allowCommands() bool {
	allowed, _ := p.operationAccess()
	return allowed
}

func (p accessPolicy) pinnedTerminalViewer(device string) (string, bool) {
	if p.pinned == nil {
		return "", false
	}
	key, ok, err := p.pinned.PublicKeyFor(device)
	if err != nil || !ok || len(key) != ed25519.PublicKeySize {
		return "", false
	}
	rows, err := p.pinned.Devices()
	if err != nil {
		return "", false
	}
	for _, row := range rows {
		if row.DeviceID == device && row.Active() {
			return row.Name, true
		}
	}
	return "", false
}

func (p accessPolicy) terminalViewerAccess(device string) error {
	switch verdict, why := p.terminalAuthority(device, true); verdict {
	case TerminalAllowed:
		return nil
	case TerminalDenied:
		return terminal.Refuse(terminal.CodeForbidden, "this Cloud device may no longer use terminals: "+why)
	default:
		return terminal.Refuse(terminal.CodeBusy, "this machine cannot confirm this Cloud device's terminal access right now: "+why)
	}
}

func (p accessPolicy) terminalViewerOperate(device string) error {
	// A local downgrade is definitive even when the account cannot be read.
	// Check it before a retryable roster failure so Revalidate voids the lease.
	if p.pinned != nil {
		scope, err := p.pinned.ViewerScope(device)
		if err != nil {
			return terminal.Refuse(terminal.CodeForbidden, "the viewer grant cannot be verified")
		}
		if scope != domaincloud.ScopeOperate {
			return terminal.Refuse(terminal.CodeViewerReadOnly, "This device may read, and not send.")
		}
	}
	return p.terminalViewerAccess(device)
}

func (p accessPolicy) terminalAuthority(device string, withKey bool) (TerminalVerdict, string) {
	if !p.enabledOnBoot {
		return TerminalDenied, "Cloud is off on this machine"
	}
	if p.readSettings == nil {
		return TerminalUnverified, "this machine's Cloud settings could not be read"
	}
	settings, err := p.readSettings()
	if err != nil {
		return TerminalUnverified, "this machine's Cloud settings could not be read"
	}
	if !settings.Enabled {
		return TerminalDenied, "Cloud is off on this machine"
	}
	// A local revocation is answered before the roster is asked: an
	// unreadable roster must not turn "this machine threw it out" into
	// "try again".
	var pinnedKey ed25519.PublicKey
	var authenticatedKey ed25519.PublicKey
	if withKey && p.pinned != nil {
		refused, err := p.pinned.Refused(device)
		if err != nil {
			return TerminalUnverified, "the paired-device file could not be read"
		}
		if refused {
			return TerminalDenied, "this machine revoked the device"
		}
		key, ok, err := p.pinned.PublicKeyFor(device)
		if err != nil {
			return TerminalUnverified, "the paired-device file could not be read"
		}
		if ok {
			pinnedKey = key
		}
	}
	if withKey && pinnedKey == nil {
		if p.authenticatedKey != nil {
			authenticatedKey = p.authenticatedKey(device)
		}
		if authenticatedKey == nil {
			return TerminalDenied, "this device has not authenticated a terminal envelope for this machine"
		}
	}
	if p.roster == nil {
		return TerminalUnverified, "this machine holds no credential to read the device roster"
	}
	if p.rosterFresh == nil || p.rosterFresh() != nil {
		return TerminalUnverified, "the device roster could not be read"
	}
	for _, row := range p.roster.Devices() {
		if row.ID != device {
			continue
		}
		if row.RevokedAt != nil && *row.RevokedAt != "" {
			return TerminalDenied, "the account revoked the device"
		}
		if !withKey {
			return TerminalAllowed, ""
		}
		rosterKey, err := base64.StdEncoding.DecodeString(row.PublicKey)
		if err != nil || len(rosterKey) != ed25519.PublicKeySize {
			return TerminalDenied, "the account's key for the device is unreadable"
		}
		if (pinnedKey != nil && !bytes.Equal(rosterKey, pinnedKey)) ||
			(authenticatedKey != nil && !bytes.Equal(rosterKey, authenticatedKey)) {
			return TerminalDenied, "the account's key for the device is not the paired one"
		}
		return TerminalAllowed, ""
	}
	return TerminalDenied, "the account has no such device"
}

// publicKeyFor decides which Ed25519 key verifies an envelope.
//
// The order is PROTOCOL.md §3's "held locally, not trusted from the cloud":
//
//  1. A device this machine revoked is refused regardless of the roster.
//  2. A local pin wins because it came from a sealed offer opened here.
//  3. The account roster is the fallback for viewers paired before pins
//     existed, except invited browsers which always require a live local pin.
//
// An unreadable pin file fails closed so it can never fall through to roster
// key substitution.
func (p accessPolicy) publicKeyFor(sender string) (ed25519.PublicKey, bool) {
	if p.pinned != nil {
		refused, err := p.pinned.Refused(sender)
		if err != nil {
			p.log("cloud: the paired-device file cannot be read, so no sender is admitted: %v", err)
			return nil, false
		}
		if refused {
			return nil, false
		}
		if key, ok, err := p.pinned.PublicKeyFor(sender); err != nil {
			p.log("cloud: the paired-device file cannot be read, so no sender is admitted: %v", err)
			return nil, false
		} else if ok {
			return key, true
		}
	}
	if p.roster == nil {
		return nil, false
	}
	if p.rosterInvited(sender) {
		// An invited browser with no live pin here has expired, been revoked,
		// or was admitted by another machine. The roster must not admit it.
		return nil, false
	}
	return p.roster.PublicKeyFor(sender)
}

func (p accessPolicy) rosterInvited(sender string) bool {
	if p.roster == nil {
		return false
	}
	for _, device := range p.roster.Devices() {
		if device.ID == sender {
			return device.Kind == cloudport.RosterKindInvitedBrowser
		}
	}
	return false
}

// authority is cloudops' re-read at the point of no return.
//
// The roster belongs to the account, so a device removed in the hosted console
// stops acting here at the next refresh. A local revocation always beats the
// roster, a local pin overrides the roster key, and write operations recheck
// both the machine's Cloud enabled setting and the viewer's local scope.
func (p accessPolicy) authority(_ context.Context, sender string, verifiedKey ed25519.PublicKey, requiresWriteGate bool) cloudops.Authority {
	readable := false
	if p.roster != nil {
		readable, _ = p.roster.Readable()
	}
	var pairedKey ed25519.PublicKey
	invited := false
	if p.pinned != nil {
		if refused, err := p.pinned.Refused(sender); err != nil || refused {
			// A device this machine threw out, or a pin file it cannot read.
			// Either way the answer is no, and it is no before the roster is
			// consulted: the roster is the thing a revocation has to beat.
			return cloudops.Authority{ClockReady: true, RosterReadable: readable}
		}
		if key, ok, err := p.pinned.PublicKeyFor(sender); err == nil && ok {
			pairedKey = key
			invited = p.pinned.IsInvited(sender)
		}
	}
	a := cloudops.Authority{
		Invited: invited,
		// The clock guard is not wired yet; the transport admits on the relay's
		// own timestamp window today. Saying `true` here is reporting what is
		// actually checked rather than claiming a check that does not run —
		// see docs/records/cloud-wire-implementation-2026-09.md §16.4.
		ClockReady:     true,
		RosterReadable: readable,
	}
	if !readable || p.roster == nil {
		return a
	}
	for _, device := range p.roster.Devices() {
		if device.ID != sender {
			continue
		}
		if device.RevokedAt != nil && *device.RevokedAt != "" {
			return a
		}
		if device.Kind == cloudport.RosterKindInvitedBrowser {
			a.Invited = true
			if pairedKey == nil {
				return a // Invitations always require a live local pin.
			}
		}
		if requiresWriteGate {
			rosterKey, err := base64.StdEncoding.DecodeString(device.PublicKey)
			if err != nil || len(rosterKey) != ed25519.PublicKeySize ||
				!bytes.Equal(rosterKey, verifiedKey) ||
				(pairedKey != nil && !bytes.Equal(rosterKey, pairedKey)) {
				return a
			}
		}
		a.RosterAllowsSender = true
		if !requiresWriteGate {
			a.WriteGateAllows = true
			return a
		}
		a.WriteGateAllows = p.allowCommands()
		if p.pinned != nil {
			scope, err := p.pinned.ViewerScope(sender)
			if err != nil {
				a.RosterAllowsSender = false
				return a
			}
			a.ViewerReadOnly = scope != domaincloud.ScopeOperate
		}
		return a
	}
	return a
}

// transcriptAuthority never relies on the relay's earlier capability check:
// a viewer can lose its key, pairing, or read_transcript cap while a local
// transcript route is running, so the bridge checks before and after the read.
//
// A local revocation is refused immediately without touching the account API.
// For account-side freshness it uses singleflight rosterCache: 30 s for reads
// delivered over the Cloud relay (where the relay enforces durable revocation)
// and 15 s for direct-carrier or unmarked reads, matching the terminal lane.
func (p accessPolicy) transcriptAuthority(ctx context.Context, sender string, verifiedKey ed25519.PublicKey) cloudops.Authority {
	a := cloudops.Authority{ClockReady: true}
	if p.pinned != nil {
		if refused, err := p.pinned.Refused(sender); err != nil || refused {
			if p.roster != nil {
				a.RosterReadable, _ = p.roster.Readable()
			}
			return a
		}
	}
	if p.roster == nil || (p.rosterFreshFor == nil && p.rosterFresh == nil) || p.checkRosterFresh(ctx) != nil {
		return a // A roster this machine could not read cannot authorize old content.
	}
	a = p.authority(ctx, sender, verifiedKey, false)
	if !a.RosterAllowsSender {
		return a
	}
	for _, device := range p.roster.Devices() {
		if device.ID != sender {
			continue
		}
		key, err := base64.StdEncoding.DecodeString(device.PublicKey)
		if err != nil || len(key) != ed25519.PublicKeySize || !bytes.Equal(key, verifiedKey) {
			a.RosterAllowsSender = false
			return a
		}
		if p.pinned != nil {
			pinned, ok, err := p.pinned.PublicKeyFor(sender)
			if err != nil || ok && !bytes.Equal(pinned, key) {
				a.RosterAllowsSender = false
				return a
			}
		}
		for _, cap := range device.Caps {
			if cap == "read_transcript" {
				a.ReadTranscriptAllows = true
				break
			}
		}
		return a
	}
	a.RosterAllowsSender = false
	return a
}

type viewerStatusSummary struct {
	Devices        []Viewer
	PinnedReadable bool
	PinnedError    string
	RosterReadable bool
}

// viewerSummary joins locally pinned devices with the account's roster in
// admission order: local pins first, then roster rows that have never been
// locally pinned.
func (p accessPolicy) viewerSummary() viewerStatusSummary {
	var out viewerStatusSummary
	seen := map[string]int{}
	if p.pinned != nil {
		devices, err := p.pinned.Devices()
		out.PinnedReadable = err == nil
		if err != nil {
			out.PinnedError = err.Error()
		}
		for _, device := range devices {
			seen[device.DeviceID] = len(out.Devices)
			out.Devices = append(out.Devices, Viewer{
				ID: device.DeviceID, Name: device.Name, Fingerprint: device.Fingerprint,
				Scope: device.EffectiveScope(), Pinned: true, PairedAt: device.PairedAt,
				Revoked: !device.Active(), RevokedAt: device.RevokedAt,
				Invited: device.Invited, ExpiresAt: device.ExpiresAt,
			})
		}
	}
	if p.roster != nil {
		readable, _ := p.roster.Readable()
		out.RosterReadable = readable
		for _, device := range p.roster.Devices() {
			if device.RevokedAt != nil && *device.RevokedAt != "" {
				continue
			}
			if at, ok := seen[device.ID]; ok {
				out.Devices[at].Kind = device.Kind
				out.Devices[at].Caps = device.Caps
				if device.Name != "" {
					out.Devices[at].Name = device.Name
				}
				continue
			}
			out.Devices = append(out.Devices, Viewer{
				ID: device.ID, Kind: device.Kind, Name: device.Name,
				Caps: device.Caps, Fingerprint: device.Fingerprint,
			})
		}
	}
	return out
}

// viewerGrant uses the Session content and command gates for Cloud Bots.
// The pin store supplies the principal and reader only after transport proof.
func (p accessPolicy) viewerGrant(ctx context.Context, account, sender string, verifiedKey ed25519.PublicKey) (cloudport.AssistantViewerGrant, error) {
	if account == "" || account != p.accountID || p.pinned == nil {
		return cloudport.AssistantViewerGrant{}, domaincloud.ErrViewerNotPinned
	}
	read := p.transcriptAuthority(ctx, sender, verifiedKey)
	if !read.AllowsContentRead() {
		return cloudport.AssistantViewerGrant{}, domaincloud.ErrViewerNotPinned
	}
	grant, err := p.pinned.VerifiedProjectAssistantGrant(account, sender, verifiedKey)
	if err != nil {
		return cloudport.AssistantViewerGrant{}, err
	}
	if grant.Invited != read.Invited {
		return cloudport.AssistantViewerGrant{}, domaincloud.ErrViewerNotPinned
	}
	write := p.authority(ctx, sender, verifiedKey, true)
	grant.Writable = grant.Writable && write.AllowsOperation()
	return grant, nil
}

// rosterCache singleflights the active device-roster refresh used by terminal
// authority and Session content reads behind its own mutex.
type rosterCache struct {
	mu       sync.Mutex
	readAt   time.Time
	readErr  error
	wait     chan struct{}
	failures int
}

func (c *rosterCache) reset() {
	c.mu.Lock()
	c.readAt = time.Time{}
	c.mu.Unlock()
}

func (c *rosterCache) read(
	nowFn func() time.Time,
	refresh func(context.Context) error,
	logf func(string, ...any),
) error {
	return c.readWithin(nowFn, CloudTerminalRosterRefreshLimit*time.Second, refresh, logf)
}

func (c *rosterCache) readWithin(
	nowFn func() time.Time,
	maxAge time.Duration,
	refresh func(context.Context) error,
	logf func(string, ...any),
) error {
	if maxAge <= 0 {
		maxAge = CloudTerminalRosterRefreshLimit * time.Second
	}
	now := nowFn()
	c.mu.Lock()
	if !c.readAt.IsZero() {
		age := now.Sub(c.readAt)
		if c.readErr == nil && age < maxAge {
			c.mu.Unlock()
			return nil
		}
		if err := c.readErr; err != nil && age < CloudTerminalRosterRetrySecondsLimit*time.Second {
			c.mu.Unlock()
			return err
		}
	}
	if wait := c.wait; wait != nil {
		c.mu.Unlock()
		select {
		case <-wait:
		case <-time.After(CloudTerminalRosterDeadlineLimit * time.Second):
			return errRosterReadWait
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.readErr != nil {
			return c.readErr
		}
		if nowFn().Sub(c.readAt) >= maxAge {
			return errRosterReadWait
		}
		return nil
	}
	wait := make(chan struct{})
	c.wait = wait
	c.mu.Unlock()
	started := nowFn()
	ctx, cancel := context.WithTimeout(context.Background(), CloudTerminalRosterDeadlineLimit*time.Second)
	err := refresh(ctx)
	cancel()
	c.mu.Lock()
	c.readAt, c.readErr = started, err
	if err != nil {
		c.readAt = nowFn()
	}
	startedFailing := err != nil && c.failures == 0
	recovered := err == nil && c.failures > 0
	failures := c.failures
	if err != nil {
		c.failures++
	} else {
		c.failures = 0
	}
	c.wait = nil
	close(wait)
	c.mu.Unlock()
	if startedFailing && logf != nil {
		logf("cloud: the device roster could not be read, so Cloud terminals pause (refused as terminal_busy, not revoked) and Session reads are refused until it can: %v", err)
	} else if recovered && logf != nil {
		logf("cloud: the device roster is readable again after %d failed reads", failures)
	}
	return err
}
