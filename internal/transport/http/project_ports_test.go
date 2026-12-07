package http

import (
	"github.com/sainteye/clawdline/internal/adapters/projectlinks"
	"github.com/sainteye/clawdline/internal/contract"
)

type testDeploySetup struct{ ProjectsOpsService }

func (a testDeploySetup) ReadDeploySetup(statusDir, cwd, key string, now float64) (contract.ProjectDeploySetup, contract.ProjectDeployActivity) {
	status := projectlinks.ReadStatus(statusDir, cwd, key, now)
	switch {
	case status.Deploy != nil:
		switch status.Deploy.State {
		case "running":
			return contract.ProjectDeploySetupReady, contract.ProjectDeployActivityRunning
		case "ok":
			return contract.ProjectDeploySetupReady, contract.ProjectDeployActivitySucceeded
		case "fail":
			return contract.ProjectDeploySetupReady, contract.ProjectDeployActivityFailed
		default:
			return contract.ProjectDeploySetupReady, contract.ProjectDeployActivityUnknown
		}
	case status.DeployQuiet == nil:
		return contract.ProjectDeploySetupMissing, contract.ProjectDeployActivityUnknown
	case status.DeployQuiet.Kind == projectlinks.DeployQuietStateNotDrawn:
		return contract.ProjectDeploySetupReady, contract.ProjectDeployActivityIdle
	case status.DeployQuiet.Kind == projectlinks.DeployQuietNoFile:
		return contract.ProjectDeploySetupMissing, contract.ProjectDeployActivityUnknown
	default:
		return contract.ProjectDeploySetupAttention, contract.ProjectDeployActivityUnknown
	}
}
