package http

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/desktop"
	"github.com/sainteye/clawdline/internal/adapters/gocache"
	"github.com/sainteye/clawdline/internal/adapters/skillfile"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/contract"
)

func testDesktopCapabilities(ctx context.Context, pasteboardAvailable bool) ports.Capabilities {
	return desktop.New(pasteboardAvailable).Capabilities(ctx)
}

func testTreeBytes(ctx context.Context, dir string, maxFiles int64) (int64, bool, error) {
	return gocache.TreeBytes(ctx, dir, maxFiles)
}

type testSkillInstallAdapter struct{ paths func() skillfile.Paths }

func testSkillInstallPort(paths func() skillfile.Paths) SkillInstallPort {
	return &testSkillInstallAdapter{paths: paths}
}

func (a *testSkillInstallAdapter) targets() ([]skillfile.Paths, error) {
	if a.paths != nil {
		return skillfile.Targets(a.paths()), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	return skillfile.Targets(skillfile.Paths{Home: home}), nil
}

func (a *testSkillInstallAdapter) ReadTargets(stub []byte) ([]contract.SkillTarget, error) {
	targets, err := a.targets()
	if err != nil {
		return nil, err
	}
	out := make([]contract.SkillTarget, 0, len(targets))
	for _, p := range targets {
		out = append(out, testReadSkillTarget(p, stub))
	}
	return out, nil
}

func (a *testSkillInstallAdapter) InstallTargets(stub []byte, now time.Time, replace bool) ([]contract.SkillTarget, error) {
	targets, err := a.targets()
	if err != nil {
		return nil, err
	}
	out := make([]contract.SkillTarget, 0, len(targets))
	for _, p := range targets {
		before := testReadSkillTarget(p, stub)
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
		after := testReadSkillTarget(p, stub)
		after.Outcome = outcome
		after.BackupPath = backupPath
		out = append(out, after)
	}
	return out, nil
}

func testReadSkillTarget(p skillfile.Paths, stub []byte) contract.SkillTarget {
	assistant, path := "claude", skillfile.StubPath(p.Home)
	if p.Target == skillfile.TargetAgents {
		assistant, path = "codex", skillfile.AgentsStubPath(p.Home)
	}
	out := contract.SkillTarget{Assistant: assistant, Path: path, State: "unreadable"}
	if state, err := skillfile.Status(p, stub); err == nil {
		out.State = string(state)
	}
	return out
}
