package session

import (
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/sainteye/clawdline/internal/contract"
)

type ReportClose = contract.SessionReportClose

// ReportTextLimit applies to short, person-facing text on a delivery receipt.
const ReportTextLimit = 500

var ErrReportClose = errors.New("work_close_invalid")

func ReportTextValid(text string) bool {
	return strings.TrimSpace(text) != "" && utf8.RuneCountInString(text) <= ReportTextLimit && !strings.ContainsRune(text, 0)
}

func ParseReportClose(raw json.RawMessage) (ReportClose, error) {
	var close ReportClose
	if len(raw) == 0 {
		return EffectiveReportClose(close), nil
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if dec.Decode(&close) != nil || !ValidReportClose(close) {
		return ReportClose{}, ErrReportClose
	}
	return close, nil
}

func ValidReportClose(close ReportClose) bool {
	if close.Unstated {
		return false
	}
	switch string(close.Decision) {
	case "ready":
		return close.Reason == "" && close.Until == ""
	case "keep":
		return ReportTextValid(close.Reason) && (close.Until == "" || close.Until == "landing")
	default:
		return false
	}
}

// EffectiveReportClose also normalizes records written before reports carried a decision.
func EffectiveReportClose(close ReportClose) ReportClose {
	if close == (ReportClose{}) {
		return ReportClose{Decision: "keep", Reason: "not stated", Unstated: true}
	}
	return close
}

func ReportCloseAllowsCheck(close ReportClose) bool {
	return close.Decision == "ready" || (close.Decision == "keep" && close.Until == "landing" && !close.Unstated)
}
