/*
 * One page-wide signal that a Board item changed through this page.
 *
 * A Session's to-do fold opens its items in the Board's card. Completing one
 * there left the fold showing it as unfinished until its fifteen-second
 * refresh, a focus change, or a reload. The Board says so here after every
 * action the machine accepted, and the fold asks again at once.
 *
 * This file imports only the bus, so a test can run it as it is.
 */

import { publish, subscribe } from "../../bus/bus.ts"
import { WORK_ITEM_CHANGED } from "../../bus/channels.ts"

/** Say that an item changed. Only after the machine accepted the change. */
export function announceWorkItemChanged(target?: EventTarget): void {
  publish(WORK_ITEM_CHANGED, undefined, target)
}

/** Run `changed` whenever an item changed through this page. Returns the stop. */
export function onWorkItemChanged(changed: () => void, target?: EventTarget): () => void {
  return subscribe(WORK_ITEM_CHANGED, () => changed(), target)
}
