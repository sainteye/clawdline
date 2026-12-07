package dispatchsvc

import (
	"os"
	"path/filepath"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
)

func (b *Service) TrustClaudeProject(dir string) error {
	if b.host.Launch == nil {
		return nil
	}
	return b.host.Launch.TrustClaudeProject(dir)
}

// Claude Code 2.1.326 and later ask for workspace trust on --add-dir, which
// can also load configuration from that directory. This task's directory only
// supplies files, so pass it as a per-launch additionalDirectories setting.
// Leave other or redirected directories to Claude Code's trust dialog.
func (b *Service) claudeTaskDirectory(id string) string {
	if !filepath.IsAbs(b.tasks.Dir) || brokerstate.TaskRoot(b.tasks.Resources.Tasks) != filepath.Join(b.tasks.Dir, "tasks") {
		return ""
	}
	state, err := filepath.EvalSymlinks(b.tasks.Dir)
	if err != nil {
		return ""
	}
	root := filepath.Join(state, "tasks")
	for _, dir := range []string{root, filepath.Join(root, id)} {
		if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
			return ""
		}
	}
	return filepath.Join(root, id)
}
