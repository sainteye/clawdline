import { useEffect, useState, type RefObject } from "react"
import type { Words } from "./words"

/** Whether a reader should count as being at the newest end after the timeline
 * changed size. Collapsing tall content clamps an already-zero scrollTop
 * without a scroll event, so a timeline that now fits must be read as followed. */
export function followsAfterResize(following: boolean, metrics: { scrollHeight: number; clientHeight: number }): boolean {
  return following || metrics.scrollHeight - metrics.clientHeight <= 1
}

/** Messages newer than the last one present when the reader left the newest
 * end. Counting by sequence keeps earlier pages loaded above out of the count. */
export function unseenCount(seqs: readonly number[], base: number | null): number {
  return base === null ? 0 : seqs.filter(seq => seq > base).length
}

/** Re-reads the end after the timeline resized, then keeps a following reader there. */
export function followAfterResize(el: HTMLElement, followingRef: RefObject<boolean>, setFollowing: (following: boolean) => void) {
  if (!followingRef.current && followsAfterResize(false, el)) { followingRef.current = true; setFollowing(true) }
  if (followingRef.current) el.scrollTop = el.scrollHeight
}

/** How many messages arrived below while the reader was away from the end. */
export function useUnseen(following: boolean, messages: readonly { seq: number }[]): number {
  const newest = messages.reduce((top, message) => Math.max(top, message.seq), 0)
  const [base, setBase] = useState<number | null>(null)
  useEffect(() => { setBase(following ? null : old => old ?? newest) }, [following])
  return unseenCount(messages.map(message => message.seq), base)
}

export function ChatJump({shown,working,unseen=0,scroll,followingRef,setFollowing,w}:{
  shown:boolean;working:boolean;unseen?:number;scroll:RefObject<HTMLDivElement|null>;
  followingRef:RefObject<boolean>;setFollowing:(following:boolean)=>void;w:Words
}) {
  const onJump=()=>{
    followingRef.current=true
    setFollowing(true)
    const el=scroll.current
    if(el){
      el.scrollTop=el.scrollHeight
      el.focus({preventScroll:true})
    }
  }
  const label=unseen>0?w.jumpUnseen.replace("{count}",String(unseen)):w.jump
  return <div className="tx-jump pa-jump" data-end="bottom" data-shown={shown?"on":"off"} data-fresh={unseen>0?"on":"off"}>
    <button type="button" className="tx-jump-go" tabIndex={shown?0:-1} aria-hidden={!shown||undefined} title={label} aria-label={working?`${label} · ${w.jumpWorking}`:undefined} onClick={onJump}>
      <svg viewBox="0 0 16 16" aria-hidden="true" fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round"><path d="M8 3v10M3.5 8.5 8 13l4.5-4.5"/></svg>
      <span>{label}</span>
      {working&&<span className="pa-jump-working"><span className="pa-background-mark" data-active="" aria-hidden="true"/>{w.jumpWorking}</span>}
    </button>
  </div>
}
