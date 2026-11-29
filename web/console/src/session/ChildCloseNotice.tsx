import { useEffect, useState } from "react"
import { catalogFormat, catalogWord } from "../catalog.js"
import "./child-close-notice.css"

export function ChildCloseNotice({ at, id, botWork }: { at?: number; id?: string; botWork?: boolean }) {
  const deadline = at ? at * 1000 : NaN
  const date = new Date(deadline)
  const valid = Number.isFinite(date.getTime())
  const [expired, setExpired] = useState<number>()
  useEffect(() => {
    if (!valid) return
    const timer = setTimeout(() => setExpired(deadline), Math.max(0, deadline - Date.now()))
    return () => clearTimeout(timer)
  }, [deadline, valid])
  if (!valid) return null
  const locale = document.documentElement.lang || undefined
  const time = date.toLocaleTimeString(locale, { hour: "numeric", minute: "2-digit", second: "2-digit" })
  return <time id={id} className="child-close-notice" dateTime={date.toISOString()} title={date.toLocaleString(locale)}>
    {botWork && <>{catalogWord("session", "botWorkFinished")} · </>}
    {expired === deadline || deadline <= Date.now()
      ? catalogWord("session", "childClosePending")
      : catalogFormat("session", "childCloseAt", [time])}
  </time>
}
