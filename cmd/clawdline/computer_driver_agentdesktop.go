package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/sainteye/clawdline/internal/adapters/agentdesktop"
	"github.com/sainteye/clawdline/internal/app/computerbridge"
	"github.com/sainteye/clawdline/internal/domain/computer"
)

const (
	defaultSnapshotElements = 1200
	maxSnapshotElements     = 2000
)

type agentDesktopRunner interface {
	Run(ctx context.Context, args []string, stdin string) (agentdesktop.Envelope, error)
	QuarantineKill(ctx context.Context) error
	Installed() bool
}

type adBounds struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

type adCaptureMeta struct {
	winID     string
	bounds    adBounds
	snapW     int
	snapH     int
	lockEpoch uint64
	isDesktop bool
}

// agentDesktopDriver implements computer.Driver over the pinned
// vercel-labs/agent-desktop binary.
type agentDesktopDriver struct {
	client agentDesktopRunner

	mu            sync.Mutex
	gen           uint64
	running       bool
	pidToApp      map[int]string
	winToPID      map[string]int
	winToBounds   map[string]adBounds
	winOrder      []string
	snapToWin     map[string]string
	snapOrder     []string
	captureToMeta map[string]adCaptureMeta
	captureOrder  []string
	lastEpoch     uint64
	desktopSeq    uint64
	lastDesktopW  float64
	lastDesktopH  float64
	lastSnapW     int
	lastSnapH     int
}

func newAgentDesktopDriver(stateDir string) *agentDesktopDriver {
	return &agentDesktopDriver{client: agentdesktop.New(stateDir)}
}

// BackgroundPixelVerified reports false because agent-desktop coordinate
// actions post physical screen-space events rather than window-confined input.
func (d *agentDesktopDriver) BackgroundPixelVerified() bool { return false }

func (d *agentDesktopDriver) ListTools(context.Context) ([]string, error) {
	out := make([]string, 0, len(computer.AllowedTools))
	for _, t := range computer.AllowedTools {
		if t == computer.ToolZoom || t == computer.ToolInvokeMenu {
			continue
		}
		out = append(out, t)
	}
	return out, nil
}

func (d *agentDesktopDriver) Close() error {
	return d.QuarantineKill(context.Background())
}

func (d *agentDesktopDriver) resetCaches() {
	d.mu.Lock()
	d.pidToApp = nil
	d.winToPID = nil
	d.winToBounds = nil
	d.winOrder = nil
	d.snapToWin = nil
	d.snapOrder = nil
	d.captureToMeta = nil
	d.captureOrder = nil
	d.lastEpoch = 0
	d.lastDesktopW = 0
	d.lastDesktopH = 0
	d.lastSnapW = 0
	d.lastSnapH = 0
	d.mu.Unlock()
}

func (d *agentDesktopDriver) QuarantineKill(ctx context.Context) error {
	err := d.client.QuarantineKill(ctx)
	if err == nil {
		d.mu.Lock()
		d.gen++
		d.running = false
		d.pidToApp = nil
		d.winToPID = nil
		d.winToBounds = nil
		d.winOrder = nil
		d.snapToWin = nil
		d.snapOrder = nil
		d.captureToMeta = nil
		d.captureOrder = nil
		d.lastEpoch = 0
		d.lastDesktopW = 0
		d.lastDesktopH = 0
		d.lastSnapW = 0
		d.lastSnapH = 0
		d.mu.Unlock()
	}
	return err
}

func (d *agentDesktopDriver) Status(context.Context) computer.DriverStatus {
	installed := d.client.Installed()
	d.mu.Lock()
	defer d.mu.Unlock()
	st := computer.DriverStatus{Kind: computer.DriverAgentDesktop, State: computer.DriverStopped, Generation: d.gen}
	switch {
	case !installed:
		d.running = false
		st.State = computer.DriverMissing
	case d.running:
		st.State = computer.DriverRunning
	}
	return st
}

func (d *agentDesktopDriver) Call(ctx context.Context, req computer.CallRequest) (computer.CallResponse, error) {
	if req.LockEpoch > 0 {
		d.mu.Lock()
		if d.lastEpoch != 0 && d.lastEpoch != req.LockEpoch {
			d.captureToMeta = nil
			d.captureOrder = nil
			d.snapToWin = nil
			d.snapOrder = nil
		}
		d.lastEpoch = req.LockEpoch
		d.mu.Unlock()
	}
	switch req.Tool {
	case computer.ToolListApps:
		return d.callListApps(ctx)
	case computer.ToolListWindows:
		return d.callListWindows(ctx)
	case computer.ToolGetWindowState:
		return d.callWindowState(ctx, req)
	case computer.ToolGetDesktopState:
		return d.callDesktopState(ctx, req)
	case computer.ToolLaunchApp:
		return d.callLaunchApp(ctx, req)
	case computer.ToolClick:
		return d.callClick(ctx, req, "click")
	case computer.ToolDoubleClick:
		return d.callClick(ctx, req, "double-click")
	case computer.ToolRightClick:
		return d.callClick(ctx, req, "right-click")
	case computer.ToolTypeText:
		return d.callTypeText(ctx, req)
	case computer.ToolSetValue:
		return d.callSetValue(ctx, req)
	case computer.ToolScroll:
		return d.callScroll(ctx, req)
	case computer.ToolPressKey:
		return d.callPressKey(ctx, req)
	case computer.ToolHotkey:
		return d.callHotkey(ctx, req)
	case computer.ToolDrag:
		return d.callDrag(ctx, req)
	case computer.ToolZoom:
		return computer.CallResponse{}, computer.Refuse(computer.CodeToolNotAllowed, "zoom is not supported by agent-desktop; use window-state or switch to cua-driver")
	case computer.ToolInvokeMenu:
		return computer.CallResponse{}, computer.Refuse(computer.CodeToolNotAllowed, "invoke-menu is not directly supported by agent-desktop; use click on menu refs or switch to cua-driver")
	default:
		return computer.CallResponse{}, computer.Refuse(computer.CodeToolNotAllowed, fmt.Sprintf("%q is not supported by agent-desktop", req.Tool))
	}
}

func (d *agentDesktopDriver) run(ctx context.Context, args []string, stdin string) (agentdesktop.Envelope, error) {
	env, err := d.client.Run(ctx, args, stdin)
	if err != nil {
		return agentdesktop.Envelope{}, agentDesktopRefusal(err)
	}
	d.mu.Lock()
	d.running = true
	d.mu.Unlock()
	if !env.OK {
		return agentdesktop.Envelope{}, agentDesktopEnvelopeErr(env.Error)
	}
	return env, nil
}

func agentDesktopRefusal(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, agentdesktop.ErrDriverMissing):
		return computer.Refuse(computer.CodeDriverMissing, "agent-desktop is not installed")
	case errors.Is(err, agentdesktop.ErrDriverIntegrityFailed):
		return computer.Refuse(computer.CodeDriverIntegrityFailed, "agent-desktop failed its integrity check")
	case errors.Is(err, agentdesktop.ErrPlatformUnsupported):
		return computer.Refuse(computer.CodePlatformUnsupported, "this desktop cannot be controlled")
	case errors.Is(err, agentdesktop.ErrDriverBusy):
		return computer.Refuse(computer.CodeBusy, "agent-desktop is busy")
	case errors.Is(err, agentdesktop.ErrNotDelivered):
		r := computer.Refuse(computer.CodeDriverUnavailable, "the request never reached agent-desktop")
		r.Detail = notDeliveredDetail
		return r
	}
	return err
}

func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

func isUncertainCommandError(ce *agentdesktop.CommandError) bool {
	if ce == nil {
		return true
	}
	if ce.Disposition == nil {
		return false
	}
	state := ce.Disposition.DeliveryState()
	if state == "delivery_uncertain" || state == "unknown" {
		return true
	}
	if state == "" && ce.Disposition.Retry == "unsafe" {
		return true
	}
	return false
}

func agentDesktopEnvelopeErr(ce *agentdesktop.CommandError) error {
	if ce == nil {
		return errors.New("agent-desktop returned an empty error")
	}
	// If agent-desktop itself reports uncertain delivery, return a non-refusal
	// error so the bridge quarantines the driver instead of assuming safety.
	if isUncertainCommandError(ce) {
		return fmt.Errorf("agent-desktop %s: %s", ce.Code, ce.Message)
	}
	msg := strings.TrimSpace(ce.Message)
	if ce.Suggestion != "" {
		msg = strings.TrimSpace(msg + " " + ce.Suggestion)
	}
	if msg == "" {
		msg = ce.Code
	}
	msg = truncateUTF8(msg, maxDriverErrorBytes)
	var code computer.RefusalCode
	switch ce.Code {
	case "STALE_REF":
		code = computer.CodeTargetStale
	case "AMBIGUOUS_TARGET", "ELEMENT_NOT_FOUND", "WINDOW_NOT_FOUND", "APP_NOT_FOUND":
		code = computer.CodeTargetUnverified
	case "INVALID_ARGS":
		code = computer.CodeBadRequest
	case "POLICY_DENIED":
		code = computer.CodeForegroundNotAllowed
	case "PERM_DENIED":
		code = computer.CodeLocalActionRequired
	case "ACTION_NOT_SUPPORTED":
		code = computer.CodeToolNotAllowed
	default:
		if strings.Contains(strings.ToLower(msg), "--headed") {
			code = computer.CodeForegroundNotAllowed
		} else {
			code = computer.CodeDriverUnavailable
		}
	}
	r := computer.Refuse(code, msg)
	r.Detail = driverErrorDetail
	return r
}

func (d *agentDesktopDriver) recordWindowBoundsLocked(winID string, b adBounds) {
	if winID == "" {
		return
	}
	if d.winToBounds == nil {
		d.winToBounds = map[string]adBounds{}
	}
	if _, exists := d.winToBounds[winID]; !exists {
		d.winOrder = append(d.winOrder, winID)
	}
	d.winToBounds[winID] = b
	for len(d.winOrder) > computerbridge.MaxTargetWindows {
		oldest := d.winOrder[0]
		d.winOrder = d.winOrder[1:]
		delete(d.winToBounds, oldest)
		delete(d.winToPID, oldest)
	}
}

func (d *agentDesktopDriver) recordSnapWindowLocked(snapID, winID string) {
	if snapID == "" || winID == "" {
		return
	}
	if d.snapToWin == nil {
		d.snapToWin = map[string]string{}
	}
	if _, exists := d.snapToWin[snapID]; !exists {
		d.snapOrder = append(d.snapOrder, snapID)
	}
	d.snapToWin[snapID] = winID
	for len(d.snapOrder) > computerbridge.MaxTargetSnapshots {
		delete(d.snapToWin, d.snapOrder[0])
		d.snapOrder = d.snapOrder[1:]
	}
}

func (d *agentDesktopDriver) winForElementToken(tok string) string {
	snapID, _, ok := strings.Cut(tok, ":")
	if !ok || snapID == "" {
		return ""
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.snapToWin[snapID]
}

func (d *agentDesktopDriver) callListApps(ctx context.Context) (computer.CallResponse, error) {
	env, err := d.run(ctx, []string{"list-apps"}, "")
	if err != nil {
		return computer.CallResponse{}, err
	}
	var data struct {
		Apps []struct {
			BundleID string `json:"bundle_id"`
			Name     string `json:"name"`
			PID      int    `json:"pid"`
		} `json:"apps"`
	}
	if json.Unmarshal(env.Data, &data) != nil {
		return computer.CallResponse{}, computer.Refuse(computer.CodeTargetUnverified, "could not decode agent-desktop app list")
	}
	out := computer.AppList{Apps: make([]computer.AppInfo, 0, len(data.Apps))}
	pidToApp := make(map[int]string, min(len(data.Apps), computerbridge.MaxTargetWindows))
	for _, a := range data.Apps {
		id := firstNonEmpty(a.BundleID, a.Name)
		if id == "" {
			continue
		}
		out.Apps = append(out.Apps, computer.AppInfo{
			AppID: id,
			Name:  firstNonEmpty(a.Name, id),
			PID:   a.PID,
		})
		if a.PID > 0 && len(pidToApp) < computerbridge.MaxTargetWindows {
			pidToApp[a.PID] = id
		}
	}
	d.mu.Lock()
	d.pidToApp = pidToApp
	d.mu.Unlock()
	raw, err := json.Marshal(out)
	if err != nil {
		return computer.CallResponse{}, err
	}
	return computer.CallResponse{Result: raw}, nil
}

func (d *agentDesktopDriver) callListWindows(ctx context.Context) (computer.CallResponse, error) {
	env, err := d.run(ctx, []string{"list-windows"}, "")
	if err != nil {
		return computer.CallResponse{}, err
	}
	var wins []struct {
		ID      string   `json:"id"`
		AppName string   `json:"app_name"`
		PID     int      `json:"pid"`
		Title   string   `json:"title"`
		Bounds  adBounds `json:"bounds"`
		Visible bool     `json:"visible"`
	}
	if json.Unmarshal(env.Data, &wins) != nil {
		return computer.CallResponse{}, computer.Refuse(computer.CodeTargetUnverified, "could not decode agent-desktop window list")
	}
	d.mu.Lock()
	needsApps := len(d.pidToApp) == 0
	if !needsApps {
		for _, w := range wins {
			if w.PID > 0 && d.pidToApp[w.PID] == "" {
				needsApps = true
				break
			}
		}
	}
	d.mu.Unlock()
	if needsApps {
		_, _ = d.callListApps(ctx)
	}
	d.mu.Lock()
	pidMap := d.pidToApp
	d.winToPID = make(map[string]int, min(len(wins), computerbridge.MaxTargetWindows))
	d.winToBounds = make(map[string]adBounds, min(len(wins), computerbridge.MaxTargetWindows))
	d.winOrder = d.winOrder[:0]
	out := computer.WindowList{Windows: make([]computer.WindowInfo, 0, len(wins))}
	for _, w := range wins {
		if w.ID == "" {
			continue
		}
		appID := firstNonEmpty(pidMap[w.PID], w.AppName)
		out.Windows = append(out.Windows, computer.WindowInfo{
			WindowID: w.ID,
			AppID:    appID,
			PID:      w.PID,
			Title:    w.Title,
		})
		if w.PID > 0 && len(d.winToPID) < computerbridge.MaxTargetWindows {
			d.winToPID[w.ID] = w.PID
		}
		d.recordWindowBoundsLocked(w.ID, w.Bounds)
	}
	d.mu.Unlock()
	raw, err := json.Marshal(out)
	if err != nil {
		return computer.CallResponse{}, err
	}
	return computer.CallResponse{Result: raw}, nil
}

type adTreeNode struct {
	RefID            string       `json:"ref_id,omitempty"`
	Role             string       `json:"role,omitempty"`
	Name             string       `json:"name,omitempty"`
	Value            string       `json:"value,omitempty"`
	Description      string       `json:"description,omitempty"`
	Bounds           *adBounds    `json:"bounds,omitempty"`
	AvailableActions []string     `json:"available_actions,omitempty"`
	States           []string     `json:"states,omitempty"`
	Children         []adTreeNode `json:"children,omitempty"`
}

type flatADElement struct {
	ElementToken string    `json:"element_token,omitempty"`
	Role         string    `json:"role,omitempty"`
	Title        string    `json:"title,omitempty"`
	Value        string    `json:"value,omitempty"`
	Description  string    `json:"description,omitempty"`
	Bounds       *adBounds `json:"bounds,omitempty"`
	Actions      []string  `json:"actions,omitempty"`
	States       []string  `json:"states,omitempty"`
}

func flattenADTree(node adTreeNode, out *[]flatADElement, maxElems int) {
	if len(*out) >= maxElems {
		return
	}
	if node.RefID != "" || node.Name != "" || node.Value != "" {
		*out = append(*out, flatADElement{
			ElementToken: node.RefID,
			Role:         node.Role,
			Title:        node.Name,
			Value:        node.Value,
			Description:  node.Description,
			Bounds:       node.Bounds,
			Actions:      node.AvailableActions,
			States:       node.States,
		})
	}
	for _, ch := range node.Children {
		if len(*out) >= maxElems {
			return
		}
		flattenADTree(ch, out, maxElems)
	}
}

func (d *agentDesktopDriver) callWindowState(ctx context.Context, req computer.CallRequest) (computer.CallResponse, error) {
	winID := argStr(req.Args, "window_id")
	if winID == "" {
		return computer.CallResponse{}, computer.Refuse(computer.CodeBadRequest, "window_id is required")
	}
	args := []string{"snapshot", "--window-id", winID, "--compact", "--include-bounds"}
	if req.Session != "" {
		args = append(args, "--session", req.Session)
	}
	if depth := argInt(req.Args, "max_depth"); depth > 0 {
		args = append(args, "--max-depth", strconv.Itoa(depth))
	}
	env, err := d.run(ctx, args, "")
	if err != nil {
		return computer.CallResponse{}, err
	}
	var snap struct {
		App        string     `json:"app"`
		Complete   bool       `json:"complete"`
		RefCount   int        `json:"ref_count"`
		SnapshotID string     `json:"snapshot_id"`
		Tree       adTreeNode `json:"tree"`
	}
	if json.Unmarshal(env.Data, &snap) != nil || snap.SnapshotID == "" {
		return computer.CallResponse{}, computer.Refuse(computer.CodeTargetUnverified, "could not decode agent-desktop snapshot")
	}

	maxElems := argInt(req.Args, "max_elements")
	if maxElems <= 0 || maxElems > maxSnapshotElements {
		maxElems = defaultSnapshotElements
	}
	initCap := max(0, snap.RefCount)
	if initCap+16 < maxElems {
		initCap += 16
	} else {
		initCap = maxElems
	}
	elements := make([]flatADElement, 0, initCap)
	flattenADTree(snap.Tree, &elements, maxElems)

	// Prefix snapshot_id with "@" so target_binder's strings.Cut(element_token, ":")
	// matches agent-desktop's "@<snapshot_id>:eN" refs directly.
	wireSnapID := snap.SnapshotID
	if !strings.HasPrefix(wireSnapID, "@") {
		wireSnapID = "@" + wireSnapID
	}

	d.mu.Lock()
	pid := req.PID
	if pid <= 0 {
		pid = d.winToPID[winID]
	}
	bounds := d.winToBounds[winID]
	if snap.Tree.Bounds != nil && snap.Tree.Bounds.Width > 0 && snap.Tree.Bounds.Height > 0 {
		bounds = *snap.Tree.Bounds
		d.recordWindowBoundsLocked(winID, bounds)
	}
	d.recordSnapWindowLocked(wireSnapID, winID)
	d.mu.Unlock()

	var shotImg []byte
	var shotW, shotH int
	if includeShot, set := argBool(req.Args, "include_screenshot"); !set || includeShot {
		if img, w, h, _, _, serr := d.captureScreenshot(ctx, []string{"screenshot", "--window-id", winID}); serr == nil {
			shotImg, shotW, shotH = img, w, h
		}
	}

	payload := map[string]any{
		"snapshot_id":       wireSnapID,
		"window_id":         winID,
		"pid":               pid,
		"app_name":          snap.App,
		"elements_complete": snap.Complete,
		"element_count":     len(elements),
		"ref_count":         snap.RefCount,
		"window_bounds":     bounds,
		"elements":          elements,
		"driver":            "agent_desktop",
	}
	// Only issue a capture_id when a real screenshot and verified window bounds
	// were captured; never bind a screenshot-less snapshot to coordinate clicks.
	if shotW > 0 && shotH > 0 {
		payload["screenshot_width"] = shotW
		payload["screenshot_height"] = shotH
		if bounds.Width > 0 && bounds.Height > 0 {
			payload["capture_id"] = wireSnapID
			d.recordCapture(wireSnapID, adCaptureMeta{
				winID:     winID,
				bounds:    bounds,
				snapW:     shotW,
				snapH:     shotH,
				lockEpoch: req.LockEpoch,
			})
		}
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return computer.CallResponse{}, err
	}
	if len(raw) > computerbridge.MaxResultBytes {
		return computer.CallResponse{}, computer.Refuse(computer.CodeResultTooLarge, "the driver's answer is too large")
	}
	return computer.CallResponse{Result: raw, Image: shotImg, Width: shotW, Height: shotH}, nil
}

func (d *agentDesktopDriver) callDesktopState(ctx context.Context, req computer.CallRequest) (computer.CallResponse, error) {
	img, w, h, origW, origH, err := d.captureScreenshot(ctx, []string{"screenshot", "--screen", "0"})
	if err != nil {
		return computer.CallResponse{}, err
	}
	d.mu.Lock()
	d.desktopSeq++
	capID := fmt.Sprintf("@desk-%d", d.desktopSeq)
	d.lastDesktopW = origW
	d.lastDesktopH = origH
	d.lastSnapW = w
	d.lastSnapH = h
	d.mu.Unlock()

	d.recordCapture(capID, adCaptureMeta{
		bounds:    adBounds{Width: origW, Height: origH},
		snapW:     w,
		snapH:     h,
		lockEpoch: req.LockEpoch,
		isDesktop: true,
	})

	raw, err := json.Marshal(map[string]any{
		"capture_id":        capID,
		"driver":            "agent_desktop",
		"display":           "primary",
		"screen_width":      origW,
		"screen_height":     origH,
		"width":             w,
		"height":            h,
		"screenshot_width":  w,
		"screenshot_height": h,
	})
	if err != nil {
		return computer.CallResponse{}, err
	}
	return computer.CallResponse{Result: raw, Image: img, Width: w, Height: h}, nil
}

func (d *agentDesktopDriver) recordCapture(id string, meta adCaptureMeta) {
	if id == "" {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.captureToMeta == nil {
		d.captureToMeta = map[string]adCaptureMeta{}
	}
	if _, exists := d.captureToMeta[id]; !exists {
		d.captureOrder = append(d.captureOrder, id)
	}
	d.captureToMeta[id] = meta
	for len(d.captureOrder) > computerbridge.MaxTargetSnapshots {
		delete(d.captureToMeta, d.captureOrder[0])
		d.captureOrder = d.captureOrder[1:]
	}
}

func (d *agentDesktopDriver) focusWindow(ctx context.Context, winID string) error {
	if winID == "" {
		return nil
	}
	_, err := d.run(ctx, []string{"focus-window", "--window-id", winID, "--headed"}, "")
	return err
}

func isSafeOffscreenError(ce *agentdesktop.CommandError) bool {
	if ce == nil {
		return false
	}
	if ce.Disposition.DeliveryState() != "not_delivered" {
		return false
	}
	if ce.Disposition.Retry != "" && ce.Disposition.Retry != "safe" {
		return false
	}
	combined := strings.ToLower(ce.Message + " " + ce.Suggestion)
	return strings.Contains(combined, "offscreen") || strings.Contains(combined, "off screen") || strings.Contains(combined, "scroll-to")
}

func (d *agentDesktopDriver) runRefActionWithScrollTo(ctx context.Context, session, ref string, fg bool, args []string, stdin string) (agentdesktop.Envelope, error) {
	env, err := d.client.Run(ctx, args, stdin)
	if err != nil {
		return agentdesktop.Envelope{}, agentDesktopRefusal(err)
	}
	d.mu.Lock()
	d.running = true
	d.mu.Unlock()
	if env.OK {
		return env, nil
	}
	if !isSafeOffscreenError(env.Error) || ref == "" {
		return agentdesktop.Envelope{}, agentDesktopEnvelopeErr(env.Error)
	}
	scrollArgs := []string{"scroll-to"}
	if session != "" {
		scrollArgs = append(scrollArgs, "--session", session)
	}
	if fg {
		scrollArgs = append(scrollArgs, "--headed")
	}
	scrollArgs = append(scrollArgs, ref)
	senv, serr := d.client.Run(ctx, scrollArgs, "")
	if serr != nil {
		// Propagate process/timeout/unknown errors directly so the bridge
		// quarantines instead of treating an uncertain scroll-to as a refusal.
		return agentdesktop.Envelope{}, agentDesktopRefusal(serr)
	}
	if !senv.OK {
		// Only fall back to the original refusal when scroll-to itself proved
		// not_delivered; uncertain or unknown scroll-to outcomes must propagate.
		if senv.Error != nil && senv.Error.Disposition.DeliveryState() == "not_delivered" {
			return agentdesktop.Envelope{}, agentDesktopEnvelopeErr(env.Error)
		}
		return agentdesktop.Envelope{}, agentDesktopEnvelopeErr(senv.Error)
	}
	return d.run(ctx, args, stdin)
}

func (d *agentDesktopDriver) captureScreenshot(ctx context.Context, args []string) (img []byte, w, h int, logicalW, logicalH float64, err error) {
	env, err := d.run(ctx, args, "")
	if err != nil {
		return nil, 0, 0, 0, 0, err
	}
	var shot struct {
		Data        string  `json:"data"`
		Width       int     `json:"width"`
		Height      int     `json:"height"`
		ScaleFactor float64 `json:"scale_factor"`
	}
	if json.Unmarshal(env.Data, &shot) != nil || shot.Data == "" {
		return nil, 0, 0, 0, 0, computer.Refuse(computer.CodeTargetUnverified, "agent-desktop returned no screenshot data")
	}
	raw, err := base64.StdEncoding.DecodeString(shot.Data)
	if err != nil {
		return nil, 0, 0, 0, 0, computer.Refuse(computer.CodeTargetUnverified, "could not decode screenshot")
	}
	fitted, fw, fh, err := fitSnapshot(raw)
	if err != nil {
		return nil, 0, 0, 0, 0, err
	}
	scale := shot.ScaleFactor
	if scale <= 0 {
		scale = 1
	}
	return fitted, fw, fh, float64(shot.Width) / scale, float64(shot.Height) / scale, nil
}
