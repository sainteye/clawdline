package brokerstate

import (
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
)

func ShowCommand(id, noticeID string) string { return outboxsvc.ShowCommand(id, noticeID) }

var (
	noticeOf           = outboxsvc.NoticeOf
	noticeRow          = outboxsvc.NoticeRow
	sameNotice         = outboxsvc.SameNotice
	NativeNoticeTarget = outboxsvc.NativeNoticeTarget
	HoldChoosing       = outboxsvc.HoldChoosing
	HoldComposer       = outboxsvc.HoldComposer
)
