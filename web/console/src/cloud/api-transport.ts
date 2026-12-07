import type { ApiTarget, ApiTransport, ApiTransportCapabilities, StreamTransport } from "@clawdline/core"
import { CARRIED, CARRY_TABLE } from "./carry.ts"
import { RelayReader, type CloudReadClient, type RelayReaderOptions } from "./relay-reader.ts"
import { RelayWriter, writeRoute, type WriteRoute } from "./relay-writer.ts"

import { relayRequestURL } from "./relay-read-helpers.ts"

const PINNED_MACHINE_READS = ["machine-usage", "api-performance", "refusal-stats"] as const
const PINNED_MACHINE_PATHS = new Set(["/v1/health", ...PINNED_MACHINE_READS.map((word) => CARRIED[word].slice(4))])

type CloudConnection = () => CloudReadClient | null
type RouteFilter = (route: WriteRoute) => boolean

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

export class CloudRelayTransport implements ApiTransport {
  readonly mode = "cloud"
  private attached: CloudReadClient | null = null
  private readonly reader: RelayReader
  private readonly connection: CloudConnection
  private readonly fleet?: StreamTransport
  private readonly accept?: (input: RequestInfo | URL) => boolean

  constructor(
    reader: RelayReader,
    connection: CloudConnection,
    fleet?: StreamTransport,
    accept?: (input: RequestInfo | URL) => boolean,
  ) {
    this.reader = reader
    this.connection = connection
    this.fleet = fleet
    this.accept = accept
  }

  async fetch(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
    if (!this.accept) return this.reader.fetch(input, init)
    if (!this.accept(input)) return Response.json({ error: "cloud_not_carried" }, { status: 501 })
    const client = this.connection()
    if (!client) return Response.json({ error: "cloud_reconnecting" }, { status: 503 })
    if (client !== this.attached) {
      this.reader.attach(client)
      this.attached = client
    }
    return this.reader.fetch(input, init)
  }

  stream(): StreamTransport | undefined {
    return this.accept ? undefined : this.fleet ?? this.reader.stream()
  }

  capabilities(): ApiTransportCapabilities {
    return {
      mode: this.mode,
      mayWrite: () => this.accept ? this.connection()?.allowWrites === true : this.reader.mayWrite(),
      supportsLocalScreen: () => false,
      supportsLocalStorage: () => false,
      isRemote: () => true,
    }
  }

  captureTarget(): ApiTarget {
    return { fetch: this.fetch.bind(this), current: () => !this.accept || this.connection() !== null, mode: this.mode }
  }

  async forMachine(machineID: string): Promise<ApiTransport> {
    const initial = this.connection()
    let owner = initial?.deviceID ? initial : null
    const connected = () => {
      const client = this.connection()
      if (!client?.deviceID || (owner && (owner.deviceID !== client.deviceID || owner.account !== client.account))) return null
      owner ??= client
      return client
    }
    const reader = relayWithWrites(machineID, { carry: CARRY_TABLE }, (route) =>
      route.op === "computer-read" || route.op === "computer-write" ||
      PINNED_MACHINE_READS.some((word) => route.word === word))
    // Only carry routes whose relay address comes from the pinned reader.
    // Fleet discovery and actions with their own machine address use the active transport.
    const origin = globalThis.location?.origin ?? "http://relay.invalid"
    return new CloudRelayTransport(reader, connected, undefined, (input) => {
      try {
        const url = relayRequestURL(input, origin)
        return url.origin === origin && (url.pathname.startsWith("/v1/computer/") || PINNED_MACHINE_PATHS.has(url.pathname))
      } catch { return false }
    })
  }
}
