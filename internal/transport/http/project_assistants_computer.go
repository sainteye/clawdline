package http

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/sainteye/clawdline/internal/adapters/projectassistanthost"
	"github.com/sainteye/clawdline/internal/app/computerbridge"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/computer"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// projectAssistantComputer gives Host-bound Bot turns the same computer
// bridge the /v1/computer routes use, in process. It adds no route: a model
// reaches it only through its current turn's owned MCP tools, under an actor
// the Host derived.
func (s *Server) projectAssistantComputer() *projectassistanthost.ComputerAccess {
	return s.projectAssistantComputerWith(s.computerBotPolicy)
}

// LiveSession resolves a live Session by conversation ID for vertical feature modules.
func (s *Server) LiveSession(ctx context.Context, conversation string) (session.Session, error) {
	if s.broker == nil {
		return session.Session{}, errors.New("session registry unavailable")
	}
	return s.broker.LiveSession(ctx, conversation)
}

// CloudAccountID returns the paired Cloud account ID for viewer grant validation.
func (s *Server) CloudAccountID() (string, bool) {
	i, err := s.projectAssistantIdentity()
	if err != nil || !i.Valid() {
		return "", false
	}
	return i.AccountID, true
}

// ComputerBotPolicy is the bridge's read of one Bot's grant, from the
// running Bot Host. Without a Host no Bot is granted.
func (s *Server) ComputerBotPolicy(actorID string) (computer.BotPolicy, bool) {
	return s.computerBotPolicy(actorID)
}

func (s *Server) computerBridge() *computerbridge.Bridge {
	if s.ext != nil && s.ext.computer != nil {
		return s.ext.computer.Bridge()
	}
	return nil
}

func (s *Server) computerDriver() computer.Driver {
	if s.ext != nil && s.ext.computer != nil {
		return s.ext.computer.Driver()
	}
	return nil
}

// projectAssistantComputerWith reads Bot grants through policy, which must be
// the one the bridge was built with, so status and admission agree.
func (s *Server) projectAssistantComputerWith(policy func(string) (computer.BotPolicy, bool)) *projectassistanthost.ComputerAccess {
	return &projectassistanthost.ComputerAccess{
		Status: func(ctx context.Context, actor computer.Actor) (app.ComputerStatus, error) {
			return s.botComputerStatus(ctx, actor, policy), ctx.Err()
		},
		Call: func(ctx context.Context, actor computer.Actor, call app.ComputerCall) (app.ComputerResult, error) {
			b := s.computerBridge()
			if b == nil {
				return app.ComputerResult{}, botComputerFailure(computer.Refuse(computer.CodeDriverMissing, "this daemon has no computer driver"))
			}
			res, err := b.Call(ctx, actor, call.Tool, call.Args)
			if err != nil {
				return app.ComputerResult{}, botComputerFailure(err)
			}
			return app.ComputerResult{Result: res.Result, Image: res.Image, Width: res.Width, Height: res.Height, LockEpoch: res.LockEpoch}, nil
		},
		ReleaseActor: func(actor computer.Actor) {
			if b := s.computerBridge(); b != nil {
				b.EndTurn(actor)
			}
		},
	}
}

// projectAssistantComputerOptions wires a Bot edit to computer control.
type projectAssistantComputerOptions struct {
	// Person reports whether this edit may change computer control.
	Person func(*http.Request) bool
	// Revoked releases the Bot's computer lock after a saved edit turned its
	// grant off or changed its app list. Nil ignores it.
	Revoked func(pa.BotKey)
}

// computerEditRevokes reports whether a saved Bot edit may have taken
// computer access away: the grant turned off, or the app list changed. A
// changed list is treated as narrowing, so the Bot re-acquires under the
// new list rather than keep a lock taken under the old one.
func computerEditRevokes(e *pa.ComputerEdit) bool {
	return e != nil && ((e.Enabled != nil && !*e.Enabled) || e.AllowedApps != nil)
}

// editedBot answers a Bot edit, first releasing the Bot's computer lock when
// the saved edit took computer access away.
func (h *projectAssistantHTTP) editedBot(key pa.BotKey, edit *pa.ComputerEdit, bot pa.Bot, receipt pa.Receipt, err error) (any, error) {
	if err == nil && computerEditRevokes(edit) && h.options.Computer.Revoked != nil {
		h.options.Computer.Revoked(key)
	}
	return paHTTPBot(bot, receipt, err)
}

// releaseBotComputer takes the computer lock from a Bot whose grant was just
// revoked or narrowed, whichever turn of it holds the lock.
func (s *Server) releaseBotComputer(key pa.BotKey) {
	if b := s.computerBridge(); b != nil {
		b.EndTurn(computer.Actor{Kind: computer.ActorBot, ID: projectassistanthost.ComputerActorPrefix + key.BotID})
	}
}

// computerBotPolicy is the bridge's read of one Bot's grant, from the
// running Bot Host. Without a Host no Bot is granted.
func (s *Server) computerBotPolicy(actorID string) (computer.BotPolicy, bool) {
	p := &s.projectAssistants
	p.mu.RLock()
	h := p.host
	p.mu.RUnlock()
	if h == nil {
		return computer.BotPolicy{}, false
	}
	return h.ComputerBotPolicy(actorID)
}

func (s *Server) botComputerStatus(ctx context.Context, actor computer.Actor, read func(string) (computer.BotPolicy, bool)) app.ComputerStatus {
	b := s.computerBridge()
	var st computerbridge.Status
	if b != nil {
		st = b.Status()
	}
	policy, granted := read(actor.ID)
	out := app.ComputerStatus{Enabled: st.Settings.Enabled, BotEnabled: granted && policy.Enabled,
		Stopped: st.Settings.Stopped || st.StateError, PersonControlling: st.Human != nil,
		AppPolicy: string(st.Settings.AppPolicyMode), AllowedApps: []string{}}
	driver := s.computerDriver()
	out.Driver = string(computer.DriverMissing)
	if driver != nil {
		out.Driver = string(driver.Status(ctx).State)
	}
	if st.Quarantined {
		out.Driver = "quarantined"
	}
	if st.Holder != nil {
		out.Holder = st.Holder.Name()
		out.HolderIsSelf = st.Holder.Kind == actor.Kind && st.Holder.ID == actor.ID
	}
	out.AllowedApps, out.AllApps = botEffectiveApps(st.Settings, policy.AllowedApps)
	return out
}

// botEffectiveApps mirrors the bridge's rule: a Bot's own list intersects
// the global allowlist, or in all_apps mode is the whole of what it may use.
func botEffectiveApps(s computer.Settings, bot []string) ([]string, bool) {
	if s.AppPolicyMode == computer.AppPolicyAllApps {
		if len(bot) == 0 {
			return []string{}, true
		}
		return append([]string{}, bot...), false
	}
	if len(bot) == 0 {
		return append([]string{}, s.AllowedApps...), false
	}
	global := map[string]bool{}
	for _, a := range s.AllowedApps {
		global[a] = true
	}
	out := []string{}
	for _, a := range bot {
		if global[a] {
			out = append(out, a)
		}
	}
	return out, false
}

func botComputerFailure(err error) error {
	var r *computer.RefusalError
	if errors.As(err, &r) {
		return &app.ComputerFailure{Code: string(r.Code), Message: r.Message, HolderName: r.HolderName, RetryAfterSeconds: r.RetryAfterSeconds}
	}
	return &app.ComputerFailure{Code: string(computer.CodeDriverUnavailable)}
}

// computerPersonOperates reports a person who may change computer control:
// the same judgement the /v1/computer routes make, at operate grant.
func (s *Server) computerPersonOperates(r *http.Request) bool {
	return s.ext != nil && s.ext.computer != nil && s.ext.computer.PersonOperates(r)
}

// computerSettingKeys are the Bot edit fields only a person may send.
var computerSettingKeys = []string{"computer_enabled", "computer_allowed_apps"}

// decodeEdit decodes a Bot edit. The computer fields are taken out of the
// settings before the generated contract's strict decoding, and only a
// person with operate grant may send them; anyone else is refused whole.
func (h *projectAssistantHTTP) decodeEdit(w http.ResponseWriter, r *http.Request) (contract.ProjectAssistantEditRequest, *pa.ComputerEdit, error) {
	edit, err := peelComputerEdit(w, r)
	if err != nil {
		return contract.ProjectAssistantEditRequest{}, nil, err
	}
	if edit.Changes() && (h.options.Computer.Person == nil || !h.options.Computer.Person(r)) {
		return contract.ProjectAssistantEditRequest{}, nil, paHTTPFailure(pa.ScopeDenied, "computer_person")
	}
	if edit.AllowedApps != nil {
		apps := pa.NormalizeComputerApps(*edit.AllowedApps)
		if len(apps) > computerbridge.MaxAllowlistApps {
			return contract.ProjectAssistantEditRequest{}, nil, paHTTPFailure(pa.Invalid, "computer_allowed_apps")
		}
		edit.AllowedApps = &apps
	}
	request, err := paDecodeHTTP[contract.ProjectAssistantEditRequest](w, r)
	if !edit.Changes() {
		edit = nil
	}
	return request, edit, err
}

// peelComputerEdit reads the body once and, when settings carries a
// computer field, removes those fields and restores the rest for the strict
// decoder. A body without them is restored byte for byte.
func peelComputerEdit(w http.ResponseWriter, r *http.Request) (*pa.ComputerEdit, error) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, commandBodyLimit))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return nil, paHTTPFailure(pa.CapacityFull, paBodyTooLargeField)
		}
		return nil, paHTTPFailure(pa.Invalid, "body")
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	edit := &pa.ComputerEdit{}
	var body map[string]json.RawMessage
	var settings map[string]json.RawMessage
	if json.Unmarshal(raw, &body) != nil || json.Unmarshal(body["settings"], &settings) != nil {
		return edit, nil
	}
	found := false
	for _, k := range computerSettingKeys {
		_, ok := settings[k]
		found = found || ok
	}
	if !found {
		return edit, nil
	}
	if v, ok := settings["computer_enabled"]; ok {
		var b bool
		if json.Unmarshal(v, &b) != nil {
			return nil, paHTTPFailure(pa.Invalid, "computer_enabled")
		}
		edit.Enabled = &b
	}
	if v, ok := settings["computer_allowed_apps"]; ok {
		apps := []string{}
		if json.Unmarshal(v, &apps) != nil || apps == nil {
			return nil, paHTTPFailure(pa.Invalid, "computer_allowed_apps")
		}
		edit.AllowedApps = &apps
	}
	for _, k := range computerSettingKeys {
		delete(settings, k)
	}
	if body["settings"], err = json.Marshal(settings); err != nil {
		return nil, err
	}
	rest, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	r.Body = io.NopCloser(bytes.NewReader(rest))
	return edit, nil
}
