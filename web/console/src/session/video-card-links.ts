import { videoLocatorFromLink } from "./video-preview-links.ts"
import { documentHash, type DocumentLocator } from "../pages/documents/document-links.ts"

/** Read only anchors produced by the escaped Markdown renderer, never code spans. */
export function videoCardsInMarkup(markup: string, base: string): { href: string; locator: DocumentLocator }[] {
  const seen = new Set<string>(), cards = []
  for (const match of markup.matchAll(/<a\s+href="([^"]+)"/g)) {
    const href = match[1].replace(/&(amp|quot|#39|lt|gt);/g, (_, entity: string) =>
      ({ amp: "&", quot: '"', "#39": "'", lt: "<", gt: ">" })[entity]!)
    const locator = videoLocatorFromLink(href, base)
    if (!locator) continue
    const canonical = new URL("/" + documentHash(locator), base).href
    if (seen.has(canonical)) continue
    seen.add(canonical); cards.push({ href: canonical, locator })
  }
  return cards
}
