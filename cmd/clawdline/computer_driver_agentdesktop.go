package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"

	"github.com/sainteye/clawdline/internal/adapters/agentdesktop"
	"github.com/sainteye/clawdline/internal/app/computerbridge"
	"github.com/sainteye/clawdline/internal/domain/computer"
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
	captureToMeta map[string]adCaptureMeta
	captureOrder  []string
	desktopSeq    uint64
	lastDesktopW  float64
	lastDesktopH  float64
	lastSnapW     int
	lastSnapH     int
}

func newAgentDesktopDriver(stateDir string) *agentDesktopDriver {
	return &agentDesktopDriver{client: agentdesktop.New(stateDir)}
}

func (d *agentDesktopDriver) ListTools(context.Context) ([]string, error) {
	return append([]string{}, computer.AllowedTools...), nil
}

func (d *agentDesktopDriver) Close() error {
	return d.QuarantineKill(context.Background())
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
		d.captureToMeta = nil
		d.captureOrder = nil
		d.mu.Unlock()
	}
	return err
}

func (d *agentDesktopDriver) Status(context.Context) computer.DriverStatus {
	d.mu.Lock()
	defer d.mu.Unlock()
	st := computer.DriverStatus{Kind: computer.DriverAgentDesktop, State: computer.DriverStopped, Generation: d.gen}
	switch {
	case d.running:
		st.State = computer.DriverRunning
	case !d.client.Installed():
		st.State = computer.DriverMissing
	}
	return st
}

func (d *agentDesktopDriver) Call(ctx context.Context, req computer.CallRequest) (computer.CallResponse, error) {
	switch req.Tool {
	case computer.ToolListApps:
		return d.callListApps(ctx)
	case computer.ToolListWindows:
		return d.callListWindows(ctx)
	case computer.ToolGetWindowState:
		return d.callWindowState(ctx, req)
	case computer.ToolGetDesktopState:
		return d.callDesktopState(ctx)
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

func agentDesktopEnvelopeErr(ce *agentdesktop.CommandError) error {
	if ce == nil {
		r := computer.Refuse(computer.CodeDriverUnavailable, "agent-desktop returned an error")
		r.Detail = driverErrorDetail
		return r
	}
	// If agent-desktop itself reports uncertain delivery, return a non-refusal
	// error so the bridge quarantines the driver instead of assuming safety.
	if state := ce.Disposition.DeliveryState(); state == "delivery_uncertain" || state == "unknown" {
		return fmt.Errorf("agent-desktop %s: %s", ce.Code, ce.Message)
	}
	msg := strings.TrimSpace(ce.Message)
	if ce.Suggestion != "" {
		msg = strings.TrimSpace(msg + " " + ce.Suggestion)
	}
	if msg == "" {
		msg = ce.Code
	}
	if len(msg) > maxDriverErrorBytes {
		msg = msg[:maxDriverErrorBytes] + "…"
	}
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
	pidToApp := make(map[int]string, len(data.Apps))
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
	d.mu.Unlock()
	if needsApps {
		_, _ = d.callListApps(ctx)
	}
	d.mu.Lock()
	pidMap := d.pidToApp
	winToPID := make(map[string]int, len(wins))
	winToBounds := make(map[string]adBounds, len(wins))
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
		if len(winToPID) < computerbridge.MaxTargetWindows {
			if w.PID > 0 {
				winToPID[w.ID] = w.PID
			}
			winToBounds[w.ID] = w.Bounds
		}
	}
	d.winToPID = winToPID
	d.winToBounds = winToBounds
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
	if maxElems <= 0 || maxElems > 2000 {
		maxElems = 1200
	}
	elements := make([]flatADElement, 0, min(snap.RefCount+16, maxElems))
	flattenADTree(snap.Tree, &elements, maxElems)

	d.mu.Lock()
	pid := req.PID
	if pid <= 0 {
		pid = d.winToPID[winID]
	}
	bounds := d.winToBounds[winID]
	if snap.Tree.Bounds != nil && snap.Tree.Bounds.Width > 0 {
		bounds = *snap.Tree.Bounds
		if d.winToBounds == nil {
			d.winToBounds = map[string]adBounds{}
		}
		d.winToBounds[winID] = bounds
	}
	d.mu.Unlock()

	// Prefix snapshot_id with "@" so target_binder's strings.Cut(element_token, ":")
	// matches agent-desktop's "@<snapshot_id>:eN" refs directly.
	wireSnapID := snap.SnapshotID
	if !strings.HasPrefix(wireSnapID, "@") {
		wireSnapID = "@" + wireSnapID
	}

	var shotImg []byte
	var shotW, shotH int
	if includeShot, set := argBool(req.Args, "include_screenshot"); !set || includeShot {
		if img, w, h, origW, origH, serr := d.captureScreenshot(ctx, []string{"screenshot", "--window-id", winID}); serr == nil {
			shotImg, shotW, shotH = img, w, h
			if bounds.Width <= 0 && origW > 0 && origH > 0 {
				bounds.Width, bounds.Height = origW, origH
			}
		}
	}

	d.recordCapture(wireSnapID, adCaptureMeta{
		winID:  winID,
		bounds: bounds,
		snapW:  shotW,
		snapH:  shotH,
	})

	payload := map[string]any{
		"snapshot_id":       wireSnapID,
		"capture_id":        wireSnapID,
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
	if shotW > 0 && shotH > 0 {
		payload["screenshot_width"] = shotW
		payload["screenshot_height"] = shotH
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

func (d *agentDesktopDriver) callDesktopState(ctx context.Context) (computer.CallResponse, error) {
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
	if serr != nil || !senv.OK {
		// Semantic scroll-to is not supported or could not verify visibility
		// on this window; return the original refusal without guessing.
		return agentdesktop.Envelope{}, agentDesktopEnvelopeErr(env.Error)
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

func (d *agentDesktopDriver) callLaunchApp(ctx context.Context, req computer.CallRequest) (computer.CallResponse, error) {
	appID := argStr(req.Args, "app_id")
	if appID == "" {
		return computer.CallResponse{}, computer.Refuse(computer.CodeBadRequest, "app_id is required")
	}
	args := []string{"launch", appID}
	if isForeground(req.Args) {
		args = append(args, "--activate", "--headed")
	}
	env, err := d.run(ctx, args, "")
	if err != nil {
		return computer.CallResponse{}, err
	}
	return computer.CallResponse{Result: env.Data}, nil
}

func (d *agentDesktopDriver) callClick(ctx context.Context, req computer.CallRequest, sub string) (computer.CallResponse, error) {
	fg := isForeground(req.Args)
	if ref := argStr(req.Args, "element_token"); ref != "" {
		args := []string{sub}
		if req.Session != "" {
			args = append(args, "--session", req.Session)
		}
		if fg {
			args = append(args, "--headed")
		}
		args = append(args, ref)
		env, err := d.runRefActionWithScrollTo(ctx, req.Session, ref, fg, args, "")
		if err != nil {
			return computer.CallResponse{}, err
		}
		return computer.CallResponse{Result: env.Data}, nil
	}
	x, y, targetWinID, ok := d.resolveAbsPoint(req.Args, "x", "y")
	if !ok {
		return computer.CallResponse{}, computer.Refuse(computer.CodeBadRequest, "click requires element_token or x and y")
	}
	if !fg && argStr(req.Args, "scope") != "desktop" {
		return computer.CallResponse{}, computer.Refuse(computer.CodeForegroundNotAllowed, "coordinate click with agent-desktop requires Allow foreground actions")
	}
	if err := d.focusWindow(ctx, targetWinID); err != nil {
		return computer.CallResponse{}, err
	}
	args := []string{"mouse-click", "--headed", "--xy", fmt.Sprintf("%d,%d", x, y)}
	if sub == "right-click" {
		args = append(args, "--button", "right")
	} else if sub == "double-click" {
		args = append(args, "--count", "2")
	}
	env, err := d.run(ctx, args, "")
	if err != nil {
		return computer.CallResponse{}, err
	}
	return computer.CallResponse{Result: env.Data}, nil
}

func (d *agentDesktopDriver) callTypeText(ctx context.Context, req computer.CallRequest) (computer.CallResponse, error) {
	text := argStr(req.Args, "text")
	if text == "" {
		return computer.CallResponse{}, computer.Refuse(computer.CodeBadRequest, "text is required")
	}
	ref := argStr(req.Args, "element_token")
	if ref == "" {
		return computer.CallResponse{}, computer.Refuse(computer.CodeBadRequest, "agent-desktop type requires --element TOKEN; click a field or pass its element_token")
	}
	fg := isForeground(req.Args)
	args := []string{"type", "--stdin"}
	if req.Session != "" {
		args = append(args, "--session", req.Session)
	}
	if fg {
		args = append(args, "--headed")
	}
	args = append(args, ref)
	env, err := d.runRefActionWithScrollTo(ctx, req.Session, ref, fg, args, text)
	if err != nil {
		return computer.CallResponse{}, err
	}
	return computer.CallResponse{Result: env.Data}, nil
}

func (d *agentDesktopDriver) callSetValue(ctx context.Context, req computer.CallRequest) (computer.CallResponse, error) {
	ref := argStr(req.Args, "element_token")
	if ref == "" {
		return computer.CallResponse{}, computer.Refuse(computer.CodeBadRequest, "element_token is required")
	}
	val := argStr(req.Args, "value")
	fg := isForeground(req.Args)
	args := []string{"set-value", "--stdin"}
	if req.Session != "" {
		args = append(args, "--session", req.Session)
	}
	if fg {
		args = append(args, "--headed")
	}
	args = append(args, ref)
	env, err := d.runRefActionWithScrollTo(ctx, req.Session, ref, fg, args, val)
	if err != nil {
		return computer.CallResponse{}, err
	}
	return computer.CallResponse{Result: env.Data}, nil
}

func (d *agentDesktopDriver) callScroll(ctx context.Context, req computer.CallRequest) (computer.CallResponse, error) {
	dir := strings.ToLower(argStr(req.Args, "direction"))
	if dir == "" {
		dir = "down"
	}
	amount := argInt(req.Args, "amount")
	if amount <= 0 {
		amount = 3
	}
	if ref := argStr(req.Args, "element_token"); ref != "" {
		args := []string{"scroll", "--direction", dir, "--amount", strconv.Itoa(amount)}
		if req.Session != "" {
			args = append(args, "--session", req.Session)
		}
		if isForeground(req.Args) {
			args = append(args, "--headed")
		}
		args = append(args, ref)
		env, err := d.run(ctx, args, "")
		if err != nil {
			return computer.CallResponse{}, err
		}
		return computer.CallResponse{Result: env.Data}, nil
	}
	x, y, targetWinID, ok := d.resolveAbsPoint(req.Args, "x", "y")
	if !ok {
		return computer.CallResponse{}, computer.Refuse(computer.CodeBadRequest, "scroll requires element_token or x and y")
	}
	if !isForeground(req.Args) && argStr(req.Args, "scope") != "desktop" {
		return computer.CallResponse{}, computer.Refuse(computer.CodeForegroundNotAllowed, "coordinate scroll with agent-desktop requires Allow foreground actions")
	}
	if err := d.focusWindow(ctx, targetWinID); err != nil {
		return computer.CallResponse{}, err
	}
	dx, dy := 0, 0
	switch dir {
	case "up":
		dy = amount
	case "down":
		dy = -amount
	case "left":
		dx = -amount
	case "right":
		dx = amount
	default:
		dy = -amount
	}
	args := []string{"mouse-wheel", "--headed", fmt.Sprintf("--x=%d", x), fmt.Sprintf("--y=%d", y), fmt.Sprintf("--dx=%d", dx), fmt.Sprintf("--dy=%d", dy)}
	env, err := d.run(ctx, args, "")
	if err != nil {
		return computer.CallResponse{}, err
	}
	return computer.CallResponse{Result: env.Data}, nil
}

func (d *agentDesktopDriver) callPressKey(ctx context.Context, req computer.CallRequest) (computer.CallResponse, error) {
	key := argStr(req.Args, "key")
	if key == "" {
		return computer.CallResponse{}, computer.Refuse(computer.CodeBadRequest, "key is required")
	}
	var mods []string
	if raw, ok := req.Args["modifiers"]; ok {
		_ = json.Unmarshal(raw, &mods)
	}
	combo := normalizeKeyCombo(append(mods, key))
	return d.sendPressCombo(ctx, req, combo)
}

func (d *agentDesktopDriver) callHotkey(ctx context.Context, req computer.CallRequest) (computer.CallResponse, error) {
	var keys []string
	if raw, ok := req.Args["keys"]; ok {
		_ = json.Unmarshal(raw, &keys)
	}
	if len(keys) == 0 {
		return computer.CallResponse{}, computer.Refuse(computer.CodeBadRequest, "keys are required")
	}
	return d.sendPressCombo(ctx, req, normalizeKeyCombo(keys))
}

func (d *agentDesktopDriver) sendPressCombo(ctx context.Context, req computer.CallRequest, combo string) (computer.CallResponse, error) {
	winID := argStr(req.Args, "window_id")
	headed := isForeground(req.Args) || argStr(req.Args, "scope") == "desktop"
	if headed && winID != "" {
		if err := d.focusWindow(ctx, winID); err != nil {
			return computer.CallResponse{}, err
		}
	}
	args := []string{"press"}
	if winID != "" {
		args = append(args, "--window-id", winID)
	}
	if headed {
		args = append(args, "--headed")
	}
	args = append(args, combo)
	env, err := d.run(ctx, args, "")
	if err != nil {
		return computer.CallResponse{}, err
	}
	return computer.CallResponse{Result: env.Data}, nil
}

func (d *agentDesktopDriver) callDrag(ctx context.Context, req computer.CallRequest) (computer.CallResponse, error) {
	if !isForeground(req.Args) && argStr(req.Args, "scope") != "desktop" {
		return computer.CallResponse{}, computer.Refuse(computer.CodeForegroundNotAllowed, "drag with agent-desktop requires Allow foreground actions")
	}
	fx, fy, targetWinID, ok1 := d.resolveAbsPoint(req.Args, "from_x", "from_y")
	tx, ty, targetWinID2, ok2 := d.resolveAbsPoint(req.Args, "to_x", "to_y")
	if !ok1 || !ok2 {
		return computer.CallResponse{}, computer.Refuse(computer.CodeBadRequest, "drag requires from_x, from_y, to_x and to_y")
	}
	if err := d.focusWindow(ctx, firstNonEmpty(targetWinID, targetWinID2)); err != nil {
		return computer.CallResponse{}, err
	}
	args := []string{"drag", "--headed",
		fmt.Sprintf("--from-xy=%d,%d", fx, fy),
		fmt.Sprintf("--to-xy=%d,%d", tx, ty)}
	env, err := d.run(ctx, args, "")
	if err != nil {
		return computer.CallResponse{}, err
	}
	return computer.CallResponse{Result: env.Data}, nil
}

func (d *agentDesktopDriver) resolveAbsPoint(args map[string]json.RawMessage, kx, ky string) (int, int, string, bool) {
	rx, okX := args[kx]
	ry, okY := args[ky]
	if !okX || !okY {
		return 0, 0, "", false
	}
	var x, y float64
	if json.Unmarshal(rx, &x) != nil || json.Unmarshal(ry, &y) != nil {
		return 0, 0, "", false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if capID := argStr(args, "capture_id"); capID != "" {
		if meta, ok := d.captureToMeta[capID]; ok {
			if meta.snapW > 0 && meta.snapH > 0 && meta.bounds.Width > 0 && meta.bounds.Height > 0 {
				ax := meta.bounds.X + x*meta.bounds.Width/float64(meta.snapW)
				ay := meta.bounds.Y + y*meta.bounds.Height/float64(meta.snapH)
				return int(math.Round(ax)), int(math.Round(ay)), meta.winID, true
			}
			return int(math.Round(meta.bounds.X + x)), int(math.Round(meta.bounds.Y + y)), meta.winID, true
		}
	}
	if winID := argStr(args, "window_id"); winID != "" {
		if b, ok := d.winToBounds[winID]; ok {
			return int(math.Round(b.X + x)), int(math.Round(b.Y + y)), winID, true
		}
		return int(math.Round(x)), int(math.Round(y)), winID, true
	}
	if argStr(args, "scope") == "desktop" && d.lastDesktopW > 0 && d.lastSnapW > 0 && d.lastDesktopH > 0 && d.lastSnapH > 0 {
		sx := x * d.lastDesktopW / float64(d.lastSnapW)
		sy := y * d.lastDesktopH / float64(d.lastSnapH)
		return int(math.Round(sx)), int(math.Round(sy)), "", true
	}
	return int(math.Round(x)), int(math.Round(y)), "", true
}

func normalizeKeyCombo(keys []string) string {
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "command", "meta", "super":
			parts = append(parts, "cmd")
		case "control":
			parts = append(parts, "ctrl")
		case "option":
			parts = append(parts, "alt")
		case "enter":
			parts = append(parts, "return")
		case "delete":
			parts = append(parts, "backspace")
		default:
			parts = append(parts, strings.ToLower(strings.TrimSpace(k)))
		}
	}
	return strings.Join(parts, "+")
}

func argStr(args map[string]json.RawMessage, key string) string {
	raw, ok := args[key]
	if !ok {
		return ""
	}
	var s string
	_ = json.Unmarshal(raw, &s)
	return s
}

func argInt(args map[string]json.RawMessage, key string) int {
	raw, ok := args[key]
	if !ok {
		return 0
	}
	var n int
	_ = json.Unmarshal(raw, &n)
	return n
}

func argBool(args map[string]json.RawMessage, key string) (bool, bool) {
	raw, ok := args[key]
	if !ok {
		return false, false
	}
	var b bool
	if json.Unmarshal(raw, &b) != nil {
		return false, false
	}
	return b, true
}

func isForeground(args map[string]json.RawMessage) bool {
	return argStr(args, "delivery_mode") == "foreground"
}

// switchingDriver routes calls to whichever engine is active in settings
// (agent_desktop by default, or cua_driver) without restarting the daemon.
type switchingDriver struct {
	mu      sync.RWMutex
	kind    computer.DriverKind
	engines map[computer.DriverKind]computer.Driver
}

func newSwitchingDriver(ad, cua computer.Driver) *switchingDriver {
	return &switchingDriver{
		kind: computer.DriverAgentDesktop,
		engines: map[computer.DriverKind]computer.Driver{
			computer.DriverAgentDesktop: ad,
			computer.DriverCua:          cua,
		},
	}
}

func (s *switchingDriver) SetKind(kind computer.DriverKind) {
	s.mu.Lock()
	s.kind = kind.Effective()
	s.mu.Unlock()
}

func (s *switchingDriver) active() computer.Driver {
	s.mu.RLock()
	k := s.kind.Effective()
	d := s.engines[k]
	s.mu.RUnlock()
	if d == nil {
		return s.engines[computer.DriverAgentDesktop]
	}
	return d
}

func (s *switchingDriver) ListTools(ctx context.Context) ([]string, error) {
	return s.active().ListTools(ctx)
}

func (s *switchingDriver) Call(ctx context.Context, req computer.CallRequest) (computer.CallResponse, error) {
	return s.active().Call(ctx, req)
}

func (s *switchingDriver) Status(ctx context.Context) computer.DriverStatus {
	return s.active().Status(ctx)
}

func (s *switchingDriver) QuarantineKill(ctx context.Context) error {
	return s.active().QuarantineKill(ctx)
}

func (s *switchingDriver) Close() error {
	var first error
	for _, d := range s.engines {
		if d == nil {
			continue
		}
		if err := d.Close(); err != nil && first == nil {
			first = err
		}
	}
	return first
}
