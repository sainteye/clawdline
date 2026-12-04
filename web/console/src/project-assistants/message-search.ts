import type * as W from "@clawdline/contract"

/** The daemon's MinMessageSearchRunes: one character matches nearly everything. */
export const MESSAGE_SEARCH_MIN_RUNES = 2
/** Find reads at most this many earlier history pages to reach one match. */
export const MAX_FIND_PAGES = 40
/** Typing pauses this long before chats are searched. */
export const MESSAGE_SEARCH_DELAY_MS = 250

export interface MessageSearchGroup {
  item: W.ProjectAssistantBotSummary
  count: number
  hits: W.ProjectAssistantMessageSearchHit[]
  newest: number
}
export interface MessageSearchAnswer {
  terms: string[]
  groups: MessageSearchGroup[]
  /** Machines too old to search chats. */
  unsupported: string[]
  /** Machines that refused or could not be reached, with the code they answered. */
  failed: {machineID:string;code:string}[]
  truncated: boolean
}

const keyOf=(key:W.ProjectAssistantBotKey)=>JSON.stringify([key.machine_id,key.bot_id])

/** A query the daemon would search, or null for one too short to ask. */
/** Zhuyin symbols and tone marks: a query holding one is still being typed with an input method. */
const COMPOSING=/[\u3100-\u312f\u31a0-\u31bf\u02c7\u02ca\u02cb\u02d9]/u

export function composingQuery(query:string):boolean { return COMPOSING.test(query) }

/** The last query that holds no Zhuyin, so nothing is searched for a half-typed word. */
export function settledQuery(previous:string,typed:string):string { return composingQuery(typed)?previous:typed }

export function searchableQuery(query:string):string|null {
  const trimmed=query.trim()
  if(composingQuery(trimmed))return null
  return [...trimmed.replace(/\s+/g,"")].length>=MESSAGE_SEARCH_MIN_RUNES?trimmed:null
}

/**
 * Joins each machine's answer into one list, newest match first. A Bot this
 * roster does not show (hidden here, or not loaded) is left out, so the
 * results never name a Bot the list cannot open.
 */
export function mergeMessageSearch(answers:readonly {machineID:string;response:W.ProjectAssistantMessageSearchResponse}[],items:readonly W.ProjectAssistantBotSummary[]):Omit<MessageSearchAnswer,"unsupported"|"failed"> {
  const known=new Map(items.map(item=>[keyOf(item.bot.key),item]))
  const groups:MessageSearchGroup[]=[]
  let truncated=false,terms:string[]=[]
  for(const {machineID,response} of answers){
    if(response.machine_id!==machineID)continue
    truncated ||= response.truncated
    if(!terms.length)terms=response.terms
    for(const group of response.bots){
      const item=known.get(keyOf(group.key))
      if(!item||group.key.machine_id!==machineID||!group.hits.length)continue
      groups.push({item,count:group.count,hits:group.hits,newest:Math.max(...group.hits.map(hit=>Date.parse(hit.at)||0))})
    }
  }
  groups.sort((a,b)=>b.newest-a.newest)
  return {terms,groups,truncated}
}

/** Splits text into plain and matching parts, folding ASCII case as the daemon does. */
export function highlightParts(text:string,terms:readonly string[]):{text:string;hit:boolean}[] {
  const fold=(s:string)=>s.replace(/[A-Z]/g,c=>c.toLowerCase())
  const folded=fold(text),wanted=terms.map(fold).filter(Boolean)
  const parts:{text:string;hit:boolean}[]=[]
  let at=0,plain=0
  while(at<text.length){
    const term=wanted.find(t=>folded.startsWith(t,at))
    if(!term){at++;continue}
    if(at>plain)parts.push({text:text.slice(plain,at),hit:false})
    parts.push({text:text.slice(at,at+term.length),hit:true})
    at+=term.length;plain=at
  }
  if(plain<text.length)parts.push({text:text.slice(plain),hit:false})
  return parts
}
