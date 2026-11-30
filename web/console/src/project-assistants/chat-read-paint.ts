import { useCallback, useLayoutEffect, useRef } from "react"
import type { BotReadObservation } from "./read-observation"

/**
 * Times a chat read from its validated answer to the first frame that shows it.
 * `prepare` hands over the trace of a read whose rows are about to be set; once
 * `committed` changes, the trace marks "committed" and then a paint opportunity
 * two frames later, or finishes early when the page is hidden, blurred or left.
 */
export function useCommittedReadPaint(committed: unknown, rows: unknown) {
  const readyRead = useRef<BotReadObservation | undefined>(undefined)
  const finishCommittedRead = useRef<(() => void) | undefined>(undefined)
  useLayoutEffect(()=>{
    const trace=readyRead.current
    if (!committed || !trace) return
    readyRead.current=undefined
    finishCommittedRead.current?.()
    trace.mark("committed")
    let frame=0
    const finish=(paintOpportunity: boolean)=>{
      cancelAnimationFrame(frame)
      document.removeEventListener("visibilitychange",visibility)
      window.removeEventListener("blur", done)
      window.removeEventListener("pagehide", done)
      finishCommittedRead.current=undefined
      if(paintOpportunity)trace.mark("paint_opportunity")
      trace.finish(paintOpportunity?"paint_opportunity":"committed")
    }
    const done=()=>finish(false)
    const visibility=()=>{if(document.visibilityState==="hidden")done()}
    finishCommittedRead.current=done
    if(document.visibilityState!=="visible"||!document.hasFocus()){done();return}
    document.addEventListener("visibilitychange",visibility)
    window.addEventListener("blur", done)
    window.addEventListener("pagehide", done)
    // A rendering opportunity between callbacks, using the browser's clock.
    frame=requestAnimationFrame(()=>{frame=requestAnimationFrame(()=>finish(true))})
  },[committed,rows])
  useLayoutEffect(()=>()=>{
    finishCommittedRead.current?.()
    readyRead.current?.finish("abandoned")
  },[])
  return useCallback((trace?:BotReadObservation)=>{
    if(!trace)return
    readyRead.current?.finish("abandoned")
    trace.mark("ready")
    readyRead.current=trace
  },[])
}
