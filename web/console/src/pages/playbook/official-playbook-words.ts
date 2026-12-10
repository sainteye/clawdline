import { catalogWord } from "../../catalog.ts"

export const en = {
  browseButton: "Official Playbooks",
  dialogTitle: "Official Playbooks",
  dialogIntro: "Preview curated workflows paired with official Roles, then import one into Global or a Project.",
  previewTitle: "Official Playbook preview",
  rolesLabel: "Paired official Roles",
  noSpecificRole: "Any Session",
  destinationLabel: "Import to",
  destinationGlobal: "Global (every Project on this machine)",
  destinationProject: "Specific Project",
  chooseProject: "Choose a Project",
  backToList: "Back to Official Playbooks",
  customizeDraft: "Customize in editor",
  importNow: "Import Playbook",
  importing: "Importing…",
  importHint: "Imports an editable copy into the chosen scope without changing other machines' Global defaults.",
  alreadySaved: "Saved",
  duplicateNotice: "This destination already has a Playbook with the same template or title. Importing again creates another copy, or use Customize in editor to rename it.",
  machineUnavailable: "Cannot identify which machine to save this Global Playbook to. Register or choose a Project on the target machine first.",
  focusedCardTitle: "Focused Single-Card Delivery (Design-First + Dual Review)",
  focusedCardSummary: "Sketch at most 30 lines before editing, run a read-only design review, pair provider and caller checks, then finish with dual-model diff review.",
  focusedCardBody: `Run a focused single-card workflow for a high-risk feature or refactor (for refactors, starting a new Session with \`--persona refactor-engineer\` is recommended):

1. Scope and paired acceptance
- State the single card's goal and explicit non-goals.
- When splitting or narrowing dependencies, pair provider criteria (the extracted unit) with caller criteria (external files still holding the concrete type).

2. 5-minute pre-edit design review
- Write an interface and boundary sketch of at most 30 lines (state ownership, narrow contracts, caller narrowing targets, dynamic lifecycles, non-goals). Save it as the item's \`plan\` document when working on a Board item.
- Load the \`clawdline\` skill and dispatch one read-only cross-model reviewer (include \`--work-id ITEM_ID\` when working on a Board item):
  \`clawdline dispatch --kind plan_review --claims "" --persona architecture-auditor --permission-mode ask --title "Design review"\`
- Target metric-gaming patterns (forwarding shells, aliases, standalone helpers taking the giant handle, embedding, reach-through calls, shared service-bags) and lifecycle traps. Record \`plan_review --reference TASK_ID\` and resolve findings before editing.

3. Isolated implementation and local verification
- Work in an isolated worktree, stay strictly inside the card's scope, and preserve outward behaviour during refactors.
- Run the repository's required local checks, affected tests (including race/concurrency checks), and architecture guards, recording measured before/after numbers.

4. Dual-model production diff review
- Commit to the task branch and dispatch two read-only reviewers (Claude Code and Codex, using \`--persona code-reviewer\` or \`--persona architecture-auditor\`) on the exact \`BASE..HEAD\` range.
- Absorb substantive findings with regression tests and re-run required checks.

5. Merge, local verification and approval
- Merge into local main, clean up proved landed worktrees, and run the project's local verification or dev install if applicable.
- Create an \`answer\` Note with measured before/after numbers, verification results, and worktree cleanup counts, then wait for approval before pushing or closing the Board item.`,
  auditTitle: "Milestone Read-Only Architecture Audit",
  auditSummary: "Audit real expanded coupling, caller reach, and metric-gaming read-only, then separate the 1-2 changes worth doing from work that should stop.",
  auditBody: `Run a strictly read-only architecture and coupling health audit of this repository (do not edit files, baselines, or open work items on your own).

1. Launch with the official auditor role
- If this Session was not launched as \`architecture-auditor\`, load the \`clawdline\` skill and dispatch one read-only reviewer:
  \`clawdline dispatch --kind review --claims "" --persona architecture-auditor --permission-mode ask --title "Milestone architecture audit"\`
- If this Session already runs as \`architecture-auditor\`, perform the audit directly here.

2. Confirm audit mode and measure ground truth
- Confirm whether this is a diff-range audit (\`BASE..HEAD\`) or a single-point snapshot of the current branch. For single-point snapshots with no comparable prior revision, mark deltas as unmeasured.
- Measure real coupling with read-only commands:
  - Full reachable methods and fields across inheritance, delegation, or embedding.
  - Standalone helper functions coupled to the same core state object, forwarding shells, and re-export aliases.
  - External files still holding a concrete god-object or reaching through it (\`obj.Sub.Do(...)\`).
  - Cross-layer violations and (for a diff range) net non-test line delta.

3. Report in five concise sections
- One-paragraph verdict: what genuinely simplified versus moved shape, and whether further structural work is justified.
- Evidence table with exact commands/ranges and \`file:line\` citations.
- Worth a focused card now (at most 1-2 items): concrete reliability or daily-development payoff, plus paired provider and caller acceptance criteria.
- Not worth doing now / Stop line: shape debt to leave alone or defer to opportunistic cleanup during product work.
- Create an \`answer\` Note offering clear next choices (open one focused card, tighten guards only, or stop refactoring and return to product work).`,
  crossReviewSummary: "Assess diff surfaces, dispatch one read-only integration reviewer, and surface omissions without rationalizing them away.",
  zeroReviewSummary: "Re-justify an existing feature or workflow from zero with role reviewers, a shared fact pack, and a minimal target design.",
  boardDriveSummary: "Drive owned Board items step by step from a minimal working path to done, checking off each verified step.",
} as const

export const zhHant: Record<keyof typeof en, string> = {
  browseButton: "官方推薦",
  dialogTitle: "官方推薦 Playbook",
  dialogIntro: "預覽搭配官方角色的標準工作流程，並一鍵匯入到「全域」或指定 Project，不會自動塞滿全域清單。",
  previewTitle: "預覽官方推薦 Playbook",
  rolesLabel: "搭配官方角色",
  noSpecificRole: "不限角色",
  destinationLabel: "匯入位置",
  destinationGlobal: "全域（本機所有 Project 皆可使用）",
  destinationProject: "指定 Project",
  chooseProject: "選擇 Project",
  backToList: "返回官方推薦清單",
  customizeDraft: "帶入草稿編輯",
  importNow: "一鍵匯入",
  importing: "匯入中…",
  importHint: "匯入後會在所選範圍建立一份可自由編輯的複本，不會更動其他機器的全域預設清單。",
  alreadySaved: "已儲存",
  duplicateNotice: "此目標範圍已有相同範本或同名的 Playbook；再次匯入會建立另一份複本，也可改點「帶入草稿編輯」重新命名。",
  machineUnavailable: "無法確認要將這份全域 Playbook 寫入哪一台機器，請先在目標機器註冊或選擇一個 Project。",
  focusedCardTitle: "聚焦單卡開發（Design-First + 雙模型審查）",
  focusedCardSummary: "動手前先寫 30 行內設計草圖送異模型設計審，兼顧提供端與消費端驗收，收尾加跑雙模型 diff 審查。",
  focusedCardBody: `以單一聚焦卡片節奏完成高風險功能或重構（重構卡建議開新 Session 帶入 \`--persona refactor-engineer\`）：

1. 定界與雙面驗收
- 明確寫出單卡目標與「不做清單」。
- 凡涉及拆解或收窄依賴，驗收必須同時鎖定「提供端（被拆物件）」與「消費端（外部檔案持有具體型別數）」。

2. 寫碼前 5 分鐘輕量設計審查
- 先寫一份 30 行以內的介面與邊界草圖（狀態歸屬、窄介面、呼叫方收窄目標、生命週期與不做清單）；若有看板卡則存成 \`plan\` 文件。
- 載入 \`clawdline\` skill，派 1 位異模型唯讀審查 Child 審這份草圖（若有看板卡一併加上 \`--work-id ITEM_ID\`）：
  \`clawdline dispatch --kind plan_review --claims "" --persona architecture-auditor --permission-mode ask --title "Design review"\`
- 專抓假瘦身（轉發殼、別名、獨立函式偷渡、嵌入、穿透呼叫、共用大袋子）與生命週期風險；有看板卡時將結果存成 \`plan_review --reference TASK_ID\`，先解決設計疑點再動工。

3. 隔離實作與本機驗證
- 在隔離 worktree 實作，嚴守卡片範圍，重構時不夾帶額外行為變更或無關整理。
- 跑完本專案規定的本地檢查、相關測試（含併發／競態測試）與架構守衛，並實測前後數據。

4. 雙模型實作審查
- 提交至分支後，並發派 Claude Code 與 Codex 兩位唯讀 Child（搭配 \`--persona code-reviewer\` 或 \`--persona architecture-auditor\`）審查精準 diff（\`BASE..HEAD\`）。
- 逐一檢核並吸收實質發現，補齊回歸測試並重跑驗證。

5. 合併、本機實測與確認推送
- 合併至本機主分支、清理已落地 worktree，若本專案有本機 Dev 安裝流程則重裝實測。
- 最後建立一張 \`answer\` 便條，附上前後實測數據、驗證結果與 worktree 清理回報，待我確認後再推送遠端與結案看板卡。`,
  auditTitle: "里程碑唯讀架構健檢",
  auditSummary: "嚴格唯讀量測真實展開後的耦合、外部消費端與假瘦身，清楚列出最多 1–2 項值得開刀與該停手的項目。",
  auditBody: `對目前專案執行一次「嚴格唯讀」的真實耦合與架構健康度健檢（禁止修改檔案、基線或自行開卡）。

1. 以官方架構健檢角色啟動
- 若本 Session 未帶 \`architecture-auditor\` 角色，請載入 \`clawdline\` skill 並派送 1 位唯讀 Child 執行盤點：
  \`clawdline dispatch --kind review --claims "" --persona architecture-auditor --permission-mode ask --title "Milestone architecture audit"\`
- 若本 Session 已以 \`--persona architecture-auditor\` 開啟，直接於本 Session 執行。

2. 確認健檢模式與真實量測
- 先確認是「指定區間 diff 健檢（\`BASE..HEAD\`）」還是「當前主分支單點盤點」；單點盤點無可比對前版時，變化量一律標註為無法量測。
- 以唯讀指令實測真實耦合（不採信帳面分數）：
  - 核心型別展開後的可觸達方法與欄位數（含繼承、委託、嵌入）。
  - 吃同一個核心物件的獨立輔助函式數、轉發殼與 re-export 別名數。
  - 外部檔案仍持有具體巨型型別或穿透呼叫（\`obj.Sub.Do(...)\`）的數量。
  - 跨層違規數，以及（若為區間）非測試碼淨行數變化。

3. 輸出精簡健檢報告（必須包含五段）
- 一段式總評：哪些是真簡化、哪些只是換形狀，現在是否還值得繼續做結構重構。
- 實測數據表：列出指令／區間與 \`file:line\` 佐證。
- 值得現在開單卡處理的項目（最多 1–2 項）：說明對穩定度或日常開發的實質收益，並同時寫出提供端與消費端驗收條件。
- 不值得現在動／停手線：哪些純形狀債應留待未來產品功能順手機會式整理。
- 建立一張 \`answer\` 便條，列出「開單一聚焦卡／僅補量尺守衛／正式收手切回產品功能」等完整選項供我決定。`,
  crossReviewSummary: "評估變更面向並派送唯讀跨面向整合審查，揭露遺漏連接點而不替作者合理化。",
  zeroReviewSummary: "召集多角色唯讀審查者與共用事實包，從零重新檢驗既有流程並產出最精簡的目標設計。",
  boardDriveSummary: "從最小可運行路徑出發，逐步推進並勾選 Session 擁有的看板項目直至完成。",
}

export type OfficialPlaybookWordKey = keyof typeof en

export function officialPlaybookWord(key: OfficialPlaybookWordKey): string {
  const out = catalogWord("officialPlaybooks", key)
  if (!out || out === `officialPlaybooks.${key}`) return en[key]
  return out
}
