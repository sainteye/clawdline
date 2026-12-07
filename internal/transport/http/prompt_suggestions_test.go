package http

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/auth"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func RunCodexPromptSuggestionFollowsSettingsAndTheExactTurn(t *testing.T, mount MountSessions) {
	now := time.Now()
	item := session.Session{ID: "%19", PID: os.Getpid(), ExpectedStart: ownrecords.ProcessStart(os.Getpid()),
		Assistant: session.AssistantCodex, State: session.StateIdle, Backend: session.BackendTmux, ConversationID: "fixture"}
	item.Activity.PromptCompletedAt = now
	if item.ExpectedStart.IsZero() {
		t.Skip("no process start observation")
	}
	turn, _ := promptTurn(item, now)
	if turn.ID == "" {
		t.Fatal("no eligible completed turn")
	}
	started := make(chan string, 1)
	finished := make(chan string, 1)
	answer := make(chan struct{})
	s := &Server{cfg: config.Config{Dir: t.TempDir()}}
	s.readings = app.NewInventoryReading(func(context.Context) session.Inventory {
		return session.Inventory{Sessions: []session.Session{item}, Complete: true, ObservedAt: now, Sources: map[string]bool{session.OwningSource(item): true}}
	}, 0)
	s.promptSuggestions = &promptSuggestions{
		turns: map[string]*promptSuggestionJob{},
		readTurn: func(session.Session) (string, string) {
			return "Check the fixture TASK_SECRET=sample", "The fixture builds."
		},
		changed: func(id string) {
			if id != "" {
				finished <- id
			}
		},
		model: func(ctx context.Context, request, reply string, _ time.Duration) (string, error) {
			started <- request + ":" + reply
			select {
			case <-answer:
				return "Run the fixture tests.", nil
			case <-ctx.Done():
				return "", ctx.Err()
			}
		},
	}
	t.Cleanup(func() {
		_, _ = s.settingsFile().Set(map[string]any{promptSuggestionSetting: false})
		s.reloadPromptSuggestions()
	})
	handler := mount(t, s)
	local, _, err := s.CloudCredentials()
	if err != nil {
		t.Fatal(err)
	}
	_, reader, err := s.gate().auth.AddDeviceWithPermission("read-only phone", true)
	if err != nil {
		t.Fatal(err)
	}
	settings := func(method, body string) bool {
		t.Helper()
		r := httptest.NewRequest(method, "/v1/settings/workflow", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		s.workflowSettingsRoute(w, r)
		var got contract.WorkflowSettingsSnapshot
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != 200 || got.PromptSuggestions == nil {
			t.Fatalf("settings status %d: %s (%v)", w.Code, w.Body.String(), err)
		}
		return *got.PromptSuggestions
	}
	read := func(id, method string, composer bool, caps ...auth.Capability) *contract.PromptSuggestion {
		t.Helper()
		r := httptest.NewRequest(method, "/v1/sessions/%2519/screen?suggestion="+id, nil)
		if composer {
			r.Header.Set("X-Clawdline-Session-Composer", "1")
		}
		token := reader
		if auth.NewCaps(caps...).Has(auth.Send) {
			token = local
		}
		r.Host = "127.0.0.1"
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		var got testScreenAnswer
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != 200 || got.Screen.Text != nil {
			t.Fatalf("screen status %d: %s (%v)", w.Code, w.Body.String(), err)
		}
		return got.Screen.PromptSuggestion
	}
	if settings(http.MethodGet, "") || read(turn.ID, http.MethodGet, true, auth.Read, auth.Send) != nil {
		t.Fatal("suggestions enabled by default")
	}
	if !settings(http.MethodPost, `{"prompt_suggestions":true}`) {
		t.Fatal("switch did not enable suggestions")
	}
	for _, got := range []*contract.PromptSuggestion{
		read(turn.ID, http.MethodHead, true, auth.Read, auth.Send),
		read(turn.ID, http.MethodGet, false, auth.Read, auth.Send),
		read(turn.ID, http.MethodGet, true, auth.Read),
	} {
		if got != nil {
			t.Fatalf("a passive read claimed the current turn: %+v", got)
		}
	}
	if got := read(strings.Repeat("a", 64), http.MethodGet, true, auth.Read, auth.Send); got == nil || got.ID != turn.ID {
		t.Fatalf("expected read of the current baseline: %+v", got)
	}
	if count, _ := s.promptSuggestions.usage(); count != 0 {
		t.Fatalf("a passive or mismatched read launched a model: %d", count)
	}
	for range 3 {
		if got := read(turn.ID, http.MethodGet, true, auth.Read, auth.Send); got == nil || got.Text != "" || got.State != "none" {
			t.Fatalf("pending suggestion appeared as text: %+v", got)
		}
	}
	select {
	case got := <-started:
		if got != "Check the fixture:The fixture builds." {
			t.Fatalf("model input %q", got)
		}
	case <-time.After(time.Second):
		t.Fatal("no model invocation")
	}
	close(answer)
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("no publication after model completion")
	}
	if got := read(turn.ID, http.MethodGet, true, auth.Read, auth.Send); got == nil || got.Text != "Run the fixture tests." || got.ObservedAt <= turn.ObservedAt {
		t.Fatalf("completed suggestion: %+v", got)
	}
	newer := item
	newer.Activity.PromptCompletedAt = now.Add(time.Millisecond)
	got := s.promptSuggestions.observe(newer, turn.ID, now.Add(time.Millisecond))
	if got == nil || got.ID == turn.ID || got.Text != "" {
		t.Fatalf("old suggestion crossed a turn: %+v", got)
	}
	newer = item
	newer.ExpectedStart = now.Add(time.Millisecond)
	if got := s.promptSuggestions.observe(newer, turn.ID, now.Add(time.Millisecond)); got != nil {
		t.Fatalf("old suggestion crossed a process restart: %+v", got)
	}
	if settings(http.MethodPost, `{"prompt_suggestions":false}`) ||
		read(turn.ID, http.MethodGet, true, auth.Read, auth.Send) != nil {
		t.Fatal("turn remained visible after disabling")
	}
	if count, running := s.promptSuggestions.usage(); count != 1 || running != 0 {
		t.Fatalf("duplicate or unfinished model job: %d, %d", count, running)
	}
}

func TestDisablingCodexPromptSuggestionsCancelsAStartedJob(t *testing.T) {
	now := time.Now()
	item := session.Session{ID: "%19", PID: 7, ExpectedStart: now.Add(-time.Second),
		Assistant: session.AssistantCodex, State: session.StateIdle, ConversationID: "fixture"}
	item.Activity.PromptCompletedAt = now
	turn, _ := promptTurn(item, now)
	started := make(chan struct{})
	cancelled := make(chan struct{})
	s := &Server{cfg: config.Config{Dir: t.TempDir()}}
	s.promptSuggestions = &promptSuggestions{
		enabled: true,
		turns:   map[string]*promptSuggestionJob{},
		readTurn: func(session.Session) (string, string) {
			return "Check the fixture.", "The fixture builds."
		},
		changed: func(string) {},
		model: func(ctx context.Context, _, _ string, _ time.Duration) (string, error) {
			close(started)
			<-ctx.Done()
			close(cancelled)
			return "A late answer from the generator.", nil
		},
	}
	s.promptSuggestions.observe(item, turn.ID, now)
	defer s.reloadPromptSuggestions()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("no model invocation")
	}
	s.reloadPromptSuggestions()
	select {
	case <-cancelled:
	case <-time.After(time.Second):
		t.Fatal("disabling did not cancel the model invocation")
	}
	if got := s.promptSuggestions.observe(item, turn.ID, now); got != nil {
		t.Fatalf("disabled suggestions exposed an in-flight result: %+v", got)
	}
}

func TestGeneratedPromptSuggestionOnlyPublishesNewFollowUps(t *testing.T) {
	const request = "核對展覽預覽頁。"
	const reply = "剛才為了確認預覽畫面，我想沿用已經開啟的分頁；但搜尋分頁的範圍太大，讀到了其他頁面標題。暫存檔已清除，手機排版還沒驗證。"
	for _, tc := range []struct {
		name, candidate string
		err             error
		want            bool
	}{
		{name: "assistant summary", candidate: "為了確認預覽畫面，我想沿用已經開啟的分頁，但搜尋分頁的範圍太大，讀到了其他頁面標題。"},
		{name: "copied closing clause", candidate: "我本來要打開展覽預覽，搜尋結果有誤，讀到了其他頁面標題。"},
		{name: "repeated request", candidate: "核對展覽預覽頁！"},
		{name: "actual follow-up", candidate: "幫我用手機尺寸看一下預覽頁的排版。", want: true},
		{name: "first-person follow-up", candidate: "我想先看手機橫向畫面的截圖。", want: true},
		{name: "quota exhausted", err: errors.New("usage limit reached")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Now()
			item := session.Session{ID: "%1", PID: 7, ExpectedStart: now.Add(-time.Second),
				Assistant: session.AssistantCodex, State: session.StateIdle, ConversationID: "fixture"}
			item.Activity.PromptCompletedAt = now
			turn, expires := promptTurn(item, now)
			ctx, cancel := context.WithCancel(context.Background())
			job := &promptSuggestionJob{proposal: turn, expires: expires, cancel: cancel}
			var changes []string
			p := &promptSuggestions{
				enabled: true, running: 1, turns: map[string]*promptSuggestionJob{turn.ID: job},
				readTurn: func(session.Session) (string, string) { return request, reply },
				model:    func(context.Context, string, string, time.Duration) (string, error) { return tc.candidate, tc.err },
				changed:  func(id string) { changes = append(changes, id) },
			}
			p.generate(ctx, item, job)
			got := p.observe(item, "", now)
			if tc.want {
				if got.State != "available" || got.Text != tc.candidate || len(changes) != 1 {
					t.Fatalf("expected suggestion and one update: %+v, %v", got, changes)
				}
			} else if got.State != "none" || got.Text != "" || len(changes) != 0 {
				t.Fatalf("expected quiet failure: %+v, %v", got, changes)
			}
		})
	}
}

func TestPromptSuggestionExcerptKeepsTheFollowUpInTheClosingText(t *testing.T) {
	const limit = promptSuggestionContextBytes / 2
	start, end := "確認視覺稿。", "還需要核對手機版。"
	raw := start + strings.Repeat("展", limit) + end
	got := promptSuggestionExcerpt(raw, limit)
	if len(got) > limit || !strings.HasPrefix(got, start) || !strings.HasSuffix(got, end) || !utf8.ValidString(got) {
		t.Fatalf("excerpt lost its bounds or context: %q", got)
	}
	if raw := "  短訊息。  "; promptSuggestionExcerpt(raw, limit) != strings.TrimSpace(raw) {
		t.Fatal("short context was changed beyond trimming")
	}
}
