/**
 * The person's side of computer control (docs/computer.md): the narrow
 * `/v1/computer/*` routes, asked through the machine's own fetch so the same
 * calls reach this computer locally and a paired one through Cloud.
 *
 * A refusal keeps the daemon's code; the words for it are in words.ts.
 */

export type ComputerFetch = (input: string, init?: RequestInit) => Promise<Response>

export type ComputerActor = { kind: "session" | "bot"; id: string; display_name?: string }
export type ComputerHuman = { device_id: string; panel_id: string; control_epoch: number; controlling_since: string; lease_expires_at: string }
export type ComputerPlatform = {
  supported?: boolean; platform?: string; session_kind?: string; reason_code?: string; screen_locked?: boolean
  permissions?: { accessibility?: boolean; screen_recording?: boolean; checked_only?: boolean }
}
export type ComputerDriverKind = "agent_desktop" | "cua_driver"
export type ComputerStatus = {
  ok: boolean; platform: ComputerPlatform; driver: { kind?: ComputerDriverKind; state: string; detail?: string }
  enabled: boolean; stopped: boolean; state_error: boolean; app_policy_mode: "allowlist" | "all_apps"
  allowed_apps: number; allow_foreground: boolean; grant_expires_at?: string
  holder?: ComputerActor; human?: ComputerHuman; quarantined: boolean; waiters: number; audit_write_failed: boolean
  pending_approval?: ComputerApprovalRequest | null; approved_until?: string | null; last_view?: ComputerLastViewMeta | null
}
/** An agent action waiting for the person's pre-run approval. */
export type ComputerApprovalRequest = {
  id: string; actor_kind: "session" | "bot"; actor_id: string; actor_name: string; tool: string
  app?: string; window_id?: string; created_at: string; expires_at: string
}
/** The latest picture an agent call captured, described without the picture. */
export type ComputerLastViewMeta = { seq: number; captured_at: string; width: number; height: number; op: string; app?: string; actor_name: string }
export type ComputerApprovalDecision = "once" | "15m" | "deny"
export type ComputerPreview = { available: false } | (ComputerLastViewMeta & { available: true; media_type: string; image_base64: string })
export type ComputerSettings = {
  enabled: boolean; stopped: boolean; driver?: ComputerDriverKind; app_policy_mode: "allowlist" | "all_apps"; allowed_apps: string[]
  allow_foreground: boolean; grant_expires_at?: string; updated_at?: string
}
export type ComputerSettingsUpdate = Partial<Pick<ComputerSettings, "enabled" | "driver" | "app_policy_mode" | "allowed_apps" | "allow_foreground">> & {
  grant_duration_minutes?: number; clear_grant?: boolean
}
export type ComputerAuditRow = {
  time: string; actor_kind?: "session" | "bot"; actor_id?: string; person?: boolean; op: string; app?: string
  text_length?: number; outcome: string; refusal_code?: string
}
export type ComputerSnapshot = { image_base64: string; media_type: string; width: number; height: number; snapshot_epoch: number }

/** A refusal from a computer route, its code kept. */
export class ComputerRefusal extends Error {
  code: string
  status: number
  holderName: string
  /** What Cloud could vouch for about a write's effect: "unknown" when it may have run. */
  outcome: string
  /** The daemon's delivery detail, such as "delivery unknown" or "not delivered". */
  detail: string
  constructor(code: string, status: number, message: string, holderName = "", outcome = "", detail = "") {
    super(message || code)
    this.code = code
    this.status = status
    this.holderName = holderName
    this.outcome = outcome
    this.detail = detail
  }
}

/** The daemon's detail for a refusal whose action may or may not have reached the computer. */
export const DETAIL_DELIVERY_UNKNOWN = "delivery unknown"

/**
 * Whether an action may have run although it was not confirmed, so trying again blindly could repeat it.
 * Only Cloud's "unknown" outcome or the daemon's "delivery unknown" detail say so; a timeout or an
 * unavailable driver that was not delivered, or that the driver reported as failed, keeps its reason.
 */
export function outcomeUnknown(error: unknown): boolean {
  return error instanceof ComputerRefusal && (error.outcome === "unknown" || error.detail === DETAIL_DELIVERY_UNKNOWN)
}

export function refusalCode(error: unknown): string {
  return error instanceof ComputerRefusal ? error.code : ""
}

export type ComputerApi = ReturnType<typeof computerApi>

export function computerApi(fetchFn: ComputerFetch) {
  async function call<T>(method: "GET" | "POST", path: string, body?: unknown, signal?: AbortSignal): Promise<T> {
    let res: Response
    let parsed: Record<string, unknown> | null = null
    try {
      res = await fetchFn(path, {
        method, signal, credentials: "same-origin",
        headers: body === undefined ? undefined : { "Content-Type": "application/json" },
        body: body === undefined ? undefined : JSON.stringify(body),
      })
      const text = await res.text()
      parsed = text ? JSON.parse(text) as Record<string, unknown> : null
    } catch (cause) {
      if ((cause as Error)?.name === "AbortError") throw cause
      throw new ComputerRefusal("computer_unreachable", 0, String((cause as Error)?.message ?? cause))
    }
    if (!res.ok || parsed?.ok === false) {
      const code = typeof parsed?.code === "string" ? parsed.code : res.status === 403 ? "computer_forbidden" : "computer_failed"
      throw new ComputerRefusal(code, res.status, typeof parsed?.error === "string" ? parsed.error : "",
        typeof parsed?.holder_name === "string" ? parsed.holder_name : "", typeof parsed?.outcome === "string" ? parsed.outcome : "",
        typeof parsed?.detail === "string" ? parsed.detail : "")
    }
    return parsed as T
  }
  return {
    status: (signal?: AbortSignal) => call<ComputerStatus>("GET", "/v1/computer/status", undefined, signal),
    settings: (signal?: AbortSignal) => call<{ settings: ComputerSettings }>("GET", "/v1/computer/settings", undefined, signal).then((r) => r.settings),
    saveSettings: (update: ComputerSettingsUpdate) => call<{ settings: ComputerSettings }>("POST", "/v1/computer/settings", update).then((r) => r.settings),
    audit: (limit = 50, signal?: AbortSignal) => call<{ rows: ComputerAuditRow[]; audit_write_failed: boolean }>("GET", `/v1/computer/audit?limit=${limit}`, undefined, signal),
    stop: () => call<unknown>("POST", "/v1/computer/stop", {}),
    decideApproval: (id: string, decision: ComputerApprovalDecision) =>
      call<{ decision: ComputerApprovalDecision; approved_until?: string }>("POST", "/v1/computer/approval", { id, decision }),
    /** The daemon's cached latest agent picture; it touches neither the driver nor the lock. */
    preview: (signal?: AbortSignal) => call<ComputerPreview>("GET", "/v1/computer/preview", undefined, signal),
    /** `clearQuarantine` also resets a driver quarantined after a fault. */
    resume: (opts: { clearQuarantine?: boolean } = {}) => call<unknown>("POST", "/v1/computer/resume", opts.clearQuarantine ? { clear_quarantine: true } : {}),
    control: (action: "takeover" | "renew" | "handback", panelID: string, controlEpoch?: number) =>
      call<{ control?: ComputerHuman }>("POST", "/v1/computer/control", { action, panel_id: panelID, ...(controlEpoch ? { control_epoch: controlEpoch } : {}) }),
    snapshot: (panelID: string, signal?: AbortSignal) => call<ComputerSnapshot>("POST", "/v1/computer/person/snapshot", { panel_id: panelID }, signal),
    input: (panelID: string, controlEpoch: number, snapshotEpoch: number, tool: string, args: Record<string, unknown>) =>
      call<unknown>("POST", "/v1/computer/person/input", { panel_id: panelID, control_epoch: controlEpoch, snapshot_epoch: snapshotEpoch, tool, args }),
    requestPermission: (permission: "accessibility" | "screen_recording") => call<unknown>("POST", "/v1/computer/setup/request-permission", { permission }),
    installDriver: (driver?: ComputerDriverKind) => call<unknown>("POST", "/v1/computer/setup/install-driver", driver ? { driver } : {}),
  }
}
