package main

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/sainteye/clawdline/internal/adapters/cuadriver"
	"github.com/sainteye/clawdline/internal/app/computerbridge"
	"github.com/sainteye/clawdline/internal/domain/computer"
)

type driverAppMeta struct {
	bundleID string
	name     string
}

type driverWireCache struct {
	pidToApp map[int]string
	winToPID map[string]int
	appMeta  map[string]driverAppMeta
}

func (c *driverWireCache) reset() {
	c.pidToApp = nil
	c.winToPID = nil
	c.appMeta = nil
}

func (d *cuaDriver) translateRequest(req computer.CallRequest) (json.RawMessage, error) {
	out := make(map[string]json.RawMessage, len(req.Args)+1)
	for k, v := range req.Args {
		out[k] = v
	}
	d.mu.Lock()
	defer d.mu.Unlock()

	if req.Tool == "launch_app" {
		delete(out, "delivery_mode")
		if raw, ok := out["app_id"]; ok {
			var id string
			if json.Unmarshal(raw, &id) == nil && id != "" {
				delete(out, "app_id")
				meta, known := d.cache.appMeta[id]
				switch {
				case known && meta.bundleID != "":
					out["bundle_id"], _ = json.Marshal(meta.bundleID)
				case strings.Contains(id, ".") && !strings.ContainsAny(id, `/\`):
					out["bundle_id"], _ = json.Marshal(id)
				case known && meta.name != "":
					out["name"], _ = json.Marshal(meta.name)
				default:
					out["name"], _ = json.Marshal(id)
				}
			}
		}
	}

	if snapshotTools[req.Tool] {
		out["max_image_dimension"], _ = json.Marshal(clampImageDimension(out["max_image_dimension"]))
	}

	// The bridge bound this call to a process (through the element_token's
	// snapshot or the window_id's window); tools that address a process get
	// that pid unless the caller already named one.
	if req.PID > 0 && pidTools[req.Tool] {
		if _, already := out["pid"]; !already {
			out["pid"], _ = json.Marshal(req.PID)
		}
	}

	if raw, ok := out["window_id"]; ok {
		if winStr, num, isNum := parseWindowIDRaw(raw); winStr != "" {
			if isNum {
				out["window_id"], _ = json.Marshal(num)
			}
			if pid, hasPID := d.cache.winToPID[winStr]; hasPID && pid > 0 {
				if _, already := out["pid"]; !already {
					out["pid"], _ = json.Marshal(pid)
				}
			}
		}
	}
	return json.Marshal(out)
}

// snapshotTools capture a picture. Each is always sent a max_image_dimension
// within MaxSnapshotDimension: left out, or 0, the driver captures at native
// resolution, which on a Retina display is larger than a snapshot may be.
var snapshotTools = map[string]bool{"get_desktop_state": true, "get_window_state": true}

func clampImageDimension(raw json.RawMessage) int {
	var n int
	if json.Unmarshal(raw, &n) != nil || n <= 0 || n > computerbridge.MaxSnapshotDimension {
		return computerbridge.MaxSnapshotDimension
	}
	return n
}

// pidTools are the catalog tools whose schema takes a target pid. list_windows
// also declares pid, but there it is a filter, so a bound pid is not forced on it.
var pidTools = func() map[string]bool {
	out := map[string]bool{}
	for _, tool := range cuadriver.Catalog() {
		if tool.Name == "list_windows" {
			continue
		}
		var schema struct {
			Properties map[string]json.RawMessage `json:"properties"`
		}
		if json.Unmarshal(tool.InputSchema, &schema) == nil && schema.Properties["pid"] != nil {
			out[tool.Name] = true
		}
	}
	return out
}()

func parseWindowIDRaw(raw json.RawMessage) (string, int64, bool) {
	var n int64
	if json.Unmarshal(raw, &n) == nil && n > 0 {
		return strconv.FormatInt(n, 10), n, true
	}
	var s string
	if json.Unmarshal(raw, &s) == nil && s != "" {
		if parsed, err := strconv.ParseInt(s, 10, 64); err == nil && parsed > 0 {
			return s, parsed, true
		}
		return s, 0, false
	}
	return "", 0, false
}

func (d *cuaDriver) normalizeResponse(req computer.CallRequest, resp computer.CallResponse) (computer.CallResponse, error) {
	if len(resp.Result) == 0 {
		return resp, nil
	}
	switch req.Tool {
	case "launch_app":
		d.rememberLaunch(req, resp)
		return resp, nil
	case "list_apps":
		return d.normalizeApps(resp)
	case "list_windows":
		return d.normalizeWindows(resp)
	case "get_window_state":
		return d.normalizeWindowState(resp)
	default:
		return resp, nil
	}
}

func (d *cuaDriver) normalizeApps(resp computer.CallResponse) (computer.CallResponse, error) {
	var raw struct {
		Apps []struct {
			AppID      string `json:"app_id"`
			BundleID   string `json:"bundle_id"`
			Name       string `json:"name"`
			LaunchPath string `json:"launch_path"`
			PID        int    `json:"pid"`
			StartTime  int64  `json:"start_time"`
		} `json:"apps"`
	}
	if json.Unmarshal(resp.Result, &raw) != nil || raw.Apps == nil {
		return resp, nil
	}
	out := computer.AppList{Apps: make([]computer.AppInfo, 0, len(raw.Apps))}
	pidToApp := make(map[int]string, len(raw.Apps))
	appMeta := make(map[string]driverAppMeta, len(raw.Apps))
	for _, a := range raw.Apps {
		id := firstNonEmpty(a.AppID, a.BundleID, a.LaunchPath, a.Name)
		if id == "" {
			continue
		}
		out.Apps = append(out.Apps, computer.AppInfo{
			AppID:     id,
			Name:      firstNonEmpty(a.Name, id),
			PID:       a.PID,
			StartTime: a.StartTime,
		})
		if a.PID > 0 && len(pidToApp) < computerbridge.MaxTargetWindows {
			pidToApp[a.PID] = id
		}
	}
	// Running apps are remembered first: a long list of installed apps
	// must not crowd out the ones whose windows an agent can act on.
	for _, running := range []bool{true, false} {
		for _, a := range raw.Apps {
			id := firstNonEmpty(a.AppID, a.BundleID, a.LaunchPath, a.Name)
			if id == "" || (a.PID > 0) != running || len(appMeta) >= computerbridge.MaxTargetWindows {
				continue
			}
			if _, seen := appMeta[id]; !seen {
				appMeta[id] = driverAppMeta{bundleID: a.BundleID, name: a.Name}
			}
		}
	}
	d.mu.Lock()
	d.cache.pidToApp = pidToApp
	d.cache.appMeta = appMeta
	d.mu.Unlock()
	encoded, err := json.Marshal(out)
	if err != nil {
		return computer.CallResponse{}, err
	}
	resp.Result = encoded
	return resp, nil
}

func (d *cuaDriver) normalizeWindows(resp computer.CallResponse) (computer.CallResponse, error) {
	var raw struct {
		Windows []struct {
			WindowID  json.RawMessage `json:"window_id"`
			AppID     string          `json:"app_id"`
			BundleID  string          `json:"bundle_id"`
			AppName   string          `json:"app_name"`
			PID       int             `json:"pid"`
			StartTime int64           `json:"start_time"`
			Title     string          `json:"title"`
		} `json:"windows"`
	}
	if json.Unmarshal(resp.Result, &raw) != nil || raw.Windows == nil {
		return resp, nil
	}
	d.mu.Lock()
	pidMap := d.cache.pidToApp
	winToPID := make(map[string]int, len(raw.Windows))
	out := computer.WindowList{Windows: make([]computer.WindowInfo, 0, len(raw.Windows))}
	for _, w := range raw.Windows {
		winID, _, _ := parseWindowIDRaw(w.WindowID)
		if winID == "" {
			continue
		}
		appID := firstNonEmpty(w.AppID, w.BundleID, pidMap[w.PID], w.AppName)
		out.Windows = append(out.Windows, computer.WindowInfo{
			WindowID:  winID,
			AppID:     appID,
			PID:       w.PID,
			StartTime: w.StartTime,
			Title:     w.Title,
		})
		if w.PID > 0 && len(winToPID) < computerbridge.MaxTargetWindows {
			winToPID[winID] = w.PID
		}
	}
	d.cache.winToPID = winToPID
	d.mu.Unlock()
	encoded, err := json.Marshal(out)
	if err != nil {
		return computer.CallResponse{}, err
	}
	resp.Result = encoded
	return resp, nil
}

// rememberLaunch records the process and windows a launch_app answer names,
// so a list_windows that follows can name their app before any list_apps.
func (d *cuaDriver) rememberLaunch(req computer.CallRequest, resp computer.CallResponse) {
	var raw struct {
		AppID    string `json:"app_id"`
		BundleID string `json:"bundle_id"`
		PID      int    `json:"pid"`
		Windows  []struct {
			WindowID json.RawMessage `json:"window_id"`
			PID      int             `json:"pid"`
		} `json:"windows"`
	}
	if json.Unmarshal(resp.Result, &raw) != nil || raw.PID <= 0 {
		return
	}
	var asked string
	_ = json.Unmarshal(req.Args["app_id"], &asked)
	appID := firstNonEmpty(raw.AppID, raw.BundleID, asked)
	if appID == "" {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.cache.pidToApp == nil {
		d.cache.pidToApp = map[int]string{}
	}
	if _, known := d.cache.pidToApp[raw.PID]; known || len(d.cache.pidToApp) < computerbridge.MaxTargetWindows {
		d.cache.pidToApp[raw.PID] = appID
	}
	if d.cache.winToPID == nil {
		d.cache.winToPID = map[string]int{}
	}
	for _, w := range raw.Windows {
		winID, _, _ := parseWindowIDRaw(w.WindowID)
		pid := w.PID
		if pid <= 0 {
			pid = raw.PID
		}
		if winID != "" && len(d.cache.winToPID) < computerbridge.MaxTargetWindows {
			d.cache.winToPID[winID] = pid
		}
	}
}

// needsAppRefresh reports a window listing with a process this adapter
// cannot yet name an app for, as when list_windows comes before list_apps.
func (d *cuaDriver) needsAppRefresh(result json.RawMessage) bool {
	var raw struct {
		Windows []struct {
			AppID    string `json:"app_id"`
			BundleID string `json:"bundle_id"`
			PID      int    `json:"pid"`
		} `json:"windows"`
	}
	if json.Unmarshal(result, &raw) != nil {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, w := range raw.Windows {
		if w.PID > 0 && w.AppID == "" && w.BundleID == "" && d.cache.pidToApp[w.PID] == "" {
			return true
		}
	}
	return false
}

func (d *cuaDriver) normalizeWindowState(resp computer.CallResponse) (computer.CallResponse, error) {
	var raw map[string]json.RawMessage
	if json.Unmarshal(resp.Result, &raw) != nil {
		return resp, nil
	}
	var winStr string
	if wid, ok := raw["window_id"]; ok {
		if parsed, _, _ := parseWindowIDRaw(wid); parsed != "" {
			winStr = parsed
			raw["window_id"], _ = json.Marshal(winStr)
		}
	}
	if winStr != "" {
		var pid int
		if json.Unmarshal(raw["pid"], &pid) == nil && pid > 0 {
			d.mu.Lock()
			if d.cache.winToPID == nil {
				d.cache.winToPID = map[string]int{}
			}
			if _, known := d.cache.winToPID[winStr]; known || len(d.cache.winToPID) < computerbridge.MaxTargetWindows {
				d.cache.winToPID[winStr] = pid
			}
			d.mu.Unlock()
		}
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return computer.CallResponse{}, err
	}
	resp.Result = encoded
	return resp, nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
