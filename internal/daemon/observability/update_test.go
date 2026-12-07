package observability

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/install"
	"github.com/sainteye/clawdline/internal/adapters/release"
	"github.com/sainteye/clawdline/internal/adapters/release/updater"
	"github.com/sainteye/clawdline/internal/adapters/updatecheck"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/capacity"
)

// releaseUpdateServer is a daemon running from release v0.10.0 of a test
// layout, with a release host that publishes `published` (signed by a test
// key) and a hosted BUILD.json that counts how often it is asked.
func releaseUpdateServer(t testing.TB, dir, published string) (*Server, *atomic.Int64, func()) {
	t.Helper()
	commit := strings.Repeat("a", 40)
	base := t.TempDir()
	layout := install.NewLayout(filepath.Join(base, "root"), filepath.Join(base, "bin"))
	rel := layout.ReleaseDir("v0.10.0")
	os.MkdirAll(filepath.Join(rel, "dist"), 0o755)
	os.WriteFile(filepath.Join(rel, "clawdline"), []byte("x"), 0o755)
	os.WriteFile(filepath.Join(rel, "dist", "BUILD.json"), []byte(`{"stamp":"`+commit+`"}`), 0o644)
	if err := layout.SwitchCurrent("v0.10.0"); err != nil {
		t.Fatal(err)
	}
	pub, priv, _ := ed25519.GenerateKey(nil)
	files := map[string][]byte{}
	var withdrawn atomic.Bool
	if published != "" {
		sum := sha256.Sum256([]byte("x"))
		m, _ := json.Marshal(release.Manifest{Version: published, Commit: commit, Channel: "stable",
			Artifacts: []release.Artifact{{OS: "linux", Arch: "amd64", Kind: release.KindDaemon, Name: "a.tar.gz",
				URL: "http://127.0.0.1:1/a.tar.gz", Size: 1, SHA256: hex.EncodeToString(sum[:])}}})
		sig, _ := json.Marshal([]release.Signature{release.Sign(m, priv)})
		files["/latest/manifest.json"], files["/latest/manifest.sig.json"] = m, sig
	}
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if withdrawn.Load() {
			http.NotFound(w, r)
			return
		}
		if b, ok := files[r.URL.Path]; ok {
			w.Write(b)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(host.Close)
	var hostedHits atomic.Int64
	hosted := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hostedHits.Add(1)
		w.Write([]byte(`{"stamp":"` + strings.Repeat("f", 40) + `","committed_at":"2030-01-01T00:00:00Z"}`))
	}))
	t.Cleanup(hosted.Close)
	env := updater.Env{Layout: layout, StateDir: dir, GOOS: "linux", GOARCH: "amd64",
		Keys: []ed25519.PublicKey{pub}, Client: host.Client(), Now: time.Now, ReleaseURL: host.URL + "/latest"}
	s := &Server{cfg: config.Config{Dir: dir, Port: 7757},
		update:        &updatecheck.Checker{URL: hosted.URL, Running: func() contract.BuildStamp { return contract.BuildStamp{Stamp: commit} }},
		releaseUpdate: updater.NewDaemon(env, filepath.Join(layout.Current, "clawdline"))}
	return s, &hostedHits, func() { withdrawn.Store(true) }
}

// A release install compares release versions from its signed manifest and
// never asks the hosted console's BUILD.json, which on 2026-10-06 named a
// commit no release carries: the same version is current, whatever the
// hosted stamp says.
func TestAReleaseInstallNeverReadsTheHostedBuild(t *testing.T) {
	s, hostedHits, _ := releaseUpdateServer(t, t.TempDir(), "v0.10.0")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.runUpdateCheck(ctx); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for s.releaseUpdate.Checker.Last().Latest == nil && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	rec := httptest.NewRecorder()
	s.updateRoute(rec, httptest.NewRequest(http.MethodGet, "/v1/update", nil))
	var st contract.UpdateStatus
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st.State != contract.UpdateStateCurrent || st.InstallKind != contract.UpdateInstallKindRelease ||
		st.Running.Version != "v0.10.0" || st.Latest.Version != "v0.10.0" {
		t.Fatalf("a release install: %s", rec.Body)
	}
	if n := hostedHits.Load(); n != 0 {
		t.Fatalf("the hosted BUILD.json was asked %d times", n)
	}

	// With nothing published the answer is unknown, with the reason a
	// console branches on, and still no hosted read.
	s, hostedHits, _ = releaseUpdateServer(t, t.TempDir(), "")
	s.releaseUpdate.Checker.Refresh(context.Background())
	rec = httptest.NewRecorder()
	s.updateRoute(rec, httptest.NewRequest(http.MethodGet, "/v1/update", nil))
	json.Unmarshal(rec.Body.Bytes(), &st)
	if st.State != contract.UpdateStateUnknown || st.Reason != updater.CodeNoReleasePublished || hostedHits.Load() != 0 {
		t.Fatalf("nothing published: %s (hosted asked %d times)", rec.Body, hostedHits.Load())
	}
}

func TestFreshUpdateReadDoesNotShowAWithdrawnRelease(t *testing.T) {
	s, hostedHits, withdraw := releaseUpdateServer(t, t.TempDir(), "v0.11.0")
	s.releaseUpdate.Checker.Refresh(context.Background())
	read := func(path string) contract.UpdateStatus {
		t.Helper()
		rec := httptest.NewRecorder()
		s.updateRoute(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
		}
		var status contract.UpdateStatus
		if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
			t.Fatal(err)
		}
		return status
	}
	if got := read("/v1/update"); got.State != contract.UpdateStateUpdateAvailable {
		t.Fatalf("initial release: %+v", got)
	}
	withdraw()
	if got := read("/v1/update"); got.State != contract.UpdateStateUpdateAvailable {
		t.Fatalf("the ordinary read is expected to retain its cache: %+v", got)
	}
	if got := read("/v1/update/fresh"); got.State != contract.UpdateStateUnknown || got.Latest.Version != "" || got.Reason != updater.CodeNoReleasePublished {
		t.Fatalf("the withdrawn release must disappear: %+v", got)
	}
	if hostedHits.Load() != 0 {
		t.Fatalf("read the hosted BUILD.json %d times", hostedHits.Load())
	}
}

// POST /v1/update/apply restarts this daemon. Paired devices reach validation,
// and every refusal after that carries a code.
func TestApplyingAnUpdateNeedsPairingAndAReleaseInstall(t *testing.T) {
	f, _ := newGateFixture(t)
	s, _, _ := releaseUpdateServer(t, f.g.dir, "v0.11.0")
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/update/apply", s.updateApplyRoute)
	mux.HandleFunc("/v1/update", s.updateRoute)
	h := f.g.wrap(mux)
	bearer := func(tok string) map[string]string {
		return map[string]string{"Authorization": "Bearer " + tok, "Content-Type": "application/json"}
	}

	if rec := (call{path: "/v1/update/apply", headers: bearer("unpaired")}).do(h); rec.Code != http.StatusUnauthorized {
		t.Fatalf("an unpaired device: %d %s", rec.Code, rec.Body)
	}
	if rec := (call{method: http.MethodGet, path: "/v1/update/apply", headers: bearer(f.send)}).do(h); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET: %d", rec.Code)
	}
	if rec := (call{path: "/v1/update/apply", body: `{"force":true}`, headers: bearer(f.send)}).do(h); rec.Code != http.StatusBadRequest {
		t.Fatalf("force without a version: %d %s", rec.Code, rec.Body)
	} else {
		var refused contract.Refusal
		if err := json.Unmarshal(rec.Body.Bytes(), &refused); err != nil || refused.Error != "bad_request" ||
			refused.Detail != "force needs the version it installs" || refused.DetailKey != "http.53e1be922753ea67" {
			t.Fatalf("fixed update refusal lost wire detail or explicit catalog key: %s (%v)", rec.Body, err)
		}
	}
	if rec := (call{path: "/v1/update/apply", body: `{"nonsense":1}`, headers: bearer(f.send)}).do(h); rec.Code != http.StatusBadRequest {
		t.Fatalf("an unknown field: %d %s", rec.Code, rec.Body)
	} else {
		var refused contract.Refusal
		if err := json.Unmarshal(rec.Body.Bytes(), &refused); err != nil || refused.Error != "bad_request" ||
			!strings.Contains(refused.Detail, "nonsense") || refused.DetailKey != "" {
			t.Fatalf("parser detail was mistaken for fixed copy: %s (%v)", rec.Body, err)
		}
	}
	// Installed without a service, a release install cannot restart.
	rec := (call{path: "/v1/update/apply", headers: bearer(f.send)}).do(h)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), updater.CodeNoService) {
		t.Fatalf("no service: %d %s", rec.Code, rec.Body)
	}
	// A pending update refuses a second one.
	install.WriteServiceFile(f.g.dir, install.ServiceFile{Supervisor: "systemd", Name: "x.service", Port: 1})
	os.MkdirAll(filepath.Join(f.g.dir, "update"), 0o700)
	os.WriteFile(filepath.Join(f.g.dir, "update", "pending.json"), []byte(`{"from":"v0.10.0","to":"v0.11.0"}`), 0o600)
	rec = (call{path: "/v1/update/apply", headers: map[string]string{"X-Clawdline-Orchestrator": f.machine, "Content-Type": "application/json"}}).do(h)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), updater.CodeUpdateInProgress) {
		t.Fatalf("in progress: %d %s", rec.Code, rec.Body)
	}
	// The CLI on this machine follows the update it started with the same
	// token it started it with.
	rec = (call{method: http.MethodGet, path: "/v1/update", headers: map[string]string{"X-Clawdline-Orchestrator": f.machine}}).do(h)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"install_kind":"release"`) {
		t.Fatalf("the machine reading its update: %d %s", rec.Code, rec.Body)
	}
	// And a daemon that is not a release install says so.
	plain := &Server{cfg: config.Config{Dir: t.TempDir()}, update: &updatecheck.Checker{Disabled: true}}
	plain.releaseUpdateOnce.Set(nil)
	rec = httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/v1/update/apply", nil)
	r = r.WithContext(context.WithValue(r.Context(), accessKey{}, access{machine: true}))
	plain.updateApplyRoute(rec, r)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), updater.CodeNotAReleaseInstall) {
		t.Fatalf("not a release install: %d %s", rec.Code, rec.Body)
	}
}

func TestSourceUpdateStatusIncludesRunningDevVersion(t *testing.T) {
	s := &Server{version: "v0.0.0-dev.abcdef1", update: updatecheck.New("")}
	s.releaseUpdateOnce.Set(nil)
	st := s.updateStatus()
	if st.Running.Version != s.version {
		t.Fatalf("running version = %q, want %q", st.Running.Version, s.version)
	}
}

func TestUpdateCheckerRetriesAfterTransientExecutableFailure(t *testing.T) {
	dir := t.TempDir()
	base := t.TempDir()
	layout := install.NewLayout(filepath.Join(base, "root"), filepath.Join(base, "bin"))
	versionDir := layout.ReleaseDir("v0.10.0")
	if err := os.MkdirAll(versionDir, 0o755); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(versionDir, "clawdline")
	if err := os.WriteFile(exe, []byte("bin"), 0o755); err != nil {
		t.Fatal(err)
	}

	origExe, origEnv := updateExecutablePath, updateDefaultEnv
	t.Cleanup(func() {
		updateExecutablePath = origExe
		updateDefaultEnv = origEnv
	})

	var exeCalls atomic.Int32
	updateExecutablePath = func() (string, error) {
		if exeCalls.Add(1) == 1 {
			return "", os.ErrPermission
		}
		return exe, nil
	}
	updateDefaultEnv = func(cfgDir string) (updater.Env, error) {
		return updater.Env{Layout: layout, StateDir: cfgDir}, nil
	}

	s := &Server{cfg: config.Config{Dir: dir}, update: &updatecheck.Checker{Disabled: true}}
	if rel := s.releaseUpdater(); rel != nil {
		t.Fatalf("first probe after transient os.Executable error = %v, want nil", rel)
	}
	rel := s.releaseUpdater()
	if rel == nil {
		t.Fatal("second probe should retry after transient error and resolve the release updater")
	}
	if got := s.releaseUpdater(); got != rel {
		t.Fatal("third probe should return the cached release updater")
	}
	if exeCalls.Load() != 2 {
		t.Fatalf("os.Executable calls = %d, want 2 (1 transient failure + 1 cached success)", exeCalls.Load())
	}
}

func TestRunUpdateCheckStartsReleaseRunnerAfterTransientProbeFailure(t *testing.T) {
	dir := t.TempDir()
	base := t.TempDir()
	layout := install.NewLayout(filepath.Join(base, "root"), filepath.Join(base, "bin"))
	relDir := layout.ReleaseDir("v0.10.0")
	if err := os.MkdirAll(filepath.Join(relDir, "dist"), 0o755); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(relDir, "clawdline")
	if err := os.WriteFile(exe, []byte("bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	commit := strings.Repeat("b", 40)
	if err := os.WriteFile(filepath.Join(relDir, "dist", "BUILD.json"), []byte(`{"stamp":"`+commit+`"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := layout.SwitchCurrent("v0.10.0"); err != nil {
		t.Fatal(err)
	}

	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("x"))
	m, _ := json.Marshal(release.Manifest{
		Version: "v0.11.0", Commit: commit, Channel: "stable",
		Artifacts: []release.Artifact{{OS: "linux", Arch: "amd64", Kind: release.KindDaemon, Name: "a.tar.gz", URL: "http://127.0.0.1:1/a.tar.gz", Size: 1, SHA256: hex.EncodeToString(sum[:])}},
	})
	sig, _ := json.Marshal([]release.Signature{release.Sign(m, priv)})
	var releaseHits atomic.Int32
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest/manifest.json":
			releaseHits.Add(1)
			_, _ = w.Write(m)
		case "/latest/manifest.sig.json":
			_, _ = w.Write(sig)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(host.Close)

	var hostedHits atomic.Int32
	hosted := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hostedHits.Add(1)
		_, _ = w.Write([]byte(`{"stamp":"` + strings.Repeat("f", 40) + `"}`))
	}))
	t.Cleanup(hosted.Close)

	origExe, origEnv, origRetry := updateExecutablePath, updateDefaultEnv, updateProbeRetryInterval
	t.Cleanup(func() {
		updateExecutablePath = origExe
		updateDefaultEnv = origEnv
		updateProbeRetryInterval = origRetry
	})
	updateProbeRetryInterval = 5 * time.Millisecond

	var exeCalls atomic.Int32
	updateExecutablePath = func() (string, error) {
		if exeCalls.Add(1) <= 2 {
			return "", os.ErrPermission
		}
		return filepath.Join(layout.Current, "clawdline"), nil
	}
	updateDefaultEnv = func(cfgDir string) (updater.Env, error) {
		return updater.Env{
			Layout: layout, StateDir: cfgDir, GOOS: "linux", GOARCH: "amd64",
			Keys: []ed25519.PublicKey{pub}, Client: host.Client(), Now: time.Now, ReleaseURL: host.URL + "/latest",
		}, nil
	}

	s := &Server{
		cfg:    config.Config{Dir: dir},
		update: &updatecheck.Checker{URL: hosted.URL, Running: func() contract.BuildStamp { return contract.BuildStamp{Stamp: commit} }},
	}

	// While probes fail transiently, update/apply returns 503 (retryable) rather than 409 not_a_release_install.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/update/apply", nil)
	req = req.WithContext(context.WithValue(req.Context(), accessKey{}, access{machine: true}))
	s.updateApplyRoute(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("apply during transient probe failure = %d %s, want 503", rec.Code, rec.Body)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.runUpdateCheck(ctx)
	}()

	deadline := time.Now().Add(3 * time.Second)
	for releaseHits.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done

	if releaseHits.Load() == 0 {
		t.Fatalf("release updater background check never started after transient probe failures (exeCalls=%d)", exeCalls.Load())
	}
	if hostedHits.Load() != 0 {
		t.Fatalf("hosted BUILD.json checker ran %d times on a release install", hostedHits.Load())
	}
}

func TestUpdateProbeTransientErrorNeverQueriesHostedAndDevReleaseReturns503(t *testing.T) {
	dir := t.TempDir()
	var hostedHits atomic.Int32
	hosted := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hostedHits.Add(1)
		_, _ = w.Write([]byte(`{"stamp":"` + strings.Repeat("f", 40) + `"}`))
	}))
	t.Cleanup(hosted.Close)

	origExe, origEnv := updateExecutablePath, updateDefaultEnv
	t.Cleanup(func() {
		updateExecutablePath = origExe
		updateDefaultEnv = origEnv
	})
	updateExecutablePath = func() (string, error) { return "", os.ErrPermission }

	s := &Server{
		cfg:     config.Config{Dir: dir},
		version: "v0.10.0-dev.abcdef1",
		update:  &updatecheck.Checker{URL: hosted.URL, Running: func() contract.BuildStamp { return contract.BuildStamp{Stamp: strings.Repeat("a", 40)} }},
	}

	st := s.updateStatus()
	if st.State != contract.UpdateStateUnknown || st.Error == "" {
		t.Fatalf("updateStatus during transient error = %+v, want unknown with error", st)
	}
	fresh := s.freshUpdateStatus(context.Background())
	if fresh.State != contract.UpdateStateUnknown || fresh.Error == "" {
		t.Fatalf("freshUpdateStatus during transient error = %+v, want unknown with error", fresh)
	}
	if hostedHits.Load() != 0 {
		t.Fatalf("hosted BUILD.json was queried %d times during transient probe failure", hostedHits.Load())
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/update/dev-release", nil)
	req = req.WithContext(context.WithValue(req.Context(), accessKey{}, access{machine: true}))
	s.updateDevReleaseRoute(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("dev-release during transient probe failure = %d %s, want 503", rec.Code, rec.Body)
	}
}

func TestUpdateProbePermanentMissingHomeFallsBackToHostedAnd409(t *testing.T) {
	dir := t.TempDir()
	var hostedHits atomic.Int32
	hosted := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hostedHits.Add(1)
		_, _ = w.Write([]byte(`{"stamp":"` + strings.Repeat("a", 40) + `"}`))
	}))
	t.Cleanup(hosted.Close)

	origExe, origEnv := updateExecutablePath, updateDefaultEnv
	t.Cleanup(func() {
		updateExecutablePath = origExe
		updateDefaultEnv = origEnv
	})
	updateExecutablePath = func() (string, error) { return "/usr/local/bin/clawdline", nil }
	var envCalls atomic.Int32
	updateDefaultEnv = func(cfgDir string) (updater.Env, error) {
		envCalls.Add(1)
		return updater.Env{}, install.ErrNoHomeDir
	}

	s := &Server{
		cfg:    config.Config{Dir: dir},
		update: &updatecheck.Checker{URL: hosted.URL, Running: func() contract.BuildStamp { return contract.BuildStamp{Stamp: strings.Repeat("a", 40)} }},
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.runUpdateCheck(ctx)
	}()
	deadline := time.Now().Add(3 * time.Second)
	for hostedHits.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done

	if hostedHits.Load() == 0 {
		t.Fatal("runUpdateCheck did not fall back to hosted checker when HOME is unset")
	}
	if envCalls.Load() != 1 {
		t.Fatalf("DefaultEnv calls = %d, want 1 (latched permanent missing HOME)", envCalls.Load())
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/update/apply", nil)
	req = req.WithContext(context.WithValue(req.Context(), accessKey{}, access{machine: true}))
	s.updateApplyRoute(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("apply with missing HOME = %d %s, want 409 not_a_release_install", rec.Code, rec.Body)
	}
}

type deadlineInspectRoundTripper struct {
	base    http.RoundTripper
	onCheck func(remaining time.Duration)
}

func (rt deadlineInspectRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	if deadline, ok := r.Context().Deadline(); ok && rt.onCheck != nil {
		rt.onCheck(time.Until(deadline))
	}
	return rt.base.RoundTrip(r)
}

func TestFreshUpdateStatusSignedReleaseKeepsDefaultBudgetUnderHostedOverride(t *testing.T) {
	origOverrides := capacityOverrides
	capacityOverrides = func() ([]capacity.Resolved, []string) {
		return capacity.Resolve(capacity.Register(), capacity.UpdateFetchTimeoutSeconds+"=1")
	}
	t.Cleanup(func() { capacityOverrides = origOverrides })
	if got := CapacityLimit(capacity.UpdateFetchTimeoutSeconds); got != 1 {
		t.Fatalf("CapacityLimit(%s) = %d, want 1", capacity.UpdateFetchTimeoutSeconds, got)
	}

	s, hostedHits, _ := releaseUpdateServer(t, t.TempDir(), "v0.10.0")
	var observed atomic.Int64
	orig := s.releaseUpdate.Checker.Env.Client
	transport := orig.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	s.releaseUpdate.Checker.Env.Client = &http.Client{
		Transport: deadlineInspectRoundTripper{
			base: transport,
			onCheck: func(remaining time.Duration) {
				observed.CompareAndSwap(0, int64(remaining))
			},
		},
	}

	got := s.freshUpdateStatus(context.Background())
	if got.State != contract.UpdateStateCurrent {
		t.Fatalf("signed release fresh status = %+v, want current", got)
	}
	if hostedHits.Load() != 0 {
		t.Fatalf("signed release check touched hosted BUILD.json %d times", hostedHits.Load())
	}
	if time.Duration(observed.Load()) < 5*time.Second {
		t.Fatalf("signed release manifest deadline = %v, want fixed default budget (~10s), not hosted 1s override", time.Duration(observed.Load()))
	}
}
