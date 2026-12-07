package dispatchsvc

import (
	"context"
	"net/http"
	"runtime"
	"strings"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/domain/project"
)

// childNeeds is what a child needs of this machine: a terminal the broker can
// open, and in it a screen to read before the briefing is typed — typing at a
// dialog answers the dialog (composer.go) — and keys to type it with.
var childNeeds = []ports.CapabilityName{ports.CapOpenChild, ports.CapReadScreen, ports.CapSendKeys}

// ChildPlan is which terminal a child would open in now, and the facts that
// decided it.
type ChildPlan struct {
	Kind      project.PlanKind
	Choice    project.TerminalChoice
	Reach     project.TmuxReach
	itermOpen bool
	// itermErr is iTerm2's running state failing to be read. The plan then
	// reads it as closed, as the spawn always has; the capability reads it as
	// unknown.
	itermErr error
	// asked is whether there was a launcher to ask at all.
	Asked bool
}

// planChild reads the three facts a spawn chooses its terminal from.
func (b *Service) planChild(ctx context.Context) ChildPlan {
	p := ChildPlan{Choice: project.TerminalAuto, Reach: project.TmuxAbsent}
	if b.host.Launcher != nil {
		p.Asked = true
		p.itermOpen, p.itermErr = b.host.Launcher.ITermRunning(ctx)
		p.Reach = project.TmuxReach(b.host.Launcher.TmuxReach(ctx))
	}
	p.Choice = b.host.TerminalChoice()
	p.Kind = project.ChoosePlan(p.Choice, p.itermOpen, p.Reach)
	return p
}

// backend is the session backend the plan opens a child in, or "" for none.
func (p ChildPlan) backend() string {
	switch p.Kind {
	case project.PlanITerm:
		return "iterm"
	case project.PlanTmux, project.PlanTmuxDetached, project.PlanITermTmux:
		return "tmux"
	}
	return ""
}

// Capability is open_child as this plan answers it.
func (p ChildPlan) Capability(goos string) ports.Capability {
	c := ports.Capability{Name: ports.CapOpenChild}
	switch backend := p.backend(); {
	case backend == "iterm":
		c.State, c.Via, c.Reason = ports.CapabilityAvailable, []string{backend}, "a new iTerm2 tab for each child"
	case p.Kind == project.PlanITermTmux:
		c.State, c.Via, c.Reason = ports.CapabilityAvailable, []string{backend},
			"a new tmux session for each child, shown in an iTerm2 tab"
	case backend == "tmux":
		c.State, c.Via, c.Reason = ports.CapabilityAvailable, []string{backend}, "a new detached tmux session for each child"
	case !p.Asked:
		c.State, c.Reason = ports.CapabilityUnknown, "this broker has no launcher to ask"
	case p.itermErr != nil && p.Choice != project.TerminalTmux:
		c.State, c.Reason = ports.CapabilityUnknown, "whether iTerm2 is running could not be read: "+p.itermErr.Error()
	default:
		c.State, c.Reason = ports.CapabilityUnavailable, p.failure(goos)
	}
	return c
}

// failure is the sentence for a plan that opens nothing: the refusal's clause
// and, on the spawn that loses the race, its own message. On a Mac the two the
// Swift app has keep its words; everywhere else they say what this platform
// is, because "iTerm2 is not running" is not the answer on a machine that can
// never have it.
func (p ChildPlan) failure(goos string) string {
	mac := goos == "darwin"
	switch {
	case p.Kind == project.PlanNoTmux && mac:
		return "tmux is the terminal for new sessions in Settings, and there is no tmux on this machine."
	case p.Kind == project.PlanNoTmux:
		return "tmux is the terminal for new sessions in Settings, and tmux is not installed."
	case p.Choice.NamesITerm() && mac:
		return "iTerm2 is not running, and this will not launch it for you."
	case p.Choice.NamesITerm():
		return "iTerm2 is the terminal for new sessions in Settings, and " + goos + " has no iTerm2; set it to tmux."
	}
	// auto, with neither iTerm2 open nor a tmux server running.
	var tmux string
	switch p.Reach {
	case project.TmuxAbsent:
		tmux = "tmux is not installed"
	default:
		tmux = "no tmux server is running, and the auto terminal setting opens a child only into a running one " +
			"(start one, or set the terminal to tmux)"
	}
	if mac {
		return "iTerm2 is not running, and this will not launch it for you; " + tmux + "."
	}
	return goos + " has no iTerm2, and " + tmux + "."
}

// ChildCapabilities is open_child, read_screen and send_keys on this machine:
// the first from the plan a spawn would take now, the other two from this
// machine's terminals. It opens, types and lists nothing.
func (b *Service) ChildCapabilities(ctx context.Context) ports.Capabilities {
	out := ports.Capabilities{b.planChild(ctx).Capability(runtime.GOOS)}
	var terminals ports.Capabilities
	if b.TerminalCapabilities != nil {
		terminals = b.TerminalCapabilities(ctx)
	}
	for _, name := range childNeeds[1:] {
		c, ok := terminals.Find(name)
		if !ok {
			c = ports.Capability{Name: name, State: ports.CapabilityUnknown,
				Reason: "this broker was given no account of its terminals"}
		}
		out = append(out, c)
	}
	return out
}

// checkChildCapability refuses a dispatch this machine cannot carry.
//
// A capability the machine has only through a backend the child will not open
// in is missing for this child: read_screen through iTerm2 reads nothing of a
// tmux pane.
func (b *Service) checkChildCapability(ctx context.Context) error {
	caps := b.ChildCapabilities(ctx)
	missing := caps.Missing(childNeeds...)
	if open, ok := caps.Find(ports.CapOpenChild); ok && open.State == ports.CapabilityAvailable && len(open.Via) == 1 {
		backend := open.Via[0]
		for _, name := range childNeeds[1:] {
			c, ok := caps.Find(name)
			if !ok || c.State != ports.CapabilityAvailable || contains(c.Via, backend) {
				continue
			}
			missing = append(missing, ports.Capability{Name: name, State: ports.CapabilityUnavailable, Via: c.Via,
				Reason: "a child would open in " + backend + ", and this machine has it only " + c.Reason})
		}
	}
	if len(missing) == 0 {
		return nil
	}
	names := make([]string, 0, len(missing))
	clauses := make([]string, 0, len(missing))
	for _, c := range missing {
		names = append(names, string(c.Name))
		clauses = append(clauses, string(c.Name)+" is unavailable: "+strings.TrimSuffix(c.Reason, "."))
	}
	return brokerstate.RefuseRawWith(http.StatusConflict, "no_child_capability",
		"This machine cannot open a child session — "+strings.Join(clauses, "; ")+
			". Nothing was recorded, made or opened.",
		map[string]any{
			"missing":      names,
			"capabilities": CapabilityRows(caps),
			"platform":     runtime.GOOS,
		})
}

// CapabilityRow is one capability as a refusal and /v1/diagnostics carry it.
type CapabilityRow struct {
	Name   string   `json:"name"`
	State  string   `json:"state"`
	Via    []string `json:"via,omitempty"`
	Reason string   `json:"reason,omitempty"`
}

// CapabilityRows is caps as rows.
func CapabilityRows(caps ports.Capabilities) []CapabilityRow {
	out := make([]CapabilityRow, 0, len(caps))
	for _, c := range caps {
		out = append(out, CapabilityRow{Name: string(c.Name), State: string(c.State), Via: c.Via, Reason: c.Reason})
	}
	return out
}

func contains(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}
