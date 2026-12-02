import { useMemo, useRef, useState } from "react"
import { identityOf, useRead } from "../../reads/hooks.js"
import { computerApi, ComputerRefusal, type ComputerApi, refusalCode, type ComputerAuditRow, type ComputerSettings, type ComputerSettingsUpdate, type ComputerStatus } from "../../computer/api.js"
import { useComputerMachine, type captureComputerMachine } from "../../computer/machine.js"
import { auditOpWord, auditOutcomeWord, cw, computerFailure, computerRefusalReason, computerWhy } from "../../computer/words.js"
import { GRANT_CHOICES, driverWord, grantState, permissionWord, withApp, withoutApp } from "../../computer/settings-model.js"
import { Switch } from "./Switch.js"
import { nextWord } from "../../next-strings.js"
import "./workflow-settings.css"
import "./browser-settings.css"
import "../../computer/computer.css"

/**
 * Settings → Chrome → Computer (docs/computer.md): the one switch Sessions and
 * Bots both obey, driver and permission readiness, the app policy, a time
 * limit, foreground delivery, the emergency stop and the record. Every call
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
  const stopControls = <>
    {quarantined && <div className="browser-stopped computer-quarantine" role="alert">
      <p>{cw("quarantinedBanner")}</p>
      {unquarantine}
    </div>}
    {stopped ? <div className="browser-stopped" role="alert">
      <p>{cw("stoppedBanner")}</p>
      <button type="button" className="chip" disabled={busy !== null} onClick={() => void run("resume", async () => { await api.resume() })}>{cw("resume")}</button>
    </div> : <div className="browser-stop-area">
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
      <b>{cw("title")}</b>
      {stopControls}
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
  const grant = grantState(settings.grant_expires_at)
  const supported = status?.platform?.supported === true
  const row = (id: string, title: string, help: string, on: boolean, toggle: () => void) =>
    <div className="workflow-setting"><div className="workflow-setting-row">
      <div className="workflow-setting-label browser-setting-label">
        <strong id={id + "-title"}>{title}</strong><span id={id + "-help"}>{help}</span>
      </div>
      <Switch id={id} labelledBy={id + "-title"} describedBy={id + "-help"} on={on} disabled={blocked}
        stateText={nextWord(on ? "browserSettingsOn" : "browserSettingsOff")} onToggle={toggle} />
    </div></div>

  return <div className="block settings-workflow settings-browser settings-computer" id="settings-computer">
    <b>{cw("title")}</b>
    {stopControls}
    {feedback?.key !== "apps" && actionMessage}
    {row("computer-enabled", cw("enabled"), cw("intro"), settings.enabled, () => void save("enabled", { enabled: !settings.enabled }))}

    <dl className="computer-facts">
      <dt>{cw("platform")}</dt>
      <dd>{status ? supported ? cw("platformSupported", { kind: status.platform.session_kind || status.platform.platform || "—" }) : cw("platformUnsupported") : cw("unknown")}</dd>
      <dt>{cw("driver")}</dt>
      <dd>{cw(driverWord(status))}
        {status && status.driver?.state === "missing" && !status.quarantined && <button type="button" className="chip" disabled={blocked}
          onClick={() => void run("install", async () => { await api.installDriver(); return { said: cw("installed") } })}>{busy === "install" ? cw("installing") : cw("installDriver")}</button>}</dd>
    </dl>
    {machine.remote && <p className="say" id="computer-local-permissions">{cw("localOnly")}</p>}
    <dl className="computer-facts" aria-describedby={machine.remote ? "computer-local-permissions" : undefined}>
      <dt>{cw("accessibility")}</dt>
      <dd>{cw(permissionWord(status, "accessibility"))}
        {!machine.remote && permissionWord(status, "accessibility") !== "granted" && <button type="button" className="chip" disabled={blocked}
          onClick={() => void run("ax", async () => { await api.requestPermission("accessibility"); return { said: cw("permissionAsked") } })}>{cw("requestAccessibility")}</button>}</dd>
      <dt>{cw("screenRecording")}</dt>
      <dd>{cw(permissionWord(status, "screen_recording"))}
        {!machine.remote && permissionWord(status, "screen_recording") !== "granted" && <button type="button" className="chip" disabled={blocked}
          onClick={() => void run("sr", async () => { await api.requestPermission("screen_recording"); return { said: cw("permissionAsked") } })}>{cw("requestScreenRecording")}</button>}</dd>
    </dl>

    <fieldset className="computer-apps">
      <legend>{cw("apps")}</legend>
      <label><input type="radio" name="computer-app-policy" checked={settings.app_policy_mode !== "all_apps"} disabled={blocked}
        onChange={() => void save("policy", { app_policy_mode: "allowlist" })} /> {cw("allowlistOnly")}</label>
      <label><input type="radio" name="computer-app-policy" checked={settings.app_policy_mode === "all_apps"} disabled={blocked}
        onChange={() => void save("policy", { app_policy_mode: "all_apps" })} /> {cw("allApps")}</label>
      {settings.app_policy_mode === "all_apps" ? <p className="say">{cw("allAppsNote")}</p>
        : <>{settings.allowed_apps.length === 0 ? <p className="say">{cw("noApps")}</p> : <ul className="computer-app-list">
        {settings.allowed_apps.map((app) => <li key={app}><span>{app}</span>
          <button type="button" className="chip" aria-label={cw("removeApp", { app })} disabled={blocked}
            onClick={() => void save("apps", { allowed_apps: withoutApp(settings.allowed_apps, app) })}>×</button></li>)}
      </ul>}
      <form className="computer-app-add" onSubmit={(e) => { e.preventDefault(); void addApp() }}>
        <input type="text" aria-label={cw("appPlaceholder")} placeholder={cw("appPlaceholder")} value={draft} onChange={(e) => setDraft(e.target.value)} autoCapitalize="off" autoCorrect="off" spellCheck={false} />
        <button type="submit" className="chip" disabled={blocked || !draft.trim()}>{cw("addApp")}</button>
      </form>
      {feedback?.key === "apps" && actionMessage}</>}
    </fieldset>

    <fieldset className="computer-grant">
      <legend>{cw("grant")}</legend>
      <div className="computer-grant-choices">
        {GRANT_CHOICES.map((c) => <button key={c.key} type="button" className="chip" disabled={blocked}
          aria-pressed={c.key === "grantNone" ? grant.kind === "none" : undefined} onClick={() => void save("grant", c.update)}>{cw(c.key)}</button>)}
        {grant.kind !== "none" && <button type="button" className="chip" disabled={blocked} onClick={() => void save("grant", { clear_grant: true })}>{cw("grantClear")}</button>}
      </div>
      {grant.kind === "until" && <p className="say">{cw("grantUntil", { time: grant.at.toLocaleString(document.documentElement.lang || undefined, { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit" }) })}</p>}
      {grant.kind === "expired" && <p className="said bad">{cw("grantExpired")}</p>}
    </fieldset>

    {row("computer-foreground", cw("foreground"), cw("foregroundNote"), settings.allow_foreground, () => void save("foreground", { allow_foreground: !settings.allow_foreground }))}

    <ComputerAudit api={api} machine={machine} />
  </div>
}

/** The record, read again each time it is opened and on Refresh. */
function ComputerAudit({ api, machine }: { api: ComputerApi; machine: ReturnType<typeof captureComputerMachine> }) {
  const [audit, setAudit] = useState<{ rows: ComputerAuditRow[]; failed: boolean } | null>(null)
  const [auditError, setAuditError] = useState<unknown>(null)
  const [loading, setLoading] = useState(false)
  const version = useRef(0)
  const load = () => {
    if (!machine.current()) return
    const mine = ++version.current
    setLoading(true)
    setAuditError(null)
    void api.audit(50).then((r) => {
      if (!machine.current() || mine !== version.current) return
      setAudit({ rows: r.rows, failed: r.audit_write_failed })
    }, (error) => {
      if (machine.current() && mine === version.current) setAuditError(error)
    }).finally(() => {
      if (mine === version.current) setLoading(false)
    })
  }
  return <details className="computer-audit" onToggle={(e) => {
    if ((e.target as HTMLDetailsElement).open) load()
  }}>
    <summary>{cw("audit")}</summary>
    <button type="button" className="chip" disabled={loading} aria-busy={loading || undefined} onClick={load}>{cw("auditRefresh")}</button>
    {auditError ? <p className="said bad" role="alert">{cw("auditFailed", { reason: computerWhy(auditError) })}</p> : null}
    {!audit && !auditError && <p className="say" role="status">{cw("loading")}</p>}
    {audit?.failed && <p className="said bad">{cw("auditWriteFailed")}</p>}
    {audit && audit.rows.length === 0 && <p className="say">{cw("auditEmpty")}</p>}
    {audit && audit.rows.length > 0 && <ol className="computer-audit-list">{audit.rows.map((r, i) => <AuditLine key={r.time + i} row={r} />)}</ol>}
  </details>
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
