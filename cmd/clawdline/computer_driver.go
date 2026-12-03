package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	_ "image/png" // the driver captures PNG
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/sainteye/clawdline/internal/adapters/agentdesktop"
	"github.com/sainteye/clawdline/internal/adapters/cuadriver"
	"github.com/sainteye/clawdline/internal/app/computerbridge"
	"github.com/sainteye/clawdline/internal/domain/computer"
	clawhttp "github.com/sainteye/clawdline/internal/transport/http"
)

// computerShutdownContext closes the driver after canceling Cloud work. The
// signal and HTTP failure paths can both stop the same daemon.
func computerShutdownContext(closeComputer func() error) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.Background())
	var closeOnce sync.Once
	return ctx, func() {
		cancel()
		closeOnce.Do(func() {
			if err := closeComputer(); err != nil {
				log.Print("computer: driver shutdown cleanup did not finish")
			}
		})
	}
}

// cuaDriver is the computer.Driver port over the cua-driver client. It only
// translates: the bridge owns policy, locking and quarantine.
type cuaDriver struct {
	client interface {
		ListTools(ctx context.Context) ([]cuadriver.Tool, error)
		Call(ctx context.Context, sessionID, name string, args json.RawMessage) (cuadriver.ToolResult, error)
		QuarantineKill(ctx context.Context) error
		// Installed reports the pinned executable is present, without
		// starting the driver.
		Installed() bool
	}

	// The client reports no process generation of its own, so the adapter
	// counts one: every successful kill starts a new generation, and the
	// driver is "running" once a call reached it after that.
	mu      sync.Mutex
	gen     uint64
	running bool
	cache   driverWireCache
}

func (d *cuaDriver) BackgroundPixelVerified() bool { return true }

func (d *cuaDriver) ListTools(ctx context.Context) ([]string, error) {
	tools, err := d.client.ListTools(ctx)
	if err != nil {
		return nil, driverRefusal(err)
	}
	names := make([]string, 0, len(tools))
	for _, t := range tools {
		names = append(names, t.Name)
	}
	return names, nil
}

func (d *cuaDriver) Call(ctx context.Context, req computer.CallRequest) (computer.CallResponse, error) {
	args, err := d.translateRequest(req)
	if err != nil {
		return computer.CallResponse{}, computer.Refuse(computer.CodeBadRequest, "the arguments could not be encoded")
	}
	res, err := d.client.Call(ctx, req.Session, req.Tool, args)
	d.mu.Lock()
	if err == nil || computer.CodeOf(driverRefusal(err)) == "" {
		d.running = true
	}
	d.mu.Unlock()
	if err != nil {
		return computer.CallResponse{}, driverRefusal(err)
	}
	resp, err := normalizeToolResult(res)
	if err != nil {
		return computer.CallResponse{}, err
	}
	if req.Tool == "list_windows" && d.needsAppRefresh(resp.Result) {
		d.refreshApps(ctx, req.Session)
	}
	return d.normalizeResponse(req, resp)
}

// refreshApps reads the running apps once so a window listing can name each
// window's app. It only enriches: when it fails, those windows keep the
// driver's own app name, and an allowlist then leaves them out.
func (d *cuaDriver) refreshApps(ctx context.Context, session string) {
	res, err := d.client.Call(ctx, session, "list_apps", json.RawMessage("{}"))
	if err != nil {
		return
	}
	if apps, err := normalizeToolResult(res); err == nil {
		_, _ = d.normalizeApps(apps)
	}
}

// Close stops the driver process the client started, if any.
func (d *cuaDriver) Close() error { return d.QuarantineKill(context.Background()) }

func (d *cuaDriver) QuarantineKill(ctx context.Context) error {
	err := d.client.QuarantineKill(ctx)
	if err == nil {
		d.mu.Lock()
		d.gen++
		d.running = false
		d.cache.reset()
		d.mu.Unlock()
	}
	return err
}

func (d *cuaDriver) Status(context.Context) computer.DriverStatus {
	d.mu.Lock()
	defer d.mu.Unlock()
	st := computer.DriverStatus{Kind: computer.DriverCua, State: computer.DriverStopped, Generation: d.gen}
	switch {
	case d.running:
		st.State = computer.DriverRunning
	case !d.client.Installed():
		// A machine that never installed the driver offers the install
		// action rather than a restart.
		st.State = computer.DriverMissing
	}
	return st
}

// driverRefusal turns the errors the client knows were not delivered into
// typed refusals, so the bridge does not quarantine the driver for them. Any
// other error is returned as it is: its delivery is unknown.
func driverRefusal(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, cuadriver.ErrDriverMissing):
		return computer.Refuse(computer.CodeDriverMissing, "the computer driver is not installed")
	case errors.Is(err, cuadriver.ErrDriverIntegrityFailed):
		return computer.Refuse(computer.CodeDriverIntegrityFailed, "the installed computer driver failed its integrity check")
	case errors.Is(err, cuadriver.ErrPlatformUnsupported):
		return computer.Refuse(computer.CodePlatformUnsupported, "this desktop cannot be controlled")
	case errors.Is(err, cuadriver.ErrToolNotOffered):
		return computer.Refuse(computer.CodeToolNotAllowed, "the driver does not offer this tool")
	case errors.Is(err, cuadriver.ErrDriverBusy):
		return computer.Refuse(computer.CodeBusy, "the driver is answering another call")
	case errors.Is(err, cuadriver.ErrDriverRefused):
		return computer.Refuse(computer.CodeDriverUnavailable, "the driver refused the call")
	case errors.Is(err, cuadriver.ErrNotDelivered):
		r := computer.Refuse(computer.CodeDriverUnavailable, "the request never reached the driver")
		r.Detail = notDeliveredDetail
		return r
	}
	return err
}

// Refusal details the bridge can read to tell a failure that never reached
// the driver, or one the driver itself reported, from an unknown delivery.
const (
	notDeliveredDetail = "not delivered"
	driverErrorDetail  = "driver reported an error"
	// maxDriverErrorBytes bounds the driver's own error text copied into a
	// refusal message while keeping actionable recovery guidance intact.
	maxDriverErrorBytes = 800
)

type mcpContent struct {
	Type     string `json:"type"`
	Text     string `json:"text"`
	Data     string `json:"data"`
	MimeType string `json:"mimeType"`
}

// normalizeToolResult reads an MCP tool result into the bridge's shape: the
// driver's structuredContent object becomes Result when present, otherwise
// the first text item that is a JSON object does (so listings and window
// states reach the target binder as the wire shapes it reads), and the first
// image becomes Image. Anything else is kept as the content list. A result
// the driver marked isError is a typed refusal: the driver ran and said no.
func normalizeToolResult(res cuadriver.ToolResult) (computer.CallResponse, error) {
	if res.IsError {
		return computer.CallResponse{}, driverErrorRefusal(res.Content)
	}
	var out computer.CallResponse
	if len(res.Structured) > 0 && isJSONObject(string(res.Structured)) {
		out.Result = res.Structured
	}
	texts := []string{}
	for _, raw := range res.Content {
		var c mcpContent
		if json.Unmarshal(raw, &c) != nil {
			continue
		}
		switch c.Type {
		case "image":
			if out.Image != nil || c.Data == "" {
				continue
			}
			// A capture larger than a snapshot may still shrink to one once
			// re-encoded, so only what no driver line could carry is refused
			// before decoding.
			if len(c.Data) > computerbridge.MaxDriverLineBytes {
				return computer.CallResponse{}, computer.Refuse(computer.CodeResultTooLarge, "the captured picture is too large")
			}
			raw, err := base64.StdEncoding.DecodeString(c.Data)
			if err != nil {
				return computer.CallResponse{}, computer.Refuse(computer.CodeTargetUnverified, "the captured picture could not be read")
			}
			img, w, h, err := fitSnapshot(raw)
			if err != nil {
				return computer.CallResponse{}, err
			}
			out.Image, out.Width, out.Height = img, w, h
		case "text":
			if out.Result == nil && isJSONObject(c.Text) {
				out.Result = json.RawMessage(c.Text)
				continue
			}
			texts = append(texts, c.Text)
		}
	}
	if out.Result == nil {
		raw, _ := json.Marshal(map[string]any{"text": texts, "is_error": res.IsError})
		out.Result = raw
	}
	if len(out.Result) > computerbridge.MaxResultBytes {
		return computer.CallResponse{}, computer.Refuse(computer.CodeResultTooLarge, "the driver's answer is too large")
	}
	return out, nil
}

func driverErrorRefusal(content []json.RawMessage) *computer.RefusalError {
	var texts []string
	for _, raw := range content {
		var c mcpContent
		if json.Unmarshal(raw, &c) == nil && c.Type == "text" && strings.TrimSpace(c.Text) != "" {
			texts = append(texts, strings.TrimSpace(c.Text))
		}
	}
	msg := strings.Join(texts, " ")
	if msg == "" {
		msg = "the driver reported an error"
	}
	if len(msg) > maxDriverErrorBytes {
		cut := maxDriverErrorBytes
		for cut > 0 && !utf8.RuneStart(msg[cut]) {
			cut--
		}
		msg = msg[:cut] + "…"
	}
	r := computer.Refuse(classifyDriverError(msg), msg)
	r.Detail = driverErrorDetail
	return r
}

// classifyDriverError maps semantic driver refusals to accurate refusal codes
// so callers do not mistake an invalid menu path, stale element or foreground
// requirement for a crashed or unavailable driver.
func classifyDriverError(msg string) computer.RefusalCode {
	switch {
	case strings.Contains(msg, "background_unavailable"):
		return computer.CodeForegroundNotAllowed
	case strings.Contains(msg, "element_outside_target_window"),
		strings.Contains(msg, "element_not_found"),
		strings.Contains(msg, "snapshot_not_found"),
		strings.Contains(msg, "stale_snapshot"):
		return computer.CodeTargetUnverified
	case strings.Contains(msg, "menu_path_unavailable"),
		strings.Contains(msg, "file_name_needs_rename"),
		strings.Contains(msg, "Missing required"),
		strings.Contains(msg, "invalid_arguments"):
		return computer.CodeBadRequest
	default:
		return computer.CodeDriverUnavailable
	}
}

func isJSONObject(s string) bool {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case ' ', '\n', '\t', '\r':
			continue
		case '{':
			return json.Valid([]byte(s))
		}
		return false
	}
	return false
}

// unixSunPathBytes is the operating-system sockaddr_un.sun_path budget that
// every supported Unix accepts (104 bytes on macOS, including its terminator).
const unixSunPathBytes = 95

// driverRuntimeDir keeps the driver's socket under the state directory when
// its path fits a Unix socket address, and otherwise moves it to a short
// per-user directory under the system temporary directory. Windows uses a
// named pipe, so the state directory always serves.
func driverRuntimeDir(stateDir string) string {
	if runtime.GOOS == "windows" || len(filepath.Join(stateDir, "cua", "cua.sock")) <= unixSunPathBytes {
		return ""
	}
	return filepath.Join(os.TempDir(), fmt.Sprintf("clawdline-%d", os.Getuid()))
}

// The daemon's computer routes reach the pinned driver only through these
// hooks: a transport package may not import an adapter.
func init() {
	clawhttp.SetComputerHooks(clawhttp.ComputerHooks{
		NewDriver: func(stateDir string) computer.Driver {
			cua := &cuaDriver{client: cuadriver.New(cuadriver.Options{StateDir: stateDir, RuntimeDir: driverRuntimeDir(stateDir)})}
			ad := newAgentDesktopDriver(stateDir)
			return newSwitchingDriver(ad, cua)
		},
		Platform: func() (json.RawMessage, bool) {
			st := cuadriver.PlatformStatus()
			raw, _ := json.Marshal(st)
			return raw, st.BackgroundPixelVerified
		},
		ScreenLocked: cuadriver.ScreenLocked,
		Install: func(ctx context.Context, stateDir string, kind computer.DriverKind) error {
			if kind.Effective() == computer.DriverCua {
				return driverRefusal(cuadriver.Install(ctx, cuadriver.InstallOptions{StateDir: stateDir}))
			}
			return agentDesktopRefusal(agentdesktop.Install(ctx, agentdesktop.InstallOptions{StateDir: stateDir}))
		},
		RequestPermission: func(ctx context.Context, permission string) error {
			return driverRefusal(cuadriver.RequestPermissions(ctx, cuadriver.Permission(permission)))
		},
	})
}

// snapshotJPEGQualities are tried in order when a capture is too large to
// carry as the driver encoded it.
var snapshotJPEGQualities = []int{80, 65, 50, 35}

// fitSnapshot returns a picture the bridge may carry, with its dimensions.
// A picture already within MaxSnapshotBytes and MaxSnapshotDimension is kept
// byte for byte; a larger one is scaled down to MaxSnapshotDimension and
// re-encoded as JPEG at falling quality. Only a picture that is still too
// large at the lowest quality is refused.
func fitSnapshot(data []byte) ([]byte, int, int, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, 0, 0, computer.Refuse(computer.CodeTargetUnverified, "the captured picture could not be read")
	}
	limit := computerbridge.MaxSnapshotDimension
	if len(data) <= computerbridge.MaxSnapshotBytes && cfg.Width <= limit && cfg.Height <= limit {
		return data, cfg.Width, cfg.Height, nil
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, 0, 0, computer.Refuse(computer.CodeTargetUnverified, "the captured picture could not be read")
	}
	img = scaleDown(img, limit)
	b := img.Bounds()
	var buf bytes.Buffer
	for _, q := range snapshotJPEGQualities {
		buf.Reset()
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: q}); err != nil {
			return nil, 0, 0, computer.Refuse(computer.CodeTargetUnverified, "the captured picture could not be re-encoded")
		}
		if buf.Len() <= computerbridge.MaxSnapshotBytes {
			return append([]byte(nil), buf.Bytes()...), b.Dx(), b.Dy(), nil
		}
	}
	return nil, 0, 0, computer.Refuse(computer.CodeResultTooLarge, "the captured picture is too large")
}

// scaleDown shrinks img, nearest neighbour, so its longest side is at most
// limit pixels. A picture already within limit is returned unchanged.
func scaleDown(img image.Image, limit int) image.Image {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= limit && h <= limit {
		return img
	}
	nw, nh := limit, h*limit/w
	if h > w {
		nw, nh = w*limit/h, limit
	}
	if nw < 1 {
		nw = 1
	}
	if nh < 1 {
		nh = 1
	}
	out := image.NewRGBA(image.Rect(0, 0, nw, nh))
	for y := 0; y < nh; y++ {
		sy := b.Min.Y + y*h/nh
		for x := 0; x < nw; x++ {
			out.Set(x, y, img.At(b.Min.X+x*w/nw, sy))
		}
	}
	return out
}
