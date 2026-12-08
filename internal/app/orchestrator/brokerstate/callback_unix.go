//go:build darwin || linux

package brokerstate

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
)

// callbackSupported: this platform can stop a command's whole tree.
const CallbackSupported = true

// CallbackProcess is a started callback's wrapper.
type CallbackProcess struct {
	cmd  *exec.Cmd
	Pid  int
	Pgid int
}

// StartCallbackProcess starts r's command under the wrapper, as the leader of
// a new process group, with its output going straight to output.log — a file,
// not a pipe, so nothing it writes depends on this daemon staying alive — and
// holding run.lock, which every process it starts inherits.
//
// live is asked once the lock is held, and nothing is started unless it says
// the task is still live: the lock is the fence a settler takes too
// (tendCallback), so a task settled while this waited to start stays
// unstarted.
func StartCallbackProcess(r Record, files CallbackFiles, live func() error) (*CallbackProcess, error) {
	if err := outboxsvc.Outside(); err != nil {
		return nil, err
	}
	out, err := os.OpenFile(files.Log(), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	defer out.Close()
	lock, err := os.OpenFile(files.Lock(), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, errors.New("its run.lock is already held: " + err.Error())
	}
	if err := live(); err != nil {
		_ = syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
		return nil, err
	}
	// The attempt marker, durable before the command can exist. Without it
	// "no exit status and nobody holds the lock" is both "never started" and
	// "started, and died with the machine" — and a recovery that guessed
	// the first would run a deploy twice.
	if err := writeSynced(files.Attempt(), []byte(time.Now().UTC().Format(time.RFC3339Nano)+"\n")); err != nil {
		_ = syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
		return nil, errors.New("could not record the attempt: " + err.Error())
	}
	args := append([]string{"-c", callbackWrapper, "sh"}, r.Callback.Argv...)
	cmd := exec.Command("/bin/sh", args...)
	cmd.Dir = r.Callback.Dir
	cmd.Env = callbackEnviron(r)
	cmd.Stdin = nil
	cmd.Stdout = out
	cmd.Stderr = out
	// fd 3 in the command: the open lock. It is not close-on-exec there, so
	// every descendant that does not close it on purpose keeps the lock.
	cmd.ExtraFiles = []*os.File{lock}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		_ = syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
		return nil, err
	}
	// This process's copy of the lock and the log are closed by the defers;
	// the lock stays held by the open file the command inherited.
	return &CallbackProcess{cmd: cmd, Pid: cmd.Process.Pid, Pgid: cmd.Process.Pid}, nil
}

// callbackEnviron is the command's whole environment: what the caller handed
// over (minus any CLAWDLINE_*), the accepting daemon's fixed target settings,
// and the callback's own id and directory.
func callbackEnviron(r Record) []string {
	merged := map[string]string{}
	for k, v := range r.Callback.Env {
		if strings.HasPrefix(k, "CLAWDLINE_") {
			continue
		}
		merged[k] = v
	}
	for k, v := range botsvc.FilterCallbackDaemonEnv(r.Callback.DaemonEnv) {
		merged[k] = v
	}
	env := make([]string, 0, len(merged)+8)
	for k, v := range merged {
		env = append(env, k+"="+v)
	}
	if r.Callback.ScratchPath != "" {
		kept := env[:0]
		for _, entry := range env {
			if !strings.HasPrefix(entry, "TMPDIR=") {
				kept = append(kept, entry)
			}
		}
		env = kept
		env = append(env, "TMPDIR="+r.Callback.ScratchPath, "CLAWDLINE_SCRATCH_DIR="+r.Callback.ScratchPath,
			"XDG_CACHE_HOME="+r.Callback.CachePath, "npm_config_cache="+filepath.Join(r.Callback.CachePath, "npm"),
			"CLAWDLINE_ARTIFACT_DIR="+filepath.Join(r.Dir, "artifacts"))
	}
	goCache := r.Callback.CachePath
	if r.Callback.GoCachePath != "" {
		goCache = r.Callback.GoCachePath
		env = append(env, "GOMODCACHE="+filepath.Join(filepath.Dir(goCache), "go-mod"))
	}
	if goCache != "" {
		env = append(env, "GOCACHE="+goCache)
	}
	sort.Strings(env)
	env = append(env, "CLAWDLINE_CALLBACK_TASK_ID="+r.ID, "CLAWDLINE_CALLBACK_DIR="+r.Dir)
	if r.Root != nil {
		env = append(env, "CLAWDLINE_CALLBACK_ROOT_SESSION_ID="+r.Root.SessionID)
	}
	return env
}

// Wait reaps the wrapper and says how it ended.
func (p *CallbackProcess) Wait() (*int, string) {
	err := p.cmd.Wait()
	st := p.cmd.ProcessState
	if st == nil {
		_ = err
		return nil, ""
	}
	if ws, ok := st.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return nil, ws.Signal().String()
	}
	code := st.ExitCode()
	if code < 0 {
		return nil, ""
	}
	return &code, ""
}

// LockHeld reports whether some process holds path's flock. A missing file is
// a lock nobody ever took.
func LockHeld(path string) (bool, error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer f.Close()
	err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return false, nil
}

// StopGroup stops the process group led by pgid: TERM, then KILL.
func StopGroup(pgid int, grace time.Duration) error {
	if err := outboxsvc.Outside(); err != nil {
		return err
	}
	if pgid == 0 {
		return fmt.Errorf("there is no process group to stop")
	}
	if err := syscall.Kill(-pgid, syscall.SIGTERM); err != nil && err != syscall.ESRCH {
		return err
	}
	deadline := time.Now().Add(grace)
	for time.Now().Before(deadline) {
		if syscall.Kill(-pgid, 0) != nil {
			return nil
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := syscall.Kill(-pgid, syscall.SIGKILL); err != nil && err != syscall.ESRCH {
		return err
	}
	return nil
}

// writeSynced writes path and its bytes to disk before it answers.
func writeSynced(path string, body []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(body); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	// And the directory entry, so the marker survives the power loss it is
	// there for.
	d, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// Fence takes path's flock without waiting, creating the file if it is not
// there, and answers the file holding it — nil when somebody else holds it.
// Held, it keeps a start from beginning (startCallbackProcess) while the
// holder decides the task.
func Fence(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		f.Close()
		return nil, nil
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// Unfence gives a fence back.
func Unfence(f *os.File) {
	if f != nil {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
	}
}

// SameGroup reports whether pid still leads process group pgid.
func SameGroup(pid, pgid int) bool {
	got, err := syscall.Getpgid(pid)
	return err == nil && got == pgid
}

// Signal zero observes a group without delivering a signal. A live group keeps
// its resources even when a descendant closed the inherited callback lock.
func CallbackGroupPresence(pgid int) string {
	if pgid <= 0 {
		return "unknown"
	}
	err := syscall.Kill(-pgid, syscall.Signal(0))
	if err == nil {
		return "present"
	}
	if errors.Is(err, syscall.ESRCH) {
		return "absent"
	}
	return "unknown"
}
