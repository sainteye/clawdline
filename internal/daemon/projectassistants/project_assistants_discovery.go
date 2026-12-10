package projectassistants

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/projectassistanthost"
	"github.com/sainteye/clawdline/internal/adapters/store"
	board "github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/receipt"
	"github.com/sainteye/clawdline/internal/domain/work"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
	pahttp "github.com/sainteye/clawdline/internal/transport/http/projectassistants"
)

type discoveryAction struct {
	MachineID      string `json:"machine_id"`
	Action         string `json:"action"`
	ProjectID      string `json:"project_id"`
	ID             string `json:"id"`
	Topic          string `json:"topic"`
	IdempotencyKey string `json:"idempotency_key"`
	board.DiscoveryDecision
}

func (s *botHTTP) projectAssistantDiscovery(w http.ResponseWriter, r *http.Request, h *projectassistanthost.Host, key pa.BotKey) {
	ctx := r.Context()
	service, err := h.Service()
	if err != nil {
		paWriteHTTPFailure(w, err)
		return
	}
	bot, _, _, err := service.Get(ctx, key)
	if err != nil || bot.Hidden {
		if err == nil {
			err = paHTTPFailure(pa.NotFound, "discovery_bot")
		}
		paWriteHTTPFailure(w, err)
		return
	}
	switch r.Method {
	case http.MethodGet:
		result, err := s.discoveryRead(r, key)
		if err != nil {
			paWriteHTTPFailure(w, err)
			return
		}
		writeDiscovery(w, key, result)
	case http.MethodPost:
		q, err := paDecodeHTTP[discoveryAction](w, r)
		if err != nil || q.MachineID != key.MachineID || r.URL.RawQuery != "" ||
			q.IdempotencyKey == "" || q.IdempotencyKey != r.Header.Get("Idempotency-Key") {
			paWriteHTTPFailure(w, paHTTPFailure(pa.Invalid, "discovery_action"))
			return
		}
		a, err := s.hostRuntime().projectAssistantAuthority(ctx, key, true)
		if err != nil {
			paWriteHTTPFailure(w, err)
			return
		}
		switch q.Action {
		case "stop":
			if err := h.StopDiscovery(ctx, key, q.ID, a.PrincipalID); err != nil {
				paWriteHTTPFailure(w, err)
				return
			}
		case "judge":
			s.judgeProjectAssistantDiscovery(w, r, key, a.PrincipalID, q)
			return
		case "seen", "save_rule", "remove_rule":
			if err := s.discoveryAction(r, key, q); err != nil {
				paWriteHTTPFailure(w, err)
				return
			}
		default:
			paWriteHTTPFailure(w, paHTTPFailure(pa.Invalid, "discovery_action"))
			return
		}
		writeDiscovery(w, key, map[string]bool{"ok": true})
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func discoveryReply(key pa.BotKey, data any) map[string]any {
	return map[string]any{"contract_version": pa.ContractVersion, "key": pahttp.WireBotKey(key), "discovery": data}
}

func writeDiscovery(w http.ResponseWriter, key pa.BotKey, data any) {
	httptransport.WriteJSON(w, discoveryReply(key, data))
}

func (s *botHTTP) judgeProjectAssistantDiscovery(w http.ResponseWriter, r *http.Request, key pa.BotKey, actor string, q discoveryAction) {
	k, ok := daemonports.WorkKey(w, r, actor)
	if !ok {
		return
	}
	k.Scope += ".discovery"
	raw, _ := json.Marshal(q)
	previous, proceed := daemonports.ClaimReceipt(s.Store.Tasks.Receipts, w, r, k, httptransport.RequestDigest([]byte(key.BotID), raw), receipt.Policy{}, "idempotency_key_reused")
	if previous != nil {
		daemonports.WriteReceiptReplay(w, previous)
	}
	if !proceed {
		return
	}
	var answer []byte
	effect, err := board.NewDiscoveryService(&s.Store.Work.Items, &s.Store.Work.Assignments).JudgeDiscovery(r.Context(), key.MachineID, key.BotID, q.ID, actor, q.DiscoveryDecision,
		func(result board.WorkV2View) (receipt.Key, receipt.Answer) {
			reply := discoveryReply(key, map[string]any{"ok": true, "work_id": result.Item.ID, "version": q.Version + 1})
			answer, _ = json.Marshal(reply)
			return k, receipt.Answer{Status: http.StatusOK, Body: answer}
		})
	if err != nil {
		_ = s.Store.Tasks.Receipts.ReleaseReceipt(context.WithoutCancel(r.Context()), k)
		paWriteHTTPFailure(w, discoveryJudgmentFailure(err))
		return
	}
	if effect != 0 && s.Broker != nil && s.Broker.RunRecorded != nil {
		s.Broker.RunRecorded(r.Context(), []int64{effect})
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(answer)
}

func discoveryJudgmentFailure(err error) error {
	var conflict *board.WorkError
	if errors.As(err, &conflict) {
		switch conflict.Status {
		case http.StatusNotFound:
			return paHTTPFailure(pa.NotFound, "discovery_finding")
		case http.StatusConflict:
			return paHTTPFailure(pa.StaleVersion, "discovery_finding")
		case http.StatusTooManyRequests, http.StatusRequestEntityTooLarge:
			return paHTTPFailure(pa.CapacityFull, "discovery_finding")
		case http.StatusBadRequest, http.StatusUnprocessableEntity:
			return paHTTPFailure(pa.Invalid, "discovery_judgment")
		}
	}
	return paHTTPFailure(pa.OutcomeUnknown, "discovery_judgment")
}

func (s *botHTTP) discoveryRead(r *http.Request, key pa.BotKey) (any, error) {
	q, err := paHTTPQuery(r, "machine_id", "collection", "project_id", "round_id", "group", "type", "offset")
	if err != nil || q.Get("machine_id") != key.MachineID {
		return nil, paHTTPFailure(pa.Invalid, "discovery_query")
	}
	offset, err := strconv.Atoi(q.Get("offset"))
	if err != nil || offset < 0 {
		return nil, paHTTPFailure(pa.Invalid, "discovery_offset")
	}
	ctx := r.Context()
	project, round := q.Get("project_id"), q.Get("round_id")
	machine, bot := key.MachineID, key.BotID
	limit := capacity.MaximumDiscoveryInboxPageRows + 1
	switch q.Get("collection") {
	case "projects":
		return s.Store.Work.Assignments.DiscoveryProjects(ctx, machine, bot)
	case "cards":
		var ids []string
		if err := json.Unmarshal([]byte(round), &ids); err != nil || len(ids) == 0 || len(ids) > pa.MaxPageRows {
			return nil, paHTTPFailure(pa.Invalid, "discovery_card_messages")
		}
		rows, err := s.Store.Work.Assignments.DiscoveryCards(ctx, machine, bot, round, offset, limit)
		return discoveryPage(rows, offset), err
	case "rounds":
		rows, err := s.Store.Work.Assignments.DiscoveryRounds(ctx, machine, bot, project, offset, limit)
		return discoveryPage(rows, offset), err
	case "findings":
		rows, err := s.Store.Work.Assignments.DiscoveryProposals(ctx, machine, bot, project, q.Get("type"), q.Get("group"), round, limit)
		next := ""
		if len(rows) > capacity.MaximumDiscoveryInboxPageRows {
			rows = rows[:capacity.MaximumDiscoveryInboxPageRows]
			next = rows[len(rows)-1].ID
		}
		return map[string]any{"items": rows, "next": next}, err
	case "discarded":
		rows, err := s.Store.Work.Assignments.DiscoveryDiscarded(ctx, machine, bot, round, offset, limit)
		return discoveryPage(rows, offset), err
	case "rules":
		if err := s.discoveryProjectForBot(r, key, project); err != nil {
			return nil, err
		}
		rows, err := s.Store.Work.Assignments.DiscoveryRules(ctx, machine, project, offset, limit)
		return discoveryPage(rows, offset), err
	default:
		return nil, paHTTPFailure(pa.Invalid, "discovery_collection")
	}
}

func discoveryPage[T any](rows []T, offset int) map[string]any {
	next := 0
	if len(rows) > capacity.MaximumDiscoveryInboxPageRows {
		rows = rows[:capacity.MaximumDiscoveryInboxPageRows]
		next = offset + len(rows)
	}
	return map[string]any{"items": rows, "next": next}
}

func (s *botHTTP) discoveryProjectForBot(r *http.Request, key pa.BotKey, id string) error {
	rows, err := s.Store.Work.Assignments.DiscoveryProjects(r.Context(), key.MachineID, key.BotID)
	if err != nil {
		return err
	}
	for _, p := range rows {
		if p.ID == id {
			return nil
		}
	}
	return paHTTPFailure(pa.NotFound, "discovery_project")
}

func (s *botHTTP) discoveryAction(r *http.Request, key pa.BotKey, q discoveryAction) error {
	ctx := r.Context()
	if q.Action != "seen" {
		if err := s.discoveryProjectForBot(r, key, q.ProjectID); err != nil {
			return err
		}
	}
	return s.Store.Work.Items.WriteWorkV2(ctx, func(tx *store.WorkV2Tx) error {
		switch q.Action {
		case "save_rule":
			if strings.TrimSpace(q.Topic) == "" {
				return paHTTPFailure(pa.Invalid, "discovery_topic")
			}
			return tx.Discovery().PutDiscoveryRule(key.MachineID, q.ProjectID, work.DiscoveryRule{ID: q.IdempotencyKey, Topic: q.Topic, Reason: q.Reason})
		case "remove_rule":
			return tx.Discovery().RemoveDiscoveryRule(key.MachineID, q.ProjectID, q.ID)
		default:
			return tx.Discovery().DiscoverySeen(key.MachineID, key.BotID, time.Now())
		}
	})
}
