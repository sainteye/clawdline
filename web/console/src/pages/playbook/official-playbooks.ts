import { catalogWord } from "../../catalog.ts"
import { playbookWord } from "../../playbook-words.ts"
import type { Snippet } from "../../session/snippets-data.ts"
import type { ProjectPlace } from "../work/api.js"
import { officialPlaybookWord } from "./official-playbook-words.ts"

export interface OfficialPlaybook {
  readonly id: string
  readonly personas: readonly string[]
  readonly title: string
  readonly summary: string
  readonly body: string
}

// Keep in sync with internal/domain/snippet.DefaultBoardDriveBody (English launch text in every locale).
export const BOARD_DRIVE_LAUNCH_BODY = `Drive the open Board items this Session owns to done. Progress means Board steps checked off, not tests run. Load the clawdline skill and read clawdline guide before using item or dispatch commands. Unless this message names item IDs, the targets are the open items this Session owns, including an owned Epic's children.

1. Inventory. Read each target with clawdline item show and clawdline item steps. Report its done, cancelled and pending counts and its next step. Add missing steps from the description with clawdline item step-add.
2. Minimal working version first. Before broadening, choose the fewest steps that make the main path run end to end on the real surface: a CLI through its entry point, a UI in a browser, an API by a real call. A Feature or Epic runs its main flow; an Issue first reproduces the failure, then the smallest fix makes that reproducer pass; documentation or configuration opens or loads. Defer secondary behavior. If no step covers this, add a step "Minimal working version". It is done only after one real run with recorded evidence. If it is blocked on access or a decision, ask once and stop.
3. Grow from the working version. Every later step starts from it and leaves it running; if a change breaks it, repair that first. Do small steps yourself. Dispatch independent steps to Clawdline children, one step or tightly related group each, with the item ID, step titles, write scope and the focused check that proves each step.
4. After every child report or unit of your own work: merge it, then reread the item's steps before anything else. Check off with clawdline item step-done each step whose change is on main and whose focused check passed. Cancel a step that discussion made unnecessary with clawdline item step-cancel and a reason. Then report the checkpoint: steps done/total, what landed, the next step.
5. Test in batches. Between checkpoints run only the focused check for the current step. After every 1-3 newly checked steps, run the repository's commit gate once and rerun the minimal working path end to end. Run complete or end-to-end acceptance once, after every step is resolved. Never rerun a check without a new change. A failure becomes the current step's repair; do not widen testing to hunt for more.
6. Blocked. When any other step needs the person's decision or access, ask once as the repository rules require, mark it waiting in the checkpoint, and continue with other steps. Do not loop on retries.
7. Finish only when every step of every target is done or cancelled with a reason and each item has reached done under its own deployment policy, or when every remaining step waits on the person. Then clean up worktrees as the repository requires, report the final step tally per item, and mark this Playbook to-do done.

This Playbook grants no permission to spend, to deploy beyond an item's policy, to create Board items its procedure does not allow, or to bypass a guard.`

/** Returns the curated official Playbooks localized to the active console catalog. */
export function officialPlaybooks(): OfficialPlaybook[] {
  return [
    {
      id: "focused_single_card",
      personas: ["refactor-engineer", "architecture-auditor"],
      title: officialPlaybookWord("focusedCardTitle"),
      summary: officialPlaybookWord("focusedCardSummary"),
      body: officialPlaybookWord("focusedCardBody"),
    },
    {
      id: "milestone_architecture_audit",
      personas: ["architecture-auditor"],
      title: officialPlaybookWord("auditTitle"),
      summary: officialPlaybookWord("auditSummary"),
      body: officialPlaybookWord("auditBody"),
    },
    {
      id: "cross_surface_review",
      personas: ["code-reviewer"],
      title: playbookWord("crossReviewTitle"),
      summary: officialPlaybookWord("crossReviewSummary"),
      body: playbookWord("crossReviewBody"),
    },
    {
      id: "zero_review",
      personas: ["zero-review-lead"],
      title: playbookWord("zeroReviewTitle"),
      summary: officialPlaybookWord("zeroReviewSummary"),
      body: playbookWord("zeroReviewBody"),
    },
    {
      id: "board_drive",
      personas: [],
      title: playbookWord("boardDriveTitle"),
      summary: officialPlaybookWord("boardDriveSummary"),
      body: BOARD_DRIVE_LAUNCH_BODY,
    },
  ]
}

/** Resolves a built-in persona's display name from the active catalog without duplicating role tables. */
export function officialPersonaLabel(personaID: string): string {
  const key = `${personaID}.name`
  const localized = catalogWord("builtinPersona", key)
  if (!localized || localized === `builtinPersona.${key}`) return personaID
  return localized
}

export const machineOfPlace = (place: ProjectPlace | null | undefined): string =>
  ((place as (ProjectPlace & { machine?: string }) | null | undefined)?.machine ?? "").trim()

export type OfficialImportTarget =
  | { ok: true; machine: string; projectPath: string; targetPlace: ProjectPlace | null }
  | { ok: false; reason: "project_unavailable" | "machine_unavailable" }

/** Resolves the target machine and project path for an official Playbook import, rejecting unaddressed Cloud writes. */
export function resolveOfficialImportTarget(options: {
  isCloud: boolean
  targetGlobal: boolean
  currentPlace: ProjectPlace | null
  targetPlace: ProjectPlace | null
}): OfficialImportTarget {
  if (!options.targetGlobal) {
    if (!options.targetPlace) return { ok: false, reason: "project_unavailable" }
    const machine = machineOfPlace(options.targetPlace)
    if (options.isCloud && !machine) return { ok: false, reason: "machine_unavailable" }
    return { ok: true, machine, projectPath: options.targetPlace.path, targetPlace: options.targetPlace }
  }
  const machine = machineOfPlace(options.currentPlace) || machineOfPlace(options.targetPlace)
  if (options.isCloud && !machine) return { ok: false, reason: "machine_unavailable" }
  return { ok: true, machine, projectPath: "", targetPlace: options.currentPlace }
}

/** Reports whether the chosen scope already has a Playbook matching this official template or title. */
export function findExistingOfficialPlaybook(
  rows: readonly Snippet[],
  item: Pick<OfficialPlaybook, "id" | "title">,
  targetGlobal: boolean,
  targetProjectPath: string,
): Snippet | null {
  const wantedTitle = item.title.trim()
  for (const row of rows) {
    if (row.scope !== "playbook") continue
    const inScope = targetGlobal ? !row.project : row.project === targetProjectPath
    if (!inScope) continue
    if (row.builtin === item.id || row.title.trim() === wantedTitle) return row
  }
  return null
}

/** Reuses the same Idempotency-Key across retries of an identical import payload. */
export function nextOfficialImportKey(
  current: { signature: string; key: string } | null,
  signature: string,
  mint: () => string,
): { signature: string; key: string } {
  if (current && current.signature === signature) return current
  return { signature, key: mint() }
}
