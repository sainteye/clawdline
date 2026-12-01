import { RelayReader, type CloudReadClient } from "./relay-reader.ts"
import { CARRY_TABLE } from "./carry.ts"
import { RelayWriter, writeRoute } from "./relay-writer.ts"

/** A pinned read for inspection. Never install it as the console's active reader. */
export function dashboardFetch(machine: string, connected: () => CloudReadClient | null): typeof fetch {
  const reader = new RelayReader(machine, { carry: CARRY_TABLE })
  const words = new RelayWriter(reader.writeHost)
  reader.carryWrites({ route: (method, path) => {
    const route = writeRoute(method, path)
    return route?.word === "machine-usage" || route?.op === "api-performance" || route?.op === "refusal-stats" ? route : null
  }, answer: (route, method, url, init) => words.answer(route, method, url, init) })
  return (input, init) => {
    const client = connected()
    if (!client) {
      return Promise.resolve(new Response(JSON.stringify({ error: "cloud_disconnected" }), {
        status: 503,
        headers: { "Content-Type": "application/json" },
      }))
    }
    reader.attach(client)
    return reader.fetch(input, init)
  }
}
