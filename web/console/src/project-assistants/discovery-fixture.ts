// Deterministic discovery data for the real Chat and full-screen workspace.
import type {ProjectAssistantReadViewResponse} from "@clawdline/contract"
import type {DiscoveryProposal,DiscoveryRound,DiscoverySource,DiscoveryWork} from "./discovery-model"
import type {fixtureSource} from "./fixtures"

const asset={worker_id:"thread-round-one",message_id:"mock-message",output_id:"mock-output",kind:"html" as const}
const beforeAsset={...asset,message_id:"before-message",output_id:"before-output",kind:"image" as const}
const afterAsset={...beforeAsset,message_id:"after-message",output_id:"after-output"}
const title="Checkout keeps the Apply button visible"

const before={steps:["Open checkout","Enter the discount code","Dismiss the keyboard","Apply the code"],seconds:6,asset:beforeAsset}
const after={steps:["Enter the discount code","Apply the code"],seconds:2,asset:afterAsset,comparable:true}
const makeFinding=(id:string,title:string):DiscoveryProposal=>({
  id,title,state:"pending",version:1,revisit:false,deployed:false,
  finding:{round_id:"round-one",type:"ui",topic:id,before,after,benefit:"Two fewer steps",source:"390px checkout walkthrough",source_kind:"walkthrough",size:"small"},
})

export function setupDiscoveryFixture(source:ReturnType<typeof fixtureSource>,started:boolean,queued=false) {
  const findings=[makeFinding("first",title),makeFinding("second","Checkout retains the pickup store"),
    makeFinding("third","Shipping appears in the order total"),makeFinding("fourth","The receipt names the payment method")]
  findings[1].finding.after={...after,asset,comparable:false}
  let status=queued?"waiting":started?"active":"succeeded",unseen=false,storeRules:{id:string;topic:string;reason?:string}[]=[]
  let judgedReads=0
  const running=()=>status==="waiting"||status==="active"
  const rows=(group?:string)=>findings.filter(f=>group==="judged"?f.state!=="pending":f.state==="pending"&&(group==="revisit")===f.revisit)
  Object.assign(window,{fixtureDiscovery:{
    judgedReads:()=>judgedReads,
    round(next:string){status=next;unseen=!running()},
    work(next:DiscoveryWork["state"],handoff?:DiscoveryWork["handoff"]){
      const row=findings.find(f=>f.state==="accepted")
      if(row?.work){
        row.work={...row.work,state:next,handoff,...(next==="implementing"?{task_id:"worker-1",worker_session:"session-1",worker_terminal:"terminal-1"}:{})}
        row.deployed=next==="deployed"
      }
    },
  }})
  const round=():DiscoveryRound=>({id:"round-one",project_id:"shop",project_name:"Example Shop",focus:"Mobile checkout at 390 px.\nWalk the discount code, shipping and payment steps the way a returning customer would.\nCompare each screen with the desktop flow and note anything that takes an extra tap.",title:"Phone checkout",
    card_message_id:"discovery-origin",sources:["Mobile checkout"],started_at:"2026-12-04T04:00:00Z",
    status,waiting_for_reply:status==="waiting",time_budget:3600,progress:status==="waiting"?{looking_at:"",found:0,discarded:0}:{looking_at:"Checkout · payment",found:4,discarded:1},
    work:findings.find(f=>f.state==="accepted")?.work,
    pending:rows("pending").length,accepted:findings.filter(f=>f.state==="accepted").length})
  const capability:DiscoverySource={
    canDiscovery:()=>true,
    discovery:async <T>(_key:unknown,q:Parameters<NonNullable<DiscoverySource["discovery"]>>[1])=>{
      if(q.collection==="projects")return (started?[{id:"shop",name:"Example Shop",pending:rows("pending").length,rounds:1,running:running(),unseen},
        {id:"guide",name:"Example Guide",pending:1,rounds:1,running:false,unseen:false}]:[]) as T
      const offset=q.offset??0
      if(q.collection==="rounds"||q.collection==="cards")return {items:started&&q.project_id!=="guide"?[round()]:[],next:0} as T
      if(q.collection==="findings"){
        if(q.group==="judged")judgedReads++
        const list=q.project_id==="guide"?rows(q.group).slice(0,1):rows(q.group)
        const filtered=q.type?list.filter(f=>f.finding.type===q.type):list
        const start=q.cursor?filtered.findIndex(f=>f.id===q.cursor)+1:0
        const items=filtered.slice(start,start+3)
        return {items,next:filtered.length>start+3?items.at(-1)?.id:""} as T
      }
      if(q.collection==="rules")return {items:storeRules.slice(offset,offset+3),next:storeRules.length>offset+3?offset+3:0} as T
      return {items:[{id:"removed",title:"Already visible on a receipt",reason:"no_after_mock",round_id:"round-one"}],next:0} as T
    },
    discoveryAction:async(_key,q)=>{
      if(q.action==="seen"){if(!running()&&!rows("pending").length)unseen=false;return {ok:true}}
      if(q.action==="stop"){status="cancelled";unseen=true;return {ok:true}}
      if(q.action==="save_rule"){
        storeRules.push({id:q.topic!,topic:q.topic!})
        return {ok:true}
      }
      if(q.action==="remove_rule"){
        storeRules=storeRules.filter(r=>r.id!==q.id)
        return {ok:true}
      }
      const row=findings.find(f=>f.id===q.id)
      if(!row||row.version!==q.version)return {ok:false}
      row.version++
      row.state=q.decision==="accept"?"accepted":q.decision==="reject"?"rejected":"pending"
      row.work_id=row.state==="accepted"?"card-test":undefined
      row.work=row.work_id?{work_id:row.work_id,project_id:"shop",proposal_id:row.id,title:row.title,state:"workCreated"}:undefined
      row.deployed=false
      row.revisit=q.decision==="revisit"
      row.reason=q.reason
      if(q.dont_raise)storeRules.push({id:row.id,topic:row.finding.topic,reason:q.reason})
      return {ok:true,version:row.version,work_id:row.state==="accepted"?"card-test":undefined}
    },
  }
  const baseOutput=source.output!.bind(source)
  Object.assign(source,{discoverySource:capability,output:async(...args:Parameters<typeof baseOutput>)=>{
    const [q]=args
    if(q.id!==asset.output_id&&q.id!==beforeAsset.output_id&&q.id!==afterAsset.output_id)return baseOutput(...args)
    const image=q.id!==asset.output_id
    const name=q.id===beforeAsset.output_id?"before":"after"
    const html="<style>body{margin:24px;background:#f4f0e5;color:#332a1c;font:18px system-ui}main{width:850px;margin:auto;border-right:8px solid #945820}button,input{font:inherit;padding:7px}</style><main><h2>Checkout</h2><label>Discount code <input value='SAVE100' size='9'></label> <button>Apply</button></main>"
    const data=image?new Uint8Array(await (await fetch("/"+name+".png",{signal:args[1]})).arrayBuffer()):new TextEncoder().encode(html)
    const digest=await crypto.subtle.digest("SHA-256",data)
    const sha256=Array.from(new Uint8Array(digest),byte=>byte.toString(16).padStart(2,"0")).join("")
    return {contract_version:"project-assistants.v1",key:q.key,conversation_id:q.conversation_id,message_id:q.message_id,
      offset:0,data:btoa(Array.from(data,byte=>String.fromCharCode(byte)).join("")),source:(await source.status(args[1])).sources[0],
      output:{id:q.id,name:image?"checkout-"+name+".png":"Checkout mockup",bytes:data.length,sha256,artifact_id:image?"":"stable-mock"}}
  }})
  return (page:ProjectAssistantReadViewResponse)=>{
    if(!started||page.head.key.bot_id!==source.bots[0].key.bot_id||!page.snapshot)return page
    const at="2026-12-04T04:00:00Z"
    for(const [index,fact] of [{id:"discovery-origin",kind:"user" as const,text:"Review checkout at phone width"},
      {id:"discovery-reply",kind:"assistant" as const,text:"I started a discovery round in the background."}].entries()){
      const seq=page.head.conversation.last_message_seq+index+1
      const message={...fact,seq,at,fence:page.head.current_fence,turn_id:"discovery-turn",quote_message_id:""}
      page.items.push({id:message.id,kind:"message",message,anchor_message_seq:seq,observed_event_seq:page.head.event_frontier})
    }
    page.head.conversation.last_message_seq+=2
    return page
  }
}
