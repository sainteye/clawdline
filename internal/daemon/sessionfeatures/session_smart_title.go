package sessionfeatures

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/planner"
	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// SmartSessionTitle spends one receipted request with at most two model turns and
// makes its answer durable through the same local title store as manual edits.
func (s *Service) SmartSessionTitle(w http.ResponseWriter, r *http.Request, id string, findContext context.Context) {
	item, err := s.runtime.Find(findContext, id)
	if err != nil {
		daemonports.WriteActionRefusal(w, err)
		return
	}
	first, err := s.firstRequest(item)
	if errors.Is(err, transcript.ErrNoRecord) || errors.Is(err, transcript.ErrNotFound) {
		httptransport.WriteRefusal(w, http.StatusConflict, "conversation_empty",
			"This session has no first request to name yet. Send its first message, then try again.")
		return
	}
	if err != nil {
		httptransport.WriteRefusal(w, http.StatusConflict, "conversation_unreadable",
			"This session's first request could not be read, so no model turn was started.")
		return
	}
	if daemonports.ScrubText(first) == "" {
		httptransport.WriteRefusal(w, http.StatusConflict, "conversation_empty",
			"This session has no first request to name yet. Send its first message, then try again.")
		return
	}

	assistant, err := s.namingAssistantFor(item)
	if err != nil {
		daemonports.WriteSettingsFailure(w, s.settingsFile(), err)
		return
	}
	if !s.enterIntent() {
		httptransport.WriteRefusal(w, http.StatusTooManyRequests, "busy",
			"This machine is already using both small-turn slots. Try again in a moment.")
		return
	}
	defer s.leaveIntent()
	s.intentRun.Lock()
	defer s.intentRun.Unlock()

	started := time.Now()
	asked := namingText(s.gatherNamingContext(findContext, item, first))
	title, namedBy, tried, err := s.nameWith(r.Context(), asked, assistant)
	ms := time.Since(started).Milliseconds()
	if errors.Is(err, planner.ErrNoPlanner) {
		log.Printf("audit session.smart_title assistant=%s tried=%s ms=%d ok=0 why=no_planner", assistant, tried, ms)
		httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "no_namer",
			"The naming assistant selected in Settings is not installed on this machine.")
		return
	}
	if errors.Is(err, planner.ErrOutOfQuota) {
		log.Printf("audit session.smart_title assistant=%s tried=%s ms=%d ok=0 why=out_of_quota", assistant, tried, ms)
		httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "namer_out_of_quota",
			"The naming assistant selected in Settings has no usage left on its account. No title was changed.")
		return
	}
	if err != nil {
		log.Printf("audit session.smart_title assistant=%s tried=%s ms=%d ok=0 why=failed", assistant, tried, ms)
		httptransport.WriteRefusal(w, http.StatusBadGateway, "naming_failed",
			"The naming assistant did not return a usable title. No title was changed.")
		return
	}
	title = NormalizedSessionTitle(title)
	if title == "" || !SessionTitleWithinLimit(title) {
		log.Printf("audit session.smart_title assistant=%s tried=%s ms=%d ok=0 why=invalid_title", assistant, tried, ms)
		httptransport.WriteRefusal(w, http.StatusBadGateway, "naming_failed",
			"The naming assistant did not return a usable title. No title was changed.")
		return
	}
	// Naming can spend a model turn. The terminal ID may have been reused while
	// that turn ran, so the title must still belong to the selected execution.
	if !s.runtime.RecheckPinnedTarget(w, r, id) {
		return
	}
	title, err = s.SaveSessionTitle(item, title, time.Now())
	if err != nil {
		httptransport.WriteRefusal(w, http.StatusInternalServerError, "title_not_saved", "the session title could not be saved")
		return
	}
	log.Printf("audit session.smart_title assistant=%s tried=%s ms=%d ok=1", assistant, tried, ms)
	httptransport.WriteJSON(w, contract.SessionTitleReply{
		OK: true, Title: title, DisplayTitle: s.SessionDisplayLabel(findContext, item), NamedBy: contract.Assistant(namedBy),
		LocalApplied: true, Downstream: "local_only", DownstreamSynced: false,
	})
}

func (s *Service) firstRequest(item session.Session) (string, error) {
	if s.firstSessionRequest != nil {
		return s.firstSessionRequest(item)
	}
	if item.Backend == session.BackendOwned && item.Binding == session.BindingProtocol {
		if h := s.ownedHost(item.Assistant); h != nil {
			return h.FirstRequest(context.Background(), item)
		}
		return "", errors.New("owned session history unavailable")
	}
	path := s.recordPath(item)
	if path == "" {
		return "", transcript.ErrNoRecord
	}
	return transcript.FirstUser(path, string(item.Assistant))
}

// autoNamingOrder is who `auto` asks, in order. A failed or unusable answer
// moves to the other assistant, for at most two model turns per request.
var autoNamingOrder = []string{"claude", "codex"}

// nameWith runs the naming turn for the assistant chosen in Settings, each
// attempt under its own deadline. tried is every assistant asked and how it
// ended, for the audit line. When every `auto` candidate is out of usage the
// error is ErrOutOfQuota; when none is installed, ErrNoPlanner.
func (s *Service) nameWith(ctx context.Context, first, assistant string) (title, namedBy, tried string, err error) {
	order := []string{assistant}
	if assistant == "auto" {
		order = autoNamingOrder
	}
	var said []string
	var lastErr error
	quota := false
	failed := false
	for _, candidate := range order {
		turn, cancel := context.WithTimeout(ctx, time.Duration(httptransport.CapacityLimit(capacity.IntentPlannerSeconds))*time.Second)
		title, err = s.namer()(turn, first, candidate)
		cancel()
		switch {
		case err == nil:
			title = NormalizedSessionTitle(title)
			if title == "" || !SessionTitleWithinLimit(title) {
				said = append(said, candidate+":invalid_title")
				failed = true
				err = errors.New("naming assistant returned an invalid title")
				break
			}
			said = append(said, candidate+":ok")
			return title, candidate, strings.Join(said, ","), nil
		case errors.Is(err, planner.ErrOutOfQuota):
			quota = true
			said = append(said, candidate+":out_of_quota")
		case errors.Is(err, planner.ErrNoPlanner):
			said = append(said, candidate+":not_installed")
		default:
			failed = true
			said = append(said, candidate+":failed")
		}
		lastErr = err
		if ctx.Err() != nil {
			break
		}
	}
	if failed {
		if lastErr == nil || errors.Is(lastErr, planner.ErrNoPlanner) || errors.Is(lastErr, planner.ErrOutOfQuota) {
			lastErr = errors.New("naming assistant did not return a usable title")
		}
		return "", "", strings.Join(said, ","), lastErr
	}
	if quota {
		lastErr = fmt.Errorf("%w: %v", planner.ErrOutOfQuota, lastErr)
	}
	if lastErr == nil {
		lastErr = planner.ErrNoPlanner
	}
	return "", "", strings.Join(said, ","), lastErr
}

func (s *Service) namer() func(context.Context, string, string) (string, error) {
	if s.nameSession != nil {
		return s.nameSession
	}
	p := planner.New()
	p.Timeout = time.Duration(httptransport.CapacityLimit(capacity.IntentPlannerSeconds)) * time.Second
	return p.Name
}

func (s *Service) namingAssistant() (string, error) {
	values, err := s.settingsFile().Read()
	if err != nil {
		return "", err
	}
	if named, ok := values.String("auto_name_assistant"); ok {
		if named == "session" || named == "claude" || named == "codex" || named == "antigravity" || named == "auto" {
			return named, nil
		}
		return "codex", nil
	}
	return "session", nil
}

func (s *Service) namingAssistantFor(item session.Session) (string, error) {
	named, err := s.namingAssistant()
	if err != nil {
		return "", err
	}
	if named == "session" {
		switch item.Assistant {
		case session.AssistantClaude:
			return "claude", nil
		case session.AssistantCodex:
			return "codex", nil
		case session.AssistantAntigravity:
			return "antigravity", nil
		default:
			return "codex", nil
		}
	}
	return named, nil
}
