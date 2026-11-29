/**
 * How console parts that do not import each other talk: one typed channel per
 * message, defined once in `channels.ts`, and these few verbs.
 *
 * - `publish(channel, detail)` says something happened, or asks a mounted
 *   receiver to act. It returns after every listener ran.
 * - `request(ask, detail, { timeoutMs })` asks one receiver for an answer and
 *   tells `answered` from `no_listener` and `timeout`; `query` is the same
 *   question when the answer must be there before the call returns.
 * - `subscribe` / `respond` listen outside React; components use
 *   `useChannel` (`use-channel.ts`), which keeps the latest handler.
 * - A receiver that may not be mounted yet is reached through a keyed
 *   `mailbox` (`mailbox.ts`), not a delay.
 *
 * **It rides on DOM events, on purpose.** `dispatchEvent` runs every listener
 * before it returns, so an overlay opened by a press takes focus inside that
 * press, which phone keyboards and focus rules require (`overlays/events.ts`).
 * It also reports a throwing listener without stopping the others or the
 * publisher. And the channel names stay the wire: the macOS shell dispatches
 * `clawdline:config-reloaded` and `clawdline:agent-setup-changed` on `window`
 * (`shell/darwin/main.swift`), and end-to-end tests dispatch raw events. An
 * in-memory registry would have had to reproduce all three and still accept
 * those raw events. Each channel keeps the target (`document` or `window`) it
 * had before the bus, so a raw dispatcher still reaches its listeners.
 *
 * Nothing here imports React or the DOM types beyond `EventTarget`, so
 * `node --test` runs it; without a page, channels share one private target.
 */

export type ChannelTarget = "document" | "window"

interface ChannelBase {
  readonly name: string
  readonly target: ChannelTarget
}

/** A message with `D` as its detail. Callers import the channel, never its name. */
export interface Channel<D = void> extends ChannelBase {
  readonly kind: "notify"
  readonly cancelable: boolean
  /** Phantom: carries `D` for the type checker only. */
  readonly detailType?: (detail: D) => void
}

/** A question with `D` as its detail and `A` as its answer. */
export interface AskChannel<D = void, A = never> extends ChannelBase {
  readonly kind: "ask"
  readonly detailType?: (detail: D) => void
  readonly answerType?: (answer: A) => void
}

export type RequestResult<A> =
  | { status: "answered"; value: A }
  | { status: "no_listener" }
  | { status: "timeout" }
  | { status: "failed"; error: unknown }

/** A responder's reply: an answer now, one later, or `undefined` to leave the question to another. */
export type Responder<D, A> = (detail: D) => A | PromiseLike<A> | undefined

export function channel<D = void>(name: string, options: { target?: ChannelTarget; cancelable?: boolean } = {}): Channel<D> {
  return { kind: "notify", name, target: options.target ?? "document", cancelable: options.cancelable ?? false }
}

export function askChannel<D = void, A = never>(name: string, options: { target?: ChannelTarget } = {}): AskChannel<D, A> {
  return { kind: "ask", name, target: options.target ?? "document" }
}

let detached: EventTarget | null = null

/** Where a channel's events travel: its page object, or one shared private target off the page. */
export function targetOf(ch: ChannelBase): EventTarget {
  const page = (globalThis as Record<string, unknown>)[ch.target] as EventTarget | undefined
  if (page && typeof page.dispatchEvent === "function" && typeof page.addEventListener === "function") return page
  return detached ??= new EventTarget()
}

/**
 * Say `detail` on `ch`. Every listener has run when this returns. On a
 * cancelable channel, false means a listener called `preventDefault()`.
 */
export function publish<D>(ch: Channel<D>, ...args: D extends void ? [detail?: D, on?: EventTarget] : [detail: D, on?: EventTarget]): boolean {
  const [detail, on] = args
  return (on ?? targetOf(ch)).dispatchEvent(new CustomEvent(ch.name, { detail, cancelable: ch.cancelable }))
}

/** Listen on `ch` until the returned function is called. */
export function subscribe<D>(ch: Channel<D>, handler: (detail: D, event: CustomEvent<D>) => void, on?: EventTarget): () => void {
  const target = on ?? targetOf(ch)
  const listener = (event: Event) => handler((event as CustomEvent<D>).detail, event as CustomEvent<D>)
  target.addEventListener(ch.name, listener)
  return () => target.removeEventListener(ch.name, listener)
}

/** What an ask carries on the wire. The first responder to claim it answers; the rest are skipped. */
interface Envelope<D, A> {
  readonly detail: D
  taken: boolean
  claim(): Reply<A> | null
}

interface Reply<A> { answer(value: A): void; fail(error: unknown): void }

function isEnvelope(value: unknown): value is Envelope<unknown, unknown> {
  return !!value && typeof value === "object" && typeof (value as Envelope<unknown, unknown>).claim === "function"
}

function isThenable<A>(value: unknown): value is PromiseLike<A> {
  return !!value && typeof (value as PromiseLike<A>).then === "function"
}

/**
 * Answer questions on `ask` until the returned function is called. A handler
 * that returns `undefined` declines and does nothing, so another responder
 * (CloudGate on Cloud, App locally) can take the question.
 */
export function respond<D, A>(ask: AskChannel<D, A>, handler: Responder<D, A>): () => void {
  const target = targetOf(ask)
  const listener = (event: Event) => {
    const envelope = (event as CustomEvent<unknown>).detail
    if (!isEnvelope(envelope) || envelope.taken) return
    const out = handler(envelope.detail as D)
    if (out === undefined) return
    const reply = envelope.claim()
    if (!reply) return
    if (isThenable<A>(out)) out.then((value) => reply.answer(value), (error) => reply.fail(error))
    else reply.answer(out)
  }
  target.addEventListener(ask.name, listener)
  return () => target.removeEventListener(ask.name, listener)
}

/** Dispatch one ask; `settle` hears its outcome at most once. Returns whether a responder claimed it. */
function dispatchAsk<D, A>(ask: AskChannel<D, A>, detail: D, settle: (result: RequestResult<A>) => void): boolean {
  let claimed = false
  const envelope: Envelope<D, A> = {
    detail,
    taken: false,
    claim: () => {
      if (claimed) return null
      claimed = true
      envelope.taken = true
      return {
        answer: (value: A) => settle({ status: "answered", value }),
        fail: (error: unknown) => settle({ status: "failed", error }),
      }
    },
  }
  targetOf(ask).dispatchEvent(new CustomEvent(ask.name, { detail: envelope }))
  return claimed
}

/**
 * Ask one receiver and wait at most `timeoutMs` for its answer. Nobody
 * claiming the question during the dispatch is `no_listener` at once: every
 * responder decides inside the dispatch, so waiting longer would only delay
 * the same outcome.
 */
export function request<D, A>(ask: AskChannel<D, A>, ...args: D extends void ? [detail?: D, options?: { timeoutMs: number }] : [detail: D, options: { timeoutMs: number }]): Promise<RequestResult<A>> {
  const [detail, options] = args
  return new Promise((resolve) => {
    let done = false
    let timer: ReturnType<typeof setTimeout> | undefined
    const settle = (result: RequestResult<A>) => {
      if (done) return
      done = true
      if (timer !== undefined) clearTimeout(timer)
      resolve(result)
    }
    if (!dispatchAsk(ask, detail as D, settle)) settle({ status: "no_listener" })
    else if (!done) timer = setTimeout(() => settle({ status: "timeout" }), options?.timeoutMs ?? 0)
  })
}

/**
 * Ask and take the answer before returning. A responder that claims the
 * question but answers later is a `timeout` here: this caller cannot wait.
 */
export function query<D, A>(ask: AskChannel<D, A>, ...args: D extends void ? [detail?: D] : [detail: D]): RequestResult<A> {
  let result: RequestResult<A> | null = null
  const claimed = dispatchAsk(ask, args[0] as D, (r) => { result ??= r })
  return result ?? (claimed ? { status: "timeout" } : { status: "no_listener" })
}
