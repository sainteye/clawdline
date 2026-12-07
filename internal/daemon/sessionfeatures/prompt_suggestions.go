package sessionfeatures

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/planner"
	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

const (
	generatedPromptSource = "generated"

	promptSuggestionTurnsLimit   = 64
	promptSuggestionRunsLimit    = 2
	promptSuggestionContextBytes = 4 << 10
	promptSuggestionTextRunes    = 160
	promptSuggestionMaxAge       = 5 * time.Minute
	promptSuggestionTimeout      = 12 * time.Second
)

type promptSuggestionJob struct {
	proposal contract.PromptSuggestion
	expires  time.Time
	cancel   context.CancelFunc
}

type promptSuggestions struct {
	mu       sync.Mutex
	enabled  bool
	running  int
	turns    map[string]*promptSuggestionJob
	model    func(context.Context, string, string, time.Duration) (string, error)
	readTurn func(session.Session) (string, string)
	changed  func(string)
}

func (p *promptSuggestions) usage() (turns, runs int) {
	if p == nil {
		return 0, 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.turns), p.running
}

func (s *Service) ReloadPromptSuggestions() {
	p := s.promptSuggestions
	if p == nil {
		return
	}
	p.mu.Lock()
	v, err := s.settingsFile().Read()
	enabled, _ := v.Bool(httptransport.PromptSuggestionSetting)
	enabled = enabled && err == nil
	changed := p.enabled != enabled
	p.enabled = enabled
	if !enabled {
		for _, job := range p.turns {
			job.proposal.Text = ""
			job.proposal.State = "none"
			if job.cancel != nil {
				job.cancel()
			}
		}
	}
	p.mu.Unlock()
	if changed {
		p.changed("")
	}
}

func promptTurn(item session.Session, now time.Time) (contract.PromptSuggestion, time.Time) {
	completed := item.Activity.PromptCompletedAt
	expires := completed.Add(promptSuggestionMaxAge)
	if item.State != session.StateIdle || item.Menu != nil ||
		item.PID <= 0 || item.ExpectedStart.IsZero() || item.ConversationID == "" ||
		completed.Before(item.ExpectedStart) || now.Before(completed) || !now.Before(expires) {
		return contract.PromptSuggestion{}, time.Time{}
	}
	switch item.Assistant {
	case session.AssistantCodex:
	case session.AssistantAntigravity, session.AssistantGrok:
		if item.Backend != session.BackendOwned || item.Binding != session.BindingProtocol {
			return contract.PromptSuggestion{}, time.Time{}
		}
	default:
		return contract.PromptSuggestion{}, time.Time{}
	}
	id := fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%d\x00%d\x00%d",
		item.ID, item.ConversationID, item.PID, item.ExpectedStart.UnixNano(), completed.UnixNano()))))
	return contract.PromptSuggestion{ID: id, Source: generatedPromptSource, ConversationID: item.ConversationID,
		State: "none", ObservedAt: completed.UnixMilli()}, expires
}

// observe exposes the current native turn and optionally starts one model job
// for an explicit composer read of that exact turn. List and screen reads
// without a turn ID only project the held answer.
func (p *promptSuggestions) observe(item session.Session, requested string, now time.Time) *contract.PromptSuggestion {
	if p == nil {
		return nil
	}
	turn, expires := promptTurn(item, now)
	if turn.ID == "" {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.enabled {
		return nil
	}
	if job := p.turns[turn.ID]; job != nil {
		value := job.proposal
		return &value
	}
	if requested != turn.ID || p.running >= promptSuggestionRunsLimit {
		return &turn
	}
	for key, job := range p.turns {
		if job.cancel == nil && !now.Before(job.expires) {
			delete(p.turns, key)
		}
	}
	if len(p.turns) >= promptSuggestionTurnsLimit {
		return &turn
	}
	ctx, cancel := context.WithCancel(context.Background())
	job := &promptSuggestionJob{proposal: turn, expires: expires, cancel: cancel}
	p.turns[turn.ID] = job
	p.running++
	go p.generate(ctx, item, job)
	return &turn
}

// Keep the opening and closing context without growing the model input. Long
// replies often state the outcome first and list open decisions at the end.
func promptSuggestionExcerpt(text string, limit int) string {
	text = httptransport.ScrubText(text)
	if len(text) <= limit {
		return text
	}
	const gap = "\n…\n"
	headBytes := (limit - len(gap)) / 2
	tailStart := len(text) - (limit - len(gap) - headBytes)
	for !utf8.RuneStart(text[tailStart]) {
		tailStart++
	}
	return httptransport.CapBytes(text, headBytes) + gap + strings.TrimSpace(text[tailStart:])
}

func (p *promptSuggestions) generate(ctx context.Context, item session.Session, job *promptSuggestionJob) {
	request, reply := p.readTurn(item)
	request = promptSuggestionExcerpt(request, promptSuggestionContextBytes/2)
	reply = promptSuggestionExcerpt(reply, promptSuggestionContextBytes/2)
	var text string
	if ctx.Err() == nil && request != "" && reply != "" {
		if value, err := p.model(ctx, request, reply, promptSuggestionTimeout); err == nil &&
			planner.NewPromptSuggestion(value, request, reply, promptSuggestionTextRunes) {
			// A new native turn can start while the model is answering.
			if currentRequest, currentReply := p.readTurn(item); currentRequest != "" && currentReply != "" {
				text = value
			}
		}
	}

	p.mu.Lock()
	now := time.Now()
	available := text != "" && ctx.Err() == nil && p.enabled && now.Before(job.expires)
	if available {
		job.proposal.Text = text
		job.proposal.State = "available"
		job.proposal.ObservedAt = max(now.UnixMilli(), job.proposal.ObservedAt+1)
	}
	job.cancel()
	job.cancel = nil
	p.running--
	p.mu.Unlock()
	if available {
		p.changed(item.ID)
	}
}

func (s *Service) newPromptSuggestions(p planner.Planner) *promptSuggestions {
	return &promptSuggestions{
		turns: make(map[string]*promptSuggestionJob),
		model: p.SuggestPrompt,
		readTurn: func(item session.Session) (string, string) {
			if !ownrecords.ProcessStart(item.PID).Equal(item.ExpectedStart) {
				return "", ""
			}
			if item.Assistant == session.AssistantCodex {
				return transcript.CodexPromptContext(s.recordPath(item), item.Activity.PromptCompletedAt)
			}
			if h := s.ownedHost(item.Assistant); h != nil {
				request, reply := h.PromptContext(item)
				if _, relayed := transcript.SessionMessage(request, 0); relayed {
					return "", ""
				}
				if _, notice := transcript.NoticeEntry(request, 0); !notice {
					return request, reply
				}
			}
			return "", ""
		},
		changed: func(id string) {
			if publish := s.runtime.PromptChanged; publish != nil {
				publish(id)
			}
		},
	}
}
