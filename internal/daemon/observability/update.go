package observability

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/install"
	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/release"
	"github.com/sainteye/clawdline/internal/adapters/release/updater"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/retryonce"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// AutoApplySetting is the per-machine opt-in for installing a newer stable
// release without being asked (docs/updates.md). Off unless set.
const AutoApplySetting = "update_auto_apply"

// updateApplyBodyLimit bounds POST /v1/update/apply's body.
const updateApplyBodyLimit = 4096

// updateRoute is GET /v1/update: whether this machine trails the latest
// build (docs/updates.md). A release install compares release versions from
// the signed manifest and never reads the hosted BUILD.json; anything else
// compares commits with it, as before. It answers from the last background
// read and never waits on the network. Like /v1/capacity it is for any
// paired device and says nothing about where this daemon keeps its state.
func (s *Service) updateRoute(w http.ResponseWriter, r *http.Request) {
	s.serveUpdateRoute(w, r, httptransport.CanonicalPolicyPath(httptransport.RoutePath(r)) == "/v1/update/fresh")
}

func (s *Service) updateFreshRoute(w http.ResponseWriter, r *http.Request) {
	s.serveUpdateRoute(w, r, true)
}

func (s *Service) serveUpdateRoute(w http.ResponseWriter, r *http.Request, fresh bool) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		httptransport.WriteAuthRefusal(w, http.StatusMethodNotAllowed, "bad_request", "Whether this machine is up to date is read with GET.")
		return
	}
	if fresh {
		httptransport.WriteJSON(w, s.freshUpdateStatus(r.Context()))
		return
	}
	httptransport.WriteJSON(w, s.updateStatus())
}

// A foreground return asks the source once rather than reusing a manifest
// that may name a release withdrawn since the daemon's background check.
// A failed fresh read cannot justify showing the previously cached release.
func (s *Service) freshUpdateStatus(request context.Context) contract.UpdateStatus {
	s.updateChecker()
	rel, probeErr := s.resolveReleaseUpdater()
	if probeErr != nil && !retryonce.IsPermanent(probeErr) {
		return s.updateProbeUnknownStatus(probeErr)
	}
	if rel != nil {
		// Keep the fixed default budget for signed release checks; runtime
		// update.fetch_timeout_seconds overrides apply only to hosted checks.
		ctx, cancel := context.WithTimeout(request, time.Duration(capacity.Default(capacity.UpdateFetchTimeoutSeconds))*time.Second)
		defer cancel()
		check := rel.Checker.Refresh(ctx)
		status := rel.Status()
		if check.Err != nil {
			status.State = contract.UpdateStateUnknown
			status.Latest = contract.BuildStamp{}
			if status.Reason != updater.CodeNoReleasePublished {
				status.Reason = "the release manifest could not be read: " + check.Err.Error()
			}
		}
		return s.withDevStanding(status)
	}
	ctx, cancel := context.WithTimeout(request, time.Duration(readUpdateCapacity(capacity.UpdateFetchTimeoutSeconds))*time.Second)
	defer cancel()
	s.update.Refresh(ctx)
	status := s.hostedUpdateStatus()
	if status.Error != "" {
		status.State = contract.UpdateStateUnknown
		status.Latest = contract.BuildStamp{}
	}
	return status
}

func (s *Service) updateStatus() contract.UpdateStatus {
	s.updateChecker()
	rel, probeErr := s.resolveReleaseUpdater()
	if probeErr != nil && !retryonce.IsPermanent(probeErr) {
		return s.updateProbeUnknownStatus(probeErr)
	}
	if rel != nil {
		return s.withDevStanding(rel.Status())
	}
	return s.hostedUpdateStatus()
}

func (s *Service) updateProbeUnknownStatus(err error) contract.UpdateStatus {
	return contract.UpdateStatus{
		State:   contract.UpdateStateUnknown,
		Running: contract.BuildStamp{Version: s.version()},
		Error:   err.Error(),
	}
}

func (s *Service) hostedUpdateStatus() contract.UpdateStatus {
	st := s.update.Status()
	st.InstallKind = s.installKind()
	st.Running.Version = s.version()
	return st
}

// installKind is what this daemon's executable is, for a daemon that is not
// a release install.
func (s *Service) installKind() contract.UpdateInstallKind {
	exe, err := os.Executable()
	if err != nil {
		return contract.UpdateInstallKindNone
	}
	l, err := install.DefaultLayout()
	if err != nil {
		return contract.UpdateInstallKindNone
	}
	return contract.UpdateInstallKind(l.KindOf(exe))
}

// updateApplyRoute is POST /v1/update/apply: install a release on a release
// install. The refusals answer at once with a code (409, or 400 for a body
// that is not a request); an accepted update answers 202 with the status,
// and the rest of it is read from GET /v1/update's `apply`.
func (s *Service) updateApplyRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "an update is started with POST")
		return
	}
	if !httptransport.MachineAuthed(r) && !httptransport.MaySend(r) {
		httptransport.WriteAuthRefusal(w, http.StatusForbidden, "forbidden", "This device may read, and not send.")
		return
	}
	var req contract.UpdateApplyRequest
	body, err := io.ReadAll(io.LimitReader(r.Body, updateApplyBodyLimit+1))
	if err != nil || len(body) > updateApplyBodyLimit {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "that body is not an update request")
		return
	}
	if len(body) > 0 {
		dec := json.NewDecoder(bytes.NewReader(body))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			httptransport.WriteRawRefusal(w, http.StatusBadRequest, "bad_request", "that body is not an update request: "+err.Error())
			return
		}
	}
	if req.Force && req.Version == "" {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "force needs the version it installs")
		return
	}
	s.updateChecker()
	rel, probeErr := s.resolveReleaseUpdater()
	if probeErr != nil && !retryonce.IsPermanent(probeErr) {
		httptransport.WriteRawRefusal(w, http.StatusServiceUnavailable, "update_unavailable",
			"this daemon could not confirm its installation layout right now; try again: "+probeErr.Error())
		return
	}
	if rel == nil {
		httptransport.WriteRefusal(w, http.StatusConflict, updater.CodeNotAReleaseInstall,
			"this daemon is not a release install; a source build is updated from its checkout (docs/updates.md)")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*updater.FetchTimeoutSecondsLimit*time.Second)
	defer cancel()
	if _, err := rel.Start(ctx, updater.Request{Version: req.Version, Force: req.Force}); err != nil {
		var ue *updater.Error
		var re *release.Error
		switch {
		case errors.As(err, &ue):
			status := http.StatusConflict
			if ue.Code == updater.CodeReleaseUnreachable {
				status = http.StatusBadGateway
			}
			httptransport.WriteRawRefusal(w, status, ue.Code, ue.Detail)
		case errors.As(err, &re):
			if re.Code == release.CodeManifestUnsigned && re.Detail == "the release has a manifest and no manifest.sig.json" {
				httptransport.WriteRefusal(w, http.StatusBadGateway, re.Code, re.Detail)
			} else {
				httptransport.WriteRawRefusal(w, http.StatusBadGateway, re.Code, re.Detail)
			}
		default:
			httptransport.WriteRawRefusal(w, http.StatusInternalServerError, "update_failed", err.Error())
		}
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(rel.Status())
}

// runUpdateCheck is the background check behind GET /v1/update until ctx
// ends: the release check on a release install, which never asks the hosted
// BUILD.json, and the hosted BUILD.json check otherwise. If the installation
// probe fails transiently at startup, it retries until the mode is decided
// rather than locking a release install into the hosted checker.
func (s *Service) runUpdateCheck(ctx context.Context) {
	s.updateChecker()
	for {
		rel, err := s.resolveReleaseUpdater()
		if err == nil || retryonce.IsPermanent(err) {
			if rel != nil {
				rel.Run(ctx)
				return
			}
			s.update.Run(ctx)
			return
		}
		timer := time.NewTimer(updateProbeRetryInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

var (
	// readUpdateCapacity reads a resolved capacity bound; tests replace it.
	readUpdateCapacity       = httptransport.CapacityLimit
	updateExecutablePath     = os.Executable
	updateDefaultEnv         = updater.DefaultEnv
	updateProbeRetryInterval = 5 * time.Second
)

// resolveReleaseUpdater returns (daemon, nil) for a release install, (nil, nil)
// once a non-release install is confirmed (including environments with no home
// directory), or (nil, err) when os.Executable or updater.DefaultEnv failed
// transiently (not latched, so later callers retry).
func (s *Service) resolveReleaseUpdater() (*updater.Daemon, error) {
	if s.releaseUpdate != nil {
		return s.releaseUpdate, nil
	}
	return s.releaseUpdateOnce.Do(func() (*updater.Daemon, error) {
		exe, err := updateExecutablePath()
		if err != nil {
			return nil, err
		}
		env, err := updateDefaultEnv(s.dir)
		if err != nil {
			if errors.Is(err, install.ErrNoHomeDir) {
				return nil, nil
			}
			return nil, err
		}
		if _, kind := updater.Running(env.Layout, exe); kind != install.KindRelease {
			return nil, nil
		}
		d := updater.NewDaemon(env, exe)
		d.AutoApply = s.autoApplyOn
		d.Busy = s.sessionsBusy
		d.Logf = log.Printf
		return d, nil
	})
}

func (s *Service) releaseUpdater() *updater.Daemon {
	d, err := s.resolveReleaseUpdater()
	if err != nil {
		return nil
	}
	return d
}

type noopUpdateChecker struct{}

func (noopUpdateChecker) Refresh(context.Context) {}
func (noopUpdateChecker) Run(context.Context)     {}
func (noopUpdateChecker) Status() contract.UpdateStatus {
	return contract.UpdateStatus{State: contract.UpdateStateUnknown}
}

// updateChecker ensures the fallback hosted BUILD.json checker exists.
func (s *Service) updateChecker() daemonports.UpdateCheckerPort {
	s.updateOnce.Do(func() {
		if s.update == nil {
			if s.runtime.UpdateChecker != nil {
				s.update = s.runtime.UpdateChecker(httptransport.WebRoot())
			}
			if s.update == nil {
				s.update = noopUpdateChecker{}
			}
		}
	})
	return s.update
}

// autoApplyOn reads the per-machine setting. An unreadable settings file is
// off: an update is never started on a guess.
func (s *Service) autoApplyOn() bool {
	v, err := nextconfig.Open(s.dir).Read()
	if err != nil {
		return false
	}
	on, ok := v.Bool(AutoApplySetting)
	return ok && on
}

// sessionsBusy says whether an assistant session on this machine is working,
// so auto-apply, which restarts the daemon, waits rather than guess.
func (s *Service) sessionsBusy(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return inventoryBusy(s.inventory(ctx))
}

// inventoryBusy is sessionsBusy's rule. A session seen working is busy
// wherever it runs. A session whose state is unknown is busy only when it is
// one the daemon reads itself (tmux, or a pty it opened); an iTerm2 session
// it cannot read is not, because a restart never touches it, and a Mac whose
// iTerm2 does not answer would otherwise wait forever (measured 2026-10-07:
// 24 unreadable iTerm2 sessions held an update back for good). For the same
// reason only an incomplete tmux reading counts, not an incomplete merged one
// (docs/design-decisions.md D05 ③); a reading that names no sources falls
// back to its own completeness.
func inventoryBusy(inv session.Inventory) bool {
	if inv.Sources == nil {
		if !inv.Complete {
			return true
		}
	} else if complete, read := inv.Sources["tmux"]; read && !complete {
		return true
	}
	for _, item := range inv.Sessions {
		if !item.IsAssistant() {
			continue
		}
		switch item.State {
		case session.StateWorking:
			return true
		case session.StateUnknown:
			if item.Backend != session.BackendITerm {
				return true
			}
		}
	}
	return false
}
