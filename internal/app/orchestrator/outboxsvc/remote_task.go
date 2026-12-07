package outboxsvc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/domain/agenthandoff"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// RemoteTaskHost opens and briefs a Session using the local terminal ports.
type RemoteTaskHost struct {
	WriteBrief func(path string, data []byte) error
	Open       func(ctx context.Context, projectDir, taskID, assistant, readDir string) (terminalID string, err error)
	Wait       func(ctx context.Context, terminalID, assistant string) error
	Type       func(ctx context.Context, terminalID, text string) error
}

// OpenRemoteTask prepares a local brief and opens its assigned Session.
// The caller has claimed the peer receipt.
func OpenRemoteTask(ctx context.Context, stateDir, taskID, projectDir string,
	body agenthandoff.TaskBody, host RemoteTaskHost) (terminalID string, err error) {
	if !model.IsTaskID(taskID) || stateDir == "" || !filepath.IsAbs(projectDir) || !session.KnownAssistant(body.Assistant) ||
		strings.TrimSpace(body.Title) == "" || strings.TrimSpace(body.Instructions) == "" {
		return "", errors.New("remote_task_invalid")
	}
	// The sender's opaque ID never becomes a path component. The brief is a
	// local, private file and its directory is what this Agent may read.
	digest := sha256.Sum256([]byte(taskID))
	dir := filepath.Join(stateDir, "remote-tasks", hex.EncodeToString(digest[:]))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	brief := filepath.Join(dir, "TASK.md")
	content := "# " + body.Title + "\n\n" + body.Instructions +
		"\n\nTask ID: `" + taskID + "`. The source Agent owns the final report.\n"
	if err := host.WriteBrief(brief, []byte(content)); err != nil {
		return "", err
	}
	terminal, err := host.Open(ctx, projectDir, taskID, body.Assistant, dir)
	if err != nil {
		return "", err
	}
	if err := host.Wait(ctx, terminal, body.Assistant); err != nil {
		return "", err
	}
	if err := host.Type(ctx, terminal,
		"Read the remote task brief at "+brief+" and carry it out. The source Agent owns the final report to the person."); err != nil {
		return "", err
	}
	return terminal, nil
}
