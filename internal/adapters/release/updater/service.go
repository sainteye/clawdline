package updater

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/install"
)

// serviceCommandTimeout bounds one systemctl, systemd-run or launchctl.
const serviceCommandTimeout = 30 * time.Second

// unitName is the systemd unit without its suffix.
func unitName(s install.ServiceFile) string { return strings.TrimSuffix(s.Name, ".service") }

// SupervisorLabel is the supervisor's launchd label or systemd unit.
func SupervisorLabel(s install.ServiceFile) string {
	if s.Supervisor == "systemd" {
		return unitName(s) + "-update"
	}
	return s.Name + ".update"
}

// supervisorArgs is the old release's `update finish`, which supervises.
func (e Env) supervisorArgs(from string) []string {
	return []string{filepath.Join(e.Layout.ReleaseDir(from), "clawdline"), "update", "finish",
		"--state", e.StateDir, "--root", e.Layout.Root}
}

// startSupervisor starts `update finish` from the old release, outside the
// service's own job, so that restarting the service does not stop it and a
// supervisor that dies is started again.
func (e Env) startSupervisor(ctx context.Context, s install.ServiceFile, from string) error {
	ctx, cancel := context.WithTimeout(ctx, serviceCommandTimeout)
	defer cancel()
	args := e.supervisorArgs(from)
	label := SupervisorLabel(s)
	switch s.Supervisor {
	case "systemd":
		// A unit of the same name left failed from an earlier update would
		// refuse the new one.
		_, _ = e.Run(ctx, "systemctl", "--user", "reset-failed", label+".service")
		run := []string{"--user", "--unit", label, "--collect", "-p", "Restart=on-failure", "-p", "RestartSec=5"}
		for _, k := range sortedKeys(e.SupervisorEnv) {
			run = append(run, "--setenv="+k+"="+e.SupervisorEnv[k])
		}
		if _, err := e.Run(ctx, "systemd-run", append(run, args...)...); err != nil {
			return fail(CodeSupervisorFailed, "%v", err)
		}
		return nil
	case "launchd":
		plist := filepath.Join(e.UpdateDir(), label+".plist")
		if err := os.WriteFile(plist, []byte(e.supervisorPlist(label, args)), 0o600); err != nil {
			return fail(CodeSupervisorFailed, "%v", err)
		}
		// One left loaded from an earlier update is replaced.
		_, _ = e.Run(ctx, "launchctl", "bootout", s.Domain+"/"+label)
		if _, err := e.Run(ctx, "launchctl", "bootstrap", s.Domain, plist); err != nil {
			return fail(CodeSupervisorFailed, "%v", err)
		}
		return nil
	}
	return fail(CodeNoService, "service.json names supervisor %q", s.Supervisor)
}

// supervisorPlist is a one-shot LaunchAgent: started at load, started again
// whenever it exits unsuccessfully, left alone once it exits 0.
func (e Env) supervisorPlist(label string, args []string) string {
	var b strings.Builder
	esc := html.EscapeString
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>` + esc(label) + `</string>
  <key>ProgramArguments</key>
  <array>
`)
	for _, a := range args {
		b.WriteString("    <string>" + esc(a) + "</string>\n")
	}
	b.WriteString(`  </array>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key>
  <dict><key>SuccessfulExit</key><false/></dict>
  <key>ThrottleInterval</key><integer>5</integer>
  <key>StandardOutPath</key><string>` + esc(filepath.Join(e.UpdateDir(), "supervisor.log")) + `</string>
  <key>StandardErrorPath</key><string>` + esc(filepath.Join(e.UpdateDir(), "supervisor.log")) + `</string>
`)
	if len(e.SupervisorEnv) > 0 {
		b.WriteString("  <key>EnvironmentVariables</key>\n  <dict>\n")
		for _, k := range sortedKeys(e.SupervisorEnv) {
			b.WriteString("    <key>" + esc(k) + "</key><string>" + esc(e.SupervisorEnv[k]) + "</string>\n")
		}
		b.WriteString("  </dict>\n")
	}
	b.WriteString("</dict>\n</plist>\n")
	return b.String()
}

// endSupervisor unloads the supervisor job once the update is settled.
// Under launchd this stops the calling process, so it is the last thing
// `update finish` does.
func (e Env) endSupervisor(ctx context.Context, s install.ServiceFile) {
	if s.Supervisor != "launchd" {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, serviceCommandTimeout)
	defer cancel()
	label := SupervisorLabel(s)
	os.Remove(filepath.Join(e.UpdateDir(), label+".plist"))
	_, _ = e.Run(ctx, "launchctl", "bootout", s.Domain+"/"+label)
}

// restartService restarts the daemon's service, whichever binary `current`
// now names.
func (e Env) restartService(ctx context.Context, s install.ServiceFile) error {
	ctx, cancel := context.WithTimeout(ctx, serviceCommandTimeout)
	defer cancel()
	var err error
	switch s.Supervisor {
	case "systemd":
		_, err = e.Run(ctx, "systemctl", "--user", "restart", s.Name)
	case "launchd":
		name, _ := e.Layout.CurrentRelease()
		target := e.Layout.ServiceExecutable(name)
		// Older test/installation records without a plist location keep their
		// existing supervisor command. setup always records the owned path.
		if s.File != "" {
			body, readErr := os.ReadFile(s.File)
			if readErr != nil {
				return readErr
			}
			updated, changed, changeErr := install.RenameLaunchdExecutable(body, []string{e.Layout.ServiceBin, e.Layout.LegacyServiceBin(), filepath.Join(e.Layout.Current, "clawdline")}, target)
			if changeErr != nil {
				return changeErr
			}
			if changed {
				info, statErr := os.Stat(s.File)
				if statErr != nil {
					return statErr
				}
				temporary := s.File + ".new"
				if writeErr := os.WriteFile(temporary, updated, info.Mode().Perm()); writeErr != nil {
					return writeErr
				}
				if renameErr := os.Rename(temporary, s.File); renameErr != nil {
					_ = os.Remove(temporary)
					return renameErr
				}
				// A failed candidate bootstrap may already have left the job
				// unloaded. The following bootstrap and health check decide
				// whether the selected service actually starts.
				_, _ = e.Run(ctx, "launchctl", "bootout", s.Domain+"/"+s.Name)
				return e.bootstrapService(ctx, s)
			}
		}
		// A previous migration may have removed the job even though both
		// releases use the same executable. kickstart cannot register a job.
		if s.File != "" {
			if _, probeErr := e.Run(ctx, "launchctl", "print", s.Domain+"/"+s.Name); probeErr != nil {
				return e.bootstrapService(ctx, s)
			}
		}
		_, err = e.Run(ctx, "launchctl", "kickstart", "-k", s.Domain+"/"+s.Name)
	default:
		err = fmt.Errorf("unknown supervisor %q", s.Supervisor)
	}
	return err
}

// bootstrapService waits for an unloaded launchd job to finish retiring.
// bootout returning does not guarantee that an immediate bootstrap succeeds.
// The existing service-command deadline bounds all attempts together.
func (e Env) bootstrapService(ctx context.Context, s install.ServiceFile) error {
	poll := e.Poll
	if poll <= 0 {
		poll = time.Second
	}
	var last error
	for {
		if err := ctx.Err(); err != nil {
			if last != nil {
				return fmt.Errorf("%w: %v", err, last)
			}
			return err
		}
		_, err := e.Run(ctx, "launchctl", "bootstrap", s.Domain, s.File)
		if err == nil {
			// App-bound plists use RunAtLoad=false and KeepAlive={Crashed:true},
			// so bootstrap registers the job without starting it. kickstart
			// without -k starts a dormant job and is a no-op when RunAtLoad
			// already launched it.
			_, err = e.Run(ctx, "launchctl", "kickstart", s.Domain+"/"+s.Name)
			return err
		}
		last = err
		timer := time.NewTimer(poll)
		select {
		case <-ctx.Done():
			timer.Stop()
			return fmt.Errorf("%w: %v", ctx.Err(), err)
		case <-timer.C:
		}
	}
}

// waitHealthy asks the daemon on s.Port until it serves its console and
// names commit, for at most HealthWaitSecondsLimit.
func (e Env) waitHealthy(ctx context.Context, s install.ServiceFile, want Served) error {
	return e.waitHealthyUnless(ctx, s, want, nil)
}

// errSettledElsewhere is waitHealthyUnless giving up the wait because
// another process settled the update meanwhile.
var errSettledElsewhere = errors.New("the update was settled by another process")

// waitHealthyUnless is waitHealthy that stops as soon as settled answers
// true: the new release's boot guard can give the update up while the
// supervisor still waits for it, and what it decided stands.
func (e Env) waitHealthyUnless(ctx context.Context, s install.ServiceFile, want Served, settled func() bool) error {
	// The local token, as tools/deploy-linux-user.sh reads BUILD.json: the
	// console's files answer a bearer, not the orchestrator header.
	token, _ := os.ReadFile(filepath.Join(e.StateDir, "local-token"))
	check := e.Health
	if check == nil {
		check = e.httpHealth
	}
	wait := HealthWaitSecondsLimit * time.Second
	if e.HealthWait > 0 && e.HealthWait < wait {
		wait = e.HealthWait
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	poll := e.Poll
	if poll <= 0 {
		poll = time.Second
	}
	last := errors.New("no answer yet")
	for {
		if settled != nil && settled() {
			return errSettledElsewhere
		}
		if err := check(ctx, s.Port, strings.TrimSpace(string(token)), want); err == nil {
			if settled != nil && settled() {
				return errSettledElsewhere
			}
			return nil
		} else {
			last = err
		}
		if settled != nil && settled() {
			return errSettledElsewhere
		}
		select {
		case <-ctx.Done():
			return fail(CodeHealthTimeout, "the daemon on port %d did not come up as %s within %s: %v",
				s.Port, want, wait, last)
		case <-time.After(poll):
		}
	}
}

// Served is the release a restarted daemon must be serving.
type Served struct {
	Commit  string
	Version string
}

func (s Served) String() string {
	if s.Version != "" {
		return s.Version + " (" + short(s.Commit) + ")"
	}
	return short(s.Commit)
}

// httpHealth is GET / answering 200 and the token-authenticated
// /BUILD.json naming the release. /v1/health alone is not enough: it answers
// before the console is served. The version is compared too: two releases
// built from one commit (a release candidate and its final) differ only there.
func (e Env) httpHealth(ctx context.Context, port int, token string, want Served) error {
	base := "http://127.0.0.1:" + strconv.Itoa(port)
	c := &http.Client{Timeout: 5 * time.Second}
	ask := func(path string) ([]byte, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
		if err != nil {
			return nil, err
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := c.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("GET %s answered %d", path, resp.StatusCode)
		}
		return body, nil
	}
	if _, err := ask("/"); err != nil {
		return err
	}
	body, err := ask("/BUILD.json")
	if err != nil {
		return err
	}
	var b struct {
		Stamp   string `json:"stamp"`
		Version string `json:"version"`
	}
	if err := json.Unmarshal(body, &b); err != nil {
		return fmt.Errorf("BUILD.json: %v", err)
	}
	// A release whose BUILD.json could not be read is known only by its
	// console answering.
	if want.Commit != "" && !strings.EqualFold(strings.TrimSpace(b.Stamp), want.Commit) {
		return fmt.Errorf("the daemon serves %s, not %s", short(b.Stamp), want)
	}
	// A release built before BUILD.json carried its version is known by its
	// commit alone.
	if want.Version != "" && b.Version != "" && b.Version != want.Version {
		return fmt.Errorf("the daemon serves %s, not %s", b.Version, want)
	}
	return nil
}

func short(s string) string {
	if len(s) > 8 {
		return s[:8]
	}
	return s
}

func sortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
