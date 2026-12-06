/**
 * What the skill strip says, from `GET /v1/skill` and `POST /v1/skill/install`
 * (skill.schema.json). No fetching here: `SkillBanner.tsx` asks, this decides.
 *
 * `missing` and `stale` are offered for ordinary install/update; `changed` and
 * `other` are offered only with an explicit "back up & update" action that
 * requires a deliberate confirmation press; `unreadable` is never offered.
 */

export const SKILL_BANNER_DISMISSED_KEY = "clawdline.skill-banner.dismissed"

export interface SkillTargetRead {
  assistant: string
  path?: string
  state: string
  outcome?: string
  backup_path?: string
}

export type SkillReplaceReason = "changed" | "other" | "mixed"

export type SkillOffer =
  | { kind: "none" }
  | { kind: "install" | "update"; signature: string }
  | { kind: "replace"; signature: string; assistants: string[]; reason: SkillReplaceReason }

const OFFERED = new Set(["missing", "stale"])
const REPLACEABLE = new Set(["changed", "other"])

function assistantLabel(assistant: string): string {
  if (assistant === "claude") return "Claude"
  if (assistant === "codex") return "Codex"
  return assistant
}

function replaceReason(targets: SkillTargetRead[]): SkillReplaceReason {
  const hasChanged = targets.some((target) => target.state === "changed")
  const hasOther = targets.some((target) => target.state === "other")
  if (hasChanged && hasOther) return "mixed"
  return hasChanged ? "changed" : "other"
}

function targetSignature(targets: SkillTargetRead[]): string {
  return targets.map((target) => `${target.assistant}:${target.state}`).join(",")
}

/**
 * The offer for one reading, or none. `signature` is what a dismissal keeps,
 * so a strip put away for one state comes back once a newer state appears — and
 * not before.
 */
export function skillOffer(parsed: unknown, dismissed: string | null): SkillOffer {
  const targets = skillTargets(parsed)
  const offered = targets.filter((target) => OFFERED.has(target.state))
  if (offered.length > 0) {
    const signature = targetSignature(offered)
    if (signature === dismissed) return { kind: "none" }
    return { kind: offered.some((target) => target.state === "missing") ? "install" : "update", signature }
  }
  const replaceable = targets.filter((target) => REPLACEABLE.has(target.state))
  if (replaceable.length > 0) {
    const signature = targetSignature(replaceable)
    if (signature === dismissed) return { kind: "none" }
    return {
      kind: "replace",
      signature,
      assistants: replaceable.map((target) => assistantLabel(target.assistant)),
      reason: replaceReason(replaceable),
    }
  }
  return { kind: "none" }
}

export type SkillResult =
  | { kind: "installed"; backedUp: boolean }
  | { kind: "replace"; signature: string; assistants: string[]; reason: SkillReplaceReason }
  | { kind: "partial" }
  | { kind: "failed" }

/** What one press did, across every target. */
export function skillResult(status: number, parsed: unknown): SkillResult {
  const targets = skillTargets(parsed)
  if (status !== 200 || targets.length === 0) return { kind: "failed" }
  if (targets.some((target) => target.outcome === "failed")) return { kind: "failed" }
  if (targets.every((target) => target.state === "current")) {
    return { kind: "installed", backedUp: targets.some((target) => Boolean(target.backup_path)) }
  }
  const replaceable = targets.filter((target) => REPLACEABLE.has(target.state))
  const hasUnreadable = targets.some((target) => target.state === "unreadable")
  if (replaceable.length > 0 && !hasUnreadable) {
    return {
      kind: "replace",
      signature: targetSignature(replaceable),
      assistants: replaceable.map((target) => assistantLabel(target.assistant)),
      reason: replaceReason(replaceable),
    }
  }
  return { kind: "partial" }
}

function skillTargets(parsed: unknown): SkillTargetRead[] {
  if (!parsed || typeof parsed !== "object") return []
  const list = (parsed as { targets?: unknown }).targets
  if (!Array.isArray(list)) return []
  return list.filter((item): item is SkillTargetRead =>
    Boolean(item) && typeof item === "object" &&
    typeof (item as SkillTargetRead).assistant === "string" &&
    typeof (item as SkillTargetRead).state === "string")
}
