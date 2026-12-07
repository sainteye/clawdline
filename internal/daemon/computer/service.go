package computer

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
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// Hooks connect the computer routes to the platform driver; cmd/clawdline wires
// them at startup. A nil hook makes its route refuse computer_driver_missing.
type Hooks struct {
	NewDriver         func(stateDir string) computer.Driver
	Platform          func() (status json.RawMessage, backgroundPixelVerified bool)
	ScreenLocked      func() bool
	Install           func(ctx context.Context, stateDir string, kind computer.DriverKind) error
	RequestPermission func(ctx context.Context, permission string) error
}

var (
	hooksMu sync.Mutex
	hooks   Hooks
)

// SetHooks installs the platform driver hooks used by Services without explicit overrides.
func SetHooks(h Hooks) {
	hooksMu.Lock()
	hooks = h
	hooksMu.Unlock()
}

// CurrentHooks returns the globally installed platform driver hooks.
func CurrentHooks() Hooks {
	hooksMu.Lock()
	defer hooksMu.Unlock()
	return hooks
}

var errUnwired = computer.Refuse(computer.CodeDriverMissing, "this daemon has no computer driver")

type missingDriver struct{}

func (missingDriver) ListTools(context.Context) ([]string, error) { return nil, errUnwired }
func (missingDriver) Call(context.Context, computer.CallRequest) (computer.CallResponse, error) {
	return computer.CallResponse{}, errUnwired
}
func (missingDriver) Close() error                         { return nil }
func (missingDriver) QuarantineKill(context.Context) error { return nil }
func (missingDriver) Status(context.Context) computer.DriverStatus {
	return computer.DriverStatus{State: computer.DriverMissing}
}

const installTimeout = 3 * time.Minute
const computerMaxGrantMinutes = 7 * 24 * 60

// Options configures a standalone computer control HTTP feature module.
type Options struct {
	StateDir     string
	LiveSession  func(ctx context.Context, conversation string) (session.Session, error)
	AccountID    func() (string, bool)
	BotPolicy    func(actorID string) (computer.BotPolicy, bool)
	Driver       computer.Driver
	Platform     func() (json.RawMessage, bool)
	ScreenLocked func() bool
	Install      func(ctx context.Context, stateDir string, kind computer.DriverKind) error
	Permission   func(ctx context.Context, p string) error
	SkipApproval bool
}

// Service owns the computer-control bridge and its /v1/computer/* HTTP routes,
// without depending on *httptransport.Server.
type Service struct {
	mu           sync.Mutex
	closeOnce    sync.Once
	stateDir     string
	bridge       *computerbridge.Bridge
	liveSession  func(ctx context.Context, conversation string) (session.Session, error)
	accountID    func() (string, bool)
	botPolicy    func(actorID string) (computer.BotPolicy, bool)
	botLive      func(computer.Actor) bool
	driver       computer.Driver
	platform     func() (json.RawMessage, bool)
	screenLocked func() bool
	install      func(ctx context.Context, stateDir string, kind computer.DriverKind) error
	permission   func(ctx context.Context, p string) error
	skipApproval bool
}

// New constructs a computer control feature module.
func New(opts Options) *Service {
	return &Service{
		stateDir:     opts.StateDir,
		liveSession:  opts.LiveSession,
		accountID:    opts.AccountID,
		botPolicy:    opts.BotPolicy,
		driver:       opts.Driver,
		platform:     opts.Platform,
		screenLocked: opts.ScreenLocked,
		install:      opts.Install,
		permission:   opts.Permission,
		skipApproval: opts.SkipApproval,
	}
}

// BindRuntime attaches runtime session, account, and Bot policy resolvers after
// composition-root construction.
func (s *Service) BindRuntime(
	liveSession func(ctx context.Context, conversation string) (session.Session, error),
	accountID func() (string, bool),
	botPolicy func(actorID string) (computer.BotPolicy, bool),
) {
	s.mu.Lock()
	s.liveSession = liveSession
	s.accountID = accountID
	s.botPolicy = botPolicy
	s.mu.Unlock()
}

// SetBotLiveness registers how a Bot actor's turn is judged live.
func (s *Service) SetBotLiveness(check func(computer.Actor) bool) {
	s.mu.Lock()
	s.botLive = check
	s.mu.Unlock()
}

// Driver returns the currently active driver, if initialized.
func (s *Service) Driver() computer.Driver {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.driver
}

func (s *Service) lookupBotPolicy(actorID string) (computer.BotPolicy, bool) {
	s.mu.Lock()
	fn := s.botPolicy
	s.mu.Unlock()
	if fn == nil {
		return computer.BotPolicy{}, false
	}
	return fn(actorID)
}

func (s *Service) platformReport() (json.RawMessage, bool) {
	s.mu.Lock()
	f := s.platform
	s.mu.Unlock()
	if f == nil {
		f = CurrentHooks().Platform
	}
	if f == nil {
		return json.RawMessage(`{"supported":false,"reason_code":"computer_driver_missing"}`), false
	}
	return f()
}

// Bridge returns the lazily constructed computer-control bridge.
func (s *Service) Bridge() *computerbridge.Bridge {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.bridge != nil {
		return s.bridge
	}
	dir := s.stateDir
	h := CurrentHooks()
	driver := s.driver
	if driver == nil {
		driver = missingDriver{}
		if h.NewDriver != nil {
			driver = h.NewDriver(dir)
		}
		s.driver = driver
	}
	platform := h.Platform
	if s.platform != nil {
		platform = s.platform
	}
	background := false
	if platform != nil {
		_, background = platform()
	}
	var stateDir string
	if dir != "" {
		stateDir = filepath.Join(dir, "computer")
	}
	screenLocked := h.ScreenLocked
	if s.screenLocked != nil {
		screenLocked = s.screenLocked
	}
	s.bridge = computerbridge.New(computerbridge.Options{
		StateDir:        stateDir,
		Driver:          driver,
		Liveness:        serviceLiveness{s},
		Secret:          computer.FailClosedSecretVerifier{},
		BotPolicy:       s.lookupBotPolicy,
		Platform:        computerbridge.Platform{BackgroundPixelVerified: background},
		RequireApproval: !s.skipApproval,
		ScreenLocked:    screenLocked,
	})
	return s.bridge
}

// Close stops the driver process, if one was started.
func (s *Service) Close() error {
	var err error
	s.closeOnce.Do(func() {
		s.mu.Lock()
		b, d := s.bridge, s.driver
		s.mu.Unlock()
		if b != nil && d != nil {
			err = d.Close()
		}
	})
	return err
}

// StaticRoutes declares the /v1/computer/* routes for contract generation and verification.
func StaticRoutes() []httptransport.Route {
	var nilSvc *Service
	specs := nilSvc.Routes()
	out := make([]httptransport.Route, 0, len(specs))
	for _, sp := range specs {
		out = append(out, sp.Route)
	}
	return out
}

// Routes returns all /v1/computer/* route specs with their gate policies.
func (s *Service) Routes() []httptransport.RouteSpec {
	return []httptransport.RouteSpec{
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/computer/status"}, Handle: s.statusRoute, Policy: httptransport.PolicyMachine},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/computer/commands"}, Handle: s.commandRoute, Policy: httptransport.PolicyMachine},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/computer/preflight-secret"}, Handle: s.preflightRoute, Policy: httptransport.PolicyMachine},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/computer/release"}, Handle: s.releaseRoute, Policy: httptransport.PolicyMachine},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/computer/stop"}, Handle: s.stopRoute, Policy: httptransport.PolicyMachine},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/computer/approval"}, Handle: s.approvalRoute, Policy: httptransport.PolicyMachine},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/computer/preview"}, Handle: s.previewRoute, Policy: httptransport.PolicyMachine},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/computer/resume"}, Handle: s.resumeRoute, Policy: httptransport.PolicyMachine},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/computer/control"}, Handle: s.controlRoute, Policy: httptransport.PolicyMachine},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/computer/settings"}, Handle: s.settingsRoute, Policy: httptransport.PolicyMachine},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/computer/audit"}, Handle: s.auditRoute, Policy: httptransport.PolicyMachine},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/computer/person/snapshot"}, Handle: s.personSnapshotRoute, Policy: httptransport.PolicyMachine},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/computer/person/input"}, Handle: s.personInputRoute, Policy: httptransport.PolicyMachine},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/computer/setup/request-permission"}, Handle: s.permissionRoute, Policy: httptransport.PolicyMachine},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/computer/setup/install-driver"}, Handle: s.installRoute, Policy: httptransport.PolicyMachine},
	}
}

func refusalStatus(code computer.RefusalCode) int {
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

func writeError(w http.ResponseWriter, err error) {
	var r *computer.RefusalError
	if !errors.As(err, &r) {
		r = computer.Refuse(computer.CodeDriverUnavailable, "computer control failed")
	}
	httptransport.MarkRefusal(w, string(r.Code), "")
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(refusalStatus(r.Code))
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok": false, "code": r.Code, "error": r.Message,
		"holder_name": r.HolderName, "retry_after_seconds": r.RetryAfterSeconds, "detail": r.Detail,
	})
}

func readBody(w http.ResponseWriter, r *http.Request, limit int64, into any) bool {
	if r.Method != http.MethodPost {
		httptransport.WriteRawRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST only")
		return false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	if dec.Decode(into) != nil {
		writeError(w, computer.Refuse(computer.CodeBadRequest, "the request is not valid JSON for this route"))
		return false
	}
	return true
}

func onlyGet(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet {
		httptransport.WriteRawRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET only")
		return false
	}
	return true
}

type statusView struct {
	OK              bool                      `json:"ok"`
	Platform        json.RawMessage           `json:"platform"`
	Driver          computer.DriverStatus     `json:"driver"`
	Enabled         bool                      `json:"enabled"`
	Stopped         bool                      `json:"stopped"`
	StateError      bool                      `json:"state_error"`
	AppPolicyMode   computer.AppPolicyMode    `json:"app_policy_mode"`
	AllowedApps     int                       `json:"allowed_apps"`
	AllowForeground bool                      `json:"allow_foreground"`
	GrantExpiresAt  *time.Time                `json:"grant_expires_at,omitempty"`
	Holder          *computer.Actor           `json:"holder,omitempty"`
	Human           *computer.HumanControl    `json:"human,omitempty"`
	Quarantined     bool                      `json:"quarantined"`
	Waiters         int                       `json:"waiters"`
	AuditWriteFail  bool                      `json:"audit_write_failed"`
	PendingApproval *computer.ApprovalRequest `json:"pending_approval,omitempty"`
	ApprovedUntil   *time.Time                `json:"approved_until,omitempty"`
	LastView        *computer.LastViewMeta    `json:"last_view,omitempty"`
}

func (s *Service) reader(w http.ResponseWriter, r *http.Request) (*computer.Actor, bool) {
	if httptransport.MachineAuthed(r) {
		conv := r.URL.Query().Get("conversation")
		actor, err := s.sessionActor(r, conv)
		if err != nil {
			writeError(w, err)
			return nil, false
		}
		return &actor, true
	}
	_, ok := s.requirePerson(w, r, grantRead)
	return nil, ok
}

func (s *Service) statusRoute(w http.ResponseWriter, r *http.Request) {
	if !onlyGet(w, r) {
		return
	}
	if _, ok := s.reader(w, r); !ok {
		return
	}
	b := s.Bridge()
	st := b.Status()
	set := st.Settings
	platform, _ := s.platformReport()
	view := statusView{
		OK: true, Platform: platform, Driver: s.driverStatus(r.Context()),
		Enabled: set.Enabled, Stopped: set.Stopped, StateError: st.StateError, AppPolicyMode: set.AppPolicyMode,
		AllowedApps: len(set.AllowedApps), AllowForeground: set.AllowForeground, GrantExpiresAt: set.GrantExpiresAt,
		Holder: st.Holder, Human: st.Human, Quarantined: st.Quarantined, Waiters: st.Waiters, AuditWriteFail: st.AuditFailed,
		PendingApproval: st.PendingApproval, ApprovedUntil: st.ApprovedUntil, LastView: st.LastView,
	}
	w.Header().Set("Cache-Control", "no-store")
	httptransport.WriteJSON(w, view)
}

func (s *Service) driverStatus(ctx context.Context) computer.DriverStatus {
	s.mu.Lock()
	d := s.driver
	s.mu.Unlock()
	if d != nil {
		return d.Status(ctx)
	}
	return computer.DriverStatus{State: computer.DriverStopped, Detail: "started on first command"}
}

type commandRequest struct {
	Conversation string          `json:"conversation"`
	Tool         string          `json:"tool"`
	Args         json.RawMessage `json:"args"`
}

func (s *Service) commandRoute(w http.ResponseWriter, r *http.Request) {
	var in commandRequest
	if !readBody(w, r, computerbridge.MaxArgBytes+4096, &in) {
		return
	}
	actor, err := s.sessionActor(r, in.Conversation)
	if err != nil {
		writeError(w, err)
		return
	}
	res, err := s.Bridge().Call(r.Context(), actor, in.Tool, in.Args)
	if err != nil {
		writeError(w, err)
		return
	}
	out := map[string]any{"ok": true, "lock_epoch": res.LockEpoch, "result": res.Result}
	if len(res.Image) > 0 {
		out["image_base64"] = base64.StdEncoding.EncodeToString(res.Image)
		out["width"], out["height"] = res.Width, res.Height
	}
	w.Header().Set("Cache-Control", "no-store")
	httptransport.WriteJSON(w, out)
}

func (s *Service) preflightRoute(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Conversation   string `json:"conversation"`
		AppCanonicalID string `json:"app_canonical_id,omitempty"`
		WindowID       string `json:"window_id,omitempty"`
		ElementToken   string `json:"element_token"`
		SnapshotID     string `json:"snapshot_id,omitempty"`
	}
	if !readBody(w, r, 4096, &in) {
		return
	}
	actor, err := s.sessionActor(r, in.Conversation)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := s.Bridge().PreflightSecretInput(r.Context(), actor, computerbridge.SecretInput{ElementToken: in.ElementToken}); err != nil {
		writeError(w, err)
		return
	}
	httptransport.WriteJSON(w, map[string]any{"ok": true})
}

func (s *Service) releaseRoute(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Conversation string `json:"conversation"`
		LockEpoch    uint64 `json:"lock_epoch"`
	}
	if !readBody(w, r, 1024, &in) {
		return
	}
	actor, err := s.sessionActor(r, in.Conversation)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := s.Bridge().Release(actor, in.LockEpoch); err != nil {
		writeError(w, err)
		return
	}
	httptransport.WriteJSON(w, map[string]any{"ok": true})
}

func (s *Service) stopRoute(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Conversation string `json:"conversation,omitempty"`
	}
	if !readBody(w, r, 1024, &in) {
		return
	}
	var by *computer.Actor
	if httptransport.MachineAuthed(r) {
		actor, err := s.sessionActor(r, in.Conversation)
		if err != nil {
			writeError(w, err)
			return
		}
		by = &actor
	} else if _, ok := s.requirePerson(w, r, grantOperate); !ok {
		return
	}
	if err := s.Bridge().StopBy(by); err != nil {
		writeError(w, err)
		return
	}
	httptransport.WriteJSON(w, map[string]any{"ok": true, "stopped": true})
}

func (s *Service) resumeRoute(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ClearQuarantine bool `json:"clear_quarantine,omitempty"`
	}
	if !readBody(w, r, 1024, &in) {
		return
	}
	if _, ok := s.requirePerson(w, r, grantOperate); !ok {
		return
	}
	b := s.Bridge()
	if in.ClearQuarantine {
		if err := b.ClearQuarantine(r.Context()); err != nil {
			writeError(w, err)
			return
		}
	}
	if err := b.Resume(); err != nil {
		writeError(w, err)
		return
	}
	httptransport.WriteJSON(w, map[string]any{"ok": true, "stopped": false})
}

func (s *Service) controlRoute(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Action       string `json:"action"`
		PanelID      string `json:"panel_id"`
		ControlEpoch uint64 `json:"control_epoch,omitempty"`
	}
	if !readBody(w, r, 1024, &in) {
		return
	}
	p, ok := s.requirePerson(w, r, grantOperate)
	if !ok {
		return
	}
	b := s.Bridge()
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
		writeError(w, err)
		return
	}
	out := map[string]any{"ok": true, "action": in.Action}
	if in.Action != "handback" {
		out["control"] = h
	}
	httptransport.WriteJSON(w, out)
}

type settingsUpdate struct {
	Enabled              *bool                   `json:"enabled,omitempty"`
	Driver               *computer.DriverKind    `json:"driver,omitempty"`
	AppPolicyMode        *computer.AppPolicyMode `json:"app_policy_mode,omitempty"`
	AllowedApps          *[]string               `json:"allowed_apps,omitempty"`
	AllowForeground      *bool                   `json:"allow_foreground,omitempty"`
	GrantDurationMinutes *int                    `json:"grant_duration_minutes,omitempty"`
	GrantExpiresAt       *time.Time              `json:"grant_expires_at,omitempty"`
	ClearGrant           bool                    `json:"clear_grant,omitempty"`
}

func (s *Service) settingsRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		if _, ok := s.requirePerson(w, r, grantRead); !ok {
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		httptransport.WriteJSON(w, map[string]any{"ok": true, "settings": s.Bridge().Settings()})
		return
	}
	var in settingsUpdate
	if !readBody(w, r, computerbridge.MaxSettingsBytes, &in) {
		return
	}
	if _, ok := s.requirePerson(w, r, grantOperate); !ok {
		return
	}
	b := s.Bridge()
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
			writeError(w, computer.Refuse(computer.CodeBadRequest, "grant_duration_minutes must be 1 to "+strconv.Itoa(computerMaxGrantMinutes)))
			return
		}
		t := time.Now().Add(time.Duration(m) * time.Minute)
		set.GrantExpiresAt = &t
	case in.GrantExpiresAt != nil:
		t := *in.GrantExpiresAt
		set.GrantExpiresAt = &t
	}
	if err := b.UpdateSettings(set); err != nil {
		writeError(w, err)
		return
	}
	httptransport.WriteJSON(w, map[string]any{"ok": true, "settings": b.Settings()})
}

func (s *Service) auditRoute(w http.ResponseWriter, r *http.Request) {
	if !onlyGet(w, r) {
		return
	}
	actor, ok := s.reader(w, r)
	if !ok {
		return
	}
	limit := computerbridge.MaxAuditPageRows
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			writeError(w, computer.Refuse(computer.CodeBadRequest, "limit must be a positive number"))
			return
		}
		if n < limit {
			limit = n
		}
	}
	rows := s.Bridge().Audit(actor, limit)
	if rows == nil {
		rows = []computerbridge.AuditRow{}
	}
	st := s.Bridge().Status()
	w.Header().Set("Cache-Control", "no-store")
	httptransport.WriteJSON(w, map[string]any{"ok": true, "rows": rows, "limit": limit, "audit_write_failed": st.AuditFailed})
}

func (s *Service) personSnapshotRoute(w http.ResponseWriter, r *http.Request) {
	var in struct {
		PanelID string `json:"panel_id"`
	}
	if !readBody(w, r, 1024, &in) {
		return
	}
	p, ok := s.requirePerson(w, r, grantOperate)
	if !ok {
		return
	}
	resp, epoch, err := s.Bridge().PersonSnapshot(r.Context(), p.device, in.PanelID)
	if err != nil {
		writeError(w, err)
		return
	}
	if len(resp.Image) > computerbridge.MaxSnapshotBytes {
		writeError(w, computer.Refuse(computer.CodeResultTooLarge, "the captured picture is too large"))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httptransport.WriteJSON(w, map[string]any{
		"ok": true, "image_base64": base64.StdEncoding.EncodeToString(resp.Image),
		"media_type": snapshotMediaType(resp.Image), "width": resp.Width, "height": resp.Height, "snapshot_epoch": epoch,
	})
}

func (s *Service) personInputRoute(w http.ResponseWriter, r *http.Request) {
	var in struct {
		PanelID       string          `json:"panel_id"`
		ControlEpoch  uint64          `json:"control_epoch"`
		SnapshotEpoch uint64          `json:"snapshot_epoch"`
		Tool          string          `json:"tool"`
		Args          json.RawMessage `json:"args"`
	}
	if !readBody(w, r, computerbridge.MaxArgBytes+4096, &in) {
		return
	}
	p, ok := s.requirePerson(w, r, grantOperate)
	if !ok {
		return
	}
	if err := s.Bridge().PersonInput(r.Context(), p.device, in.PanelID, in.ControlEpoch, in.SnapshotEpoch, in.Tool, in.Args); err != nil {
		writeError(w, err)
		return
	}
	httptransport.WriteJSON(w, map[string]any{"ok": true})
}

func (s *Service) permissionRoute(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Permission string `json:"permission"`
	}
	if !readBody(w, r, 1024, &in) {
		return
	}
	p, ok := s.requirePerson(w, r, grantOperate)
	if !ok {
		return
	}
	if p.remote {
		writeError(w, computer.Refuse(computer.CodeLocalActionRequired, "permission prompts open only at this machine"))
		return
	}
	if in.Permission != "accessibility" && in.Permission != "screen_recording" {
		writeError(w, computer.Refuse(computer.CodeBadRequest, "permission must be accessibility or screen_recording"))
		return
	}
	s.mu.Lock()
	ask := s.permission
	s.mu.Unlock()
	if ask == nil {
		ask = CurrentHooks().RequestPermission
	}
	if ask == nil {
		writeError(w, errUnwired)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if err := ask(ctx, in.Permission); err != nil {
		writeError(w, err)
		return
	}
	httptransport.WriteJSON(w, map[string]any{"ok": true, "permission": in.Permission})
}

func (s *Service) installRoute(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Driver computer.DriverKind `json:"driver,omitempty"`
	}
	if !readBody(w, r, 256, &in) {
		return
	}
	if !in.Driver.Valid() {
		writeError(w, computer.Refuse(computer.CodeBadRequest, "driver must be agent_desktop or cua_driver"))
		return
	}
	if _, ok := s.requirePerson(w, r, grantOperate); !ok {
		return
	}
	kind := in.Driver
	if kind == "" {
		kind = s.Bridge().Settings().Driver.Effective()
	}
	s.mu.Lock()
	install := s.install
	s.mu.Unlock()
	if install == nil {
		install = CurrentHooks().Install
	}
	if install == nil {
		writeError(w, errUnwired)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), installTimeout)
	defer cancel()
	if err := install(ctx, s.stateDir, kind); err != nil {
		r := err
		if computer.CodeOf(r) == "" {
			rr := computer.Refuse(computer.CodeDriverUnavailable, "the driver could not be installed")
			rr.Detail = err.Error()
			r = rr
		}
		writeError(w, r)
		return
	}
	httptransport.WriteJSON(w, map[string]any{"ok": true, "installed": true, "driver": kind})
}

func snapshotMediaType(img []byte) string {
	switch ct := http.DetectContentType(img); ct {
	case "image/png", "image/jpeg":
		return ct
	}
	return "image/png"
}
