// Pure formatting helpers migrated from legacy/js/core/{esc,util}.js with
// explicit copy and clock inputs so callers never rely on implicit globals.

export interface ClockCopy {
  readonly webJustNow?: string
  readonly webMinutesAgo?: string
}

/** Escape arbitrary values for safe HTML text and attribute interpolation. */
export function escapeHTML(value: unknown): string {
  return String(value == null ? "" : value)
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;")
    .replace(/'/g, "&#39;")
}

/** Escape attribute characters matching derive.js's attr() semantics. */
export function escapeAttr(value: unknown): string {
  return String(value == null ? "" : value).replace(/[&<>"]/g, (ch) => {
    switch (ch) {
      case "&":
        return "&amp;"
      case "<":
        return "&lt;"
      case ">":
        return "&gt;"
      case '"':
        return "&quot;"
      default:
        return ch
    }
  })
}

/** Format a template string by replacing `{key}` placeholders, preserving unknown keys. */
export function fillTemplate(
  template: string | undefined,
  holes: Readonly<Record<string, unknown>>,
): string {
  return String(template ?? "").replace(/\{(\w+)\}/g, (match: string, key: string) =>
    key in holes && holes[key] != null ? String(holes[key]) : match,
  )
}

/** Shorten a working directory path to fit a list row while preserving its tail. */
export function shortPath(path: string | undefined | null): string {
  if (!path) return ""
  let shortened = path.replace(/^\/Users\/[^/]+/, "~").replace(/^\/home\/[^/]+/, "~")
  const parts = shortened.split("/")
  if (parts.length > 4) {
    shortened = "…/" + parts.slice(-3).join("/")
  }
  return shortened
}

/**
 * Pull a project's hex accent colour 32% toward the text ink (#e8e6e3) so
 * project marks stay distinct while waiting rows retain full accent volume.
 */
export function accentTint(hex: string | undefined | null): string {
  const match = /^#([0-9a-fA-F]{6})$/.exec(hex || "")
  if (!match) return ""
  const n = parseInt(match[1], 16)
  const ink = [0xe8, 0xe6, 0xe3] as const
  const mix = 0.32
  const channels = [(n >> 16) & 255, (n >> 8) & 255, n & 255].map((c, i) =>
    Math.round(c + (ink[i] - c) * mix),
  )
  return "rgb(" + channels.join(",") + ")"
}

/** Format a Unix timestamp (seconds) relative to nowMs or as HH:MM. */
export function clockOf(
  unix: number | undefined | null,
  copy: ClockCopy,
  nowMs: number = Date.now(),
): string {
  if (!unix) return ""
  const d = new Date(unix * 1000)
  const age = nowMs / 1000 - unix
  if (age < 60) return copy.webJustNow ?? ""
  if (age < 3600) return fillTemplate(copy.webMinutesAgo, { n: Math.round(age / 60) })
  const h = d.getHours()
  const m = d.getMinutes()
  return (h < 10 ? "0" : "") + h + ":" + (m < 10 ? "0" : "") + m
}

export function uuid(): string {
  if (window.crypto && window.crypto.randomUUID) return window.crypto.randomUUID()
  return "xxxxxxxx-xxxx-4xxx-yxxx-xxxxxxxxxxxx".replace(/[xy]/g, (digit) => {
    const random = Math.random() * 16 | 0
    return (digit === "x" ? random : (random & 0x3 | 0x8)).toString(16)
  })
}
