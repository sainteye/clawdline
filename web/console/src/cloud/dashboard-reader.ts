import type { CloudReadClient } from "./relay-reader.ts"
import { CARRY_TABLE } from "./carry.ts"
import { relayWithWrites } from "./api-transport.ts"

/** A pinned read for inspection. Never install it as the console's active reader. */
export function dashboardFetch(machine: string, connected: () => CloudReadClient | null): typeof fetch {
  const reader = relayWithWrites(machine, { carry: CARRY_TABLE },
    (route) => route.word === "machine-usage" || route.op === "api-performance" || route.op === "refusal-stats")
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
