import { useEffect, useRef } from "react"
import { MachinePlatformIcon } from "../cloud/MachinePlatformIcon.js"
import { showModalWithoutChoice } from "../modal-focus.js"
import "./machine-choice.css"

interface MachineChoice {
  id: string
  name: string
  platform?: string
}

export function MachineChoiceDialog({ open, title, help, cancel, machines, onClose, onChoose }: {
  open: boolean
  title: string
  help?: string
  cancel: string
  machines: readonly MachineChoice[]
  onClose: () => void
  onChoose: (id: string) => void
}) {
  const dialog = useRef<HTMLDialogElement>(null)
  useEffect(() => {
    const node = dialog.current
    if (!open || !node) return
    showModalWithoutChoice(node)
    return () => node.close()
  }, [open])

  return <dialog ref={dialog} className="cloud-all-machine-dialog" data-modal-dismiss="true"
    aria-label={title} onCancel={event => { event.preventDefault(); onClose() }}>
    <header className="cloud-all-machine-heading">
      <h2>{title}</h2>
      <button className="cloud-all-machine-cancel" type="button" aria-label={cancel} title={cancel} onClick={onClose}>
        <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor"
          strokeWidth="2" strokeLinecap="round" aria-hidden="true"><path d="M6 6l12 12M18 6L6 18" /></svg>
      </button>
    </header>
    {help && <p className="cloud-all-machine-help">{help}</p>}
    <div className="cloud-all-machine-options">{machines.map(machine =>
      <button className="cloud-all-machine-option" key={machine.id} type="button" onClick={() => {
        dialog.current?.close()
        onChoose(machine.id)
      }}>
        <MachinePlatformIcon platform={machine.platform ?? ""} />
        <span className="cloud-all-machine-copy"><strong>{machine.name}</strong>{machine.platform && <small>{machine.platform}</small>}</span>
        <svg className="cloud-all-machine-arrow" aria-hidden="true" viewBox="0 0 24 24" fill="none"
          stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round">
          <path d="m9 5 7 7-7 7" />
        </svg>
      </button>)}</div>
  </dialog>
}
