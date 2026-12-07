package resourcesvc

import (
	"path/filepath"

	"github.com/sainteye/clawdline/internal/contract"
)

// GateScratch contains the only writable subdirectories of a verification task.
type GateScratch struct {
	Build string
	Cache string
	Temp  string
}

func (s *Service) GateScratch(id string) GateScratch {
	root := filepath.Join(s.Tasks.Path(id), "work")
	return GateScratch{
		Build: filepath.Join(root, "build"),
		Cache: filepath.Join(root, "cache"),
		Temp:  filepath.Join(root, "tmp"),
	}
}

func GateResultMatches(id string, g *GateIdentity, r contract.WorkGateResult) bool {
	return g != nil && r.TaskID == id && r.RoundID == g.RoundID &&
		r.CandidateCommit == g.CandidateCommit && r.CandidateTree == g.CandidateTree &&
		r.CriteriaVersion == g.CriteriaVersion && r.CriteriaDigest == g.CriteriaDigest
}
