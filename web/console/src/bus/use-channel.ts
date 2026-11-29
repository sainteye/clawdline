import { useEffect, useRef } from "react"
import { respond, subscribe, type AskChannel, type Channel, type Responder } from "./bus.ts"

/**
 * The one way a component listens on a channel (`bus.ts`). It subscribes once
 * per channel, after commit as an effect always did, and calls the handler
 * from the latest render, so a handler that reads props or state needs no
 * dependency list and no ref of its own. On an ask channel the handler is a
 * responder: return the answer (or a promise of it), or `undefined` to leave
 * the question to another responder.
 */
export function useChannel<D>(ch: Channel<D>, handler: (detail: D, event: CustomEvent<D>) => void): void
export function useChannel<D, A>(ch: AskChannel<D, A>, handler: Responder<D, A>): void
export function useChannel<D, A>(ch: Channel<D> | AskChannel<D, A>, handler: ((detail: D, event: CustomEvent<D>) => void) | Responder<D, A>): void {
  const latest = useRef(handler)
  latest.current = handler
  useEffect(() => {
    if (ch.kind === "ask") return respond(ch, (detail) => (latest.current as Responder<D, A>)(detail))
    return subscribe(ch, (detail, event) => { (latest.current as (detail: D, event: CustomEvent<D>) => void)(detail, event) })
  }, [ch])
}
