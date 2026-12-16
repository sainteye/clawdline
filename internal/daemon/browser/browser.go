package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"

	"github.com/sainteye/clawdline/internal/adapters/browserlaunch"
	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/app/browserbridge"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/auth"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/productcopy"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// The browser bridge (internal/app/browserbridge, docs/browser.md).
//
//   - POST /v1/browser/commands       an agent's command; machine token, live Session
//   - POST /v1/browser/host/poll      the native messaging host's long poll; machine token
//   - POST /v1/browser/host/results   the host's answers; machine token
//   - GET  /v1/browser/status         machine token, or a person who may read
//   - GET  /v1/browser/audit          machine token, or a person who may read
//   - POST /v1/browser/stop           {stopped}; the machine may only stop, a person may also resume
//   - POST /v1/browser/control        {tab, person}; a person who may send
//   - POST /v1/browser/person         {op, tab, args}; the person's own view and input
//   - POST /v1/browser/open           {conversation, url, layout?}; the person opens a Session tab, taken over from the start
//   - POST /v1/browser/mute           {conversation, muted}; one Session's new-site notification, a person who may send
//   - GET  /v1/browser/activity       ?conversation=; a Session's recent actions with a picture of each, a person who may read
//   - GET  /v1/browser/screenshot     ?tab=N[&quality=Q]; the same view as a read, which Cloud carries
//
// A person's status, activity, audit, screenshot, control, person, open and
// mute requests may name a Bot with bot_id and its current conversation
// instead of a Session (browser_bot_target.go); every other route is unchanged.
//   - GET/POST /v1/browser/settings   ordered automatic selection and new-site notifications; writing needs a person who may send
//   - GET  /v1/browser/setup          the setup guide's read (browser_launch.go)
//   - POST /v1/browser/launch         start Clawdline's own Chromium; a person who may send
//   - POST /v1/browser/connect        register the usual Chrome's native host for the stable folder; a person who may send
//
// Routes supplies the gated browser endpoints.
func (s *Service) Routes() []httptransport.RouteSpec {
	return []httptransport.RouteSpec{
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/browser/reminder"}, Handle: s.browserReminderRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/browser/commands"}, Handle: s.browserCommandRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/browser/host/poll"}, Handle: s.browserHostPollRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/browser/host/results"}, Handle: s.browserHostResultsRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/browser/status"}, Handle: s.browserStatusRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/browser/audit"}, Handle: s.browserAuditRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/browser/stop"}, Handle: s.browserStopRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/browser/control"}, Handle: s.browserControlRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/browser/person"}, Handle: s.browserPersonRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/browser/open"}, Handle: s.browserPersonOpenRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/browser/screenshot"}, Handle: s.browserScreenshotRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/browser/mute"}, Handle: s.browserMuteRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/browser/activity"}, Handle: s.browserActivityRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/browser/settings"}, Handle: s.browserSettingsRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/browser/setup"}, Handle: s.browserSetupRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/browser/prepare"}, Handle: s.browserPrepareRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/browser/connect"}, Handle: s.browserConnectRoute},
		{Route: httptransport.Route{Method: "*", Pattern: "/v1/browser/launch"}, Handle: s.browserLaunchRoute},
	}
}

// SetSettings serializes permission changes with bridge refreshes.
// The config remains the only persisted source of the enabled setting.
func (s *Service) SetSettings(f *nextconfig.File, changes map[string]any) (nextconfig.Values, error) {
	if _, ok := changes["browser_policy"]; ok {
		return s.setBrowserPolicySettings(f, changes)
	}
	if _, ok := changes["browser_mode"]; ok {
		return s.setBrowserPolicySettings(f, changes)
	}
	if _, ok := changes["browser_enabled"]; ok {
		return s.setBrowserPolicySettings(f, changes)
	}
	s.browserMu.Lock()
	defer s.browserMu.Unlock()
	return s.writeSettingsLocked(f, changes)
}

func (s *Service) browserMode() string {
	values, err := nextconfig.Open(s.cfg.Dir).Read()
	if err != nil {
		return nextconfig.BrowserModeNative
	}
	return values.BrowserMode()
}

func (s *Service) browserSetting(key string) bool {
	values, err := nextconfig.Open(s.cfg.Dir).Read()
	if err != nil {
		return false
	}
	on, _ := values.Bool(key)
	return on
}

// announceBrowserSite sends the person's chosen notification: once for each
// site a Session or a Bot conversation starts operating. It never blocks the
// command that caused it.
func (s *Service) announceBrowserSite(n browserbridge.NewSite) {
	if s.broker == nil || !s.browserSetting("browser_notify_new_site") {
		return
	}
	go func() {
		ctx := context.Background()
		notice, ok := s.browserSiteNotice(ctx, n)
		if !ok {
			return
		}
		if notice.bot.BotID != "" {
			_, _ = s.broker.MachineNotifyBot(ctx, notice.title, notice.body, notice.bot.BotID, notice.conversation)
		} else {
			_, _ = s.broker.MachineNotify(ctx, notice.title, notice.body, notice.session)
		}
	}()
}

// browserNoticeLabelRunes keeps a Bot's name inside the notification title.
const browserNoticeLabelRunes = 40

// browserSiteNotice is one new-site notification's words and destination.
type browserSiteNotice struct {
	title, body string
	// session is a terminal Session this machine watches, or empty: a Bot's
	// notice never lands on a terminal Session.
	session string
	// bot and conversation name the Bot conversation whose tab reached the
	// site; both are empty for a Session.
	bot          pa.BotKey
	conversation string
}

// browserSiteNotice words the notice for the owner that reached the site. A
// Bot owner names that Bot from its current stored row; when no current Bot
// derives the owner any longer (deleted, forgotten, another conversation),
// nothing is sent rather than naming the wrong Bot or a Session.
func (s *Service) browserSiteNotice(ctx context.Context, n browserbridge.NewSite) (browserSiteNotice, bool) {
	language := daemonports.ProductLanguage(s.cfg.Dir)
	if strings.HasPrefix(n.Conversation, browserbridge.BotOwnerPrefix) {
		if s.ownerBot == nil {
			return browserSiteNotice{}, false
		}
		bot, found, err := s.ownerBot(ctx, n.Conversation)
		if err != nil || !found {
			return browserSiteNotice{}, false
		}
		label := bot.Name
		if label == "" {
			label = bot.Key.BotID
		}
		// The title is held to 80 characters (notifyFields); a long name is
		// cut so the notice is still sent.
		if r := []rune(label); len(r) > browserNoticeLabelRunes {
			label = string(r[:browserNoticeLabelRunes-1]) + "…"
		}
		return browserSiteNotice{
			title:        productcopy.Format(language, "browser.bot_new_site.title", map[string]string{"label": label}),
			body:         productcopy.Format(language, "browser.bot_new_site.body", map[string]string{"label": label, "site": n.Site}),
			bot:          bot.Key,
			conversation: bot.ConversationID,
		}, true
	}
	label, sessionID := "Session", ""
	if s.broker != nil {
		if live, err := s.broker.LiveSession(ctx, n.Conversation); err == nil {
			sessionID = live.ID
			if live.Label != "" {
				label = live.Label
			}
		}
	}
	return browserSiteNotice{
		title:   productcopy.Format(language, "browser.new_site.title", map[string]string{"label": label}),
		body:    productcopy.Format(language, "browser.new_site.body", map[string]string{"site": n.Site}),
		session: sessionID,
	}, true
}

func readBrowserBody(w http.ResponseWriter, r *http.Request, limit int64, into any) bool {
	if r.Method != http.MethodPost {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST only")
		return false
	}
	return readBrowserJSON(w, r.Body, limit, into)
}

func readBrowserJSON(w http.ResponseWriter, body io.Reader, limit int64, into any) bool {
	raw, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err != nil || int64(len(raw)) > limit {
		httptransport.WriteRefusal(w, http.StatusRequestEntityTooLarge, "browser_bad_request", "The browser request is too large or unreadable.")
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(into) != nil {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "browser_bad_request", "The browser request is not valid JSON for this route.")
		return false
	}
	return true
}

func (s *Service) browserCommandRoute(w http.ResponseWriter, r *http.Request) {
	if !httptransport.MachineAuthed(r) {
		httptransport.WriteRefusal(w, http.StatusForbidden, "forbidden", "Only an agent on this machine may send browser commands.")
		return
	}
	var in struct {
		Conversation string          `json:"conversation"`
		Mode         string          `json:"browser_mode,omitempty"`
		Explicit     bool            `json:"explicit,omitempty"`
		Op           string          `json:"op"`
		Args         json.RawMessage `json:"args"`
	}
	var files *multipart.Reader
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if r.Method == http.MethodPost && mediaType == "multipart/form-data" {
		var err error
		files, err = r.MultipartReader()
		if err != nil {
			writeBrowserError(w, &browserbridge.ArgError{Code: browserbridge.BadRequest, Field: "paths", Message: "send the files using clawdline browser upload"})
			return
		}
		metadata, err := files.NextPart()
		if err != nil || metadata.FormName() != "command" || metadata.FileName() != "" {
			writeBrowserError(w, &browserbridge.ArgError{Code: browserbridge.BadRequest, Field: "args", Message: "send the command metadata ahead of the local files"})
			return
		}
		if !readBrowserJSON(w, metadata, browserbridge.MaxArgBytes+4096, &in) {
			return
		}
	} else if !readBrowserBody(w, r, browserbridge.MaxArgBytes+4096, &in) {
		return
	}
	if (in.Op == "upload") != (files != nil) {
		writeBrowserError(w, &browserbridge.ArgError{Code: browserbridge.BadRequest, Field: "paths", Message: "send local files using clawdline browser upload"})
		return
	}
	if s.broker == nil {
		httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "session_unresolved", "The live Session registry is unavailable.")
		return
	}
	if _, err := s.broker.LiveSession(r.Context(), in.Conversation); err != nil {
		httptransport.WriteRefusal(w, http.StatusForbidden, "session_unresolved", "Browser commands must come from a live Session on this machine.")
		return
	}
	policy, err := s.Policy()
	if err != nil {
		writeBrowserError(w, browserbridge.StateWriteFailed)
		return
	}
	var value json.RawMessage
	if files != nil {
		value, err = s.Profiles().DoSessionUpload(r.Context(), in.Conversation, in.Args, policy, in.Mode, in.Explicit, files)
	} else {
		value, err = s.Profiles().DoSession(r.Context(), in.Conversation, in.Op, in.Args, policy, in.Mode, in.Explicit)
	}
	if err != nil {
		writeBrowserError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httptransport.WriteJSON(w, map[string]any{"ok": true, "value": value})
}

func writeBrowserError(w http.ResponseWriter, err error) {
	var full *browserbridge.OpenTabsFull
	if errors.As(err, &full) {
		httptransport.WriteRefusal(w, http.StatusTooManyRequests, "browser_open_tab_limit", full.Error())
		return
	}
	// A refused argument names its field; a missing label keeps the page's words.
	var arg *browserbridge.ArgError
	if errors.As(err, &arg) {
		status := http.StatusBadRequest
		if arg.Code == browserbridge.NotFound {
			status = http.StatusUnprocessableEntity
		}
		httptransport.WriteRawRefusal(w, status, string(arg.Code), arg.Field+": "+arg.Message)
		return
	}
	if refusal, ok := browserbridge.IsRefusal(err); ok {
		switch refusal {
		case browserbridge.SetupRequired:
			daemonports.WriteBrowserSetupRequired(w)
		case browserbridge.ExtensionReloadRequired:
			httptransport.WriteRefusal(w, http.StatusConflict, string(refusal), "Chrome is connected and needs a newer Clawdline extension. Follow the extension update steps in Settings, Chrome.")
		case browserbridge.NativeTools:
			httptransport.WriteRefusal(w, http.StatusConflict, string(refusal), "Use this agent's native browser tools. If they are unavailable, consult the browser priority and automatic-selection switches before choosing another browser.")
		case browserbridge.SessionBusy:
			httptransport.WriteRefusal(w, http.StatusConflict, string(refusal), "This Session still has a browser operation in progress. Wait for its result before choosing another browser.")
		case browserbridge.WrongMode:
			httptransport.WriteRefusal(w, http.StatusConflict, string(refusal), "This Chrome profile is not the selected browser mode.")
		case browserbridge.Closing:
			httptransport.WriteRefusal(w, http.StatusConflict, string(refusal), "This tab is closing. Wait for its result before taking over or sending another command.")
		case browserbridge.Disabled:
			httptransport.WriteRefusal(w, http.StatusForbidden, string(refusal), "Automatic selection is off for this browser. Use Settings, Chrome, or honor the person's explicit request for this Session after setup is complete.")
		case browserbridge.StateWriteFailed:
			httptransport.WriteRefusal(w, http.StatusServiceUnavailable, string(refusal), "The browser control state could not be saved. Keep Clawdline running and retry before restarting. Browser use remains paused.")
		case browserbridge.SecretInputFailed:
			httptransport.WriteRefusal(w, http.StatusUnprocessableEntity, string(refusal), "Secret input could not be confirmed. Check the field before trying again.")
		case browserbridge.HostMissing:
			httptransport.WriteRefusal(w, http.StatusServiceUnavailable, string(refusal), "The Clawdline Chrome extension is not connected. Ask the person to install it or open Chrome; continue another way meanwhile.")
		case browserbridge.Stopped:
			httptransport.WriteRefusal(w, http.StatusConflict, string(refusal), "The person stopped the Clawdline browser channel. Do not retry until they resume it.")
		case browserbridge.PersonControlling:
			httptransport.WriteRefusal(w, http.StatusConflict, string(refusal), "The person has taken over this tab. Wait until they hand it back.")
		case browserbridge.OtherSessionsTab:
			httptransport.WriteRefusal(w, http.StatusConflict, string(refusal), "That tab belongs to another Session. Open your own tab.")
		case browserbridge.AgentTabsFull:
			httptransport.WriteRefusal(w, http.StatusTooManyRequests, string(refusal), "This Session reached its Chrome tab limit. Use an existing tab with navigate, or close a tab you finished using before opening another.")
		case browserbridge.QueueFull:
			httptransport.WriteRefusal(w, http.StatusTooManyRequests, string(refusal), "Too many browser commands are waiting. Try again shortly.")
		case browserbridge.TimedOut:
			httptransport.WriteRefusal(w, http.StatusGatewayTimeout, string(refusal), "The extension did not answer in time. The command may or may not have run; read the page before repeating it.")
		case browserbridge.NotTakenOver:
			httptransport.WriteRefusal(w, http.StatusConflict, string(refusal), "Take over the tab before typing or clicking in it.")
		case browserbridge.OtherDebugger:
			httptransport.WriteRefusal(w, http.StatusConflict, string(refusal), "Another program is already controlling this tab, so Clawdline cannot show or operate it. Close the other tool's control of the tab, or open a new tab.")
		case browserbridge.NotFound:
			httptransport.WriteRefusal(w, http.StatusUnprocessableEntity, string(refusal), "The page does not show a matching field or option.")
		case browserbridge.ElementAmbiguous:
			httptransport.WriteRefusal(w, http.StatusUnprocessableEntity, string(refusal), "More than one element matches. Give the name of the enclosing section.")
		case browserbridge.FieldUnavailable:
			httptransport.WriteRefusal(w, http.StatusUnprocessableEntity, string(refusal), "Choose an available field for this operation.")
		case browserbridge.NoSelection:
			httptransport.WriteRefusal(w, http.StatusUnprocessableEntity, string(refusal), "Select visible text in the page before copying or cutting it.")
		case browserbridge.SelectionTooBig:
			httptransport.WriteRefusal(w, http.StatusUnprocessableEntity, string(refusal), "The selected text is too large. Select a smaller portion.")
		case browserbridge.EditRejected:
			httptransport.WriteRefusal(w, http.StatusUnprocessableEntity, string(refusal), "The page did not apply the edit. Check the field before trying again.")
		case browserbridge.SharedTabClose:
			httptransport.WriteRefusal(w, http.StatusConflict, string(refusal), "Use release to return this shared tab to the person without closing it.")
		case browserbridge.NoTab:
			httptransport.WriteRefusal(w, http.StatusConflict, string(refusal), "This Session has no tab yet. Open one first.")
		default:
			httptransport.WriteRefusal(w, http.StatusBadRequest, string(refusal), "The browser command or its arguments are not valid.")
		}
		return
	}
	var ext *browserbridge.ExtensionError
	if errors.As(err, &ext) {
		httptransport.WriteRawRefusal(w, http.StatusUnprocessableEntity, "browser_page_error", ext.Message)
		return
	}
	httptransport.WriteRawRefusal(w, http.StatusInternalServerError, "internal", err.Error())
}

func (s *Service) browserHostPollRoute(w http.ResponseWriter, r *http.Request) {
	if !httptransport.MachineAuthed(r) {
		httptransport.WriteRefusal(w, http.StatusForbidden, "forbidden", "Only the browser host on this machine may poll.")
		return
	}
	var info browserbridge.HostInfo
	if !readBrowserBody(w, r, 4096, &info) {
		return
	}
	profiles := s.Profiles()
	if profiles.StateError() {
		writeBrowserError(w, browserbridge.StateWriteFailed)
		return
	}
	bridge, err := profiles.Channel(info.Mode)
	if err != nil || !bridge.AcceptsHost(info) {
		writeBrowserError(w, browserbridge.WrongMode)
		return
	}
	commands := bridge.Poll(r.Context(), info)
	w.Header().Set("Cache-Control", "no-store")
	httptransport.WriteJSON(w, struct {
		Commands          []browserbridge.Command `json:"commands"`
		ExtensionOutdated bool                    `json:"extension_outdated,omitempty"`
	}{
		Commands:          commands,
		ExtensionOutdated: info.Mode == "user_chrome" && info.Folder == "stable" && browserlaunch.ExtensionOlder(info.Version, browserlaunch.EmbeddedVersion()),
	})
}

func (s *Service) browserHostResultsRoute(w http.ResponseWriter, r *http.Request) {
	if !httptransport.MachineAuthed(r) {
		httptransport.WriteRefusal(w, http.StatusForbidden, "forbidden", "Only the browser host on this machine may answer.")
		return
	}
	var in struct {
		Mode    string                 `json:"browser_mode,omitempty"`
		Results []browserbridge.Result `json:"results"`
	}
	if !readBrowserBody(w, r, browserbridge.MaxResultBytes, &in) {
		return
	}
	if err := s.Profiles().Deliver(in.Mode, in.Results); err != nil {
		writeBrowserError(w, err)
		return
	}
	httptransport.WriteJSON(w, map[string]any{"ok": true})
}

func mayReadBrowser(r *http.Request) bool {
	if httptransport.MachineAuthed(r) {
		return true
	}
	v := httptransport.AccessOf(r).Verdict()
	return v.Allowed && v.Caps.Has(auth.Read)
}

func (s *Service) browserStatusRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET only")
		return
	}
	if !mayReadBrowser(r) {
		httptransport.WriteRefusal(w, http.StatusForbidden, "forbidden", "This needs a device that may read.")
		return
	}
	for key, values := range r.URL.Query() {
		if (key != "conversation" && key != "bot_id") || len(values) != 1 || values[0] == "" {
			writeBrowserError(w, browserbridge.BadRequest)
			return
		}
	}
	conversation := r.URL.Query().Get("conversation")
	if len(conversation) > 128 {
		writeBrowserError(w, browserbridge.BadRequest)
		return
	}
	target, ok := browserTargetFrom(r.URL.Query().Get("bot_id"), conversation)
	if !ok {
		writeBrowserError(w, browserbridge.BadRequest)
		return
	}
	owner := ""
	if target.named() {
		resolved, err := s.browserBotResolve(r.Context(), target.botID, target.conversation, false)
		if err != nil {
			writeBrowserTargetError(w, err)
			return
		}
		owner = resolved.Owner
		conversation = owner
	}
	policy, err := s.Policy()
	if err != nil {
		writeBrowserError(w, browserbridge.StateWriteFailed)
		return
	}
	mode, st, profiles := s.Profiles().SelectedStatus(conversation, policy)
	st = browserStatusView(st, owner)
	bundled := browserlaunch.EmbeddedVersion()
	type profileStatus struct {
		browserbridge.ProfileReadiness
		ExtensionOutdated bool `json:"extension_outdated"`
	}
	statusProfiles := make(map[string]profileStatus, len(profiles))
	for mode, profile := range profiles {
		statusProfiles[mode] = profileStatus{profile, profile.Connected && browserlaunch.ExtensionOlder(profile.Host.Version, bundled)}
	}
	// person_open names the Chrome a person's own open would use (POST
	// /v1/browser/open), or "" when none is connected; it is independent of
	// the agent's automatic selection, which may be native tools.
	personOpen := ""
	if conversation != "" {
		personOpen = s.Profiles().PersonOpenMode(conversation, policy)
	}
	enabled := mode != "native" && profiles[mode].Ready
	canOpen := enabled && st.OpenTabAvailable && !st.Stopped && !st.StateError
	reply := map[string]any{"ok": true, "mode": mode, "enabled": enabled, "can_open": canOpen, "person_open": personOpen, "extension_version": bundled, "person_navigate": true, "browser_policy": policy, "profiles": statusProfiles, "notify_new_site": s.browserSetting("browser_notify_new_site"), "status": st}
	if target.named() {
		// The view is published only while the same person still reaches
		// the same owner.
		if err := s.browserBotStill(r.Context(), target, false, owner); err != nil {
			writeBrowserTargetError(w, err)
			return
		}
		reply["owner"], reply["bot_id"], reply["conversation"] = owner, target.botID, target.conversation
	}
	w.Header().Set("Cache-Control", "no-store")
	httptransport.WriteJSON(w, reply)
}

// browserStatusView keeps a Bot's view to its own tabs and notification, and
// keeps every Bot's tabs out of a view that named no Bot.
func browserStatusView(st browserbridge.Status, owner string) browserbridge.Status {
	if owner == "" {
		return withoutBotTabs(st)
	}
	tabs := []browserbridge.TabInfo{}
	persons := []int{}
	for _, tab := range st.Tabs {
		if tab.Conversation != owner {
			continue
		}
		tabs = append(tabs, tab)
		if tab.Person {
			persons = append(persons, tab.Tab)
		}
	}
	muted := []string{}
	for _, conversation := range st.Muted {
		if conversation == owner {
			muted = append(muted, conversation)
		}
	}
	st.Tabs, st.PersonTabs, st.Muted = tabs, persons, muted
	return st
}

func (s *Service) browserAuditRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET only")
		return
	}
	if !mayReadBrowser(r) {
		httptransport.WriteRefusal(w, http.StatusForbidden, "forbidden", "This needs a device that may read.")
		return
	}
	limit := 200
	if v, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && v > 0 && v <= browserbridge.MaxAuditRows {
		limit = v
	}
	q := r.URL.Query()
	filter := browserbridge.AuditFilter{Conversation: q.Get("conversation"), Site: q.Get("site")}
	if len(filter.Conversation) > 128 || len(filter.Site) > 253 {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "browser_bad_request", "The Session or site to filter by is too long.")
		return
	}
	target, ok := browserTargetFrom(q.Get("bot_id"), filter.Conversation)
	if !ok || (q.Has("bot_id") && !target.named()) {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "browser_bad_request", "A Bot is named with its bot_id and current conversation together.")
		return
	}
	owner := ""
	if target.named() {
		resolved, err := s.browserBotResolve(r.Context(), target.botID, target.conversation, false)
		if err != nil {
			writeBrowserTargetError(w, err)
			return
		}
		owner = resolved.Owner
		filter.Conversation = owner
	} else {
		filter.Exclude = browserbridge.BotOwnerPrefix
	}
	if raw := q.Get("since"); raw != "" {
		since, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || since < 0 {
			httptransport.WriteRefusal(w, http.StatusBadRequest, "browser_bad_request", "since is a Unix time in seconds.")
			return
		}
		filter.Since = since
	}
	rows, pruned := s.Profiles().Find(filter, limit)
	if target.named() {
		if err := s.browserBotStill(r.Context(), target, false, owner); err != nil {
			writeBrowserTargetError(w, err)
			return
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	saved := ""
	if err := s.Profiles().JournalErr(); err != nil {
		saved = "The audit could not be written to disk; recent rows are kept only until the daemon restarts."
	}
	httptransport.WriteJSON(w, map[string]any{"ok": true, "rows": rows, "pruned": pruned, "journal_error": saved})
}

func (s *Service) browserStopRoute(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Stopped bool `json:"stopped"`
	}
	if !readBrowserBody(w, r, 256, &in) {
		return
	}
	if httptransport.MachineAuthed(r) {
		if !in.Stopped {
			httptransport.WriteRefusal(w, http.StatusForbidden, "browser_resume_person_only", "Only the person may resume browser use.")
			return
		}
	} else if !httptransport.MaySend(r) {
		httptransport.WriteRefusal(w, http.StatusForbidden, "forbidden", "This needs a device that may send.")
		return
	}
	if err := s.Profiles().SetStopped(in.Stopped); err != nil {
		writeBrowserError(w, err)
		return
	}
	httptransport.WriteJSON(w, map[string]any{"ok": true, "stopped": in.Stopped})
}

func (s *Service) browserControlRoute(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Mode         string `json:"browser_mode"`
		Tab          int    `json:"tab"`
		Person       bool   `json:"person"`
		BotID        string `json:"bot_id,omitempty"`
		Conversation string `json:"conversation,omitempty"`
	}
	if !readBrowserBody(w, r, 1024, &in) {
		return
	}
	if httptransport.MachineAuthed(r) || !httptransport.MaySend(r) {
		httptransport.WriteRefusal(w, http.StatusForbidden, "forbidden", "Only a person's device that may send can take over a tab.")
		return
	}
	target, ok := browserTargetFrom(in.BotID, in.Conversation)
	if in.Tab <= 0 || !ok || (!target.named() && in.Conversation != "") {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "browser_bad_request", "Name the tab to take over or hand back.")
		return
	}
	scope, _, err := s.browserPersonTarget(r.Context(), target, true)
	if err != nil {
		writeBrowserTargetError(w, err)
		return
	}
	if err := s.Profiles().SetPersonControlFor(scope, in.Mode, in.Tab, in.Person); err != nil {
		writeBrowserTargetError(w, err)
		return
	}
	httptransport.WriteJSON(w, map[string]any{"ok": true, "tab": in.Tab, "person": in.Person})
}

// browserPersonRoute is the live panel's: a screenshot needs a device that may
// read; a click, typing, a key or a scroll needs one that may send, and a tab
// the person has taken over.
func (s *Service) browserPersonRoute(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Mode         string          `json:"browser_mode"`
		Op           string          `json:"op"`
		Tab          int             `json:"tab"`
		Args         json.RawMessage `json:"args"`
		BotID        string          `json:"bot_id,omitempty"`
		Conversation string          `json:"conversation,omitempty"`
	}
	if !readBrowserBody(w, r, browserbridge.MaxArgBytes+4096, &in) {
		return
	}
	if httptransport.MachineAuthed(r) {
		httptransport.WriteRefusal(w, http.StatusForbidden, "forbidden", "This is the person's own view of a tab; agents use clawdline browser.")
		return
	}
	if in.Op == "screenshot" {
		if !mayReadBrowser(r) {
			httptransport.WriteRefusal(w, http.StatusForbidden, "forbidden", "This needs a device that may read.")
			return
		}
	} else if !httptransport.MaySend(r) {
		httptransport.WriteRefusal(w, http.StatusForbidden, "forbidden", "This needs a device that may send.")
		return
	}
	target, ok := browserTargetFrom(in.BotID, in.Conversation)
	if !ok || (!target.named() && in.Conversation != "") {
		writeBrowserError(w, browserbridge.BadRequest)
		return
	}
	write := in.Op != "screenshot"
	scope, owner, err := s.browserPersonTarget(r.Context(), target, write)
	if err != nil {
		writeBrowserTargetError(w, err)
		return
	}
	value, err := s.Profiles().PersonDoFor(r.Context(), scope, in.Mode, in.Op, in.Tab, in.Args)
	if err == nil && target.named() {
		err = s.browserBotStill(r.Context(), target, write, owner)
	}
	if err != nil {
		writeBrowserTargetError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httptransport.WriteJSON(w, map[string]any{"ok": true, "value": value})
}

// browserPersonOpenRoute opens a tab for a live Session at the person's own
// request, from the panel on this machine or a phone through Cloud
// (chrome-tab-open). The tab starts taken over by the person; the agent
// continues only after they hand it back. Agents open tabs with
// clawdline browser open instead.
func (s *Service) browserPersonOpenRoute(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Conversation string `json:"conversation"`
		URL          string `json:"url"`
		Layout       string `json:"layout,omitempty"`
		BotID        string `json:"bot_id,omitempty"`
	}
	if !readBrowserBody(w, r, browserbridge.MaxArgBytes+4096, &in) {
		return
	}
	if httptransport.MachineAuthed(r) {
		httptransport.WriteRefusal(w, http.StatusForbidden, "forbidden", "This is the person's own route; agents use clawdline browser open.")
		return
	}
	if !httptransport.MaySend(r) {
		httptransport.WriteRefusal(w, http.StatusForbidden, "forbidden", "This needs a device that may send.")
		return
	}
	target, ok := browserTargetFrom(in.BotID, in.Conversation)
	if !ok {
		writeBrowserError(w, browserbridge.BadRequest)
		return
	}
	var scope browserbridge.PersonTarget
	conversation := in.Conversation
	if target.named() {
		// A Bot has no live Session; the Host resolves it instead.
		var err error
		if scope, conversation, err = s.browserPersonTarget(r.Context(), target, true); err != nil {
			writeBrowserTargetError(w, err)
			return
		}
	} else {
		if s.broker == nil {
			httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "session_unresolved", "The live Session registry is unavailable.")
			return
		}
		if _, err := s.broker.LiveSession(r.Context(), in.Conversation); err != nil {
			httptransport.WriteRefusal(w, http.StatusConflict, "session_unresolved", "A tab can be opened only for a live Session.")
			return
		}
	}
	policy, err := s.Policy()
	if err != nil {
		writeBrowserError(w, browserbridge.StateWriteFailed)
		return
	}
	value, err := s.Profiles().PersonOpenFor(r.Context(), scope, conversation, in.URL, in.Layout, policy)
	if err != nil {
		writeBrowserTargetError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httptransport.WriteJSON(w, map[string]any{"ok": true, "value": value})
}

// browserScreenshotRoute is the person's view as a GET, so Clawdline Cloud can
// carry it as a read word (chrome-tab-screenshot) for a device that may read.
func (s *Service) browserScreenshotRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET only")
		return
	}
	if httptransport.MachineAuthed(r) || !mayReadBrowser(r) {
		httptransport.WriteRefusal(w, http.StatusForbidden, "forbidden", "This needs a person's device that may read.")
		return
	}
	target, ok := browserTargetFrom(r.URL.Query().Get("bot_id"), r.URL.Query().Get("conversation"))
	if !ok || (!target.named() && r.URL.Query().Has("conversation")) {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "browser_bad_request", "A Bot is named with its bot_id and current conversation together.")
		return
	}
	tab, err := strconv.Atoi(r.URL.Query().Get("tab"))
	if err != nil || tab <= 0 {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "browser_bad_request", "Name the tab to look at.")
		return
	}
	args := json.RawMessage(`{}`)
	if q, err := strconv.Atoi(r.URL.Query().Get("quality")); err == nil && q >= 20 && q <= 80 {
		args = json.RawMessage(`{"quality":` + strconv.Itoa(q) + `}`)
	}
	scope, owner, err := s.browserPersonTarget(r.Context(), target, false)
	if err != nil {
		writeBrowserTargetError(w, err)
		return
	}
	value, err := s.Profiles().PersonDoFor(r.Context(), scope, r.URL.Query().Get("browser_mode"), "screenshot", tab, args)
	if err == nil && target.named() {
		err = s.browserBotStill(r.Context(), target, false, owner)
	}
	if err != nil {
		writeBrowserTargetError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httptransport.WriteJSON(w, map[string]any{"ok": true, "value": value})
}

func (s *Service) browserMuteRoute(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Conversation string `json:"conversation"`
		Muted        bool   `json:"muted"`
		BotID        string `json:"bot_id,omitempty"`
	}
	if !readBrowserBody(w, r, 1024, &in) {
		return
	}
	if httptransport.MachineAuthed(r) || !httptransport.MaySend(r) {
		httptransport.WriteRefusal(w, http.StatusForbidden, "forbidden", "Only a person's device that may send can change a Session's notifications.")
		return
	}
	target, ok := browserTargetFrom(in.BotID, in.Conversation)
	if in.Conversation == "" || len(in.Conversation) > 128 || !ok {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "browser_bad_request", "Name the Session's conversation.")
		return
	}
	scope, owner, err := s.browserPersonTarget(r.Context(), target, true)
	if err != nil {
		writeBrowserTargetError(w, err)
		return
	}
	key := in.Conversation
	if target.named() {
		key = owner
	}
	if err := s.Profiles().SetMutedFor(scope, key, in.Muted); err != nil {
		writeBrowserTargetError(w, err)
		return
	}
	httptransport.WriteJSON(w, map[string]any{"ok": true, "conversation": in.Conversation, "muted": in.Muted})
}

// browserActivityRoute is the panel's list of what the Session did, with the
// small picture of the page after each action. The pictures are kept in
// memory only (browserbridge.MaxActivityThumbs).
func (s *Service) browserActivityRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET only")
		return
	}
	if httptransport.MachineAuthed(r) || !mayReadBrowser(r) {
		httptransport.WriteRefusal(w, http.StatusForbidden, "forbidden", "This needs a person's device that may read.")
		return
	}
	conversation := r.URL.Query().Get("conversation")
	target, ok := browserTargetFrom(r.URL.Query().Get("bot_id"), conversation)
	if conversation == "" || len(conversation) > 128 || !ok || (r.URL.Query().Has("bot_id") && !target.named()) {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "browser_bad_request", "Name the Session's conversation.")
		return
	}
	owner := ""
	if target.named() {
		resolved, err := s.browserBotResolve(r.Context(), target.botID, target.conversation, false)
		if err != nil {
			writeBrowserTargetError(w, err)
			return
		}
		owner = resolved.Owner
		conversation = owner
	}
	rows := s.Profiles().RecentActivity(conversation, browserbridge.MaxActivityThumbs)
	if target.named() {
		if err := s.browserBotStill(r.Context(), target, false, owner); err != nil {
			writeBrowserTargetError(w, err)
			return
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	httptransport.WriteJSON(w, map[string]any{"ok": true, "rows": rows})
}

// browserSettingsRoute carries only browser priority, automatic switches and
// notification preference to a sending person device, including through Cloud.
// Agent commands use the separate Session choice route and cannot write policy.
func (s *Service) browserSettingsRoute(w http.ResponseWriter, r *http.Request) {
	if httptransport.MachineAuthed(r) {
		httptransport.WriteRefusal(w, http.StatusForbidden, "forbidden", "Only the person may read or change the browser settings.")
		return
	}
	f := s.settings
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		if !mayReadBrowser(r) {
			httptransport.WriteRefusal(w, http.StatusForbidden, "forbidden", "This needs a device that may read.")
			return
		}
	case http.MethodPost:
		if !httptransport.MaySend(r) {
			httptransport.WriteRefusal(w, http.StatusForbidden, "forbidden", "This device may read, and not change the browser settings.")
			return
		}
		if contentType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || contentType != "application/json" {
			httptransport.WriteRefusal(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "A browser settings write is application/json.")
			return
		}
		var body map[string]json.RawMessage
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, capacity.DefaultModelsBodyBytes))
		if decoder.Decode(&body) != nil || body == nil || decoder.Decode(new(any)) != io.EOF {
			httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "That body is not a browser settings change.")
			return
		}
		changes := make(map[string]any, len(body))
		for name, raw := range body {
			if name != "browser_policy" && name != "browser_mode" && name != "browser_enabled" && name != "browser_notify_new_site" && name != "browser_open_tab_limit" {
				httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "Not a browser setting key: "+name)
				return
			}
			if name == "browser_policy" {
				policy, err := nextconfig.DecodeBrowserPolicy(raw)
				if err != nil {
					httptransport.WriteRefusal(w, http.StatusBadRequest, "browser_bad_request", "Choose each browser once in priority order with an automatic selection switch.")
					return
				}
				changes[name] = policy
				continue
			}
			if name == "browser_mode" {
				var mode string
				if json.Unmarshal(raw, &mode) != nil || (mode != nextconfig.BrowserModeNative && mode != nextconfig.BrowserModeUserChrome && mode != nextconfig.BrowserModeIsolated) {
					httptransport.WriteRefusal(w, http.StatusBadRequest, "browser_bad_request", "Choose native, user_chrome or isolated browser mode.")
					return
				}
				changes[name] = mode
				continue
			}
			if name == "browser_open_tab_limit" {
				var limit int64
				if json.Unmarshal(raw, &limit) != nil || limit < 1 || limit > 1<<31-1 {
					httptransport.WriteRefusal(w, http.StatusBadRequest, "invalid_browser_open_tab_limit", "Enter a positive whole number of tabs.")
					return
				}
				changes[name] = limit
				continue
			}
			var on bool
			if string(raw) != "true" && string(raw) != "false" || json.Unmarshal(raw, &on) != nil {
				httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "A browser setting must be a boolean.")
				return
			}
			changes[name] = on
		}
		if len(changes) != 0 {
			if _, err := s.SetSettings(f, changes); err != nil {
				daemonports.WriteSettingsFailure(w, f, err)
				return
			}
		}
	default:
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET or POST")
		return
	}
	values, err := f.Read()
	if err != nil {
		daemonports.WriteSettingsFailure(w, f, err)
		return
	}
	enabled, _ := values.Bool("browser_enabled")
	notify, _ := values.Bool("browser_notify_new_site")
	w.Header().Set("Cache-Control", "no-store")
	policy, err := values.BrowserPolicy()
	if err != nil {
		daemonports.WriteSettingsFailure(w, f, err)
		return
	}
	httptransport.WriteJSON(w, map[string]any{"browser_policy": policy, "browser_mode": values.BrowserMode(), "browser_enabled": enabled, "browser_notify_new_site": notify, "browser_open_tab_limit": openTabLimit(values)})
}
