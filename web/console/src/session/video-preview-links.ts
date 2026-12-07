import { documentLocatorFromHash, isVideoPath, type DocumentLocator } from "../pages/documents/document-links.ts"

export function videoLocatorFromHash(hash: string): DocumentLocator | null {
  const locator = documentLocatorFromHash(hash)
  return locator && isVideoPath(locator.path) ? locator : null
}

/** Only a complete, same-origin publication locator can open this player. */
export function videoLocatorFromLink(href: string, base: string): DocumentLocator | null {
  try {
    const url = new URL(href, base), here = new URL(base)
    if (url.origin !== here.origin || url.pathname !== "/" || url.search || url.username || url.password) return null
    return videoLocatorFromHash(url.hash)
  } catch { return null }
}
