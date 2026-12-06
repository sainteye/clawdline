import { useState } from "react"
import { client } from "../client.js"
import { useLocalOwner } from "./use-local-owner.js"
import { useRead } from "../reads/hooks.js"
import { nextWord } from "../next-strings.js"
import { listSeparator } from "../punctuation.js"
import { skillWord, type SkillWordKey } from "./skill-words.js"
import {
  SKILL_BANNER_DISMISSED_KEY,
  skillOffer,
  skillResult,
  type SkillOffer,
  type SkillReplaceReason,
  type SkillResult,
} from "./skill-model.js"
import "./update.css"
import { ControlIcon } from "../ui/ControlIcon.js"

function dismissedSignature(): string | null {
  try {
    return localStorage.getItem(SKILL_BANNER_DISMISSED_KEY)
  } catch {
    return null
  }
}

async function call(
  method: string,
  path: string,
  body?: Record<string, unknown>,
): Promise<{ status: number; parsed: unknown } | null> {
  try {
    // A POST is spelled as `update.ts` spells its press: a JSON body, so the
    // gate reads it as the same kind of write.
    const init: RequestInit = method === "POST"
      ? { method, credentials: "same-origin", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body ?? {}) }
      : { method, credentials: "same-origin" }
    const res = await fetch(client.url(path), init)
    const text = await res.text()
    try {
      return { status: res.status, parsed: text ? JSON.parse(text) : null }
    } catch {
      return { status: res.status, parsed: null }
    }
  } catch {
    return null
  }
}

const REPLACE_NOTICE_KEYS: Record<SkillReplaceReason, SkillWordKey> = {
  changed: "replaceChanged",
  other: "replaceOther",
  mixed: "replaceMixed",
}

function replaceNotice(assistants: string[], reason: SkillReplaceReason): string {
  return skillWord(REPLACE_NOTICE_KEYS[reason], { assistants: assistants.join(listSeparator()) })
}

/**
 * One line under the update strip: this machine's assistants do not have the
 * clawdline skill, have an older one, or have a locally modified file that
 * needs explicit backup-and-replace (`GET /v1/skill`, `POST /v1/skill/install`).
 *
 * Without the skill an assistant has never heard of a Note, a dispatch or a
 * delivery receipt, and nothing told the person so. The files are theirs
 * (DG-10), so the strip offers and the press decides. It is not drawn through
 * Cloud: the daemon answers only this machine's own token, and a phone is the
 * wrong screen to change a computer's assistant configuration from.
 */
export function SkillBanner() {
  const owner = useLocalOwner()
  const offered = useRead(owner ? "skill" : null, async (): Promise<SkillOffer> => {
    const answer = await call("GET", "/v1/skill")
    return answer?.status === 200 ? skillOffer(answer.parsed, dismissedSignature()) : { kind: "none" }
  })
  const offer: SkillOffer = offered.data ?? { kind: "none" }
  const [sending, setSending] = useState<"install" | "replace" | null>(null)
  const [result, setResult] = useState<SkillResult | null>(null)
  const [closed, setClosed] = useState(false)

  if (!owner || closed || (offer.kind === "none" && !result)) return null

  const press = async (replace: boolean) => {
    if (sending) return
    setSending(replace ? "replace" : "install")
    const answer = await call("POST", "/v1/skill/install", replace ? { replace: true } : {})
    setSending(null)
    setResult(answer ? skillResult(answer.status, answer.parsed) : { kind: "failed" })
  }
  const dismiss = () => {
    const sig = result?.kind === "replace"
      ? result.signature
      : offer.kind !== "none" && !result
        ? offer.signature
        : null
    if (sig) {
      try { localStorage.setItem(SKILL_BANNER_DISMISSED_KEY, sig) } catch { /* current page only */ }
    }
    setClosed(true)
  }

  const pendingReplace = result?.kind === "replace"
    ? result
    : !result && offer.kind === "replace"
      ? offer
      : null

  const message = sending === "replace" ? skillWord("replacing")
    : sending === "install" ? nextWord("skillInstalling")
    : result?.kind === "installed" ? (result.backedUp ? skillWord("installedBackedUp") : nextWord("skillInstalled"))
    : result?.kind === "partial" ? nextWord("skillInstallPartial")
    : result?.kind === "failed" ? nextWord("skillInstallFailed")
    : pendingReplace ? replaceNotice(pendingReplace.assistants, pendingReplace.reason)
    : null

  const wrap = Boolean(message)

  return (
    <div className={"update-strip" + (wrap ? " is-saying" : "")} id="skill-banner" role="status" aria-busy={Boolean(sending)}>
      <span className="update-strip-say" aria-live={message ? "polite" : undefined}>
        {message ? <>
          {sending ? <span className="update-banner-spinner" aria-hidden="true" /> : null}
          {message}
        </> : nextWord(offer.kind === "update" ? "skillBannerStale" : "skillBannerMissing")}
      </span>
      {!sending && pendingReplace ? (
        <button className="update-strip-link is-go" type="button" onClick={() => void press(true)}>
          {skillWord("replaceAction")}
        </button>
      ) : !message && offer.kind !== "none" ? (
        <button className="update-strip-link is-go" type="button" onClick={() => void press(false)}>
          {nextWord(offer.kind === "update" ? "skillUpdate" : "skillInstall")}
        </button>
      ) : null}
      {!sending ? (
        <button className="update-strip-x" type="button" aria-label={nextWord("updateBannerDismiss")}
          title={nextWord("updateBannerDismiss")} onClick={dismiss}><ControlIcon name="close"/></button>
      ) : null}
    </div>
  )
}
