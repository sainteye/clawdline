package orchestrator

import (
	"bytes"
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/domain/session"
)

type machineOp byte

const (
	opDispatch machineOp = iota
	opAccept
	opSuccess
	opFailure
	opCancel
	opAcquire
	opRenew
	opRelease
	opLeaveQueue
	opWait
	opCloseWait
	opTick
	opRelay
	opBeforeStart
	opDuringStart
	opBeforeCommit
	opRestart
	opRecover
	opPump
	opAck
	opCheckout
	opSettleCheckout
	opDirty
	opLanding
	opAncestry
	opPreview
	opReclaim
)

// Each stream is a series of (operation, operand) pairs. Opcodes 224–255
// select the other table so a run can interleave both families of operations.
var dispatchMachineOps = []machineOp{
	opDispatch, opAccept, opSuccess, opFailure, opCancel,
	opAcquire, opRenew, opRelease, opLeaveQueue, opWait, opCloseWait,
	opTick, opRestart, opAck, opPump,
}

var recoveryMachineOps = []machineOp{
	opRelay, opBeforeStart, opDuringStart, opBeforeCommit, opRestart, opRecover,
	opCheckout, opSettleCheckout, opDirty, opLanding, opAncestry, opPreview,
	opReclaim, opTick, opDispatch, opSuccess, opPump, opAck,
}

func FuzzDispatchClaimsAndLeasesStateMachine(f *testing.F) {
	// Parent and child path claims, cancel, and replay across settlement.
	f.Add([]byte{0, 0, 1, 0, 0, 1, 4, 0, 0, 1, 0, 1, 3, 1, 0, 0})
	// A failed launch releases its claim just as a result file does.
	f.Add([]byte{0, 128, 0, 2, 2, 2, 0, 0, 0, 1, 3, 1, 0, 1})
	// Saturation, FIFO release, expiry and the old owner's renewal.
	f.Add([]byte{5, 0, 5, 1, 5, 2, 5, 3, 7, 0, 5, 1, 11, 1, 5, 2, 6, 1, 8, 2})
	// The silent older waiter stays queued but lets the active waiter take the lease.
	f.Add([]byte{5, 0, 5, 1, 5, 2, 11, 1, 5, 2, 7, 2, 5, 1})
	f.Add([]byte{9, 0, 9, 1, 9, 0, 9, 2, 10, 0, 9, 2, 12, 0, 10, 3})
	f.Fuzz(func(t *testing.T, input []byte) {
		runBrokerMachine(t, dispatchMachineOps, recoveryMachineOps, input)
	})
}

func FuzzOutboxAndReclaimStateMachine(f *testing.F) {
	// Restart with a lease held and effects interrupted at three boundaries.
	f.Add([]byte{224 + 5, 0, 1, 0, 2, 1, 3, 2, 0, 3, 4, 0, 0, 0, 0, 1, 0, 2, 0, 3, 5, 0, 224 + 7, 0, 4, 0})
	// Recover pending and started messages on the same store handle, after
	// checking that neither is touched while still inside its grace period.
	f.Add([]byte{1, 0, 2, 1, 3, 2, 5, 0, 13, 0, 5, 0, 13, 2, 5, 0, 5, 0})
	// The recorded landing and current target ancestry can disagree.
	f.Add([]byte{6, 0, 11, 0, 7, 0, 11, 0, 13, 3, 11, 0, 9, 0, 11, 0, 13, 3, 11, 0, 10, 0,
		8, 0, 12, 0, 8, 0, 11, 0, 12, 0, 12, 0})
	// A clean checkout already on the target is kept during grace and removed afterward.
	f.Add([]byte{6, 0, 7, 0, 10, 0, 9, 0, 12, 0, 13, 3, 12, 0})
	f.Add([]byte{14, 0, 15, 0, 16, 0, 4, 0, 17, 0, 13, 3, 16, 0, 17, 0})
	f.Fuzz(func(t *testing.T, input []byte) {
		runBrokerMachine(t, recoveryMachineOps, dispatchMachineOps, input)
	})
}

func TestDeadLetterRecoveryReproducer(t *testing.T) {
	input := []byte{0x00, 0x00, 0x04, 0x00}
	input = append(input, bytes.Repeat([]byte{0x0e, 0x00, 0x0b, 0x02}, 9)...)
	input = append(input, 0x0c, 0x00)
	runBrokerMachine(t, dispatchMachineOps, recoveryMachineOps, input)
}

func TestRandomizedBrokerDispatchClaimsLeases(t *testing.T) {
	runSeededBrokerMachines(t, dispatchMachineOps, recoveryMachineOps, []byte{0, 0, 0, 1, 4, 0, 0, 1, 5, 0, 5, 1, 5, 2, 5, 3, 9, 0, 9, 1, 9, 2})
}

func TestRandomizedOutboxRecoveryAndReclaim(t *testing.T) {
	runSeededBrokerMachines(t, recoveryMachineOps, dispatchMachineOps, []byte{1, 0, 2, 1, 3, 2, 4, 0, 6, 0, 7, 0, 9, 0, 10, 0})
}

func runSeededBrokerMachines(t *testing.T, primary, secondary []machineOp, prefix []byte) {
	t.Helper()
	for seed := uint64(1); seed <= 12; seed++ {
		t.Run(fmt.Sprintf("seed_%d", seed), func(t *testing.T) {
			rng := rand.New(rand.NewPCG(seed, 0))
			var stream [96]byte
			copy(stream[:], prefix)
			for i := len(prefix); i < len(stream); i++ {
				stream[i] = byte(rng.Uint32())
			}
			runBrokerMachine(t, primary, secondary, stream[:])
		})
	}
}

func runBrokerMachine(t *testing.T, primary, secondary []machineOp, input []byte) {
	t.Helper()
	m := newBrokerMachine(t)
	for i := 0; i+1 < len(input) && i < 2*64; i += 2 {
		ops, selector, arg := primary, int(input[i]), input[i+1]
		if selector >= 224 {
			ops, selector = secondary, selector-224
		}
		op := ops[selector%len(ops)]
		m.now = m.now.Add(time.Second)
		t.Logf("step %d: operation %d operand %d", i/2, op, arg)
		m.step(op, arg)
		m.check()
	}
	// A stream can stop with effects in either crash window. Finish at a
	// quiescent point, then prove a second recovery has nothing left to do.
	for _, s := range m.messages {
		if s.interrupted() {
			m.restart()
			break
		}
	}
	m.recoverMessages()
	m.check()
}

const machineSlots = 6

type brokerMachine struct {
	t       *testing.T
	ctx     context.Context
	state   string
	project string
	now     time.Time
	broker  *Broker
	db      *store.Store
	pushes  *deadLetterPushStore
	host    Config

	tasks       [machineSlots]machineTask
	lease       machineLease
	waits       [machineSlots]string
	messages    [machineSlots]machineMessage
	deadLetters int
	checkouts   [3]machineCheckout
	git         *machineGit
}

func newBrokerMachine(t *testing.T) *brokerMachine {
	t.Helper()
	m := &brokerMachine{
		t: t, ctx: t.Context(), state: t.TempDir(), project: t.TempDir(),
		now: time.Now().UTC().Truncate(time.Second),
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CLAWDLINE_NEXT_DIR", m.state)
	t.Setenv("CLAWDLINE_ISOLATED", "1")
	m.git = &machineGit{repo: t.TempDir(), checkouts: make(map[string]*machineGitCheckout)}
	m.host = Config{
		Host: brokerstate.SessionHost{
			Live: m.live, Launcher: &machineLauncher{},
			Settings: &brokerstate.SettingsPolicyPortFuncs{OnProductLanguage: func() string { return "en" }},
			Processes: &brokerstate.ProcessPortFuncs{
				OnCWDs: func(context.Context) ([]string, error) { return []string{m.state}, nil },
				OnUses: func(context.Context, string) string { return "absent" },
			},
			TerminalIO: &brokerstate.TerminalPortFuncs{
				OnType: m.typeLine,
				OnScreen: func(context.Context, string) (string, bool) {
					return "❯ ", true
				},
			},
		},
		Dispatch:     dispatchsvc.LaunchOptions{Executable: "clawdline-test", ScreenReadEvery: time.Millisecond},
		Coordination: dispatchsvc.CoordinationOptions{LeaseLine: machineQueueCap, OpenWaits: machineWaitCap},
	}
	m.reopen()
	t.Cleanup(func() { m.must(m.db.Close()) })
	return m
}

func (m *brokerMachine) reopen() {
	db, err := store.Open(m.state)
	m.must(err)
	m.db = db
	cfg := m.host
	repos := newTestStoreRepos(db)
	repos.Outbox = &machineEffectStore{BrokerOutboxRepository: repos.Outbox}
	cfg.Ledger = &brokerstate.TaskLedger{
		Store: repos, Dir: m.state, Clock: func() time.Time { return m.now },
		Resources: resourcesvc.Service{
			Projects: projects.BrokerProjects{}, Tasks: taskdir.New(m.state), Git: m.git,
			ReclaimGrace: machineGrace,
		},
	}
	m.broker = New(cfg)
	m.pushes = watchDeadLetterPushes(m.broker)
	m.broker.Beat.Reading = func(ctx context.Context) session.Inventory {
		return session.Inventory{Sessions: m.live(ctx), Sources: map[string]bool{"tmux": true}}
	}
}

func (m *brokerMachine) live(context.Context) []session.Session {
	rows := []session.Session{{ID: w2Source, Assistant: session.AssistantClaude, ConversationID: rootConversation},
		{ID: w2Target, Assistant: session.AssistantClaude, ConversationID: machineID('a', 0)}}
	for i := range m.tasks {
		rows = append(rows, session.Session{ID: fmt.Sprintf("%%%d", 10+i), Assistant: session.AssistantClaude, ConversationID: machineID('b', i)})
	}
	opened := int(m.host.Host.Launcher.(*machineLauncher).opens.Load())
	for i := 1; i <= opened; i++ {
		rows = append(rows, session.Session{ID: fmt.Sprintf("%%%d", 30+i), Assistant: session.AssistantClaude})
	}
	return rows
}

type machineLauncher struct {
	openingLauncher
	opens atomic.Int32
	fail  bool
}

func (l *machineLauncher) NewTmuxSession(context.Context, string, string, string) (string, error) {
	n := l.opens.Add(1)
	if l.fail {
		return "", fmt.Errorf("injected launch failure")
	}
	return fmt.Sprintf("%%%d", 30+n), nil
}

func machineID(kind byte, i int) string {
	return fmt.Sprintf("%c1000000-0000-4000-8000-%012x", kind, i)
}

func (m *brokerMachine) must(err error) {
	m.t.Helper()
	if err != nil {
		m.t.Fatal(err)
	}
}

func (m *brokerMachine) code(err error, want string) {
	m.t.Helper()
	if (want == "" && err != nil) || refusalCode(err) != want {
		m.t.Fatalf("got %v (code %q), want code %q", err, refusalCode(err), want)
	}
}

func (m *brokerMachine) step(op machineOp, arg byte) {
	m.t.Helper()
	slot := int(arg) % machineSlots
	switch op {
	case opDispatch:
		m.dispatch(slot, arg&128 != 0)
	case opAccept, opSuccess, opFailure, opCancel:
		m.moveTask(op, slot)
	case opAcquire, opRenew, opRelease, opLeaveQueue:
		m.moveLease(op, slot)
	case opWait, opCloseWait:
		m.moveWait(op, slot, arg&128 != 0)
	case opTick:
		jumps := [...]time.Duration{brokerstate.LeaseRenewal, brokerstate.WaiterSilence, brokerstate.WaiterForgotten, machineGrace}
		m.now = m.now.Add(jumps[int(arg)%len(jumps)])
	case opRelay, opBeforeStart, opDuringStart, opBeforeCommit:
		m.relay(op, slot)
	case opRestart:
		m.restart()
	case opRecover:
		m.recoverMessages()
	case opPump:
		m.pump()
	case opAck:
		m.ack(slot, arg&128 != 0)
	case opCheckout, opSettleCheckout, opDirty, opLanding, opAncestry:
		m.moveCheckout(op, int(arg)%len(m.checkouts))
	case opPreview, opReclaim:
		m.reclaim(op == opPreview)
	}
}

func (m *brokerMachine) check() {
	m.t.Helper()
	m.checkTasks()
	m.checkCoordination()
	m.checkMessages()
	m.checkCheckouts()
}

func (m *brokerMachine) makeDir(path string) {
	m.t.Helper()
	m.must(os.MkdirAll(path, 0o700))
}
