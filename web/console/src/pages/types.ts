import type { ComponentType } from "react"

/**
 * A page this console can show, wired into `pages/catalog.ts` as a lazy chunk.
 *
 * Each `pages/*.tsx` exports `page` alongside its entry in `pages/catalog.ts`
 * (checked by `tools/check-web-code-shape.mjs`), keeping page metadata in the
 * initial shell while deferring the page's implementation bundle until visited.
 *
 * `id` is the original's page name (`#page=<id>`, `data-page-to`), and a page
 * that registers here makes its drawer item enabled unless it explicitly has
 * no drawer entry.
 */
export interface PageMeta {
  id: string
  /** False when this page has an address but is entered through another page. */
  drawer?: boolean
  /**
   * The lowest daemon route level (`api_level` in `/v1/health`,
   * api/v1/routes.json) this page's routes need. A machine that reports a
   * lower level gets the drawer entry disabled with the needs-update word
   * (`pageNeedsUpdate`); one that reports no level is offered the page, and
   * its 501 `not_implemented` speaks for it (docs/updates.md).
   */
  requiresApiLevel?: number
}

export interface PageModule extends PageMeta {
  /** The page's root element, as the original's `section.page`. */
  Component: ComponentType<{ shown: boolean }>
}
