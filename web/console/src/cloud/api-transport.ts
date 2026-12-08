import type { ApiTarget, ApiTransport, ApiTransportCapabilities, StreamTransport } from "@clawdline/core"
import { CARRIED, CARRY_TABLE } from "./carry.ts"
import { RelayReader, type CloudReadClient, type RelayReaderOptions } from "./relay-reader.ts"
import { RelayWriter, writeRoute, type WriteRoute } from "./relay-writer.ts"

import { relayRequestURL } from "./relay-read-helpers.ts"

const PINNED_MACHINE_READS = ["machine-usage", "api-performance", "refusal-stats"] as const
const PINNED_MACHINE_PATHS = new Set(["/v1/health", ...PINNED_MACHINE_READS.map((word) => CARRIED[word].slice(4))])

type CloudConnection = () => CloudReadClient | null
type RouteFilter = (route: WriteRoute) => boolean

function pinConnection(connection: CloudConnection): CloudConnection {
  const { account, deviceID } = connection() ?? {}
  const owner = account && deviceID ? { account, deviceID } : null
  return () => {
    if (!owner) return null
    const client = connection()
    return client?.account === owner.account && client.deviceID === owner.deviceID ? client : null
  }
}

export function relayWithWrites(machine: string, options: RelayReaderOptions, allow?: RouteFilter): RelayReader {
  const reader = new RelayReader(machine, options)
  const writer = new RelayWriter(reader.writeHost)
  reader.carryWrites({
    route(method, path) {
      const route = writeRoute(method, path)
      return route && (!allow || allow(route)) ? route : null
    },
    answer: writer.answer.bind(writer),
  })
  return reader
}

function pinnedRefusal(input: RequestInfo | URL, status: 501 | 503): Response {
  const code = status === 501 ? "cloud_not_carried" : "cloud_reconnecting"
  let computer = false
  try { computer = relayRequestURL(input).pathname.startsWith("/v1/computer/") } catch { /* Invalid URL. */ }
  if (!computer) return Response.json({ error: code }, { status })
  const error = status === 501 ? "This computer route is not carried over Clawdline Cloud."
    : "This page's own Cloud connection is renewing; the machine was not asked."
  return Response.json({ ok: false, code, error }, { status, headers: { "Cache-Control": "no-store" } })
}

export class CloudRelayTransport implements ApiTransport {
  readonly mode = "cloud"
  private attached: CloudReadClient | null = null
  private readonly reader: RelayReader
  private readonly connection: CloudConnection
  private readonly fleet?: StreamTransport
  private readonly accept?: (input: RequestInfo | URL, init?: RequestInit) => boolean

  constructor(
    reader: RelayReader,
    connection: CloudConnection,
    fleet?: StreamTransport,
    accept?: (input: RequestInfo | URL, init?: RequestInit) => boolean,
  ) {
    this.reader = reader
    this.connection = connection
    this.fleet = fleet
    this.accept = accept
  }

  async fetch(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
    if (!this.accept) return this.reader.fetch(input, init)
    if (!this.accept(input, init)) return pinnedRefusal(input, 501)
    if (!this.connectReader()) return pinnedRefusal(input, 503)
    return this.reader.fetch(input, init)
  }

  private connectReader(): CloudReadClient | null {
    const client = this.connection()
    if (client && client !== this.attached) {
      this.reader.attach(client)
      this.attached = client
    }
    return client
  }

  stream(): StreamTransport | undefined {
    return this.accept ? undefined : this.fleet ?? this.reader.stream()
  }

  capabilities(): ApiTransportCapabilities {
    return {
      mode: this.mode,
      mayWrite: () => (!this.accept || this.connectReader()?.allowWrites === true) && this.reader.mayWrite(),
      supportsLocalScreen: () => false,
      supportsLocalStorage: () => false,
      isRemote: () => true,
    }
  }

  captureTarget(): ApiTarget {
    return { fetch: this.fetch.bind(this), current: () => !this.accept || this.connection() !== null, mode: this.mode }
  }

  async forMachine(machineID: string): Promise<ApiTransport> {
    const connected = pinConnection(this.connection)
    const reader = relayWithWrites(machineID, { carry: CARRY_TABLE }, (route) =>
      route.op === "computer-read" || route.op === "computer-write" ||
      PINNED_MACHINE_READS.some((word) => route.word === word))
    // Only carry routes whose relay address comes from the pinned reader.
    // Fleet discovery and actions with their own machine address use the active transport.
    const origin = globalThis.location?.origin ?? "http://relay.invalid"
    return new CloudRelayTransport(reader, connected, undefined, (input, init) => {
      try {
        const url = relayRequestURL(input, origin)
        if (url.origin !== origin) return false
        if (PINNED_MACHINE_PATHS.has(url.pathname)) return true
        const method = (init?.method ?? (input instanceof Request ? input.method : "GET")).toUpperCase()
        const route = url.pathname.startsWith("/v1/computer/") ? writeRoute(method, url.pathname) : null
        return route?.op === "computer-read" || route?.op === "computer-write"
      } catch { return false }
    })
  }
}
