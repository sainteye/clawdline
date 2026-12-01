import {test} from "node:test"
import assert from "node:assert/strict"
import {followUpLines} from "./routine-follow-up.ts"

test("a titled follow-up leads with its plain title and keeps the Bot's note for the disclosure",()=>{
  assert.deepEqual(followUpLines({title:"確認 dev 安裝有沒有完成",name:"確認 dev 安裝有沒有完成",instruction:"Check the detached dev install of 107b44177"}),{line:"確認 dev 安裝有沒有完成",note:"Check the detached dev install of 107b44177"})
  assert.deepEqual(followUpLines({title:"Check the build",name:"Check the build",instruction:"Check the build"}),{line:"Check the build",note:""},"a note that only repeats the title is not offered twice")
})

test("a follow-up saved before titles existed still shows its note as the line",()=>{
  assert.deepEqual(followUpLines({name:"Follow-up / 後續追蹤",instruction:"Pending for the person: (1) After Root 264457dd"}),{line:"Pending for the person: (1) After Root 264457dd",note:""})
  assert.deepEqual(followUpLines({title:"",name:"Synthetic",instruction:""}),{line:"Synthetic",note:""})
})
