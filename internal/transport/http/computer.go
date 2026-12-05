package http

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/app/computerbridge"
	"github.com/sainteye/clawdline/internal/domain/computer"
)

// computerState is the Server's computer-control bridge, built on first use,
// and the seams tests and the Bot Host replace.
type computerState struct {
	mu      sync.Mutex
	bridge  *computerbridge.Bridge
	botLive func(computer.Actor) bool
	// driver, platform, install and permission replace the cua-driver
	// adapter and its setup calls; nil uses the real ones.
	driver       computer.Driver
	platform     func() (json.RawMessage, bool)
	screenLocked func() bool
	install      func(ctx context.Context, stateDir string, kind computer.DriverKind) error
	permission   func(ctx context.Context, p string) error
	// skipApproval lets a test fixture run agent calls without the
	// person's pre-run approval; a real daemon never sets it.
	skipApproval bool
}

// ComputerHooks connect the computer routes to the platform driver; the
// command wires them, because a transport package may not import an adapter.
// A nil hook makes its route refuse computer_driver_missing.
type ComputerHooks struct {
	NewDriver         func(stateDir string) computer.Driver
	Platform          func() (status json.RawMessage, backgroundPixelVerified bool)
	ScreenLocked      func() bool
	Install           func(ctx context.Context, stateDir string, kind computer.DriverKind) error
	RequestPermission func(ctx context.Context, permission string) error
}

var (
	computerHooksMu sync.Mutex
	computerHooks   ComputerHooks
)

// SetComputerHooks installs the platform driver hooks for every Server.
func SetComputerHooks(h ComputerHooks) {
	computerHooksMu.Lock()
	computerHooks = h
	computerHooksMu.Unlock()
}

func currentComputerHooks() ComputerHooks {
	computerHooksMu.Lock()
	defer computerHooksMu.Unlock()
	return computerHooks
}

var errComputerUnwired = computer.Refuse(computer.CodeDriverMissing, "this daemon has no computer driver")

// missingDriver answers every call computer_driver_missing.
type missingDriver struct{}

func (missingDriver) ListTools(context.Context) ([]string, error) { return nil, errComputerUnwired }
func (missingDriver) Call(context.Context, computer.CallRequest) (computer.CallResponse, error) {
	return computer.CallResponse{}, errComputerUnwired
}
func (missingDriver) Close() error                         { return nil }
func (missingDriver) QuarantineKill(context.Context) error { return nil }
func (missingDriver) Status(context.Context) computer.DriverStatus {
	return computer.DriverStatus{State: computer.DriverMissing}
}

// computerInstallTimeout bounds one driver install.
const computerInstallTimeout = 3 * time.Minute

// computerPlatform is the desktop's own report and whether a coordinate
// action is proven to reach only its window; unknown is unsupported.
func (s *Server) computerPlatform() (json.RawMessage, bool) {
	s.computerCtl.mu.Lock()
	f := s.computerCtl.platform
	s.computerCtl.mu.Unlock()
	if f == nil {
		f = currentComputerHooks().Platform
	}
	if f == nil {
		return json.RawMessage(`{"supported":false,"reason_code":"computer_driver_missing"}`), false
	}
	return f()
}

// computer is the one computer-control bridge on this daemon. The Bot Host
// calls it directly; there is no Bot HTTP execution route.
func (s *Server) computer() *computerbridge.Bridge {
	s.computerCtl.mu.Lock()
	defer s.computerCtl.mu.Unlock()
	if s.computerCtl.bridge != nil {
		return s.computerCtl.bridge
	}
	dir := s.cfg.Dir
	hooks := currentComputerHooks()
	driver := s.computerCtl.driver
	if driver == nil {
		driver = missingDriver{}
		if hooks.NewDriver != nil {
			driver = hooks.NewDriver(dir)
		}
		s.computerCtl.driver = driver
	}
	platform := hooks.Platform
	if s.computerCtl.platform != nil {
		platform = s.computerCtl.platform
	}
	background := false
	if platform != nil {
		_, background = platform()
	}
	var stateDir string
	if dir != "" {
		stateDir = filepath.Join(dir, "computer")
	}
	screenLocked := hooks.ScreenLocked
	if s.computerCtl.screenLocked != nil {
		screenLocked = s.computerCtl.screenLocked
	}
	s.computerCtl.bridge = computerbridge.New(computerbridge.Options{
		StateDir: stateDir, Driver: driver, Liveness: computerLiveness{s},
		Secret:          computer.FailClosedSecretVerifier{},
		BotPolicy:       s.computerBotPolicy,
		Platform:        computerbridge.Platform{BackgroundPixelVerified: background},
		RequireApproval: !s.computerCtl.skipApproval,
		ScreenLocked:    screenLocked,
	})
	return s.computerCtl.bridge
}

// CloseComputer stops the driver process, if one was started.
func (s *Server) CloseComputer() error {
	s.computerCtl.mu.Lock()
	b, d := s.computerCtl.bridge, s.computerCtl.driver
	s.computerCtl.mu.Unlock()
	if b == nil || d == nil {
		return nil
	}
	return d.Close()
}

func (s *Server) computerRoutes() []route {
	return []route{
		{Route{"*", "/v1/computer/status"}, s.computerStatusRoute, policyMachine},
		{Route{"*", "/v1/computer/commands"}, s.computerCommandRoute, policyMachine},
		{Route{"*", "/v1/computer/preflight-secret"}, s.computerPreflightRoute, policyMachine},
		{Route{"*", "/v1/computer/release"}, s.computerReleaseRoute, policyMachine},
		{Route{"*", "/v1/computer/stop"}, s.computerStopRoute, policyMachine},
		{Route{"*", "/v1/computer/approval"}, s.computerApprovalRoute, policyMachine},
		{Route{"*", "/v1/computer/preview"}, s.computerPreviewRoute, policyMachine},
		{Route{"*", "/v1/computer/resume"}, s.computerResumeRoute, policyMachine},
		{Route{"*", "/v1/computer/control"}, s.computerControlRoute, policyMachine},
		{Route{"*", "/v1/computer/settings"}, s.computerSettingsRoute, policyMachine},
		{Route{"*", "/v1/computer/audit"}, s.computerAuditRoute, policyMachine},
		{Route{"*", "/v1/computer/person/snapshot"}, s.computerPersonSnapshotRoute, policyMachine},
		{Route{"*", "/v1/computer/person/input"}, s.computerPersonInputRoute, policyMachine},
		{Route{"*", "/v1/computer/setup/request-permission"}, s.computerPermissionRoute, policyMachine},
		{Route{"*", "/v1/computer/setup/install-driver"}, s.computerInstallRoute, policyMachine},
	}
}

// computerRefusalStatus is the HTTP status of each refusal code.
func computerRefusalStatus(code computer.RefusalCode) int {
	switch code {
	case computer.CodeBadRequest:
		return http.StatusBadRequest
	case computer.CodeDisabled, computer.CodeApprovalDenied, computer.CodeToolNotAllowed, computer.CodeAppNotAllowed,
		computer.CodeForegroundNotAllowed, computer.CodeGrantExpired, computer.CodeLocalActionRequired:
		return http.StatusForbidden
	case computer.CodeStopped, computer.CodePersonControlling, computer.CodeBusy,
		computer.CodeTargetStale, computer.CodeEpochMismatch, computer.CodeDriverQuarantined,
		computer.CodeScreenLocked:
		return http.StatusConflict
	case computer.CodeApprovalTimeout:
		return http.StatusRequestTimeout
	case computer.CodeQueueFull:
		return http.StatusTooManyRequests
	case computer.CodeTargetUnverified, computer.CodeResultTooLarge:
		return http.StatusUnprocessableEntity
	case computer.CodeTimeout:
		return http.StatusGatewayTimeout
	}
	return http.StatusServiceUnavailable
}

func writeComputerError(w http.ResponseWriter, err error) {
	var r *computer.RefusalError
	if !errors.As(err, &r) {
		r = computer.Refuse(computer.CodeDriverUnavailable, "computer control failed")
	}
	markRefusal(w, string(r.Code), "")
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(computerRefusalStatus(r.Code))
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "code": r.Code, "error": r.Message,
		"holder_name": r.HolderName, "retry_after_seconds": r.RetryAfterSeconds, "detail": r.Detail})
}

func readComputerBody(w http.ResponseWriter, r *http.Request, limit int64, into any) bool {
	if r.Method != http.MethodPost {
		writeRawRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST only")
		return false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	if dec.Decode(into) != nil {
		writeComputerError(w, computer.Refuse(computer.CodeBadRequest, "the request is not valid JSON for this route"))
		return false
	}
	return true
}

func onlyGet(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet {
		writeRawRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET only")
		return false
	}
	return true
}

// computerStatusView is GET /v1/computer/status.
type computerStatusView struct {
	OK              bool                   `json:"ok"`
	Platform        json.RawMessage        `json:"platform"`
	Driver          computer.DriverStatus  `json:"driver"`
	Enabled         bool                   `json:"enabled"`
	Stopped         bool                   `json:"stopped"`
	StateError      bool                   `json:"state_error"`
	AppPolicyMode   computer.AppPolicyMode `json:"app_policy_mode"`
	AllowedApps     int                    `json:"allowed_apps"`
	AllowForeground bool                   `json:"allow_foreground"`
	GrantExpiresAt  *time.Time             `json:"grant_expires_at,omitempty"`
	Holder          *computer.Actor        `json:"holder,omitempty"`
	Human           *computer.HumanControl `json:"human,omitempty"`
	Quarantined     bool                   `json:"quarantined"`
	Waiters         int                    `json:"waiters"`
	AuditWriteFail  bool                   `json:"audit_write_failed"`

	PendingApproval *computer.ApprovalRequest `json:"pending_approval,omitempty"`
	ApprovedUntil   *time.Time                `json:"approved_until,omitempty"`
	LastView        *computer.LastViewMeta    `json:"last_view,omitempty"`
}

// The status and the audit take a person who may read, or a Session.
func (s *Server) computerReader(w http.ResponseWriter, r *http.Request) (*computer.Actor, bool) {
	if machineAuthed(r) {
		conv := r.URL.Query().Get("conversation")
		actor, err := s.computerSessionActor(r, conv)
		if err != nil {
			writeComputerError(w, err)
			return nil, false
		}
		return &actor, true
	}
	_, ok := s.requireComputerPerson(w, r, computerRead)
	return nil, ok
}

func (s *Server) computerStatusRoute(w http.ResponseWriter, r *http.Request) {
	if !onlyGet(w, r) {
		return
	}
	if _, ok := s.computerReader(w, r); !ok {
		return
	}
	b := s.computer()
	st := b.Status()
	set := st.Settings
	platform, _ := s.computerPlatform()
	view := computerStatusView{OK: true, Platform: platform, Driver: s.computerDriverStatus(r.Context()),
		Enabled: set.Enabled, Stopped: set.Stopped, StateError: st.StateError, AppPolicyMode: set.AppPolicyMode,
		AllowedApps: len(set.AllowedApps), AllowForeground: set.AllowForeground, GrantExpiresAt: set.GrantExpiresAt,
		Holder: st.Holder, Human: st.Human, Quarantined: st.Quarantined, Waiters: st.Waiters, AuditWriteFail: st.AuditFailed,
		PendingApproval: st.PendingApproval, ApprovedUntil: st.ApprovedUntil, LastView: st.LastView}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, view)
}

func (s *Server) computerDriverStatus(ctx context.Context) computer.DriverStatus {
	s.computerCtl.mu.Lock()
	d := s.computerCtl.driver
	s.computerCtl.mu.Unlock()
	if d != nil {
		return d.Status(ctx)
	}
	return computer.DriverStatus{State: computer.DriverStopped, Detail: "started on first command"}
}

type computerCommandRequest struct {
	Conversation string          `json:"conversation"`
	Tool         string          `json:"tool"`
	Args         json.RawMessage `json:"args"`
}

func (s *Server) computerCommandRoute(w http.ResponseWriter, r *http.Request) {
	var in computerCommandRequest
	if !readComputerBody(w, r, computerbridge.MaxArgBytes+4096, &in) {
		return
	}
	actor, err := s.computerSessionActor(r, in.Conversation)
	if err != nil {
		writeComputerError(w, err)
		return
	}
	res, err := s.computer().Call(r.Context(), actor, in.Tool, in.Args)
	if err != nil {
		writeComputerError(w, err)
		return
	}
	out := map[string]any{"ok": true, "lock_epoch": res.LockEpoch, "result": res.Result}
	if len(res.Image) > 0 {
		out["image_base64"] = base64.StdEncoding.EncodeToString(res.Image)
		out["width"], out["height"] = res.Width, res.Height
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, out)
}

func (s *Server) computerPreflightRoute(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Conversation   string `json:"conversation"`
		AppCanonicalID string `json:"app_canonical_id,omitempty"`
		WindowID       string `json:"window_id,omitempty"`
		ElementToken   string `json:"element_token"`
		SnapshotID     string `json:"snapshot_id,omitempty"`
	}
	if !readComputerBody(w, r, 4096, &in) {
		return
	}
	actor, err := s.computerSessionActor(r, in.Conversation)
	if err != nil {
		writeComputerError(w, err)
		return
	}
	if err := s.computer().PreflightSecretInput(r.Context(), actor, computerbridge.SecretInput{ElementToken: in.ElementToken}); err != nil {
		writeComputerError(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) computerReleaseRoute(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Conversation string `json:"conversation"`
		LockEpoch    uint64 `json:"lock_epoch"`
	}
	if !readComputerBody(w, r, 1024, &in) {
		return
	}
	actor, err := s.computerSessionActor(r, in.Conversation)
	if err != nil {
		writeComputerError(w, err)
		return
	}
	if err := s.computer().Release(actor, in.LockEpoch); err != nil {
		writeComputerError(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

// computerStopRoute is the emergency stop: a person who may operate, or a
// live Session, may stop; nobody but the person resumes.
func (s *Server) computerStopRoute(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Conversation string `json:"conversation,omitempty"`
	}
	if !readComputerBody(w, r, 1024, &in) {
		return
	}
	var by *computer.Actor
	if machineAuthed(r) {
		actor, err := s.computerSessionActor(r, in.Conversation)
		if err != nil {
			writeComputerError(w, err)
			return
		}
		by = &actor
	} else if _, ok := s.requireComputerPerson(w, r, computerOperate); !ok {
		return
	}
	if err := s.computer().StopBy(by); err != nil {
		writeComputerError(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "stopped": true})
}

func (s *Server) computerResumeRoute(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ClearQuarantine bool `json:"clear_quarantine,omitempty"`
	}
	if !readComputerBody(w, r, 1024, &in) {
		return
	}
	if _, ok := s.requireComputerPerson(w, r, computerOperate); !ok {
		return
	}
	b := s.computer()
	if in.ClearQuarantine {
		if err := b.ClearQuarantine(r.Context()); err != nil {
			writeComputerError(w, err)
			return
		}
	}
	if err := b.Resume(); err != nil {
		writeComputerError(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "stopped": false})
}

func (s *Server) computerControlRoute(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Action       string `json:"action"`
		PanelID      string `json:"panel_id"`
		ControlEpoch uint64 `json:"control_epoch,omitempty"`
	}
	if !readComputerBody(w, r, 1024, &in) {
		return
	}
	p, ok := s.requireComputerPerson(w, r, computerOperate)
	if !ok {
		return
	}
	b := s.computer()
	var h computer.HumanControl
	var err error
	switch in.Action {
	case "takeover":
		h, err = b.TakeOver(p.device, in.PanelID)
	case "handback":
		err = b.HandBack(p.device, in.PanelID, in.ControlEpoch)
	case "renew":
		h, err = b.RenewHumanLease(p.device, in.PanelID, in.ControlEpoch)
	default:
		err = computer.Refuse(computer.CodeBadRequest, "action must be takeover, handback or renew")
	}
	if err != nil {
		writeComputerError(w, err)
		return
	}
	out := map[string]any{"ok": true, "action": in.Action}
	if in.Action != "handback" {
		out["control"] = h
	}
	writeJSON(w, out)
}

// computerSettingsUpdate is POST /v1/computer/settings. Absent fields keep
// their value; a grant is set by duration or instant, or cleared.
type computerSettingsUpdate struct {
	Enabled              *bool                   `json:"enabled,omitempty"`
	Driver               *computer.DriverKind    `json:"driver,omitempty"`
	AppPolicyMode        *computer.AppPolicyMode `json:"app_policy_mode,omitempty"`
	AllowedApps          *[]string               `json:"allowed_apps,omitempty"`
	AllowForeground      *bool                   `json:"allow_foreground,omitempty"`
	GrantDurationMinutes *int                    `json:"grant_duration_minutes,omitempty"`
	GrantExpiresAt       *time.Time              `json:"grant_expires_at,omitempty"`
	ClearGrant           bool                    `json:"clear_grant,omitempty"`
}

// computerMaxGrantMinutes is the longest grant one save may set (a week).
const computerMaxGrantMinutes = 7 * 24 * 60

func (s *Server) computerSettingsRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		if _, ok := s.requireComputerPerson(w, r, computerRead); !ok {
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, map[string]any{"ok": true, "settings": s.computer().Settings()})
		return
	}
	var in computerSettingsUpdate
	if !readComputerBody(w, r, computerbridge.MaxSettingsBytes, &in) {
		return
	}
	if _, ok := s.requireComputerPerson(w, r, computerOperate); !ok {
		return
	}
	b := s.computer()
	set := b.Settings()
	if in.Enabled != nil {
		set.Enabled = *in.Enabled
	}
	if in.Driver != nil {
		set.Driver = *in.Driver
	}
	if in.AppPolicyMode != nil {
		set.AppPolicyMode = *in.AppPolicyMode
	}
	if in.AllowedApps != nil {
		set.AllowedApps = append([]string{}, (*in.AllowedApps)...)
	}
	if in.AllowForeground != nil {
		set.AllowForeground = *in.AllowForeground
	}
	switch {
	case in.ClearGrant:
		set.GrantExpiresAt = nil
	case in.GrantDurationMinutes != nil:
		m := *in.GrantDurationMinutes
		if m <= 0 || m > computerMaxGrantMinutes {
			writeComputerError(w, computer.Refuse(computer.CodeBadRequest, "grant_duration_minutes must be 1 to "+strconv.Itoa(computerMaxGrantMinutes)))
			return
		}
		t := time.Now().Add(time.Duration(m) * time.Minute)
		set.GrantExpiresAt = &t
	case in.GrantExpiresAt != nil:
		t := *in.GrantExpiresAt
		set.GrantExpiresAt = &t
	}
	if err := b.UpdateSettings(set); err != nil {
		writeComputerError(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "settings": b.Settings()})
}

func (s *Server) computerAuditRoute(w http.ResponseWriter, r *http.Request) {
	if !onlyGet(w, r) {
		return
	}
	actor, ok := s.computerReader(w, r)
	if !ok {
		return
	}
	limit := computerbridge.MaxAuditPageRows
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			writeComputerError(w, computer.Refuse(computer.CodeBadRequest, "limit must be a positive number"))
			return
		}
		if n < limit {
			limit = n
		}
	}
	rows := s.computer().Audit(actor, limit)
	if rows == nil {
		rows = []computerbridge.AuditRow{}
	}
	st := s.computer().Status()
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]any{"ok": true, "rows": rows, "limit": limit, "audit_write_failed": st.AuditFailed})
}

func (s *Server) computerPersonSnapshotRoute(w http.ResponseWriter, r *http.Request) {
	var in struct {
		PanelID string `json:"panel_id"`
	}
	if !readComputerBody(w, r, 1024, &in) {
		return
	}
	p, ok := s.requireComputerPerson(w, r, computerOperate)
	if !ok {
		return
	}
	resp, epoch, err := s.computer().PersonSnapshot(r.Context(), p.device, in.PanelID)
	if err != nil {
		writeComputerError(w, err)
		return
	}
	if len(resp.Image) > computerbridge.MaxSnapshotBytes {
		writeComputerError(w, computer.Refuse(computer.CodeResultTooLarge, "the captured picture is too large"))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]any{"ok": true, "image_base64": base64.StdEncoding.EncodeToString(resp.Image),
		"media_type": snapshotMediaType(resp.Image), "width": resp.Width, "height": resp.Height, "snapshot_epoch": epoch})
}

func (s *Server) computerPersonInputRoute(w http.ResponseWriter, r *http.Request) {
	var in struct {
		PanelID       string          `json:"panel_id"`
		ControlEpoch  uint64          `json:"control_epoch"`
		SnapshotEpoch uint64          `json:"snapshot_epoch"`
		Tool          string          `json:"tool"`
		Args          json.RawMessage `json:"args"`
	}
	if !readComputerBody(w, r, computerbridge.MaxArgBytes+4096, &in) {
		return
	}
	p, ok := s.requireComputerPerson(w, r, computerOperate)
	if !ok {
		return
	}
	if err := s.computer().PersonInput(r.Context(), p.device, in.PanelID, in.ControlEpoch, in.SnapshotEpoch, in.Tool, in.Args); err != nil {
		writeComputerError(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

// computerPermissionRoute opens a privacy pane. It only makes sense at the
// machine, so a Cloud caller is told so with a typed refusal.
func (s *Server) computerPermissionRoute(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Permission string `json:"permission"`
	}
	if !readComputerBody(w, r, 1024, &in) {
		return
	}
	p, ok := s.requireComputerPerson(w, r, computerOperate)
	if !ok {
		return
	}
	if p.remote {
		writeComputerError(w, computer.Refuse(computer.CodeLocalActionRequired, "permission prompts open only at this machine"))
		return
	}
	if in.Permission != "accessibility" && in.Permission != "screen_recording" {
		writeComputerError(w, computer.Refuse(computer.CodeBadRequest, "permission must be accessibility or screen_recording"))
		return
	}
	s.computerCtl.mu.Lock()
	ask := s.computerCtl.permission
	s.computerCtl.mu.Unlock()
	if ask == nil {
		ask = currentComputerHooks().RequestPermission
	}
	if ask == nil {
		writeComputerError(w, errComputerUnwired)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if err := ask(ctx, in.Permission); err != nil {
		writeComputerError(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "permission": in.Permission})
}

func (s *Server) computerInstallRoute(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Driver computer.DriverKind `json:"driver,omitempty"`
	}
	if !readComputerBody(w, r, 256, &in) {
		return
	}
	if !in.Driver.Valid() {
		writeComputerError(w, computer.Refuse(computer.CodeBadRequest, "driver must be agent_desktop or cua_driver"))
		return
	}
	if _, ok := s.requireComputerPerson(w, r, computerOperate); !ok {
		return
	}
	kind := in.Driver
	if kind == "" {
		kind = s.computer().Settings().Driver.Effective()
	}
	s.computerCtl.mu.Lock()
	install := s.computerCtl.install
	s.computerCtl.mu.Unlock()
	if install == nil {
		install = currentComputerHooks().Install
	}
	if install == nil {
		writeComputerError(w, errComputerUnwired)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), computerInstallTimeout)
	defer cancel()
	if err := install(ctx, s.cfg.Dir, kind); err != nil {
		r := err
		if computer.CodeOf(r) == "" {
			rr := computer.Refuse(computer.CodeDriverUnavailable, "the driver could not be installed")
			rr.Detail = err.Error()
			r = rr
		}
		writeComputerError(w, r)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "installed": true, "driver": kind})
}

// snapshotMediaType names a captured picture's format: the driver adapter
// re-encodes a large capture as JPEG, so it is not always PNG.
func snapshotMediaType(img []byte) string {
	switch ct := http.DetectContentType(img); ct {
	case "image/png", "image/jpeg":
		return ct
	}
	return "image/png"
}
