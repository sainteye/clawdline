//go:build darwin || linux

package shellenv

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/sainteye/clawdline/internal/app/ports"
)

const probeMarker = "CLAWDLINE_SHELL_PATH"

func (r *Resolver) load(ctx context.Context, previous sample) sample {
	start := time.Now()
	env, shell := r.machine.LoginEnvironment(ctx)
	home := envValue(env, "HOME")
	family := filepath.Base(shell)
	configDir := r.configDir(family)
	fingerprint := configFingerprint(shell, home, configDir, previous.configDir)
	if start.Sub(previous.at) < CacheSecondsLimit*time.Second && fingerprint == previous.fingerprint {
		return previous
	}
	result := runProbe(ctx, shell, family, home, configDir, env)
	resultFingerprint := fingerprint
	if result.configDir != previous.configDir {
		resultFingerprint = configFingerprint(shell, home, configDir, result.configDir)
	}
	return sample{probe: result, fingerprint: resultFingerprint, at: time.Now(), elapsed: time.Since(start)}
}

func envValue(env []string, name string) string {
	for _, value := range env {
		if key, v, _ := strings.Cut(value, "="); key == name {
			return v
		}
	}
	return ""
}

func (r *Resolver) configDir(family string) string {
	var key string
	switch family {
	case "zsh":
		key = "ZDOTDIR"
	case "fish":
		key = "XDG_CONFIG_HOME"
	default:
		return ""
	}
	getenv := r.machine.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	if dir := getenv(key); filepath.IsAbs(dir) {
		return dir
	}
	return ""
}

func configFingerprint(shell, home, configDir, effectiveDir string) [32]byte {
	hash := sha256.New()
	stat := func(path string) {
		info, err := os.Stat(path)
		if err != nil {
			fmt.Fprintf(hash, "%q missing\n", path)
			return
		}
		fmt.Fprintf(hash, "%q %d %d %d\n", path, info.ModTime().UnixNano(), info.Size(), info.Mode())
	}
	stat(shell)
	switch filepath.Base(shell) {
	case "zsh":
		for _, name := range []string{".zshenv", ".zprofile", ".zshrc", ".zlogin", ".zlogout"} {
			for _, dir := range []string{home, configDir, effectiveDir} {
				if filepath.IsAbs(dir) {
					stat(filepath.Join(dir, name))
				}
			}
			stat(filepath.Join("/etc", name[1:]))
			stat(filepath.Join("/etc/zsh", name[1:]))
		}
	case "bash", "sh":
		for _, name := range []string{".profile", ".bash_profile", ".bash_login", ".bashrc", ".bash_logout"} {
			stat(filepath.Join(home, name))
		}
		for _, path := range []string{"/etc/profile", "/etc/profile.d", "/etc/bashrc", "/etc/bash.bashrc"} {
			stat(path)
		}
	case "fish":
		if configDir == "" {
			configDir = filepath.Join(home, ".config")
		}
		for _, dir := range []string{filepath.Join(configDir, "fish"), "/etc/fish", "/usr/share/fish", "/usr/local/share/fish", "/opt/homebrew/share/fish"} {
			stat(filepath.Join(dir, "config.fish"))
			for _, name := range []string{"conf.d", "vendor_conf.d"} {
				path := filepath.Join(dir, name)
				stat(path)
				for _, script := range fishScripts(path) {
					stat(filepath.Join(path, script))
				}
			}
		}
		stat(filepath.Join(configDir, "fish", "fish_variables"))
	}
	var digest [32]byte
	hash.Sum(digest[:0])
	return digest
}

func fishScripts(dir string) []string {
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return nil
	}
	f, err := os.Open(dir)
	if err != nil {
		return nil
	}
	defer f.Close()
	entries, _ := f.Readdirnames(FishConfigEntriesLimit)
	sort.Strings(entries)
	return entries
}

type probeOutput struct {
	bytes.Buffer
	overflow bool
}

func (b *probeOutput) Write(p []byte) (int, error) {
	n := len(p)
	if room := ProbeBytesLimit - b.Len(); len(p) > room {
		b.overflow = true
		p = p[:room]
	}
	_, _ = b.Buffer.Write(p)
	return n, nil
}

func runProbe(ctx context.Context, shell, family, home, configDir string, env []string) probe {
	if !filepath.IsAbs(home) || !filepath.IsAbs(shell) {
		return probe{state: ports.BotShellMissing}
	}
	const frame = "printf '\\0%s\\0%s\\0%s\\0%s\\0' " + probeMarker + ` "$PATH" `
	var script string
	switch family {
	case "zsh":
		script = frame + `"${ZDOTDIR-}" ` + probeMarker
		if configDir != "" {
			env = append(env, "ZDOTDIR="+configDir)
		}
	case "fish":
		script = frame + `"" ` + probeMarker
		if configDir != "" {
			env = append(env, "XDG_CONFIG_HOME="+configDir)
		}
	case "bash", "sh":
		script = frame + `"" ` + probeMarker
	default:
		return probe{state: ports.BotShellUnsupported}
	}
	cmd := exec.CommandContext(ctx, shell, "-i", "-l", "-c", script)
	cmd.Dir = home
	for _, value := range env {
		if !strings.HasPrefix(value, "SSH_AUTH_SOCK=") {
			cmd.Env = append(cmd.Env, value)
		}
	}
	cmd.Env = append(cmd.Env, "TERM=dumb")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil && err != syscall.ESRCH {
			return err
		}
		return os.ErrProcessDone
	}
	stdout, err := captureProbeOutput(ctx, cmd)
	result := probe{bytes: int64(stdout.Len())}
	switch {
	case ctx.Err() != nil:
		result.state = ports.BotShellTimeout
	case errors.Is(err, os.ErrNotExist):
		result.state = ports.BotShellMissing
	case err != nil:
		result.state = ports.BotShellExitFailed
	case stdout.overflow:
		result.state = ports.BotShellInvalid
	default:
		result.path, result.configDir = parsePath(stdout.Bytes())
		result.state = ports.BotShellInvalid
		if result.path != "" {
			result.state = ports.BotShellReady
		}
	}
	return result
}

func captureProbeOutput(ctx context.Context, cmd *exec.Cmd) (probeOutput, error) {
	var stdout probeOutput
	reader, writer, err := os.Pipe()
	if err != nil {
		return stdout, err
	}
	defer reader.Close()
	cmd.Stdout = writer
	err = cmd.Start()
	_ = writer.Close()
	if err != nil {
		return stdout, err
	}
	stop := context.AfterFunc(ctx, func() { _ = reader.Close() })
	defer stop()
	copied := make(chan error, 1)
	go func() {
		_, err := io.Copy(&stdout, reader)
		copied <- err
	}()
	waitErr := cmd.Wait()
	copyErr := <-copied
	return stdout, errors.Join(waitErr, copyErr)
}

func parsePath(data []byte) (path, configDir string) {
	marker := []byte("\x00" + probeMarker + "\x00")
	before, after, found := bytes.Cut(data, marker)
	if !found {
		return "", ""
	}
	fields, _, found := bytes.Cut(after, marker)
	if !found || bytes.Contains(before, []byte{0}) {
		return "", ""
	}
	value, dir, found := bytes.Cut(fields, []byte{0})
	if !found || bytes.Contains(dir, []byte{0}) {
		return "", ""
	}
	var paths []string
	for _, part := range filepath.SplitList(string(value)) {
		if filepath.IsAbs(part) {
			paths = append(paths, part)
		}
	}
	if filepath.IsAbs(string(dir)) {
		configDir = string(dir)
	}
	return strings.Join(paths, string(os.PathListSeparator)), configDir
}
