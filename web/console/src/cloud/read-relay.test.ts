import assert from "node:assert/strict"
import {test} from "node:test"
import {messageSearchRelayRequest} from "./project-assistants-relay.ts"

test("message search is carried as its Cloud word with exactly its own fields",()=>{
  assert.equal(messageSearchRelayRequest("/v1/project-assistant-floors?machine_id=m"),null)
  assert.deepEqual(messageSearchRelayRequest("/v1/project-assistant-message-search?machine_id=m&query=%E9%83%A8%E7%BD%B2"),
    {word:"project-assistants.message-search",kind:"read",fields:{machine_id:"m",query:"部署",bot_id:""},id:""})
  assert.deepEqual(messageSearchRelayRequest("/v1/project-assistant-message-search?machine_id=m&query=ab&bot_id=b")?.fields,{machine_id:"m",query:"ab",bot_id:"b"})
  for(const bad of ["?machine_id=m","?query=ab","?machine_id=m&query=ab&extra=1","?machine_id=m&query=ab&query=cd","?machine_id=m&query=ab&bot_id="])
    assert.throws(()=>messageSearchRelayRequest("/v1/project-assistant-message-search"+bad),bad)
  assert.throws(()=>messageSearchRelayRequest("/v1/project-assistant-message-search?machine_id=m&query=ab",{method:"POST"}))
})
