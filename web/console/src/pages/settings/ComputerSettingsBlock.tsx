import { useMemo, useState } from "react"
import { useRead } from "../../reads/hooks.js"
import { captureMachineFetch } from "../../cloud/install.js"
import { computerApi, refusalCode, type ComputerAuditRow, type ComputerSettings, type ComputerSettingsUpdate, type ComputerStatus } from "../../computer/api.js"
import { cw, computerWhy } from "../../computer/words.js"
import { GRANT_CHOICES, driverWord, grantState, permissionWord, withApp, withoutApp } from "../../computer/settings-model.js"
import { Switch } from "./Switch.js"
import { nextWord } from "../../next-strings.js"
import "./workflow-settings.css"
import "./browser-settings.css"
import "../../computer/computer.css"

/**
 * Settings → Computer control (docs/computer.md): the one switch Sessions and
 * Bots both obey, driver and permission readiness, the app policy, a time
 * limit, foreground delivery, the emergency stop and the record. Every call
 * is a `/v1/computer/*` route through the machine's own fetch, so a paired
 * phone reads and changes the same settings. Permissions are only read on
 * load; a system prompt opens only from its own button.
 */
export function ComputerSettingsBlock({ shown }: { shown: boolean }) {
  const api = useMemo(() => computerApi(captureMachineFetch().fetch), [])
  const read = useRead<{ settings: ComputerSettings; status: ComputerStatus | null }>(shown ? "computer-settings" : null,
    (signal) => Promise.all([api.settings(signal), api.status(signal)]).then(([settings, status]) => ({ settings, status })))
  const settings = read.data?.settings ?? null, status = read.data?.status ?? null, readError = read.error
  const setSettings = (next: ComputerSettings) => read.replace((cur) => ({ status: cur?.status ?? null, settings: next }))
  const setStatus = (next: ComputerStatus) => { if (read.data) read.replace((cur) => ({ settings: cur?.settings ?? read.data!.settings, status: next })) }
  const [busy, setBusy] = useState<string | null>(null)
  const [said, setSaid] = useState("")
  const [draft, setDraft] = useState("")
  const [audit, setAudit] = useState<{ rows: ComputerAuditRow[]; failed: boolean } | null>(null)
  const [auditError, setAuditError] = useState<unknown>(null)

  const run = async (key: string, work: () => Promise<string | void>) => {
    if (busy) return
    setBusy(key); setSaid("")
    try {
      const done = await work()
      setSaid(done || "")
      setStatus(await api.status())
    } catch (error) {
      setSaid(refusalCode(error) === "computer_local_action_required" ? cw("localOnly") : cw("saveFailed", { reason: computerWhy(error) }))
    } finally { setBusy(null) }
  }
  const save = (key: string, update: ComputerSettingsUpdate) => run(key, async () => { setSettings(await api.saveSettings(update)) })

  if (!settings) {
    return <div className="block settings-workflow settings-browser settings-computer" id="settings-computer">
      <b>{cw("title")}</b>
      {readError
        ? <><p className="said bad" role="alert">{cw("readFailed", { reason: computerWhy(readError) })}</p>
            <button type="button" className="chip" onClick={() => void read.refresh()}>{cw("retry")}</button></>
        : <p className="say" role="status">{cw("loading")}</p>}
    </div>
  }

  const grant = grantState(settings.grant_expires_at)
  const supported = status?.platform?.supported === true
  const row = (id: string, title: string, help: string, on: boolean, toggle: () => void) =>
    <div className="workflow-setting"><div className="workflow-setting-row">
      <div className="workflow-setting-label browser-setting-label">
        <strong id={id + "-title"}>{title}</strong><span id={id + "-help"}>{help}</span>
      </div>
      <Switch id={id} labelledBy={id + "-title"} describedBy={id + "-help"} on={on} disabled={busy !== null}
        stateText={nextWord(on ? "browserSettingsOn" : "browserSettingsOff")} onToggle={toggle} />
    </div></div>

  return <div className="block settings-workflow settings-browser settings-computer" id="settings-computer" aria-busy={busy !== null}>
    <b>{cw("title")}</b>
    <p className="say">{cw("intro")}</p>
    {settings.stopped && <div className="browser-stopped" role="alert">
      <p>{cw("stoppedBanner")}</p>
      <button type="button" className="chip" disabled={busy !== null} onClick={() => void run("resume", async () => { await api.resume(); setSettings({ ...settings, stopped: false }) })}>{cw("resume")}</button>
    </div>}
    {row("computer-enabled", cw("enabled"), cw("intro"), settings.enabled, () => void save("enabled", { enabled: !settings.enabled }))}

    <dl className="computer-facts">
      <dt>{cw("platform")}</dt>
      <dd>{status ? supported ? cw("platformSupported", { kind: status.platform.session_kind || status.platform.platform || "—" }) : cw("platformUnsupported") : cw("unknown")}</dd>
      <dt>{cw("driver")}</dt>
      <dd>{cw(driverWord(status))}
        {status && (status.driver?.state === "missing" || status.quarantined) && <button type="button" className="chip" disabled={busy !== null}
          onClick={() => void run("install", async () => { await api.installDriver(); return cw("installed") })}>{busy === "install" ? cw("installing") : cw("installDriver")}</button>}</dd>
      <dt>{cw("accessibility")}</dt>
      <dd>{cw(permissionWord(status, "accessibility"))}
        {permissionWord(status, "accessibility") !== "granted" && <button type="button" className="chip" disabled={busy !== null}
          onClick={() => void run("ax", async () => { await api.requestPermission("accessibility"); return cw("permissionAsked") })}>{cw("requestAccessibility")}</button>}</dd>
      <dt>{cw("screenRecording")}</dt>
      <dd>{cw(permissionWord(status, "screen_recording"))}
        {permissionWord(status, "screen_recording") !== "granted" && <button type="button" className="chip" disabled={busy !== null}
          onClick={() => void run("sr", async () => { await api.requestPermission("screen_recording"); return cw("permissionAsked") })}>{cw("requestScreenRecording")}</button>}</dd>
    </dl>

    <fieldset className="computer-apps">
      <legend>{cw("apps")}</legend>
      <label><input type="radio" name="computer-app-policy" checked={settings.app_policy_mode !== "all_apps"} disabled={busy !== null}
        onChange={() => void save("policy", { app_policy_mode: "allowlist" })} /> {cw("allowlistOnly")}</label>
      <label><input type="radio" name="computer-app-policy" checked={settings.app_policy_mode === "all_apps"} disabled={busy !== null}
        onChange={() => void save("policy", { app_policy_mode: "all_apps" })} /> {cw("allApps")}</label>
      {settings.app_policy_mode === "all_apps" && <p className="say">{cw("allAppsNote")}</p>}
      {settings.allowed_apps.length === 0 ? <p className="say">{cw("noApps")}</p> : <ul className="computer-app-list">
        {settings.allowed_apps.map((app) => <li key={app}><span>{app}</span>
          <button type="button" className="chip" aria-label={cw("removeApp", { app })} disabled={busy !== null}
            onClick={() => void save("apps", { allowed_apps: withoutApp(settings.allowed_apps, app) })}>×</button></li>)}
      </ul>}
      <form className="computer-app-add" onSubmit={(e) => { e.preventDefault(); const next = withApp(settings.allowed_apps, draft); if (next !== settings.allowed_apps) { setDraft(""); void save("apps", { allowed_apps: next }) } }}>
        <input type="text" aria-label={cw("appPlaceholder")} placeholder={cw("appPlaceholder")} value={draft} onChange={(e) => setDraft(e.target.value)} autoCapitalize="off" autoCorrect="off" spellCheck={false} />
        <button type="submit" className="chip" disabled={busy !== null || !draft.trim()}>{cw("addApp")}</button>
      </form>
    </fieldset>

    <fieldset className="computer-grant">
      <legend>{cw("grant")}</legend>
      <div className="computer-grant-choices">
        {GRANT_CHOICES.map((c) => <button key={c.key} type="button" className="chip" disabled={busy !== null}
          aria-pressed={c.key === "grantNone" ? grant.kind === "none" : undefined} onClick={() => void save("grant", c.update)}>{cw(c.key)}</button>)}
        {grant.kind !== "none" && <button type="button" className="chip" disabled={busy !== null} onClick={() => void save("grant", { clear_grant: true })}>{cw("grantClear")}</button>}
      </div>
      {grant.kind === "until" && <p className="say">{cw("grantUntil", { time: grant.at.toLocaleString(document.documentElement.lang || undefined, { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit" }) })}</p>}
      {grant.kind === "expired" && <p className="said bad">{cw("grantExpired")}</p>}
    </fieldset>

    {row("computer-foreground", cw("foreground"), cw("foregroundNote"), settings.allow_foreground, () => void save("foreground", { allow_foreground: !settings.allow_foreground }))}

    {!settings.stopped && <div className="browser-stop-area">
      <button type="button" className="browser-stop" disabled={busy !== null}
        onClick={() => void run("stop", async () => { await api.stop(); setSettings({ ...settings, stopped: true }) })}>
        <svg viewBox="0 0 16 16" aria-hidden="true" focusable="false"><rect x="3.5" y="3.5" width="9" height="9" rx="1.5" /></svg>{cw("stop")}
      </button>
    </div>}
    <p className="said" role="status" aria-live="polite">{said}</p>

    <details className="computer-audit" onToggle={(e) => {
      if ((e.target as HTMLDetailsElement).open && !audit) api.audit(50).then((r) => { setAudit({ rows: r.rows, failed: r.audit_write_failed }); setAuditError(null) }, setAuditError)
    }}>
      <summary>{cw("audit")}</summary>
      {auditError ? <p className="said bad" role="alert">{cw("auditFailed", { reason: computerWhy(auditError) })}</p> : null}
      {!audit && !auditError && <p className="say">{cw("loading")}</p>}
      {audit?.failed && <p className="said bad">{cw("auditWriteFailed")}</p>}
      {audit && audit.rows.length === 0 && <p className="say">{cw("auditEmpty")}</p>}
      {audit && audit.rows.length > 0 && <ol className="computer-audit-list">{audit.rows.map((r, i) => <AuditLine key={r.time + i} row={r} />)}</ol>}
    </details>
  </div>
}

export function AuditLine({ row }: { row: ComputerAuditRow }) {
  const who = row.person ? cw("auditPerson") : row.actor_kind === "bot" ? cw("auditBot", { id: (row.actor_id ?? "").slice(0, 8) }) : cw("auditSession", { id: (row.actor_id ?? "").slice(0, 8) })
  const when = new Date(row.time)
  return <li className={row.outcome === "refused" ? "refused" : ""}>
    <time dateTime={row.time}>{Number.isNaN(when.getTime()) ? row.time : when.toLocaleString(document.documentElement.lang || undefined, { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit", second: "2-digit" })}</time>
    <span>{who}</span><code>{row.op}</code>{row.app && <span className="computer-audit-app">{row.app}</span>}
    {row.text_length ? <span>{cw("auditTyped", { count: row.text_length })}</span> : null}
    <span>{row.outcome === "refused" ? cw("auditRefused", { code: row.refusal_code || "—" }) : row.outcome === "completed" ? cw("auditDone") : row.outcome}</span>
  </li>
}
