package work

import (
	"net/url"
	"slices"
	"strings"
	"time"
)

// DiscoveryRound identifies one Bot background task. Its lifecycle comes
// from the task queue so that stopping or losing a worker cannot leave an
// independent discovery status running.
type DiscoveryRound struct {
	ID          string `json:"id"`
	ProjectID   string `json:"project_id"`
	ProjectName string `json:"project_name"`
	Focus       string `json:"focus"`
	// Title is the Bot's short round title; empty for rounds started before it.
	Title           string            `json:"title,omitempty"`
	Sources         []string          `json:"sources"`
	CardMessageID   string            `json:"card_message_id"`
	StartedAt       *time.Time        `json:"started_at,omitempty"`
	EndedAt         *time.Time        `json:"ended_at,omitempty"`
	SeenAt          *time.Time        `json:"seen_at,omitempty"`
	TimeBudget      int               `json:"time_budget,omitempty"`
	Status          string            `json:"status"`
	WaitingForReply bool              `json:"waiting_for_reply,omitempty"`
	Progress        DiscoveryProgress `json:"progress"`
	Pending         int               `json:"pending"`
	Accepted        int               `json:"accepted"`
	Work            *DiscoveryWork    `json:"work,omitempty"`
}

const DiscoveryHandoffEffect = "bot.discovery.handoff"
const DiscoveryHandoffPrefix = "discovery-handoff-"

type DiscoveryHandoff struct {
	Machine string `json:"machine"`
	Bot     string `json:"bot"`
	WorkID  string `json:"work_id"`
}

type DiscoveryProgress struct {
	LookingAt string `json:"looking_at"`
	Found     int    `json:"found"`
	Discarded int    `json:"discarded"`
}

type DiscoveryProject struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Pending int    `json:"pending"`
	Rounds  int    `json:"rounds"`
	Running bool   `json:"running"`
	Unseen  bool   `json:"unseen"`
}

type DiscoveryProfile struct {
	Surface       string   `json:"surface"`
	Location      string   `json:"location"`
	LoginRequired bool     `json:"login_required"`
	Sources       []string `json:"sources"`
}

func (p DiscoveryProfile) Valid() bool {
	switch p.Surface {
	case "url":
		u, err := url.Parse(p.Location)
		return err == nil && u.Hostname() != "" && u.User == nil && (u.Scheme == "http" || u.Scheme == "https")
	case "app", "docs":
		return strings.TrimSpace(p.Location) != ""
	case "history":
		return true
	}
	return false
}

type DiscoveryRule struct {
	ID     string `json:"id"`
	Topic  string `json:"topic"`
	Reason string `json:"reason,omitempty"`
}

// DiscoveryAsset refers to an immutable output published by the round's own
// worker. The host supplies the reference after verifying that output.
type DiscoveryAsset struct {
	WorkerID  string `json:"worker_id"`
	MessageID string `json:"message_id"`
	OutputID  string `json:"output_id"`
	Kind      string `json:"kind"`
}

type DiscoveryEvidence struct {
	Comparable     bool            `json:"comparable,omitempty"`
	Steps          []string        `json:"steps"`
	Seconds        *float64        `json:"seconds,omitempty"`
	QuoteMessageID string          `json:"quote_message_id,omitempty"`
	Quote          string          `json:"quote,omitempty"`
	Asset          *DiscoveryAsset `json:"asset,omitempty"`
}

type DiscoveryFinding struct {
	RoundID    string            `json:"round_id"`
	Type       string            `json:"type"`
	Topic      string            `json:"topic"`
	Before     DiscoveryEvidence `json:"before"`
	After      DiscoveryEvidence `json:"after"`
	Benefit    string            `json:"benefit"`
	Source     string            `json:"source"`
	SourceKind string            `json:"source_kind"`
	Size       string            `json:"size"`
}

type DiscoveryCandidate struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Reason  string `json:"reason"`
	RoundID string `json:"round_id"`
}

type DiscoveryWork struct {
	WorkID         string `json:"work_id"`
	ProjectID      string `json:"project_id"`
	ProposalID     string `json:"proposal_id"`
	Title          string `json:"title"`
	State          string `json:"state"`
	Handoff        string `json:"handoff,omitempty"`
	TaskID         string `json:"task_id,omitempty"`
	WorkerSession  string `json:"worker_session,omitempty"`
	WorkerTerminal string `json:"worker_terminal,omitempty"`
}

type DiscoveryProposal struct {
	Work     *DiscoveryWork   `json:"work,omitempty"`
	ID       string           `json:"id"`
	Title    string           `json:"title"`
	Finding  DiscoveryFinding `json:"finding"`
	State    string           `json:"state"`
	Revisit  bool             `json:"revisit"`
	Reason   string           `json:"reason,omitempty"`
	WorkID   string           `json:"work_id,omitempty"`
	Deployed bool             `json:"deployed"`
	Version  int64            `json:"version"`
}

func (f DiscoveryFinding) Rejection() string {
	switch {
	case !slices.Contains([]string{"ui", "efficiency", "capability", "clarity", "workflow"}, f.Type):
		return "invalid_type"
	case NormalizeDiscoveryTopic(f.Topic) == "", strings.TrimSpace(f.Benefit) == "",
		!slices.Contains([]string{"small", "medium", "large"}, f.Size):
		return "missing_information"
	case strings.TrimSpace(f.Source) == "",
		!slices.Contains([]string{"walkthrough", "person", "history", "docs"}, f.SourceKind):
		return "no_product_source"
	case !f.Before.observed(f.SourceKind == "person"):
		return "no_before_evidence"
	case f.After.Asset == nil, f.After.Asset.Kind != "image" && f.After.Asset.Kind != "html",
		!discoverySteps(f.After.Steps), f.After.Seconds == nil || *f.After.Seconds < 0:
		return "no_after_mock"
	}
	return ""
}

func NormalizeDiscoveryTopic(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

func (e DiscoveryEvidence) observed(person bool) bool {
	return discoverySteps(e.Steps) || person && e.QuoteMessageID != "" && strings.TrimSpace(e.Quote) != "" || e.Seconds != nil && *e.Seconds >= 0 ||
		e.Asset != nil && (e.Asset.Kind == "image" || e.Asset.Kind == "video")
}

func discoverySteps(steps []string) bool {
	return len(steps) > 0 && !slices.ContainsFunc(steps, func(step string) bool { return strings.TrimSpace(step) == "" })
}
