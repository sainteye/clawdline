package http

import (
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/sainteye/clawdline/internal/domain/work"
)

func (s *Server) jiraStatus() JiraStatus {
	if s.jira == nil {
		return JiraStatus{State: "failed", Error: "jira_credential_unreadable"}
	}
	return s.jira.Status()
}

// jiraIntegrationRoute reads (GET), connects (POST {site, email, token})
// and forgets (DELETE) this machine's Jira Cloud sign-in. A POST is checked
// against Jira before it is saved, so a wrong token is never kept.
func (s *Server) jiraIntegrationRoute(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	switch r.Method {
	case http.MethodGet, http.MethodHead:
	case http.MethodDelete:
		if s.jira == nil {
			writeRefusal(w, http.StatusInternalServerError, "jira_credential_unwritable", "The Jira sign-in could not be removed from this machine.")
			return
		}
		if err := s.jira.Disconnect(); err != nil {
			writeRefusal(w, http.StatusInternalServerError, "jira_credential_unwritable", "The Jira sign-in could not be removed from this machine.")
			return
		}
	case http.MethodPost:
		if s.jira == nil {
			writeRefusal(w, http.StatusBadGateway, "jira_unreachable", "Jira did not answer. Try again.")
			return
		}
		if contentType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || contentType != "application/json" {
			writeRefusal(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "A Jira connection is application/json.")
			return
		}
		var body struct {
			Site  string `json:"site"`
			Email string `json:"email"`
			Token string `json:"token"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, settingsRequestBodyLimit))
		if decoder.Decode(&body) != nil || decoder.Decode(new(any)) != io.EOF {
			writeRefusal(w, http.StatusBadRequest, "bad_request", "That body is not a Jira connection.")
			return
		}
		site := strings.TrimRight(strings.TrimSpace(strings.ToLower(body.Site)), "/")
		email := strings.TrimSpace(body.Email)
		token := strings.TrimSpace(body.Token)
		probe := work.IssueTarget{Provider: work.IssueProviderJira, JiraSite: site, JiraProject: "AB", JiraIssueType: "Task"}
		if probe.Validate() != nil || email == "" || token == "" {
			writeRefusal(w, http.StatusBadRequest, "jira_connection_invalid", "Enter a Jira Cloud site (https://<name>.atlassian.net), your account email and an API token.")
			return
		}
		status, err := s.jira.Connect(r.Context(), site, email, token)
		if err != nil {
			s.writeJiraFailure(w, err)
			return
		}
		writeJSON(w, status)
		return
	default:
		writeRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET, POST or DELETE")
		return
	}
	writeJSON(w, s.jiraStatus())
}

// jiraProjectsRoute lists the projects and issue types the target picker offers.
func (s *Server) jiraProjectsRoute(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET")
		return
	}
	if s.jira == nil {
		writeRefusal(w, http.StatusConflict, "issue_sync_authorization_required", "Connect Jira on this machine first.")
		return
	}
	site, projects, err := s.jira.Projects(r.Context())
	if err != nil {
		if s.jira.ClassifyError(err) == JiraErrorNotConnected {
			writeRefusal(w, http.StatusConflict, "issue_sync_authorization_required", "Connect Jira on this machine first.")
			return
		}
		s.writeJiraFailure(w, err)
		return
	}
	writeJSON(w, map[string]any{"site": site, "projects": projects})
}

func (s *Server) writeJiraFailure(w http.ResponseWriter, err error) {
	switch s.jira.ClassifyError(err) {
	case JiraErrorUnauthorized:
		writeRefusal(w, http.StatusBadRequest, "jira_unauthorized", "Jira did not accept that email and API token.")
	case JiraErrorRateLimited:
		writeRefusal(w, http.StatusTooManyRequests, "jira_rate_limited", "Jira asked Clawdline to wait. Try again in a minute.")
	case JiraErrorTargetNotFound:
		writeRefusal(w, http.StatusBadRequest, "jira_site_not_found", "That Jira site did not answer as a Jira Cloud site.")
	case JiraErrorCredentialUnwritable:
		writeRefusal(w, http.StatusInternalServerError, "jira_credential_unwritable", "The Jira sign-in could not be saved on this machine.")
	default:
		writeRefusal(w, http.StatusBadGateway, "jira_unreachable", "Jira did not answer. Try again.")
	}
}
