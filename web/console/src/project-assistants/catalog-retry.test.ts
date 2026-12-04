import {test} from "node:test"
import assert from "node:assert/strict"
import type * as W from "@clawdline/contract"
import {projectCatalogRetry, readCatalogUntilFinal} from "./catalog-retry.ts"
import {failure, type SourceClient} from "./client.ts"
import {projectCatalog, resolveProjectCatalogDisplay} from "./project-catalog-read.ts"

const flush=()=>new Promise<void>(r=>setImmediate(r))
class FakeDocument extends EventTarget {
  visibilityState="visible"
  set(state:string){this.visibilityState=state;this.dispatchEvent(new Event("visibilitychange"))}
}

test("a Project catalog that failed in transit is read again until its names arrive",async t=>{
  t.mock.timers.enable({apis:["setTimeout"]})
  let calls=0
  const names=readCatalogUntilFinal(async()=>{calls++;if(calls<3)throw failure("pa_offline");return "names"},new AbortController().signal,new FakeDocument())
  await flush();assert.equal(calls,1)
  t.mock.timers.tick(projectCatalogRetry.firstMs);await flush();assert.equal(calls,2)
  t.mock.timers.tick(projectCatalogRetry.firstMs);await flush();assert.equal(calls,2,"the second wait doubles")
  t.mock.timers.tick(projectCatalogRetry.firstMs);await flush()
  assert.equal(await names,"names");assert.equal(calls,3)
})

test("a refusal the source will repeat is not asked again",async()=>{
  let calls=0
  await assert.rejects(readCatalogUntilFinal(async()=>{calls++;throw failure("pa_scope_denied")},new AbortController().signal))
  assert.equal(calls,1)
})

test("a hidden page waits until it is shown before asking again, and an abandoned read stops",async t=>{
  t.mock.timers.enable({apis:["setTimeout"]})
  const doc=new FakeDocument(),control=new AbortController()
  let calls=0
  const names=readCatalogUntilFinal(async()=>{calls++;if(calls<2)throw new TypeError("network");return "names"},control.signal,doc)
  await flush();doc.set("hidden")
  t.mock.timers.tick(projectCatalogRetry.ceilingMs*4);await flush();assert.equal(calls,1)
  doc.set("visible");await flush()
  assert.equal(await names,"names");assert.equal(calls,2)

  let more=0
  const abandoned=readCatalogUntilFinal(async()=>{more++;throw failure("pa_offline")},control.signal,doc)
  await flush();control.abort();await assert.rejects(abandoned)
  t.mock.timers.tick(projectCatalogRetry.ceilingMs);await flush();assert.equal(more,1)
})

test("waits never exceed the registered ceiling",async t=>{
  t.mock.timers.enable({apis:["setTimeout"]})
  const control=new AbortController()
  let calls=0
  void readCatalogUntilFinal(async()=>{calls++;throw failure("pa_offline")},control.signal).catch(()=>{})
  await flush()
  for(let i=0;i<8;i++){t.mock.timers.tick(projectCatalogRetry.ceilingMs);await flush()}
  assert.equal(calls,9)
  control.abort();await flush()
})

test("waking on live reconnect retries immediately, resets backoff, and still respects hidden tabs",async t=>{
  t.mock.timers.enable({apis:["setTimeout"]})
  const doc=new FakeDocument(), listeners=new Set<()=>void>()
  const wake=(fn:()=>void)=>{listeners.add(fn);return()=>{listeners.delete(fn)}}
  const trigger=()=>{for(const fn of [...listeners])fn()}
  let calls=0
  const result=readCatalogUntilFinal(async()=>{calls++;if(calls<4)throw failure("pa_offline");return "ready"},new AbortController().signal,doc,wake)
  await flush();assert.equal(calls,1)
  // After one 5s failure we enter a 10s wait; waking fires immediately without waiting out 10s.
  t.mock.timers.tick(projectCatalogRetry.firstMs);await flush();assert.equal(calls,2)
  trigger();await flush();assert.equal(calls,3,"live wake interrupts the 10s backoff immediately")
  // Backoff was reset to firstMs (5s), and a hidden tab defers until visible again.
  doc.set("hidden")
  trigger();await flush();assert.equal(calls,3,"hidden page does not send while hidden")
  doc.set("visible");await flush()
  assert.equal(await result,"ready");assert.equal(calls,4)
})

test("roster catalog reads omit include_known while picker reads keep it, and summary labels fill names immediately",async()=>{
  const seen: W.ProjectAssistantProjectsRequest[] = []
  const source = {
    machineID: "mac-1",
    authorizationRevision: "rev-1",
    async projects(request: W.ProjectAssistantProjectsRequest): Promise<W.ProjectAssistantProjectsResponse> {
      seen.push(request)
      return {
        contract_version: "project-assistants.v1",
        source: { machine_id: "mac-1", state: "online", access: "interactive", readable: true, writable: true, fresh: true, observed_at: "", capabilities: [] },
        revision: "cat-1",
        agents: ["claude"],
        items: [{ label: "Catalog Alpha", target: { machine_id: "mac-1", project_id: "p-1" } }],
        has_more: false,
        next_cursor: "",
      }
    },
  } as unknown as SourceClient

  await projectCatalog(source, () => [source], new AbortController().signal, { includeKnown: false })
  await projectCatalog(source, () => [source], new AbortController().signal)
  assert.equal(seen[0].include_known, undefined, "roster catalog skips expensive known-directory discovery")
  assert.equal(seen[1].include_known, true, "create-Bot picker keeps include_known")

  const summaryBot = (id: string, kind: W.ProjectAssistantProjectKind, projectID: string, projectLabel?: string): W.ProjectAssistantBotSummary => ({
    bot: { key: { machine_id: "mac-1", bot_id: id }, project: { machine_id: "mac-1", project_id: projectID, canonical_id: projectID, kind }, conversation_id: "c-" + id, name: id, agent: "claude", permission_policy: "ask", appearance: { shape: "blob", color: "#123456" }, instructions: { text: "", revision: 1, role_snapshot_ref: "" }, version: 1, created_at: "2026-12-04T00:00:00Z", updated_at: "2026-12-04T00:00:00Z" },
    project_label: projectLabel,
    source: { machine_id: "mac-1", state: "online", access: "interactive", readable: true, writable: true, fresh: true, observed_at: "", capabilities: [] },
    activity: "", activity_at: "2026-12-04T00:00:00Z", latest_message: "", unread_count: 0, pending_permissions: 0, version: 1,
    read_cursor: { key: { machine_id: "mac-1", bot_id: id }, conversation_id: "c-" + id, reader_id: "r", message_seq: 0 },
  })
  const items = [
    summaryBot("b1", "repository", "p-1", "Summary Alpha"),
    summaryBot("b2", "repository", "p-2", "Summary Beta"),
    summaryBot("b3", "personal", "personal-1", "Should Ignore"),
  ]
  const beforeCatalog = resolveProjectCatalogDisplay([source], new Map(), items)
  assert.equal(beforeCatalog.projectNames.get(JSON.stringify(["mac-1", "p-1"])), "Summary Alpha")
  assert.equal(beforeCatalog.projectNames.get(JSON.stringify(["mac-1", "p-2"])), "Summary Beta")
  assert.equal(beforeCatalog.projectNames.has(JSON.stringify(["mac-1", "personal-1"])), false)

  const loaded = new Map([["mac-1", { revision: "rev-1", items: new Map([["p-1", { label: "Catalog Alpha", target: { machine_id: "mac-1", project_id: "p-1" } }]]) }]])
  const afterCatalog = resolveProjectCatalogDisplay([source], loaded, items)
  assert.equal(afterCatalog.projectNames.get(JSON.stringify(["mac-1", "p-1"])), "Catalog Alpha", "authoritative catalog name wins over summary fallback")
  assert.equal(afterCatalog.projectNames.get(JSON.stringify(["mac-1", "p-2"])), "Summary Beta", "summary label remains for projects not yet in catalog")
})
