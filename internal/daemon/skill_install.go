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
	paths    func() skillfile.Paths
}

func NewSkillInstallAdapter(stateDir string) *SkillInstallAdapter {
	return &SkillInstallAdapter{stateDir: stateDir}
}

// NewSkillInstallAdapterWithPaths constructs a SkillInstallAdapter using fixed paths (for tests).
func NewSkillInstallAdapterWithPaths(paths func() skillfile.Paths) *SkillInstallAdapter {
	return &SkillInstallAdapter{paths: paths}
}

func (a *SkillInstallAdapter) targets() ([]skillfile.Paths, error) {
	if a.paths != nil {
		return skillfile.Targets(a.paths()), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	return skillfile.Targets(skillfile.Paths{
		Home:     home,
		StateDir: a.stateDir,
		Foreign:  []string{filepath.Join(home, ".config", "clawdline")},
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

func (a *SkillInstallAdapter) InstallTargets(stub []byte, now time.Time) ([]contract.SkillTarget, error) {
	targets, err := a.targets()
	if err != nil {
		return nil, err
	}
	out := make([]contract.SkillTarget, 0, len(targets))
	for _, p := range targets {
		before := readSkillTarget(p, stub)
		outcome := "skipped"
		if before.State == string(skillfile.StateMissing) || before.State == string(skillfile.StateStale) {
			done, err := skillfile.Install(p, stub, now)
			switch {
			case err == nil:
				outcome = string(done.Outcome)
			case errors.Is(err, skillfile.ErrChanged):
				outcome = "skipped"
			default:
				outcome = "failed"
			}
		}
		after := readSkillTarget(p, stub)
		after.Outcome = outcome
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
