import type {
  MachineReclaimReason,
  MachineStorageBreakdown,
  MachineStorageCategory,
  MachineStorageManagedBy,
} from "@clawdline/contract"
import { RefusalError, TransportError, isRefusal } from "../../../core/src/refusal.ts"
import { byteWords, nextWord } from "../next-strings.ts"
import { storageWord, type MachineStorageWordKey } from "./storage-words.ts"

const reasons = {
  within_grace: "machineReclaimReasonWithinGrace",
  owner_present: "machineReclaimReasonOwnerPresent",
  owner_unknown: "machineReclaimReasonOwnerUnknown",
  path_not_owned: "machineReclaimReasonPathNotOwned",
  unreadable: "machineReclaimReasonUnreadable",
  nested_repository: "machineReclaimReasonNestedRepository",
  filters_present: "machineReclaimReasonFiltersPresent",
  preserve_failed: "machineReclaimReasonPreserveFailed",
  changed_during_sweep: "machineReclaimReasonChangedDuringSweep",
  intent_not_recorded: "machineReclaimReasonIntentNotRecorded",
  remove_failed: "machineReclaimReasonRemoveFailed",
} as const

const categories: Record<MachineStorageCategory, MachineStorageWordKey> = {
  build_cache: "catBuildCache",
  tasks_and_scratch: "catTasksAndScratch",
  worktrees: "catWorktrees",
  databases_and_backups: "catDatabasesAndBackups",
  browser_profile: "catBrowserProfile",
  bot_runtime: "catBotRuntime",
  reports_and_logs: "catReportsAndLogs",
}

const managedByLabels: Record<MachineStorageManagedBy, MachineStorageWordKey> = {
  automatic: "managedAutomatic",
  mixed: "managedMixed",
  manual: "managedManual",
}

export function reclaimReasonAmount({ count, measured_bytes }: MachineReclaimReason): string {
  return measured_bytes
    ? `${count} · ${storageWord("atLeast", { size: byteWords(measured_bytes) })}`
    : String(count)
}

export function reclaimReasonWord(code: string): string {
  if (!Object.hasOwn(reasons, code)) return nextWord("machineStorageUnknown")
  return nextWord(reasons[code as keyof typeof reasons])
}

export function storageCategoryWord(category: MachineStorageCategory | string): string {
  if (!Object.hasOwn(categories, category)) return nextWord("machineStorageUnknown")
  return storageWord(categories[category as MachineStorageCategory])
}

export function storageManagedByWord(managedBy: MachineStorageManagedBy | string): string {
  if (!Object.hasOwn(managedByLabels, managedBy)) return nextWord("machineStorageUnknown")
  return storageWord(managedByLabels[managedBy as MachineStorageManagedBy])
}

export function storageSharePercent(bytes: number, totalBytes: number): number {
  if (!Number.isFinite(bytes) || !Number.isFinite(totalBytes) || bytes <= 0 || totalBytes <= 0) return 0
  return Math.max(2, Math.min(100, Math.round((bytes / totalBytes) * 100)))
}

export function storageBreakdownPath(refresh = false): string {
  return refresh ? "/v1/machine/storage/breakdown?refresh=1" : "/v1/machine/storage/breakdown"
}

export async function readMachineStorageBreakdown(
  url: string,
  fetcher: typeof fetch = globalThis.fetch,
  signal?: AbortSignal,
): Promise<MachineStorageBreakdown> {
  const controller = new AbortController()
  const abort = () => controller.abort()
  signal?.addEventListener("abort", abort, { once: true })
  if (signal?.aborted) controller.abort()
  const timer = setTimeout(abort, 15_000)
  let res: Response
  let text: string
  try {
    res = await fetcher(url, {
      method: "GET",
      credentials: "same-origin",
      cache: "no-store",
      signal: controller.signal,
    })
    text = await res.text()
  } catch (cause) {
    throw new TransportError(`GET ${url} did not complete`, cause)
  } finally {
    clearTimeout(timer)
    signal?.removeEventListener("abort", abort)
  }
  let parsed: unknown
  try {
    parsed = text ? JSON.parse(text) : null
  } catch (cause) {
    throw new TransportError(`${url} answered with something that is not JSON`, cause)
  }
  if (!res.ok) {
    if (isRefusal(parsed)) throw new RefusalError(res.status, parsed, url)
    throw new TransportError(`${url} answered ${res.status} with no refusal in it`)
  }
  return parsed as MachineStorageBreakdown
}
