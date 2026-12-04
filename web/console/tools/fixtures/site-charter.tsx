// The Bots window with an invented team charter, for the website's
// "What Bots are for" pictures (`src/session/site-shots-charter.e2e.ts`): a
// charter on its 32nd version, whose last four reasons describe a change of
// structure, and the team workflow that structure draws. The names and words
// are invented; "?lang=en" or "?lang=zh-Hant" picks the language of both.
import { bootCatalog } from "../../src/catalog"
import { createCharterFixture } from "../../src/project-assistants/charter-fixture"
import { mountFixture } from "../../src/project-assistants/fixtures"

const en = new URLSearchParams(location.search).get("lang") === "en"

const team = { xavia: "bot-0", atlas: "bot-1", lens: "bot-2", fuse: "bot-3", beacon: "bot-4" }
const bots = [
  { bot_id: team.xavia, name: "Xavia", lead: true }, { bot_id: team.atlas, name: "Atlas" }, { bot_id: team.lens, name: "Lens" },
  { bot_id: team.fuse, name: "Fuse" }, { bot_id: team.beacon, name: "Beacon" },
]

const W = en ? {
  sections: ["## Who does what", "## How a request moves", "## What to ask you", "## How Bots talk to each other"],
  reasons: [
    "New structure: Xavia is only the front desk (review, assign, filter, daily report); all development goes to Atlas (code review, merge, dev, Cloud, Release, CI); Lens / Fuse switch to daily checks and suggestions; Beacon works on its own.",
    "New structure flowchart: Xavia is the front desk and assigns work; Atlas does development, code review, merge, dev builds, deployment, Release and CI; Lens / Fuse run daily checks and make suggestions to Xavia.",
    "New structure: Atlas owns all of development (code review, merge, dev, Cloud, Release, CI) and reports to Xavia.",
    "New structure: Lens switches to a daily UI/UX check (it can also be run by hand) and sends suggestions to Xavia. No per-item acceptance, no code changes.",
  ],
  earlier: (n: number) => `Edit "How a request moves" (${n})`,
  states: { take: "Takes the request", review: "Review, assign", build: "Build, merge", dev: "Dev build, deploy", ux: "Daily UI/UX check",
    perf: "Daily perf check", report: "Daily report", filter: "Filter suggestions", done: "Done" },
  labels: { assign: "assign", reviewed: "reviewed", daily: "daily", work: "suggestions become work" },
} : {
  sections: ["## 誰負責什麼", "## 一件事怎麼走", "## 什麼要問你", "## Bot 之間怎麼溝通"],
  reasons: [
    "新結構：Xavia 只當前台（審查、分派、過濾、日報）；開發全部交給 Atlas（含 code review、合併、dev、Cloud、Release、CI）；Lens / Fuse 改成每日檢查並提建議；Beacon 獨立作業。",
    "新結構流程圖：Xavia 是前台並分派工作；Atlas 負責開發、code review、合併、dev 安裝、部署、Release 和 CI；Lens / Fuse 每日檢查並向 Xavia 提建議。",
    "新結構：Atlas 負責全部開發（code review、合併、dev、Cloud、Release、CI），並向 Xavia 回報。",
    "新結構：Lens 改成每日 UI/UX 檢查（也可以手動執行），把建議交給 Xavia。不逐項驗收，不改程式碼。",
  ],
  earlier: (n: number) => `編輯「一件事怎麼走」（${n}）`,
  states: { take: "接需求", review: "審查・分派", build: "開發・合併", dev: "dev 安裝・部署", ux: "每日 UI/UX 檢查",
    perf: "每日效能檢查", report: "日報", filter: "過濾建議", done: "完成" },
  labels: { assign: "分派", reviewed: "審過", daily: "每日", work: "建議變成工作" },
}

const text = (n: number) => W.sections.map((heading, i) => `${heading}\n\n${i === 1 ? `${n}.` : "-"} ${W.reasons[Math.min(3, Math.max(0, n - 29))]}\n`).join("\n")
// Versions 1–28 are ordinary edits; 29–32 are the change of structure the post is about, and
// saving the workflow makes version 33.
const versions = Array.from({ length: 32 }, (_, i) => ({ text: text(i + 1), author: "person" as const, reason: i < 28 ? W.earlier(i + 1) : W.reasons[i - 28] }))

const S = W.states, L = W.labels
const state = (id: string, title: string, bot_id: string, kind: "start" | "step" | "done" = "step") => ({ id, title, bot_id, kind, note: "" })
const go = (from: string, to: string, label = "", kind: "normal" | "pass" | "return" = "normal") => ({ from, to, label, kind })
const workflow = {
  states: [state("take", S.take, team.xavia, "start"), state("review", S.review, team.xavia), state("build", S.build, team.atlas),
    state("dev", S.dev, team.atlas), state("ux", S.ux, team.lens), state("perf", S.perf, team.fuse), state("report", S.report, team.xavia),
    state("filter", S.filter, team.xavia), state("done", S.done, "", "done")],
  transitions: [go("take", "review"), go("review", "build", L.assign), go("build", "dev", L.reviewed, "pass"), go("dev", "ux", L.daily),
    go("dev", "perf"), go("dev", "report"), go("ux", "filter"), go("perf", "filter"), go("filter", "review", L.work, "return"), go("report", "done")],
}

export async function mountSiteCharter() {
  await bootCatalog(tag => `/catalog/${tag}.json`)
  mountFixture()
  const controls = (window as unknown as { botsFixture: { a: object; b: object } }).botsFixture
  const studio = createCharterFixture("studio", [{ project_id: "project", bots, versions, workflow }])
  const notebook = createCharterFixture("notebook", [{ project_id: "project", bots }])
  Object.assign(controls.a, { canCharters: studio.canCharters, canRemoveCharter: studio.canRemoveCharter, canCharterConflicts: studio.canCharterConflicts,
    canCharterPlaybooks: () => true, canCharterWorkflow: () => true, charterRequest: studio.charterRequest })
  Object.assign(controls.b, { canCharters: notebook.canCharters, canRemoveCharter: notebook.canRemoveCharter, canCharterConflicts: notebook.canCharterConflicts, charterRequest: notebook.charterRequest })
  Object.assign(window, { charterFixture: { studio, notebook } })
}
