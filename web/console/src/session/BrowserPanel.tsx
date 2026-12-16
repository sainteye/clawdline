import type { SessionRow } from "@clawdline/contract"
import { type FormEvent, useCallback, useEffect, useMemo, useRef, useState } from "react"
import { identityOf, useRead } from "../reads/hooks.js"
import { apiClient, captureApiTarget } from "../api-client.js"
import { toast } from "../overlays/toast.js"
import * as L from "./fleet-bridge.js"
import { nextWord } from "../next-strings.js"
import { ChoiceMenu } from "../ui-language/ChoiceMenu.js"
import { browserCall as defaultCall, type BrowserCall, type BrowserPanelTarget } from "./browser-call.js"
import { createBrowserHandback } from "./browser-handback.js"
import { openBrowserSetup } from "./BrowserSetup.js"
import { BrowserViewport } from "./BrowserViewport.js"
import { browserEditingWord } from "./browser-editing-words.js"
import { BrowserComposer, type BrowserKeyboardHandle, type PageField } from "./BrowserComposer.js"
import type { InputReceipt } from "./browser-keyboard.js"
import { webAddress } from "./browser-address.js"
import { extensionCurrent } from "./browser-extension.js"
import { catalogFormat, catalogWord } from "../catalog.js"
import { visibleInterval } from "./screen-runtime.ts"
import { useBrowserActivityFeed } from "./BrowserActivity.js"
import "./browser-panel.css"
import { ControlIcon } from "../ui/ControlIcon.js"

/**
 * The Session's Chrome tab, in the transcript's space (docs/browser.md).
 *
 * **It shows screenshots, and says so.** Chrome stops streaming a tab that is
 * covered, minimized or behind another tab, which is how the agent's window
 * usually is while the person watches from elsewhere
 * (docs/experiments/chrome-extension-probe-2026-11-12.md), so the panel asks
 * for a screenshot about once a second while it is open and the page visible.
 * Nothing is asked for while it is closed.
 *
 * **Input needs a takeover.** Clicking the picture, typing and the keys work
 * only after Take over, which the daemon records and which stops the agent's
 * commands to that tab until they hand it back or return to the Session
 * conversation. What the person types is not recorded.
 *
 * Through Clawdline Cloud the same four routes are carried as the
 * chrome-tab-* words (internal/domain/cloudvocab/vocabulary.json), end to end
 * encrypted like every other word, so the phone sees and acts on the tab too.
 */

type TabInfo = { browser_mode?: string; tab: number; conversation: string; person: boolean; current: boolean }
type Status = { owner?: string; mode?: string; enabled: boolean; person_open?: string; person_navigate?: boolean; status: { connected: boolean; stopped: boolean; state_error?: boolean; open_tabs?: number; open_tab_limit?: number; open_tab_available?: boolean; tabs: TabInfo[]; muted?: string[]; host?: { version?: string; editing?: string } } }
type Activity = { at: number; op: string; site?: string; url?: string; target?: string; text_length?: number; password?: boolean; ok: boolean; thumb: string }

const OP_WORD: Record<string, Parameters<typeof nextWord>[0]> = {
  open: "browserOpOpen", read: "browserOpRead", click: "browserOpClick", type: "browserOpType", key: "browserOpKey",
  scroll: "browserOpScroll", screenshot: "browserOpScreenshot", takeover: "browserOpTakeover", handback: "browserOpHandback", release: "browserOpRelease",
  viewport: "browserOpViewport",
  close: "browserOpClose",
}
type Shot = { data: string; width: number; height: number; url: string; title: string; layout?: "mobile" | "desktop"; editables?: { x: number; y: number; width: number; height: number; kind: string }[] }

const SHOT_MS = 1000

/** A phone-sized console: the tabs the person opens there start in the phone layout. */
function phoneScreen(): boolean {
  return typeof window !== "undefined" && window.matchMedia?.("(max-width: 700px)").matches === true
}

const STATUS_MS = 3000

/** A refusal in the console's own words, with its code kept (refusals/scan.ts). */
function said(error: unknown, lead: "browserPanelReadFailed" | "browserPanelActFailed"): string {
  return nextWord(lead, { reason: L.failureSentence(error, { fallback: (error as Error)?.message || "" }) })
}

/** An address as a browser's bar shows it: the host first, the rest dimmed. */
function address(raw: string | undefined): { host: string; rest: string; secure: boolean } {
  if (!raw) return { host: "", rest: "", secure: false }
  try {
    const u = new URL(raw)
    const rest = (u.pathname === "/" ? "" : u.pathname) + u.search
    return { host: u.host, rest: decodeURIComponent(rest), secure: u.protocol === "https:" }
  } catch {
    return { host: raw, rest: "", secure: false }
  }
}

function assistantName(row: SessionRow | null): string {
  switch (row?.assistant) {
    case "codex": return "Codex"
    case "claude": return "Claude"
    case "antigravity": return "Gemini"
    case "grok": return "Grok"
  }
  return "Agent"
}

export function BrowserPanel({ row = null, target: destination, open, onClose, activityScope }: { row?: SessionRow | null; target?: BrowserPanelTarget; open: boolean; activityScope?: string; onClose: (restore: boolean) => void }) {
  const target=destination?.kind==="bot"?destination:undefined
  row=destination?.kind==="session"?destination.row:row
  const relay = target ? target.remote : apiClient.isCloud()
  const conversation = target?.conversation ?? row?.sessionId ?? ""
  const [closing, setClosing] = useState(false)
  const sessionBrowser = useMemo(() => {
    if (target || !open || !conversation) return null
    const machine = captureApiTarget()
    const request: BrowserCall = (method, path, body) => defaultCall(method, path, body, machine.fetch)
    const handback = createBrowserHandback(request, conversation)
    return { handback, call: ((method, path, body) => {
      if (method === "GET") return request(method, path, body)
      return handback.track(method, path, () => request(method, path, body))
    }) satisfies BrowserCall }
  }, [target, open, conversation])
  const call = target?.call ?? sessionBrowser?.call ?? defaultCall
  const writable = (target?.writable ?? true) && !closing
  const reason = target?.reason ?? ""
  const describe = (error: unknown, lead: "browserPanelReadFailed" | "browserPanelActFailed") => target?.refusal?.(error) || said(error, lead)
  const [status, setStatus] = useState<Status | null>(null)
  const [statusError, setStatusError] = useState<unknown>(null)
  const [shotRecord, setShotRecord] = useState<{ value: Shot; tab: number; mode?: string; scope: string } | null>(null)
  const [shotError, setShotError] = useState<unknown>(null)
  const [actError, setActError] = useState<unknown>(null)
  const [busy, setBusy] = useState(false)
  const [controlBusy, setControlBusy] = useState(false)
  const [toolsOpen, setToolsOpen] = useState(false)
  const [reminded, setReminded] = useState(false)
  const [statusTick, setStatusTick] = useState(0)
  // A tab the person opened from a phone should show the phone layout; an
  // older extension ignores the request at open, so it is switched here.
  const wantPhone = useRef(false)
  const [shotTick, setShotTick] = useState(0)
  const closeRef = useRef<HTMLButtonElement>(null)
  const nativeKeyboard = useRef<BrowserKeyboardHandle>(null)
  const controlRevision = useRef(0)
  const controlPending = useRef(false)

  const mine = status?.status.tabs.filter((t) => t.conversation === (target ? status?.owner : conversation) && (!t.browser_mode || t.browser_mode === status?.mode)) ?? []
  const tab = mine.find((t) => t.current) ?? mine[mine.length - 1] ?? null
  const tabID = tab?.tab ?? 0
  // Keep the activity reader shared with the Session transcript.
  const activity = useBrowserActivityFeed(open && tabID ? conversation || undefined : undefined, target?.call ?? defaultCall, activityScope)?.data ?? []
  const browserMode = status?.mode
  const scopeKey = (target?.id ?? row?.id ?? "") + ":" + conversation + ":" + (browserMode ?? "legacy") + ":" + tabID
  const scope = useRef(scopeKey)
  scope.current = scopeKey
  const shot = shotRecord?.scope === scopeKey && shotRecord.tab === tabID && shotRecord.mode === browserMode ? shotRecord.value : null
  const otherDebugger = (shotError as { code?: string } | null)?.code === "browser_other_debugger"
  const person = !!tab?.person && status?.enabled !== false && !otherDebugger
  const name = target?.name ?? assistantName(row)

  const close = async () => {
    const handback = sessionBrowser?.handback
    const controlsTab = status?.status.tabs.some(tab => tab.person && tab.conversation === conversation)
    if (!handback || !apiClient.capabilities().mayWrite() || (!handback.hadControlWrite() && !controlsTab)) {
      onClose(true)
      return
    }
    if (handback.closing()) return
    wantPhone.current = false
    nativeKeyboard.current?.close()
    setClosing(true)
    try {
      await handback.exit()
    } catch (error) {
      const code = (error as { code?: string } | null)?.code ?? "browser_unavailable"
      toast(catalogWord("botBrowser", "handbackFailed").replace("{code}", code), true)
    } finally {
      // The Session may have changed during the handback.
      if (closeRef.current) {
        setClosing(false)
        onClose(true)
      }
    }
  }

  useEffect(()=>{setStatus(null);setStatusError(null);setActError(null)},[call])
  // effect-exception(edited-state): The status poll drops answers while a control write is pending or after the control revision moved, which useRead cannot express without changing what is shown after takeover and handback.
  useEffect(() => {
    if (!open) return
    let alive = true
    let inFlight = false
    const read = () => {
      if (inFlight || document.hidden) return
      inFlight = true
      const revision = controlRevision.current
      return call<Status>("GET", "/v1/browser/status?conversation=" + encodeURIComponent(conversation)).then(
        (s) => { if (alive && revision === controlRevision.current && !controlPending.current) { setStatus(s); setStatusError(null) } },
        (e: unknown) => { if (alive && revision === controlRevision.current && !controlPending.current) setStatusError(e) },
      ).finally(() => { inFlight = false })
    }
    read()
    const timer = visibleInterval(read, STATUS_MS)
    timer.start()
    return () => { alive = false; timer.stop() }
  }, [open, relay, conversation, statusTick, call])

  // effect-exception(edited-state): The screenshot poll keeps the previous shot per scope, bumps the status read on a lost tab and is retriggered by the person's own navigate/viewport/reload writes.
  useEffect(() => {
    setReminded(false)
    setShotRecord((record) => record?.scope === scopeKey ? record : null)
    setShotError(null)
    if (!open || !tabID) return
    let alive = true
    let inFlight = false
    const read = () => {
      if (inFlight || document.hidden) return
      inFlight = true
      // Through Clawdline Cloud the picture travels encrypted through the
      // relay, so it is asked for at a lower quality there.
      call<{ value: Shot }>("GET", "/v1/browser/screenshot?tab=" + tabID + "&quality=" + (relay ? "45" : "55") + (browserMode ? "&browser_mode=" + encodeURIComponent(browserMode) : "")).then(
        (r) => { if (alive) { setShotRecord({ value: r.value, tab: tabID, mode: browserMode, scope: scopeKey }); setShotError(null) } },
        (e: unknown) => {
          if (!alive) return
          const code = (e as { code?: string } | null)?.code
          if (code === "browser_no_tab" || code === "browser_tab_other_session") {
            setShotRecord(null)
            setStatusTick(x => x + 1)
          }
          setShotError(e)
        },
      ).finally(() => { inFlight = false })
    }
    read()
    const timer = visibleInterval(read, SHOT_MS)
    timer.start()
    return () => { alive = false; timer.stop() }
  }, [open, relay, tabID, browserMode, scopeKey, shotTick, call])

  useEffect(() => { if (open) closeRef.current?.focus({ preventScroll: true }) }, [open])
  const auditRead = useRead(open && toolsOpen && target ? JSON.stringify([identityOf(call), target.id, target.conversation]) : null,
    () => call<{rows:Activity[]}>("GET", "/v1/browser/audit?limit=200").then(result => result.rows ?? []))
  const audit: Activity[] = auditRead.data ?? []
  const auditError: unknown = auditRead.status === "failed" ? auditRead.error : null
  useEffect(() => {
    if (controlPending.current) { controlRevision.current++; controlPending.current = false }
    setToolsOpen(false); setBusy(false); setControlBusy(false); setActError(null)
    nativeKeyboard.current?.close()
  }, [open, scopeKey])

  const act = useCallback(async (op: string, args: Record<string, unknown>): Promise<InputReceipt> => {
    if (!writable || !tabID || scope.current !== scopeKey) return { ok: false }
    setBusy(true)
    setActError(null)
    try {
      const result = await call<{ value?: { editable?: string | null } }>("POST", "/v1/browser/person", { op, tab: tabID, args, ...(browserMode ? {browser_mode:browserMode} : {}) })
      if (scope.current === scopeKey && (op === "navigate" || op === "viewport" || op === "reload")) setShotTick((n) => n + 1)
      return scope.current === scopeKey ? { ok: true, editable: result.value?.editable } : { ok: false }
    } catch (e) {
      if (scope.current === scopeKey && op !== "type") setActError(e)
      return { ok: false }
    } finally {
      if (scope.current === scopeKey) setBusy(false)
    }
  }, [tabID, browserMode, scopeKey, call, writable])

  // The person's own read of the focused field, for checking what was sent.
  // It neither marks the panel busy nor reports an error: an unreadable field
  // only means nothing is compared.
  const readField = useCallback(async (): Promise<PageField | null> => {
    if (!writable || !tabID || scope.current !== scopeKey) return null
    try {
      const result = await call<{ value?: PageField }>("POST", "/v1/browser/person", { op: "field", tab: tabID, args: {}, ...(browserMode ? {browser_mode:browserMode} : {}) })
      return scope.current === scopeKey ? result.value ?? null : null
    } catch { return null }
  }, [tabID, browserMode, scopeKey, call, writable])

  const muted = !!status?.status.muted?.includes(target ? status.owner ?? "" : conversation)
  const mute = async (on: boolean) => {
    if (!writable) return
    setBusy(true)
    setActError(null)
    try {
      await call("POST", "/v1/browser/mute", { conversation, muted: on })
      if(scope.current!==scopeKey)return
      setStatus((s) => s && { ...s, status: { ...s.status, muted: on ? [...(s.status.muted ?? []), s.owner ?? conversation] : (s.status.muted ?? []).filter((c) => c !== (s.owner ?? conversation)) } })
    } catch (e) {
      if(scope.current===scopeKey)setActError(e)
    } finally {
      if(scope.current===scopeKey)setBusy(false)
    }
  }

  const control = async (on: boolean): Promise<boolean> => {
    if (!writable || !tabID || scope.current !== scopeKey) return false
    if (!on) nativeKeyboard.current?.close()
    controlRevision.current++; controlPending.current = true
    setControlBusy(true)
    setActError(null)
    try {
      await call("POST", "/v1/browser/control", { tab: tabID, person: on, ...(browserMode ? {browser_mode:browserMode} : {}) })
      if (scope.current !== scopeKey) return false
      setStatus((s) => s && { ...s, status: { ...s.status, tabs: s.status.tabs.map((t) => t.tab === tabID ? { ...t, person: on } : t) } })
      return true
    } catch (e) {
      if (scope.current === scopeKey) setActError(e)
      return false
    } finally {
      if (scope.current === scopeKey) { controlRevision.current++; controlPending.current = false; setControlBusy(false) }
    }
  }

  const ensureControl = () => !writable ? Promise.resolve(false) : person ? Promise.resolve(true) : control(true)
  const tap = async (x: number, y: number): Promise<InputReceipt> => await ensureControl() ? act("click", { x, y }) : { ok: false }
  const changeLayout = async (mode: string) => {
    if (mode === shot?.layout) return
    nativeKeyboard.current?.close()
    if (await ensureControl()) await act("viewport", { mode })
  }
  const keyPress = async (key: string) => { if (await ensureControl()) await act("key", { key }) }
  const scrollPage = async (direction: "up" | "down") => { if (await ensureControl()) await act("scroll", { direction }) }
  const canReload = extensionCurrent(status?.status.host?.version)
  const reloadPage = async () => {
    nativeKeyboard.current?.close()
    if (await ensureControl()) await act("reload", {})
  }
  // effect-exception(write): It switches the browser viewport to mobile once, which is a write to the browser.
  useEffect(() => {
    if (!writable || !wantPhone.current || !shot || !person) return
    wantPhone.current = false
    if (shot.layout !== "mobile") void changeLayout("mobile")
  })

  const activityList = () => (
        <details className="browser-activity">
          <summary>{nextWord("browserPanelActivity")}</summary>
          {activity.length === 0 ? <p className="browser-activity-empty">{nextWord("browserPanelActivityEmpty")}</p> : (
            <ol>
              {activity.map((row, i) => (
                <li key={row.at + ":" + i}>
                  {row.thumb && <img src={"data:image/jpeg;base64," + row.thumb} alt="" />}
                  <span className="browser-activity-words">
                    <b>{OP_WORD[row.op] ? nextWord(OP_WORD[row.op]) : row.op}</b>
                    <span>{row.op === "type" ? (row.password ? "••••" : "") : row.op === "viewport" && (row.target === "mobile" || row.target === "desktop") ? nextWord(row.target === "mobile" ? "browserPanelMobile" : "browserPanelDesktop") : row.target || address(row.url).host}</span>
                    <time dateTime={new Date(row.at * 1000).toISOString()}>{new Date(row.at * 1000).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: "2-digit" })}</time>
                  </span>
                </li>
              ))}
            </ol>
          )}
        </details>
  )

  const body = () => {
    if (statusError) return <div className="screen-note err" role="alert">{describe(statusError, "browserPanelReadFailed")}</div>
    if (!status) return <div className="screen-note" role="status">…</div>
    // A Session without a tab can be given one by the person whenever some
    // Chrome is connected, even when the agent's own selection is native
    // tools or its switch is off (the daemon's person_open).
    if (!tab && status.person_open && !status.status.stopped) {
      return <BrowserOpenCard occupancy={status.status} call={call} writable={writable} reason={reason} describe={describe} conversation={conversation} assistant={name} bot={!!target} onOpened={(phone) => { wantPhone.current = phone; setStatusTick((n) => n + 1) }} />
    }
    // Not connected, or browser use switched off: one card and one main
    // action. Setup happens only on the computer, so through Cloud the main
    // action is the reminder and the setup steps are secondary.
    if (!status.status.connected || !status.enabled) {
      if (target) return <div className="screen-note" role="status">{reason || (status.status.connected ? nextWord("browserCardDisabledBody") : catalogWord("botBrowser","disconnected"))}</div>
      const off = status.status.connected
      const remind = async () => {
        setBusy(true); setActError(null)
        try { await call("POST", "/v1/browser/reminder", { conversation }); setReminded(true) }
        catch (e) { setActError(e) } finally { setBusy(false) }
      }
      return (
        <div className="browser-card-wrap">
          <div className="browser-card" role="status">
            <span className="browser-card-icon" aria-hidden="true">
              <svg viewBox="0 0 24 24"><rect x="3" y="4" width="18" height="12" rx="2" /><path d="M8 20h8M12 16v4" /><path d="M9.5 8.5l5 5M14.5 8.5l-5 5" /></svg>
            </span>
            <h3>{nextWord(off ? "browserCardDisabledTitle" : "browserCardNotConnectedTitle")}</h3>
            <p>{nextWord(off ? "browserCardDisabledBody" : relay ? "browserCardNotConnectedBody" : "browserCardNotConnectedLocal")}</p>
            {relay ? <>
              <button type="button" className="browser-card-primary" disabled={busy || reminded} onClick={() => void remind()}>{nextWord(reminded ? "browserReminded" : "browserRemind")}</button>
              <button type="button" className="browser-card-secondary" onClick={() => openBrowserSetup()}>{nextWord("browserCardSetupSteps")}</button>
            </> : <button type="button" className="browser-card-primary" onClick={() => openBrowserSetup()}>{nextWord("browserSetupOpen")}</button>}
            {actError ? <p className="browser-card-error" role="alert">{describe(actError, "browserPanelActFailed")}</p> : null}
          </div>
          {relay && !off && <p className="browser-card-hint">{nextWord("browserCardNotConnectedHint")}</p>}
        </div>
      )
    }
    if (!tab) return <BrowserOpenCard occupancy={status.status} call={call} writable={writable} reason={reason} describe={describe} conversation={conversation} assistant={name} bot={!!target} onOpened={(phone) => { wantPhone.current = phone; setStatusTick((n) => n + 1) }} />
    return (
      <div className="browser-stage">
        {status.status.state_error && <div className="screen-note err" role="alert">{nextWord("browserStateUnsaved")}</div>}
        {status.status.stopped && <div className="screen-note" role="status">{nextWord("browserPanelStopped")}</div>}
        {shotError ? <div className="screen-note err" role="alert">{otherDebugger ? nextWord("browserPanelOtherDebugger") : describe(shotError, "browserPanelReadFailed")}</div> : null}
        {shot && !otherDebugger && (
          <BrowserViewport key={scopeKey + ":" + (shot.layout || "desktop")} shot={shot} canClick={writable && !busy && !controlBusy} person={person} onTap={tap}
            onKeyboard={(kind, ready) => nativeKeyboard.current?.open(kind, ready)} onFocusKeyboard={() => nativeKeyboard.current?.open()} onCloseKeyboard={() => nativeKeyboard.current?.close()}
            layoutControl={<div className="browser-mode" title={nextWord("browserPanelLayoutReload")}>
              <ChoiceMenu label={nextWord("browserPanelLayout")} value={shot.layout || "desktop"} disabled={!writable || busy || controlBusy}
                options={[{value:"mobile", label:nextWord("browserPanelMobile")}, {value:"desktop", label:nextWord("browserPanelDesktop")}]} onPick={(value) => void changeLayout(value)} />
            </div>}
            reloadControl={<button type="button" className="chip browser-reload" data-outdated={canReload ? undefined : "true"} disabled={!writable || busy || controlBusy || (!!target && !canReload)}
              aria-label={nextWord(canReload ? "browserPanelReload" : "browserPanelReloadNeedsUpdate")} title={nextWord(canReload ? "browserPanelReload" : "browserPanelReloadNeedsUpdate")}
              onClick={() => canReload ? void reloadPage() : target ? undefined : openBrowserSetup(browserMode === "user_chrome" ? "user_chrome" : "isolated")}>
              <svg viewBox="0 0 16 16" aria-hidden="true"><path d="M13 8a5 5 0 1 1-1.46-3.54" /><path d="M13 2.5v3h-3" /></svg>
            </button>} />

        )}

      </div>
    )
  }

  const ready = !!tab && !!status?.status.connected && !!status.enabled
  return (
    <section className="panel-view" id="browser-panel" aria-labelledby="browser-title" aria-busy={closing || undefined} hidden={!open}>
      {/* One address bar instead of a title row: the page's address, how it is
          shown (a picture about once a second), and the way out. */}
      <div className="browser-bar">
        <h2 id="browser-title" className="sr-only">{nextWord("browserPanelTitle")}</h2>
        {writable && person && status?.person_navigate && extensionCurrent(status.status.host?.version, "0.5.0") ? <BrowserAddress key={scopeKey} url={shot?.url || ""} person={person} busy={busy || controlBusy}
          onNavigate={(url) => act("navigate", {url})} /> : <div className="browser-url" title={shot?.url || ""}>
          {address(shot?.url).secure
            ? <svg className="browser-lock" viewBox="0 0 16 16" aria-hidden="true"><rect x="3.5" y="7" width="9" height="6.5" rx="1.5" /><path d="M5.5 7V5.2a2.5 2.5 0 0 1 5 0V7" /></svg>
            : <svg className="browser-lock" viewBox="0 0 16 16" aria-hidden="true"><circle cx="8" cy="8" r="5.5" /><path d="M2.5 8h11M8 2.5c1.7 1.6 2.5 3.4 2.5 5.5S9.7 11.9 8 13.5M8 2.5C6.3 4.1 5.5 5.9 5.5 8s.8 3.9 2.5 5.5" /></svg>}
          <span className="browser-host">{address(shot?.url).host || nextWord("browserPanelTitle")}</span>
          <span className="browser-path">{address(shot?.url).rest}</span>
        </div>}
        {ready && <span className="browser-live" title={nextWord("browserPanelSampled")}><i aria-hidden="true" />{nextWord("browserPanelSampled")}</span>}
        <button className="browser-close" type="button" ref={closeRef} aria-label={L.strings.webClose} title={L.strings.webClose} disabled={closing} onClick={() => void close()}>
          <svg viewBox="0 0 16 16" aria-hidden="true"><path d="M4 4l8 8M12 4l-8 8" /></svg>
        </button>
      </div>
      {reason && <p className="screen-note" role="status">{reason}</p>}
      <div className="scroller panel-view-body" aria-live="polite">{open ? body() : null}</div>
      {open && !!tabID && (
        <div className="browser-controls">
          <BrowserComposer key={scopeKey} keyboardRef={nativeKeyboard} person={person}
            available={writable && ready && !otherDebugger && !controlBusy && !busy}
            onPrepare={ensureControl} onSend={(text, replace) => act("type", replace ? { text, replace: true } : { text })}
            onDelete={() => void act("key", { key: "Backspace" })} onReadField={readField} />
          {/* The everyday keys sit in the panel itself (direction C,
              2026-11-14): keyboard, Tab, Enter and scrolling, each taking
              the tab over first like a tap does. More keeps the rest. */}
          <p className="browser-who-line" data-person={person ? "true" : undefined} aria-live="polite">{!writable ? reason : person ? nextWord("browserPanelPersonActs", { assistant: name }) : nextWord("browserPanelTapToTake")}</p>
          <div className="browser-who" data-person={person ? "true" : undefined}>
            <div className="browser-keys" role="group" aria-label={nextWord("browserPanelKeys")}>
              <button type="button" className="browser-keyboard-open" aria-label={nextWord("browserPanelKeyboard")} title={nextWord("browserPanelKeyboard")} disabled={!writable || busy || controlBusy || otherDebugger} onClick={() => nativeKeyboard.current?.open()}>
                <svg viewBox="0 0 24 24" aria-hidden="true"><rect x="2.5" y="6" width="19" height="12" rx="2" /><path d="M6 10h.01M10 10h.01M14 10h.01M18 10h.01M7.5 14h9" /></svg>
              </button>
              <button type="button" aria-label="Tab" title="Tab" disabled={!writable || busy || controlBusy || otherDebugger} onClick={() => void keyPress("Tab")}>
                <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M4 12h13M13 8l4 4-4 4M20 6v12" /></svg>
              </button>
              <button type="button" aria-label="Enter" title="Enter" disabled={!writable || busy || controlBusy || otherDebugger} onClick={() => void keyPress("Enter")}>
                <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M19 6v6H6M10 8l-4 4 4 4" /></svg>
              </button>
              <button type="button" aria-label={nextWord("browserPanelScrollUp")} title={nextWord("browserPanelScrollUp")} disabled={!writable || busy || controlBusy || otherDebugger} onClick={() => void scrollPage("up")}>
                <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M6 14l6-6 6 6" /></svg>
              </button>
              <button type="button" aria-label={nextWord("browserPanelScrollDown")} title={nextWord("browserPanelScrollDown")} disabled={!writable || busy || controlBusy || otherDebugger} onClick={() => void scrollPage("down")}>
                <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M6 10l6 6 6-6" /></svg>
              </button>
            </div>
            <button type="button" className={person ? "browser-take" : "browser-take browser-primary"} disabled={!writable || controlBusy || otherDebugger} onClick={() => void control(!person)}>
              {person ? nextWord("browserPanelHandBackShort") : nextWord("browserPanelTakeOverShort")}
            </button>
            <button type="button" className="browser-tools-toggle" aria-expanded={toolsOpen} aria-controls="browser-tools" onClick={() => setToolsOpen(v => !v)}>{nextWord("browserPanelTools")}</button>
          </div>
          <div id="browser-tools" className="browser-tools" hidden={!toolsOpen}>
            <div className="browser-tools-head"><b>{nextWord("browserPanelTools")}</b><button type="button" onClick={() => setToolsOpen(false)} aria-label={L.strings.webClose}><ControlIcon name="close"/></button></div>
            <button type="button" className="browser-notify" aria-pressed={!muted} disabled={!writable || busy} onClick={() => void mute(!muted)}>{nextWord(muted ? "browserPanelNotifyOff" : "browserPanelNotifyOn")}</button>
            {person && status?.status.host?.editing === "1" && <div className="browser-field-tools" role="group" aria-label={browserEditingWord("fieldTools")}>
              {([
                ["SelectAll", "selectAll"],
                ["Clear", "clear"],
                ["Undo", "undo"],
                ["Redo", "redo"],
              ] as const).map(([key, label]) => <button key={key} type="button" disabled={!writable || busy || controlBusy || otherDebugger} onClick={() => void act("key", { key })}>{browserEditingWord(label)}</button>)}
            </div>}
            {activityList()}
            {target && <details className="browser-activity"><summary>{catalogWord("botBrowser","audit")}</summary>
              {auditError ? <p role="alert">{describe(auditError,"browserPanelReadFailed")}</p> : audit.length ? <ol>{audit.map((row,i)=><li key={row.at+":"+i}><span className="browser-activity-words"><b>{OP_WORD[row.op]?nextWord(OP_WORD[row.op]):row.op}</b><span>{row.site || address(row.url).host}</span><time>{new Date(row.at*1000).toLocaleTimeString()}</time></span></li>)}</ol> : <p>{catalogWord("botBrowser","auditEmpty")}</p>}
            </details>}
          </div>
          {actError ? <div className="screen-note err" role="alert">{describe(actError, "browserPanelActFailed")}</div> : null}
        </div>
      )}
    </section>
  )
}

/**
 * A Session without a tab: the person may open one themselves. The daemon
 * gives the new tab to this Session already taken over by the person, so the
 * agent waits until they hand it back (POST /v1/browser/open; through Cloud,
 * chrome-tab-open).
 */
function BrowserOpenCard({ conversation, assistant, onOpened, call = defaultCall, writable = true, reason = "", describe = said, bot = false, occupancy }: { occupancy: Status["status"]; conversation: string; assistant: string; bot?: boolean; onOpened: (phone: boolean) => void; call?: BrowserCall; writable?: boolean; reason?: string; describe?: (error: unknown, lead: "browserPanelReadFailed" | "browserPanelActFailed") => string }) {
  const [text, setText] = useState("")
  const [opening, setOpening] = useState(false)
  const [error, setError] = useState("")
  const submit = async (event: FormEvent) => {
    event.preventDefault()
    if (opening || !writable) return
    const url = webAddress(text)
    if (!url) { setError(nextWord("browserOpenBadAddress")); return }
    setOpening(true); setError("")
    try {
      const phone = phoneScreen()
      await call("POST", "/v1/browser/open", phone ? { conversation, url, layout: "mobile" } : { conversation, url })
      onOpened(phone)
    } catch (e) {
      setError(describe(e, "browserPanelActFailed"))
    } finally {
      setOpening(false)
    }
  }
  if (occupancy.open_tab_available === false) {
    return <div className="screen-note" role="status">{catalogFormat("next", "browserPanelTabLimit", [occupancy.open_tabs, occupancy.open_tab_limit])}</div>
  }
  return (
    <div className="browser-card-wrap">
      <form className="browser-card" onSubmit={(e) => void submit(e)}>
        <h3>{bot ? catalogWord("botBrowser","noTab") : nextWord("browserCardNoTabTitle")}</h3>
        <p>{nextWord("browserCardNoTabBody", { assistant })}</p>
        <label className="browser-card-label" htmlFor="browser-open-url">{nextWord("browserOpenLabel")}</label>
        <input id="browser-open-url" className="browser-card-input" type="text" inputMode="url" enterKeyHint="go"
          autoCapitalize="off" autoCorrect="off" autoComplete="url" spellCheck={false}
          placeholder={nextWord("browserOpenPlaceholder")} value={text} disabled={!writable || opening}
          aria-invalid={error ? true : undefined} aria-describedby={error ? "browser-open-error" : undefined}
          onChange={(e) => { setText(e.target.value); if (error) setError("") }} />
        <button type="submit" className="browser-card-primary" disabled={!writable || opening || !text.trim()}>{nextWord(opening ? "browserOpenOpening" : "browserOpenSubmit")}</button>
        {error ? <p id="browser-open-error" className="browser-card-error" role="alert">{error}</p> : null}
      </form>
      <p className="browser-card-hint">{reason || nextWord("browserOpenNote", { assistant })}</p>
    </div>
  )
}

function BrowserAddress({ url, person, busy, onNavigate }: {
  url: string; person: boolean; busy: boolean; onNavigate: (url: string) => Promise<InputReceipt>
}) {
  const [draft, setDraft] = useState(url)
  const [error, setError] = useState(false)
  const input = useRef<HTMLInputElement>(null)
  const currentDraft = useRef(draft)
  currentDraft.current = draft
  useEffect(() => {
    if (!person || document.activeElement !== input.current) { setDraft(url); setError(false) }
  }, [url, person])
  const submit = async (event: FormEvent) => {
    event.preventDefault()
    if (!person || busy) return
    const target = webAddress(draft)
    if (!target) { setError(true); input.current?.focus(); return }
    const sent = draft
    setError(false)
    const result = await onNavigate(target)
    if (result.ok && currentDraft.current === sent) { setDraft(target); input.current?.blur() }
  }
  return <div className="browser-address-wrap">
    <form className="browser-url browser-url-form" onSubmit={(event) => void submit(event)} aria-busy={busy}>
      <input ref={input} className="browser-address-input" type="text" inputMode="url" enterKeyHint="go"
        aria-label={nextWord("browserOpenLabel")} aria-invalid={error || undefined} aria-describedby={error ? "browser-address-error" : undefined}
        autoCapitalize="off" autoCorrect="off" spellCheck={false} value={draft}
        onFocus={(event) => event.currentTarget.select()} onChange={(event) => { setDraft(event.target.value); setError(false) }}
        onKeyDown={(event) => {
          if (event.key === "Enter" && (event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229)) event.preventDefault()
          if (event.key === "Escape") { event.preventDefault(); event.stopPropagation(); setDraft(url); setError(false); input.current?.blur() }
        }} />
      <button type="submit" className="browser-address-go" aria-label={nextWord("browserPanelGo")} disabled={busy || !draft.trim()}>
        <svg viewBox="0 0 16 16" aria-hidden="true"><path d="M3 8h10M9 4l4 4-4 4" /></svg>
      </button>
    </form>
    {error && <span id="browser-address-error" className="browser-address-error" role="alert">{nextWord("browserOpenBadAddress")}</span>}
  </div>
}

/**
 * The header's sign that this Session is using a Chrome tab. It reads the
 * bridge's status every 15 seconds while the page is visible and the panel is
 * closed, and shows nothing when the Session has no tab.
 */
export function useBrowserTab(row: SessionRow | null, hidden: boolean): boolean {
  const conversation = row?.sessionId ?? ""
  const has = useRead(conversation && !hidden ? conversation : null, () =>
    defaultCall<Status>("GET", "/v1/browser/status?conversation=" + encodeURIComponent(conversation)).then(
      (s) => !!s.status?.connected && s.status.tabs.some((t) => t.conversation === conversation),
      () => false,
    ), { everyMs: 15_000 })
  return has.data === true && !hidden
}

export function BrowserChip({ onOpen }: { onOpen: () => void }) {
  return (
    <button type="button" className="browser-chip" title={nextWord("browserChipTip")} aria-label={nextWord("browserChipTip")} onClick={onOpen}>
      <i aria-hidden="true" /><span className="browser-chip-name">{nextWord("browserChip")}</span>
      <span className="header-menu-label">{nextWord("browserPanelMenu")}</span>
    </button>
  )
}
