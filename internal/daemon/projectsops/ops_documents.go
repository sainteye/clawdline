package projectsops

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/projectfiles"
	"github.com/sainteye/clawdline/internal/adapters/projects"

	"github.com/sainteye/clawdline/internal/adapters/usagestore"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	domain "github.com/sainteye/clawdline/internal/domain/opsdocs"
	domainreceipt "github.com/sainteye/clawdline/internal/domain/receipt"
	cloudtransport "github.com/sainteye/clawdline/internal/transport/cloud"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// The Ops documents list (docs/ops-documents.md): a Project's own files and
// links, under /v1/projects/{place}/ops for the console and under /v1/ops for
// a Session's CLI, which knows its terminal rather than a place.

// opsBodyLimit is the largest Ops write body: a saved file's text plus its
// JSON. It is projectfiles.MaxWriteBytes, registered there.
const opsBodyLimit = projectfiles.MaxWriteBytes

func (s *Service) ops() *app.OpsDocuments {
	s.opsMu.Lock()
	defer s.opsMu.Unlock()
	if s.opsDocSvc == nil {
		home, _ := os.UserHomeDir()
		s.opsDocSvc = &app.OpsDocuments{Store: &s.runtime.Store.Work.Items, Documents: usagestore.NewLibrary(s.runtime.Store.DB()), Home: home}
	}
	return s.opsDocSvc
}

func (s *Service) opsDocs() OpsDocsPort {
	s.opsMu.Lock()
	defer s.opsMu.Unlock()
	if s.opsDocsPort == nil && s.opsDocsFactory != nil {
		s.opsDocsPort = s.opsDocsFactory(func(ctx context.Context) string {
			conn := s.GitHubConnection()
			if conn == nil || !conn.Authorized() {
				return ""
			}
			token, err := conn.AccessToken(ctx)
			if err != nil {
				return ""
			}
			return token
		})
	}
	return s.opsDocsPort
}

// SettleOpsRenames finishes or undoes Ops renames a stopped daemon left.
func (s *Service) SettleOpsRenames(ctx context.Context) error {
	return s.ops().SettleRenames(ctx)
}

// opsRoute is /v1/projects/{place}/ops and everything under it.
func (s *Service) opsRoute(w http.ResponseWriter, r *http.Request, placeID string, rest []string) {
	project, found := s.runtime.Project(r.Context(), placeID)
	if !found {
		httptransport.WriteRefusal(w, http.StatusNotFound, "project_not_found", "Choose a Project that this machine currently lists.")
		return
	}
	key, ok := projects.CanonicalProjectKey(project.Path)
	if !ok {
		key = project.Path
	}
	switch {
	case len(rest) == 0:
		switch r.Method {
		case http.MethodGet:
			if !opsNoQueryNoBody(w, r) {
				return
			}
			list, err := s.ops().List(r.Context(), key)
			if err != nil {
				daemonports.WriteWorkV2Error(w, err)
				return
			}
			httptransport.WriteJSON(w, list)
		case http.MethodPost:
			s.opsWrite(w, r, func(w http.ResponseWriter, body []byte) { s.opsCreate(w, r, key, body) })
		default:
			httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "Read the Ops list with GET or add to it with POST.")
		}
	case len(rest) == 1 && rest[0] == "setup":
		s.opsSetupRoute(w, r, key)
	case len(rest) == 1 && rest[0] != "":
		id := rest[0]
		switch r.Method {
		case http.MethodGet:
			if !opsNoQueryNoBody(w, r) {
				return
			}
			read, err := s.ops().Read(r.Context(), key, id)
			if err != nil {
				daemonports.WriteWorkV2Error(w, err)
				return
			}
			httptransport.WriteJSON(w, read)
		case http.MethodPatch:
			s.opsWrite(w, r, func(w http.ResponseWriter, body []byte) { s.opsUpdate(w, r, key, id, body) })
		case http.MethodDelete:
			s.opsWrite(w, r, func(w http.ResponseWriter, body []byte) {
				if len(bytes.TrimSpace(body)) > 0 {
					httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "Removing an Ops document takes no body.")
					return
				}
				if err := s.ops().Delete(r.Context(), key, id); err != nil {
					daemonports.WriteWorkV2Error(w, err)
					return
				}
				httptransport.WriteJSON(w, contract.OpsDeleted{OK: true, Deleted: id})
			})
		default:
			httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "Read, change or remove one Ops document.")
		}
	case len(rest) == 2 && rest[1] == "resolve-request":
		if r.Method != http.MethodPost {
			httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "Ask a Session to read a link with POST.")
			return
		}
		id := rest[0]
		s.opsWrite(w, r, func(w http.ResponseWriter, body []byte) { s.opsResolveRequest(w, r, key, id, body) })
	default:
		httptransport.WriteNoSuchRoute(w, r)
	}
}

func opsNoQueryNoBody(w http.ResponseWriter, r *http.Request) bool {
	if r.URL.RawQuery != "" || r.ContentLength > 0 {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "This Ops read takes no query and no body.")
		return false
	}
	return true
}

// opsMayWrite is a device that may send, or this machine's own CLI.
func opsMayWrite(r *http.Request) bool {
	return httptransport.MaySend(r) || httptransport.MachineAuthed(r)
}

// opsWrite is the door every Ops change passes: send access, a key, a
// bounded body, and a receipt whose digest includes the body.
func (s *Service) opsWrite(w http.ResponseWriter, r *http.Request, do func(http.ResponseWriter, []byte)) {
	if !opsMayWrite(r) {
		httptransport.WriteRefusal(w, http.StatusForbidden, "forbidden", "This device may read the Ops list but cannot change it.")
		return
	}
	if r.URL.RawQuery != "" {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "An Ops change takes no query fields.")
		return
	}
	key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if key == "" {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "idempotency_key_required", "An Ops change needs an Idempotency-Key.")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, opsBodyLimit+1))
	if err != nil {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "The Ops change could not be read.")
		return
	}
	if len(body) > opsBodyLimit {
		httptransport.WriteRefusal(w, http.StatusRequestEntityTooLarge, "body_too_large", "The Ops change is too large.")
		return
	}
	receipt := domainreceipt.Key{Scope: httptransport.ScopePlaces, Actor: httptransport.ActorOf(r), Key: key}
	daemonports.WriteReceipted(s.runtime.Store.Tasks.Receipts, w, r, receipt, httptransport.RequestDigest([]byte(r.Method), []byte(httptransport.RoutePath(r)), body),
		func(status int) bool { return status != http.StatusTooManyRequests && status < 500 },
		func(w http.ResponseWriter) { do(w, body) })
}

func decodeOps(body []byte, into any) bool {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	return dec.Decode(into) == nil && dec.Decode(new(any)) == io.EOF
}

func (s *Service) opsCreate(w http.ResponseWriter, r *http.Request, key string, body []byte) {
	var in struct {
		Kind       string `json:"kind"`
		URL        string `json:"url"`
		Path       string `json:"path"`
		Name       string `json:"name"`
		Content    string `json:"content"`
		Title      string `json:"title"`
		Collection string `json:"collection"`
		Git        string `json:"git"`
	}
	if !decodeOps(body, &in) {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "Add a link, a file, a Markdown file or a collection.")
		return
	}
	ctx := r.Context()
	switch in.Kind {
	case "collection":
		if in.URL != "" || in.Path != "" || in.Content != "" || in.Title != "" || in.Collection != "" || in.Git != "" {
			httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "A collection takes only a name.")
			return
		}
		c, err := s.ops().CreateCollection(ctx, key, in.Name)
		if err != nil {
			daemonports.WriteWorkV2Error(w, err)
			return
		}
		httptransport.WriteJSONStatus(w, http.StatusCreated, contract.OpsCollectionAnswer{Collection: c})
		return
	case "markdown":
		if in.URL != "" || in.Path != "" || in.Title != "" {
			httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "A Markdown file takes a name, content, a collection and a git choice.")
			return
		}
		e, err := s.ops().CreateMarkdown(ctx, key, app.NewOpsMarkdown{Name: in.Name, Content: in.Content,
			Collection: in.Collection, Git: in.Git})
		if err != nil {
			daemonports.WriteWorkV2Error(w, err)
			return
		}
		httptransport.WriteJSONStatus(w, http.StatusCreated, contract.OpsEntryAnswer{Entry: e})
		return
	case domain.KindLink, domain.KindFile:
		if in.Name != "" || in.Content != "" || in.Git != "" || (in.Kind == domain.KindLink) == (in.URL == "") ||
			(in.Kind == domain.KindFile) == (in.Path == "") {
			httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "A link takes a url; a file takes a path.")
			return
		}
		e, err := s.ops().Create(ctx, key, app.NewOpsEntry{Kind: in.Kind, URL: in.URL, Path: in.Path,
			Title: in.Title, Collection: in.Collection})
		if err != nil {
			daemonports.WriteWorkV2Error(w, err)
			return
		}
		httptransport.WriteJSONStatus(w, http.StatusCreated, contract.OpsEntryAnswer{Entry: e})
		return
	}
	httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "Add a link, a file, a Markdown file or a collection.")
}

func (s *Service) opsUpdate(w http.ResponseWriter, r *http.Request, key, id string, body []byte) {
	var in struct {
		Title           *string `json:"title"`
		Collection      *string `json:"collection"`
		Position        *int64  `json:"position"`
		Name            *string `json:"name"`
		Rename          *string `json:"rename"`
		Content         *string `json:"content"`
		ExpectedVersion *string `json:"expected_version"`
	}
	if !decodeOps(body, &in) {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "Change a title, collection, position, name or file.")
		return
	}
	patch := app.OpsPatch{Title: in.Title, Collection: in.Collection, Position: in.Position, Name: in.Name,
		Rename: in.Rename, Content: in.Content, ExpectedVersion: in.ExpectedVersion}
	if domain.ValidCollectionID(id) {
		c, err := s.ops().UpdateCollection(r.Context(), key, id, patch)
		if err != nil {
			daemonports.WriteWorkV2Error(w, err)
			return
		}
		httptransport.WriteJSON(w, contract.OpsCollectionAnswer{Collection: c})
		return
	}
	e, version, err := s.ops().Update(r.Context(), key, id, patch)
	if err != nil {
		daemonports.WriteWorkV2Error(w, err)
		return
	}
	httptransport.WriteJSON(w, contract.OpsEntryAnswer{Entry: e, Version: version})
}

func (s *Service) opsSetupRoute(w http.ResponseWriter, r *http.Request, key string) {
	switch r.Method {
	case http.MethodGet:
		query, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil || r.ContentLength > 0 || len(query) > 1 || len(query) == 1 && (len(query["probe"]) != 1 || query.Get("probe") != "github") {
			httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "The Ops setup read takes only probe=github.")
			return
		}
		opsPort := s.opsDocs()
		if opsPort == nil {
			httptransport.WriteRawRefusal(w, http.StatusServiceUnavailable, "ops_exclude_failed", "Ops repository inspection is not configured on this server.")
			return
		}
		setup := opsPort.Setup(r.Context(), key)
		if query.Get("probe") == "github" && setup.Git == contract.OpsGitStateRepo {
			opsPort.Probe(r.Context(), key, &setup)
		} else if query.Get("probe") == "github" {
			setup.Visibility, setup.VisibilityDetail = contract.OpsVisibilityUnknown, "not a git repository"
		}
		httptransport.WriteJSON(w, setup)
	case http.MethodPatch:
		s.opsWrite(w, r, func(w http.ResponseWriter, body []byte) {
			var in struct {
				Git string `json:"git"`
			}
			if !decodeOps(body, &in) || in.Git != "include" && in.Git != "exclude" {
				httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "Say whether git includes or excludes the clawdline-ops folder.")
				return
			}
			opsPort := s.opsDocs()
			if opsPort == nil {
				httptransport.WriteRawRefusal(w, http.StatusServiceUnavailable, "ops_exclude_failed", "Ops repository inspection is not configured on this server.")
				return
			}
			if err := opsPort.SetExcluded(r.Context(), key, in.Git == "exclude"); err != nil {
				if opsPort.IsNoRepository(err) {
					httptransport.WriteRefusal(w, http.StatusConflict, "ops_not_git", "This Project is not in a git repository.")
					return
				}
				httptransport.WriteRawRefusal(w, http.StatusInternalServerError, "ops_exclude_failed", "The exclude file could not be changed: "+err.Error())
				return
			}
			httptransport.WriteJSON(w, opsPort.Setup(r.Context(), key))
		})
	default:
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "Read the Ops setup with GET or change it with PATCH.")
	}
}

// opsResolveRequest creates, without sending, the to-do that asks a Session
// of the same Project to read a link.
func (s *Service) opsResolveRequest(w http.ResponseWriter, r *http.Request, key, id string, body []byte) {
	var in struct {
		Terminal string `json:"terminal"`
	}
	if !decodeOps(body, &in) || strings.TrimSpace(in.Terminal) == "" {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "Name the Session terminal that should read the link.")
		return
	}
	ctx := r.Context()
	sess, err := s.runtime.FindSession(ctx, in.Terminal)
	if err != nil {
		httptransport.WriteRefusal(w, http.StatusConflict, "session_unavailable", "The Session is unavailable or has no conversation id.")
		return
	}
	if sessionKey, ok := projects.CanonicalProjectKey(sess.CWD); !ok || sessionKey != key {
		httptransport.WriteRefusal(w, http.StatusConflict, "ops_session_other_project", "Choose a Session working in this Project.")
		return
	}
	conversation, err := s.runtime.SessionTodoConversation(ctx, in.Terminal, false)
	if err != nil {
		daemonports.WriteWorkV2Error(w, err)
		return
	}
	e, todo, err := s.ops().ResolveRequest(ctx, key, id, in.Terminal, conversation, httptransport.PersonPrincipal(r))
	if err != nil {
		daemonports.WriteWorkV2Error(w, err)
		return
	}
	httptransport.WriteJSON(w, contract.OpsResolveRequested{Entry: e, Todo: contract.OpsTodoRef{ID: todo}})
}

// opsAgentRoute is /v1/ops and /v1/ops/: a Session's CLI names its terminal
// or an entry id, never a place.
func (s *Service) opsAgentRoute(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(httptransport.RoutePath(r), "/v1/ops")
	rest = strings.TrimPrefix(rest, "/")
	parts := []string{}
	if rest != "" {
		for _, p := range strings.Split(rest, "/") {
			parts = append(parts, httptransport.DecodeSegment(p))
		}
	}
	switch {
	case len(parts) == 0:
		if r.Method != http.MethodGet {
			httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "Read a Session's Ops list with GET.")
			return
		}
		query, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil || len(query) != 1 || len(query["session"]) != 1 || query.Get("session") == "" || r.ContentLength > 0 {
			httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "Name one Session with ?session=.")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		item, err := s.runtime.FindSessionForRead(ctx, query.Get("session"))
		if err != nil || strings.TrimSpace(item.CWD) == "" {
			httptransport.WriteRefusal(w, http.StatusNotFound, "session_not_found", "No Session with that terminal is working in a Project.")
			return
		}
		key, ok := projects.CanonicalProjectKey(item.CWD)
		if !ok {
			httptransport.WriteRefusal(w, http.StatusNotFound, "project_not_found", "That Session is not working in a Project this machine lists.")
			return
		}
		place := ""
		for id, p := range s.runtime.Projects(ctx) {
			if p.Path == key {
				place = id
				break
			}
		}
		if place == "" {
			httptransport.WriteRefusal(w, http.StatusNotFound, "project_not_found", "That Session is not working in a Project this machine lists.")
			return
		}
		list, err := s.ops().List(ctx, key)
		if err != nil {
			daemonports.WriteWorkV2Error(w, err)
			return
		}
		list.Place = place
		httptransport.WriteJSON(w, list)
	case len(parts) == 1 && parts[0] != "":
		if r.Method != http.MethodGet {
			httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "Read one Ops document with GET.")
			return
		}
		if !opsNoQueryNoBody(w, r) {
			return
		}
		read, err := s.ops().Read(r.Context(), "", parts[0])
		if err != nil {
			daemonports.WriteWorkV2Error(w, err)
			return
		}
		httptransport.WriteJSON(w, read)
	case len(parts) == 2 && parts[1] == "resolve":
		if r.Method != http.MethodPost {
			httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "Report what a link is with POST.")
			return
		}
		// Only the Session that was asked reports, with this machine's own
		// credential; a device or a Cloud viewer is a person, not that agent.
		if !httptransport.MachineAuthed(r) || cloudtransport.CloudViewerOf(r.Context()) != "" {
			httptransport.WriteRefusal(w, http.StatusForbidden, "ops_resolve_agent_only", "Only the Session asked to read the link reports what it is.")
			return
		}
		id := parts[0]
		s.opsWrite(w, r, func(w http.ResponseWriter, body []byte) {
			var in struct {
				Todo        string `json:"todo"`
				Title       string `json:"title"`
				NeedsAccess bool   `json:"needs_access"`
				Reason      string `json:"reason"`
			}
			if !decodeOps(body, &in) {
				httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "Report the to-do and a title, or needs_access and a reason.")
				return
			}
			e, err := s.ops().Resolve(r.Context(), id, app.OpsResolution{Todo: in.Todo, Title: in.Title,
				Reason: in.Reason, NeedsAccess: in.NeedsAccess})
			if err != nil {
				daemonports.WriteWorkV2Error(w, err)
				return
			}
			httptransport.WriteJSON(w, contract.OpsEntryAnswer{Entry: e})
		})
	default:
		httptransport.WriteNoSuchRoute(w, r)
	}
}
