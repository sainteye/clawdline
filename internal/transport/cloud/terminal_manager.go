package cloud

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"fmt"
	"math/bits"
	"sync"
	"time"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/terminal"
)

// terminalManager owns the registered Cloud terminal connection table,
// authenticated viewer key proofs, receipt deduplication/eviction counters,
// and retire-after-receipt tracking behind a single mutex.
// Lock order: terminals.mu -> direct.mu -> peer.mu. Never nest with Link.mu.
type terminalManager struct {
	mu          sync.Mutex
	connections map[string]*terminalConnection
	// Only a terminal envelope that passed signature verification and decryption
	// may establish the legacy sender key used by terminalAccess after receipt.
	authenticated      map[string]ed25519.PublicKey
	retireAfterReceipt map[string]*terminalConnection
	// receiptsEvicted counts the receipts let go early because their connection
	// held CloudTerminalReceiptsLimit, since this process began; receiptEvictedAt
	// is the last time.
	receiptsEvicted  int64
	receiptEvictedAt time.Time
	metadata         func(context.Context, string, *terminalConnection) error
	// after runs f after d; tests replace it. Nil is time.AfterFunc.
	after func(d time.Duration, f func())
}

type receiptSettlementOutcome struct {
	failed       *terminalConnection
	startRekey   *terminalConnection
	retireOld    *terminalConnection
	retireTarget *terminalConnection
	resend       *terminalConnection
	again        receiptRetry
	stage        string
}

func sampleNow(now func() time.Time) time.Time {
	if now != nil {
		return now()
	}
	return time.Now()
}

func (m *terminalManager) afterFunc(d time.Duration, f func()) {
	if m.after != nil {
		m.after(d, f)
		return
	}
	time.AfterFunc(d, f)
}

func (m *terminalManager) capacity(name string, ingress, listIngress, refusals int) capacity.Reading {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := capacity.Reading{Known: true}
	switch name {
	case capacity.CloudTerminalConnections:
		r.Used = int64(len(m.connections))
	case capacity.CloudTerminalViewerConnections:
		counts := map[string]int64{}
		for _, c := range m.connections {
			counts[c.viewer]++
			if counts[c.viewer] > r.Used {
				r.Used = counts[c.viewer]
			}
		}
	case capacity.CloudTerminalReceipts:
		for _, c := range m.connections {
			if int64(len(c.receiptOrder)) > r.Used {
				r.Used = int64(len(c.receiptOrder))
			}
		}
		r.Counters = capacity.Counters{Evicted: m.receiptsEvicted, LastActionAt: m.receiptEvictedAt}
	case capacity.CloudTerminalIngress:
		r.Used = int64(ingress)
	case capacity.CloudTerminalListIngress:
		r.Used = int64(listIngress)
	case capacity.CloudTerminalRefusals:
		r.Used = int64(refusals)
	case capacity.CloudTerminalDirectICERecovery:
		r.Note = "per-peer ICE timeout; elapsed recovery time is not reported"
	case capacity.CloudTerminalRosterRefresh, capacity.CloudTerminalRosterDeadline, capacity.CloudRosterShortReadAttempts,
		capacity.CloudTerminalRequestBytes, capacity.CloudTerminalKeySeconds, capacity.CloudTerminalRevocationRetire,
		capacity.CloudTerminalFrameHeartbeat, capacity.CloudTerminalUnconfirmed,
		capacity.CloudTerminalHistoryReceipt, capacity.CloudTerminalHistoryLine, capacity.CloudTerminalHistoryCapture,
		capacity.CloudTerminalDirectOffers, capacity.CloudTerminalDirectSDP, capacity.CloudTerminalDirectCandidates,
		capacity.CloudTerminalDirectNegotiate, capacity.CloudTerminalDirectGather, capacity.CloudTerminalDirectMessage,
		capacity.CloudTerminalDirectChunk, capacity.CloudTerminalDirectAck, capacity.CloudTerminalDirectProbe,
		capacity.CloudTerminalDirectProbeUnsettled, capacity.CloudTerminalSweep,
		capacity.CloudTerminalReceiptBusyRetries, capacity.CloudTerminalReceiptBusyRetry, capacity.CloudTerminalReceiptSeconds,
		capacity.CloudTerminalRosterRetry, capacity.CloudTerminalUnverifiedRetire:
		r.Note = "per-operation limit; no requests retained"
	default:
		return capacity.Unmeasured("unknown terminal capacity row")
	}
	return r
}

func (m *terminalManager) authenticatedKey(viewer string) ed25519.PublicKey {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.authenticated[viewer]
}

// recordAuthenticated retains the verified key proof for viewer and prunes stale
// proofs for viewers with no active terminal connection or direct peer.
// Keep proofs for terminal connections, direct peers (including offers still
// being answered), and the envelope being admitted. Both connection tables are
// bounded. Hold terminals.mu before direct.mu so a peer cannot be installed
// between checking its lifetime and pruning its proof.
func (m *terminalManager) recordAuthenticated(viewer string, key ed25519.PublicKey, direct *directCarrier) {
	if len(key) != ed25519.PublicKeySize {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.authenticated == nil {
		m.authenticated = make(map[string]ed25519.PublicKey)
	}
	active := make(map[string]bool, len(m.connections))
	for _, connection := range m.connections {
		active[connection.viewer] = true
	}
	direct.withLockedPeerViewers(func(hasDirectViewer func(string) bool) {
		for existing := range m.authenticated {
			if existing != viewer && !active[existing] && !hasDirectViewer(existing) {
				delete(m.authenticated, existing)
			}
		}
	})
	m.authenticated[viewer] = append(ed25519.PublicKey(nil), key...)
}

func (m *terminalManager) watchesTerminal(id string, now func() time.Time) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := sampleNow(now)
	for _, watch := range m.connections {
		if string(watch.terminalID) == id && !watch.denied && watch.expires.After(t) {
			return true
		}
	}
	return false
}

func (m *terminalManager) get(viewer, connection string, now func() time.Time) (live, expired *terminalConnection) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := terminalConnectionID(viewer, connection)
	c := m.connections[id]
	if c != nil && !c.expires.After(sampleNow(now)) {
		if c.watchCancel != nil {
			c.watchCancel()
		}
		delete(m.connections, id)
		return nil, c
	}
	return c, nil
}

func (m *terminalManager) lookup(viewer, connection string) *terminalConnection {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.connections[terminalConnectionID(viewer, connection)]
}

func (m *terminalManager) isLive(c *terminalConnection, now func() time.Time) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.connections[terminalConnectionID(c.viewer, c.id)] == c && !c.denied && c.expires.After(sampleNow(now))
}

func (m *terminalManager) isDenied(c *terminalConnection) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return c.denied
}

func (m *terminalManager) clearUnconfirmedDeadline(c *terminalConnection) {
	m.mu.Lock()
	c.unconfirmedDeadline = time.Time{}
	m.mu.Unlock()
}

func (m *terminalManager) markReleased(c *terminalConnection, now func() time.Time) {
	m.mu.Lock()
	c.denied = true
	c.deniedAt = sampleNow(now)
	m.mu.Unlock()
}

func (m *terminalManager) cancelPendingWatch(c *terminalConnection) {
	m.mu.Lock()
	if c.watchReady != nil && c.watchCancel != nil {
		c.watchCancel()
		c.watchReady = nil
	}
	m.mu.Unlock()
}

func (m *terminalManager) signalWatchReady(c *terminalConnection) {
	m.mu.Lock()
	if m.connections[terminalConnectionID(c.viewer, c.id)] == c && c.watchReady != nil {
		close(c.watchReady)
		c.watchReady = nil
	}
	m.mu.Unlock()
}

func (m *terminalManager) copyRekeyTarget(old, dst *terminalConnection) {
	m.mu.Lock()
	dst.terminalID, dst.client = old.terminalID, old.client
	m.mu.Unlock()
}

func (m *terminalManager) rekeySourceValid(old *terminalConnection, now func() time.Time) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return !old.denied && old.terminalID.Valid() && old.expires.After(sampleNow(now))
}

func (m *terminalManager) rekeyWatchState(c *terminalConnection, now func() time.Time) (terminal.ID, string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	valid := m.connections[terminalConnectionID(c.viewer, c.id)] == c && !c.denied && c.expires.After(sampleNow(now))
	return c.terminalID, c.client, valid
}

type admitConnectionResult struct {
	existing         *terminalConnection
	existingOK       bool
	existingKeyMatch bool
	admitted         bool
	viewerCount      int
	totalCount       int
}

func (m *terminalManager) admitOrExisting(c *terminalConnection, preCode string) admitConnectionResult {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.connections == nil {
		m.connections = map[string]*terminalConnection{}
	}
	id := terminalConnectionID(c.viewer, c.id)
	if old := m.connections[id]; old != nil {
		keyMatch := old.keyID == c.keyID && bytes.Equal(old.key.Bytes(), c.key.Bytes())
		return admitConnectionResult{
			existing:         old,
			existingOK:       preCode == "" && !old.denied && keyMatch,
			existingKeyMatch: keyMatch,
			totalCount:       len(m.connections),
		}
	}
	viewerCount := 0
	for _, row := range m.connections {
		if row.viewer == c.viewer {
			viewerCount++
		}
	}
	totalCount := len(m.connections)
	if totalCount >= CloudTerminalConnectionsLimit || viewerCount >= CloudTerminalViewerConnectionsLimit {
		return admitConnectionResult{viewerCount: viewerCount, totalCount: totalCount}
	}
	m.connections[id] = c
	return admitConnectionResult{admitted: true, viewerCount: viewerCount, totalCount: totalCount + 1}
}

func (m *terminalManager) listSnapshot() []*terminalConnection {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*terminalConnection, 0, len(m.connections))
	for _, c := range m.connections {
		out = append(out, c)
	}
	return out
}

func (m *terminalManager) viewerConnections(viewer string) []*terminalConnection {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*terminalConnection
	for _, c := range m.connections {
		if c.viewer == viewer {
			out = append(out, c)
		}
	}
	return out
}

func (m *terminalManager) closeAll() []*terminalConnection {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.authenticated = nil
	retired := make([]*terminalConnection, 0, len(m.connections))
	for id, c := range m.connections {
		c.frameBase = nil
		c.frameCandidate = nil
		if c.watchCancel != nil {
			c.watchCancel()
		}
		delete(m.connections, id)
		retired = append(retired, c)
	}
	m.retireAfterReceipt = nil
	return retired
}

func (m *terminalManager) dropLocked(c *terminalConnection) bool {
	id := terminalConnectionID(c.viewer, c.id)
	if m.connections[id] != c {
		return false
	}
	c.frameBase = nil
	c.frameCandidate = nil
	delete(m.connections, id)
	for pendingID, pending := range m.retireAfterReceipt {
		if pending == c {
			delete(m.retireAfterReceipt, pendingID)
		}
	}
	if c.watchCancel != nil {
		c.watchCancel()
	}
	return true
}

func (m *terminalManager) drop(c *terminalConnection) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.dropLocked(c)
}

// dropIfExpired atomically checks key, unconfirmed, watch-receipt, and
// revocation-tombstone deadlines under one lock acquisition and removes c if
// any has elapsed, preventing a race where a receipt settles between checking
// the deadline and removing the connection. present is false if c was already
// removed from the active table before this check.
func (m *terminalManager) dropIfExpired(c *terminalConnection, now func() time.Time) (present, dropped, denied bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.connections[terminalConnectionID(c.viewer, c.id)] != c {
		return false, false, false
	}
	t := sampleNow(now)
	if !c.expires.After(t) ||
		(!c.unconfirmedDeadline.IsZero() && !c.unconfirmedDeadline.After(t)) ||
		(!c.watchReceiptDeadline.IsZero() && !c.watchReceiptDeadline.After(t)) ||
		(c.denied && !c.deniedAt.Add(CloudTerminalRevocationRetireSecondsLimit*time.Second).After(t)) {
		return true, m.dropLocked(c), false
	}
	return true, false, c.denied
}

func (m *terminalManager) markDeniedForRefusal(c *terminalConnection, now func() time.Time) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.connections[terminalConnectionID(c.viewer, c.id)] != c {
		return false
	}
	c.denied = true
	c.frameBase = nil
	c.frameCandidate = nil
	if c.deniedAt.IsZero() {
		c.deniedAt = sampleNow(now)
	}
	for id, pending := range m.retireAfterReceipt {
		if pending == c {
			delete(m.retireAfterReceipt, id)
		}
	}
	if c.watchCancel != nil {
		c.watchCancel()
	}
	return true
}

func (m *terminalManager) markDeniedForRevocation(c *terminalConnection, now func() time.Time) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c.denied || m.connections[terminalConnectionID(c.viewer, c.id)] != c {
		return false
	}
	c.denied = true
	c.frameBase = nil
	c.frameCandidate = nil
	c.deniedAt = sampleNow(now)
	if c.watchCancel != nil {
		c.watchCancel()
	}
	return true
}

func (m *terminalManager) recordRetireAfterReceiptLocked(settleID string, c *terminalConnection) {
	if m.retireAfterReceipt == nil {
		m.retireAfterReceipt = map[string]*terminalConnection{}
	}
	m.retireAfterReceipt[settleID] = c
}

// publishTrackedRetire publishes a final refusal or revocation notice under
// terminals.mu and registers c for retirement upon settlement so a fast settle
// cannot arrive before retireAfterReceipt records the sequence.
func (m *terminalManager) publishTrackedRetire(channel string, c *terminalConnection, publish func() (uint64, error)) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	seq, err := publish()
	if err == nil {
		m.recordRetireAfterReceiptLocked(terminalReceiptSettleID(channel, seq), c)
	}
	return err
}

func (m *terminalManager) receipt(c *terminalConnection, requestID string) []byte {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]byte(nil), c.receipts[requestID]...)
}

func (m *terminalManager) claimReceiptSlot(c *terminalConnection, requestID string) (previous []byte, busy bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c.pendingReceipts == nil {
		c.pendingReceipts = map[string]bool{}
	}
	if prev := c.receipts[requestID]; prev != nil {
		return append([]byte(nil), prev...), false
	}
	if c.pendingReceipts[requestID] {
		return nil, true
	}
	c.pendingReceipts[requestID] = true
	return nil, false
}

func (m *terminalManager) releaseReceiptSlot(c *terminalConnection, requestID string) {
	m.mu.Lock()
	delete(c.pendingReceipts, requestID)
	m.mu.Unlock()
}

func (m *terminalManager) expireReceiptsLocked(c *terminalConnection, now time.Time) {
	cutoff := now.Add(-CloudTerminalReceiptSecondsLimit * time.Second)
	gone := 0
	for gone < len(c.receiptOrder) && gone < len(c.receiptTimes) && !c.receiptTimes[gone].After(cutoff) {
		delete(c.receipts, c.receiptOrder[gone])
		gone++
	}
	if gone > 0 {
		c.receiptOrder = append(c.receiptOrder[:0], c.receiptOrder[gone:]...)
		c.receiptTimes = append(c.receiptTimes[:0], c.receiptTimes[gone:]...)
	}
}

func (m *terminalManager) rememberReceiptLocked(c *terminalConnection, requestID string, data []byte, now time.Time) string {
	m.expireReceiptsLocked(c, now)
	if _, present := c.receipts[requestID]; present {
		c.receipts[requestID] = data
		return ""
	}
	stage := ""
	if len(c.receiptOrder) >= CloudTerminalReceiptsLimit {
		gone := len(c.receiptOrder) - CloudTerminalReceiptsLimit + 1
		for _, id := range c.receiptOrder[:gone] {
			delete(c.receipts, id)
		}
		c.receiptOrder = append(c.receiptOrder[:0], c.receiptOrder[gone:]...)
		c.receiptTimes = append(c.receiptTimes[:0], c.receiptTimes[gone:]...)
		m.receiptsEvicted += int64(gone)
		m.receiptEvictedAt = now
		before := c.receiptsEvicted
		c.receiptsEvicted += gone
		c.stageLines++
		if bits.Len(uint(before)) != bits.Len(uint(c.receiptsEvicted)) {
			stage = fmt.Sprintf("cloud terminal stage n=%d stage=receipt_evicted op=- outcome=evicted evicted=%d",
				c.stageLines, c.receiptsEvicted)
		}
	}
	if c.receipts == nil {
		c.receipts = map[string][]byte{}
	}
	c.receiptOrder = append(c.receiptOrder, requestID)
	c.receiptTimes = append(c.receiptTimes, now)
	c.receipts[requestID] = data
	return stage
}

func (m *terminalManager) stageLocked(c *terminalConnection, stage, operation, outcome string) string {
	c.stageLines++
	if routineStageOutcomes[outcome] {
		c.stageRoutine++
		if c.stageRoutine > CloudTerminalObservationRowsLimit && c.stageRoutine%CloudTerminalStageRoutineEvery != 0 {
			return ""
		}
	} else {
		c.stageNotable++
		if c.stageNotable > CloudTerminalObservationRowsLimit && c.stageNotable%CloudTerminalStageNotableEvery != 0 {
			return ""
		}
	}
	return fmt.Sprintf("cloud terminal stage n=%d stage=%s op=%s outcome=%s",
		c.stageLines, stage, terminalStageWord(operation), terminalStageWord(outcome))
}

func (m *terminalManager) logStage(c *terminalConnection, stage, operation, outcome string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.stageLocked(c, stage, operation, outcome)
}

func (m *terminalManager) settleReceipt(machineID, channel string, seq uint64, kind adaptercloud.SettleKind) receiptSettlementOutcome {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out receiptSettlementOutcome
	for _, connection := range m.connections {
		if settleFrameLocked(connection, channel, seq, kind) {
			if kind != adaptercloud.SettleDelivered && kind != adaptercloud.SettleRateLimited && kind != adaptercloud.SettleBurned {
				out.failed = connection
			}
			break
		}
		if channel == terminalReceiptChannel(machineID, connection) {
			m.settleReceiptChannelLocked(connection, seq, kind, &out)
			break
		}
	}
	id := terminalReceiptSettleID(channel, seq)
	out.retireTarget = m.retireAfterReceipt[id]
	delete(m.retireAfterReceipt, id)
	return out
}

func settleFrameLocked(c *terminalConnection, channel string, seq uint64, kind adaptercloud.SettleKind) bool {
	if channel != c.framePendingChannel || !c.framePending || c.framePendingSeq != seq {
		return false
	}
	c.framePending = false
	// A burned frame got no answer (the relay went quiet past the spool's
	// attempt window): like a rate-limited one it does not become the delta
	// base, and the next screen goes out.
	if kind == adaptercloud.SettleDelivered {
		c.frameBase = c.frameCandidate
		c.frameBaseSeq = c.frameCandidateSeq
		c.frameBaseTerminalID = c.frameCandidateTerminalID
	}
	c.frameCandidate = nil
	c.framePendingChannel = ""
	return true
}

func (m *terminalManager) settleReceiptChannelLocked(c *terminalConnection, seq uint64, kind adaptercloud.SettleKind, out *receiptSettlementOutcome) {
	if c.probePending && c.probeSeq == seq {
		c.probePending = false
		if kind == adaptercloud.SettleDelivered {
			c.probeSince = time.Time{}
		}
		// The relay refused it for its own load, or never answered it, which
		// says nothing about this viewer: the next probe asks again, and
		// probeSince bounds it.
		if kind == adaptercloud.SettleRateLimited || kind == adaptercloud.SettleBurned {
			return
		}
	}
	if operation, ok := c.receiptOps[seq]; ok {
		delete(c.receiptOps, seq)
		out.stage = m.stageLocked(c, "receipt_settled", operation, string(kind))
	}
	retry, retrying := c.receiptRetries[seq]
	delete(c.receiptRetries, seq)
	if kind == adaptercloud.SettleRateLimited && retrying && retry.attempt < CloudTerminalReceiptBusyRetriesLimit {
		out.resend = c
		out.again = receiptRetry{receipt: retry.receipt, attempt: retry.attempt + 1}
		return
	}
	// A burned receipt got no answer. An everyday one is let go: the viewer
	// stops waiting after ten seconds and reconciles a lost receipt with its
	// next control query. One a handshake waits on (rekey, activate, watch)
	// fails the connection, as an undelivered one does, because nothing else
	// would end that wait.
	if kind == adaptercloud.SettleBurned &&
		!(c.rekeyReceiptPending && c.rekeyReceiptSeq == seq) &&
		!(c.activateReceiptPending && c.activateReceiptSeq == seq) &&
		!(c.watchReceiptPending && c.watchReceiptSeq == seq) {
		return
	}
	if kind != adaptercloud.SettleDelivered {
		out.failed = c
		return
	}
	if c.rekeyReceiptPending && c.rekeyReceiptSeq == seq {
		c.rekeyReceiptPending = false
		out.startRekey = c
	} else if c.activateReceiptPending && c.activateReceiptSeq == seq {
		c.activateReceiptPending = false
		c.rekeyPending = false
		out.retireOld = c.activateOld
		c.activateOld = nil
	} else if c.watchReceiptPending && c.watchReceiptSeq == seq {
		c.watchReceiptPending = false
		c.watchReceiptDeadline = time.Time{}
		if c.watchReady != nil {
			close(c.watchReady)
			c.watchReady = nil
		}
	}
}

func (m *terminalManager) nextDirectOwner(viewer string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, other := range m.connections {
		if other.viewer == viewer && other.carrier == carrierDirect && !other.denied {
			return other.id
		}
	}
	return ""
}

func (m *terminalManager) directConnectionsFor(viewer string) []*terminalConnection {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*terminalConnection
	for _, c := range m.connections {
		if c.viewer == viewer && c.carrier == carrierDirect {
			out = append(out, c)
		}
	}
	return out
}

func (m *terminalManager) nextDirectSeq(c *terminalConnection) uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	c.directSeq++
	return c.directSeq
}

func (m *terminalManager) ackDirectFrame(viewer, connection string, frameSeq uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.connections[terminalConnectionID(viewer, connection)]
	if c == nil || c.carrier != carrierDirect || !c.framePending || c.frameCandidateSeq != frameSeq {
		return
	}
	c.framePending = false
	c.frameBase = c.frameCandidate
	c.frameBaseSeq = c.frameCandidateSeq
	c.frameBaseTerminalID = c.frameCandidateTerminalID
	c.frameCandidate = nil
	c.framePendingChannel = ""
	c.framePendingAt = time.Time{}
}

func (m *terminalManager) directSweepCheck(c *terminalConnection, now func() time.Time) (ackLate, probeLate, probeDue bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c.carrier != carrierDirect || c.denied || m.connections[terminalConnectionID(c.viewer, c.id)] != c {
		return false, false, false
	}
	t := sampleNow(now)
	ackLate = c.framePending && !c.framePendingAt.IsZero() &&
		t.Sub(c.framePendingAt) >= CloudTerminalDirectAckSecondsLimit*time.Second
	// A probe the relay refused for its own load is asked again; the relay has
	// still to deliver one within a probe interval more than the unsettled bound.
	probeLate = (c.probePending && t.Sub(c.probeAt) >= CloudTerminalDirectProbeUnsettledSecondsLimit*time.Second) ||
		(!c.probeSince.IsZero() && t.Sub(c.probeSince) >=
			(CloudTerminalDirectProbeUnsettledSecondsLimit+CloudTerminalDirectProbeSecondsLimit)*time.Second)
	probeDue = !c.probePending && t.Sub(c.probeAt) >= CloudTerminalDirectProbeSecondsLimit*time.Second
	return ackLate, probeLate, probeDue
}

func (m *terminalManager) sendDirectProbe(c *terminalConnection, now func() time.Time, publish func(n uint64) (uint64, error)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c.probeN++
	seq, err := publish(c.probeN)
	c.probeAt = sampleNow(now)
	if c.probeSince.IsZero() {
		c.probeSince = c.probeAt
	}
	if err != nil {
		// Unsent is unsettled: the deadline above retires the connection.
		c.probePending = true
		c.probeSeq = 0
		return
	}
	c.probePending = true
	c.probeSeq = seq
}

func (m *terminalManager) clearUnverified(c *terminalConnection) {
	m.mu.Lock()
	c.unverifiedSince = time.Time{}
	m.mu.Unlock()
}

// markUnverifiedExpired tracks a continuous streak of unverifiable authority.
// The connection is paused, not revoked: frames and requests are refused as
// they come while the roster cannot be read. A streak that outlasts the bound
// retires the registration without terminal_access_revoked; the viewer reconnects.
func (m *terminalManager) markUnverifiedExpired(c *terminalConnection, now func() time.Time) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := sampleNow(now)
	if c.unverifiedSince.IsZero() {
		c.unverifiedSince = t
	}
	return !c.unverifiedSince.Add(CloudTerminalUnverifiedRetireSecondsLimit * time.Second).After(t)
}
