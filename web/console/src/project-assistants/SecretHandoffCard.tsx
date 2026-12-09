import { useRef, useState } from "react"
import type * as W from "@clawdline/contract"
import { useRead } from "../reads/hooks"
import { errorCode, failure, type SourceClient } from "./client"
import { permissionState, samePermission } from "./view-state"
import type { Words } from "./words"

export const MAX_SECRET_HANDOFF_BYTES = 16 * 1024
const utf8Bytes = (text: string) => new TextEncoder().encode(text).length

export function isSecretHandoffSupported(source: Pick<SourceClient, "secretHandoff" | "canSecretHandoff">): boolean {
  return !!source.secretHandoff && (source.canSecretHandoff?.() ?? true)
}

export async function submitBotSecretHandoff({
  source,
  botKey,
  activeMutations,
  offer,
  action,
  value,
  onDone,
}: {
  source: Pick<SourceClient, "secretHandoff">
  botKey: W.ProjectAssistantBotKey
  activeMutations: { current: Set<AbortController> }
  offer: W.ProjectAssistantPermissionOffer
  action: "submit" | "decline"
  value?: string
  onDone: () => void
}): Promise<void> {
  if (!source.secretHandoff) throw failure("pa_unsupported")
  const control = new AbortController()
  activeMutations.current.add(control)
  try {
    const idempotencyKey =
      typeof crypto !== "undefined" && typeof crypto.randomUUID === "function"
        ? crypto.randomUUID()
        : `secret-${Date.now()}-${Math.random().toString(16).slice(2)}`
    const payload: W.ProjectAssistantSecretHandoffSubmission = {
      command: { key: botKey, operation: "secret-handoff", idempotency_key: idempotencyKey, content_hash: "" },
      fence: offer.fence,
      offer_id: offer.id,
      action,
      value: action === "submit" ? (value ?? "") : "",
    }
    await source.secretHandoff(payload, control.signal)
    onDone()
  } finally {
    activeMutations.current.delete(control)
  }
}

export function SecretHandoffCard({
  summary,
  offer: loaded,
  enabled,
  supported,
  onDetail,
  onSubmit,
  botName,
  w,
}: {
  summary: W.ProjectAssistantReadPermissionSummary
  offer?: W.ProjectAssistantPermissionOffer
  enabled: boolean
  supported: boolean
  onDetail?: () => Promise<boolean>
  onSubmit: (offer: W.ProjectAssistantPermissionOffer, action: "submit" | "decline", value?: string) => Promise<void>
  botName: string
  w: Words
}) {
  const field = useRef<HTMLTextAreaElement>(null)
  const pending = useRef(false)
  const [busy, setBusy] = useState(false)
  const [submittedAction, setSubmittedAction] = useState<"submit" | "decline" | null>(null)
  const [error, setError] = useState("")

  const offer = loaded && samePermission(summary, loaded) ? loaded : undefined
  useRead(
    !offer && onDetail ? `${summary.id}:${summary.detail_cursor}` : null,
    async () => (onDetail ? await onDetail() : false),
  )

  const meta = offer?.secret_handoff
  const rawState = permissionState(summary.state === "pending" && offer ? offer : summary)
  const effectiveStatus = meta?.status || (submittedAction === "submit" ? "received" : submittedAction === "decline" ? "declined" : "")
  const resolved = rawState !== "pending" || submittedAction !== null

  const title = meta?.title?.trim() || summary.title || w.secretHandoffTitle
  const label = meta?.label?.trim() || title
  const reason = meta?.reason?.trim() || ""

  const statusText = (() => {
    if (effectiveStatus === "used") return w.secretHandoffUsed
    if (effectiveStatus === "received") return w.secretHandoffReceived.replace("{name}", botName)
    if (effectiveStatus === "declined") return w.secretHandoffDeclined
    if (rawState === "expired") return w.secretHandoffExpired
    if (rawState === "cancelled" || effectiveStatus === "withdrawn") {
      return meta?.withdrawn_reason
        ? w.secretHandoffWithdrawnReason.replace("{reason}", meta.withdrawn_reason)
        : w.secretHandoffWithdrawn
    }
    if (rawState === "answered") return w.secretHandoffReceived.replace("{name}", botName)
    return ""
  })()

  const run = async (action: "submit" | "decline") => {
    if (!offer || !enabled || !supported || pending.current || resolved) return
    let value = ""
    if (action === "submit") {
      value = field.current?.value ?? ""
      if (!value) {
        setError(w.secretHandoffEmpty)
        return
      }
      if (utf8Bytes(value) > MAX_SECRET_HANDOFF_BYTES) {
        setError(w.secretHandoffTooLong)
        return
      }
    }
    pending.current = true
    setBusy(true)
    setError("")
    try {
      await onSubmit(offer, action, action === "submit" ? value : undefined)
      if (field.current) field.current.value = ""
      setSubmittedAction(action)
    } catch (e) {
      setError(w.secretHandoffFailed.replace("{code}", errorCode(e)))
    } finally {
      value = ""
      pending.current = false
      setBusy(false)
    }
  }

  return (
    <section
      className="pa-card pa-permission pa-decision pa-secret-handoff"
      id={`pa-secret-${summary.id}`}
      data-permission-id={summary.id}
      data-state={resolved ? (effectiveStatus || rawState) : "pending"}
      aria-label={w.secretHandoffTitle}
      aria-busy={busy || undefined}
    >
      <h3>
        {title}
        {!resolved && <span className="pa-permission-dot" aria-hidden="true" />}
      </h3>
      {reason && <p className="pa-decision-question">{reason}</p>}
      {statusText && (
        <p className="pa-permission-state" role="status">
          <span>{statusText}</span>
        </p>
      )}
      {offer && !resolved && !supported && (
        <p className="pa-permission-state" role="status">
          <span>{w.secretHandoffUnsupported}</span>
        </p>
      )}
      {offer && !resolved && supported && (
        <form
          className="pa-decision-form secret-handoff-form"
          onSubmit={(e) => {
            e.preventDefault()
            void run("submit")
          }}
        >
          <label htmlFor={`pa-secret-value-${summary.id}`}>
            <span>{label}</span>
            <textarea
              id={`pa-secret-value-${summary.id}`}
              ref={field}
              rows={2}
              autoComplete="off"
              spellCheck={false}
              disabled={!enabled || busy}
              onChange={() => {
                if (error) setError("")
              }}
            />
          </label>
          <small className="pa-decision-note">{w.secretHandoffHint.replace("{name}", botName)}</small>
          <div className="pa-permission-options">
            <button type="submit" className="pa-pill" disabled={!enabled || busy}>
              {busy ? w.secretHandoffSubmitting : w.secretHandoffSubmit}
            </button>
            <button
              type="button"
              className="pa-decision-own pa-decision-dismiss"
              disabled={!enabled || busy}
              onClick={() => void run("decline")}
            >
              <span>{w.secretHandoffDecline}</span>
            </button>
          </div>
        </form>
      )}
      {error && !resolved && (
        <div className="pa-decision-failed" role="alert">
          <p>{error}</p>
        </div>
      )}
    </section>
  )
}
