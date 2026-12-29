import { useCallback, useEffect, useLayoutEffect, useRef, type RefObject } from "react"
import { FlingGuard, FLING_GAP_MS, holdReadingPlace } from "../session/history-fill.js"
import {
  pickReadingAnchor,
  resolveRestoredScrollTop,
  shouldAutoLoadEarlier,
  type EarlierReadingAnchor,
} from "./earlier-scroll"

export interface EarlierHistoryScrollOptions {
  scroll: RefObject<HTMLDivElement | null>
  /** Whether the scroll container is currently mounted and interactive. */
  active: boolean
  /** Whether an older page cursor is available. */
  hasMore: boolean
  /** Whether an earlier-page read is already in flight. */
  loading: boolean
  /** Pause automatic triggers on error, recovery, or inactive state. */
  paused: boolean
  /** Identity of the open conversation; resets gesture/fling state when switched. */
  resetKey: string
  /** Value that changes when prepended history commits to the DOM. */
  contentKey: unknown
  /** Element attribute holding a stable row identifier (e.g. "data-message-id"). */
  anchorAttr: string
  /** Starts loading the next older page. */
  onLoadEarlier: () => void
  /** Runs after the reading position has been restored synchronously in layout. */
  onRestored?: (position: { top: number; following: boolean }) => void
}

export interface EarlierHistoryScrollHandle {
  /** Snapshot the current reading anchor immediately before prepending older rows. */
  captureBeforePrepend: () => void
  /** True while a captured prepend anchor is waiting for its layout restoration. */
  hasPendingAnchor: () => boolean
}

export function scrollFollowPosition(el: HTMLDivElement): { top: number; following: boolean } {
  return { top: el.scrollTop, following: el.scrollHeight - el.scrollTop - el.clientHeight <= 1 }
}

function measureAnchor(el: HTMLDivElement | null, anchorAttr: string): EarlierReadingAnchor | null {
  if (!el) return null
  const viewportTop = el.getBoundingClientRect().top
  const nodes = el.querySelectorAll<HTMLElement>(`[${anchorAttr}]`)
  const rows: { key: string; top: number; bottom: number }[] = []
  for (const node of nodes) {
    const key = node.getAttribute(anchorAttr) ?? ""
    if (!key) continue
    const rect = node.getBoundingClientRect()
    rows.push({ key, top: rect.top, bottom: rect.bottom })
  }
  return pickReadingAnchor(el.scrollTop, el.scrollHeight, viewportTop, rows)
}

function findMatchedRowTop(el: HTMLDivElement, anchorAttr: string, key?: string): number | undefined {
  if (!key) return undefined
  const selector = `[${anchorAttr}="${CSS.escape(key)}"]`
  return el.querySelector<HTMLElement>(selector)?.getBoundingClientRect().top
}

/**
 * Automatically loads earlier conversation pages as the reader scrolls toward
 * the top, preserves their exact on-screen reading anchor before paint, and
 * absorbs leftover trackpad/touch fling momentum after the older page lands.
 */
export function useEarlierHistoryScroll(options: EarlierHistoryScrollOptions): EarlierHistoryScrollHandle {
  const { scroll, active, hasMore, loading, paused, resetKey, contentKey, anchorAttr, onLoadEarlier, onRestored } = options
  const stateRef = useRef({ hasMore, loading, paused, anchorAttr, onLoadEarlier, onRestored })
  stateRef.current = { hasMore, loading, paused, anchorAttr, onLoadEarlier, onRestored }

  const anchorRef = useRef<EarlierReadingAnchor | null>(null)
  const touchedRef = useRef(false)
  const touchingRef = useRef(false)
  const flingRef = useRef(new FlingGuard())
  const lastWheelAtRef = useRef(-Infinity)
  const flingActiveAtCaptureRef = useRef(false)
  const lastTopRef = useRef(0)

  const captureBeforePrepend = useCallback(() => {
    anchorRef.current = measureAnchor(scroll.current, stateRef.current.anchorAttr)
    flingActiveAtCaptureRef.current = performance.now() - lastWheelAtRef.current < FLING_GAP_MS
  }, [scroll])

  const hasPendingAnchor = useCallback(() => anchorRef.current !== null, [])

  useLayoutEffect(() => {
    const anchor = anchorRef.current
    const el = scroll.current
    if (!anchor || !el || !active) return
    anchorRef.current = null
    const wasFlinging = flingActiveAtCaptureRef.current
    flingActiveAtCaptureRef.current = false
    const targetTop = resolveRestoredScrollTop({
      anchor,
      currentScrollTop: el.scrollTop,
      currentScrollHeight: el.scrollHeight,
      viewportTop: el.getBoundingClientRect().top,
      matchedRowTop: findMatchedRowTop(el, stateRef.current.anchorAttr, anchor.key),
    })
    holdReadingPlace(el, targetTop, touchingRef.current)
    lastTopRef.current = el.scrollTop
    const now = performance.now()
    // React committing a 100-row prepend can itself exceed FLING_GAP_MS; if a
    // wheel fling was already in motion right before commit, prime FlingGuard
    // at restoration time so queued momentum events do not slip past the gap.
    if (wasFlinging) flingRef.current.swallow(now, true)
    flingRef.current.held(now)
    stateRef.current.onRestored?.(scrollFollowPosition(el))
  }, [contentKey, active, scroll])

  useEffect(() => {
    anchorRef.current = null
    touchedRef.current = false
    touchingRef.current = false
    flingRef.current = new FlingGuard()
    lastWheelAtRef.current = -Infinity
    flingActiveAtCaptureRef.current = false
    lastTopRef.current = scroll.current?.scrollTop ?? 0
  }, [resetKey, scroll])

  useEffect(() => {
    const el = scroll.current
    if (!el || !active) return
    lastTopRef.current = el.scrollTop

    const triggerIfReady = (forceAtTop = false) => {
      const { hasMore: more, loading: busy, paused: stop, onLoadEarlier: load } = stateRef.current
      const ready = forceAtTop
        ? more && !busy && !stop && el.clientHeight > 0 && el.scrollTop <= 1
        : shouldAutoLoadEarlier({
            scrollTop: el.scrollTop,
            lastScrollTop: lastTopRef.current,
            clientHeight: el.clientHeight,
            hasMore: more,
            loading: busy,
            paused: stop,
            userInteracted: touchedRef.current,
          })
      if (!ready) return
      touchedRef.current = false
      load()
    }

    const onTouchStart = () => {
      touchingRef.current = true
      touchedRef.current = true
      lastTopRef.current = el.scrollTop
    }
    const onPointerDown = (event: PointerEvent) => {
      touchingRef.current = event.pointerType === "touch"
      touchedRef.current = true
      lastTopRef.current = el.scrollTop
    }
    const onWheel = (event: WheelEvent) => {
      touchingRef.current = false
      const now = performance.now()
      const towardOlder = event.deltaY < 0
      if (towardOlder) lastWheelAtRef.current = now
      if (flingRef.current.swallow(now, towardOlder)) {
        event.preventDefault()
        return
      }
      if (towardOlder) {
        touchedRef.current = true
        if (el.scrollTop <= 1) triggerIfReady(true)
      }
    }
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key !== "ArrowUp" && event.key !== "PageUp" && event.key !== "Home") return
      touchedRef.current = true
      if (el.scrollTop <= 1) triggerIfReady(true)
    }
    const onScroll = () => {
      triggerIfReady(false)
      lastTopRef.current = el.scrollTop
    }

    el.addEventListener("touchstart", onTouchStart, { passive: true })
    el.addEventListener("pointerdown", onPointerDown, { passive: true })
    el.addEventListener("wheel", onWheel, { passive: false })
    el.addEventListener("keydown", onKeyDown)
    el.addEventListener("scroll", onScroll, { passive: true })
    return () => {
      el.removeEventListener("touchstart", onTouchStart)
      el.removeEventListener("pointerdown", onPointerDown)
      el.removeEventListener("wheel", onWheel)
      el.removeEventListener("keydown", onKeyDown)
      el.removeEventListener("scroll", onScroll)
    }
  }, [active, scroll, resetKey])

  return { captureBeforePrepend, hasPendingAnchor }
}
