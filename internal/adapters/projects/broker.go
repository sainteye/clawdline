package projects

import (
	"context"
	"path/filepath"

	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/domain/project"
)

// BrokerProjects supplies the broker's project lookup and launch admission.
type BrokerProjects struct{}

func (BrokerProjects) Admit(req project.LaunchRequest) (project.Launch, error) {
	launch, err := Admit(req)
	return project.Launch(launch), err
}
func (BrokerProjects) CanonicalProjectKey(dir string) (string, bool) { return CanonicalProjectKey(dir) }
func (BrokerProjects) ResolveScope(dir string) (project.Scope, bool) { return ResolveScope(dir) }
func (BrokerProjects) VerifyProjectWorkspace(ctx context.Context, root, workspace string) error {
	return VerifyProjectWorkspace(ctx, root, workspace)
}

func ClawdlinePathEnv() string { return project.PathEnv(filepath.Join(config.Dir(), "bin")) }
