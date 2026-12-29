export interface EarlierReadingAnchor {
  /** Scroll offset before prepending the older page. */
  top: number
  /** Scrollable height before prepending the older page. */
  height: number
  /** Attribute value of the first visible row before prepending, when present. */
  key?: string
  /** Distance from the scroll container's top edge to that row's top edge. */
  offset?: number
}

export interface VisibleAnchorRow {
  key: string
  top: number
  bottom: number
}

/**
 * Distance from the top edge where older messages begin loading automatically,
 * matching the Session transcript's three-quarter viewport lookahead.
 */
export function earlierLoadThreshold(clientHeight: number): number {
  return clientHeight > 0 ? clientHeight * 0.75 : 0
}

/**
 * Whether scrolling to `scrollTop` inside a viewport of `clientHeight` should
 * trigger an automatic earlier-history read.
 */
export function shouldAutoLoadEarlier(metrics: {
  scrollTop: number
  lastScrollTop: number
  clientHeight: number
  hasMore: boolean
  loading: boolean
  paused: boolean
  userInteracted: boolean
}): boolean {
  if (!metrics.hasMore || metrics.loading || metrics.paused || !metrics.userInteracted) return false
  if (metrics.clientHeight <= 0) return false
  const movingTowardOlder = metrics.scrollTop < metrics.lastScrollTop || metrics.scrollTop <= 1
  return movingTowardOlder && metrics.scrollTop <= earlierLoadThreshold(metrics.clientHeight)
}

/**
 * Picks the first row whose bottom edge is below the viewport top so prepending
 * older items above keeps that exact row at the same on-screen Y coordinate.
 */
export function pickReadingAnchor(
  scrollTop: number,
  scrollHeight: number,
  viewportTop: number,
  rows: readonly VisibleAnchorRow[],
): EarlierReadingAnchor {
  const first = rows.find((row) => row.key !== "" && row.bottom > viewportTop)
  if (!first) return { top: scrollTop, height: scrollHeight }
  return {
    top: scrollTop,
    height: scrollHeight,
    key: first.key,
    offset: first.top - viewportTop,
  }
}

/**
 * Computes the restored `scrollTop` after an older page lands above the reader.
 * Anchors the previously visible row when available (immune to height changes
 * below the viewport or disappearing top controls), and falls back to the total
 * height delta when the row is absent or the container bounced above zero.
 */
export function resolveRestoredScrollTop(input: {
  anchor: EarlierReadingAnchor
  currentScrollTop: number
  currentScrollHeight: number
  viewportTop: number
  matchedRowTop?: number
}): number {
  if (input.anchor.top >= 0 && input.anchor.offset !== undefined && input.matchedRowTop !== undefined) {
    const delta = input.matchedRowTop - input.viewportTop - input.anchor.offset
    return Math.max(0, input.currentScrollTop + delta)
  }
  const baseTop = Math.max(0, input.anchor.top)
  return Math.max(0, baseTop + input.currentScrollHeight - input.anchor.height)
}
