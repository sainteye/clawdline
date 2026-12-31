export const LOCAL_MACHINE = "this-mac"

// Carrier negotiation shares the machine reply channel with ordinary reads.
export const MACHINE_REPLY_SESSION = "__clawdline_machine__"
export const CARRIER_WORD = "carrier-offer"

/** The Cloud inventory marker's session id, and how many ids it may name.
 *  Every console file reads these two here; the daemon's copy is
 *  internal/domain/cloud InventorySessionID and InventoryLimit. */
export const SESSION_INVENTORY_ID = "__clawdline_inventory_v1__"
export const SESSION_INVENTORY_LIMIT = 512

export interface SessionIdentity {
  machine: string
  session: string
}

export type SessionIdentityInput =
  | string
  | {
      machine?: string | null
      session?: string | null
      id?: string | null
    }

/** Carry one lazy report selector through both the direct and current closed Cloud Board read. */
export function boardReportSelection(item: string, report: string): string {
  if (typeof item !== "string" || !item || typeof report !== "string" || !report) {
    throw new TypeError("a report selection needs non-empty item and report ids")
  }
  const value = "report:" + item + ":" + report
  if (new TextEncoder().encode(value).length > 200) {
    throw new TypeError("the report selection exceeds its transport bound")
  }
  return value
}

/** Turn the old local id, or the cloud pair, into the one identity shape. */
export function sessionIdentity(value: SessionIdentityInput, fallbackMachine?: string): SessionIdentity {
  let machine = fallbackMachine || LOCAL_MACHINE
  let session: unknown = value
  if (value && typeof value === "object") {
    machine = value.machine || machine
    session = value.session !== undefined ? value.session : value.id
  }
  if (typeof machine !== "string" || !machine || typeof session !== "string" || !session) {
    throw new TypeError("a session identity needs non-empty machine and session strings")
  }
  return { machine, session }
}

/** Stable only inside the client; unlike a slash join it cannot collide. */
export function sessionIdentityKey(value: SessionIdentityInput, fallbackMachine?: string): string {
  const identity = sessionIdentity(value, fallbackMachine)
  return identity.machine + "\u0000" + identity.session
}

/** Protocol channel segments are printable ASCII; percent encoding preserves opaque ids. */
export function channelSegment(value: string): string {
  if (typeof value !== "string" || !value) throw new TypeError("empty channel segment")
  return encodeURIComponent(value).replace(/\|/g, "%7C")
}

export function decodedChannelSegment(value: string): string {
  try {
    return decodeURIComponent(value)
  } catch {
    return value
  }
}
