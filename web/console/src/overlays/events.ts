import { useSyncExternalStore } from "react"
import { publish } from "../bus/bus.ts"
import { CLOSE_EXECUTION_CHANGED, GO_PAGE, OPEN_CONFIRM, OPEN_INFO, SESSION_ADDRESS } from "../bus/channels.ts"

/**
 * How the rest of the page opens an overlay, without importing the page.
 *
 * The original calls `Info.open()` and `ActionConfirm.open("end")` straight
 * from its listeners (`input/action-confirm.js`). Here the controls live in
 * components that do not own the overlays, so they announce the press on a
 * channel (`bus/channels.ts`) and `App` answers it. `publish` runs its
 * listeners before it returns, so the overlay opens and takes focus inside the
 * press — which is what keeps a phone's keyboard and focus rules on its side.
 */

/**
 * The page's address now names another Session (or none). Pages write it with
 * history.replaceState/pushState, which fire no hashchange, so a voice call
 * kept answering about the Session it started on (2026-11-13).
 */
export function sessionAddressChanged(): void {
  try { publish(SESSION_ADDRESS) } catch { /* refusal-ok: without events the call keeps its focus. */ }
}

export interface PageRequest {
  /** The page to show, by the name `Pages.knows` knows it by. */
  page: string
  /** Whether the address is written; `false` is `Pages.go(name, {hash:false})`. */
  hash?: boolean
}

export interface ConfirmRequest {
  /** "end" closes the session; any other word is a command sent into it. */
  kind: string
  /** The session; the open one when absent. */
  id?: string
  /** Where focus goes back on Cancel; the `⋯` trigger when absent. */
  opener?: HTMLElement | null
  /**
   * What the question is about, when the screen behind it does not already
   * say: the swiped row's own name. Beside the conversation, "this session" is
   * unambiguous and the title stays as it was.
   */
  subject?: string
  /**
   * Which answer the question opens with. `cancel` for a question one press
   * away from a list whose rows are pressed to *use* what they name — the rule
   * the Forget-a-machine question follows (`cloud/CloudGate.tsx`).
   */
  focus?: "cancel" | "go"
}

/** Open the Session info card for the open session (`#detail-info`, `#session-info`, `#status-line-open`). */
export function requestInfo(): void {
  publish(OPEN_INFO)
}

/**
 * Move to a page without going through the address (`Pages.go`).
 *
 * **The address is not a way to ask for a page.** `main.js` passes
 * `{hash: false}` for the Documents page and `core/pages.js` then switches the
 * page and writes nothing, and that is not a preference: writing
 * `location.hash` is a same-document navigation, which fires `popstate`, and
 * this page's `popstate` listener is the phone's back gesture
 * (`input/action-confirm.js`) — so on a phone the address write closed the
 * detail, `closeDetail` replaced the address it had just been given, and the
 * `hashchange` that followed read no page at all and went back to the list.
 * That was the ⋯ menu's "文件" doing nothing at all at 760 wide while working
 * at 900. A page a component asks for is asked for here instead.
 */
export function requestPage(request: PageRequest): void {
  publish(GO_PAGE, request)
}

/** Open the confirmation for one action (`#session-end` is `requestConfirm({ kind: "end" })`). */
export function requestConfirm(request: ConfirmRequest): void {
  publish(OPEN_CONFIRM, request)
}

/** Ask a fleet page to reselect the current execution before another close confirmation. */
export function closeExecutionChanged(id: string, kind: "end" | "archive"): void {
  publish(CLOSE_EXECUTION_CHANGED, { id, kind })
}

/**
 * Which Session the archive sheet is waiting on. Its detail is locked until
 * the archive receipt arrives, even if the terminal close appears first.
 */
let closingId: string | null = null
const watchers = new Set<() => void>()

export function setClosingId(id: string | null): void {
  if (closingId === id) return
  closingId = id
  for (const watch of watchers) watch()
}

export function getClosingId(): string | null {
  return closingId
}

export function useClosingId(): string | null {
  return useSyncExternalStore(
    (watch) => {
      watchers.add(watch)
      return () => {
        watchers.delete(watch)
      }
    },
    getClosingId,
  )
}
