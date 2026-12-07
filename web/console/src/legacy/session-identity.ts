// Strict TypeScript session & machine identity helpers migrated from
// legacy/js/session/selection.js and legacy/js/view/derive.js (byId/bySessionId),
// accepting explicit fleet arrays and copy tables with zero global S access.

export const LOCAL_SESSION_MACHINE = "this-mac"

export type MachineKind = "mac" | "linux-aws" | "linux" | "unknown"

export interface MachinePresentationCopy {
  readonly webMachineThisMac?: string
  readonly webStartMachine?: string
  readonly webMachineMac?: string
  readonly webMachineLinuxAWS?: string
  readonly webMachineLinux?: string
}

export interface MachinePresentation {
  readonly id: string
  readonly name: string
  readonly platform: string | null
  readonly provider: string | null
  readonly kind: MachineKind
  readonly label: string
}

export interface SessionRoute {
  readonly machine: string
  readonly session: string
}

export interface SessionSelectionIdentity {
  readonly key: string
  readonly rowId: string
  readonly machine: string
  readonly session: string
  readonly conversation: string | null
  readonly route: SessionRoute
}

export interface SessionIdentityRow {
  readonly id?: string | null
  readonly session?: string | null
  readonly sessionId?: string | null
  readonly machine?: string | null
  readonly identity?: {
    readonly machine?: string | null
    readonly session?: string | null
  } | null
}

function nonempty(value: unknown): string | null {
  return typeof value === "string" && value.length > 0 ? value : null
}

function normalized(value: unknown): string | null {
  return nonempty(value) ? (value as string).trim().toLowerCase().slice(0, 32) : null
}

function displayName(value: unknown): string | null {
  if (!nonempty(value)) return null
  const clean = (value as string)
    .replace(/[\u0000-\u001f\u007f\u061c\u200b-\u200f\u202a-\u202e\u2060-\u206f\ufeff]/g, " ")
    .replace(/\s+/g, " ")
    .trim()
  return clean ? Array.from(clean).slice(0, 80).join("") : null
}

export function machineShortID(id: unknown): string {
  const shown = displayName(id) || "machine"
  return Array.from(shown).slice(-8).join("")
}

interface MachineLike {
  readonly machine?: unknown
  readonly id?: unknown
  readonly identity?: { readonly machine?: unknown } | null
  readonly machineInfo?: Record<string, unknown> | null
  readonly machine_info?: Record<string, unknown> | null
  readonly machineDescriptor?: Record<string, unknown> | null
  readonly machineName?: unknown
  readonly machine_name?: unknown
  readonly name?: unknown
  readonly machinePlatform?: unknown
  readonly machine_platform?: unknown
  readonly platform?: unknown
  readonly cloudProvider?: unknown
  readonly cloud_provider?: unknown
  readonly provider?: unknown
}

/**
 * Human-facing presentation of an authenticated machine identity.
 * Platform and provider labels are shown only when explicitly provided.
 */
export function machinePresentation(
  rawValue: unknown,
  copy?: MachinePresentationCopy,
): MachinePresentation {
  const value: MachineLike =
    typeof rawValue === "string"
      ? { machine: rawValue }
      : rawValue && typeof rawValue === "object"
        ? (rawValue as MachineLike)
        : {}
  const info = value.machineInfo || value.machine_info || value.machineDescriptor || {}
  const id =
    nonempty(value.machine) ||
    nonempty(value.id) ||
    nonempty(value.identity?.machine) ||
    "unknown-machine"
  const named =
    displayName(value.machineName) ||
    displayName(value.machine_name) ||
    displayName(value.name) ||
    displayName(info.name)
  const name =
    named ||
    (id === LOCAL_SESSION_MACHINE
      ? displayName(copy?.webMachineThisMac)
      : (displayName(copy?.webStartMachine) || "Machine") + " · " + machineShortID(id)) ||
    "unknown-machine"
  const platform =
    normalized(value.machinePlatform) ||
    normalized(value.machine_platform) ||
    normalized(value.platform) ||
    normalized(info.platform) ||
    (id === LOCAL_SESSION_MACHINE ? "macos" : null)
  const provider =
    normalized(value.cloudProvider) ||
    normalized(value.cloud_provider) ||
    normalized(value.provider) ||
    normalized(info.provider)
  const kind: MachineKind =
    platform === "darwin" || platform === "macos"
      ? "mac"
      : platform === "linux" && provider === "aws"
        ? "linux-aws"
        : platform === "linux"
          ? "linux"
          : "unknown"
  const prefix =
    kind === "mac"
      ? displayName(copy?.webMachineMac)
      : kind === "linux-aws"
        ? displayName(copy?.webMachineLinuxAWS)
        : kind === "linux"
          ? displayName(copy?.webMachineLinux)
          : ""
  return Object.freeze({
    id,
    name,
    platform,
    provider,
    kind,
    label: prefix ? prefix + " · " + name : name,
  })
}

/** Disambiguate duplicate machine display names across an explicit fleet list. */
export function machinePresentationForFleet(
  value: unknown,
  rows: readonly unknown[] | null | undefined,
  copy?: MachinePresentationCopy,
): MachinePresentation {
  const presented = machinePresentation(value, copy)
  const list = Array.isArray(rows) ? rows : []
  const ids = Array.from(
    new Set(
      list
        .map((row) => {
          const other = machinePresentation(row, copy)
          return other.label === presented.label ? other.id : null
        })
        .filter((id): id is string => typeof id === "string" && id.length > 0),
    ),
  ).sort()
  if (ids.length < 2) return presented
  let short = machineShortID(presented.id)
  const collisions = ids.filter((id) => machineShortID(id) === short)
  if (collisions.length > 1) {
    short += "-" + (collisions.indexOf(presented.id) + 1)
  }
  return Object.freeze({
    ...presented,
    label: presented.label + " · " + short,
  })
}

function mintedSelectionIdentity(value: unknown): SessionSelectionIdentity | null {
  if (!value || typeof value !== "object" || Array.isArray(value)) return null
  const candidate = value as Record<string, unknown>
  const route = candidate.route as Record<string, unknown> | null | undefined
  if (
    typeof candidate.key === "string" &&
    candidate.key &&
    typeof candidate.rowId === "string" &&
    candidate.rowId &&
    typeof candidate.machine === "string" &&
    candidate.machine &&
    typeof candidate.session === "string" &&
    candidate.session &&
    (candidate.conversation === null || typeof candidate.conversation === "string") &&
    !!route &&
    typeof route === "object" &&
    !Array.isArray(route) &&
    route.machine === candidate.machine &&
    route.session === candidate.session
  ) {
    return candidate as unknown as SessionSelectionIdentity
  }
  return null
}

/** Closed, immutable identity used for selection and stale-response checks. */
export function sessionSelectionIdentity(
  row: unknown,
  fallbackMachine?: string | null,
): SessionSelectionIdentity | null {
  const minted = mintedSelectionIdentity(row)
  if (minted) return minted
  if (!row || typeof row !== "object" || Array.isArray(row)) return null
  const r = row as SessionIdentityRow
  const carried = r.identity && typeof r.identity === "object" ? r.identity : null
  const machine =
    nonempty(carried?.machine) ||
    nonempty(r.machine) ||
    nonempty(fallbackMachine) ||
    LOCAL_SESSION_MACHINE
  const routeSession = nonempty(carried?.session) || nonempty(r.session) || nonempty(r.id)
  const rowId = nonempty(r.id) || routeSession
  if (!machine || !routeSession || !rowId) return null
  const conversation = nonempty(r.sessionId)
  const key = JSON.stringify([rowId, machine, conversation || null])
  return Object.freeze({
    key,
    rowId,
    machine,
    session: routeSession,
    conversation,
    route: Object.freeze({ machine, session: routeSession }),
  })
}

export function sessionSelectionKey(row: unknown, fallbackMachine?: string | null): string | null {
  const identity = sessionSelectionIdentity(row, fallbackMachine)
  return identity ? identity.key : null
}

/**
 * Pure fleet lookup by selection identity, selection key, or unique bare id.
 * Duplicate bare ids return null rather than guessing across machines.
 */
export function findSessionById<T extends SessionIdentityRow>(
  id: string | SessionSelectionIdentity | null | undefined,
  sessions: readonly T[] | null | undefined,
): T | null {
  if (!id || !Array.isArray(sessions)) return null
  if (typeof id === "object") {
    const explicit = sessionSelectionKey(id)
    if (!explicit) return null
    return sessions.find((row) => sessionSelectionKey(row) === explicit) ?? null
  }
  const exact = sessions.filter((row) => sessionSelectionKey(row) === id)
  if (exact.length === 1) return exact[0]
  const bare = sessions.filter((row) => row.id === id)
  if (bare.length === 1) return bare[0]
  return null
}

/** Pure lookup of the open session writing to a given provider conversation id. */
export function findSessionByConversationId<T extends SessionIdentityRow>(
  conversationId: string | null | undefined,
  sessions: readonly T[] | null | undefined,
): T | null {
  if (!conversationId || !Array.isArray(sessions)) return null
  for (const row of sessions) {
    if (row.sessionId === conversationId) return row
  }
  return null
}
