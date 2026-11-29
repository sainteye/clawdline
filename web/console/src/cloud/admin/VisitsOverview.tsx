import { useState } from "react"
import { useRead } from "../../reads/hooks.js"
import { failureSentence } from "../../refusals/refusal-text.js"
import { HourlyVisitChart } from "./HourlyVisitChart.js"
import { demoVisits, readVisits, visitDailyAccounts, visitHourlyValues, VISIT_BOUNDS, type VisitGroup, type Visits } from "./visits.js"
import type { Say } from "./words.js"

export function VisitsOverview({ apiOrigin, demo, refreshToken, say, locale }: { apiOrigin: string; demo: boolean; refreshToken: string; say: Say; locale: string }) {
  const [days,setDays]=useState(1), [page,setPage]=useState(1), [pagesPage,setPagesPage]=useState(1)
  const read=useRead(JSON.stringify([apiOrigin,demo,refreshToken,days,page,pagesPage]),signal=>{
    const abort=new AbortController(), timeout=setTimeout(()=>abort.abort("analytics_timeout"),VISIT_BOUNDS.readMs), stop=()=>abort.abort(signal.reason)
    signal.addEventListener("abort",stop)
    return (demo?Promise.resolve(demoVisits(days,page)):readVisits(fetch,apiOrigin,days,page,abort.signal,pagesPage)).finally(()=>{clearTimeout(timeout);signal.removeEventListener("abort",stop)})
  })
  const state:{kind:"loading"}|{kind:"failed";code:string}|{kind:"ready";data:Visits}=read.status==="ready"&&read.data?{kind:"ready",data:read.data}:read.status==="failed"&&!read.reading?{kind:"failed",code:read.error instanceof Error?read.error.message:"analytics_unavailable"}:{kind:"loading"}
  const n=new Intl.NumberFormat(locale), format=(v:number)=>n.format(v), seconds=(ms:number)=>say("visitsSeconds",{n:format(Math.round(ms/1000))})
  const label=(key:string)=>({reddit:"Reddit",github:"GitHub",google:"Google",bing:"Bing",hackernews:"Hacker News",producthunt:"Product Hunt",x:"X",direct:say("visitsDirect"),other:say("visitsOther"),none:say("visitsNoCampaign"),unknown:say("visitsUnknown"),desktop:say("visitsDesktop"),mobile:say("visitsMobile"),tablet:say("visitsTablet"),browser:say("visitsBrowser"),crawler:say("visitsCrawler"),ai:say("visitsAI")}[key]??key)
  const group=(title:string,rows:VisitGroup[],country=false)=> <section className="adm-panel adm-visit-distribution"><h3 className="adm-h3">{title}</h3>{rows.length?<table className="adm-table"><tbody>{rows.map(r=><tr key={r.key}><th scope="row">{country&&r.key!=="unknown"?new Intl.DisplayNames([locale],{type:"region"}).of(r.key)??r.key:label(r.key)}</th><td className="num">{format(r.views)}</td></tr>)}</tbody></table>:<p>{say("visitsEmpty")}</p>}</section>
  return <section className="adm-visits" aria-labelledby="adm-visits-title">
    <div className="adm-visit-heading"><div><h2 id="adm-visits-title" className="adm-h2">{say("visitsTitle")}</h2><p className="adm-fine">{say("visitsIntro")}</p></div>
      <label className="adm-visit-period">{say("visitsPeriod")}<select value={days} onChange={e=>{setDays(Number(e.target.value));setPage(1);setPagesPage(1)}}>{[1,7,30,90].map(d=><option key={d} value={d}>{d===1?say("visitsToday"):say("visitsDays",{n:d})}</option>)}</select></label>
    </div>
    {state.kind==="loading"?<div className="adm-panel" role="status" aria-busy="true">{say("visitsLoading")}</div>:state.kind==="failed"?<div className="adm-panel" role="alert"><p>{failureSentence({code:state.code},say("visitsFailed"))}</p><button className="adm-btn" onClick={read.refresh}>{say("tryAgain")}</button></div>:<>
      <p className="adm-fine">{say("visitsCoverage",{time:state.data.started_at.slice(0,16).replace("T"," ")})}</p>
      <p className="adm-fine">{say("visitsHourlyNote")}</p>
      {state.data.hourly===undefined?<p className="adm-fine" role="status">{say("visitsHourlyUnavailable")}</p>:<div className="adm-visit-charts">{([
        ["visitsViews","views"], ["visitsMembers","member_accounts"], ["visitsDuration","duration"], ["visitsRequests","requests"],
      ] as const).map(([title,metric])=>{
        const daily=metric==="member_accounts"?visitDailyAccounts(state.data):null
        return <HourlyVisitChart key={metric} title={say(title)} unit={daily?"day":"hour"} zone={daily?.zone} duration={metric==="duration"} points={daily?.points??visitHourlyValues(state.data.hourly!,metric)}
          summary={metric==="member_accounts"?say("visitsPeriodAccounts",{n:format(state.data.member_accounts)}):undefined} say={say} locale={locale}/>
      })}</div>}
      <section className="adm-panel"><h3 className="adm-h3">{say("visitsPages")}</h3><div className="adm-table-wrap"><table className="adm-table"><thead><tr><th>{say("visitsPage")}</th><th className="num">{say("visitsViews")}</th><th className="num">{say("visitsDuration")}</th></tr></thead><tbody>{state.data.pages.map(r=><tr key={r.key}><th scope="row"><a href={"https://clawdline.com"+r.key+(r.key==="/"?"":"/")} target="_blank" rel="noreferrer">{r.key}</a></th><td className="num">{format(r.views)}</td><td className="num">{r.views?seconds(r.active_ms/r.views):"—"}</td></tr>)}</tbody></table></div>{!state.data.pages.length?<p>{say("visitsEmpty")}</p>:null}<nav className="adm-visit-pager" aria-label={say("visitsPages")}><button className="adm-btn adm-btn-small" disabled={pagesPage<=1} onClick={()=>setPagesPage(p=>p-1)}>{say("visitsPrevious")}</button><span>{say("visitsPagePagination",{page:pagesPage,total:format(state.data.pages_total)})}</span><button className="adm-btn adm-btn-small" disabled={!state.data.pages_more} onClick={()=>setPagesPage(p=>p+1)}>{say("visitsNext")}</button></nav></section>
      <div className="adm-visit-groups">{group(say("visitsSources"),state.data.sources)}{group(say("visitsCampaigns"),state.data.campaigns)}{group(say("visitsDevices"),state.data.devices)}{group(say("visitsAgents"),state.data.agents)}{group(say("visitsCountries"),state.data.countries,true)}</div>
      <p className="adm-fine">{say("visitsUnits")}</p>
      <section className="adm-panel"><h3 className="adm-h3">{say("visitsMemberHistory")}</h3><p className="adm-fine">{say("visitsMemberNote")}</p><div className="adm-table-wrap"><table className="adm-table"><thead><tr><th>{say("visitsAccount")}</th><th>{say("visitsPage")}</th><th>{say("visitsTime")}</th><th className="num">{say("visitsActiveTime")}</th></tr></thead><tbody>{state.data.members.map((r,i)=><tr key={r.account_id+r.at+r.path+i}><td><span>{r.account_name??r.account_id}</span>{r.account_name?<small className="adm-visit-account">{r.account_id}</small>:null}</td><td><a href={"https://clawdline.com"+r.path+(r.path==="/"?"":"/")} target="_blank" rel="noreferrer">{r.path}</a></td><td><time dateTime={r.at}>{r.at.slice(0,19).replace("T"," ")}</time></td><td className="num">{seconds(r.active_ms)}</td></tr>)}</tbody></table></div>{!state.data.members.length?<p>{say("visitsNoMembers")}</p>:null}
      <nav className="adm-visit-pager" aria-label={say("visitsMemberHistory")}><button className="adm-btn adm-btn-small" disabled={page<=1} onClick={()=>setPage(p=>p-1)}>{say("visitsPrevious")}</button><span>{say("visitsPagination",{page,total:format(state.data.members_total)})}</span><button className="adm-btn adm-btn-small" disabled={page*state.data.page_size>=state.data.members_total} onClick={()=>setPage(p=>p+1)}>{say("visitsNext")}</button></nav></section>
    </>}
  </section>
}
