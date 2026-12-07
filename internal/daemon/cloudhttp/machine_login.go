package cloudhttp

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"runtime"
	"time"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/adapters/cloudkeys"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	cloudtransport "github.com/sainteye/clawdline/internal/transport/cloud"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

type cloudLoginAttempt struct {
	start   adaptercloud.LoginStart
	name    string
	apiBase string
	expires time.Time
	next    time.Time
	step    time.Duration
	phase   string
	code    string
}

type cloudLoginView struct {
	Phase           string `json:"phase"`
	UserCode        string `json:"user_code,omitempty"`
	VerificationURL string `json:"verification_url,omitempty"`
	ExpiresAt       int64  `json:"expires_at,omitempty"`
	NextPollAt      int64  `json:"next_poll_at,omitempty"`
	Code            string `json:"code,omitempty"`
}

func (a cloudLoginAttempt) view() cloudLoginView {
	v := cloudLoginView{Phase: a.phase, Code: a.code}
	if a.phase == "waiting" {
		v.UserCode = a.start.UserCode
		v.VerificationURL = a.start.VerificationURIComplete
		v.ExpiresAt = a.expires.Unix()
		v.NextPollAt = a.next.Unix()
	}
	if v.Phase == "" {
		v.Phase = "idle"
	}
	return v
}

func (s *Service) cloudLoginRoute(w http.ResponseWriter, r *http.Request) {
	if !httptransport.RequireLocal(w, r) {
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodPost {
		httptransport.WriteAuthRefusal(w, http.StatusMethodNotAllowed, "bad_request", "Cloud sign-in is started with POST and read with GET.")
		return
	}
	s.cloudLoginMu.Lock()
	defer s.cloudLoginMu.Unlock()
	settings, err := s.readCloudSettings()
	if err != nil {
		writeCloudOnboardingFailure(w, err)
		return
	}
	keys, err := cloudkeys.Open(s.stateDir)
	if err != nil {
		writeCloudOnboardingFailure(w, err)
		return
	}
	identityStore := adaptercloud.NewIdentityStore(keys.Dir())
	_, found, err := identityStore.Load()
	if err != nil {
		writeCloudOnboardingFailure(w, err)
		return
	}
	now := time.Now()
	if s.cloudLogin.phase == "waiting" && !now.Before(s.cloudLogin.expires) {
		s.cloudLogin.phase, s.cloudLogin.code = "failed", "login_expired"
	}
	if r.Method == http.MethodPost {
		var body struct {
			Replace bool `json:"replace"`
		}
		if r.Body != nil {
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, daemonports.SettingsRequestBodyLimit))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&body); err != nil && !errors.Is(err, io.EOF) {
				httptransport.WriteAuthRefusal(w, http.StatusBadRequest, "bad_request", "Send {\"replace\": true} to sign this machine in again.")
				return
			}
			var extra any
			if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
				httptransport.WriteAuthRefusal(w, http.StatusBadRequest, "bad_request", "Send one JSON object only.")
				return
			}
		}
		if s.cloudLogin.phase == "waiting" {
			httptransport.WriteJSON(w, s.cloudLogin.view())
			return
		}
		if found && !body.Replace {
			httptransport.WriteJSON(w, cloudLoginView{Phase: "complete"})
			return
		}
		key, err := domaincloud.LoadOrCreateDeviceKey(keys, rand.Reader)
		if err != nil {
			writeCloudOnboardingFailure(w, err)
			return
		}
		name := cloudtransport.MachineName(cloudtransport.HostName(), runtime.GOOS, "", settings.MachineName)
		client := adaptercloud.NewAccountClient(settings.APIBase)
		start, err := client.StartLogin(r.Context(), name, runtime.GOOS, key.PublicKey(), s.version())
		if err != nil {
			writeCloudOnboardingFailure(w, err)
			return
		}
		if start.ExpiresIn <= 0 || start.VerificationURIComplete == "" {
			httptransport.WriteAuthRefusal(w, http.StatusBadGateway, "login_bad_response", "The Cloud sign-in page or expiry was missing. Try again.")
			return
		}
		interval := time.Duration(start.Interval) * time.Second
		if interval < 5*time.Second {
			interval = 5 * time.Second
		}
		s.cloudLogin = cloudLoginAttempt{start: start, name: name, apiBase: settings.APIBase,
			expires: now.Add(time.Duration(start.ExpiresIn) * time.Second), next: now.Add(interval), step: interval, phase: "waiting"}
		httptransport.WriteJSON(w, s.cloudLogin.view())
		return
	}
	if found && s.cloudLogin.phase != "waiting" && s.cloudLogin.phase != "failed" {
		httptransport.WriteJSON(w, cloudLoginView{Phase: "complete"})
		return
	}
	if s.cloudLogin.phase != "waiting" || now.Before(s.cloudLogin.next) {
		httptransport.WriteJSON(w, s.cloudLogin.view())
		return
	}
	s.pollCloudLogin(w, r, identityStore, settings.Enabled, now)
}

// pollCloudLogin advances the pending attempt under cloudLoginMu.
func (s *Service) pollCloudLogin(w http.ResponseWriter, r *http.Request, identityStore *adaptercloud.IdentityStore, enabled bool, now time.Time) {
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	client := adaptercloud.NewAccountClient(s.cloudLogin.apiBase)
	poll, err := client.PollLogin(ctx, s.cloudLogin.start.DeviceCode)
	if err != nil {
		// The code remains usable after a temporary network failure. The next
		// request may retry only after the control plane's interval.
		s.cloudLogin.next = now.Add(s.cloudLogin.step)
		writeCloudOnboardingFailure(w, err)
		return
	}
	switch poll.Status {
	case adaptercloud.LoginPending:
		s.cloudLogin.next = now.Add(s.cloudLogin.step)
	case adaptercloud.LoginSlowDown:
		if poll.RetryAfterSeconds > 0 {
			s.cloudLogin.step = time.Duration(poll.RetryAfterSeconds) * time.Second
		} else {
			s.cloudLogin.step += time.Second
		}
		s.cloudLogin.next = now.Add(s.cloudLogin.step)
	case adaptercloud.LoginDenied:
		s.cloudLogin.phase, s.cloudLogin.code = "failed", "login_denied"
	case adaptercloud.LoginExpired:
		s.cloudLogin.phase, s.cloudLogin.code = "failed", "login_expired"
	case adaptercloud.LoginComplete:
		if poll.AccountID == "" || poll.MachineID == "" || poll.MachineCredential == "" {
			httptransport.WriteAuthRefusal(w, http.StatusBadGateway, "login_bad_response", "The approval did not name a machine. Try again.")
			return
		}
		identity := adaptercloud.Identity{AccountID: poll.AccountID, MachineID: poll.MachineID,
			MachineCredential: poll.MachineCredential, APIBase: s.cloudLogin.apiBase, Name: s.cloudLogin.name}
		if err := identityStore.Save(identity); err != nil {
			writeCloudOnboardingFailure(w, err)
			return
		}
		s.cloudLogin = cloudLoginAttempt{phase: "complete"}
		if enabled && s.cloudReload != nil {
			if err := s.cloudReload(); err != nil {
				writeCloudOnboardingFailure(w, err)
				return
			}
		}
	default:
		httptransport.WriteAuthRefusal(w, http.StatusBadGateway, "login_bad_response", "The Cloud sign-in status was not recognized. Try again.")
		return
	}
	httptransport.WriteJSON(w, s.cloudLogin.view())
}
