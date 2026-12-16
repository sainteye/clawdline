package browser

import (
	"encoding/json"
	"log"

	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/app/browserbridge"
)

// Profiles returns the lazily opened registry of browser channels.
func (s *Service) Profiles() *browserbridge.Profiles {
	s.browserMu.Lock()
	defer s.browserMu.Unlock()
	return s.browsersLocked()
}

func (s *Service) browsersLocked() *browserbridge.Profiles {
	if s.browserProfiles == nil {
		profiles, err := browserbridge.OpenProfiles(s.cfg.Dir, s.announceBrowserSite, nil)
		if err != nil {
			log.Printf("browser: profile state could not be opened: %v", err)
		}
		if current, err := s.settings.Read(); err == nil {
			profiles.SetOpenTabLimit(openTabLimit(current))
		}
		s.browserProfiles = profiles
	}
	return s.browserProfiles
}

// Policy reads the current automatic selection policy.
func (s *Service) Policy() (nextconfig.BrowserPolicy, error) {
	values, err := nextconfig.Open(s.cfg.Dir).Read()
	if err != nil {
		return nextconfig.BrowserPolicy{}, err
	}
	return values.BrowserPolicy()
}

// ForgetClosedSession drops the browser choice of a closed Session.
func (s *Service) ForgetClosedSession(conversation string) {
	if conversation == "" {
		return
	}
	s.browserMu.Lock()
	defer s.browserMu.Unlock()
	// Closing an unrelated Session must not initialize any browser state.
	if s.browserProfiles == nil {
		return
	}
	if err := s.browserProfiles.ForgetClosedSession(conversation); err != nil {
		log.Printf("browser: closed Session choice retained: %v", err)
	}
}

// A settings write changes automatic selection only. Existing Session choices,
// person control and other Chrome channels are not switched or discarded.
func (s *Service) setBrowserPolicySettings(f *nextconfig.File, changes map[string]any) (nextconfig.Values, error) {
	s.browserMu.Lock()
	defer s.browserMu.Unlock()
	current, err := f.Read()
	if err != nil {
		return current, err
	}
	before, err := current.BrowserPolicy()
	if err != nil {
		return current, err
	}
	if value, ok := changes["browser_policy"]; ok {
		raw, err := json.Marshal(value)
		if err != nil {
			return current, nextconfig.ErrBrowserPolicy
		}
		policy, err := nextconfig.DecodeBrowserPolicy(raw)
		if err != nil {
			return current, err
		}
		profiles := s.browsersLocked()
		for _, mode := range []string{nextconfig.BrowserModeIsolated, nextconfig.BrowserModeUserChrome} {
			if policy.Automatic[mode] && !before.Automatic[mode] && !profiles.Ready(mode) {
				return current, browserbridge.SetupRequired
			}
		}
	} else if value, modeChanged := changes["browser_mode"]; modeChanged || changes["browser_enabled"] != nil {
		if _, exists := current.Raw["browser_policy"]; exists {
			return current, nextconfig.ErrBrowserPolicy
		}
		mode := current.BrowserMode()
		if modeChanged {
			var ok bool
			mode, ok = value.(string)
			if !ok {
				return current, nextconfig.ErrBrowserMode
			}
		} else if enabled, ok := changes["browser_enabled"].(bool); ok {
			if !enabled {
				mode = nextconfig.BrowserModeNative
			} else if mode == nextconfig.BrowserModeNative {
				mode = nextconfig.BrowserModeIsolated
			}
		} else {
			return current, nextconfig.ErrBrowserMode
		}
		if mode != nextconfig.BrowserModeNative && !before.Automatic[mode] && !s.browsersLocked().Ready(mode) {
			return current, browserbridge.SetupRequired
		}
	}
	return s.writeSettingsLocked(f, changes)
}

func openTabLimit(values nextconfig.Values) int {
	if value, ok := values.Number("browser_open_tab_limit"); ok && value >= 1 && value <= 1<<31-1 && value == float64(int(value)) {
		return int(value)
	}
	return browserbridge.DefaultOpenTabLimit
}

func (s *Service) writeSettingsLocked(f *nextconfig.File, changes map[string]any) (nextconfig.Values, error) {
	values, err := f.Set(changes)
	if err == nil && s.browserProfiles != nil {
		s.browserProfiles.SetOpenTabLimit(openTabLimit(values))
	}
	return values, err
}
