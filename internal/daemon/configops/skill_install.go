package configops

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/contract"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
	"github.com/sainteye/clawdline/skills"
)

// The clawdline skill, offered from the console (skill.schema.json).
//
// The console can inspect whether each assistant has the current stub and
// install it only when nothing is there or an older stub of ours is present.
// A file that was edited or was never ours is left untouched.

func (s *Service) skillRoute(w http.ResponseWriter, r *http.Request) {
	if !requireSkillLocal(w, r) {
		return
	}
	if httptransport.RoutePath(r) != "/v1/skill" {
		httptransport.WriteNoSuchRoute(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "bad_request", "The skill is read with GET and installed with POST /v1/skill/install.")
		return
	}
	if s.skillInstaller == nil {
		httptransport.WriteRawRefusal(w, http.StatusServiceUnavailable, "skill_unreadable", "Skill installation is not configured on this server.")
		return
	}
	targets, err := s.skillInstaller.ReadTargets(skills.Stub())
	if err != nil {
		httptransport.WriteRawRefusal(w, http.StatusInternalServerError, "skill_unreadable", err.Error())
		return
	}
	if targets == nil {
		targets = []contract.SkillTarget{}
	}
	httptransport.WriteJSON(w, contract.SkillReply{Targets: targets})
}

func (s *Service) skillInstallRoute(w http.ResponseWriter, r *http.Request) {
	if !requireSkillLocal(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "bad_request", "The skill is installed with POST.")
		return
	}
	if s.skillInstaller == nil {
		httptransport.WriteRawRefusal(w, http.StatusServiceUnavailable, "skill_unreadable", "Skill installation is not configured on this server.")
		return
	}
	var req contract.SkillInstallRequest
	if r.Body != nil {
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "The body must be empty or a JSON object with an optional boolean replace field.")
			return
		} else if err == nil {
			if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
				httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "The body must be empty or one JSON object.")
				return
			}
		}
	}
	s.skillMu.Lock()
	defer s.skillMu.Unlock()
	targets, err := s.skillInstaller.InstallTargets(skills.Stub(), time.Now(), req.Replace)
	if err != nil {
		httptransport.WriteRawRefusal(w, http.StatusInternalServerError, "skill_unreadable", err.Error())
		return
	}
	if targets == nil {
		targets = []contract.SkillTarget{}
	}
	httptransport.WriteJSON(w, contract.SkillReply{Targets: targets})
}

// requireSkillLocal is requireLocal with this route's own sentence: the
// files are the person's assistant configuration, not a device list.
func requireSkillLocal(w http.ResponseWriter, r *http.Request) bool {
	v := httptransport.AccessOf(r).Verdict()
	if !v.Allowed {
		return httptransport.RequireLocal(w, r)
	}
	if !v.Local {
		httptransport.WriteAuthRefusal(w, http.StatusForbidden, "forbidden", "Only this machine's own token may read or install the assistants' skill.")
		return false
	}
	return true
}
