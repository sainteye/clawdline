package projectsops

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/git"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// sessionGitRoute answers the Git panel: the branch line and the changed files
// of the repository the open session is sitting in.
//
// It is a reading, not a subscription. The Swift route makes the same three
// lock-free invocations when the panel opens and keeps nothing afterwards,
// because a status and two diffs are cheap once and three subprocesses per
// session per event-stream beat are not.
//
// **Read level.** Nothing is typed into the session and nothing is written to
// the repository, so this asks the gate for no more than the list does. The
// two rows beside it in the same menu — commit and push — are sends, and they
// go through `/send` with the confirmation sheet in front of them, exactly as
// they do in the app being replicated.
func (s *Service) sessionGitRoute(w http.ResponseWriter, r *http.Request, id string) {
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	item, err := s.runtime.FindSessionForRead(ctx, id)
	if err != nil {
		daemonports.WriteActionRefusal(w, err)
		return
	}
	// No working directory is not a repository that could not be read; it is
	// this daemon not knowing where the session is. `Targets.workingDirectory`
	// answers the same question there, and the same 404 follows from it.
	if strings.TrimSpace(item.CWD) == "" {
		httptransport.WriteRefusal(w, http.StatusNotFound, "not_found", "No session named that")
		return
	}
	if s.gitNotRepos().Known(item.CWD) {
		writeGitRefusal(w, git.ErrNotRepository)
		return
	}
	snapshot, err := git.New().Changes(ctx, item.CWD)
	s.noteGitAnswer(item.CWD, err)
	if err != nil {
		writeGitRefusal(w, err)
		return
	}
	httptransport.WriteJSON(w, contract.GitReply{Git: wireGitSnapshot(snapshot)})
}

// sessionGitDiffRoute answers only for a path in a fresh status reading. That
// lets a paired device inspect a change without turning the
// route into a general file reader.
func (s *Service) sessionGitDiffRoute(w http.ResponseWriter, r *http.Request, id string) {
	path := r.URL.Query().Get("path")
	if path == "" {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "A Git diff needs a changed path")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	item, err := s.runtime.FindSessionForRead(ctx, id)
	if err != nil {
		daemonports.WriteActionRefusal(w, err)
		return
	}
	if strings.TrimSpace(item.CWD) == "" {
		httptransport.WriteRefusal(w, http.StatusNotFound, "not_found", "No session named that")
		return
	}
	if s.gitNotRepos().Known(item.CWD) {
		writeGitRefusal(w, git.ErrNotRepository)
		return
	}
	diff, err := git.New().FileDiff(ctx, item.CWD, path)
	s.noteGitAnswer(item.CWD, err)
	if err != nil {
		if errors.Is(err, git.ErrFileNotChanged) {
			httptransport.WriteRefusal(w, http.StatusNotFound, "git_file_not_changed", "That path is not a changed file in this repository")
			return
		}
		writeGitRefusal(w, err)
		return
	}
	patches := make([]contract.GitPatch, 0, len(diff.Patches))
	for _, patch := range diff.Patches {
		patches = append(patches, contract.GitPatch{
			Scope:       contract.GitPatchScope(patch.Scope),
			UnifiedDiff: patch.UnifiedDiff,
		})
	}
	httptransport.WriteJSON(w, contract.GitDiffReply{Diff: contract.GitFileDiff{
		Path: diff.Path, Kind: contract.GitFileKind(diff.Kind), Patches: patches,
	}})
}

// newGitNotRepos keeps negative repository readings under the configured bounds.
func newGitNotRepos() *git.NotRepos {
	return git.NewNotRepos(time.Duration(httptransport.CapacityLimit(capacity.CacheGitNotRepo))*time.Second,
		int(httptransport.CapacityLimit(capacity.CacheGitNotRepoRows)))
}

// noteGitAnswer keeps the panel's memory in step with what git last said.
func (s *Service) noteGitAnswer(cwd string, err error) {
	switch {
	case errors.Is(err, git.ErrNotRepository):
		s.gitNotRepos().Remember(cwd)
	case err == nil || errors.Is(err, git.ErrFileNotChanged):
		s.gitNotRepos().Forget(cwd)
	}
}

func writeGitRefusal(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, git.ErrNotRepository):
		httptransport.WriteRefusal(w, http.StatusNotFound, "not_a_repo",
			"That session is not inside a Git repository")
	case errors.Is(err, git.ErrNoDirectory):
		// Not not_a_repo: the directory itself is gone, so nothing was
		// learned about a repository.
		httptransport.WriteRefusal(w, http.StatusNotFound, "git_no_directory",
			"That session's directory does not exist")
	case errors.Is(err, git.ErrNoPermission):
		httptransport.WriteRefusal(w, http.StatusInternalServerError, "git_permission_denied",
			"This machine may not read that session's directory")
	case errors.Is(err, git.ErrTimedOut):
		httptransport.WriteRefusal(w, http.StatusGatewayTimeout, "git_timeout",
			"That repository did not answer inside the Git read deadline")
	case errors.Is(err, git.ErrTooLarge):
		// Not a failure of git and not a fact about the session: this daemon
		// declined to hold that much of somebody's repository in memory.
		httptransport.WriteRefusal(w, http.StatusInternalServerError, "git_too_large",
			"That repository answered with more than this reads")
	case errors.Is(err, git.ErrUnavailable):
		// Not 404: this machine said nothing about that directory.
		httptransport.WriteRefusal(w, http.StatusNotImplemented, "git_unavailable",
			"There is no git on this machine to read that repository with")
	default:
		httptransport.WriteRefusal(w, http.StatusInternalServerError, "git_failed",
			"Could not read that repository")
	}
}

// wireGitSnapshot carries the reading across in the Swift payload's shape.
//
// `from`, `additions` and `deletions` keep their keys and carry null: a file
// that is in no diff has no measurement, and a zero would read as one.
func wireGitSnapshot(in git.Status) contract.GitSnapshot {
	files := make([]contract.GitFile, 0, len(in.Files))
	for _, f := range in.Files {
		file := contract.GitFile{
			Path:      f.Path,
			Staged:    f.Staged,
			Unstaged:  f.Unstaged,
			Kind:      contract.GitFileKind(f.Kind),
			Additions: wideCount(f.Additions),
			Deletions: wideCount(f.Deletions),
		}
		if f.From != "" {
			from := f.From
			file.From = &from
		}
		files = append(files, file)
	}
	return contract.GitSnapshot{
		Branch: in.Branch,
		Head:   in.Head,
		Ahead:  int64(in.Ahead),
		Behind: int64(in.Behind),
		Clean:  len(in.Files) == 0,
		Files:  files,
	}
}

func wideCount(n *int) *int64 {
	if n == nil {
		return nil
	}
	wide := int64(*n)
	return &wide
}
