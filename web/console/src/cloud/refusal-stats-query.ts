export function machineHistoryCloudFields(
  op: "api-performance" | "refusal-stats",
  searchParams: URLSearchParams,
): { fields: Record<string, unknown> } | { error: string } {
  if (op === "api-performance") {
    const fields: Record<string, unknown> = { hours: "1" }
    const seen = new Set<string>()
    for (const [key, value] of searchParams) {
      if (seen.has(key) || (key !== "hours" && key !== "until")) {
        return { error: "API history accepts one hours and one until value." }
      }
      seen.add(key)
      if (key === "hours") {
        if (!["1", "6", "24", "168"].includes(value)) return { error: "API history accepts hours=1, 6, 24 or 168." }
        fields.hours = value
      } else {
        if (!/^\d+$/.test(value) || !Number.isSafeInteger(Number(value))) {
          return { error: "API history needs a Unix millisecond end." }
        }
        fields.until = Number(value)
      }
    }
    return { fields }
  }
  const fields: Record<string, unknown> = { hours: "24" }
  const seen = new Set<string>()
  for (const [key, value] of searchParams) {
    if (seen.has(key) || !["hours", "source", "kind", "recent_limit"].includes(key)) {
      return { error: "Refusal statistics accept hours, source, kind and recent_limit." }
    }
    seen.add(key)
    if (key === "hours") {
      if (!["1", "6", "24", "168", "720"].includes(value)) {
        return { error: "Refusal statistics accept hours=1, 6, 24, 168 or 720." }
      }
      fields.hours = value
    } else if (key === "source") {
      if (!["http", "bot_tool", "cloud"].includes(value)) {
        return { error: "Refusal statistics accept source=http, bot_tool or cloud." }
      }
      fields.source = value
    } else if (key === "kind") {
      if (!["permission_denied", "error"].includes(value)) {
        return { error: "Refusal statistics accept kind=permission_denied or error." }
      }
      fields.kind = value
    } else {
      if (!/^\d+$/.test(value) || Number(value) < 1 || Number(value) > 200) {
        return { error: "Refusal statistics accept recent_limit 1..200." }
      }
      fields.recent_limit = Number(value)
    }
  }
  return { fields }
}
