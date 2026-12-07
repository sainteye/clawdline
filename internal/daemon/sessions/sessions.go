package sessions

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/icon"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// sessions answers the route the console actually reads.
func (s *sessionCore) ServeSessions(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	// The product every stream reads, when it is not older than one tick
	// (producer.go): a page's first read, the Cloud fleet's and the streams'
	// are one build of the machine, not one each. The build keeps the eight
	// seconds this route gave its own.
	var snapshot daemonports.SessionsSnapshot
	if r.URL.Query().Get("parts") == "list" && r.URL.Query().Get("fresh") == "1" {
		// A person's send must check the current execution against a scan
		// begun after the press, not the producer's previous list tick.
		fresh, err := s.lists().sessions.Since(time.Now())
		if err != nil {
			httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "execution_check_unavailable", "The current Session list could not be read.")
			return
		}
		snapshot = fresh
	} else {
		snapshot = s.lists().snapshot()
	}
	if look := r.URL.Query().Get("look"); look != "" {
		// A person pressed "read again" on a waiting Session whose question
		// has not come: that Session's screen is captured now rather than
		// served from what is held, and the list is built now rather than
		// taken from a product up to a tick old. The streams read the same
		// product, so the next event carries the question too.
		s.providers.Inventory().Held.Pressed(look)
		if fresh, err := s.lists().sessions.Since(time.Now()); err == nil {
			snapshot = fresh
		}
	}
	// A shared list snapshot may predate an icon file edit. Recompute only its
	// presentation marks for this response, without changing the producer's rows.
	if err := s.refreshSnapshotIcons(&snapshot); err != nil {
		httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "icon_store_unavailable", "Project icons could not be read.")
		return
	}
	if r.URL.Query().Get("parts") == "list" {
		// The Cloud fleet asks once per machine. Reuse the local single-machine
		// snapshot, including the fields used by the original row status line.
		// No transcript, menu or Git data leaves this route.
		type status struct {
			SessionID         string                        `json:"sessionId,omitempty"`
			EpicParent        *contract.EpicSessionParent   `json:"epic_parent,omitempty"`
			Persona           string                        `json:"persona,omitempty"`
			State             contract.SessionState         `json:"state"`
			WorkState         contract.WorkState            `json:"work_state"`
			ExecutionMode     contract.SessionExecutionMode `json:"execution_mode,omitempty"`
			ProviderBlock     string                        `json:"provider_block,omitempty"`
			WorkNote          string                        `json:"work_note,omitempty"`
			WorkProvenance    contract.WorkProvenance       `json:"work_provenance,omitempty"`
			WorkMovedBy       string                        `json:"work_moved_by,omitempty"`
			WorkPersonNeeded  *bool                         `json:"work_person_needed,omitempty"`
			Line              string                        `json:"line,omitempty"`
			BackgroundReading string                        `json:"background_reading,omitempty"`
			BackgroundOmitted int64                         `json:"background_omitted,omitempty"`
			Shells            []contract.SessionShell       `json:"shells,omitempty"`
			HeavyWork         *contract.SessionHeavyWork    `json:"heavy_work,omitempty"`
			Source            *contract.BearingsSource      `json:"source,omitempty"`
			Activity          *contract.SessionActivity     `json:"activity,omitempty"`
			Identity          contract.IdentityBinding      `json:"identity,omitempty"`
			AttentionCount    *int64                        `json:"attention_count,omitempty"`
			Owed              *contract.WorkOwed            `json:"owed,omitempty"`
			Acceptance        *contract.SessionAcceptance   `json:"acceptance,omitempty"`
			Disposition       *contract.WorkDisposition     `json:"disposition,omitempty"`
			Coordination      *contract.SessionCoordination `json:"coordination,omitempty"`
			// Recap is content (docs/session-recaps.md), and this list is
			// read only by this person's paired browsers, as the transcript is.
			Recap *contract.SessionRecap `json:"recap,omitempty"`
			// The signed ss/ rows carry these two; this list stands in for
			// them while ss/ has a gap, and without them the machine's
			// Clawdfather was drawn as an ordinary Session under its own title.
			MachineScope      bool                         `json:"machine_scope,omitempty"`
			CoordinatorBound  bool                         `json:"coordinator_bound,omitempty"`
			WaitingFor        []contract.SessionWaitTarget `json:"waiting_for,omitempty"`
			WaitingForOmitted int64                        `json:"waiting_for_omitted,omitempty"`
		}
		type presentation struct {
			Backend             contract.Backend   `json:"backend,omitempty"`
			Assistant           contract.Assistant `json:"assistant,omitempty"`
			ID                  string             `json:"id"`
			Title               string             `json:"title"`
			CWD                 string             `json:"cwd,omitempty"`
			ProjectKey          string             `json:"project_key,omitempty"`
			Icon                *contract.Icon     `json:"icon,omitempty"`
			ExecutionGeneration string             `json:"execution_generation,omitempty"`
			Status              status             `json:"status"`

			BotDispatch *contract.SessionBotDispatch `json:"bot_dispatch,omitempty"`
		}
		rows := make([]presentation, 0, len(snapshot.Sessions))
		for _, row := range snapshot.Sessions {
			rows = append(rows, presentation{Backend: row.Backend, Assistant: row.Assistant, ID: row.ID, Title: row.Label, CWD: row.CWD, ProjectKey: row.ProjectKey,
				Icon: row.Icon, ExecutionGeneration: row.ExecutionGeneration, BotDispatch: row.BotDispatch,
				Status: status{SessionID: row.SessionID, EpicParent: row.EpicParent, Persona: row.Persona, State: row.State, WorkState: row.WorkState, ExecutionMode: row.ExecutionMode, WorkNote: row.WorkNote, ProviderBlock: string(row.ProviderBlock),
					WorkProvenance: row.WorkProvenance, WorkMovedBy: row.WorkMovedBy,
					WorkPersonNeeded: row.WorkPersonNeeded, Line: row.Line, Shells: row.Shells, BackgroundReading: row.BackgroundReading, BackgroundOmitted: row.BackgroundOmitted,
					HeavyWork: row.HeavyWork, Source: row.Source, Activity: row.Activity,
					Identity: row.Identity, AttentionCount: row.AttentionCount,
					Owed: row.Owed, Acceptance: row.Acceptance,
					Disposition: row.Disposition, Coordination: row.Coordination, Recap: row.Recap,
					MachineScope: row.MachineScope, CoordinatorBound: row.Coordinator != nil,
					WaitingFor: row.WaitingFor, WaitingForOmitted: row.WaitingForOmitted}})
		}
		_ = json.NewEncoder(w).Encode(struct {
			At       int64          `json:"at"`
			Complete bool           `json:"complete"`
			Sessions []presentation `json:"sessions"`
		}{At: snapshot.At, Complete: daemonports.CloudListComplete(snapshot.Scan), Sessions: rows})
		return
	}
	_ = json.NewEncoder(w).Encode(snapshot)
}

// Use the broker destination rather than a worktree or the Session's current directory.
func (s *sessionCore) botDispatchProject(headers map[string]*contract.SessionBotDispatchProject, dir string) *contract.SessionBotDispatchProject {
	if !filepath.IsAbs(dir) {
		return nil
	}
	if header := headers[dir]; header != nil {
		return header
	}
	header := &contract.SessionBotDispatchProject{Key: dir, Name: filepath.Base(dir)}
	icons := s.projectIcons()
	if icons == nil {
		header.Icon = daemonports.WireIcon(icon.Generated(dir))
	} else {
		if label := strings.TrimSpace(icons.Label(dir)); label != "" {
			header.Name = label
		}
		header.Icon = daemonports.WireIcon(icons.For(dir))
	}
	headers[dir] = header
	return header
}

func (s *sessionCore) refreshSnapshotIcons(snapshot *daemonports.SessionsSnapshot) error {
	icons := s.projectIcons()
	if icons == nil {
		return nil
	}
	if err := icons.Refresh(); err != nil {
		return err
	}
	// A copy that stays a list when it is empty: appending nothing to a nil
	// slice gives nil, which went out as `"sessions": null`, and a machine with
	// no sessions then read as one still loading (the header waited forever).
	rows := make([]daemonports.SessionRowWire, len(snapshot.Sessions))
	copy(rows, snapshot.Sessions)
	projectHeaders := make(map[string]*contract.SessionBotDispatchProject)
	for i := range rows {
		rows[i].Icon = daemonports.WireIcon(icons.For(rows[i].CWD))
		if dispatch := rows[i].BotDispatch; dispatch != nil && dispatch.Project != nil {
			next := *dispatch
			next.Project = s.botDispatchProject(projectHeaders, dispatch.Project.Key)
			rows[i].BotDispatch = &next
		}
	}
	snapshot.Sessions = rows
	return nil
}
