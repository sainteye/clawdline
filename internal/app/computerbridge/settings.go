package computerbridge

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"

	"github.com/sainteye/clawdline/internal/domain/computer"
)

const settingsFile = "computer-settings.json"

// loadSettings reads the saved grant. A missing file is the off default; an
// unreadable, oversized or corrupt one is a state error that forces the
// bridge disabled and stopped.
func loadSettings(fsys FileSystem, dir string) (computer.Settings, bool) {
	off := computer.DefaultSettings()
	raw, err := fsys.ReadFile(filepath.Join(dir, settingsFile))
	if errors.Is(err, fs.ErrNotExist) {
		return off, false
	}
	failed := off
	failed.Stopped = true
	if err != nil || len(raw) > MaxSettingsBytes {
		return failed, true
	}
	var s computer.Settings
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&s) != nil || validateSettings(s) != nil {
		return failed, true
	}
	if s.AllowedApps == nil {
		s.AllowedApps = []string{}
	}
	s.Driver = s.Driver.Effective()
	return s, false
}

func validateSettings(s computer.Settings) error {
	if !s.Driver.Valid() {
		return computer.Refuse(computer.CodeBadRequest, "driver must be agent_desktop or cua_driver")
	}
	if s.AppPolicyMode != computer.AppPolicyAllowlist && s.AppPolicyMode != computer.AppPolicyAllApps {
		return computer.Refuse(computer.CodeBadRequest, "app_policy_mode must be allowlist or all_apps")
	}
	if len(s.AllowedApps) > MaxAllowlistApps {
		return computer.Refuse(computer.CodeBadRequest, "too many allowed apps")
	}
	for _, a := range s.AllowedApps {
		if a == "" {
			return computer.Refuse(computer.CodeBadRequest, "an allowed app is empty")
		}
	}
	return nil
}

func (b *Bridge) persistSettingsLocked() error {
	raw, err := json.MarshalIndent(b.settings, "", "  ")
	if err == nil && len(raw) > MaxSettingsBytes {
		err = errors.New("settings exceed their bound")
	}
	if err == nil {
		err = b.opts.FS.WriteFileAtomic(filepath.Join(b.opts.StateDir, settingsFile), raw)
	}
	if err != nil {
		r := computer.Refuse(computer.CodeStateWriteFailed, "computer settings could not be saved")
		r.Detail = err.Error()
		return r
	}
	return nil
}

// Settings returns the current grant.
func (b *Bridge) Settings() computer.Settings {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.settings
}

// UpdateSettings applies a new grant. Every change is treated as a
// revocation: the control epoch advances and queued calls are cancelled.
// When saving fails the previous grant is restored, except that a stop
// already in force stays in force.
func (b *Bridge) UpdateSettings(s computer.Settings) error {
	if err := validateSettings(s); err != nil {
		return err
	}
	b.mu.Lock()
	prev := b.settings
	if prev.Stopped {
		s.Stopped = true
	}
	s.Driver = s.Driver.Effective()
	if s.Driver != prev.Driver {
		if b.quarantined {
			b.mu.Unlock()
			return computer.Refuse(computer.CodeDriverQuarantined, "clear quarantine before switching computer driver")
		}
		if b.inFlight > 0 {
			b.mu.Unlock()
			return computer.Refuse(computer.CodeBusy, "wait for the running computer action to finish before switching driver")
		}
	}
	s.UpdatedAt = b.opts.Now()
	b.settings = s
	if !s.Enabled {
		b.revokeApprovalLocked(computer.CodeDisabled, "computer control is off")
	}
	if s.Driver != prev.Driver {
		b.targets.reset(b.lockEpoch)
		b.syncDriverKindLocked()
	}
	b.advanceControlLocked()
	if err := b.persistSettingsLocked(); err != nil {
		if !s.Enabled || s.Stopped {
			b.mu.Unlock()
			return err // a tightening stays in memory
		}
		b.settings = prev
		b.syncDriverKindLocked()
		b.mu.Unlock()
		return err
	}
	b.stateError = false
	b.mu.Unlock()
	_ = b.audit.append(AuditRow{Person: true, Op: "update_settings", Outcome: "ok"})
	return nil
}

// Stop is the person's emergency stop; its audit row is the person's.
func (b *Bridge) Stop() error { return b.StopBy(nil) }

// StopBy is the emergency stop. A nil actor is the person; a Session that
// stops is recorded as itself. Memory changes first; a disk or audit failure
// is returned but never undoes the stop.
func (b *Bridge) StopBy(actor *computer.Actor) error {
	b.mu.Lock()
	b.settings.Stopped = true
	b.settings.UpdatedAt = b.opts.Now()
	b.human = nil
	b.revokeApprovalLocked(computer.CodeStopped, "computer control is stopped")
	b.releaseHolderLocked()
	b.advanceControlLocked()
	err := b.persistSettingsLocked()
	b.mu.Unlock()
	row := AuditRow{Person: true, Op: "stop", Outcome: "stopped"}
	if actor != nil {
		row = AuditRow{ActorKind: actor.Kind, ActorID: actor.ID, Op: "stop", Outcome: "stopped"}
	}
	if aerr := b.audit.append(row); aerr != nil && err == nil {
		r := computer.Refuse(computer.CodeStateWriteFailed, "stopped; the audit could not record it")
		r.Detail = "audit_write_failed"
		err = r
	}
	return err
}

// Resume clears the emergency stop. Only an explicit Resume may undo Stop;
// UpdateSettings never clears an active stop.
func (b *Bridge) Resume() error {
	b.mu.Lock()
	prev := b.settings
	b.settings.Stopped = false
	b.settings.UpdatedAt = b.opts.Now()
	b.advanceControlLocked()
	if err := b.persistSettingsLocked(); err != nil {
		b.settings = prev
		b.mu.Unlock()
		return err
	}
	b.stateError = false
	b.mu.Unlock()
	_ = b.audit.append(AuditRow{Person: true, Op: "resume", Outcome: "ok"})
	return nil
}
