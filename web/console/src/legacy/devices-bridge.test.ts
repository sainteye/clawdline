// The Devices page against a fake account and a fake daemon:
// `node --test web/console/src/legacy/devices-bridge.test.ts`.
//
// Nothing here touches a real account or a real daemon. The page under test is
// the copied module (`js/view/devices.js`), bound exactly as the console binds
// it, so what is being checked is the binding: which list the cards come from,
// and whether the sentence under the heading is true of that list.
//
// The document is a small stand-in rather than a DOM library — the console has
// none, and `bindDevicesPage` touches seven element fields. A stand-in that
// answered more than the page asks would be testing something else.
import { test } from "node:test"
import assert from "node:assert/strict"
import { DEVICES_ELEMENT_IDS, bindDevices, devicesLede, forgetLocalPlatform, localMachineKind, localMachines, offerForgetting, offerLastSeen, offerPairing, openMachinePairing, type DevicesPage, type MachineAnswer, setAccountMachines, setAccountRosterStatus, setMachineForgetting, setMachinePairing } from "./devices-bridge.ts"
import { nextWord } from "../next-strings.ts"

/** One element, with the fields `view/devices.js` reads and writes. */
class Node {
  textContent = ""
  hidden = false
  className = ""
  title = ""
  type = ""
  dataset: Record<string, string> = {}
  onclick: (() => void) | null = null
  children: Node[] = []
  tag: string
  ownerDocument: Doc
  constructor(tag: string, ownerDocument: Doc) {
    this.tag = tag
    this.ownerDocument = ownerDocument
  }
  get firstChild(): Node | null {
    return this.children[0] ?? null
  }
  appendChild(child: Node): Node {
    this.children.push(child)
    return child
  }
  removeChild(child: Node): Node {
    this.children = this.children.filter((c) => c !== child)
    return child
  }
  /** Every descendant with this class, in document order. */
  all(className: string): Node[] {
    const found: Node[] = this.className === className ? [this] : []
    for (const child of this.children) found.push(...child.all(className))
    return found
  }
}

/** The page's seven elements by id, and nothing else. */
class Doc {
  readonly byId = new Map<string, Node>()
  constructor() {
    for (const id of DEVICES_ELEMENT_IDS) this.byId.set(id, new Node("div", this))
    this.byId.set("devices-roster-status", new Node("p", this))
    this.byId.set("devices-roster-retry", new Node("button", this))
  }
  getElementById(id: string): Node | null {
    return this.byId.get(id) ?? null
  }
  createElement(tag: string): Node {
    return new Node(tag, this)
  }
  node(id: string): Node {
    const found = this.byId.get(id)
    if (!found) throw new Error("no element " + id)
    return found
  }
}

/** Two machines on an account, as `CloudClient.machines()` lists them. */
const ACCOUNT: MachineAnswer = {
  machines: [
    {
      id: "machine-one",
      name: "Studio",
      label: "Mac · Studio",
      kind: "mac",
      observedAt: 1,
      freshness: "current",
      pairing: "paired",
      sessions: 2,
      selectable: true,
      autoSelectable: true,
    },
    {
      id: "machine-two",
      name: "host-in-a-datacentre",
      label: "Linux / AWS · host-in-a-datacentre",
      kind: "linux-aws",
      observedAt: 2,
      freshness: "stale",
      pairing: "paired",
      sessions: 0,
      selectable: true,
      autoSelectable: false,
    },
  ],
  syncing: false,
  retryAfterMs: 0,
}

/** A daemon that says what it runs on, and counts how often it was asked. */
function daemon(os: string | null, owner = true) {
  const asked: string[] = []
  const read = ((url: string) => {
    asked.push(url)
    if (url === "/v1/health") {
      return Promise.resolve({ ok: true, status: 200, json: () => Promise.resolve({ ok: true, local_owner: owner }) } as Response)
    }
    if (os === null) return Promise.resolve({ ok: false, status: 403, json: () => Promise.resolve({}) } as Response)
    return Promise.resolve({
      ok: true,
      status: 200,
      json: () => Promise.resolve({ platform: { os, arch: "arm64", capabilities: [] } }),
    } as Response)
  }) as unknown as typeof fetch
  return { asked, read }
}

/** The words the console passes in, read as late as the console reads them. */
const WORDS = {
  thisMachine: () => nextWord("devicesThisMachine"),
  lede: () => nextWord(devicesLede()),
}

function bound(doc: Doc) {
  const started: string[] = []
  const page = bindDevices(doc as unknown as Document, (machine: string) => started.push(machine), WORDS)
  boundPages.push(page)
  return { page, started }
}

const boundPages: DevicesPage[] = []
test.afterEach(() => {
  for (const page of boundPages.splice(0)) page.leave()
  setAccountMachines(null)
  setMachineForgetting(null)
  setMachinePairing(null)
  forgetLocalPlatform()
})

test("an account with two machines draws two cards, not one", async () => {
  setAccountMachines(() => Promise.resolve(ACCOUNT))
  const doc = new Doc()
  const { page } = bound(doc)
  page.enter()
  await page.load()

  const cards = doc.node("devices-rows").all("device-card")
  assert.equal(cards.length, 2, "one card per machine on the account")
  const names = cards.map((card) => card.all("device-card-heading")[0].children[0].textContent)
  assert.deepEqual(names, ["Mac · Studio", "Linux / AWS · host-in-a-datacentre"])
  assert.equal(doc.node("devices-empty").hidden, true)
})

test("an account roster arriving after the Devices page opens redraws its cards", async () => {
  setAccountMachines(() => Promise.resolve({ ...ACCOUNT, machines: [ACCOUNT.machines[0]!] }))
  const doc = new Doc()
  const { page } = bound(doc)
  page.enter()
  await page.load()
  assert.equal(doc.node("devices-rows").all("device-card").length, 1)

  setAccountMachines(() => Promise.resolve(ACCOUNT))
  await new Promise((done) => setImmediate(done))
  assert.equal(doc.node("devices-rows").all("device-card").length, 2,
    "a late account-only registration must appear without leaving the page")
  page.leave()
  setAccountMachines(() => Promise.resolve({ ...ACCOUNT, machines: [ACCOUNT.machines[0]!] }))
  await new Promise((done) => setImmediate(done))
  assert.equal(doc.node("devices-rows").all("device-card").length, 2,
    "a hidden page waits until its next entry")
  page.enter()
  await page.load()
  assert.equal(doc.node("devices-rows").all("device-card").length, 1)
})

test("account registration loading, failure, retry and completion remain distinct from relay status", async () => {
  setAccountMachines(() => Promise.resolve({ ...ACCOUNT, machines: [ACCOUNT.machines[0]!] }))
  const doc = new Doc()
  const { page } = bound(doc)
  page.enter()
  await page.load()
  const status = doc.node("devices-roster-status")
  const retry = doc.node("devices-roster-retry")
  assert.equal(status.textContent, nextWord("devicesRosterLoading"))
  assert.equal(retry.hidden, true)

  let retried = 0
  setAccountRosterStatus("failed", () => { retried += 1 })
  assert.equal(status.textContent, nextWord("devicesRosterFailed"))
  assert.equal(retry.hidden, false)
  retry.onclick?.()
  assert.equal(retried, 1)

  setAccountRosterStatus("ready")
  assert.equal(status.textContent, nextWord("devicesRosterReady"))
  assert.equal(retry.hidden, true)
  page.leave()
})

test("with an account's list under it, the heading says it is the account's", async () => {
  setAccountMachines(() => Promise.resolve(ACCOUNT))
  const doc = new Doc()
  const { page } = bound(doc)
  page.enter()
  await page.load()

  assert.equal(devicesLede(), "devicesLedeAccount")
  assert.equal(doc.node("devices-lede").textContent, nextWord("devicesLedeAccount"))
})

test("with no account list, the page says it is showing one machine and does not claim the account's", async () => {
  const doc = new Doc()
  const { page } = bound(doc)
  page.enter()
  await page.load()

  assert.equal(devicesLede(), "devicesLedeThisMachine")
  const said = doc.node("devices-lede").textContent
  assert.equal(said, nextWord("devicesLedeThisMachine"))
  assert.ok(!said.includes("account,"), "it does not promise a list of the account's machines")
  assert.equal(doc.node("devices-rows").all("device-card").length, 1)
})

test("a Linux daemon's own machine is not called a Mac", async () => {
  const { asked, read } = daemon("linux")
  const answer = await localMachines(nextWord("devicesThisMachine"), read)

  assert.deepEqual(asked, ["/v1/health", "/v1/diagnostics"])
  assert.equal(answer.machines.length, 1)
  const machine = answer.machines[0] as Record<string, unknown>
  assert.equal(machine.platform, "linux")
  assert.equal(machine.kind, "linux")
  assert.equal(machine.label, "Linux · " + nextWord("devicesThisMachine"))
  assert.ok(!String(machine.label).includes("Mac"))
})

test("a Mac is still called one, and the daemon is asked once", async () => {
  const { asked, read } = daemon("darwin")
  const first = await localMachines(nextWord("devicesThisMachine"), read)
  const again = await localMachines(nextWord("devicesThisMachine"), read)

  assert.deepEqual(asked, ["/v1/health", "/v1/diagnostics", "/v1/health"],
    "the platform is cached, but reachability is measured on every draw")
  assert.equal((first.machines[0] as Record<string, unknown>).label, "Mac · This Mac")
  assert.equal((again.machines[0] as Record<string, unknown>).kind, "mac")
})

test("a paired device can see its machine without probing protected diagnostics", async () => {
  const { asked, read } = daemon("darwin", false)
  const answer = await localMachines(nextWord("devicesThisMachine"), read)
  assert.deepEqual(asked, ["/v1/health"])
  assert.equal((answer.machines[0] as Record<string, unknown>).selectable, true)
  assert.equal((answer.machines[0] as Record<string, unknown>).platform, null)
})

test("a daemon that will not say what it is running on is not guessed at", async () => {
  const { read } = daemon(null)
  const answer = await localMachines(nextWord("devicesThisMachine"), read)

  const machine = answer.machines[0] as Record<string, unknown>
  assert.equal(machine.platform, null)
  assert.equal(machine.kind, "unknown")
  assert.equal(machine.label, nextWord("devicesThisMachine"), "no platform word in front of it")
})

test("a local card stops saying online and paired after its daemon stops", async () => {
  let running = true
  const read = ((url: string) => {
    if (url === "/v1/health") {
      if (!running) return Promise.reject(new TypeError("the daemon is not answering"))
      return Promise.resolve({ ok: true, json: () => Promise.resolve({ ok: true, local_owner: true }) } as Response)
    }
    return Promise.resolve({
      ok: true,
      json: () => Promise.resolve({ platform: { os: "darwin", arch: "arm64", capabilities: [] } }),
    } as Response)
  }) as unknown as typeof fetch

  setAccountMachines(() => localMachines(nextWord("devicesThisMachine"), read))
  const doc = new Doc()
  const { page } = bound(doc)
  page.enter()
  await page.load()
  const before = doc.node("devices-rows").all("device-card")[0]!
  assert.equal(before.dataset.connection, "current")
  assert.equal(before.dataset.pairing, "local")
  const beforeFacts = before.all("device-facts")[0]!.children.map((node) => node.textContent)

  running = false
  await page.load()
  const after = doc.node("devices-rows").all("device-card")[0]!
  assert.equal(after.dataset.connection, "unknown", "the card says it cannot measure the stopped daemon")
  assert.equal(after.dataset.pairing, "unknown", "pairing means this browser can read it now")
  assert.notDeepEqual(after.all("device-facts")[0]!.children.map((node) => node.textContent), beforeFacts,
    "the words on the card change when health stops answering")
})

test("the platform words are the ones `machinePresentation` uses", () => {
  assert.equal(localMachineKind("darwin"), "mac")
  assert.equal(localMachineKind("linux"), "linux")
  assert.equal(localMachineKind("windows"), "unknown")
  assert.equal(localMachineKind(null), "unknown")
})

test("a source that cannot answer leaves the page empty rather than showing a machine that is not there", async () => {
  setAccountMachines(() => Promise.reject(new Error("no line")))
  const doc = new Doc()
  const { page } = bound(doc)
  page.enter()
  await page.load()

  assert.equal(doc.node("devices-rows").all("device-card").length, 0)
  assert.equal(doc.node("devices-empty").hidden, false)
})

/** The account with a third machine on it that this browser was never paired with. */
const WITH_UNPAIRED: MachineAnswer = {
  ...ACCOUNT,
  machines: [
    ...ACCOUNT.machines,
    {
      id: "machine-three-c0ffee42",
      name: "build-box",
      label: "Linux · build-box",
      kind: "linux",
      observedAt: 3,
      freshness: "current",
      pairing: "not_paired",
      // What the gate passes for a machine whose sessions it cannot read: no count at all.
      selectable: false,
      autoSelectable: false,
    },
  ],
}

const PAIR_WORDS = {
  pair: () => nextWord("cloudPair"),
  pairOne: (machine: string) => nextWord("cloudPairOne", { machine }),
  help: () => nextWord("devicesPairHelp"),
}

test("a card for a machine this browser is not paired with gets a Pair button that names it", async () => {
  setAccountMachines(() => Promise.resolve(WITH_UNPAIRED))
  const asked: string[] = []
  setMachinePairing((machine: string) => asked.push(machine))
  const doc = new Doc()
  const { page } = bound(doc)
  page.enter()
  await page.load()

  const rows = doc.node("devices-rows")
  assert.equal(offerPairing(rows, PAIR_WORDS), 1, "one card, the unpaired one")
  const card = rows.children[2]
  const pair = card.all("device-start device-pair")
  assert.equal(pair.length, 1)
  assert.equal(pair[0].textContent, nextWord("cloudPair"))
  assert.equal(pair[0].title, nextWord("cloudPairOne", { machine: "Linux · build-box" }))
  pair[0].onclick?.()
  assert.deepEqual(asked, ["machine-three-c0ffee42"], "the full id the copied card carries, not its short form")

  // The copied sentence sends a person to "Pair a Browser" on the machine, a
  // control a Linux daemon does not have; with a button on the card, the card
  // says what the button does instead.
  assert.equal(card.all("device-help")[0].textContent, nextWord("devicesPairHelp"))
  for (const paired of rows.children.slice(0, 2)) assert.equal(paired.all("device-start device-pair").length, 0)

  assert.equal(offerPairing(rows, PAIR_WORDS), 0, "a card already carrying the button is left alone")
  assert.equal(card.all("device-start device-pair").length, 1)
})

test("a terminal refusal can reopen pairing even for a decryptable machine", () => {
  const asked: string[] = []
  assert.equal(openMachinePairing("machine-one"), false)
  setMachinePairing((machine) => asked.push(machine))
  assert.equal(openMachinePairing("machine-one"), true)
  assert.deepEqual(asked, ["machine-one"])
})

test("a machine whose sessions cannot be read is not drawn as having none", async () => {
  setAccountMachines(() => Promise.resolve(WITH_UNPAIRED))
  const doc = new Doc()
  const { page } = bound(doc)
  page.enter()
  await page.load()

  const facts = (card: Node) => card.all("device-facts")[0].children.map((fact) => fact.textContent)
  const rows = doc.node("devices-rows")
  assert.ok(facts(rows.children[1]).some((text) => /^0 /.test(text)), "a paired machine with no sessions says 0")
  assert.ok(!facts(rows.children[2]).some((text) => /^\d+ /.test(text)), "the unpaired one says no number")
})

test("with nothing that can pair, the card keeps the copied sentence and gets no button", async () => {
  setAccountMachines(() => Promise.resolve(WITH_UNPAIRED))
  const doc = new Doc()
  const { page } = bound(doc)
  page.enter()
  await page.load()

  const rows = doc.node("devices-rows")
  assert.equal(offerPairing(rows, PAIR_WORDS), 0)
  assert.equal(rows.children[2].all("device-start device-pair").length, 0)
  assert.notEqual(rows.children[2].all("device-help")[0].textContent, nextWord("devicesPairHelp"))
})

const FORGET_WORDS = {
  forget: () => nextWord("cloudForget"),
  forgetOne: (machine: string) => nextWord("cloudForgetOne", { machine }),
}

test("every account machine card opens the existing Forget action with its full id", async () => {
  setAccountMachines(() => Promise.resolve(ACCOUNT))
  const asked: string[] = []
  setMachineForgetting((machine: string) => asked.push(machine))
  const doc = new Doc()
  const { page } = bound(doc)
  page.enter()
  await page.load()

  const rows = doc.node("devices-rows")
  assert.equal(offerForgetting(rows, FORGET_WORDS), 2)
  const buttons = rows.all("device-start device-forget")
  assert.equal(buttons.length, 2)
  assert.equal(buttons[0].textContent, nextWord("cloudForget"))
  assert.equal(buttons[0].title, nextWord("cloudForgetOne", { machine: "Mac · Studio" }))
  buttons[1].onclick?.()
  assert.deepEqual(asked, ["machine-two"], "the confirmation gets the account row's full id")
  assert.equal(offerForgetting(rows, FORGET_WORDS), 0, "decoration is idempotent")
})

test("account cards say when this browser last saw them, or that it never has", async () => {
  setAccountMachines(() => Promise.resolve({
    ...ACCOUNT,
    machines: [ACCOUNT.machines[0], { ...ACCOUNT.machines[1], observedAt: null, freshness: "unknown" }],
  }))
  const doc = new Doc()
  const { page } = bound(doc)
  page.enter()
  await page.load()

  const rows = doc.node("devices-rows")
  assert.equal(offerLastSeen(rows, { seen: (at) => at ? `seen:${at}` : "never seen" }), 2)
  assert.equal(rows.children[0].all("device-last-seen")[0].textContent, "seen:1")
  assert.equal(rows.children[1].all("device-last-seen")[0].textContent, "never seen")
  assert.equal(offerLastSeen(rows, { seen: () => "again" }), 0, "the evidence is added once")
})

test("a locally served Devices page offers no account revoke", async () => {
  const doc = new Doc()
  const { page } = bound(doc)
  page.enter()
  await page.load()

  assert.equal(offerForgetting(doc.node("devices-rows"), FORGET_WORDS), 0)
  assert.equal(doc.node("devices-rows").all("device-start device-forget").length, 0)
})
