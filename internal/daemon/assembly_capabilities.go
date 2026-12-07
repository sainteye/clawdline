package daemon

import (
	"context"
	"errors"
	"runtime"

	"github.com/sainteye/clawdline/internal/adapters/terminal"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/contract"
)

// platformCapabilities is every platform capability, in ports.CapabilityNames
// order.
func (part *machineAssembly) platformCapabilities(ctx context.Context) ports.Capabilities {
	s := part.server
	var all ports.Capabilities
	if s.broker != nil {
		all = append(all, s.broker.ChildCapabilities(ctx)...)
	}
	all = append(all, s.desktopCapabilitiesFor(ctx)...)
	all = append(all, terminal.OwnedTerminalCapability(ctx))
	out := make(ports.Capabilities, 0, len(ports.CapabilityNames))
	for _, name := range ports.CapabilityNames {
		if c, ok := all.Find(name); ok {
			out = append(out, c)
		}
	}
	return out
}

func (part *machineAssembly) desktopCapabilitiesFor(ctx context.Context) ports.Capabilities {
	s := part.server
	if s.desktopCapabilities == nil {
		return nil
	}
	available := false
	if svc := s.sessionService(); svc != nil {
		pictures := svc.ActionPictures()
		available = pictures.Pasteboard != nil && pictures.Pasteboard.Available()
	}
	return s.desktopCapabilities(ctx, available)
}

// platformDiagnostics is /v1/diagnostics.platform.
func (part *machineAssembly) platformDiagnostics(ctx context.Context) contract.PlatformDiagnostics {
	s := part.server
	caps := s.platformCapabilities(ctx)
	out := contract.PlatformDiagnostics{Os: runtime.GOOS, Arch: runtime.GOARCH,
		Capabilities: make([]contract.PlatformCapability, 0, len(caps))}
	for _, c := range caps {
		out.Capabilities = append(out.Capabilities, contract.PlatformCapability{
			Name: contract.PlatformCapabilityName(c.Name), State: contract.PlatformCapabilityState(c.State),
			Via: c.Via, Reason: c.Reason, Code: c.Code,
		})
	}
	return out
}

// platformSettings are the settings that turn on a capability this daemon
// does not provide itself: the macOS shell reads them, and on a machine with
// no such shell nothing ever would.
var platformSettings = map[string]ports.CapabilityName{
	"hotkey": ports.CapGlobalHotkey,
	"notch":  ports.CapNotch,
}

// platformSettingRefusal is a settings change that turns on something this
// machine positively does not have: `capability_unavailable`, the start
// route's code for the same fact, with the capability's own sentence.
// Turning one off is always taken — a config.json copied from a Mac can be
// cleaned — and an unknown answer refuses nothing.
func platformSettingRefusal(caps ports.Capabilities, goos string, changes map[string]any) error {
	for key, name := range platformSettings {
		value, ok := changes[key]
		if !ok || !turnsOn(value) {
			continue
		}
		c, known := caps.Find(name)
		if !known {
			continue
		}
		if err := c.Refusal(goos); err != nil {
			return errors.New(key + ": " + err.Error())
		}
	}
	return nil
}

// turnsOn is a setting's value asking for the thing: a key combination, or
// true.
func turnsOn(value any) bool {
	switch v := value.(type) {
	case string:
		return v != ""
	case bool:
		return v
	}
	return false
}
