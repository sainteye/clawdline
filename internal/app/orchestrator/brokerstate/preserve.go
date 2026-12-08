package brokerstate

import (
	"fmt"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"net/http"
)

// WorkPreservation is the broker's recovery receipt for a Bot worker.
// A patch applies to Base. Commit is the work-in-progress tip on Branch.
type WorkPreservation struct {
	Branch      string `json:"branch"`
	Base        string `json:"base,omitempty"`
	Commit      string `json:"commit,omitempty"`
	Patch       string `json:"patch,omitempty"`
	StagedPatch string `json:"staged_patch,omitempty"`
}

func (p WorkPreservation) Summary() string {
	if p.Commit != "" {
		return fmt.Sprintf("Saved uncommitted work on branch %s as WIP commit %s. / 未提交的工作已保存至分支 %s 的 WIP commit %s。",
			p.Branch, p.Commit, p.Branch, p.Commit)
	}
	if p.StagedPatch != "" {
		return fmt.Sprintf("Saved recovery patches against %s for branch %s. Working files: %s. Staged files: %s. / 已保存工作檔案和暫存區的復原 patch。",
			p.Base, p.Branch, p.Patch, p.StagedPatch)
	}
	return fmt.Sprintf("Saved uncommitted work for branch %s in %s, based on %s. / 未提交的工作已保存為復原 patch。",
		p.Branch, p.Patch, p.Base)
}

func WorkPreservationRefusal(err error) error {
	return model.RefuseRaw(http.StatusConflict, "work_preservation_unavailable",
		fmt.Sprintf("The worker's changes could not be saved (%s). The task is still open. / 工作變更暫時無法保存，任務仍保持開啟。", err))
}
