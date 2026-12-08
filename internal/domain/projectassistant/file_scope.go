package projectassistant

import "path/filepath"

// BotFileScope authorizes sources for host-operated file transfers. Only the
// host sets it. Relative paths still refer to the original workspace.
type BotFileScope struct {
	Workspace string
	Scratch   string
}

func (s BotFileScope) Source(path string) (root, relative string, ok bool) {
	if !filepath.IsAbs(path) {
		if !filepath.IsLocal(path) {
			return "", "", false
		}
		path = filepath.Join(s.Workspace, path)
	}
	if s.Scratch != "" {
		if rel, ok := localRelative(s.Scratch, path); ok {
			return s.Scratch, rel, true
		}
		if _, ok := localRelative(filepath.Dir(s.Scratch), path); ok {
			return "", "", false
		}
	}
	rel, ok := localRelative(s.Workspace, path)
	return s.Workspace, rel, ok
}

func localRelative(root, path string) (string, bool) {
	rel, err := filepath.Rel(root, path)
	return rel, err == nil && filepath.IsLocal(rel)
}

// OutputSourceRefusal is returned only to the Bot whose transfer was denied.
type OutputSourceRefusal struct {
	*Failure
	Scratch string
}

func (r *OutputSourceRefusal) Unwrap() error { return r.Failure }
