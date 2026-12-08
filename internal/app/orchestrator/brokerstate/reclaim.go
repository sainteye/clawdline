package brokerstate

import (
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"os"
)

// Kept is a decision to leave a subject as it is.
func Kept(r Record, subject, path, why string, evidence map[string]any) resourcesvc.ReclaimDecision {
	return resourcesvc.ReclaimDecision{Task: r.ID, Subject: subject, Path: path, Outcome: resourcesvc.ReclaimKept, Reason: why, Evidence: evidence}
}

func OwnerTabEvidence(rd Reading, r Record) (answer, reason string) {
	if r.ChildTerminalID == "" {
		if r.State == model.StateSpawnFailed && r.SpawnedAt.IsZero() {
			return "never_opened", ""
		}
		return "", resourcesvc.WhyOwnerUnknown
	}
	if _, present := rd.Session(r.ChildTerminalID); present {
		return "", resourcesvc.WhyOwnerPresent
	}
	if len(rd.Sessions) == 0 || !rd.SourceComplete(r.ChildBackend) {
		return "", resourcesvc.WhyOwnerUnknown
	}
	return "absent_from_complete_source", ""
}

func WriteFileSync(path string, body []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(body); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
