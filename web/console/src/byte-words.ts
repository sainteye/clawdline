import { currentCatalogTag } from "./catalog.ts"

/** A byte count as a person reads it: 8 MB, 1.2 MB, 290 KB — one decimal below ten, digits in the
 * person's language. Never a raw byte count above 1 KB. */
export function byteWords(n: number): string {
  const units = ["B", "KB", "MB", "GB", "TB"]
  let value = Number.isFinite(n) && n > 0 ? n : 0
  let unit = 0
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024
    unit++
  }
  // 1023.6 KB would round to "1,024 KB"; carry it into the next unit instead.
  if (unit < units.length - 1 && Math.round(value) >= 1024) {
    value /= 1024
    unit++
  }
  const digits = unit > 0 && value < 10 ? 1 : 0
  return new Intl.NumberFormat(currentCatalogTag(), { maximumFractionDigits: digits }).format(value) + " " + units[unit]
}
