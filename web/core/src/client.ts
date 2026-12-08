import type {
  ActionResult,
  ArchiveAnswer,
  ArchivedSessions,
  BoardSnapshot,
  BoardWriteResult,
  CoordinatorSnapshot,
  DispatchRequest,
  DispatchResult,
  Health,
  NativeTerminalFrame,
  NativeTerminalInput,
  Inventory,
  ObligationList,
  ScheduleList,
  ScheduleRequest,
  ScheduleSaved,
  RestoreArchivedAnswer,
  SessionsSnapshot,
  SessionTitleReply,
  SettleResult,
  TranscriptPage,
} from "@clawdline/contract"
import { LocalHttpTransport, type ApiTarget, type ApiTransport, type ApiTransportCapabilities } from "./api-client.ts"
import { RefusalError, TransportError, isRefusal } from "./refusal.ts"
import { routes, sessionRoutes } from "./routes.ts"

function lifecycleActionHeaders(request?: string): Record<string, string> {
  if (request?.trim()) return { "Idempotency-Key": request }
  const bytes = globalThis.crypto.getRandomValues(new Uint8Array(16))
  const key = Array.from(bytes, (byte) => byte.toString(16).padStart(2, "0")).join("")
  return { "Idempotency-Key": "web-" + key }
}

/**
 * What this package needs from its host. `fetch` is the whole list, and both a
 * browser and React Native have it, which is why the client works on either
 * without a platform branch.
 */
export interface ClientOptions {
  baseUrl?: string
  fetch?: typeof globalThis.fetch
  transport?: ApiTransport
  /** Milliseconds before a request is abandoned. A hung read is a failure. */
  timeoutMs?: number
}

export class ClawdlineClient {
  private readonly baseUrl: string
  private activeTransport: ApiTransport
  private transportRevision = 0
  private readonly timeoutMs: number

  constructor(opts: ClientOptions = {}) {
    this.baseUrl = (opts.baseUrl ?? "").replace(/\/+$/, "")
    this.activeTransport = opts.transport ?? this.localTransport(opts.fetch)
    this.timeoutMs = opts.timeoutMs ?? 10_000
  }

  private localTransport(fetcher = globalThis.fetch.bind(globalThis)): ApiTransport {
    return new LocalHttpTransport(() => fetcher)
  }

  useTransport(transport: ApiTransport): void {
    if (this.activeTransport === transport) return
    this.activeTransport = transport
    this.transportRevision += 1
  }

  transport(): ApiTransport {
    return this.activeTransport
  }

  capabilities(): ApiTransportCapabilities {
    return this.activeTransport.capabilities()
  }

  captureTarget(): ApiTarget {
    const revision = this.transportRevision
    const target = this.activeTransport.captureTarget()
    return { ...target, current: () => revision === this.transportRevision && target.current() }
  }

  async forMachine(machineID: string): Promise<ApiTransport> {
    const transport = this.activeTransport
    if (transport.forMachine) return transport.forMachine(machineID)
    if (transport.mode === "local") return transport
    throw new Error("This transport cannot select another machine")
  }

  isCloud(): boolean {
    return this.activeTransport.mode === "cloud"
  }

  url(path: string): string {
    return `${this.baseUrl}${path}`
  }

  providerQuotas(refresh = false): Promise<import("@clawdline/contract").ProviderQuotaSnapshot> {
    return this.get(refresh ? "/v1/provider-quotas/refresh" : "/v1/provider-quotas")
  }

  health(): Promise<Health> {
    return this.get(routes.health)
  }
  sessions(initial = false): Promise<SessionsSnapshot> {
    return this.get(routes.sessions, initial ? { "X-Clawdline-Initial-Read": "1" } : undefined)
  }
  inventory(): Promise<Inventory> {
    return this.get(routes.inventory)
  }
  obligations(): Promise<ObligationList> {
    return this.get(routes.obligations)
  }
  tasks(): Promise<import("@clawdline/contract").TaskList> {
    return this.get(routes.tasks)
  }

  childTaskRecord(id: string, machine?: string): Promise<import("@clawdline/contract").ChildTaskRecord> {
    const owner = machine ? `?machine=${encodeURIComponent(machine)}` : ""
    return this.get(`${routes.tasks}/${encodeURIComponent(id)}/record${owner}`)
  }
  board(): Promise<BoardSnapshot> {
    return this.get(routes.board)
  }
  schedules(): Promise<ScheduleList> {
    return this.get(routes.schedules)
  }
  coordinator(): Promise<CoordinatorSnapshot> {
    return this.get(routes.coordinator)
  }
  transcript(id: string, limit = 40, before?: number, revision?: string, signal?: AbortSignal): Promise<TranscriptPage> {
    return this.transcriptRead(`${routes.transcript}?session=${encodeURIComponent(id)}&limit=${limit}${before ? `&before=${before}` : ""}${revision ? `&revision=${encodeURIComponent(revision)}` : ""}`, signal)
  }

  /**
   * Only what was appended to a session's record since `after`, a page's
   * `nextAfter`. The daemon refuses a cursor it cannot read from
   * (`transcript_cursor_stale`), and the newest page is then read whole.
   */
  transcriptAfter(id: string, limit: number, after: number, revision?: string, signal?: AbortSignal): Promise<TranscriptPage> {
    return this.transcriptRead(`${routes.transcript}?session=${encodeURIComponent(id)}&limit=${limit}&after=${after}${revision ? `&revision=${encodeURIComponent(revision)}` : ""}`, signal)
  }

  private async transcriptRead(path: string, signal?: AbortSignal): Promise<TranscriptPage> {
    try { return await this.get<TranscriptPage>(path + "&view=tools-v2", undefined, signal) }
    catch (error) {
      if (!(error instanceof RefusalError) || error.code !== "invalid_transcript_view") throw error
      return this.get<TranscriptPage>(path + "&view=tools-v1", undefined, signal)
    }
  }

  agentTranscript(id: string, agent: string, limit = 40, before?: number, signal?: AbortSignal): Promise<TranscriptPage> {
    return this.get(`${sessionRoutes.agent(id, agent)}?limit=${limit}${before ? `&before=${before}` : ""}`, undefined, signal)
  }

  strings(): Promise<Record<string, string>> {
    return this.get(routes.strings)
  }

  /**
   * Types one line into a session and submits it.
   *
   * A resolved promise means the bytes reached the tty. It does not mean the
   * assistant read them — that is a separate fact, and the fleet list is where
   * it is answered. Nothing built on this may report it as delivery.
   *
   * `request` is the sender's own id, and it becomes the `Idempotency-Key`, as
   * it is for `close`: the daemon answers a retry under it with the first
   * answer instead of typing the line a second time (`sessionWrite`,
   * internal/transport/http/actions.go). The composer sends its card's own
   * durable request (`session/sender.ts`); a one-line press mints one per
   * press (`console/src/press-key.ts`).
   *
   * It is required rather than optional because a machine read through
   * Clawdline Cloud refuses a `send` that names no request
   * (`cloud/relay-writer.ts`), so a caller that passes nothing does not reach
   * that machine at all: from 20f03679, which made the key compulsory there,
   * until this parameter existed, the model switch on a Session card read
   * through Cloud answered `idempotency_key_required` and changed nothing.
   * The compiler is the guard — there is no unkeyed send to write.
   */
  send(id: string, text: string, request: string): Promise<ActionResult> {
    return this.post(sessionRoutes.send(id), { text }, { "Idempotency-Key": request })
  }

  nativeTerminal(id: string): Promise<NativeTerminalFrame> {
    return this.get(`/v1/sessions/${encodeURIComponent(id)}/native-terminal`)
  }

  nativeTerminalInput(id: string, input: NativeTerminalInput, request: string): Promise<ActionResult> {
    return this.post(`/v1/sessions/${encodeURIComponent(id)}/native-terminal`, input, { "Idempotency-Key": request })
  }

  interrupt(id: string, request?: string): Promise<ActionResult> {
    return this.post(sessionRoutes.interrupt(id), {}, lifecycleActionHeaders(request))
  }

  /** Gives a session a durable local display name; an empty string clears it. */
  title(id: string, title: string): Promise<SessionTitleReply> {
    return this.post(sessionRoutes.title(id), { title })
  }

  /**
   * Takes a session away.
   *
   * Rejects with a RefusalError carrying `close_blocked` when something is
   * still owed; the reasons come back on the error so a caller can show them
   * rather than only that it refused.
   *
   * `request` is the decision's own id, and it becomes the `Idempotency-Key`.
   * One decision is one key however many times it is asked: the daemon answers
   * a retry under it with the first answer instead of climbing the close ladder
   * a second time (`sessionWrite`, internal/transport/http/actions.go), and so
   * does a Mac read across Clawdline Cloud (`cloud/relay-writer.ts`, `end`).
   * Without one, an answer lost on a phone's connection leaves the caller with
   * a choice between never knowing and closing something twice.
   */
  close(id: string, force = false, request?: string, expectedCloseabilityVersion?: string): Promise<ActionResult> {
    return this.post(sessionRoutes.close(id), { force, expected_closeability_version: expectedCloseabilityVersion }, lifecycleActionHeaders(request))
  }

  /**
   * Closes a session and keeps its conversation to bring back later
   * (docs/session-archive.md).
   *
   * It is a close first: every refusal a close answers comes back the same,
   * `close_blocked` with its reasons included, and `force` goes over it as a
   * close's does. `request` is the decision's key, as it is for `close`.
   */
  archive(id: string, force = false, request?: string, expectedCloseabilityVersion?: string): Promise<ArchiveAnswer> {
    return this.post(sessionRoutes.archive(id), { force, expected_closeability_version: expectedCloseabilityVersion }, lifecycleActionHeaders(request))
  }

  /** The archived conversations, most recently archived first. */
  archived(): Promise<ArchivedSessions> {
    return this.get(routes.archived)
  }

  /**
   * Resumes archived conversations: one result per id, in the order named.
   * A row that did not open says why in its own `code`; the call as a whole
   * only rejects when the daemon refused the request.
   */
  /** Remove one archive shortcut, leaving the assistant's transcript intact. */
  forgetArchived(conversation: string, request: string): Promise<{ ok: boolean; conversation_id: string }> {
    return this.post(routes.forgetArchived, { conversation }, { "Idempotency-Key": request })
  }

  restoreArchived(conversations: string[], request: string): Promise<RestoreArchivedAnswer> {
    return this.post(routes.restoreArchived, { conversations }, { "Idempotency-Key": request })
  }

  /**
   * Dispatches one task.
   *
   * `claims` absent and `claims: []` are different requests and this does not
   * flatten them: an undeclared dispatch cannot be arbitrated against another
   * root, so the daemon refuses it rather than assuming none.
   */
  dispatch(body: DispatchRequest): Promise<DispatchResult> {
    return this.post(routes.tasks, body)
  }

  settle(id: string): Promise<SettleResult> {
    return this.post(`${routes.tasks}/${encodeURIComponent(id)}/settle`, {})
  }

  saveSchedule(body: ScheduleRequest): Promise<ScheduleSaved> {
    return this.post(routes.schedules, body)
  }
  writeBoard(body: unknown): Promise<BoardWriteResult> {
    return this.post(routes.board, body)
  }

  private get<T>(path: string, headers?: Record<string, string>, signal?: AbortSignal): Promise<T> {
    return this.request<T>(path, { method: "GET", headers, signal })
  }

  private post<T>(path: string, body: unknown, headers?: Record<string, string>): Promise<T> {
    return this.request<T>(path, {
      method: "POST",
      headers: { "Content-Type": "application/json", ...headers },
      body: JSON.stringify(body),
    })
  }

  private async request<T>(path: string, init: RequestInit): Promise<T> {
    const controller = new AbortController()
    const abort = () => controller.abort(init.signal?.reason)
    init.signal?.addEventListener("abort", abort, { once: true })
    const timer = setTimeout(() => controller.abort(), this.timeoutMs)
    let res: Response
    let text: string
    try {
      if (init.signal?.aborted) abort()
      if (controller.signal.aborted) throw controller.signal.reason ?? new Error("Request canceled")
      res = await this.activeTransport.fetch(this.url(path), { ...init, signal: controller.signal })
      text = await res.text()
    } catch (cause) {
      if (cause instanceof RefusalError) throw cause
      throw new TransportError(`${init.method ?? "GET"} ${path} did not complete`, cause)
    } finally {
      clearTimeout(timer)
      init.signal?.removeEventListener("abort", abort)
    }

    let parsed: unknown
    try {
      parsed = text.length > 0 ? JSON.parse(text) : null
    } catch (cause) {
      throw new TransportError(`${path} answered with something that is not JSON`, cause)
    }

    // A refusal is recognised by its shape, not by the status code. The daemon
    // uses several codes for refusals and one of them is 200-adjacent enough
    // that keying off status alone would let one through as data.
    if (!res.ok) {
      if (isRefusal(parsed)) throw new RefusalError(res.status, parsed, path)
      throw new TransportError(`${path} answered ${res.status} with no refusal in it`)
    }
    return parsed as T
  }
}
