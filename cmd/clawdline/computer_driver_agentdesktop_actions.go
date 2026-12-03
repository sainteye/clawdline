package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"runtime"
	"strconv"
	"strings"
	"sync"

	"github.com/sainteye/clawdline/internal/domain/computer"
)

func (d *agentDesktopDriver) callLaunchApp(ctx context.Context, req computer.CallRequest) (computer.CallResponse, error) {
	appID := argStr(req.Args, "app_id")
	if appID == "" {
		return computer.CallResponse{}, computer.Refuse(computer.CodeBadRequest, "app_id is required")
	}
	args := []string{"launch", appID}
	if isForeground(req.Args) || req.Person {
		args = append(args, "--activate", "--headed")
	}
	env, err := d.run(ctx, args, "")
	if err != nil {
		return computer.CallResponse{}, err
	}
	return computer.CallResponse{Result: env.Data}, nil
}

func parseClickModifiers(args map[string]json.RawMessage) ([]string, error) {
	raw, ok := args["modifier"]
	if !ok {
		return nil, nil
	}
	var single string
	if json.Unmarshal(raw, &single) == nil {
		if strings.TrimSpace(single) == "" {
			return nil, nil
		}
		var out []string
		for _, part := range strings.Split(single, "+") {
			norm := normalizeModifier(part)
			if norm == "" {
				return nil, computer.Refuse(computer.CodeBadRequest, fmt.Sprintf("unsupported click modifier %q", part))
			}
			out = append(out, norm)
		}
		return out, nil
	}
	var list []string
	if json.Unmarshal(raw, &list) == nil {
		var out []string
		for _, part := range list {
			norm := normalizeModifier(part)
			if norm == "" {
				return nil, computer.Refuse(computer.CodeBadRequest, fmt.Sprintf("unsupported click modifier %q", part))
			}
			out = append(out, norm)
		}
		return out, nil
	}
	return nil, computer.Refuse(computer.CodeBadRequest, "modifier must be a string or list of modifier names")
}

func normalizeModifier(m string) string {
	switch strings.ToLower(strings.TrimSpace(m)) {
	case "shift":
		return "shift"
	case "cmd", "command", "meta", "super":
		return "meta"
	case "ctrl", "control":
		return "ctrl"
	case "alt", "option":
		return "alt"
	default:
		return ""
	}
}

func (d *agentDesktopDriver) callClick(ctx context.Context, req computer.CallRequest, sub string) (computer.CallResponse, error) {
	headed := isForeground(req.Args) || req.Person
	mods, err := parseClickModifiers(req.Args)
	if err != nil {
		return computer.CallResponse{}, err
	}
	btn := strings.ToLower(strings.TrimSpace(argStr(req.Args, "button")))
	if btn != "" && btn != "left" && btn != "right" && btn != "middle" {
		return computer.CallResponse{}, computer.Refuse(computer.CodeBadRequest, fmt.Sprintf("unsupported click button %q", btn))
	}
	count := argInt(req.Args, "count")
	if _, hasCount := req.Args["count"]; hasCount && count < 1 {
		return computer.CallResponse{}, computer.Refuse(computer.CodeBadRequest, "click count must be at least 1")
	}

	if ref := argStr(req.Args, "element_token"); ref != "" {
		if len(mods) > 0 {
			return computer.CallResponse{}, computer.Refuse(computer.CodeBadRequest, "agent-desktop semantic ref click does not support modifier keys; use foreground coordinates or switch to cua-driver")
		}
		if sub == "click" && btn != "" && btn != "left" {
			if btn == "right" {
				sub = "right-click"
			} else {
				return computer.CallResponse{}, computer.Refuse(computer.CodeBadRequest, "agent-desktop semantic ref click does not support middle button")
			}
		}
		if sub == "click" && count > 1 {
			if count == 2 {
				sub = "double-click"
			} else {
				return computer.CallResponse{}, computer.Refuse(computer.CodeBadRequest, "agent-desktop semantic ref click supports count 1 or 2")
			}
		}
		if sub == "double-click" && !headed {
			return computer.CallResponse{}, computer.Refuse(computer.CodeForegroundNotAllowed, "double-click with agent-desktop requires Allow foreground actions")
		}
		args := []string{sub}
		if req.Session != "" {
			args = append(args, "--session", req.Session)
		}
		if headed {
			args = append(args, "--headed")
		}
		args = append(args, ref)
		env, err := d.runRefActionWithScrollTo(ctx, req.Session, ref, headed, args, "")
		if err != nil {
			return computer.CallResponse{}, err
		}
		return computer.CallResponse{Result: env.Data}, nil
	}

	if !headed {
		return computer.CallResponse{}, computer.Refuse(computer.CodeForegroundNotAllowed, "coordinate click with agent-desktop requires Allow foreground actions")
	}
	x, y, targetWinID, err := d.resolveAbsPoint(req, "x", "y")
	if err != nil {
		return computer.CallResponse{}, err
	}
	if err := d.focusWindow(ctx, targetWinID); err != nil {
		return computer.CallResponse{}, err
	}
	args := []string{"mouse-click", "--headed", fmt.Sprintf("--xy=%d,%d", x, y)}
	effectiveBtn := btn
	if effectiveBtn == "" && sub == "right-click" {
		effectiveBtn = "right"
	}
	if effectiveBtn != "" && effectiveBtn != "left" {
		args = append(args, "--button", effectiveBtn)
	}
	effectiveCount := count
	if effectiveCount == 0 && sub == "double-click" {
		effectiveCount = 2
	}
	if effectiveCount > 1 {
		args = append(args, "--count", strconv.Itoa(effectiveCount))
	}
	for _, m := range mods {
		args = append(args, "--modifiers", m)
	}
	env, err := d.run(ctx, args, "")
	if err != nil {
		return computer.CallResponse{}, err
	}
	return computer.CallResponse{Result: env.Data}, nil
}

func findFocusedTextRef(node adTreeNode) string {
	var fallback string
	var walk func(n adTreeNode) string
	walk = func(n adTreeNode) string {
		if n.RefID != "" {
			focused := false
			for _, st := range n.States {
				if strings.EqualFold(st, "focused") {
					focused = true
					break
				}
			}
			if focused {
				role := strings.ToLower(n.Role)
				if strings.Contains(role, "text") || strings.Contains(role, "combo") || strings.Contains(role, "search") || strings.Contains(role, "edit") {
					return n.RefID
				}
				if fallback == "" {
					fallback = n.RefID
				}
			}
		}
		for _, ch := range n.Children {
			if found := walk(ch); found != "" {
				return found
			}
		}
		return ""
	}
	if found := walk(node); found != "" {
		return found
	}
	return fallback
}

func (d *agentDesktopDriver) callTypeText(ctx context.Context, req computer.CallRequest) (computer.CallResponse, error) {
	text := argStr(req.Args, "text")
	if text == "" {
		return computer.CallResponse{}, computer.Refuse(computer.CodeBadRequest, "text is required")
	}
	headed := isForeground(req.Args) || req.Person
	if ref := argStr(req.Args, "element_token"); ref != "" {
		args := []string{"type", "--stdin"}
		if req.Session != "" {
			args = append(args, "--session", req.Session)
		}
		if headed {
			args = append(args, "--headed")
		}
		args = append(args, ref)
		env, err := d.runRefActionWithScrollTo(ctx, req.Session, ref, headed, args, text)
		if err != nil {
			return computer.CallResponse{}, err
		}
		return computer.CallResponse{Result: env.Data}, nil
	}
	if !req.Person {
		return computer.CallResponse{}, computer.Refuse(computer.CodeBadRequest, "agent-desktop type requires --element TOKEN; click a field or pass its element_token")
	}
	// Person live takeover types into whatever control currently has OS focus.
	// Prefer focused accessibility typing (never touches clipboard); fall back
	// to clipboard paste + immediate clear for non-AX surfaces (e.g., terminals).
	snapArgs := []string{"snapshot", "--surface", "focused", "-i", "--compact"}
	if req.Session != "" {
		snapArgs = append(snapArgs, "--session", req.Session)
	}
	if senv, serr := d.run(ctx, snapArgs, ""); serr == nil {
		var snap struct {
			Tree adTreeNode `json:"tree"`
		}
		if json.Unmarshal(senv.Data, &snap) == nil {
			if focusedRef := findFocusedTextRef(snap.Tree); focusedRef != "" {
				typeArgs := []string{"type", "--headed", "--stdin"}
				if req.Session != "" {
					typeArgs = append(typeArgs, "--session", req.Session)
				}
				typeArgs = append(typeArgs, focusedRef)
				if env, err := d.run(ctx, typeArgs, text); err == nil {
					return computer.CallResponse{Result: env.Data}, nil
				} else if computer.CodeOf(err) == "" {
					// Unknown delivery must propagate for quarantine.
					return computer.CallResponse{}, err
				}
			}
		}
	}
	if _, err := d.run(ctx, []string{"clipboard-set", "--stdin"}, text); err != nil {
		return computer.CallResponse{}, err
	}
	pasteCombo := "ctrl+v"
	if runtime.GOOS == "darwin" {
		pasteCombo = "cmd+v"
	}
	env, err := d.run(ctx, []string{"press", "--headed", pasteCombo}, "")
	_, _ = d.client.Run(ctx, []string{"clipboard-clear"}, "")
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
	headed := isForeground(req.Args) || req.Person
	args := []string{"set-value", "--stdin"}
	if req.Session != "" {
		args = append(args, "--session", req.Session)
	}
	if headed {
		args = append(args, "--headed")
	}
	args = append(args, ref)
	env, err := d.runRefActionWithScrollTo(ctx, req.Session, ref, headed, args, val)
	if err != nil {
		return computer.CallResponse{}, err
	}
	return computer.CallResponse{Result: env.Data}, nil
}

func (d *agentDesktopDriver) callScroll(ctx context.Context, req computer.CallRequest) (computer.CallResponse, error) {
	dir := strings.ToLower(strings.TrimSpace(argStr(req.Args, "direction")))
	if dir == "" {
		dir = "down"
	}
	if dir != "up" && dir != "down" && dir != "left" && dir != "right" {
		return computer.CallResponse{}, computer.Refuse(computer.CodeBadRequest, fmt.Sprintf("unsupported scroll direction %q", dir))
	}
	amount := argInt(req.Args, "amount")
	if amount == 0 {
		amount = argInt(req.Args, "by")
	}
	if amount < 0 {
		return computer.CallResponse{}, computer.Refuse(computer.CodeBadRequest, "scroll amount must be positive")
	}
	if amount == 0 {
		amount = 3
	}
	headed := isForeground(req.Args) || req.Person
	if ref := argStr(req.Args, "element_token"); ref != "" {
		args := []string{"scroll", "--direction", dir, "--amount", strconv.Itoa(amount)}
		if req.Session != "" {
			args = append(args, "--session", req.Session)
		}
		if headed {
			args = append(args, "--headed")
		}
		args = append(args, ref)
		env, err := d.run(ctx, args, "")
		if err != nil {
			return computer.CallResponse{}, err
		}
		return computer.CallResponse{Result: env.Data}, nil
	}
	if !headed {
		return computer.CallResponse{}, computer.Refuse(computer.CodeForegroundNotAllowed, "coordinate scroll with agent-desktop requires Allow foreground actions")
	}
	x, y, targetWinID, err := d.resolveAbsPoint(req, "x", "y")
	if err != nil {
		return computer.CallResponse{}, err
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
	elemTok := argStr(req.Args, "element_token")
	winID := firstNonEmpty(argStr(req.Args, "window_id"), req.WindowID, d.winForElementToken(elemTok))
	scope := argStr(req.Args, "scope")
	if elemTok != "" && winID == "" {
		return computer.CallResponse{}, computer.Refuse(computer.CodeTargetUnverified, "element_token could not be bound to a window for key input")
	}
	if winID == "" && scope != "desktop" && !req.Person {
		return computer.CallResponse{}, computer.Refuse(computer.CodeTargetUnverified, "key input requires a verified window or desktop scope")
	}
	headed := isForeground(req.Args) || req.Person
	if scope == "desktop" && !headed {
		return computer.CallResponse{}, computer.Refuse(computer.CodeForegroundNotAllowed, "desktop key input with agent-desktop requires Allow foreground actions")
	}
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
	if strings.HasPrefix(combo, "-") {
		args = append(args, "--", combo)
	} else {
		args = append(args, combo)
	}
	env, err := d.run(ctx, args, "")
	if err != nil {
		return computer.CallResponse{}, err
	}
	return computer.CallResponse{Result: env.Data}, nil
}

func (d *agentDesktopDriver) callDrag(ctx context.Context, req computer.CallRequest) (computer.CallResponse, error) {
	headed := isForeground(req.Args) || req.Person
	if !headed {
		return computer.CallResponse{}, computer.Refuse(computer.CodeForegroundNotAllowed, "drag with agent-desktop requires Allow foreground actions")
	}
	fx, fy, targetWinID, err := d.resolveAbsPoint(req, "from_x", "from_y")
	if err != nil {
		return computer.CallResponse{}, err
	}
	tx, ty, targetWinID2, err := d.resolveAbsPoint(req, "to_x", "to_y")
	if err != nil {
		return computer.CallResponse{}, err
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

func (d *agentDesktopDriver) resolveAbsPoint(req computer.CallRequest, kx, ky string) (int, int, string, error) {
	args := req.Args
	rx, okX := args[kx]
	ry, okY := args[ky]
	if !okX || !okY {
		return 0, 0, "", computer.Refuse(computer.CodeBadRequest, fmt.Sprintf("%s and %s are required", kx, ky))
	}
	var x, y float64
	if json.Unmarshal(rx, &x) != nil || json.Unmarshal(ry, &y) != nil || math.IsNaN(x) || math.IsNaN(y) || math.IsInf(x, 0) || math.IsInf(y, 0) {
		return 0, 0, "", computer.Refuse(computer.CodeBadRequest, "coordinates must be finite numbers")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if capID := argStr(args, "capture_id"); capID != "" {
		meta, ok := d.captureToMeta[capID]
		if !ok || (req.LockEpoch > 0 && meta.lockEpoch > 0 && meta.lockEpoch != req.LockEpoch) {
			return 0, 0, "", computer.Refuse(computer.CodeTargetStale, "this capture is stale or expired; look at the window again")
		}
		if meta.snapW <= 0 || meta.snapH <= 0 || meta.bounds.Width <= 0 || meta.bounds.Height <= 0 {
			return 0, 0, "", computer.Refuse(computer.CodeTargetUnverified, "capture geometry is unavailable")
		}
		if x < 0 || y < 0 || x > float64(meta.snapW) || y > float64(meta.snapH) {
			return 0, 0, "", computer.Refuse(computer.CodeBadRequest, "coordinates are outside the captured image")
		}
		ax := meta.bounds.X + x*meta.bounds.Width/float64(meta.snapW)
		ay := meta.bounds.Y + y*meta.bounds.Height/float64(meta.snapH)
		if !meta.isDesktop {
			if ax < meta.bounds.X || ax > meta.bounds.X+meta.bounds.Width || ay < meta.bounds.Y || ay > meta.bounds.Y+meta.bounds.Height {
				return 0, 0, "", computer.Refuse(computer.CodeBadRequest, "coordinates fall outside the target window")
			}
		}
		return int(math.Round(ax)), int(math.Round(ay)), meta.winID, nil
	}
	if winID := firstNonEmpty(argStr(args, "window_id"), req.WindowID); winID != "" {
		b, ok := d.winToBounds[winID]
		if !ok || b.Width <= 0 || b.Height <= 0 {
			return 0, 0, "", computer.Refuse(computer.CodeTargetUnverified, "window geometry is unavailable; list windows or inspect the window first")
		}
		if x < 0 || y < 0 || x > b.Width || y > b.Height {
			return 0, 0, "", computer.Refuse(computer.CodeBadRequest, "coordinates are outside the target window")
		}
		return int(math.Round(b.X + x)), int(math.Round(b.Y + y)), winID, nil
	}
	if argStr(args, "scope") == "desktop" {
		if d.lastDesktopW > 0 && d.lastSnapW > 0 && d.lastDesktopH > 0 && d.lastSnapH > 0 {
			if x < 0 || y < 0 || x > float64(d.lastSnapW) || y > float64(d.lastSnapH) {
				return 0, 0, "", computer.Refuse(computer.CodeBadRequest, "coordinates are outside the desktop snapshot")
			}
			sx := x * d.lastDesktopW / float64(d.lastSnapW)
			sy := y * d.lastDesktopH / float64(d.lastSnapH)
			return int(math.Round(sx)), int(math.Round(sy)), "", nil
		}
		if !req.Person {
			return 0, 0, "", computer.Refuse(computer.CodeTargetUnverified, "desktop geometry is unavailable; capture desktop-state first")
		}
		return int(math.Round(x)), int(math.Round(y)), "", nil
	}
	return 0, 0, "", computer.Refuse(computer.CodeTargetUnverified, "pointer actions require a verified capture_id, window_id or desktop scope")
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

// switchingDriver routes computer.Driver calls to whichever engine the
// machine's current Settings.Driver selects (defaulting to agent_desktop).
type switchingDriver struct {
	mu   sync.RWMutex
	kind computer.DriverKind
	gen  uint64
	ad   *agentDesktopDriver
	cua  *cuaDriver
}

func newSwitchingDriver(ad *agentDesktopDriver, cua *cuaDriver) *switchingDriver {
	return &switchingDriver{
		kind: computer.DriverAgentDesktop,
		ad:   ad,
		cua:  cua,
	}
}

func (s *switchingDriver) SetKind(k computer.DriverKind) {
	eff := k.Effective()
	s.mu.Lock()
	changed := s.kind != eff
	s.kind = eff
	s.mu.Unlock()
	if changed {
		if s.ad != nil {
			s.ad.resetCaches()
		}
		if s.cua != nil {
			s.cua.mu.Lock()
			s.cua.cache.reset()
			s.cua.mu.Unlock()
		}
	}
}

func (s *switchingDriver) active() computer.Driver {
	s.mu.RLock()
	k := s.kind
	s.mu.RUnlock()
	if k == computer.DriverCua {
		return s.cua
	}
	return s.ad
}

func (s *switchingDriver) BackgroundPixelVerified() bool {
	if rep, ok := s.active().(interface{ BackgroundPixelVerified() bool }); ok {
		return rep.BackgroundPixelVerified()
	}
	return true
}

func (s *switchingDriver) ListTools(ctx context.Context) ([]string, error) {
	return s.active().ListTools(ctx)
}

func (s *switchingDriver) Call(ctx context.Context, req computer.CallRequest) (computer.CallResponse, error) {
	return s.active().Call(ctx, req)
}

func (s *switchingDriver) Close() error {
	var errAD, errCua error
	if s.ad != nil {
		errAD = s.ad.Close()
	}
	if s.cua != nil {
		errCua = s.cua.Close()
	}
	if errAD != nil {
		return errAD
	}
	return errCua
}

// QuarantineKill stops both underlying engines and advances the shared
// monotonic generation so switching drivers never leaves a runaway process or
// clears quarantine against the wrong engine.
func (s *switchingDriver) QuarantineKill(ctx context.Context) error {
	var errs []error
	if s.ad != nil {
		if err := s.ad.QuarantineKill(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if s.cua != nil {
		if err := s.cua.QuarantineKill(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	s.mu.Lock()
	s.gen++
	s.mu.Unlock()
	return nil
}

func (s *switchingDriver) Status(ctx context.Context) computer.DriverStatus {
	st := s.active().Status(ctx)
	s.mu.RLock()
	gen := s.gen
	s.mu.RUnlock()
	if gen > st.Generation {
		st.Generation = gen
	}
	return st
}
