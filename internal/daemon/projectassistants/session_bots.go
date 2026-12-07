package projectassistants

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/contract"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
	pahttp "github.com/sainteye/clawdline/internal/transport/http/projectassistants"
)

const sessionBotsPath = "/v1/orchestrator/bots"

func (s *botHTTP) sessionBots(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !sessionAuthed(r) || !httptransport.LoopbackPeer(r.RemoteAddr) || !httptransport.AccessOf(r).FromGate(s.gate()) {
		paWriteHTTPFailure(w, paHTTPFailure(pa.ScopeDenied, "orchestrator_token"))
		return
	}
	query, err := sessionBotQuery(r)
	if err != nil {
		paWriteHTTPFailure(w, err)
		return
	}

	// The machine token authorizes management here, separately from a
	// person's device grant. Ordinary Bot routes still require that grant.
	ctx := httptransport.WithoutRequestAccess(r.Context())
	host, err := s.charterHTTP().projectAssistantStartedHost(ctx)
	if err != nil {
		paWriteHTTPFailure(w, err)
		return
	}
	service, err := host.Service()
	if err != nil {
		paWriteHTTPFailure(w, err)
		return
	}
	identity, err := s.hostRuntime().Identity()
	if err != nil {
		paWriteHTTPFailure(w, err)
		return
	}
	machine := identity.MachineID
	authorize := func(ctx context.Context, key pa.BotKey, write bool) (app.Authority, error) {
		current, err := s.hostRuntime().Identity()
		if err != nil {
			return app.Authority{}, err
		}
		if current.MachineID != machine || current.AccountID != identity.AccountID {
			return app.Authority{}, paHTTPFailure(pa.ScopeDenied, "source_identity_changed")
		}
		source, err := s.hostRuntime().projectAssistantSource(ctx, key, write)
		if err != nil {
			return app.Authority{}, err
		}
		if source.Access == pa.Hidden {
			return app.Authority{}, paHTTPFailure(pa.Disabled, "source_feature")
		}
		principal := "session-bot-management:" + machine
		return app.Authority{
			PrincipalID: principal, ReaderID: principal, AuthorizationRevision: identity.AccountID + ":" + principal,
			Feature: pa.FeatureState{Enabled: source.Access == pa.Interactive, HasData: true}, Source: source,
		}, nil
	}
	service = service.WithAuthority(authorize)
	key := pa.BotKey{MachineID: machine, BotID: query.Get("bot_id")}
	var payload any
	write := r.Method != http.MethodGet
	if write {
		payload, err = s.writeSessionBot(w, r.WithContext(ctx), service, key)
	} else {
		payload, err = readSessionBots(ctx, service, key, query)
	}
	if err != nil {
		paWriteHTTPFailure(w, err)
		return
	}
	// A source change after a commit makes its acknowledgement uncertain.
	if _, err = authorize(ctx, key, write); err != nil {
		if write {
			err = paHTTPFailure(pa.OutcomeUnknown, "bot_management_publication")
		}
		paWriteHTTPFailure(w, err)
		return
	}
	httptransport.WriteJSON(w, payload)
}

func sessionBotQuery(r *http.Request) (url.Values, error) {
	if r.URL.EscapedPath() != sessionBotsPath {
		return nil, paHTTPFailure(pa.Invalid, "route")
	}
	var fields []string
	switch r.Method {
	case http.MethodGet:
		if r.URL.Query().Has("bot_id") {
			fields = []string{"bot_id"}
		} else {
			fields = []string{"query", "cursor", "page_size"}
		}
	case http.MethodPost:
	case http.MethodPatch, http.MethodPut, http.MethodDelete:
		fields = []string{"bot_id"}
	default:
		return nil, paHTTPFailure(pa.Invalid, "method")
	}
	query, err := paHTTPQuery(r, fields...)
	if err == nil && query.Has("bot_id") && !paHTTPSafeBotID(query.Get("bot_id")) {
		err = paHTTPFailure(pa.Invalid, "bot_id")
	}
	return query, err
}

func readSessionBots(ctx context.Context, service *app.Service, key pa.BotKey, query url.Values) (any, error) {
	if key.BotID != "" {
		bot, _, _, err := service.Get(ctx, key)
		return contract.SessionBotResult{Bot: sessionBotProfile(bot)}, err
	}
	size, err := paHTTPNumber(query, "page_size")
	if err != nil || size < 1 || size > pa.MaxPageRows {
		return nil, paHTTPFailure(pa.Invalid, "page_size")
	}
	page, err := service.List(ctx, pa.ListBots{
		MachineID: key.MachineID, Query: query.Get("query"), Cursor: query.Get("cursor"), PageSize: int(size),
	})
	if err != nil {
		return nil, err
	}
	items := make([]contract.SessionBotProfile, 0, len(page.Items))
	for _, item := range page.Items {
		items = append(items, sessionBotProfile(item.Bot))
	}
	return contract.SessionBotPage{MachineID: key.MachineID, Items: items, NextCursor: page.NextCursor}, nil
}

func (s *botHTTP) writeSessionBot(w http.ResponseWriter, r *http.Request, service *app.Service, key pa.BotKey) (any, error) {
	ctx := r.Context()
	keys := r.Header.Values("Idempotency-Key")
	if len(keys) != 1 || strings.TrimSpace(keys[0]) == "" {
		return nil, paHTTPFailure(pa.Invalid, "idempotency_key")
	}
	command := pa.Command{Key: key, IdempotencyKey: keys[0]}
	var bot pa.Bot
	var receipt pa.Receipt
	var err error
	switch r.Method {
	case http.MethodPost:
		in, decodeErr := paDecodeHTTP[contract.SessionBotCreate](w, r)
		if decodeErr != nil {
			return nil, decodeErr
		}
		command.Operation = pa.CreateOperation
		// A retry can reconstruct the same Bot and personal workspace using
		// just the key and the original options.
		command.Key.BotID = fmt.Sprintf("cli-%x", sha256.Sum256([]byte(keys[0])))
		bot, receipt, err = service.Create(ctx, command, pa.CreateBot{
			Target: pa.ProjectSelection{MachineID: key.MachineID, ProjectID: in.ProjectID},
			Name:   in.Name, Agent: pa.Agent(in.Agent), Instructions: in.Instructions,
			Appearance: pa.Appearance{Shape: pa.Blob, Color: pa.EntryColor}, PermissionPolicy: pa.Ask,
		})
	case http.MethodPatch:
		in, decodeErr := paDecodeHTTP[contract.SessionBotRename](w, r)
		if decodeErr != nil {
			return nil, decodeErr
		}
		command.Operation = pa.EditOperation
		bot, receipt, err = service.Edit(ctx, command, pa.EditBot{
			Name: in.Name, ExpectedVersion: in.ExpectedVersion, NameOnly: true,
		})
	case http.MethodPut:
		in, decodeErr := paDecodeHTTP[contract.SessionBotVisibility](w, r)
		if decodeErr != nil {
			return nil, decodeErr
		}
		command.Operation = pa.VisibilityOperation
		bot, receipt, err = service.SetHidden(ctx, command, in.Hidden)
	case http.MethodDelete:
		command.Operation = pa.DeleteOperation
		if err := service.Delete(ctx, command); err != nil {
			return nil, err
		}
		_ = s.hostRuntime().projectAssistantAttachments().RemoveBot(key)
		return map[string]any{"key": pahttp.WireBotKey(key), "deleted": true}, nil
	}
	if err != nil {
		return nil, err
	}
	return contract.SessionBotResult{Bot: sessionBotProfile(bot), ReceiptID: receipt.ID}, nil
}

func sessionBotProfile(bot pa.Bot) contract.SessionBotProfile {
	return contract.SessionBotProfile{
		Key: pahttp.WireBotKey(bot.Key), Name: bot.Name, Agent: contract.ProjectAssistantAgent(bot.Agent),
		Project: paWireProjectScope(bot.Project), Lead: bot.Lead, Hidden: bot.Hidden, Version: bot.Version,
	}
}
