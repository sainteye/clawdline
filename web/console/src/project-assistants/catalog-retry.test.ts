import {test} from "node:test"
import assert from "node:assert/strict"
import {projectCatalogRetry, readCatalogUntilFinal} from "./catalog-retry.ts"
import {failure} from "./client.ts"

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
