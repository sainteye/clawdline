/**
 * Every channel the console's parts talk on (`bus.ts`), in one place: its
 * name on the wire, where it travels, what it carries and, for a question,
 * what it answers. Import the channel; never write its name.
 *
 * The target is the one each event had before the bus (2026-11-29): a raw
 * dispatcher outside the console — the macOS shell, an end-to-end test —
 * still reaches its listeners. Only type imports here, so `node --test` loads
 * this file and anything that imports it.
 */
import { askChannel, channel } from "./bus.ts"
import type { WorkV2Item } from "../pages/work/api.ts"
import type { NewWorkItemDraft } from "../pages/work/new-item.ts"
import type { ConfirmRequest, PageRequest } from "../overlays/events.ts"
import type { CopilotFleetRow } from "../realtime/copilot-tools.ts"
import type { CopilotMachine, CopilotOpenRequest, CopilotTitleDetail } from "../realtime/copilot-open.ts"
import type { SessionBoardTarget } from "../session/SessionBoards.tsx"
import type { CodeGraphTarget } from "../codegraph/codegraph.ts"
import type { DocumentsRequest } from "../legacy/documents-bridge.ts"
import type { OpenBotRequest } from "../project-assistants/open-bot.ts"

// ── Overlays and pages: a press opens something the pressed component does not own ──

/** Open Session info for the open Session (`requestInfo`); App answers. */
export const OPEN_INFO = channel("clawdline:open-info")
/** Open the confirmation for one action (`requestConfirm`); App answers. */
export const OPEN_CONFIRM = channel<ConfirmRequest>("clawdline:open-confirm")
/** Move to a page without writing the address (`requestPage`); App answers. */
export const GO_PAGE = channel<PageRequest>("clawdline:go-page")
/**
 * Before the shell hides a page; a page with unsaved work cancels it and
 * calls `retry` once the person decided.
 */
export const BEFORE_PAGE_CHANGE = channel<{ from: string; to: string; retry: () => void }>("clawdline:before-page-change", { cancelable: true })
/** A fleet page reselects the current execution before another close confirmation. */
export const CLOSE_EXECUTION_CHANGED = channel<{ id: string; kind: "end" | "archive" }>("clawdline:close-execution-changed")
/** Open the Snippet / Playbook sheet on the Session on screen. */
export const OPEN_SNIPPETS = channel("clawdline:open-snippets")
/** A request waits in the Snippets mailbox (`session/snippets-request.ts`). */
export const SNIPPETS_REQUEST_WAITING = channel("clawdline:snippets-request-waiting")
/** Put text on the end of the composer; never sends (`appendToComposer`). */
export const COMPOSE_APPEND = channel<{ text: string }>("clawdline:compose-append")
/** `snippetProjectFor` has a new answer for the Session on screen. */
export const SNIPPET_PROJECT_KNOWN = channel("clawdline:snippet-project")
/** Open "my messages" for the Session on screen. */
export const OPEN_USER_MESSAGES = channel("clawdline:open-user-messages")
/** Open the Documents page on one Session. */
export const OPEN_DOCUMENTS = channel<DocumentsRequest>("clawdline:open-documents")
/** A Session documents request waits in the Documents mailbox (`pages/lazy-intents.ts`). */
export const DOCUMENTS_REQUEST_WAITING = channel("clawdline:documents-request-waiting")
/** The Sessions page's terminal address changed (`pages/terminal/navigate.ts`). */
export const TERMINAL_ROUTE = channel("clawdline:terminal-route")
/** Open the onboarding survey's settings. */
export const OPEN_SURVEY = channel("clawdline:open-survey", { target: "window" })
/** Open one Bot's chat by its stable key; the Bots host answers. */
export const OPEN_BOT = channel<OpenBotRequest>("clawdline:open-bot", { target: "window" })
/** A push notification tap named an address on this console (even if already at that hash). */
export const NOTIFICATION_NAVIGATE = channel<string>("clawdline:notification-navigate", { target: "window" })
/** Open the code graph of a Project or Session. */
export const CODEGRAPH_OPEN = channel<CodeGraphTarget>("clawdline:codegraph-open", { target: "window" })
/** The code graph setting was saved; the detail is whether it is on. */
export const CODEGRAPH_SETTING = channel<boolean>("clawdline:codegraph-setting", { target: "window" })
/** Open the browser panel for the Session with this conversation id. */
export const BROWSER_TAKEOVER = channel<string>("clawdline:browser-takeover", { target: "window" })
/** Open the person-owned Board-item flow. */
export const OPEN_NEW_WORK_ITEM = channel<NewWorkItemDraft>("clawdline:open-new-work-item", { target: "window" })
/** Open an existing Board item in the Board's own card. */
export const OPEN_WORK_ITEM = channel<WorkV2Item>("clawdline:open-work-item", { target: "window" })
/** A Board modal intent waits in the Work mailbox (`pages/lazy-intents.ts`). */
export const WORK_INTENT_WAITING = channel("clawdline:work-intent-waiting")

// ── Something changed; whoever shows it reads again ──

/** A Board item changed through this page, after the machine accepted it. */
export const WORK_ITEM_CHANGED = channel("clawdline:work-item-changed", { target: "window" })
/** A Playbook was started from the Snippet sheet; the to-do fold reads again. */
export const PLAYBOOK_STARTED = channel("clawdline:playbook-started")
/** A verified detail read can be newer than either Session list. */
export const SESSION_ATTENTION_READ = channel<{ sessionID: string; count: number }>("clawdline:session-attention-read", { target: "window" })
/** One Session Board source changed; the detail is its key. */
export const SESSION_BOARD_CHANGED = channel<string>("clawdline:session-board-changed", { target: "window" })
/** One Session Board source was read: its unread count. */
export const SESSION_BOARD_INDEX_READ = channel<{ key: string; unread: number }>("clawdline:session-board-index-read", { target: "window" })
/** A menu transition was sent to this Session; its transcript follows. */
export const MENU_FOLLOW = channel<string>("clawdline:menu-follow")
/** A menu key reached this Session (`legacy/waiting-bridge.ts`); the fleet reads again. The detail is its id. */
export const MENU_READ = channel<string>("clawdline:menu-read")
/** The reading machine's relay saw a Session's execution change. */
export const READ_EXECUTION_CHANGED = channel<{ machineID: string; sessionID: string }>("clawdline:read-execution-changed")
/** The waiting card drew a selection (`session/Waiting.tsx`). */
export const RENDERED = channel("clawdline:rendered")
/** A video preview read slot was released. */
export const VIDEO_PREVIEW_SLOT = channel("clawdline:video-preview-slot")
/** The video lightbox opened; card previews pause. */
export const VIDEO_PREVIEW_PAUSE = channel("clawdline:video-preview-pause")
/** The page's address names another Session (history writes fire no hashchange). */
export const SESSION_ADDRESS = channel("clawdline:session-address", { target: "window" })
/** The macOS shell reloaded the configuration (`shell/darwin/main.swift`). */
export const CONFIG_RELOADED = channel("clawdline:config-reloaded", { target: "window" })
/** The macOS shell saw an assistant's setup change (`shell/darwin/main.swift`). */
export const AGENT_SETUP_CHANGED = channel("clawdline:agent-setup-changed", { target: "window" })

// ── The voice copilot asks the page it runs in (`realtime/copilot-open.ts`) ──

/** Open one Session; true once it is open on screen. App answers locally, CloudGate on Cloud. */
export const COPILOT_OPEN = askChannel<CopilotOpenRequest, boolean>("clawdline:copilot-open")
/** A Session's title was saved; the list and the open Session show it at once. */
export const COPILOT_TITLE = channel<CopilotTitleDetail>("clawdline:copilot-title")
/** The machines a Session can start on; CloudGate answers on Cloud. */
export const COPILOT_MACHINES = askChannel<void, CopilotMachine[]>("clawdline:copilot-machines")
/** Every machine's Session rows; CloudGate answers on 所有機器 only. */
export const COPILOT_FLEET = askChannel<void, CopilotFleetRow[] | { error: string }>("clawdline:copilot-fleet")
/** Open one Project's Dev Stack links over the current page. */
export const COPILOT_DEVSTACK = askChannel<{ place: { id: string; label: string } }, boolean>("clawdline:copilot-devstack")
/** The Session Boards the page offers the copilot, answered inside the call. */
export const COPILOT_SESSION_BOARDS = askChannel<void, readonly SessionBoardTarget[]>("clawdline:copilot-session-boards")
