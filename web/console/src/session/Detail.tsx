import { BROWSER_TAKEOVER, SNIPPET_PROJECT_KNOWN } from "../bus/channels.ts"
import { useChannel } from "../bus/use-channel.ts"
import { HeaderOptions, type HeaderOption } from "./HeaderOptions.js"
import { ToolLibrary } from "../tool-library/ToolLibrary.js"
import { localized, toolTarget, type ToolDraft } from "../tool-library/model.js"
import { outputSessionKey, readOutputs } from "./output-files-api.js"
import { useRead } from "../reads/hooks.js"
import { OutputFiles } from "./OutputFiles.js"
import { WorkflowProfileHeader } from "./workflow-profile-header.js"
import { assistantComposeAdmits, assistantStateCurrent, assistantProtocolOwned, sessionActionVisibility } from "./antigravity-ui.js"
import { assistantFactsMachine, useAssistantFacts, useAssistantQueues } from "./assistant-facts.js"
import { catalogWord, currentCatalogTag } from "../catalog.js"
import type { Icon, ScanSource, SessionAgent, SessionRow, SessionShell, TaskRow } from "@clawdline/contract"
import { ChildCloseNotice } from "./ChildCloseNotice.js"
import {
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
  type KeyboardEvent as ReactKeyboardEvent,
  type RefObject,
  type ComponentPropsWithRef,
} from "react"
import { requestConfirm, requestInfo, useClosingId } from "../overlays/index.js"
import { toast, toastFailure } from "../overlays/toast.js"
import * as L from "../legacy/bridge.js"
import { requestDocuments } from "../legacy/documents-bridge.js"
import { requestUserMessages } from "../legacy/user-messages-bridge.js"
import { requestSnippets, snippetProjectFor } from "../legacy/snippets-bridge.js"
import { askFocus, askInterrupt } from "../legacy/screen-bridge.js"
import type { FleetDetailProblem } from "../cloud/all-machine-sessions.js"
import { Transcript } from "./Transcript.js"
import { HoldGesture } from "./hold-gesture.js"
import { callCopilotAbout, wakeCopilotCall } from "./copilot-call.js"
import "./detail-head-call.css"
import { GitPanel } from "./GitPanel.js"
import { Composer } from "./Composer.js"
import { composerDraftKey } from "./composer-drafts.js"
import { nativeTerminalCommand, nativeTerminalAvailable as terminalPanelAvailable } from "./native-terminal-command.js"
import { NativeTerminalPanel } from "./NativeTerminalPanel.js"
import { MenuHandoffNotice } from "./MenuHandoffNotice.js"
import { menuHandoffDelay, unreadMenuSeen, type UnreadMenu } from "./menu-handoff.js"
import { pendingSends } from "./send.js"
import { ScreenPanel } from "./ScreenPanel.js"
import { BrowserChip, BrowserPanel, useBrowserTab } from "./BrowserPanel.js"
import { ComputerPanel } from "../computer/ComputerPanel.js"
import { COMPUTER_TAKEOVER } from "../computer/channel.ts"
import { cw } from "../computer/words.js"
import { ShellPanel } from "./ShellPanel.js"
import { BackgroundStrip } from "./BackgroundStrip.js"
import { StatusLine } from "./StatusLine.js"
import { Todos } from "./Todos.js"
import { interventionTarget, type InterventionTarget } from "./intervention-composer.js"
import { UserMessages } from "./UserMessages.js"
import { Snippets } from "./Snippets.js"
import { conversationNotStarted } from "./readiness.js"
import { agentName, agentStateWord } from "./WorkTree.js"
import { agentModelName } from "./work-tree.js"
import { nextWord } from "../next-strings.js"
import { placePresence, useFirstRun } from "./first-run.js"
import { Start } from "./Start.js"
import "./first-run.css"
import { readProjectPlaces } from "../pages/work/api.js"
import { hostedConsole, openTerminal, TerminalRequestError } from "../pages/terminal/api.js"
import { firstSize } from "../pages/terminal/TerminalProjectList.js"
import { openNewTerminal, openTerminalPage } from "../pages/terminal/navigate.js"
import { terminalRefusalWords } from "../pages/terminal/words.js"
import { richSessionSwipeActions } from "./swipe.js"
import { BRAND_MARK, detailSessionName, sessionCoordinatorBound } from "../brand-mark.js"
import { headPersona, type HeadPersona } from "../personas.js"
import { PersonaBot, usePersonas } from "./PersonaBot.js"
import { SkillBotToggle, SkillStrip, useDetailSkills } from "./SkillUse.js"
import "./work-tree.css"
import "./git-status.css"
import "./empty-detail.css"
import "./detail-head.css"
import "./detail-loading.css"

/**
 * Whether this transport can read a project's snippets — `snippetControls(api).read`
 * in `view/snippets-data.js`. This daemon owns the five routes now
 * (internal/transport/http/snippets.go), so the answer is yes, and the header's
 * mark and the `⋯` row both take their shape from this one answer, as they take
 * it from one function there.
 *
 * A transport that turns out not to carry them — the Cloud does not — says so in
 * the answer to the sheet's own read, by name, rather than by a control that was
 * never drawn. There is no relay client object here to ask the way the original
 * asks one, so this is the one place the question is answered.
 */
const SNIPPETS_READABLE = true

/** The same Session detail pane owns the local and pinned Cloud layout. */
export function DetailPane({ children, className, ...props }: ComponentPropsWithRef<"section">) {
  return <section {...props} className={["pane pane-detail", className].filter(Boolean).join(" ")}>{children}</section>
}

function suggestionsTitle(): string {
  return catalogWord("literal", "32c2f23b127b")
}

/**
 * Whether this conversation has outputs to open. Only a positive index answer
 * reveals the entrance; until then, a change in the existing Session feed
 * (its activity or state) rechecks it without adding a polling timer. The
 * index belongs to this exact conversation, not a fresh row object.
 */
function useOutputsKnown(row: SessionRow | null, identity: string): boolean {
  const [knownFor, setKnownFor] = useState<string | null>(null)
  const known = knownFor === identity
  const key = !row || conversationNotStarted(row) || known ? null : JSON.stringify([identity, row.activity?.at ?? null, row.state])
  // A failed read is unknown or unsupported output history: it does not reveal an empty entrance.
  const index = useRead(key, (signal) => readOutputs(row!.id, signal))
  const found = index.status === "ready" && !!index.data?.files.length
  useEffect(() => { if (found) setKnownFor(identity) }, [found, identity])
  return known
}

/**
 * The conversation, which is what this pane is for.
 *
 * In the original the transcript is the pane and the composer is under it, so a
 * person reads and answers without changing what they are looking at. That is
 * the arrangement being replicated, not a list with a detail popover.
 *
 * The header is `renderDetailHead` (`view/transcript.js`) and the markup is
 * `index.html`'s, element for element: the identity block is two buttons, the
 * mark (snippets) and the name (session info).
 *
 * `listUnknown` is the original's `listUnknown()` (`view/waits.js`): true while
 * the first list is still on its way, when the header says nothing rather than
 * "no session open". The list's loading state is not this file's to read, so the
 * page passes it; left out, the header behaves as if the list had arrived.
 */
export function Detail({
  row,
  active,
  readerMachine,
  tasks: _tasks,
  messageSenders,
  onOpenMessageSender,
  messageSenderNeedsGeneration,
  onBack,
  onDid,
  onSent,
  listUnknown = false,
  loadingDetail = false,
  projectedCoordinatorBound = false,
  emptyProblem,
  scanSources,
  sessionCount,
  viewReturn,
}: {
  row: SessionRow | null
  active: boolean
  readerMachine?: string | null
  tasks: TaskRow[] | null
  messageSenders: ReadonlyMap<string, SessionRow>
  onOpenMessageSender?: (row: SessionRow) => void
  messageSenderNeedsGeneration: boolean
  onBack: () => void
  onDid: () => void
  /**
   * After a send was delivered. Left out while the live stream carries the
   * machine's own news: the row moving is a frame on its way, and a read of the
   * whole session list on top of it was the same answer twice.
   */
  onSent?: () => void
  listUnknown?: boolean
  loadingDetail?: boolean
  projectedCoordinatorBound?: boolean
  emptyProblem?: FleetDetailProblem | null
  scanSources?: readonly ScanSource[]
  /** Rows the list holds, for the home screen's first-run words; unknown when left out. */
  sessionCount?: number
  /** On a desk with a pinned view, the back button returns to it. */
  viewReturn?: string
}) {
  const T = L.strings
  // An owned conversation reads the machine's inventory too, only for its
  // queue capability: one read per machine and execution, not one per native
  // observation, because that capability does not follow the screen.
  const owned = assistantProtocolOwned(row)
  const readiness = useAssistantFacts(assistantFactsMachine(row), row?.execution_generation, owned ? 0 : row?.source?.observed_at,
    owned || (row?.assistant === "antigravity" && assistantStateCurrent(row)))
  const assistantFacts = readiness.assistants.find(facts => facts.id === row?.assistant)
  const assistantQueues = useAssistantQueues(JSON.stringify([assistantFactsMachine(row), row?.execution_generation ?? ""]),
    readiness, row?.assistant) && owned
  const [agentId, setAgentId] = useState<string | null>(null)
  const [suggestedDraft, setSuggestedDraft] = useState<{ target: InterventionTarget; text: string; id: number } | null>(null)
  const suggestedDraftSerial = useRef(0)
  useEffect(() => { setAgentId(null); setSuggestedDraft(null) }, [row?.id])
  const chooseAgent = (id: string | null) => { setSuggestedDraft(null); setAgentId(id) }
  const selectedAgent = row?.agents?.find((agent) => agent.id === agentId) ?? null
  // Which session is being closed, as `closingSelectionKey()` is there: the
  // header is "ending" only while the session it shows is the one going away.
  // Which session is being closed is the confirmation sheet's to know; the
  // head reads it so it can show that session as ending.
  const closingId = useClosingId()
  const ending = !!row && closingId === row.id
  // Which panel is over the transcript. `#screen-panel` is the only one this
  // console has; `pane-detail`'s `data-panel` is what the stylesheet reads, and
  // it is deleted rather than set to a word when nothing is open, as
  // `Terminal.close` does.
  const [outputsFor, setOutputsFor] = useState<string | null>(null)
  const outputTrigger = useRef<HTMLButtonElement>(null)
  const outputIdentity = outputSessionKey(row ? { ...row, machine: readerMachine ?? undefined } : null)
  const hasOutputs = useOutputsKnown(row, outputIdentity)
  const outputsOpen = outputsFor === outputIdentity
  useEffect(() => {
    const follow = () => {
      const values = new URLSearchParams(location.hash.slice(1))
      if (row && values.get("session") === row.id && /^[0-9a-f]{64}$/.test(values.get("output") ?? "")) setOutputsFor(outputIdentity)
    }
    follow(); window.addEventListener("hashchange", follow)
    return () => window.removeEventListener("hashchange", follow)
  }, [outputIdentity, row?.id])
  const [screenOpen, setScreenOpen] = useState(false)
  const [browserOpen, setBrowserOpen] = useState(false)
  const activityScope = JSON.stringify([readerMachine ?? null, row?.id ?? null, row?.execution_generation ?? null])
  const [nativeTerminalOpen,setNativeTerminalOpen] = useState(false)
  useChannel(BROWSER_TAKEOVER, (conversation) => {
    if (conversation !== row?.sessionId) return
    setNativeTerminalOpen(false); setScreenOpen(false); setBrowserOpen(true)
  })
  const [computerOpen, setComputerOpen] = useState(false)
  useChannel(COMPUTER_TAKEOVER, (conversation) => { if (conversation === row?.sessionId) setComputerOpen(true) })

  const actionsTrigger = useRef<HTMLButtonElement>(null)
  const [toolOpen, setToolOpen] = useState(false)
  const [toolDraft, setToolDraft] = useState<ToolDraft | null>(null)
  const toolIdentity = toolTarget(row, readerMachine || "")
  useEffect(() => { setToolOpen(false); setToolDraft(null) }, [toolIdentity])
  // A different session, or none, closes the panel: it is that session's
  // terminal that was being watched (`followTerminal`).
  useEffect(() => {
    setScreenOpen(false)
    setBrowserOpen(false)
    setComputerOpen(false)
    setNativeTerminalOpen(false)
  }, [row?.id,row?.execution_generation])

  // `input/shell-panel.js`: the background command whose output has the
  // transcript's space, as the strip's row was when it was opened. A
  // different session closes it, as it closes the screen.
  const [shellOpen, setShellOpen] = useState<SessionShell | null>(null)
  useEffect(() => {
    setShellOpen(null)
  }, [row?.id])
  const openShell = (shell: SessionShell) => {
    setScreenOpen(false)
    setGitOpen(false)
    setShellOpen(shell)
  }

  // `els["pane-detail"].dataset.panel` (`input/git-panel.js`): which panel has
  // the transcript's space. There is never more than one, and the copied
  // stylesheet steps the transcript, the composer and the rest aside from this
  // one attribute.
  const [gitOpen, setGitOpen] = useState(false)
  // `GitPanel.close(restore)`: focus goes back to the `⋯` trigger, and only
  // when it is still something a person can be on.
  const closeGit = (restore: boolean) => {
    setGitOpen(false)
    if (!restore) return
    const trigger = document.getElementById("detail-actions-trigger") as HTMLButtonElement | null
    if (trigger && !trigger.disabled) trigger.focus({ preventScroll: true })
  }

  const pendingVersion = useSyncExternalStore(pendingSends.subscribe, pendingSends.getVersion)
  const terminalHandoff = useRef("")
  const nativeTerminalAvailable = nativeTerminalCommand("/help", row?.assistant, row?.backend)
  const acceptedCommand = row && nativeTerminalAvailable ? pendingSends.of(row.id).find(card =>
    card.state === "accepted" && nativeTerminalCommand(card.text, row.assistant, row.backend, card.pictures.length)) : null
  const unreadMenu = row?.state === "waiting" && !row.menu?.options?.length
  const openNativeTerminal = () => { setScreenOpen(false); setGitOpen(false); setShellOpen(null); setNativeTerminalOpen(true) }
  useEffect(() => {
    if (!row || !nativeTerminalAvailable) return
    // Receipt and screen reads are sufficient for native dialogs; many never
    // produce a transcript turn. Reopening a retained accepted card only reads.
    // A command the person sent asked for that CLI screen, so it opens at once.
    const key = acceptedCommand?.token || ""
    if (!key || terminalHandoff.current === key) return
    terminalHandoff.current = key
    openNativeTerminal()
  }, [row?.id, nativeTerminalAvailable, acceptedCommand?.token, pendingVersion])
  // A question without options is often only a read that has not landed yet
  // (`menu-handoff.ts`): it is offered to Terminal, with a notice, only after
  // it has stayed unreadable on a captured screen.
  const unreadKey = row && nativeTerminalAvailable && unreadMenu ? `${row.id}:${row.execution_generation}:${row.menu?.question || ""}` : ""
  const unreadSince = useRef<UnreadMenu | null>(null)
  unreadSince.current = unreadMenuSeen(unreadSince.current, unreadKey, Date.now())
  const [handoffOffer, setHandoffOffer] = useState("")
  useEffect(() => {
    const delay = menuHandoffDelay(unreadSince.current, row?.screen_reading, terminalHandoff.current, Date.now())
    if (delay === null) return
    const key = unreadKey
    const timer = window.setTimeout(() => {
      if (unreadSince.current?.key !== key) return
      terminalHandoff.current = key
      setHandoffOffer(key)
    }, delay)
    return () => window.clearTimeout(timer)
  }, [unreadKey, row?.screen_reading])
  useEffect(() => { if (handoffOffer && handoffOffer !== unreadKey) setHandoffOffer("") }, [unreadKey, handoffOffer])

  // The project the machine resolved for this session, once the sheet has read
  // it (`snippetProjectFor`): a session in a subdirectory of a project, or in a
  // worktree cut from one, is keyed by that project and not by its own `cwd`.
  // Until something has said, the mark is keyed by the `cwd`, which is the
  // honest answer to a question nobody has asked yet.
  const [resolvedProject, setResolvedProject] = useState("")
  useEffect(() => {
    setResolvedProject("")
  }, [row?.id])
  const lookProject = () => { if (row) setResolvedProject(snippetProjectFor(row.id)?.key ?? "") }
  useEffect(lookProject, [row?.id])
  useChannel(SNIPPET_PROJECT_KNOWN, lookProject)
  const mark = useMemo<Mark | null>(
    () => row?.machine_scope || row?.coordinator ? BRAND_MARK : markForSession(row, resolvedProject),
    [row?.icon, row?.cwd, row?.machine_scope, row?.coordinator, resolvedProject],
  )
  const markRef = useRef<HTMLCanvasElement>(null)
  const [drew, setDrew] = useState(false)
  useLayoutEffect(() => {
    setDrew(L.paintIcon(markRef.current, mark ?? undefined, 5))
  }, [mark])

  const role = headPersona(usePersonas(), row?.persona)
  // The role's Skills, from this Session's own launch snapshot (SkillUse.tsx).
  const skills = useDetailSkills(row, !!role)
  const skillToggle = !!role && !!skills.snapshot?.skills.length && !selectedAgent
  // A hold on the title's icon calls the voice copilot about this Session; a
  // tap still opens Snippets (`hold-gesture.ts`).
  const [markHeld, setMarkHeld] = useState(false)
  const markHold = useRef<HoldGesture | null>(null)
  const markRow = useRef(row)
  markRow.current = row
  if (!markHold.current) {
    markHold.current = new HoldGesture({
      call: () => {
        setMarkHeld(true)
        try { navigator.vibrate?.(15) } catch { /* refusal-ok: a phone without vibration still calls. */ }
        const r = markRow.current
        if (r) callCopilotAbout(r)
      },
      lifted: () => { const r = markRow.current; wakeCopilotCall(r) },
      released: () => setMarkHeld(false),
    }, { now: () => Date.now(), after: (ms, run) => setTimeout(run, ms), cancel: (h) => clearTimeout(h as ReturnType<typeof setTimeout>) })
  }
  const steward = !!row && !!(row.machine_scope || row.coordinator)
  const snippetsSays = steward
    ? suggestionsTitle()
    : SNIPPETS_READABLE ? T.webSnippets : row ? projectLabel(row.cwd) : ""

  // `renderTranscript`: with nothing open the pane is the home screen, and it
  // is blank rather than that while the list is still on its way — a pane that
  // says "pick a session" and then opens one on its own has changed its mind in
  // front of the reader.
  const home = !row && !listUnknown && !loadingDetail
  const loading = loadingDetail && !row && !emptyProblem

  return (
    <DetailPane
      id="pane-detail"
      data-agent-view={selectedAgent ? "on" : undefined}
      data-panel={nativeTerminalOpen ? "native-terminal" : screenOpen ? "screen" : browserOpen ? "browser" : gitOpen ? "git" : shellOpen ? "shell" : undefined}
    >
      {selectedAgent ? (
        <AgentHead
          agent={selectedAgent}
          assistant={row?.assistant}
          ordinal={(row?.agents ?? []).findIndex((agent) => agent.id === selectedAgent.id) + 1}
          onBack={() => chooseAgent(null)}
        />
      ) : <div className="detail-head" id="detail-head" data-closing={ending ? "on" : "off"}>
        <button className="back" id="back" onClick={onBack} aria-label={viewReturn ?? T.webBackLabel} disabled={ending}
          data-view-return={viewReturn && row ? "on" : undefined}>
          ‹ {viewReturn ?? T.webBack}
        </button>
        {loading && <div className="detail-loading-identity" aria-hidden="true">
          <span className="detail-loading-mark" />
          <div><span className="detail-loading-name" /><span className="detail-loading-sub" /></div>
        </div>}
        <div className="detail-identity-block" hidden={!row}>
          <button
            className="detail-mark-go"
            id="detail-snippets"
            type="button"
            aria-haspopup={steward || SNIPPETS_READABLE ? "dialog" : undefined}
            data-mark={drew && mark ? (mark.generated ? "generated" : "registry") : "none"}
            hidden={!row}
            disabled={!row || ending || (!steward && !SNIPPETS_READABLE)}
            data-plain={SNIPPETS_READABLE ? "off" : "on"}
            title={[snippetsSays, nextWord("copilotCallFromSession")].filter(Boolean).join("\n")}
            aria-label={snippetsSays || undefined}
            aria-description={nextWord("copilotCallFromSession")}
            data-held={markHeld ? "1" : undefined}
            onPointerDown={(e) => { if (e.button === 0) markHold.current?.down(e.clientX, e.clientY) }}
            onPointerMove={(e) => markHold.current?.move(e.clientX, e.clientY)}
            onPointerUp={() => markHold.current?.up()}
            onPointerCancel={() => markHold.current?.abort()}
            onPointerLeave={() => markHold.current?.abort()}
            // A hold must not open the browser's own menu for the icon.
            onContextMenu={(e) => e.preventDefault()}
            onClick={(event) => {
              // The second entrance, and the reason the sheet is asked for by an
              // event rather than called: the header owns whether this button is
              // enabled and what it is called, and only says what it does.
              event.preventDefault()
              event.stopPropagation()
              if (!markHold.current?.tap()) return
              requestSnippets()
            }}
          >
            <span className="detail-identity">
              {/* `coordinatorForSession`: shown on the registered Clawdfather's session. */}
              <span
                className="clawdfather-crown"
                id="detail-clawdfather-crown"
                role="img"
                aria-label={catalogWord("inline", "5d559e858210")}
                hidden={!sessionCoordinatorBound(row) && !(row?.machine_scope && projectedCoordinatorBound)}
              />
              <canvas id="detail-mark" ref={markRef} width={0} height={0} />
            </span>
          </button>
          <button
            className="detail-session"
            id="detail-info"
            type="button"
            aria-haspopup="dialog"
            disabled={!row || ending}
            onClick={requestInfo}
            title={T.webSessionInfo}
            aria-label={T.webSessionInfo}
            aria-describedby={role ? "detail-persona-words" : undefined}
          >
            <span className="who detail-who">
              <span className="name" id="detail-name" style={mark ? { color: L.accentTint(mark.accent) } : undefined}>
                {row ? detailSessionName(row) : ""}
              </span>
              <span className="sub" id="detail-sub">
                {role ? <DetailPersona head={role} bot={!skillToggle} /> : null}
                <WorkflowProfileHeader row={row} machine={readerMachine} />
                {detailSub(row, projectedCoordinatorBound)}
              </span>
              {row && <ChildCloseNotice at={L.taskOfChild(row.id)?.lingerCloseAt} botWork={!!row.bot_dispatch} />}
            </span>
          </button>
        </div>
        <div className="tools">
          <Tools
            options={[
              ...(row && role && skillToggle ? [{ id: "skills", preview: <PersonaBot persona={role.persona} cellPx={2} />, control: <SkillBotToggle persona={role.persona} name={role.name} skills={skills} /> }] : []),
              ...(row && hasOutputs ? [{ id: "outputs", preview: <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.6" aria-hidden="true"><path d="M3 7h7l2-3h8v16H3z"/><path d="M3 9h17"/></svg>, control: <button ref={outputTrigger} type="button" className="output-entry" aria-expanded={outputsOpen}
                aria-label={nextWord("outputsTitle")} title={nextWord("outputsTitle")} disabled={ending}
                onClick={() => setOutputsFor(outputsOpen ? null : outputIdentity)}>
                <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.6" aria-hidden="true"><path d="M3 7h7l2-3h8v16H3z"/><path d="M3 9h17"/></svg>
                <span>{nextWord("outputsTitle")}</span>
              </button> }] : []),
            ]}
            row={row}
            project={resolvedProject}
            ending={ending}
            onDid={onDid}
            triggerRef={actionsTrigger}
            onNativeTerminal={openNativeTerminal}
            onScreen={() => {setNativeTerminalOpen(false);setBrowserOpen(false);setScreenOpen(true)}}
            onBrowser={() => {setNativeTerminalOpen(false);setScreenOpen(false);setGitOpen(false);setShellOpen(null);setBrowserOpen(true)}}
            onComputer={() => setComputerOpen(true)}
            onOpenGit={() => setGitOpen(true)}
            onSuggestions={requestSnippets}
            onTools={() => setToolOpen(true)}
          />
        </div>
      </div>}
      {skillToggle && <SkillStrip skills={skills} role={role?.name ?? ""} />}

      <div className="session-output-layout" data-open={outputsOpen ? "true" : undefined}>
      <div className="session-conversation">
      <NativeTerminalPanel row={row} open={nativeTerminalOpen} onClose={()=>setNativeTerminalOpen(false)} />
      {handoffOffer && handoffOffer === unreadKey && !nativeTerminalOpen &&
        <MenuHandoffNotice onSwitch={() => { setHandoffOffer(""); openNativeTerminal() }} onStay={() => setHandoffOffer("")} />}
      <ScreenPanel
        row={row}
        open={screenOpen}
        active={active}
        scanSources={scanSources}
        onClose={(restore) => {
          setScreenOpen(false)
          if (restore && !actionsTrigger.current?.disabled) {
            actionsTrigger.current?.focus({ preventScroll: true })
          }
        }}
      />

      <BrowserPanel
        key={activityScope}
        activityScope={activityScope}
        row={row}
        open={browserOpen}
        onClose={(restore) => {
          setBrowserOpen(false)
          if (restore && !actionsTrigger.current?.disabled) {
            actionsTrigger.current?.focus({ preventScroll: true })
          }
        }}
      />
      <ComputerPanel open={computerOpen} onClose={() => setComputerOpen(false)} />
      <GitPanel row={row} open={gitOpen} onClose={closeGit} />
      <ShellPanel
        row={row}
        shell={shellOpen}
        onClose={(restore) => {
          setShellOpen(null)
          if (restore) document.getElementById("bg-strip-line")?.focus({ preventScroll: true })
        }}
      />
      {/* A sent reply went to the Root conversation; show it there. */}
      {selectedAgent ? <button className="agent-close-bar" type="button" onClick={() => chooseAgent(null)}>
        <span aria-hidden="true">×</span> {T.webClose}
      </button> : <Todos row={row} onReplySent={() => setAgentId(null)} onCompose={(text) => {
        const target = interventionTarget(row)
        if (!target) return
        setAgentId(null)
        setSuggestedDraft({ target, text, id: ++suggestedDraftSerial.current })
      }} />}

      <div className={home ? "scroller tx-scroll home" : "scroller tx-scroll"} id="tx-scroll">
        <div className={home ? "tx home" : "tx"} id="tx">
          {row ? <Transcript id={row.id} row={row} activityScope={activityScope} agentId={selectedAgent?.id} onAgent={chooseAgent}
            onOpenTerminal={terminalPanelAvailable(row.assistant, row.backend) ? openNativeTerminal : undefined}
            messageSenders={messageSenders} onOpenMessageSender={onOpenMessageSender}
            messageSenderNeedsGeneration={messageSenderNeedsGeneration} /> :
            emptyProblem ? <div className="cloud-detail-problem" role="status">
              <p>{emptyProblem.text}</p>
              {emptyProblem.action && <button type="button" className="cloud-detail-act"
                onClick={emptyProblem.action.run}>{emptyProblem.action.label}</button>}
            </div> : loadingDetail ? <div className="detail-loading" role="status" aria-live="polite">
                <span className="detail-loading-label">{nextWord("cloudAllLoadingDetail")}</span>
                <div className="detail-loading-conversation" aria-hidden="true">
                  <div className="detail-loading-message detail-loading-user"><span /><span /></div>
                  <div className="detail-loading-message"><i /><span /><span /><span /></div>
                </div>
              </div>
              : home ? <HomeHero sessionCount={sessionCount} /> : null}
        </div>
      </div>

      {/* The session's background work, where Claude Code puts it: the one
          line above the composer. Kept while an agent's transcript is open, so
          the way to the next one is where the last one was. */}
      {row ? <BackgroundStrip
        key={JSON.stringify([activityScope, row.sessionId])}
        row={row} selected={agentId} onAgent={chooseAgent} onShell={openShell}
        canAsk={!ending && (row.assistant !== "antigravity" || owned || assistantStateCurrent(row)) &&
          assistantComposeAdmits(row.assistant, assistantFacts, row.state, !!row.menu, owned)}
        machineQueues={assistantQueues}
        onAsked={() => setAgentId(null)}
        onSent={onSent}
      /> : null}
      {/* With no Session open there is nobody to write to: the home screen's
          own button is the way on, not a field that cannot send. While the
          list is still on its way the pane is blank, the composer included,
          so the home screen does not arrive by taking a field away. */}
      {loading ? <div className="composer detail-loading-composer" aria-hidden="true"><div><span /><i /></div></div> : selectedAgent || home || (!row && listUnknown) ? null : <Composer key={composerDraftKey(row)} active={active} assistantReadiness={readiness.kind} assistantFacts={assistantFacts} assistantQueues={assistantQueues} row={row} onDid={onDid} onSent={onSent} onNativeTerminal={openNativeTerminal} onScreen={() => setScreenOpen(true)} suggestedDraft={suggestedDraft} toolDraft={toolDraft} toolIdentity={toolIdentity} />}
      {/* The loaded page keeps a status line under the composer, and on a phone that line holds
          the home-indicator inset. Reserve the same row while loading so the composer does not
          sit on the bottom edge and then jump up when the Session arrives. */}
      {loading ? <div className="status-line detail-loading-status" aria-hidden="true" /> :
        selectedAgent || !row ? null : <StatusLine row={row} onOpenGit={() => setGitOpen(true)} />}
      </div>
      <OutputFiles row={row} machine={readerMachine} open={outputsOpen} trigger={outputTrigger} onClose={() => setOutputsFor(null)} />
      </div>
      {/* `input/user-messages.js` puts its overlay on the body at import; this
          one is drawn into the body from here, because the `⋯` row that opens
          it is this component's. */}
      {row && toolOpen && <ToolLibrary key={toolIdentity} row={row} machine={readerMachine} onClose={() => {setToolOpen(false); actionsTrigger.current?.focus({preventScroll:true})}} onPrepared={(prepared, identity) => {
        setAgentId(null); setToolDraft({text:prepared.task, attachment:{id:crypto.randomUUID(),target:identity,title:localized(prepared.project.name, currentCatalogTag()) || prepared.project.repo, prompt:prepared.prompt,revision:prepared.project.source_commit,mode:prepared.mode}});setToolOpen(false)
      }} />}
      <UserMessages row={row} />
      <Snippets row={row} steward={steward} machine={readerMachine} />
    </DetailPane>
  )
}

function AgentHead({
  agent,
  assistant,
  ordinal,
  onBack,
}: {
  agent: SessionAgent
  assistant?: string
  ordinal: number
  onBack: () => void
}) {
  const T = L.strings
  const seconds = Math.max(0, Math.round(agent.seconds ?? 0))
  const clock = seconds ? (seconds < 60 ? `${seconds}s` : `${Math.floor(seconds / 60)}m ${seconds % 60}s`) : ""
  const state = agentStateWord(agent, assistant)
  const facts = [agentModelName(agent.model), agent.type, state, clock, agent.tokens ? `↓ ${L.agentTokens(agent.tokens)}` : "",
    agent.tools ? L.fillString(T.agentTools, { n: agent.tools }) : ""]
    .filter(Boolean).join(" · ")
  return (
    <div className="agent-head">
      <button className="back" type="button" onClick={onBack}>‹ {T.agentBack}</button>
      {/* Two lines, as `detail.css` draws them: inline spans ran the name and
          the facts together ("…session UIExplore · …"). */}
      <div className="who">
        <div className="name">{agentName(agent, assistant, ordinal)}</div>
        <div className="sub" title={agent.model}>{facts}</div>
      </div>
    </div>
  )
}

/**
 * The home screen `renderTranscript` writes into `#tx` when no session is open.
 * It says the one next step: add a Project when the machine has none, start
 * the first Session when it has Projects but no Session, otherwise pick or
 * start one. While the Project list is unread it offers starting, which the
 * start sheet itself explains.
 */
export function HomeHero({ sessionCount }: { sessionCount?: number }) {
  useFirstRun()
  useEffect(() => { Start.checkPlaces() }, [])
  const presence = placePresence()
  const noProject = presence === "none"
  const first = presence === "some" && sessionCount === 0
  const title = noProject ? nextWord("firstRunNoProjectTitle") : first ? nextWord("firstRunFirstSessionTitle") : nextWord("firstRunStartSession")
  const body = noProject ? nextWord("firstRunNoProjectBody") : first ? nextWord("firstRunFirstSessionBody") : nextWord("firstRunNoneOpenBody")
  return (
    <section className="home-hero" aria-labelledby="home-hero-title">
      <div className="copy">
        <span className="rule" aria-hidden="true"></span>
        <h1 id="home-hero-title">{title}</h1>
        <p>{body}</p>
        <div className="home-hero-actions">
          {noProject
            ? <button className="chip home-hero-primary" type="button" onClick={() => void Start.addProject()}>
                + {nextWord("firstRunAddProject")}
              </button>
            : <>
                <button className="chip home-hero-primary" type="button" onClick={() => Start.open()}>
                  + {nextWord("firstRunStartSession")}
                </button>
                {presence === "some" && <button className="chip" type="button" onClick={() => void Start.addProject()}>
                  {nextWord("firstRunAddProject")}
                </button>}
              </>}
        </div>
      </div>
    </section>
  )
}

/**
 * The role this session was launched as (docs/personas.md): its bot alone, at
 * two pixels a cell, at the head of the line under the session's name. Its
 * name and summary are the bot's title and the session button's description,
 * so a screen reader hears them after "session info". The caller draws nothing
 * for a row with no persona or one the catalog does not name; on Cloud the
 * catalog is empty unless the machine offers `personas`, so nothing there
 * either.
 */
function DetailPersona({ head, bot = true }: { head: HeadPersona; bot?: boolean }) {
  // With Skills, the bot is drawn once, as the Skill strip's toggle beside this button.
  return (
    <span className="detail-persona" id="detail-persona" title={head.title} data-bot={bot ? undefined : "toggle"}>
      {bot && <PersonaBot persona={head.persona} cellPx={2} className="detail-persona-bot" />}
      <span className="detail-persona-words" id="detail-persona-words">
        {head.title}
      </span>
    </span>
  )
}

/**
 * The line under the name, as `renderDetailHead` builds it: path, tty, a word
 * for the three states a reader should not mistake for idle, and then the task
 * that opened this session — its title, its word, tokens and cost — from
 * `taskOfChild` (`view/derive.js`). Every known task, not only the ones still
 * shaping the list: "what was this for" has an answer long after the row went
 * back to normal. No pane id.
 */
function detailSub(row: SessionRow | null, projectedCoordinatorBound = false): string {
  if (!row) return ""
  const T = L.strings
  const sub: string[] = [L.path(row.cwd)]
  if (row.backend === "claude_remote") sub.push(nextWord("claudeRemoteShort"))
  if (row.machine_scope && !sessionCoordinatorBound(row) && !projectedCoordinatorBound) sub.push(nextWord("machineSessionPendingShort"))
  if (row.tty) sub.push(row.tty)
  if (row.provider_block === "model_capacity") sub.push(nextWord("sessionModelCapacity"))
  else if (row.state === "waiting") sub.push(T.sessionWaiting)
  else if (row.state === "working") sub.push(T.webStateWorking)
  else if (conversationNotStarted(row)) sub.push(nextWord(/^(tty|pts\/)/.test(row.id) ? "processOnlyShort" : "sessionNotStartedShort"))
  else if (row.state === "unknown") sub.push(nextWord("sessionStateUnrecognizedDetail"))
  const task = L.taskOfChild(row.id)
  if (task) {
    if (task.title) sub.push(task.title)
    sub.push(L.taskWord(task))
    const used = task.usage
    if (used?.total) sub.push("↓ " + L.agentTokens(used.total))
    // Only when there is a figure. Codex is billed by the plan rather than the
    // token, so there is no cost, and a "$0.0000" beside real work would read as
    // a measurement.
    if (typeof used?.costUsd === "number") sub.push("$" + used.costUsd.toFixed(4))
  }
  return sub.join("  ·  ")
}

/**
 * The detail pane's controls, as the original has them.
 *
 * One chip and the `⋯` menu, and no more. The original had no way to stop a
 * turn from here; this one has it as the menu's first row, because the person
 * asked for Esc from the phone, where there is no Esc key.
 *
 * The menu is `index.html`'s two levels plus the two rows `user-messages.js` and
 * `snippets.js` insert before Git, switched the way `SessionActions.level` does
 * it. Rows whose destination this console does not have are disabled rather than
 * dropped: a menu that is missing rows is a menu somebody will assume they
 * imagined, and a disabled row says which part is not here.
 *
 * - Stop current work types one Escape (`POST /interrupt`). It crosses no
 *   confirmation sheet: its whole effect is the one both assistants give Esc,
 *   and a stop that waits behind a sheet arrives after the thing it was for.
 * - Show on Mac and Live screen are routes this daemon now owns: the chip and
 *   the row both POST `/focus`, and Live screen opens `#screen-panel`.
 * - Documents opens the Documents page on this session (`pages/documents.tsx`),
 *   and My messages opens its sheet (`session/UserMessages.tsx`), both through
 *   an event, as `main.js` opens them from its own listener on these two rows.
 * - Session info opens the info sheet.
 * - Snippets: hidden and disabled, which is the original's own shape for a
 *   transport with no snippets route (`syncRow` in `input/snippets.js`).
 * - More commands keeps the less frequent reads together. Git changes opens
 *   the panel over the transcript; archive uses the list swipe's confirmation.
 * - Close session opens the confirmation sheet, as the original does; a
 *   refusal is reported by the toast there, not by this menu.
 */
function Tools({
  options,
  row,
  project,
  ending,
  onDid,
  triggerRef,
  onScreen,
  onBrowser,
  onComputer,
  onNativeTerminal,
  onOpenGit,
  onSuggestions,
  onTools,
}: {
  options: HeaderOption[]
  row: SessionRow | null
  project: string
  ending: boolean
  onDid: () => void
  triggerRef: RefObject<HTMLButtonElement | null>
  onScreen: () => void
  onBrowser: () => void
  onComputer: () => void
  onNativeTerminal: () => void
  onOpenGit: () => void
  onSuggestions: () => void
  onTools: () => void
}) {
  const T = L.strings
  const steward = !!row && !!(row.machine_scope || row.coordinator)
  const actions = richSessionSwipeActions(row)
  const menuVisibility = sessionActionVisibility(row)
  const browserTab = useBrowserTab(row, !row || ending)
  const [open, setOpen] = useState(false)
  const [more, setMore] = useState(false)
  const [openingTerminal, setOpeningTerminal] = useState(false)
  // `level()` first runs when the menu first opens; until then the main level
  // carries no aria-hidden, as the static markup has none.
  const [leveled, setLeveled] = useState(false)

  const mainRef = useRef<HTMLDivElement>(null)
  const moreRef = useRef<HTMLDivElement>(null)
  const moreTriggerRef = useRef<HTMLButtonElement>(null)
  // Focus moves after the level has re-rendered, since `inert` has to be gone first.
  const focusNext = useRef<"first" | "more" | "trigger" | null>(null)
  // The session open now, for an answer that arrives later: `row` inside a
  // closure is the row that was open when it was made, so comparing the two
  // asked nothing (review F13) and a toast for one session landed on another.
  const openNow = useRef<SessionRow | null>(row)
  openNow.current = row

  const items = () => {
    const level = more ? moreRef.current : mainRef.current
    return level ? [...level.querySelectorAll<HTMLButtonElement>("button:not(:disabled):not([hidden])")] : []
  }

  useEffect(() => {
    const want = focusNext.current
    if (!want) return
    focusNext.current = null
    const target =
      want === "first" ? items()[0] : want === "more" ? moreTriggerRef.current : triggerRef.current
    target?.focus({ preventScroll: true })
  })

  const openMenu = () => {
    if (!row) return
    setMore(false)
    setLeveled(true)
    setOpen(true)
  }
  const closeMenu = (restore: boolean) => {
    if (!open) return
    if (mainRef.current?.contains(document.activeElement) || moreRef.current?.contains(document.activeElement)) {
      triggerRef.current?.focus({ preventScroll: true })
    }
    setOpen(false)
    // Preserve the current level while its closing picture is retained by CSS.
    if (restore) focusNext.current = "trigger"
  }

  // A different session, or none, is a different menu.
  useEffect(() => {
    setOpen(false)
    setMore(false)
  }, [row?.id])

  // A press anywhere else closes it, and Escape closes it from the first level;
  // from More commands Escape goes back one level instead (see `onMenuKey`).
  useEffect(() => {
    if (!open) return
    const onPointer = (ev: PointerEvent) => {
      if (ev.target instanceof Element && ev.target.closest(".detail-actions")) return
      closeMenu(false)
    }
    const onKey = (ev: KeyboardEvent) => {
      if (ev.key !== "Escape" || more) return
      ev.preventDefault()
      ev.stopPropagation()
      closeMenu(true)
    }
    document.addEventListener("pointerdown", onPointer)
    document.addEventListener("keydown", onKey, true)
    return () => {
      document.removeEventListener("pointerdown", onPointer)
      document.removeEventListener("keydown", onKey, true)
    }
  })

  /**
   * `SessionActions.focusMac` and the `#tx-focus` listener, which are the same
   * call from two places.
   *
   * The toast is what the original says on success, and it says exactly what
   * happened: the Mac was *asked* to bring that terminal forward. Whether a
   * window is now in front of somebody is the emulator's answer and this end
   * never sees it — under `tmux -CC` iTerm2 is asked after the route has
   * already replied, and Ghostty, Terminal.app and the rest are selected inside
   * tmux and raise nothing.
   */
  const focusMac = () => {
    if (!row) return
    const mine = row.id
    // Across Clawdline Cloud the answer is a relay round trip away. Past the
    // start sheet's 150 ms the toast says the ask is on its way, in the words
    // a message on its way uses, and the answer replaces it.
    const onItsWay = setTimeout(() => {
      if (openNow.current?.id === mine) toast(T.webSending)
    }, 150)
    askFocus(mine).then(
      () => {
        clearTimeout(onItsWay)
        if (openNow.current?.id === mine) toast(T.webShowOnMacAsked)
      },
      (e) => {
        clearTimeout(onItsWay)
        if (openNow.current?.id === mine) toastFailure(e, T.webRequestFailed)
      },
    )
  }

  /** The stop row: the answer, or the refusal, as a toast on the session it was for. */
  const stop = () => {
    if (!row) return
    const mine = row.id
    askInterrupt(mine).then(
      () => {
        if (openNow.current?.id === mine) toast(nextWord(row.backend === "claude_remote" ? "claudeRemoteStopSent" : "sessionStopSent"))
      },
      (e) => {
        if (openNow.current?.id === mine) toastFailure(e, T.webRequestFailed)
      },
    )
  }

  const startProjectTerminal = async () => {
    if (!row || openingTerminal) return
    const mine = row.id
    setOpeningTerminal(true)
    try {
      const places = (await readProjectPlaces()).places
      const cwd = row.cwd ?? ""
      const resolved = project && places.find((place) => place.id === project || place.path === project)
      const candidates = places.filter((place) => !!cwd && !!place.path &&
        (cwd === place.path || cwd.startsWith(place.path.replace(/\/$/, "") + "/")))
      const chosen = resolved || candidates.sort((a, b) => b.path.length - a.path.length)[0]
      if (!chosen) throw new Error(nextWord("terminalProjectUnknown"))
      if (hostedConsole()) {
        openNewTerminal(chosen.id)
      } else {
        const size = firstSize()
        const made = await openTerminal(chosen.id, size.cols, size.rows)
        openTerminalPage(chosen.id, made.id)
      }
    } catch (error) {
      if (openNow.current?.id === mine) {
        if (error instanceof TerminalRequestError) toastFailure(error, terminalRefusalWords(error.code))
        else toast(nextWord("terminalOpenFailed", { why: error instanceof Error ? error.message : String(error) }), true)
      }
    } finally {
      setOpeningTerminal(false)
    }
  }

  const onTriggerKey = (ev: ReactKeyboardEvent) => {
    if (ev.key !== "ArrowDown") return
    ev.preventDefault()
    ev.stopPropagation()
    openMenu()
    focusNext.current = "first"
  }

  const onMenuKey = (ev: ReactKeyboardEvent) => {
    if ((ev.key === "ArrowLeft" || ev.key === "Escape") && more) {
      ev.preventDefault()
      ev.stopPropagation()
      setMore(false)
      focusNext.current = "more"
      return
    }
    if (!["ArrowDown", "ArrowUp", "Home", "End"].includes(ev.key)) return
    ev.preventDefault()
    ev.stopPropagation()
    const list = items()
    if (!list.length) return
    const at = list.indexOf(document.activeElement as HTMLButtonElement)
    const next =
      ev.key === "Home"
        ? 0
        : ev.key === "End"
          ? list.length - 1
          : ev.key === "ArrowDown"
            ? (at + 1 + list.length) % list.length
            : (at - 1 + list.length) % list.length
    list[next].focus({ preventScroll: true })
  }

  return (
    <>
      <HeaderOptions key={outputSessionKey(row)} options={[
        ...options,
        ...(browserTab ? [{ id: "browser", preview: <><i />{nextWord("browserChip")}</>, control: <BrowserChip onOpen={onBrowser} /> }] : []),
        ...(atMac() && menuVisibility.focus ? [{ id: "focus", preview: <svg viewBox="0 0 14 14" aria-hidden="true">
          <rect x="1.3" y="2.2" width="11.4" height="7.8" rx="1.3" fill="none" stroke="currentColor" strokeWidth="1.3" />
          <path d="M5 12.2h4M7 10v2.2" fill="none" stroke="currentColor" strokeWidth="1.3" strokeLinecap="round" />
        </svg>, control:
      <button
        className="chip"
        id="tx-focus"
        type="button"
        disabled={!row || ending}
        title={T.webShowOnMacTip}
        onClick={focusMac}
      >
        <svg className="ico" viewBox="0 0 14 14" aria-hidden="true" focusable="false">
          <rect x="1.3" y="2.2" width="11.4" height="7.8" rx="1.3" fill="none" stroke="currentColor" strokeWidth="1.3" />
          <path d="M5 12.2h4M7 10v2.2" fill="none" stroke="currentColor" strokeWidth="1.3" strokeLinecap="round" />
        </svg>
        <span id="tx-focus-label">{T.webShowOnMac}</span>
      </button>
        }] : []),
      ]} />
      <div className="detail-actions">
        <button
          className="detail-more"
          id="detail-actions-trigger"
          type="button"
          ref={triggerRef}
          aria-haspopup="menu"
          aria-expanded={open}
          disabled={!row || ending}
          title={T.webSessionActions}
          aria-label={T.webSessionActions}
          onClick={() => (open ? closeMenu(false) : openMenu())}
          onKeyDown={onTriggerKey}
        >
          <svg viewBox="0 0 18 14" aria-hidden="true" focusable="false">
            <circle cx="3" cy="7" r="1.5" />
            <circle cx="9" cy="7" r="1.5" />
            <circle cx="15" cy="7" r="1.5" />
          </svg>
        </button>
        <div
          className="session-actions"
          data-motion-id="AN-001"
          id="session-actions"
          role="menu"
          hidden={!open}
          inert={!open}
          aria-label={T.webSessionActions}
          onKeyDown={onMenuKey}
        >
          <div className="session-action-stage" data-motion-id="AN-002">
            <div
              className="session-action-level"
              id="session-actions-main"
              ref={mainRef}
              data-place={more ? "left" : "current"}
              aria-hidden={leveled ? more : undefined}
              inert={more}
            >
              <button
                id="session-interrupt"
                hidden={!menuVisibility.interrupt}
                type="button"
                role="menuitem"
                disabled={!row || ending}
                onClick={() => {
                  closeMenu(false)
                  stop()
                }}
              >
                {nextWord(row?.backend === "claude_remote" ? "claudeRemoteStop" : "sessionStop")}
              </button>
              <button type="button" role="menuitem" id="session-tool-library" disabled={!row || ending} onClick={() => {closeMenu(false); onTools()}}>{nextWord("toolLibraryTitle")}</button>
              {/* Placed inside the press, which iOS needs before it lets the call's audio start. */}
              <button type="button" role="menuitem" id="session-voice-copilot" disabled={!row || ending} onClick={() => {closeMenu(false); if (row) callCopilotAbout(row)}}>{nextWord("sessionVoiceCopilot")}</button>
              <button
                id="session-screen"
                hidden={!menuVisibility.screen}
                type="button"
                role="menuitem"
                onClick={() => {
                  if (!row) return
                  closeMenu(false)
                  onScreen()
                }}
              >
                {T.webSessionScreen}
              </button>
              <button
                id="session-more"
                type="button"
                role="menuitem"
                ref={moreTriggerRef}
                aria-haspopup="menu"
                disabled={!row || ending}
                onClick={() => {
                  setMore(true)
                  focusNext.current = "first"
                }}
              >{catalogWord("session", "moreCommands")} <span className="next" aria-hidden="true">›</span>
              </button>
              <button
                className="end"
                id="session-end"
                type="button"
                role="menuitem"
                disabled={!row || ending || !actions.close}
                onClick={() => {
                  if (!row) return
                  closeMenu(false)
                  requestConfirm({ kind: "end", id: row.id, opener: triggerRef.current })
                }}
              >
                {T.webEndSession}
              </button>
            </div>
            <div
              className="session-action-level"
              id="session-actions-more"
              ref={moreRef}
              data-place={more ? "current" : "right"}
              aria-hidden={!more}
              inert={!more}
            >
              <button
                className="level-back"
                id="session-actions-back"
                type="button"
                role="menuitem"
                onClick={() => {
                  setMore(false)
                  focusNext.current = "more"
                }}
              >
                ‹ {T.webSessionActions}
              </button>
              <button
                id="session-focus"
                hidden={!menuVisibility.focus}
                type="button"
                role="menuitem"
                disabled={!row || ending}
                onClick={() => {
                  closeMenu(false)
                  focusMac()
                }}
              >
                {T.webShowOnMac}
              </button>
              <button
                id="session-info"
                type="button"
                role="menuitem"
                disabled={!row || ending}
                onClick={() => {
                  closeMenu(false)
                  requestInfo()
                }}
              >
                {T.webSessionInfo}
              </button>
              {/* The original writes no `disabled` on this row and neither does
                  this: reading a screen needs no send capability, and the menu
                  it sits in cannot be opened without a session. */}
              <button type="button" role="menuitem" id="session-native-terminal"
                hidden={!terminalPanelAvailable(row?.assistant,row?.backend)} disabled={!row||ending}
                onClick={()=>{closeMenu(false);onNativeTerminal()}}>
                {catalogWord("nativeTerminal","title")}
              </button>
              <button
                id="session-browser"
                hidden={!row?.sessionId}
                type="button"
                role="menuitem"
                onClick={() => {
                  if (!row) return
                  closeMenu(false)
                  onBrowser()
                }}
              >
                {nextWord("browserPanelMenu")}
              </button>
              <button id="session-computer" hidden={!row?.sessionId} type="button" role="menuitem"
                onClick={() => { closeMenu(false); onComputer() }}>
                {cw("openPanel")}
              </button>
              <button
                id="session-open-terminal"
                type="button"
                role="menuitem"
                disabled={!row || ending || openingTerminal}
                onClick={() => {
                  closeMenu(false)
                  void startProjectTerminal()
                }}
              >{nextWord("terminalStartTerminalTab")}</button>
              <button
                id="session-documents"
                type="button"
                role="menuitem"
                disabled={!row || ending}
                onClick={() => {
                  if (!row) return
                  closeMenu(false)
                  requestDocuments(row.id)
                }}
              >
                {documentsMenuWord()}
              </button>
              <button
                id="session-user-messages"
                type="button"
                role="menuitem"
                disabled={!row || ending}
                onClick={() => {
                  if (!row) return
                  closeMenu(false)
                  requestUserMessages()
                }}
              >
                {userMessagesTitle()}
              </button>
              {/* `disabled` as well as `hidden` where there is no route, because
                  `SessionActions.items()` collects `button:not(:disabled)` for the
                  keyboard: a row that is only hidden is still a stop on the way
                  down the menu with the arrow keys. */}
              <button
                id="session-snippets"
                type="button"
                role="menuitem"
                hidden={!steward && !SNIPPETS_READABLE}
                disabled={(!steward && !SNIPPETS_READABLE) || !row || ending}
                onClick={() => {
                  if (!row) return
                  closeMenu(false)
                  if (steward) onSuggestions()
                  else requestSnippets()
                }}
              >
                {steward ? suggestionsTitle() : T.webSnippets}
              </button>
              {/* A read: nothing is sent, so there is no confirmation to cross. */}
              <button
                id="session-git"
                type="button"
                role="menuitem"
                disabled={!row || ending}
                onClick={() => {
                  closeMenu(false)
                  onOpenGit()
                }}
              >
                {T.webSessionGit}
              </button>
              <button
                id="session-archive"
                type="button"
                role="menuitem"
                disabled={!row || ending || !actions.archive}
                onClick={() => {
                  if (!row) return
                  closeMenu(false)
                  requestConfirm({ kind: "archive", id: row.id, opener: triggerRef.current })
                }}
              >{catalogWord("session", "archiveCommand")}
              </button>
            </div>
          </div>
        </div>
      </div>
    </>
  )
}

/** The original `atMac`, from `core/env.js`. */
const atMac = L.atMac

/** The page's language as the original modules read it. */
function pageLanguage(): string {
  return document.documentElement.lang || navigator.language || "en"
}

/**
 * Stand-in for `words(language).menu` in `view/documents.js`, which is not
 * copied: its `words()` is not exported, so taking the word would mean taking
 * the whole documents page. The word is that module's own table, not the
 * catalog.
 */
function documentsMenuWord(): string {
  return catalogWord("literal", "6a2079c8124f")
}

/** `copyForUserMessages(lang).title`, from the copied `view/user-messages-data.js`. */
function userMessagesTitle(): string {
  return L.userMessagesCopy(document.documentElement.lang || "").title
}

type Mark = Icon & { generated?: boolean }

/** The original `markForSession` and `projectLabel`, from `view/project-mark.js`. */
function markForSession(session: SessionRow | null, projectKey = ""): Mark | null {
  return L.markForSession(session, projectKey)
}
const projectLabel = L.projectLabel
