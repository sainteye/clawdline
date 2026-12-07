import { nativeEventSourceTransport, type StreamTransport } from "./stream.ts"

export { ClawdlineClient as ApiClient } from "./client.ts"

export type ApiTransportMode = "local" | "cloud"

export interface ApiTransportCapabilities {
  readonly mode: ApiTransportMode
  mayWrite(): boolean
  supportsLocalScreen(): boolean
  supportsLocalStorage(): boolean
  isRemote(): boolean
}

export interface ApiTarget {
  fetch: typeof globalThis.fetch
  current(): boolean
  mode: ApiTransportMode
}

type RequestInfo = Parameters<typeof globalThis.fetch>[0]

export interface ApiTransport {
  readonly mode: ApiTransportMode
  fetch(input: RequestInfo | URL, init?: RequestInit): Promise<Response>
  stream(): StreamTransport | undefined
  capabilities(): ApiTransportCapabilities
  captureTarget(): ApiTarget
  forMachine?(machineID: string): Promise<ApiTransport>
}

const localCapabilities: ApiTransportCapabilities = {
  mode: "local",
  mayWrite: () => true,
  supportsLocalScreen: () => true,
  supportsLocalStorage: () => true,
  isRemote: () => false,
}

export class LocalHttpTransport implements ApiTransport {
  readonly mode = "local"
  private readonly getFetch: () => typeof globalThis.fetch
  private readonly getStream: () => StreamTransport | undefined

  constructor(
    getFetch: () => typeof globalThis.fetch = () => globalThis.fetch.bind(globalThis),
    getStream: () => StreamTransport | undefined = nativeEventSourceTransport,
  ) {
    this.getFetch = getFetch
    this.getStream = getStream
  }

  fetch(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
    return this.getFetch()(input, init)
  }

  stream(): StreamTransport | undefined {
    return this.getStream()
  }

  capabilities(): ApiTransportCapabilities {
    return localCapabilities
  }

  captureTarget(): ApiTarget {
    return { fetch: this.getFetch(), current: () => true, mode: this.mode }
  }
}
