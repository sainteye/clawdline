package computerbridge

import (
	"context"
	"encoding/json"
	"strconv"

	"github.com/sainteye/clawdline/internal/domain/computer"
)

// TakeOver gives a person control from one panel. Memory changes first: the
// control epoch advances, so queued agent calls are cancelled, and agent
// writes and captures refuse computer_person_controlling. A person's input
// waits until nothing is dispatched.
func (b *Bridge) TakeOver(deviceID, panelID string) (computer.HumanControl, error) {
	if deviceID == "" || panelID == "" {
		return computer.HumanControl{}, badRequest("a takeover needs a device and a panel")
	}
	b.mu.Lock()
	now := b.opts.Now()
	if h := b.human; h != nil && now.Before(h.LeaseExpiresAt) && (h.DeviceID != deviceID || h.PanelID != panelID) {
		b.mu.Unlock()
		return computer.HumanControl{}, computer.Refuse(computer.CodePersonControlling, "another panel is controlling the computer")
	}
	b.advanceControlLocked()
	h := computer.HumanControl{DeviceID: deviceID, PanelID: panelID, ControlEpoch: b.controlEpoch,
		ControllingSince: now, LeaseExpiresAt: now.Add(b.opts.PersonLease)}
	b.human = &h
	b.controlSnap = 0
	if ls := b.lastSnap; ls.deviceID == deviceID && ls.panelID == panelID {
		b.controlSnap = ls.epoch
	}
	b.mu.Unlock()
	if err := b.audit.append(AuditRow{Person: true, Op: "take_over", Outcome: "completed"}); err != nil {
		r := computer.Refuse(computer.CodeStateWriteFailed, "control was taken; the audit could not record it")
		r.Detail = "audit_write_failed"
		return h, r
	}
	return h, nil
}

func (b *Bridge) controlLocked(deviceID, panelID string, epoch uint64) error {
	h := b.human
	if h == nil || !b.opts.Now().Before(h.LeaseExpiresAt) {
		if h != nil {
			b.human = nil
			b.advanceControlLocked()
		}
		return computer.Refuse(computer.CodeEpochMismatch, "this panel is not controlling the computer")
	}
	if h.DeviceID != deviceID || h.PanelID != panelID {
		return computer.Refuse(computer.CodePersonControlling, "another panel is controlling the computer")
	}
	if epoch != 0 && h.ControlEpoch != epoch {
		return computer.Refuse(computer.CodeEpochMismatch, "this panel's control has been replaced")
	}
	return nil
}

// HandBack returns control to agents.
func (b *Bridge) HandBack(deviceID, panelID string, controlEpoch uint64) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.controlLocked(deviceID, panelID, controlEpoch); err != nil {
		return err
	}
	b.human = nil
	b.controlSnap = 0
	b.advanceControlLocked()
	return nil
}

// RenewHumanLease extends a takeover panel's lease.
func (b *Bridge) RenewHumanLease(deviceID, panelID string, controlEpoch uint64) (computer.HumanControl, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.controlLocked(deviceID, panelID, controlEpoch); err != nil {
		return computer.HumanControl{}, err
	}
	b.human.LeaseExpiresAt = b.opts.Now().Add(b.opts.PersonLease)
	return *b.human, nil
}

// personCaptureGate is shared by viewing and input. Callers hold b.mu.
func (b *Bridge) personCaptureGate() error {
	if b.settings.Stopped || b.stateError {
		return computer.Refuse(computer.CodeStopped, "computer control is stopped")
	}
	if !b.settings.Enabled {
		return computer.Refuse(computer.CodeDisabled, "computer control is off")
	}
	if b.quarantined {
		return computer.Refuse(computer.CodeDriverQuarantined, "the driver is quarantined")
	}
	return nil
}

// PersonSnapshot captures the desktop without taking control.
func (b *Bridge) PersonSnapshot(ctx context.Context, deviceID, panelID string) (computer.CallResponse, uint64, error) {
	if deviceID == "" || panelID == "" {
		return computer.CallResponse{}, 0, badRequest("a snapshot needs a device and a panel")
	}
	b.mu.Lock()
	if err := b.personCaptureGate(); err != nil {
		b.mu.Unlock()
		return computer.CallResponse{}, 0, err
	}
	epoch := b.controlEpoch
	b.mu.Unlock()
	if err := b.screenLockedRefusal(); err != nil {
		return computer.CallResponse{}, 0, err
	}
	req := computer.CallRequest{Tool: computer.ToolGetDesktopState, Args: map[string]json.RawMessage{
		// Without a bound the driver captures at native resolution, which on
		// a Retina display exceeds what a panel snapshot may carry.
		"max_image_dimension": json.RawMessage(strconv.Itoa(MaxSnapshotDimension)),
	}, Session: "clawdline-person-" + deviceID}
	resp, err := b.dispatch(ctx, epoch, req, b.personCaptureGate)
	if err != nil {
		return computer.CallResponse{}, 0, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.personCaptureGate(); err != nil {
		return computer.CallResponse{}, 0, err
	}
	if b.controlEpoch != epoch {
		return computer.CallResponse{}, 0, computer.Refuse(computer.CodeEpochMismatch, "control changed during the capture")
	}
	b.snapshotEpoch++
	b.lastSnap = panelSnap{deviceID, panelID, b.snapshotEpoch}
	if h := b.human; h != nil && h.DeviceID == deviceID && h.PanelID == panelID {
		b.controlSnap = b.snapshotEpoch
	}
	return resp, b.snapshotEpoch, nil
}

// PersonInput is one action from the controlling panel. It must name the
// panel's control epoch and the snapshot it was aimed at, and it is never
// recorded in plaintext.
func (b *Bridge) PersonInput(ctx context.Context, deviceID, panelID string, controlEpoch, snapshotEpoch uint64, tool string, raw json.RawMessage) error {
	if controlEpoch == 0 {
		return computer.Refuse(computer.CodeEpochMismatch, "input needs the current control epoch")
	}
	if computer.IsReadOnly(tool) || !computer.IsAllowed(tool) {
		return computer.Refuse(computer.CodeToolNotAllowed, "not a person input")
	}
	args, err := parseArgs(tool, raw, true)
	if err != nil {
		return err
	}
	b.mu.Lock()
	gate := func() error {
		if err := b.personCaptureGate(); err != nil {
			return err
		}
		if err := b.controlLocked(deviceID, panelID, controlEpoch); err != nil {
			return err
		}
		if snapshotEpoch != b.controlSnap || (snapshotEpoch == 0 && b.snapshotEpoch != 0) {
			return computer.Refuse(computer.CodeTargetStale, "the screen changed; look again")
		}
		return nil
	}
	if err := gate(); err != nil {
		b.mu.Unlock()
		return err
	}
	b.mu.Unlock()
	if err := b.screenLockedRefusal(); err != nil {
		row := AuditRow{Person: true, Op: tool}
		row.Outcome, row.RefusalCode = outcomeOf(err)
		if computer.IsPrivateInput(tool) {
			row.TextLength = privateLength(raw)
		}
		_ = b.audit.append(row)
		return err
	}
	req := computer.CallRequest{
		Tool:      tool,
		Args:      args,
		Session:   "clawdline-person-" + deviceID,
		LockEpoch: controlEpoch,
		Person:    true,
	}
	_, err = b.dispatch(ctx, controlEpoch, req, gate)
	row := AuditRow{Person: true, Op: tool}
	row.Outcome, row.RefusalCode = outcomeOf(err)
	if computer.IsPrivateInput(tool) {
		row.TextLength = privateLength(raw)
	}
	_ = b.audit.append(row)
	return err
}
