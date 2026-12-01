package computerbridge

import (
	"encoding/json"
	"strings"

	"github.com/sainteye/clawdline/internal/domain/computer"
)

// AppRecord, WindowRecord and SnapshotRecord are what list_apps,
// list_windows and get_window_state reported in the current lock epoch.
type AppRecord struct {
	CanonicalID string
	Name        string
	PID         int
	StartTime   int64
}

type WindowRecord struct {
	WindowID       string
	PID            int
	StartTime      int64
	AppCanonicalID string
	LockEpoch      uint64
}

type SnapshotRecord struct {
	SnapshotID     string
	CaptureID      string
	WindowID       string
	PID            int
	StartTime      int64
	AppCanonicalID string
	LockEpoch      uint64
}

// targets is the bounded server-side registry; the oldest entry goes first.
type targets struct {
	epoch   uint64
	apps    map[string]AppRecord
	appIDs  []string
	windows map[string]WindowRecord
	winIDs  []string
	snaps   map[string]SnapshotRecord
	snapIDs []string
}

func newTargets() *targets { t := &targets{}; t.reset(0); return t }

func (t *targets) reset(epoch uint64) {
	*t = targets{epoch: epoch, apps: map[string]AppRecord{}, windows: map[string]WindowRecord{}, snaps: map[string]SnapshotRecord{}}
}

func remember[V any](m map[string]V, order *[]string, key string, v V, limit int) {
	if _, ok := m[key]; !ok {
		*order = append(*order, key)
	}
	m[key] = v
	for len(*order) > limit {
		delete(m, (*order)[0])
		*order = (*order)[1:]
	}
}

func (t *targets) addApp(a AppRecord) {
	remember(t.apps, &t.appIDs, a.CanonicalID, a, MaxTargetWindows)
}
func (t *targets) addWindow(w WindowRecord) {
	remember(t.windows, &t.winIDs, w.WindowID, w, MaxTargetWindows)
}
func (t *targets) addSnapshot(s SnapshotRecord) {
	remember(t.snaps, &t.snapIDs, s.SnapshotID, s, MaxTargetSnapshots)
}

// bound is the target a call resolved to.
type bound struct {
	app    string
	window string
	snap   *SnapshotRecord
}

var pixelTools = map[string]bool{computer.ToolClick: true, computer.ToolDoubleClick: true,
	computer.ToolRightClick: true, computer.ToolDrag: true, computer.ToolScroll: true, computer.ToolZoom: true}

func hasPoint(tool string, args map[string]json.RawMessage) bool {
	if tool == computer.ToolDrag || tool == computer.ToolZoom {
		return true
	}
	_, x := args["x"]
	_, y := args["y"]
	return pixelTools[tool] && (x || y)
}

// bindLocked resolves and checks a call's target before any dispatch.
func (b *Bridge) bindLocked(actor computer.Actor, tool string, args map[string]json.RawMessage, epoch uint64) (bound, error) {
	apps, restricted := b.effectiveAppsLocked(actor)
	if tool == computer.ToolLaunchApp {
		id := str(args, "app_id")
		if id == "" {
			return bound{}, badRequest("launch_app needs an app_id")
		}
		if restricted {
			if !apps[id] {
				return bound{}, computer.Refuse(computer.CodeAppNotAllowed, "this app is not allowed")
			}
			if _, known := b.targets.apps[id]; !known {
				return bound{}, computer.Refuse(computer.CodeTargetUnverified, "list apps first; this app is not known")
			}
		}
		return bound{app: id}, nil
	}
	if !restricted || tool == computer.ToolListApps || tool == computer.ToolListWindows {
		return bound{}, nil
	}
	if tool == computer.ToolGetDesktopState || str(args, "scope") == "desktop" {
		return bound{}, computer.Refuse(computer.CodeAppNotAllowed, "the whole desktop is not allowed under an app allowlist")
	}
	got, err := b.resolveLocked(args, epoch)
	if err != nil {
		return bound{}, err
	}
	if !apps[got.app] {
		return bound{}, computer.Refuse(computer.CodeAppNotAllowed, "this app is not allowed")
	}
	if hasPoint(tool, args) && !b.opts.Platform.BackgroundPixelVerified {
		return bound{}, computer.Refuse(computer.CodeTargetUnverified, "this platform cannot confine a pointer action to one window")
	}
	return got, nil
}

func (b *Bridge) resolveLocked(args map[string]json.RawMessage, epoch uint64) (bound, error) {
	stale := computer.Refuse(computer.CodeTargetStale, "this target is not from the current turn; look at the window again")
	t := b.targets
	if t.epoch != epoch {
		return bound{}, stale
	}
	if tok := str(args, "element_token"); tok != "" {
		snapID, _, ok := strings.Cut(tok, ":")
		s, found := t.snaps[snapID]
		if !ok || !found {
			return bound{}, stale
		}
		return bound{app: s.AppCanonicalID, window: s.WindowID, snap: &s}, nil
	}
	if cap := str(args, "capture_id"); cap != "" {
		for _, s := range t.snaps {
			if s.CaptureID == cap {
				s := s
				return bound{app: s.AppCanonicalID, window: s.WindowID, snap: &s}, nil
			}
		}
		return bound{}, stale
	}
	if id := str(args, "window_id"); id != "" {
		w, ok := t.windows[id]
		if !ok {
			return bound{}, stale
		}
		return bound{app: w.AppCanonicalID, window: w.WindowID}, nil
	}
	return bound{}, computer.Refuse(computer.CodeAppNotAllowed, "an action without a window is not allowed under an app allowlist")
}

// recordLocked remembers what a listing or capture reported and filters a
// listing to allowed apps. A result it cannot read under an allowlist is
// refused rather than passed on unfiltered.
func (b *Bridge) recordLocked(actor computer.Actor, tool string, epoch uint64, res json.RawMessage) (json.RawMessage, error) {
	apps, restricted := b.effectiveAppsLocked(actor)
	ok := func(id string) bool { return !restricted || apps[id] }
	unreadable := computer.Refuse(computer.CodeTargetUnverified, "the driver's answer could not be checked against the app policy")
	if b.targets.epoch != epoch {
		return nil, computer.Refuse(computer.CodeTargetStale, "the turn ended while the call ran")
	}
	switch tool {
	case computer.ToolListApps:
		var l computer.AppList
		if json.Unmarshal(res, &l) != nil {
			return nil, unreadable
		}
		kept := []computer.AppInfo{}
		for _, a := range l.Apps {
			if ok(a.AppID) {
				kept = append(kept, a)
				b.targets.addApp(AppRecord{a.AppID, a.Name, a.PID, a.StartTime})
			}
		}
		return json.Marshal(computer.AppList{Apps: kept})
	case computer.ToolListWindows:
		var l computer.WindowList
		if json.Unmarshal(res, &l) != nil {
			return nil, unreadable
		}
		kept := []computer.WindowInfo{}
		for _, w := range l.Windows {
			if ok(w.AppID) {
				kept = append(kept, w)
				b.targets.addWindow(WindowRecord{w.WindowID, w.PID, w.StartTime, w.AppID, epoch})
			}
		}
		return json.Marshal(computer.WindowList{Windows: kept})
	case computer.ToolGetWindowState:
		var s computer.WindowState
		if json.Unmarshal(res, &s) != nil || s.SnapshotID == "" {
			if restricted {
				return nil, unreadable
			}
			return res, nil
		}
		w, known := b.targets.windows[s.WindowID]
		if restricted && (!known || !ok(w.AppCanonicalID)) {
			return nil, unreadable
		}
		b.targets.addSnapshot(SnapshotRecord{s.SnapshotID, s.CaptureID, s.WindowID, w.PID, w.StartTime, w.AppCanonicalID, epoch})
	}
	return res, nil
}
