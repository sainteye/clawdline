import { useEffect, useId, useRef, useState } from "react"
import type { ChildTaskRecord, TaskRow } from "@clawdline/contract"
import { catalogFormat, catalogWord } from "../catalog.js"
import { client } from "../client.js"
import { showModalWithoutChoice } from "../modal-focus.js"
import { failureSentence } from "../refusals/refusal-text.js"
import "./child-task-history.css"

export type ChildTaskReference = Pick<TaskRow, "id" | "title" | "state" | "finishedAt" | "child" | "childHistory" | "lingerCloseAt">

export function showsChildTask(task: ChildTaskReference, liveTerminals: ReadonlySet<string>, search: string): boolean {
  return task.childHistory === true && !liveTerminals.has(task.child?.terminalId ?? "") &&
    (!search || task.title.toLocaleLowerCase().includes(search) || task.id.includes(search))
}

export function ChildCloseNotice({ at, id }: { at?: number; id?: string }) {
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
    {expired === deadline || deadline <= Date.now()
      ? catalogWord("session", "childClosePending")
      : catalogFormat("session", "childCloseAt", [time])}
  </time>
}

export function ChildTaskHistory({ tasks, liveTerminals, filter, machine }: {
  tasks: readonly ChildTaskReference[]
  liveTerminals: ReadonlySet<string>
  filter: string
  machine?: string
}) {
  const dialog = useRef<HTMLDialogElement>(null)
  const heading = useId()
  const [selected, setSelected] = useState<ChildTaskReference | null>(null)
  const [record, setRecord] = useState<ChildTaskRecord | null>(null)
  const [error, setError] = useState("")
  const needle = filter.trim().toLocaleLowerCase()
  const rows = tasks.filter(task => showsChildTask(task, liveTerminals, needle))
  const close = () => {
    setSelected(null)
    setRecord(null)
    setError("")
  }
  useEffect(() => {
    if (!selected) return
    showModalWithoutChoice(dialog.current)
    let open = true
    void client.childTaskRecord(selected.id, machine).then(answer => {
      if (!open) return
      if (answer?.id !== selected.id) throw new Error("Unexpected task record")
      setRecord(answer)
    }).catch(cause => {
      if (open) setError(failureSentence(cause, catalogWord("session", "childRecordUnavailable")))
    })
    return () => { open = false }
  }, [selected, machine])
  const shown = record ?? selected
  return <>
    {rows.length > 0 && <details className="child-task-history">
      <summary>{catalogWord("session", "childHistoryHeading")}</summary>
      <ul>{rows.map(task => <li key={task.id}>
        <button type="button" onClick={() => setSelected(task)} aria-haspopup="dialog">
          <span>{task.title || task.id}</span>
          <span>{catalogWord("session", "childRecordOpen")}</span>
        </button>
      </li>)}</ul>
    </details>}
    {shown && <dialog ref={dialog} className="child-task-record" data-modal-dismiss="true" aria-labelledby={heading} onClose={close}>
      <header>
        <h2 id={heading}>{shown.title || shown.id}</h2>
        <button type="button" className="chip" onClick={() => dialog.current?.close()}>{catalogWord("legacy", "webClose")}</button>
      </header>
      <p className="child-task-record-meta">
        {catalogWord("legacy", shown.state === "success" ? "webTaskDone" : "webTaskFailed")}
        {shown.finishedAt ? <> · {new Date(shown.finishedAt * 1000).toLocaleString(document.documentElement.lang || undefined)}</> : null}
      </p>
      {error ? <p role="alert">{error}</p> : record
        ? <p className="child-task-result">{record.summary || catalogWord("session", "childRecordNoSummary")}</p>
        : <p role="status">{catalogWord("session", "childRecordLoading")}</p>}
    </dialog>}
  </>
}
