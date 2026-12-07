import type { NextWord } from "../../next-strings.ts"
import { nextWord } from "../../next-strings.ts"
import { sessionsFact } from "../../cloud/unpaired-rows.ts"
import { catalogStrings as T } from "../../catalog.ts"
import { LOCAL_SESSION_MACHINE, machineShortID } from "../../session/session-identity.ts"
import { isLocalOwner, readMachineHealth } from "../../health-feed.ts"

export interface DevicesPage {
  enter(): void
  leave(): void
  load(quiet?: boolean): Promise<void>
}

export type MachineRow = Record<string, unknown>

export interface MachineAnswer {
  machines: MachineRow[]
  syncing?: boolean
  retryAfterMs?: number
}

/** Where this page's machines come from. */
export type MachineSource = () => Promise<MachineAnswer>

/**
 * The two sentences this side of the page needs, read when the page asks.
 *
 * They are passed in because the choice of lede belongs to the page's source,
 * and read late because the catalog lands after the first render
 * (`session/fleet-bridge.ts` `loadStrings`). The session-knowledge decorator below
 * imports this console's own two fixed keys through their source `.ts` path so
 * both Vite and Node's strip-types tests load the same module.
 */
export interface DevicesWords {
  /** `nextWord("devicesThisMachine")`: what to call the machine serving this page. */
  thisMachine(): string
  /** `nextWord(devicesLede())`: the sentence that is true of the list below it. */
  lede(): string
}

export const DEVICES_ELEMENT_IDS = [
  "devices",
  "devices-title",
  "devices-lede",
  "devices-close",
  "devices-status",
  "devices-empty",
  "devices-rows",
] as const

/**
 * The account's machines, when something can list them.
 *
 * The Cloud gate installs its connected client's list here before the console
 * is drawn (`cloud/CloudGate.tsx`); nothing installs one on the console the
 * daemon serves. Passing null puts the page back to the machine serving it,
 * which is what a gate that has lost its line leaves behind.
 */
let account: MachineSource | null = null
let accountRows = new Map<string, MachineRow>()
export type AccountRosterStatus = "idle" | "loading" | "ready" | "failed"
let accountRosterStatus: AccountRosterStatus = "idle"
let retryAccountRoster: (() => void) | null = null
const accountChanges = new Set<() => void>()

function accountChanged(): void {
  for (const changed of accountChanges) changed()
}

export function setAccountMachines(source: MachineSource | null): void {
  if (!account && source) accountRosterStatus = "loading"
  account = source
  if (!source) {
    accountRows = new Map()
    accountRosterStatus = "idle"
    retryAccountRoster = null
  }
  accountChanged()
}

/** The account registration request is separate from the relay inventory. */
export function setAccountRosterStatus(status: Exclude<AccountRosterStatus, "idle">, retry: (() => void) | null = null): void {
  accountRosterStatus = status
  retryAccountRoster = status === "failed" ? retry : null
  accountChanged()
}

/** The last account row the page itself drew, for decorators outside the copied module. */
export function accountMachineRow(id: string): MachineRow | null {
  return accountRows.get(id) ?? null
}

/** Whether an account's list is installed — that is, whether the lede is true. */
export function accountMachinesInstalled(): boolean {
  return account !== null
}

/**
 * The account's machines, for the React machine list that replaces the copied
 * cards on the hosted console (`pages/devices/AccountMachines.tsx`), or null
 * when no account list is installed.
 */
export function readAccountMachines(): Promise<MachineAnswer> | null {
  return account ? account() : null
}

/** Whether the account roster is being read, read, or could not be read, and how to ask again. */
export function accountRoster(): { status: AccountRosterStatus; retry: (() => void) | null } {
  return { status: accountRosterStatus, retry: retryAccountRoster }
}

/** Called whenever the installed list or the roster's status changes. */
export function watchAccountMachines(listener: () => void): () => void {
  accountChanges.add(listener)
  return () => { accountChanges.delete(listener) }
}

/** The sentence this page may put under its heading, for the source it has. */
export function devicesLede(): NextWord {
  return account ? "devicesLedeAccount" : "devicesLedeThisMachine"
}

/**
 * What this daemon says it is running on: `darwin`, `linux`, `windows`, or
 * null where this browser could not be told.
 *
 * `/v1/diagnostics` is this machine's own token's, and a browser opened on
 * this machine is exactly who reads this page, so the answer is normally
 * there. The path is
 * written out rather than taken from `client`, because this module is loaded
 * as it is by `node --test` and the client is a workspace package; the console
 * is served by the daemon it asks, so the path is the whole address.
 *
 * It is asked once per page and remembered, including the failure — an
 * operating system does not change under a running daemon, and a page that
 * could not be told is not going to be told by asking again.
 */
let platform: Promise<string | null> | null = null

export function localPlatform(read: typeof fetch = fetch): Promise<string | null> {
  if (!platform) {
    platform = (async () => {
      const res = await read("/v1/diagnostics", { credentials: "same-origin" })
      if (!res.ok) return null
      const body = (await res.json()) as { platform?: { os?: unknown } }
      const os = body?.platform?.os
      return typeof os === "string" && os ? os : null
    })().catch(() => null)
  }
  return platform
}

/** Ask again on the next call. For the tests, which have no daemon behind them. */
export function forgetLocalPlatform(): void {
  platform = null
}

/**
 * The kind word this page puts in front of the machine's name.
 *
 * It is `machinePresentation`'s mapping (`js/session/selection.js`) for the
 * one platform a local page can name. That function is not called for it
 * because it treats `this-mac` as proof of macOS — the original's local
 * transport was only ever on a Mac — and this daemon also runs where that is
 * false. The opaque `mac_…` ids the control plane mints are the same story and
 * that module says so in as many words: a namespace, not a platform.
 */
export function localMachineKind(os: string | null): "mac" | "linux" | "unknown" {
  return os === "darwin" ? "mac" : os === "linux" ? "linux" : "unknown"
}

/**
 * `machines()` for the console this daemon serves: the machine serving it, and
 * nothing else.
 *
 * Only a machine that says it is a Mac is called one. Where the daemon answers
 * something else, or will not say, the card carries the machine's own words
 * and no platform, because "Mac · This Mac" on a Linux host is the thing this
 * page was in trouble for.
 */
export async function localMachines(thisMachine: string, read: typeof fetch = fetch): Promise<MachineAnswer> {
  const copy = T as Record<string, string>
  const health = await readMachineHealth(read)
  const freshness = health !== null && typeof health === "object" && "ok" in health &&
    typeof health.ok === "boolean" ? "current" : "unknown"
  const os = isLocalOwner(health) ? await localPlatform(read) : null
  const kind = localMachineKind(os)
  const name = kind === "mac" ? copy.webMachineThisMac : thisMachine
  const prefix = kind === "mac" ? copy.webMachineMac : kind === "linux" ? copy.webMachineLinux : ""
  const readable = freshness === "current"
  return {
    machines: [
      {
        id: LOCAL_SESSION_MACHINE,
        name,
        platform: os,
        provider: null,
        kind,
        label: prefix ? prefix + " · " + name : name,
        observedAt: readable ? Date.now() : null,
        freshness,
        pairing: readable ? "local" : "unknown",
        selectable: readable,
        autoSelectable: readable,
      },
    ],
  }
}

/**
 * How a machine this browser is not paired with gets paired, when something
 * here can do it.
 *
 * The copied module draws such a card with `webDevicePairHelp` under it — "Start
 * Pair a Browser on this machine" — which names a control the machine may not
 * have (a Linux daemon has a terminal, not a window) and gives the person
 * nothing to press. The Cloud gate installs the one thing that can finish the
 * job: it opens its pairing card for that machine (`cloud/CloudGate.tsx`,
 * `cloud/pair.ts`). The console the daemon serves installs nothing, and never
 * draws an unpaired card either — the only machine it lists is itself.
 */
let pairing: ((machine: string) => void) | null = null
const actionListeners = new Set<() => void>()

export function setMachinePairing(open: ((machine: string) => void) | null): void {
  pairing = open
  for (const listener of actionListeners) listener()
}

/** A terminal refusal can offer fresh pairing even when old machine data is still decryptable. */
export function openMachinePairing(machine: string): boolean {
  if (!pairing) return false
  pairing(machine)
  return true
}

export function canOpenMachinePairing(): boolean { return pairing !== null }

/** The Cloud gate's existing forget confirmation, opened for one account row. */
let forgetting: ((machine: string) => void) | null = null

export function setMachineForgetting(open: ((machine: string) => void) | null): void {
  forgetting = open
  for (const listener of actionListeners) listener()
}

/** Re-decorate rows when the Cloud gate installs or removes an account action. */
export function watchMachineActions(listener: () => void): () => void {
  actionListeners.add(listener)
  return () => actionListeners.delete(listener)
}

/** A drawn element, as far as `offerPairing` reads one: the DOM's, or a test's stand-in. */
interface Drawn {
  className: string
  title: string
  textContent: string | null
  type?: string
  dataset: Record<string, string | undefined>
  children: ArrayLike<Drawn>
  ownerDocument: { createElement(tag: string): Drawn } | null
  appendChild(child: Drawn): unknown
  onclick: ((this: unknown, ev: never) => unknown) | null
  setAttribute?(name: string, value: string): void
}

/** The words `offerPairing` puts on a card, read when it draws. */
export interface PairWords {
  /** What the button says. */
  pair(): string
  /** What it says to a screen reader, with the machine's name in it. */
  pairOne(machine: string): string
  /** The sentence that replaces the copied one under the card. */
  help(): string
}

/** The existing Cloud forget action's two labels, read in the page's language. */
export interface ForgetWords {
  forget(): string
  forgetOne(machine: string): string
}

/** The one fact the card renderer omits: when this browser last saw the row. */
export interface SeenWords {
  seen(at: number | null): string
}


/** The two honest alternatives to a session count. */
export interface SessionKnowledgeWords {
  unread(): string
  unknown(): string
}

function classes(node: Drawn): string[] {
  return String(node.className || "").split(/\s+/)
}

function childWith(node: Drawn, className: string): Drawn | null {
  for (const child of Array.from(node.children)) if (classes(child).includes(className)) return child
  return null
}

/**
 * Put a Pair button on every card the page drew for a machine this
 * browser is not paired with, and say what it does in place of the sentence
 * that sends the person to a control that may not exist. Answers how many
 * cards it changed.
 *
 * It runs after the cards have drawn — `pages/devices.tsx` watches the
 * list — because the renderer rebuilds its cards
 * whenever what they say changes. So it is idempotent: a card that already
 * carries the button is left alone. The card stores the full id in the short id's title.
 */
export function offerPairing(list: Drawn | null, words: PairWords, open: ((machine: string) => void) | null = pairing): number {
  if (!list || !open) return 0
  let changed = 0
  for (const card of Array.from(list.children)) {
    if (card.dataset.pairing !== "not_paired") continue
    if (childWith(card, "device-pair")) continue
    const heading = childWith(card, "device-card-heading")
    const labelled = heading ? Array.from(heading.children) : []
    const id = labelled.find((node) => node.title)?.title ?? ""
    if (!id || !card.ownerDocument) continue
    const name = labelled[0]?.textContent || id
    const help = childWith(card, "device-help")
    if (help) help.textContent = words.help()
    const button = card.ownerDocument.createElement("button")
    button.type = "button"
    button.className = "device-start device-pair"
    button.textContent = words.pair()
    button.title = words.pairOne(name)
    button.setAttribute?.("aria-label", words.pairOne(name))
    button.onclick = () => open(id)
    card.appendChild(button)
    changed += 1
  }
  return changed
}

/**
 * Put the account's existing Forget action on every account machine card.
 *
 * This does not revoke anything itself. The callback belongs to `CloudGate`,
 * which opens the same named confirmation, sends the same single DELETE and
 * renders the same typed outcome as the machine picker. A locally served page
 * installs no callback and therefore gets no account action.
 */
export function offerForgetting(
  list: Drawn | null,
  words: ForgetWords,
  open: ((machine: string) => void) | null = forgetting,
): number {
  if (!list || !open) return 0
  let changed = 0
  for (const card of Array.from(list.children)) {
    if (childWith(card, "device-forget")) continue
    const heading = childWith(card, "device-card-heading")
    const labelled = heading ? Array.from(heading.children) : []
    const id = labelled.find((node) => node.title)?.title ?? ""
    if (!id || !card.ownerDocument) continue
    const name = labelled[0]?.textContent || id
    const button = card.ownerDocument.createElement("button")
    button.type = "button"
    button.className = "device-start device-forget"
    button.textContent = words.forget()
    button.title = words.forgetOne(name)
    button.setAttribute?.("aria-label", words.forgetOne(name))
    button.onclick = () => open(id)
    card.appendChild(button)
    changed += 1
  }
  return changed
}

/** Add last-seen evidence to each account card, without guessing it from reachability. */
export function offerLastSeen(list: Drawn | null, words: SeenWords): number {
  if (!list || !account) return 0
  offerSessionKnowledge(list)
  let changed = 0
  for (const card of Array.from(list.children)) {
    const heading = childWith(card, "device-card-heading")
    const labelled = heading ? Array.from(heading.children) : []
    const id = labelled.find((node) => node.title)?.title ?? ""
    const row = id ? accountMachineRow(id) : null
    const facts = childWith(card, "device-facts")
    if (!row || !facts || !card.ownerDocument) continue
    if (childWith(facts, "device-last-seen")) continue
    const observed = row.observedAt
    const at = typeof observed === "number" && Number.isFinite(observed) && observed > 0 ? observed : null
    const fact = card.ownerDocument.createElement("span")
    fact.className = "device-last-seen"
    fact.textContent = words.seen(at)
    facts.appendChild(fact)
    changed += 1
  }
  return changed
}

/**
 * Say why a copied card has no session count.
 *
 * `view/devices.js` correctly omits a non-integer; this bridge owns the fact
 * that distinguishes "this browser has no key" from "not answered yet". The
 * account row is the same row handed to the copied renderer, after the Cloud
 * gate removed the client's invented zero.
 */
export function offerSessionKnowledge(
  list: Drawn | null,
  words: SessionKnowledgeWords = {
    unread: () => nextWord("cloudMachineSessionsUnread"),
    unknown: () => nextWord("cloudMachineSessionsUnknown"),
  },
): number {
  if (!list || !account) return 0
  let changed = 0
  for (const card of Array.from(list.children)) {
    const heading = childWith(card, "device-card-heading")
    const labelled = heading ? Array.from(heading.children) : []
    const id = labelled.find((node) => node.title)?.title ?? ""
    const row = id ? accountMachineRow(id) : null
    const facts = childWith(card, "device-facts")
    if (!row || !facts || !card.ownerDocument || childWith(facts, "device-session-knowledge")) continue
    const fact = sessionsFact({
      pairing: typeof row.pairing === "string" ? row.pairing : "unknown",
      sessions: typeof row.sessions === "number" ? row.sessions : undefined,
    })
    if (typeof fact !== "string") continue
    const note = card.ownerDocument.createElement("span")
    note.className = "device-session-knowledge"
    note.textContent = fact === "unread" ? words.unread() : words.unknown()
    facts.appendChild(note)
    changed += 1
  }
  return changed
}

function deviceViewModel(machine: MachineRow) {
  const id = String(machine.id || "")
  const suppliedLabel = String(machine.label || machine.name || "")
  const label = suppliedLabel && suppliedLabel !== id ? suppliedLabel
    : (T.webStartMachine || "Machine") + " · " + machineShortID(id)
  const pairing = machine.pairing === "paired" || machine.pairing === "local"
    ? T.webDevicePaired : machine.pairing === "not_paired" ? T.webDeviceNotPaired : T.webDevicePairingUnknown
  return {
    id, label, identifier: machineShortID(id),
    connection: machine.freshness === "current" ? T.webDeviceOnline
      : machine.freshness === "stale" ? T.webStartMachineStale : T.webCoordUnknown,
    connectionState: String(machine.freshness || "unknown"),
    pairing,
    pairingState: String(machine.pairing || "unknown"),
    pairHelp: machine.pairing === "not_paired" ? T.webDevicePairHelp : "",
    sessions: Number.isSafeInteger(machine.sessions) ? machine.sessions + " " + T.webSessions : "",
    canStart: machine.selectable === true,
  }
}

function deviceCard(doc: Document, row: ReturnType<typeof deviceViewModel>, start: (id: string) => void): HTMLElement {
  const card = doc.createElement("article")
  card.className = "device-card"
  card.dataset.connection = row.connectionState
  card.dataset.pairing = row.pairingState
  card.dataset.voice = ""

  const heading = doc.createElement("div")
  heading.className = "device-card-heading"
  const title = doc.createElement("h2")
  title.textContent = row.label
  const identifier = doc.createElement("code")
  identifier.textContent = row.identifier
  identifier.title = row.id
  heading.appendChild(title)
  heading.appendChild(identifier)
  card.appendChild(heading)

  const facts = doc.createElement("div")
  facts.className = "device-facts"
  for (const value of [row.connection, row.pairing, row.sessions].filter(Boolean)) {
    const fact = doc.createElement("span")
    fact.textContent = value
    facts.appendChild(fact)
  }
  card.appendChild(facts)
  if (row.pairHelp) {
    const help = doc.createElement("p")
    help.className = "device-help"
    help.textContent = row.pairHelp
    card.appendChild(help)
  }
  if (row.canStart) {
    const button = doc.createElement("button")
    button.type = "button"
    button.className = "device-start"
    button.textContent = T.webDeviceNewSession
    button.onclick = () => start(row.id)
    card.appendChild(button)
  }
  return card
}

function watchRoster(doc: Document) {
  const status = doc.getElementById("devices-roster-status")
  const retry = doc.getElementById("devices-roster-retry") as HTMLButtonElement | null
  return () => {
    if (status) status.textContent = !account ? ""
      : nextWord(accountRosterStatus === "ready" ? "devicesRosterReady"
        : accountRosterStatus === "failed" ? "devicesRosterFailed" : "devicesRosterLoading")
    if (retry) {
      retry.hidden = !account || accountRosterStatus !== "failed" || !retryAccountRoster
      retry.textContent = nextWord("devicesRosterRetry")
      retry.onclick = () => retryAccountRoster?.()
    }
  }
}

/** Only the hosted account can list other machines. Locally, show the serving machine. */
export function bindDevices(doc: Document, start: (machine: string) => void, words: DevicesWords): DevicesPage {
  const elements = new Map(DEVICES_ELEMENT_IDS.map((id) => [id, doc.getElementById(id)]))
  const renderRosterStatus = watchRoster(doc)
  let generation = 0
  let signature: string | null = null
  let timer: ReturnType<typeof setTimeout> | null = null

  function text(id: typeof DEVICES_ELEMENT_IDS[number], value: string) {
    const node = elements.get(id)
    if (node && node.textContent !== (value || "")) node.textContent = value || ""
  }

  function draw(machines: MachineRow[]) {
    const list = elements.get("devices-rows")
    if (!list?.ownerDocument) return
    const rows = machines.map(deviceViewModel)
    const nextSignature = JSON.stringify(rows)
    if (nextSignature === signature) return
    signature = nextSignature
    while (list.firstChild) list.removeChild(list.firstChild)
    const empty = elements.get("devices-empty")
    if (empty) empty.hidden = machines.length !== 0
    text("devices-empty", machines.length ? "" : T.webStartMachineNone)
    for (const row of rows) list.appendChild(deviceCard(list.ownerDocument, row, start))
  }

  function clearRetry() {
    if (timer !== null) clearTimeout(timer)
    timer = null
  }

  async function load(quiet?: boolean) {
    const own = ++generation
    clearRetry()
    if (quiet !== true || signature === null) text("devices-status", T.webLoading)
    try {
      const answer = await Promise.resolve().then(() => account ? account() : localMachines(words.thisMachine()))
      accountRows = account
        ? new Map(answer.machines.flatMap((row) => typeof row.id === "string" && row.id ? [[row.id, row] as const] : []))
        : new Map()
      if (own !== generation) return
      text("devices-status", answer.syncing ? T.webLoading : "")
      draw(Array.isArray(answer.machines) ? answer.machines : [])
      const delay = answer.retryAfterMs
      if (answer.syncing && delay !== undefined && Number.isFinite(delay) && delay > 0) {
        timer = setTimeout(() => { timer = null; void load() }, Math.max(1, Math.min(delay, 60 * 1000)))
        if (timer && typeof timer.unref === "function") timer.unref()
      }
    } catch { // refusal-ok: The fallback card renderer has no rows; the hosted roster owns retry and refusal status.
      if (own !== generation) return
      text("devices-status", T.webStartMachineNone)
      draw([])
    }
  }

  const changed = () => {
    renderRosterStatus()
    void load(true)
  }
  return {
    enter() {
      accountChanges.add(changed)
      text("devices-title", T.webDevices)
      text("devices-lede", T.webDevicesLede)
      text("devices-close", T.webClose)
      void load()
      renderRosterStatus()
      const lede = elements.get("devices-lede")
      if (lede) lede.textContent = words.lede()
    },
    leave() {
      accountChanges.delete(changed)
      generation += 1
      signature = null
      clearRetry()
    },
    load,
  }
}
