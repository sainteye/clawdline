package sessions

import (
	"context"
	"encoding/json"
	"time"
	"unicode/utf8"

	"github.com/sainteye/clawdline/internal/adapters/sessionfiles"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/copilot"
	"github.com/sainteye/clawdline/internal/domain/voicework"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func outputArtifactMeasure(stateDir string, index int) func() capacity.Reading {
	return func() capacity.Reading {
		sessions, bytes, largest, files, path, err := sessionfiles.New(stateDir).Usage()
		if err != nil {
			return capacity.Unmeasured(err.Error())
		}
		values := [5]int64{int64(sessions), bytes, largest, files, path}
		return capacity.Reading{Known: true, Used: values[index], Note: "durable output indexes; source file bytes are not copied into the store"}
	}
}

func (p pictures) artifactsImageMeasure(size bool) func() capacity.Reading {
	return func() capacity.Reading {
		if p.store == nil {
			return capacity.Unmeasured("this server keeps no picture store")
		}
		count, bytes := p.store.Readings(time.Now())
		if size {
			return bytes
		}
		return count
	}
}

func (p pictures) artifactsDropMeasure(young bool) func() capacity.Reading {
	return func() capacity.Reading {
		if p.drops == nil {
			return capacity.Unmeasured("this server keeps no drop cache")
		}
		if young {
			return p.drops.YoungReading()
		}
		return p.drops.Reading()
	}
}

func (s *Service) iconsSavedMeasure() capacity.Reading {
	if s.runtime.Media.SavedIcons == nil {
		return capacity.Reading{Known: true, Note: "no icon registry attached"}
	}
	return capacity.Reading{Known: true, Used: s.runtime.Media.SavedIcons()}
}

func (s *Service) screensCaptureSlotsMeasure() capacity.Reading {
	if s.runtime.Media.ScreenCaptureSlots == nil {
		return capacity.Reading{Known: true, Note: "this inventory takes no screen captures"}
	}
	return s.runtime.Media.ScreenCaptureSlots()
}

// ArtifactsCapacityMeasures measures every row of the register's "artifacts" area
// (capacity.AreaOf), one reading per row.
func (s *Service) ArtifactsCapacityMeasures() map[string]func() capacity.Reading {
	questionZero := func() capacity.Reading {
		return capacity.Reading{Known: true, Used: 0, Note: "demand-only question analysis; source revision and conversation identity remain pinned"}
	}
	autoContinueDefault := func() capacity.Reading {
		return capacity.Reading{Known: true, Used: int64((copilot.Settings{}).Effective().WorkAutoContinue), Note: "voice module not wired"}
	}
	measures := map[string]func() capacity.Reading{
		"voice.question_replies":                      questionZero,
		"voice.question_pages":                        questionZero,
		"voice.question_input_characters":             questionZero,
		"voice.question_contexts":                     questionZero,
		"voice.question_context_seconds":              questionZero,
		"voice.question_concurrent":                   questionZero,
		"voice.question_output_tokens":                questionZero,
		"voice.github_change_rows":                    httptransport.NoteReading("per-report cap on commit rows; incomplete history is marked in the report"),
		"voice.github_change_characters":              httptransport.NoteReading("per-commit cap on the characters of evidence handed to the call"),
		"voice.github_response_bytes":                 httptransport.NoteReading("per-GitHub response cap for release and commit history reads"),
		"voice.github_read_seconds":                   httptransport.NoteReading("per-request deadline for reading GitHub history"),
		"voice.work_auto_continue":                    autoContinueDefault,
		"voice.work_request_milliseconds":             httptransport.NoteReading("per-workspace-request transport deadline; no automatic retry of a mutation"),
		"voice.work_execution_milliseconds":           httptransport.NoteReading("per-tool execution deadline; an expired write stays unknown"),
		"voice.work_poll_milliseconds":                httptransport.NoteReading("client refresh interval while the workspace or a call is open"),
		"voice.work_heartbeat_milliseconds":           httptransport.NoteReading("client heartbeat interval while executing a task"),
		"voice.work_plan_rounds":                      func() capacity.Reading { return s.voiceWorkCapacity("plan_rounds") },
		"voice.work_progress":                         func() capacity.Reading { return s.voiceWorkCapacity("progress") },
		"voice.work_records":                          func() capacity.Reading { return s.voiceWorkCapacity("records") },
		"voice.work_text_characters":                  func() capacity.Reading { return s.voiceWorkCapacity("text_characters") },
		"voice.work_state_bytes":                      func() capacity.Reading { return s.voiceWorkCapacity("state_bytes") },
		"voice.work_plan_inputs":                      func() capacity.Reading { return s.voiceWorkCapacity("plan_inputs") },
		"voice.work_parallel_reads":                   func() capacity.Reading { return s.voiceWorkCapacity("parallel_reads") },
		"voice.work_lease_seconds":                    func() capacity.Reading { return s.voiceWorkCapacity("lease_seconds") },
		"voice.work_request_bytes":                    func() capacity.Reading { return s.voiceWorkCapacity("request_bytes") },
		"artifacts.output_files":                      outputArtifactMeasure(s.dir, 3),
		"artifacts.output_index_bytes":                outputArtifactMeasure(s.dir, 2),
		"artifacts.output_path_bytes":                 outputArtifactMeasure(s.dir, 4),
		"artifacts.output_sessions":                   outputArtifactMeasure(s.dir, 0),
		"artifacts.output_store_bytes":                outputArtifactMeasure(s.dir, 1),
		"artifacts.video_bytes":                       httptransport.NoteReading("per-file guard; browser Blob released on navigation"),
		"artifacts.video_chunk_bytes":                 httptransport.NoteReading("per-read guard; one sequential chunk per viewer"),
		"artifacts.report_total_image_pixels":         httptransport.NoteReading("per-report cumulative decoded pixel guard; later images beyond the budget are omitted"),
		"artifacts.report_image_side":                 httptransport.NoteReading("per-image decoded side guard; invalid report images are omitted"),
		"artifacts.report_image_pixels":               httptransport.NoteReading("per-image decoded pixel guard; invalid report images are omitted"),
		"icons.saved":                                 s.iconsSavedMeasure,
		"icons.side":                                  httptransport.NoteReading("per-icon dimension guard"),
		"icons.request_bytes":                         httptransport.NoteReading("per-request byte guard"),
		capacity.ScreensCaptureSlots:                  s.screensCaptureSlotsMeasure,
		capacity.VoiceModelDownloadBytes:              httptransport.NoteReading("per-download guard; the temporary file is released after verification"),
		"voice.vocabulary_terms":                      func() capacity.Reading { return capacity.Reading{Known: true} },
		"voice.vocabulary_term_characters":            httptransport.NoteReading("per-term guard on a settings write"),
		"voice.vocabulary_project_terms":              httptransport.NoteReading("per-dictation guard; project names are read only when ticked"),
		"voice.polish_terms":                          httptransport.NoteReading("per-cleanup guard; further terms are repaired locally"),
		"voice.polish_characters":                     httptransport.NoteReading("per-cleanup guard; a longer transcript is answered unchanged"),
		"voice.polish_timeout_milliseconds":           httptransport.NoteReading("per-cleanup deadline; a slower turn is abandoned for Whisper's text"),
		"voice.copilot_briefing_timeout_milliseconds": httptransport.NoteReading("per-briefing deadline; a slower turn is abandoned and the copilot reads the Sessions itself"),
		"voice.copilot_briefing_input_characters":     httptransport.NoteReading("per-briefing guard; a longer input is refused before a turn"),
		"voice.copilot_briefing_characters":           httptransport.NoteReading("per-briefing guard; a longer answer is not handed to the call"),
		"voice.copilot_briefing_reply_characters":     httptransport.NoteReading("per-briefing clip of each last reply, keeping both ends"),
		"voice.copilot_decision_said_characters":      httptransport.NoteReading("per-decision guard on the person's sentence"),
		"voice.copilot_decision_sessions":             httptransport.NoteReading("per-decision guard on the list a call hands over"),
		"voice.copilot_decision_body_bytes":           httptransport.NoteReading("per-decision guard on the request body"),
		"voice.copilot_decision_timeout_milliseconds": httptransport.NoteReading("per-decision deadline; a slower decision leaves the copilot's own choice"),
		"voice.copilot_journal_body_bytes":            httptransport.NoteReading("per-request guard on a call's journal lines"),
		"voice.copilot_journal_entries":               httptransport.NoteReading("per-request guard on a call's journal lines"),
		"voice.copilot_journal_text_characters":       httptransport.NoteReading("per-line clip of a call's journal"),
		"voice.copilot_journal_seconds":               httptransport.NoteReading("days of call journals kept on this machine"),
		"voice.copilot_recap_pages":                   httptransport.NoteReading("per-recap read of a Session's transcript pages; a longer Session is told it was not read whole"),
		"voice.copilot_recap_input_characters":        httptransport.NoteReading("per-recap model input; the oldest lines after the first request are left out"),
		"voice.copilot_recap_line_characters":         httptransport.NoteReading("per-recap clip of each line, keeping both ends"),
		"voice.copilot_recap_characters":              httptransport.NoteReading("per-recap guard on the model's answer"),
		"voice.copilot_recap_timeout_milliseconds":    httptransport.NoteReading("per-recap deadline; a slower recap leaves the copilot's own read"),
		"voice.copilot_recap_body_bytes":              httptransport.NoteReading("per-recap guard on the request body"),
		"voice.copilot_key_bytes":                     httptransport.NoteReading("per-settings-write guard on the pasted key"),
		"voice.copilot_extra_instructions_characters": httptransport.NoteReading("per-settings-write guard on the person's instructions"),
		"voice.copilot_live_offer_bytes":              httptransport.NoteReading("per-call guard on the GPT-Live WebRTC offer"),
		"voice.copilot_live_instructions_bytes":       httptransport.NoteReading("per-call guard on the GPT-Live instructions"),
		"voice.copilot_live_body_bytes":               httptransport.NoteReading("per-call guard on the GPT-Live start body"),
		capacity.ArtifactsImages:                      s.pictures.artifactsImageMeasure(false),
		capacity.ArtifactsImageSize:                   s.pictures.artifactsImageMeasure(true),
		capacity.ArtifactsDrops:                       s.pictures.artifactsDropMeasure(false),
		capacity.ArtifactsDropsYoung:                  s.pictures.artifactsDropMeasure(true),
	}
	return measures
}

func (s *Service) voiceWorkCapacity(kind string) capacity.Reading {
	if kind == "request_bytes" {
		return capacity.Reading{Known: true, Note: "per-request body guard"}
	}
	if s.runtime.Store == nil {
		return capacity.Unmeasured("the assistant store is unavailable")
	}
	state, err := s.runtime.Store.Work.Board.VoiceWork(context.Background())
	if err != nil {
		return capacity.Unmeasured("the assistant work list cannot be read")
	}
	var used int64
	switch kind {
	case "plan_rounds":
		for _, in := range state.Inputs {
			used = max(used, int64(in.PlanRounds))
		}
	case "progress":
		for _, task := range state.Tasks {
			used = max(used, int64(len(task.Progress)))
		}
	case "records":
		used = int64(max(len(state.Inputs), len(state.Tasks)))
	case "text_characters":
		for _, in := range state.Inputs {
			used = max(used, int64(utf8.RuneCountInString(in.Text)))
		}
		for _, t := range state.Tasks {
			used = max(used, int64(utf8.RuneCountInString(t.Text)), int64(utf8.RuneCountInString(t.Result)), int64(utf8.RuneCountInString(t.Error)))
		}
	case "state_bytes":
		raw, _ := json.Marshal(state)
		used = int64(len(raw))
	case "plan_inputs":
		used = int64(len(state.Pending()))
	case "parallel_reads":
		for _, t := range state.Tasks {
			if t.Status == "running" || t.Status == "cancel_requested" {
				used++
			}
		}
	case "lease_seconds":
		for _, t := range state.Tasks {
			if t.Status == "running" || t.Status == "cancel_requested" {
				used = max(used, t.LeaseUntil-time.Now().Unix())
			}
		}
		used = min(used, voicework.LeaseSecondsLimit)
	}
	return capacity.Reading{Known: true, Used: used, Note: "voice assistant ledger on this machine"}
}
