package daemon

import (
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/skillfile"
	"github.com/sainteye/clawdline/internal/contract"
)

// SkillInstallAdapter adapts internal/adapters/skillfile to httptransport.SkillInstallPort.
type SkillInstallAdapter struct {
	stateDir string
}

func NewSkillInstallAdapter(stateDir string) *SkillInstallAdapter {
	return &SkillInstallAdapter{stateDir: stateDir}
}

func (a *SkillInstallAdapter) targets() ([]skillfile.Paths, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	return skillfile.Targets(skillfile.Paths{
		Home:     home,
		StateDir: a.stateDir,
		// The Swift app's settings directory, spelled as that app always spelled it.
		Foreign: []string{filepath.Join(home, ".config", "clawdline")},
	}), nil
}

func (a *SkillInstallAdapter) ReadTargets(stub []byte) ([]contract.SkillTarget, error) {
	targets, err := a.targets()
	if err != nil {
		return nil, err
	}
	out := make([]contract.SkillTarget, 0, len(targets))
	for _, p := range targets {
		out = append(out, readSkillTarget(p, stub))
	}
	return out, nil
}

// InstallTargets re-reads each target before writing. By default only missing
// or stale Clawdline stubs are touched; when replace is true, changed or other
// targets are backed up and replaced as well, while unreadable targets are
// always left untouched. Callers serialize calls under Server.skillMu.
func (a *SkillInstallAdapter) InstallTargets(stub []byte, now time.Time, replace bool) ([]contract.SkillTarget, error) {
	targets, err := a.targets()
	if err != nil {
		return nil, err
	}
	out := make([]contract.SkillTarget, 0, len(targets))
	for _, p := range targets {
		before := readSkillTarget(p, stub)
		outcome := "skipped"
		backupPath := ""
		shouldInstall := before.State == string(skillfile.StateMissing) || before.State == string(skillfile.StateStale)
		if replace && (before.State == string(skillfile.StateChanged) || before.State == string(skillfile.StateOther)) {
			shouldInstall = true
		}
		if shouldInstall {
			var (
				done skillfile.Installation
				err  error
			)
			if replace {
				done, err = skillfile.InstallReplace(p, stub, now)
			} else {
				done, err = skillfile.Install(p, stub, now)
			}
			switch {
			case err == nil:
				outcome = string(done.Outcome)
				backupPath = done.BackupPath
			case errors.Is(err, skillfile.ErrChanged):
				outcome = "skipped"
			default:
				outcome = "failed"
			}
		}
		after := readSkillTarget(p, stub)
		after.Outcome = outcome
		after.BackupPath = backupPath
		out = append(out, after)
	}
	return out, nil
}

func skillAssistant(p skillfile.Paths) string {
	if p.Target == skillfile.TargetAgents {
		return "codex"
	}
	return "claude"
}

func skillTargetPath(p skillfile.Paths) string {
	if p.Target == skillfile.TargetAgents {
		return skillfile.AgentsStubPath(p.Home)
	}
	return skillfile.StubPath(p.Home)
}

func readSkillTarget(p skillfile.Paths, stub []byte) contract.SkillTarget {
	out := contract.SkillTarget{Assistant: skillAssistant(p), Path: skillTargetPath(p), State: "unreadable"}
	if state, err := skillfile.Status(p, stub); err == nil {
		out.State = string(state)
	}
	return out
}
