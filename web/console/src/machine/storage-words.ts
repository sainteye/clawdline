import { catalogWord } from "../catalog.ts"

export const en = {
  tab: "Storage",
  total: "Clawdline storage",
  atLeast: "At least {size}",
  measuredAt: "Last measured",
  refreshing: "Scanning…",
  refresh: "Refresh",
  loading: "Measuring storage breakdown…",
  unavailable: "Storage breakdown is unavailable.",
  catBuildCache: "Build caches",
  catTasksAndScratch: "Tasks and scratch",
  catWorktrees: "Worktrees",
  catDatabasesAndBackups: "Databases and backups",
  catBrowserProfile: "Browser profile",
  catBotRuntime: "Bot runtime",
  catReportsAndLogs: "Reports and logs",
  managedAutomatic: "Automatic",
  managedMixed: "Mixed",
  managedManual: "Manual",
  items: "{count} items",
  cliHint: "Read-only summary. For full paths or manual cleanup, run clawdline resources usage or clawdline resources inspect-root-assignments on this machine.",
  openBreakdown: "Open storage breakdown",
  settingsDesc: "Inspect cached storage usage by category and review cleanup backlog without leaving machine monitoring.",
} as const

export const zhHant: Record<keyof typeof en, string> = {
  tab: "儲存空間",
  total: "Clawdline 儲存用量",
  atLeast: "至少 {size}",
  measuredAt: "上次盤點",
  refreshing: "盤點中…",
  refresh: "重新盤點",
  loading: "正在盤點儲存空間…",
  unavailable: "無法讀取儲存空間拆解。",
  catBuildCache: "建置快取",
  catTasksAndScratch: "任務與暫存",
  catWorktrees: "工作樹",
  catDatabasesAndBackups: "資料庫與備份",
  catBrowserProfile: "瀏覽器設定檔",
  catBotRuntime: "Bot 執行環境",
  catReportsAndLogs: "報告與日誌",
  managedAutomatic: "自動",
  managedMixed: "混合",
  managedManual: "手動",
  items: "{count} 個項目",
  cliHint: "此頁僅提供唯讀摘要。若要查看完整路徑或手動清理，請在這台機器執行 clawdline resources usage 或 clawdline resources inspect-root-assignments。",
  openBreakdown: "查看儲存空間拆解",
  settingsDesc: "依類別查看這台機器的儲存空間拆解與清理積案摘要。",
}

export type MachineStorageWordKey = keyof typeof en

export function storageWord(key: MachineStorageWordKey, vars?: Record<string, string | number>): string {
  let out = catalogWord("machineStorage", key)
  if (!out || out === `machineStorage.${key}`) {
    out = en[key]
  }
  if (vars) {
    for (const [name, value] of Object.entries(vars)) {
      out = out.replaceAll(`{${name}}`, String(value))
    }
  }
  return out
}
