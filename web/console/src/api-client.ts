import { ApiClient, LocalHttpTransport, type ApiTransport } from "@clawdline/core"
import { localFleetTransport } from "./client.js"

let networkFetch: typeof globalThis.fetch | undefined
const local = new LocalHttpTransport(() => networkFetch ?? globalThis.fetch.bind(globalThis), localFleetTransport)

export const apiClient = new ApiClient({ transport: local })
export const captureApiTarget = () => apiClient.captureTarget()
export const apiTransportCapabilities = () => apiClient.capabilities()

/** Keep existing same-origin API callers on the same transport as the typed client. */
export function installCloudTransport(transport: ApiTransport & { readonly mode: "cloud" }): void {
  apiClient.useTransport(transport)
  if (networkFetch) return
  const fetchNetwork = globalThis.fetch.bind(globalThis)
  networkFetch = fetchNetwork
  globalThis.fetch = (input, init) => {
    const href = typeof input === "string" ? input : input instanceof URL ? input.href : input.url
    let url: URL
    try {
      url = new URL(href, location.href)
    } catch {
      return fetchNetwork(input, init)
    }
    if (apiClient.isCloud() && url.origin === location.origin && url.pathname.startsWith("/v1/")) {
      return apiClient.transport().fetch(input, init)
    }
    return fetchNetwork(input, init)
  }
}
