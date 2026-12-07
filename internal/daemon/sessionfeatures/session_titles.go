package sessionfeatures

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

const sessionTitlesKey = "session_titles"

// NormalizedSessionTitle is the retired app's Config.NormalizedSessionTitle:
// one visible line, with terminal control bytes and whitespace runs made into
// ordinary spaces. Empty is a deliberate clear.
func NormalizedSessionTitle(raw string) string {
	mapped := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, raw)
	return strings.Join(strings.Fields(mapped), " ")
}

func SessionTitleWithinLimit(title string) bool {
	return utf8.RuneCountInString(title) <= int(httptransport.CapacityLimit(capacity.SessionTitleCharacters))
}

// ownSessionTitles reads only this daemon's rows. A malformed row is skipped,
// as the retired Config did; a malformed settings file is refused by the
// settings adapter before a write can replace it.
func ownSessionTitles(v nextconfig.Values, now time.Time) []ownrecords.SessionTitle {
	var rows []ownrecords.SessionTitle
	if raw := v.Raw[sessionTitlesKey]; len(raw) > 0 {
		_ = json.Unmarshal(raw, &rows)
	}
	kept := rows[:0]
	maxAge := time.Duration(httptransport.CapacityLimit(capacity.SessionTitleAge)) * time.Second
	for _, row := range rows {
		row.Title = NormalizedSessionTitle(row.Title)
		if row.Automatic || row.Title == "" || !SessionTitleWithinLimit(row.Title) ||
			strings.TrimSpace(row.TerminalID) == "" || row.UpdatedAt == nil {
			continue
		}
		if maxAge > 0 && now.Sub(row.UpdatedAt.Time()) >= maxAge {
			continue
		}
		kept = append(kept, row)
	}
	sort.SliceStable(kept, func(i, j int) bool {
		return kept[i].UpdatedAt.Time().Before(kept[j].UpdatedAt.Time())
	})
	kept = newestPerConversation(kept)
	limit := int(httptransport.CapacityLimit(capacity.SessionTitleRows))
	if limit >= 0 && len(kept) > limit {
		kept = kept[len(kept)-limit:]
	}
	return kept
}

// newestPerConversation keeps one row per conversation, the last of rows
// sorted oldest first, so the newer name wins. A row without a conversation is
// a legacy terminal-addressed name and is kept as it is.
func newestPerConversation(rows []ownrecords.SessionTitle) []ownrecords.SessionTitle {
	last := map[string]int{}
	for i, row := range rows {
		if row.SessionID != nil && *row.SessionID != "" {
			last[*row.SessionID] = i
		}
	}
	kept := rows[:0]
	for i, row := range rows {
		if row.SessionID != nil && *row.SessionID != "" && last[*row.SessionID] != i {
			continue
		}
		kept = append(kept, row)
	}
	return kept
}

// WithOwnSessionTitles lays this daemon's manual names after the retired
// store's rows. The projection takes the last matching manual row, so a name
// chosen in the current product wins without modifying the retired app's file.
func (s *Service) WithOwnSessionTitles(base ownrecords.Snapshot, now time.Time) ownrecords.Snapshot {
	v, err := s.settingsFile().Read()
	if err != nil {
		return base
	}
	base.Titles = append(append([]ownrecords.SessionTitle(nil), base.Titles...), ownSessionTitles(v, now)...)
	base.TitlesKnown = true
	return base
}

// sameSessionTitle keys a name by conversation. A terminal address decides
// only when the row or the Session has no conversation, so a terminal reused by
// another conversation leaves the first conversation's name alone.
func sameSessionTitle(row ownrecords.SessionTitle, item session.Session) bool {
	if item.ConversationID != "" && row.SessionID != nil && *row.SessionID != "" {
		return *row.SessionID == item.ConversationID
	}
	return row.TerminalID == item.ID
}

// SaveSessionTitle replaces every current address for this conversation in
// one read-modify-write of config.json. The returned name is normalized; empty
// means the row was removed and the next label rung is visible again.
func (s *Service) SaveSessionTitle(item session.Session, raw string, now time.Time) (string, error) {
	title := NormalizedSessionTitle(raw)
	_, err := s.settingsFile().Change(func(v nextconfig.Values) (map[string]any, error) {
		rows := ownSessionTitles(v, now)
		kept := rows[:0]
		for _, row := range rows {
			if !sameSessionTitle(row, item) {
				kept = append(kept, row)
			}
		}
		rows = kept
		if title != "" {
			row := ownrecords.SessionTitle{Title: title, TerminalID: item.ID}
			if item.ConversationID != "" {
				id := item.ConversationID
				row.SessionID = &id
			}
			if started := ownrecords.ProcessStart(item.PID); !started.IsZero() {
				at := ownrecords.Seconds(float64(started.UnixNano()) / 1e9)
				row.StartedAt = &at
			}
			// A later /rename is a newer human utterance and retires this local
			// name. Capture the current transcript title only when the record
			// exists; before the first turn there is no baseline to compare.
			if path := s.recordPath(item); path != "" {
				if _, statErr := os.Stat(path); statErr == nil {
					row.SeenTranscriptPath = &path
					if item.CustomTitle != "" {
						seen := item.CustomTitle
						row.SeenCustomTitle = &seen
					}
				}
			}
			updated := ownrecords.Seconds(float64(now.UnixNano()) / 1e9)
			row.UpdatedAt = &updated
			rows = append(rows, row)
			limit := int(httptransport.CapacityLimit(capacity.SessionTitleRows))
			if limit >= 0 && len(rows) > limit {
				rows = rows[len(rows)-limit:]
			}
		}
		return map[string]any{sessionTitlesKey: rows}, nil
	})
	return title, err
}

// SessionDisplayLabel asks the same title ladder as the fleet list. It is used
// by the info route and by clearing a title, where the reply must name the rung
// that has just become visible instead of flashing the terminal's raw label.
func (s *Service) SessionDisplayLabel(ctx context.Context, item session.Session) string {
	live := daemonports.SessionLiveRecord(item)
	lives := []ownrecords.Live{live}
	view := ownrecords.Snapshot{}
	if s.runtime.Store != nil {
		records, release := daemonports.SessionRecordsContext(ctx)
		own, err := s.runtime.OwnOverlay(records, lives)
		release()
		if err == nil {
			view = view.With(own)
		}
	}
	view = s.WithOwnSessionTitles(view, time.Now())
	project := ""
	if s.runtime.ProjectLabel != nil {
		project = s.runtime.ProjectLabel(item.CWD)
	}
	if project == "" && item.CWD != "" {
		project = filepath.Base(item.CWD)
	}
	return daemonports.SessionRowLabel(item, view.TitleOf(live, item.CustomTitle, lives), project)
}

// PublishedSessionLabel uses the shared list's title without making a send
// wait for another scan or repeating the list's title and ledger reads.
func (s *Service) PublishedSessionLabel(item session.Session) string {
	if item.ConversationID == "" || s.runtime.PublishedList == nil {
		return ""
	}
	snapshot := s.runtime.PublishedList()
	for row := range snapshot.All {
		if row.TerminalID == item.ID && row.ConversationID == item.ConversationID &&
			string(row.Assistant) == string(item.Assistant) && row.Current {
			return row.Label
		}
	}
	return ""
}
