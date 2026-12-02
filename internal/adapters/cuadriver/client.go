package cuadriver

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	startupTimeout = 15 * time.Second
	callTimeout    = 60 * time.Second
	killTimeout    = 5 * time.Second
	startupPoll    = 50 * time.Millisecond
)

type Options struct {
	StateDir string
	// RuntimeDir optionally moves the private endpoint to a shorter directory.
	// If empty, the endpoint lives under StateDir.
	RuntimeDir string
	// AllowBesideExecutable enables the fallback only when the installed
	// candidate is absent. A corrupt installation stops launch.
	AllowBesideExecutable bool
}

type Client struct {
	opts     Options
	manifest releaseManifest
	target   string
	platform func() (Status, []string)
	callSlot chan struct{}
	mu       sync.Mutex
	current  *driverProcess
}

type driverProcess struct {
	cmd      *exec.Cmd
	stdin    io.WriteCloser
	lease    io.Closer
	endpoint string
	pidFile  string
	done     chan struct{}
	stopping bool
	waitErr  error
}

// New creates a lazy client. Use one client for the daemon's managed computer
// tools. Its private endpoint lease excludes another controller in the same
// runtime directory.
func New(opts Options) *Client {
	return &Client{
		opts: opts, manifest: pinnedRelease(), target: currentTarget(),
		platform: inspectPlatform, callSlot: make(chan struct{}, 1),
	}
}

// QuarantineKill closes stdin, kills the current process and waits for it to
// be reaped. If the wait expires, future calls remain fenced until it exits.
func (c *Client) QuarantineKill(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, killTimeout)
	defer cancel()
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.current
	if p == nil {
		return nil
	}
	if !p.stopping {
		p.stopping = true
		p.stdin.Close()
	}
	if err := p.cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return fmt.Errorf("%w: terminate driver: %v", ErrDriverUnavailable, err)
	}
	select {
	case <-p.done:
	default:
		select {
		case <-p.done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	c.current = nil
	return p.cleanup()
}

func (p *driverProcess) exitError() error {
	if p.waitErr != nil {
		return fmt.Errorf("%w: driver exited: %v", ErrDriverUnavailable, p.waitErr)
	}
	return fmt.Errorf("%w: driver exited", ErrDriverUnavailable)
}

func (c *Client) process(ctx context.Context) (*driverProcess, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if p := c.current; p != nil {
		select {
		case <-p.done:
			c.current = nil
			if err := p.cleanup(); err != nil {
				return nil, err
			}
		default:
			if p.stopping {
				return nil, ErrDriverBusy
			}
			return p, nil
		}
	}
	p, err := c.spawn(ctx)
	if err != nil {
		return nil, err
	}
	c.current = p
	return p, nil
}

func (c *Client) spawn(ctx context.Context) (*driverProcess, error) {
	status, platformEnv := c.platform()
	target, known := c.manifest.Targets[c.target]
	if !status.Supported || !known {
		return nil, fmt.Errorf("%w: %s", ErrPlatformUnsupported, status.SessionKind)
	}

	bin, err := privateDirectory(c.opts.StateDir, driverBinDirName)
	if err != nil {
		return nil, err
	}
	installLock, err := lockFile(filepath.Join(bin, ".cua-driver-install.lock"))
	if err != nil {
		return nil, err
	}
	defer installLock.Close()
	executable, err := c.executable(ctx, bin, target)
	if err != nil {
		return nil, err
	}

	runtimeDir := c.opts.RuntimeDir
	if runtimeDir == "" {
		runtimeDir = c.opts.StateDir
	}
	dir, err := privateDirectory(runtimeDir, "cua")
	if err != nil {
		return nil, err
	}
	lease, err := lockFile(filepath.Join(dir, "owner.lock"))
	if err != nil {
		return nil, err
	}
	p, err := startProcess(ctx, dir, executable, lease, platformEnv)
	if err != nil {
		lease.Close()
	}
	return p, err
}

func (c *Client) executable(ctx context.Context, bin string, target releaseTarget) (string, error) {
	record := recordFor(c.manifest, c.target, target)
	p, err := verifyInstallation(ctx, bin, record, target.Files, false)
	if !errors.Is(err, ErrDriverMissing) || !c.opts.AllowBesideExecutable {
		return p, err
	}
	current, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("%w: locate host executable: %v", ErrDriverIntegrityFailed, err)
	}
	return verifyInstallation(ctx, filepath.Dir(current), record, target.Files, true)
}

// Installed reports whether the pinned driver's executable is present where
// a launch would look for it. It neither starts the driver nor verifies its
// digests, so it never prompts for an operating-system permission; a corrupt
// installation still counts as installed and fails on launch.
func (c *Client) Installed() bool {
	target, known := c.manifest.Targets[c.target]
	if !known || len(target.Files) == 0 {
		return false
	}
	if c.opts.StateDir != "" && primaryPresent(filepath.Join(c.opts.StateDir, driverBinDirName), target.Files) {
		return true
	}
	if !c.opts.AllowBesideExecutable {
		return false
	}
	current, err := os.Executable()
	return err == nil && primaryPresent(filepath.Dir(current), target.Files)
}

func startProcess(ctx context.Context, dir, executable string, lease io.Closer, platformEnv []string) (*driverProcess, error) {
	endpoint, err := prepareEndpoint(ctx, dir)
	if err != nil {
		return nil, err
	}
	pidFile := filepath.Join(dir, "cua.pid")
	if err := removePIDFile(pidFile); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cmd := exec.Command(executable, "serve", "--socket", endpoint, "--pid-file", pidFile)
	cmd.Env = driverEnvironment(os.Environ(), platformEnv)
	setProcessAttributes(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		stdin.Close()
		return nil, fmt.Errorf("%w: start driver: %v", ErrDriverUnavailable, err)
	}
	p := &driverProcess{cmd: cmd, stdin: stdin, lease: lease, endpoint: endpoint, pidFile: pidFile, done: make(chan struct{})}
	go func() {
		// Wait owns all reaping. Closing done publishes the exit to every caller.
		p.waitErr = cmd.Wait()
		close(p.done)
	}()
	return p, nil
}

func (p *driverProcess) cleanup() error {
	p.stdin.Close()
	return errors.Join(cleanupEndpoint(p.endpoint), removePIDFile(p.pidFile), p.lease.Close())
}

func removePIDFile(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%w: driver PID path is not a regular file", ErrDriverIntegrityFailed)
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func driverEnvironment(inherited, platform []string) []string {
	env := make([]string, 0, len(inherited)+len(platform)+6)
	for _, pair := range inherited {
		key, _, _ := strings.Cut(pair, "=")
		key = strings.ToUpper(key)
		if strings.HasPrefix(key, "CUA_DRIVER_") || strings.HasPrefix(key, "DYLD_") || strings.HasPrefix(key, "LD_") {
			continue
		}
		env = append(env, pair)
	}
	env = append(env,
		"CUA_DRIVER_EMBEDDED=1",
		"CUA_DRIVER_PARENT_LIVENESS_STDIN=1",
		"CUA_DRIVER_RS_TELEMETRY_ENABLED=0",
		"CUA_DRIVER_RS_UPDATE_CHECK=0",
		"CUA_DRIVER_RS_PERMISSIONS_GATE=0",
		"CUA_DRIVER_EMBEDDED_HOST_PID="+strconv.Itoa(os.Getpid()),
	)
	return append(env, platform...)
}
