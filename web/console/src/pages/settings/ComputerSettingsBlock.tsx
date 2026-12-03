import { useMemo, useRef, useState, type ReactNode } from "react"
import { identityOf, useRead } from "../../reads/hooks.js"
import { computerApi, ComputerRefusal, type ComputerApi, refusalCode, type ComputerAuditRow, type ComputerSettings, type ComputerSettingsUpdate, type ComputerStatus } from "../../computer/api.js"
import { useComputerMachine, type captureComputerMachine } from "../../computer/machine.js"
import { auditOpWord, auditOutcomeWord, cw, computerFailure, computerRefusalReason, computerWhy, type ComputerWord } from "../../computer/words.js"
import { computerHeadline, driverWord, grantState, missingReadiness, permissionWord, withApp, withoutApp, type ComputerHeadline, type ReadinessItem } from "../../computer/settings-model.js"
import { Switch } from "./Switch.js"
import { nextWord } from "../../next-strings.js"
import "./workflow-settings.css"
import "./browser-settings.css"
import "../../computer/computer.css"
import { ControlIcon } from "../../ui/ControlIcon.js"

/**
 * Settings → Computer control (docs/computer.md): the one switch Sessions and
 * Bots both obey with the emergency stop beside it, driver and permission
 * readiness, the app policy, foreground delivery, and who holds the computer
 * now with the latest of the record. Time limits are asked per action in the
 * approval dialog; a grant left from older settings can only be cleared here. Every call
 * is a `/v1/computer/*` route through the machine's own fetch, so a paired
 * phone reads and changes the same settings. Permissions are only read on
 * load; a system prompt opens only from its own button.
 */
/** How often an open Settings page rereads, so a stop or resume from another device shows here. */
const SETTINGS_REREAD_MS = 10_000

export function ComputerSettingsBlock({ shown }: { shown: boolean }) {
  const machine = useComputerMachine()
  return <MachineComputerSettings key={identityOf(machine)} shown={shown} machine={machine} />
}

function MachineComputerSettings({ shown, machine }: { shown: boolean; machine: ReturnType<typeof captureComputerMachine> }) {
  const api = useMemo(() => computerApi((path, init) => {
    if (machine.current()) return machine.fetch(path, init)
    return Promise.resolve(Response.json({ ok: false, code: "computer_wrong_machine" }, { status: 409 }))
  }), [machine])
  const read = useRead<{ settings: ComputerSettings; status: ComputerStatus | null }>(shown ? "computer-settings" : null, async (signal) => {
    const [settings, status] = await Promise.all([api.settings(signal), api.status(signal)])
    if (!machine.current()) throw new ComputerRefusal("computer_wrong_machine", 409, "")
    return { settings, status }
  }, { keep: true, everyMs: SETTINGS_REREAD_MS })
  const data = machine.current() ? read.data : undefined
  const settings = data?.settings ?? null, status = data?.status ?? null, readError = read.error
  const setSettings = (next: ComputerSettings) => read.replace((cur) => ({ status: cur?.status ?? null, settings: next }))
  // A confirmed stop or resume shows at once; the next read, from any device's change, replaces it.
  // Only clearing the quarantine also shows it cleared; a plain resume leaves a quarantined driver quarantined.
  const showStopped = (value: boolean, clearQuarantine = false) => {
    const shown = read.data
    if (shown) read.replace((cur = shown) => ({
      settings: { ...cur.settings, stopped: value },
      status: cur.status && { ...cur.status, stopped: value, ...(clearQuarantine ? { quarantined: false } : {}) },
    }))
  }
  const [busy, setBusy] = useState<string | null>(null)
  const [feedback, setFeedback] = useState<{ key: string; text: string; failed: boolean } | null>(null)
  const [draft, setDraft] = useState("")
  const [stopping, setStopping] = useState(false)
  const [stopError, setStopError] = useState<unknown>(null)
  const stopVersion = useRef(0)
  const sendingStop = useRef(false)
  const stopped = settings?.stopped ?? status?.stopped ?? false

  const run = async (key: string, work: () => Promise<{ settings?: ComputerSettings; said?: string } | void>) => {
    if (busy || sendingStop.current || !shown || !machine.current()) return false
    const version = stopVersion.current
    const fresh = () => machine.current() && version === stopVersion.current
    setBusy(key)
    setFeedback(null)
    try {
      const done = await work()
      if (!machine.current()) return false
      if (fresh()) {
        if (done?.settings) setSettings(done.settings)
        if (done?.said) setFeedback({ key, text: done.said, failed: false })
        if (key === "resume" || key === "unquarantine") showStopped(false, key === "unquarantine")
      }
      return true
    } catch (error) {
      if (fresh()) setFeedback({ key, failed: true, text: refusalCode(error) === "computer_local_action_required"
        ? cw("localOnly") : computerFailure(error, "saveFailed") })
      return false
    } finally {
      if (machine.current()) {
        setBusy(null)
        if (!sendingStop.current) void read.refresh()
      }
    }
  }
  const save = (key: string, update: ComputerSettingsUpdate) => run(key, async () => ({ settings: await api.saveSettings(update) }))

  const stop = async () => {
    if (!shown || stopped || sendingStop.current || !machine.current()) return
    sendingStop.current = true
    stopVersion.current++
    setStopping(true)
    setStopError(null)
    setFeedback(null)
    try {
      await api.stop()
      if (machine.current()) showStopped(true)
    } catch (error) {
      if (machine.current()) setStopError(error)
    } finally {
      sendingStop.current = false
      if (machine.current()) {
        setStopping(false)
        void read.refresh()
      }
    }
  }

  const quarantined = status?.quarantined === true
  const unquarantine = <button type="button" className="chip" disabled={busy !== null || stopping}
    aria-busy={busy === "unquarantine" || undefined}
    onClick={() => void run("unquarantine", async () => { await api.resume({ clearQuarantine: true }); return { said: cw("quarantineCleared") } })}>{cw("clearQuarantine")}</button>
  // Stop shows only while something could run: on, not already stopped. When the settings cannot be
  // read, it stays, because then nothing on this page can say that nothing is running.
  const stopShown = !stopped && (!settings || settings.enabled)
  const stopControls = <>
    {quarantined && <div className="browser-stopped computer-quarantine" role="alert">
      <p>{cw("quarantinedBanner")}</p>
      {unquarantine}
    </div>}
    {stopped && <div className="browser-stopped" role="alert">
      <p>{cw("stoppedBanner")}</p>
      <button type="button" className="chip" disabled={busy !== null} onClick={() => void run("resume", async () => { await api.resume() })}>{cw("resume")}</button>
    </div>}
    {stopShown && <div className="computer-stop-area">
      <button type="button" className="browser-stop" disabled={stopping} aria-busy={stopping || undefined} onClick={() => void stop()}>
        <svg viewBox="0 0 16 16" aria-hidden="true" focusable="false"><rect x="3.5" y="3.5" width="9" height="9" rx="1.5" /></svg>{cw("stop")}
      </button>
    </div>}
    {stopping && <p className="said" role="status">{cw("stopping")}</p>}
    {stopError ? <p className="said bad" role="alert">{cw("stopFailed", { reason: computerWhy(stopError) })}</p> : null}
  </>
  const actionMessage = feedback && <p className={feedback.failed ? "said bad" : "said"} role={feedback.failed ? "alert" : "status"}>{feedback.text}</p>

  if (!settings) {
    return <div className="block settings-workflow settings-browser settings-computer" id="settings-computer">
      <section className="computer-card computer-hero">
        <b>{cw("title")}</b>
        {stopControls}
      </section>
      {actionMessage}
      {readError
        ? <><p className="said bad" role="alert">{cw("readFailed", { reason: computerWhy(readError) })}</p>
            <button type="button" className="chip" onClick={() => void read.refresh()}>{cw("retry")}</button></>
        : <p className="say" role="status">{cw("loading")}</p>}
    </div>
  }

  const blocked = busy !== null || stopping
  const addApp = async () => {
    const value = draft
    const next = withApp(settings.allowed_apps, value)
    if (next !== settings.allowed_apps && await save("apps", { allowed_apps: next })) {
      setDraft((current) => current === value ? "" : current)
    }
  }
  const activeDriver = settings.driver === "cua_driver" ? "cua_driver" : "agent_desktop"
  const grant = grantState(settings.grant_expires_at)
  const headline = computerHeadline(settings, status)
  const toggle = (id: string, title: string, on: boolean, flip: () => void) =>
    <Switch id={id} labelledBy={id + "-title"} describedBy={id + "-help"} on={on} disabled={blocked}
      stateText={nextWord(on ? "browserSettingsOn" : "browserSettingsOff")} onToggle={flip} />

  return <div className="block settings-workflow settings-browser settings-computer" id="settings-computer">
    <section className="computer-card computer-hero">
      <div className="computer-hero-row">
        <div className="workflow-setting-label browser-setting-label">
          <strong id="computer-enabled-title">{cw("enabled")}</strong>
          <span id="computer-enabled-help">{cw("intro")}</span>
          <span className={"computer-headline " + headline.kind} role="status">{headlineText(headline)}</span>
        </div>
        {toggle("computer-enabled", cw("enabled"), settings.enabled, () => void save("enabled", { enabled: !settings.enabled }))}
      </div>
      {grant.kind !== "none" && <div className="computer-grant-left">
        <p className={grant.kind === "expired" ? "said bad" : "say"}>{grant.kind === "expired" ? cw("grantExpired")
          : cw("grantUntil", { time: grant.at.toLocaleString(document.documentElement.lang || undefined, { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit" }) })}</p>
        <button type="button" className="chip" disabled={blocked} onClick={() => void save("grant", { clear_grant: true })}>{cw("grantClear")}</button>
      </div>}
      {stopControls}
    </section>
    {feedback?.key !== "apps" && actionMessage}

    <ComputerReadiness status={status} driver={activeDriver} remote={machine.remote} blocked={blocked} busy={busy} run={run} api={api} />

    {/* Off still lets the person prepare the driver, app list and foreground choice; they take effect when it is turned on. */}
    <div className={settings.enabled ? "computer-options" : "computer-options off"}>
      <section className="computer-card computer-driver-picker" aria-labelledby="computer-driver-title">
        <h3 id="computer-driver-title">{cw("driverEngine")}</h3>
        <div className="computer-policy" role="radiogroup" aria-labelledby="computer-driver-title">
          <label className={activeDriver === "agent_desktop" ? "on" : ""}><input type="radio" name="computer-driver" checked={activeDriver === "agent_desktop"} disabled={blocked}
            onChange={() => void save("driver", { driver: "agent_desktop" })} /><span>{cw("driverEngineAgentDesktop")}</span></label>
          <label className={activeDriver === "cua_driver" ? "on" : ""}><input type="radio" name="computer-driver" checked={activeDriver === "cua_driver"} disabled={blocked}
            onChange={() => void save("driver", { driver: "cua_driver" })} /><span>{cw("driverEngineCua")}</span></label>
        </div>
        <p className="say">{cw(activeDriver === "cua_driver" ? "driverEngineCuaNote" : "driverEngineAgentDesktopNote")}</p>
      </section>
      <section className="computer-card computer-apps" aria-labelledby="computer-apps-title">
        <h3 id="computer-apps-title">{cw("apps")}</h3>
        <div className="computer-policy" role="radiogroup" aria-labelledby="computer-apps-title">
          <label className={settings.app_policy_mode === "all_apps" ? "on" : ""}><input type="radio" name="computer-app-policy" checked={settings.app_policy_mode === "all_apps"} disabled={blocked}
            onChange={() => void save("policy", { app_policy_mode: "all_apps" })} /><span>{cw("allApps")}</span></label>
          <label className={settings.app_policy_mode !== "all_apps" ? "on" : ""}><input type="radio" name="computer-app-policy" checked={settings.app_policy_mode !== "all_apps"} disabled={blocked}
            onChange={() => void save("policy", { app_policy_mode: "allowlist" })} /><span>{cw("allowlistOnly")}</span></label>
        </div>
        {settings.app_policy_mode === "all_apps" ? <p className="say">{cw("allAppsNote")}</p>
          : <>{settings.allowed_apps.length === 0 ? <p className="say">{cw("noApps")}</p> : <ul className="computer-app-list">
          {settings.allowed_apps.map((app) => <li key={app}><span>{app}</span>
            <button type="button" className="chip" aria-label={cw("removeApp", { app })} disabled={blocked}
              onClick={() => void save("apps", { allowed_apps: withoutApp(settings.allowed_apps, app) })}><ControlIcon name="close"/></button></li>)}
        </ul>}
        <form className="computer-app-add" onSubmit={(e) => { e.preventDefault(); void addApp() }}>
          <input type="text" aria-label={cw("appPlaceholder")} placeholder={cw("appPlaceholder")} value={draft} onChange={(e) => setDraft(e.target.value)} autoCapitalize="off" autoCorrect="off" spellCheck={false} />
          <button type="submit" className="chip" disabled={blocked || !draft.trim()}>{cw("addApp")}</button>
        </form>
        {feedback?.key === "apps" && actionMessage}</>}
      </section>

      <section className="computer-card">
        <div className="computer-hero-row">
          <div className="workflow-setting-label browser-setting-label">
            <strong id="computer-foreground-title">{cw("foreground")}</strong><span id="computer-foreground-help">{cw("foregroundNote")}</span>
          </div>
          {toggle("computer-foreground", cw("foreground"), settings.allow_foreground, () => void save("foreground", { allow_foreground: !settings.allow_foreground }))}
        </div>
      </section>
    </div>

    <section className="computer-card computer-now" aria-labelledby="computer-now-title">
      <h3 id="computer-now-title">{cw("now")}</h3>
      <p className="computer-holder">{holderText(status)}</p>
      {status && status.waiters > 0 && <p className="say">{cw("waiters", { count: status.waiters })}</p>}
      <ComputerAudit api={api} machine={machine} shown={shown} />
    </section>
  </div>
}

type RunAction = (key: string, work: () => Promise<{ settings?: ComputerSettings; said?: string } | void>) => Promise<boolean>

/** Platform, driver and the two permissions as a checklist, each gap with the action that fixes it. */
function ComputerReadiness({ status, driver, remote, blocked, busy, run, api }: {
  status: ComputerStatus | null; driver: "agent_desktop" | "cua_driver"; remote: boolean; blocked: boolean; busy: string | null; run: RunAction; api: ComputerApi
}) {
  const driverMatches = !status?.driver?.kind || status.driver.kind === driver
  const effectiveStatus = status && !driverMatches ? { ...status, driver: { kind: driver, state: "unknown" } } : status
  const missing = missingReadiness(effectiveStatus)
  const supported = status?.platform?.supported === true
  const driverLabel = `${cw("driver")} · ${driver === "cua_driver" ? "cua-driver" : "agent-desktop"}`
  // Granting happens only at that machine; say so once, under the first permission that is missing.
  const localNote = (which: ReadinessItem) => remote && missing.find((m) => m !== "driver") === which
    ? <p className="say" id="computer-local-permissions">{cw("localOnly")}</p> : null
  const check = (which: string, label: string, word: ComputerWord, gap: boolean, action?: ReactNode, note?: ReactNode) =>
    <li className={gap ? "computer-check gap" : word === "unknown" ? "computer-check unknown" : "computer-check"} key={which}>
      <CheckMark gap={gap} unknown={word === "unknown"} />
      <div><span>{label}</span><small>{cw(word)}</small>{note}</div>
      {action}
    </li>
  const ask = (key: string, which: "accessibility" | "screen_recording", label: ComputerWord) =>
    !remote && permissionWord(status, which) !== "granted" ? <button type="button" className="chip" disabled={blocked}
      onClick={() => void run(key, async () => { await api.requestPermission(which); return { said: cw("permissionAsked") } })}>{cw(label)}</button> : undefined
  const install = effectiveStatus && effectiveStatus.driver?.state === "missing" && !effectiveStatus.quarantined ? <button type="button" className="chip" disabled={blocked}
    onClick={() => void run("install", async () => { await api.installDriver(driver); return { said: cw("installed") } })}>{busy === "install" ? cw("installing") : cw("installDriver")}</button> : undefined
  return <section className="computer-card computer-ready" aria-labelledby="computer-ready-title">
    <h3 id="computer-ready-title">{cw("readiness")}</h3>
    {status && !supported ? <p className="said bad">{cw("platformUnsupported")}</p> : <ul className="computer-checks">
      {check("driver", driverLabel, driverWord(effectiveStatus), missing.includes("driver"), install)}
      {check("accessibility", cw("accessibility"), permissionWord(status, "accessibility"), missing.includes("accessibility"), ask("ax", "accessibility", "requestAccessibility"), localNote("accessibility"))}
      {check("screen", cw("screenRecording"), permissionWord(status, "screen_recording"), missing.includes("screen_recording"), ask("sr", "screen_recording", "requestScreenRecording"), localNote("screen_recording"))}
    </ul>}
    {status && supported && <p className="computer-platform-kind">{cw("platform")} · {cw("platformSupported", { kind: status.platform.session_kind || status.platform.platform || "—" })}</p>}
  </section>
}

function headlineText(h: ComputerHeadline): string {
  switch (h.kind) {
    case "checking": return cw("stateChecking")
    case "off": return cw("stateOff")
    case "stopped": return cw("stateStopped")
    case "quarantined": return cw("driverQuarantined")
    case "unsupported": return cw("platformUnsupported")
    case "expired": return cw("grantExpired")
    case "needs": return cw("stateNeeds", { count: h.count })
    case "ready": return cw("stateReady")
  }
}

function holderText(status: ComputerStatus | null): string {
  if (!status) return cw("unknown")
  if (status.human) return cw("holderPerson")
  if (status.holder) return cw("holderAgent", { name: status.holder.display_name || (status.holder.kind === "bot" ? cw("auditBot", { id: status.holder.id.slice(0, 8) }) : cw("auditSession", { id: status.holder.id.slice(0, 8) })) })
  return cw("holderIdle")
}

function CheckMark({ gap, unknown }: { gap: boolean; unknown: boolean }) {
  return <svg className="computer-check-mark" viewBox="0 0 20 20" aria-hidden="true" focusable="false">
    {gap ? <><path d="M10 3l8 14H2z" /><path d="M10 8v4M10 14.5v.5" /></> : unknown ? <path d="M6 10h8" /> : <path d="M4 10.5l3.5 3.5L16 6" />}
  </svg>
}

/** How many of the latest operations the page shows before "Show all". */
const AUDIT_FIRST_ROWS = 5

/** The record: the latest few as the page opens and on every reread, all of a page on "Show all", again on Refresh. */
function ComputerAudit({ api, machine, shown }: { api: ComputerApi; machine: ReturnType<typeof captureComputerMachine>; shown: boolean }) {
  const read = useRead<{ rows: ComputerAuditRow[]; failed: boolean }>(shown ? "computer-audit" : null, async (signal) => {
    const r = await api.audit(50, signal)
    if (!machine.current()) throw new ComputerRefusal("computer_wrong_machine", 409, "")
    return { rows: r.rows, failed: r.audit_write_failed }
  }, { keep: true, everyMs: SETTINGS_REREAD_MS })
  const [all, setAll] = useState(false)
  const audit = machine.current() ? read.data : undefined
  const rows = audit ? all ? audit.rows : audit.rows.slice(0, AUDIT_FIRST_ROWS) : []
  return <div className="computer-audit">
    <div className="computer-audit-head">
      <strong>{cw("audit")}</strong>
      <button type="button" className="chip" disabled={read.reading} aria-busy={read.reading || undefined} onClick={() => void read.refresh()}>{cw("auditRefresh")}</button>
    </div>
    {read.error ? <p className="said bad" role="alert">{cw("auditFailed", { reason: computerWhy(read.error) })}</p> : null}
    {!audit && !read.error && <p className="say" role="status">{cw("loading")}</p>}
    {audit?.failed && <p className="said bad">{cw("auditWriteFailed")}</p>}
    {audit && audit.rows.length === 0 && <p className="say">{cw("auditEmpty")}</p>}
    {rows.length > 0 && <ol className="computer-audit-list">{rows.map((r, i) => <AuditLine key={r.time + i} row={r} />)}</ol>}
    {audit && !all && audit.rows.length > AUDIT_FIRST_ROWS && <button type="button" className="chip computer-audit-all" onClick={() => setAll(true)}>{cw("auditAll")}</button>}
  </div>
}

export function AuditLine({ row }: { row: ComputerAuditRow }) {
  // The person's own stop and resume carry no actor; those rows are the person's too.
  const who = row.person || !row.actor_id ? cw("auditPerson") : row.actor_kind === "bot" ? cw("auditBot", { id: (row.actor_id ?? "").slice(0, 8) }) : cw("auditSession", { id: (row.actor_id ?? "").slice(0, 8) })
  const when = new Date(row.time)
  return <li className={row.outcome === "refused" ? "refused" : ""}>
    <time dateTime={row.time}>{Number.isNaN(when.getTime()) ? row.time : when.toLocaleString(document.documentElement.lang || undefined, { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit", second: "2-digit" })}</time>
    <span>{who}</span><span className="computer-audit-op" title={row.op}>{auditOpWord(row.op)}</span>{row.app && <span className="computer-audit-app">{row.app}</span>}
    {row.text_length ? <span>{cw("auditTyped", { count: row.text_length })}</span> : null}
    <span title={row.refusal_code}>{row.outcome === "refused" ? cw("auditRefused", { code: computerRefusalReason(row.refusal_code ?? "") }) : auditOutcomeWord(row.outcome)}</span>
  </li>
}
