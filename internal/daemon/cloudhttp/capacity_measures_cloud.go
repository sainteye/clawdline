package cloudhttp

import (
	"fmt"
	"strings"

	"github.com/sainteye/clawdline/internal/app/capacityprobe"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func noteReading(note string) func() capacity.Reading {
	return func() capacity.Reading { return capacity.Reading{Known: true, Note: note} }
}

func (s *Service) cloudRekeyPendingMeasure() capacity.Reading {
	if _, ok := httptransport.RegisteredCloudLine(s.stateDir); !ok {
		return capacity.Reading{Known: true, Note: "Cloud key runtime is inactive"}
	}
	if enroll := s.enrollment(); enroll != nil && enroll.Rekey != nil {
		return enroll.Rekey.PendingReading()
	}
	return capacity.Reading{Known: true, Note: "content-key runtime is disabled"}
}

func (s *Service) cloudBrowserInviteMeasure(history bool) func() capacity.Reading {
	return func() capacity.Reading {
		if _, ok := httptransport.RegisteredCloudLine(s.stateDir); !ok {
			if history {
				return capacity.Reading{Known: true, Note: "Cloud line is off; nothing is kept"}
			}
			return capacity.Reading{Known: true, Note: "Cloud line is off; no browser invitation can be live"}
		}
		if enroll := s.enrollment(); enroll != nil && enroll.Invites != nil {
			used, kept := enroll.Invites.Counts()
			if history {
				return capacity.Reading{Known: true, Used: int64(kept)}
			}
			return capacity.Reading{Known: true, Used: int64(used)}
		}
		if history {
			return capacity.Reading{Known: true, Note: "this machine is not signed in to Cloud; nothing is kept"}
		}
		return capacity.Reading{Known: true, Note: "this machine is not signed in to Cloud; no browser invitation can be live"}
	}
}

func (s *Service) cloudTaskListRereadMeasure() capacity.Reading {
	line, ok := httptransport.RegisteredCloudLine(s.stateDir)
	if !ok {
		return capacity.Reading{Known: true,
			Note: "the Cloud line is off: this machine's own task list is not read for Cloud at all"}
	}
	if pub := s.publishService(); pub != nil {
		return pub.TaskListReading()
	}
	if httptransport.CloudRuntimeBlocked(line) {
		return capacity.Unmeasured("this Cloud line does not report its task list")
	}
	st := line.Status()
	if !st.Enabled || !st.Configured || st.LastError != "" {
		return capacity.Reading{Known: true,
			Note: "the Cloud line was never built: the task list has not been read"}
	}
	return capacity.Reading{Known: false,
		Note: "the Cloud line is reloading: the task list reading is temporarily unavailable"}
}

func (s *Service) cloudRelayQueueMeasure() capacity.Reading {
	line, ok := httptransport.RegisteredCloudLine(s.stateDir)
	if !ok {
		return capacity.Reading{Known: true, Note: "the Cloud line is off: there is no queue"}
	}
	q, ok := line.(interface {
		RelayQueue() (waiting, depth int, counters capacity.Counters, ok bool)
	})
	if !ok {
		return capacity.Unmeasured("this Cloud line does not report its queue")
	}
	waiting, depth, counters, ok := q.RelayQueue()
	if !ok {
		return capacity.Reading{Known: true, Note: "the Cloud line was never built: there is no queue"}
	}
	r := capacity.Reading{Known: true, Used: int64(waiting), Counters: counters}
	if limit := httptransport.CapacityLimit(capacity.CloudRelayQueue); int64(depth) != limit {
		r.Note = fmt.Sprintf("the queue holds %d, not the register's %d", depth, limit)
	}
	return r
}

func (s *Service) cloudReadQueueMeasure() capacity.Reading {
	line, ok := httptransport.RegisteredCloudLine(s.stateDir)
	if !ok {
		return capacity.Reading{Known: true, Note: "the Cloud line is off: there is no read queue"}
	}
	reader, ok := line.(interface {
		ReadLaneReadings() (active, waiting capacity.Reading)
	})
	if !ok {
		return capacity.Unmeasured("this Cloud line does not report its read queue")
	}
	_, waiting := reader.ReadLaneReadings()
	return waiting
}

func (s *Service) cloudLaneRefusalsMeasure() capacity.Reading {
	line, ok := httptransport.RegisteredCloudLine(s.stateDir)
	if !ok {
		return capacity.Reading{Known: true, Note: "the Cloud line is off: there is no busy reply queue"}
	}
	reader, ok := line.(interface{ LaneRefusalReading() capacity.Reading })
	if !ok {
		return capacity.Unmeasured("this Cloud line does not report its busy reply queue")
	}
	return reader.LaneRefusalReading()
}

func (s *Service) cloudPeerIngressMeasure() capacity.Reading {
	if _, ok := httptransport.RegisteredCloudLine(s.stateDir); !ok {
		return capacity.Reading{Known: true, Note: "the Cloud peer line is off"}
	}
	reader := s.peerService()
	if reader == nil {
		return capacity.Unmeasured("this Cloud line does not report peer ingress")
	}
	waiting, active := reader.IngressUsage()
	if !active {
		return capacity.Reading{Known: true, Note: "the Cloud peer line has no socket"}
	}
	return capacity.Reading{Known: true, Used: int64(waiting)}
}

var cloudTerminalCapacityRows = []string{
	capacity.CloudTerminalRosterRefresh,
	capacity.CloudRelayRosterRefresh,
	capacity.CloudTerminalRosterDeadline,
	capacity.CloudRosterShortReadAttempts,
	capacity.CloudTerminalRosterRetry,
	capacity.CloudTerminalUnverifiedRetire,
	capacity.CloudTerminalConnections,
	capacity.CloudTerminalViewerConnections,
	capacity.CloudTerminalRequestBytes,
	capacity.CloudTerminalHistoryReceipt,
	capacity.CloudTerminalHistoryLine,
	capacity.CloudTerminalHistoryCapture,
	capacity.CloudTerminalReceipts,
	capacity.CloudTerminalKeySeconds,
	capacity.CloudTerminalIngress,
	capacity.CloudTerminalListIngress,
	capacity.CloudTerminalRefusals,
	capacity.CloudTerminalRevocationRetire,
	capacity.CloudTerminalFrameHeartbeat,
	capacity.CloudTerminalDirectPeers,
	capacity.CloudTerminalDirectOffers,
	capacity.CloudTerminalDirectSDP,
	capacity.CloudTerminalDirectCandidates,
	capacity.CloudTerminalDirectNegotiate,
	capacity.CloudTerminalDirectICERecovery,
	capacity.CloudTerminalDirectGather,
	capacity.CloudTerminalDirectMessage,
	capacity.CloudTerminalDirectChunk,
	capacity.CloudTerminalDirectAck,
	capacity.CloudTerminalDirectProbe,
	capacity.CloudTerminalDirectProbeUnsettled,
	capacity.CloudTerminalSweep,
	capacity.CloudTerminalReceiptBusyRetries,
	capacity.CloudTerminalReceiptBusyRetry,
	capacity.CloudTerminalReceiptSeconds,
	capacity.CloudTerminalUnconfirmed,
}

// CapacityMeasures supplies the module's Cloud readings. The transport
// contributes its connection-health measurements to the same area.
func (s *Service) CapacityMeasures() map[string]func() capacity.Reading {
	out := map[string]func() capacity.Reading{
		"cloud.persona_display_cache":             noteReading("one browser session-storage catalog; revalidated before use; browser occupancy is not measured"),
		"cloud.read_plaintext_bytes":              noteReading("per-read byte guard; no retained buffer"),
		"cloud.viewer_rekey_pending":              noteReading("browser policy only; disabled by default; no daemon queue; live browser usage is not measured"),
		"cloud.viewer_rekey_cooldown":             noteReading("browser interval policy only; disabled by default; live browser activity is not measured"),
		"cloud.rekey_pending":                     s.cloudRekeyPendingMeasure,
		"cloud.browser_invites_live":              s.cloudBrowserInviteMeasure(false),
		"cloud.browser_invite_history":            s.cloudBrowserInviteMeasure(true),
		"cloud.browser_invite_name_characters":    noteReading("per-invitation name guard; no retained buffer"),
		"cloud.browser_invite_request_bytes":      noteReading("per-request body guard; no retained buffer"),
		"cloud.rekey_interval":                    noteReading("global raw-offer admission interval; excess requests are refused"),
		"cloud.envelope_key_id":                   noteReading("per-envelope key identifier parse guard; no retained buffer"),
		"cloud.rekey_lifetime":                    noteReading("signed offer expiry; runtime remains disabled by default"),
		"cloud.rekey_body":                        noteReading("per-message signed raw-control parse guard"),
		"cloud.health_investigation_bundle_bytes": noteReading("per-leased bundle read byte guard; no retained network buffer"),
		"cloud.health_investigation_report_bytes": noteReading("per-task typed report byte guard; oversized reports are refused"),
		"cloud.health_investigation_report_refs":  noteReading("per-task evidence reference guard; no shared queue"),
		"cloud.health_investigation_read_seconds": noteReading("one read per claim with a fixed deadline and no automatic retry"),
		"cloud.peer_terminal_retention_seconds":   noteReading("retention horizon before completed peer records retire into deduplication tombstones"),
		"cloud.peer_tombstone_rows":               noteReading("rolling cap on peer deduplication tombstones in machine-peers-v1.sqlite"),
		capacity.CloudTaskListReread:              s.cloudTaskListRereadMeasure,
		capacity.CloudLineOpenRetryFirst:          noteReading("initial delay after a failed Cloud line open"),
		capacity.CloudLineOpenRetryMax:            noteReading("maximum backoff between Cloud line open attempts"),
		capacity.CloudSessionRowVolatile:          noteReading("per-row Cloud re-send window; a held change goes out on the next pass after it"),
		capacity.CloudRelayQueue:                  s.cloudRelayQueueMeasure,
		capacity.CloudBotFollowWaiters:            s.cloudBotFollowMeasure,
		capacity.CloudReadQueue:                   s.cloudReadQueueMeasure,
		capacity.CloudLaneRefusals:                s.cloudLaneRefusalsMeasure,
		capacity.CloudPeerPairs:                   func() capacity.Reading { return s.peerStoreCapacity(capacity.CloudPeerPairs) },
		capacity.CloudPeerGrants:                  func() capacity.Reading { return s.peerStoreCapacity(capacity.CloudPeerGrants) },
		capacity.CloudPeerInbox:                   func() capacity.Reading { return s.peerStoreCapacity(capacity.CloudPeerInbox) },
		capacity.CloudPeerOutbox:                  func() capacity.Reading { return s.peerStoreCapacity(capacity.CloudPeerOutbox) },
		"cloud.peer_discovery_reply":              noteReading("one reply per pending machine inventory request"),
		capacity.CloudPeerInboxPage:               noteReading("one item per pinned content read"),
		capacity.CloudPeerBody:                    noteReading("per-message body guard; no retained buffer"),
		capacity.CloudViewerEventsBatch:           noteReading("per-batch guard on a page's diagnostic events; no retained buffer"),
		capacity.CloudViewerEventsRows:            noteReading("per-batch log guard; no retained buffer"),
		capacity.CloudViewerEventsLine:            noteReading("per-row log line guard; no retained buffer"),
		capacity.CloudSessionRowID:                noteReading("per-read guard on the id a sessions.row names; no retained buffer"),
		capacity.CloudSessionRowAsks:              noteReading("asks live in the Cloud link's publisher and drain each pass; not measured here"),
		capacity.CloudViewerEventsSeen:            noteReading("batch ids live in the Cloud link and reset with it; not measured here"),
		capacity.CloudPeerFrame:                   noteReading("per-frame ingress guard; no retained buffer"),
		capacity.CloudPeerIngress:                 s.cloudPeerIngressMeasure,
		capacity.CloudReloadStopSeconds:           noteReading("per-reload clock; a timed-out replacement is refused"),
		capacity.CloudTerminalEarlyFrames:         noteReading("per-Console tab guard; daemon cannot measure live browser use"),
		capacity.CloudTerminalObservationRows:     noteReading("per-Console page diagnostic guard; daemon cannot measure live browser use"),
		capacity.CloudTerminalListRetry:           noteReading("per-Console terminal list guard; daemon cannot measure live browser retries"),
		capacity.CloudHeaderReadDiagnosticRows:    noteReading("per-Console tab policy; daemon cannot measure another device's sessionStorage"),
		capacity.CloudHeaderReadDiagnosticAge:     noteReading("per-Console tab policy; daemon cannot measure another device's sessionStorage"),
		capacity.CloudSpool:                       func() capacity.Reading { rows, _ := s.spoolReadings(); return rows },
		capacity.CloudSpoolBytes:                  func() capacity.Reading { _, bytes := s.spoolReadings(); return bytes },
		capacity.CloudSpoolChannelBytes:           func() capacity.Reading { channelBytes, _ := s.spoolChannelReadings(); return channelBytes },
		capacity.CloudSpoolReceipts:               func() capacity.Reading { _, receipts := s.spoolChannelReadings(); return receipts },
		capacity.CloudSpoolRefusals:               s.spoolRefusalReading,
	}
	for _, row := range cloudTerminalCapacityRows {
		name := row
		out[name] = func() capacity.Reading { return s.terminalCapacity(name) }
	}
	for name, measure := range capacityprobe.PerformanceMeasures() {
		if strings.HasPrefix(name, "cloud.") {
			out[name] = measure
		}
	}
	return out
}

func (s *Service) cloudBotFollowMeasure() capacity.Reading {
	line, ok := httptransport.RegisteredCloudLine(s.stateDir)
	if !ok {
		return capacity.Reading{Known: true}
	}
	reader, ok := line.(interface{ BotFollowReading() capacity.Reading })
	if !ok {
		return capacity.Unmeasured("this Cloud line does not report its Bot follow lane")
	}
	return reader.BotFollowReading()
}

func (s *Service) terminalCapacity(name string) capacity.Reading {
	line, ok := httptransport.RegisteredCloudLine(s.stateDir)
	if !ok {
		return capacity.Reading{Known: true, Note: "Cloud terminal line is off"}
	}
	if httptransport.CloudRuntimeBlocked(line) {
		return capacity.Unmeasured("Cloud line does not report terminal capacity")
	}
	reader := s.terminalService()
	if reader == nil {
		return capacity.Unmeasured("Cloud terminal service is being replaced")
	}
	return reader.Capacity(name)
}

// spoolReadings are the Cloud spool's two rows. A line that is off, or was
// never built, has no spool: that is a known zero, said in the note.
func (s *Service) spoolReadings() (rows, bytes capacity.Reading) {
	line, ok := httptransport.RegisteredCloudLine(s.stateDir)
	if !ok {
		off := capacity.Reading{Known: true, Note: "the Cloud line is off: there is no spool"}
		return off, off
	}
	q, ok := line.(interface {
		SpoolReadings() (rows, bytes capacity.Reading, ok bool)
	})
	if !ok {
		unknown := capacity.Unmeasured("this Cloud line does not report its spool")
		return unknown, unknown
	}
	rows, bytes, ok = q.SpoolReadings()
	if !ok {
		never := capacity.Reading{Known: true, Note: "the Cloud line was never built: there is no spool"}
		return never, never
	}
	return rows, bytes
}

// spoolChannelReadings are the same spool's other two rows, answered the same
// way as the two above: a line that is off, or was never built, is a known
// zero said in the note rather than an unmeasured row.
func (s *Service) spoolChannelReadings() (channelBytes, receipts capacity.Reading) {
	line, ok := httptransport.RegisteredCloudLine(s.stateDir)
	if !ok {
		off := capacity.Reading{Known: true, Note: "the Cloud line is off: there is no spool"}
		return off, off
	}
	q, ok := line.(interface {
		SpoolChannelReadings() (channelBytes, receipts capacity.Reading, ok bool)
	})
	if !ok {
		unknown := capacity.Unmeasured("this Cloud line does not report its spool")
		return unknown, unknown
	}
	channelBytes, receipts, ok = q.SpoolChannelReadings()
	if !ok {
		never := capacity.Reading{Known: true, Note: "the Cloud line was never built: there is no spool"}
		return never, never
	}
	return channelBytes, receipts
}

func (s *Service) spoolRefusalReading() capacity.Reading {
	line, ok := httptransport.RegisteredCloudLine(s.stateDir)
	if !ok {
		return capacity.Reading{Known: true, Note: "the Cloud line is off: there is no spool"}
	}
	q, ok := line.(interface {
		SpoolRefusalReading() (capacity.Reading, bool)
	})
	if !ok {
		return capacity.Unmeasured("this Cloud line does not report its spool")
	}
	r, ok := q.SpoolRefusalReading()
	if !ok {
		return capacity.Reading{Known: true, Note: "the Cloud line was never built: there is no spool"}
	}
	return r
}
