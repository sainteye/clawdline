import { publish, type Channel } from "./bus.ts"

/**
 * A request for a receiver that may not be mounted yet, kept under the key
 * of the one receiver that may take it.
 *
 * The voice copilot opens a Session and then asks that Session's Snippet
 * sheet for a Playbook. Until 2026-11-29 it waited two animation frames and
 * dispatched, so the sheet of the *previous* Session could answer, or nobody
 * did (commit 951118e42). A mailbox replaces the wait:
 *
 * - only a receiver holding the matching key takes the item;
 * - an item is taken once;
 * - a newer item supersedes a waiting one, whose sender hears `superseded`;
 * - a sender that stops waiting withdraws its item.
 *
 * Leaving an item publishes `wake`, so a receiver already mounted takes it
 * at once; one that mounts later calls `take` on mount. There is one slot:
 * every current use asks one thing at a time.
 */
export interface Mailbox<K, T> {
  /** Leave `item` for `key`, replacing a waiting one. Returns a take-back that says whether it withdrew it. */
  leave(key: K, item: T, superseded: () => void): () => boolean
  /** The item waiting for `key`, without removing it; null when none is. */
  peek(key: K): T | null
  /** The item waiting for `key`, removed; null when none is. */
  take(key: K): T | null
  /** Withdraw the item waiting for `key` without invoking `superseded`. Returns true when an item was removed. */
  clear(key: K): boolean
  /** Leave the item `make` builds, and wait at most `timeoutMs` for its receiver's answer. */
  ask<A>(key: K, make: (answer: (value: A) => void) => T, options: { timeoutMs: number }): Promise<MailboxResult<A>>
}

export type MailboxResult<A> =
  | { status: "answered"; value: A }
  | { status: "superseded" }
  | { status: "timeout" }

export function mailbox<K, T>(wake: Channel<void>): Mailbox<K, T> {
  let waiting: { key: K; item: T; superseded: () => void } | null = null
  const box: Mailbox<K, T> = {
    leave(key, item, superseded) {
      const previous = waiting
      const mine = { key, item, superseded }
      waiting = mine
      previous?.superseded()
      publish(wake)
      return () => {
        if (waiting !== mine) return false
        waiting = null
        return true
      }
    },
    peek(key) {
      if (!waiting || waiting.key !== key) return null
      return waiting.item
    },
    take(key) {
      if (!waiting || waiting.key !== key) return null
      const { item } = waiting
      waiting = null
      return item
    },
    clear(key) {
      if (!waiting || waiting.key !== key) return false
      waiting = null
      return true
    },
    ask<A>(key: K, make: (answer: (value: A) => void) => T, options: { timeoutMs: number }) {
      return new Promise<MailboxResult<A>>((resolve) => {
        let done = false
        const finish = (result: MailboxResult<A>) => {
          if (done) return
          done = true
          clearTimeout(timer)
          resolve(result)
        }
        // The timer exists before the item is left: a mounted receiver takes it inside `leave`.
        const timer = setTimeout(() => { takeBack(); finish({ status: "timeout" }) }, options.timeoutMs)
        const takeBack = box.leave(key, make((value) => finish({ status: "answered", value })), () => finish({ status: "superseded" }))
      })
    },
  }
  return box
}
