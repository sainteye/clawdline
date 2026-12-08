package projectassistanthost

import (
	"context"
	"encoding/json"
	"time"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"

	featurestore "github.com/sainteye/clawdline/internal/adapters/projectassistantstore"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// hostCharters delivers each Project's team charter from the Host's own
// store: every prompt reads the current version with the Bot's own
// playbooks, and every sent prompt records which delivery version it carried
// for the charter's readers.
func charterStore(h *Host) *featurestore.CharterStore {
	return featurestore.NewCharterStore(h.o.Database).WithReader(h.o.Reader)
}

func workRepairStore(h *Host) *featurestore.WorkRepairStore {
	r := h.o.Reader
	if r == nil {
		r = h.o.Database
	}
	return featurestore.NewWorkRepairStore(r)
}

type hostCharters struct {
	store    *featurestore.Store
	charters *featurestore.CharterStore
	clock    func() time.Time
}

func (c hostCharters) CurrentCharter(ctx context.Context, project pa.ProjectScope) (int64, string, error) {
	v, err := c.charters.Charter(ctx, project.MachineID, project.ProjectID)
	return v.Version, v.Text, err
}

// DeliveredCharter is the charter one Bot hears. A Bot's private background
// helper works for its owner and hears the owner's playbooks.
func (c hostCharters) DeliveredCharter(ctx context.Context, bot pa.Bot) (int64, string, error) {
	v, err := c.charters.Charter(ctx, bot.Project.MachineID, bot.Project.ProjectID)
	if err != nil || v.Version <= 0 {
		return 0, "", err
	}
	reader := bot.Key.BotID
	if bot.Hidden {
		owner, err := c.store.BackgroundOwner(ctx, bot.Key)
		if err != nil {
			return 0, "", err
		}
		if owner.BotID != "" {
			reader = owner.BotID
		}
	}
	// The workflow shows each Bot by the display name it has now.
	var names map[string]string
	if v.Workflow != nil {
		bots, err := c.charters.CharterBots(ctx, bot.Project.MachineID)
		if err != nil {
			return 0, "", err
		}
		names = map[string]string{}
		for _, b := range bots {
			names[b.BotID] = b.Name
		}
	}
	return v.DeliveryVersion(reader), v.DeliveredTextNamed(reader, func(id string) string { return names[id] }), nil
}

// CurrentCharterWorkflow is a Project's current workflow as JSON for a lead
// proposing a change to it; "null" when it has none.
func (c hostCharters) CurrentCharterWorkflow(ctx context.Context, project pa.ProjectScope) (int64, string, error) {
	v, err := c.charters.Charter(ctx, project.MachineID, project.ProjectID)
	if err != nil {
		return 0, "", err
	}
	if v.Workflow == nil {
		return v.Version, "null", nil
	}
	b, err := json.Marshal(v.Workflow)
	return v.Version, string(b), err
}

func (c hostCharters) CharterDelivered(ctx context.Context, bot pa.Bot, turnID string, version int64) error {
	now := time.Now()
	if c.clock != nil {
		now = c.clock()
	}
	return c.charters.RecordCharterRead(ctx, bot.Project.MachineID, bot.Project.ProjectID, bot.Key.BotID, version, turnID, now)
}

// CharterChecked notes that the Bot was asked to compare this version.
func (c hostCharters) CharterChecked(ctx context.Context, bot pa.Bot, turnID string, version int64) error {
	now := time.Now()
	if c.clock != nil {
		now = c.clock()
	}
	return c.charters.RecordCharterCheck(ctx, bot.Project.MachineID, bot.Project.ProjectID, bot.Key.BotID, version, turnID, now)
}

// bindCharterConflictTool lets every Bot whose Project has a team charter
// report its own sentences that the charter contradicts, in any turn: the
// charter can first reach a Bot in a request from another Bot. A Bot's
// background helper reports for the Bot it works for. A report changes
// nothing until the person chooses on the charter page.
func (s *toolScope) bindCharterConflictTool(tools *NativeWork) {
	if s.turn.Origin == pa.CompactOrigin {
		return
	}
	tools.caps.conflicts = true
}

func (w NativeWork) currentCharterVersion(ctx context.Context) (int64, error) {
	project := w.scope.q.Bot.Project
	v, err := charterStore(w.scope.h).Charter(ctx, project.MachineID, project.ProjectID)
	if err == nil && v.Version <= 0 {
		err = failure(pa.NotFound, "charter")
	}
	return v.Version, err
}

func (w NativeWork) CharterConflictAvailable(ctx context.Context) error {
	if !w.caps.conflicts || w.scope == nil {
		return failure(pa.ScopeDenied, "charter")
	}
	ctx, done, err := w.scope.bound(ctx)
	if err != nil {
		return err
	}
	defer done()
	_, err = w.currentCharterVersion(ctx)
	return err
}

func (w NativeWork) ReportCharterConflict(ctx context.Context, r app.CharterConflictReport) (pa.CharterConflict, error) {
	if !w.caps.conflicts || w.scope == nil {
		return pa.CharterConflict{}, failure(pa.ScopeDenied, "charter")
	}
	s := w.scope
	ctx, done, err := s.bound(ctx)
	if err != nil {
		return pa.CharterConflict{}, err
	}
	stop := context.AfterFunc(s.life.sealed, done)
	defer func() { stop(); done() }()
	if _, err = w.currentCharterVersion(ctx); err != nil {
		return pa.CharterConflict{}, err
	}
	reporter := s.q.Bot.Key
	if s.taskOwner.BotID != "" {
		reporter = s.taskOwner
	}
	project := s.q.Bot.Project
	c := pa.CharterConflict{ProjectID: project.ProjectID, BotID: reporter.BotID, TurnID: s.turnID, Version: r.CharterVersion, Source: pa.CharterConflictSource(r.Source),
		Path: r.Path, MemoryEntryID: r.MemoryEntryID, BotSentence: r.BotSentence, CharterSentence: r.CharterSentence, Section: r.Section, Suggested: r.Suggested, CreatedAt: s.h.o.Clock()}
	if err = pa.ValidateCharterConflict(c); err != nil {
		return pa.CharterConflict{}, err
	}
	if err = s.journal(ctx, "reportCharterConflict"); err != nil {
		return pa.CharterConflict{}, err
	}
	return charterStore(s.h).ReportCharterConflict(ctx, project.MachineID, c)
}

// Charter proposals are bound to the Bot's own Project. A Lead in a direct
// user turn retains its ability to help with other Projects on this machine.
func (s *toolScope) bindCharterTool(tools *NativeWork) {
	if s.turn.Origin != pa.BotRequestOrigin && (s.taskOwner.BotID != "" || !pa.DirectUserTurn(s.turn)) {
		return
	}
	tools.caps.charter = true
	if s.q.Binding.Fence.Project.Kind != pa.PersonalWorkspace {
		s.bindPlaybookTools(tools)
	}
}

func (w NativeWork) CharterProposalAvailable(ctx context.Context) error {
	if !w.caps.charter || w.scope == nil {
		return failure(pa.ScopeDenied, "lead_user_turn")
	}
	s := w.scope
	ctx, done, err := s.bound(ctx)
	if err != nil {
		return err
	}
	defer done()
	actor, err := charterStore(s.h).CharterProposalActor(ctx, s.q.Binding.Fence, s.turnID)
	if err == nil && actor.Project.Kind == pa.PersonalWorkspace && !actor.Lead {
		return failure(pa.ScopeDenied, "charter_project")
	}
	return err
}

func (w NativeWork) submitCharterProposal(ctx context.Context, tool string, p pa.CharterProposal) (pa.CharterProposal, error) {
	s := w.scope
	ctx, done, err := s.bound(ctx)
	if err != nil {
		return pa.CharterProposal{}, err
	}
	stop := context.AfterFunc(s.life.sealed, done)
	defer func() { stop(); done() }()
	store := charterStore(s.h)
	actor, err := store.CharterProposalActor(ctx, s.q.Binding.Fence, s.turnID)
	if err != nil {
		return pa.CharterProposal{}, err
	}
	if err := s.authorizeCharterProposal(ctx, actor, p.ProjectID); err != nil {
		return pa.CharterProposal{}, err
	}
	if err := s.journal(ctx, tool); err != nil {
		return pa.CharterProposal{}, err
	}
	p.BotID, p.TurnID, p.CreatedAt = actor.Key.BotID, s.turnID, s.h.o.Clock()
	return store.ProposeCharter(ctx, actor.Key.MachineID, p)
}

func (w NativeWork) ProposeCharterEdit(ctx context.Context, q app.CharterEditProposal) (pa.CharterProposal, error) {
	if !w.caps.charter || w.scope == nil {
		return pa.CharterProposal{}, failure(pa.ScopeDenied, "lead_user_turn")
	}
	return w.submitCharterProposal(ctx, "proposeCharter", pa.CharterProposal{ProjectID: q.Project, BaseVersion: q.BaseVersion, Text: q.NewText, Summary: q.Summary})
}

func (w NativeWork) ProposeCharterWorkflow(ctx context.Context, q app.CharterWorkflowProposal) (pa.CharterProposal, error) {
	if !w.caps.charter || w.scope == nil {
		return pa.CharterProposal{}, failure(pa.ScopeDenied, "lead_user_turn")
	}
	return w.submitCharterProposal(ctx, "proposeCharterWorkflow", pa.CharterProposal{ProjectID: q.Project, BaseVersion: q.BaseVersion, Kind: pa.CharterProposalWorkflow, Workflow: &q.Workflow, Summary: q.Summary})
}

func (w NativeWork) ProposePlaybookEdit(ctx context.Context, edit app.PlaybookEdit) (pa.CharterProposal, error) {
	if !w.caps.playbooks || w.scope == nil {
		return pa.CharterProposal{}, failure(pa.ScopeDenied, "charter_project")
	}
	return w.submitCharterProposal(ctx, "proposePlaybookEdit", pa.CharterProposal{
		ProjectID: w.scope.q.Binding.Fence.Project.ProjectID, BaseVersion: edit.BaseVersion, Kind: pa.CharterProposalPlaybook,
		Playbook: &pa.CharterPlaybook{ID: edit.ID, Title: edit.Title, Text: edit.Text}, Summary: edit.Reason,
	})
}

func (s *toolScope) authorizeCharterProposal(ctx context.Context, actor pa.Bot, project string) error {
	if err := pa.ValidateCharterProject(project); err != nil {
		return err
	}
	if actor.Project.Kind != pa.PersonalWorkspace && project == actor.Project.ProjectID {
		return nil
	}
	if !actor.Lead || !pa.DirectUserTurn(s.turn) {
		return failure(pa.ScopeDenied, "charter_project")
	}
	selection := pa.ProjectSelection{MachineID: actor.Key.MachineID, ProjectID: project}
	resolution, err := s.h.o.Projects.Resolve(ctx, selection)
	if err != nil {
		return err
	}
	return pa.ValidateTarget(selection, resolution)
}
