import { useEffect, useState, type ReactNode } from "react"
import { useRead } from "../reads/hooks.js"
import { catalogWord } from "../catalog.js"
import { nativePairing, nativePairingAvailable, type NativePairingReply } from "./native-pairing.js"

const word = (key: string) => catalogWord("browserPairing", key)
const readStatus = () => nativePairing({ kind: "status" })
const readConnection = () => nativePairing({ kind: "connection-status" })
const CONNECTION_READ_MS = 2000
const failureCode = (reason: unknown) => String((reason as { code?: string } | null)?.code || "connection_failed")

/** The native owner can connect an unregistered machine before this viewer has a key. */
export function LocalMachineSetup({ onPair, children }: { onPair?: (machine: { id: string; name: string }) => void; children?: ReactNode }) {
  const available = nativePairingAvailable()
  // The native owner's status, read once; every later answer replaces it.
  const read = useRead(available ? "native-pairing-status" : null, readStatus)
  const status = read.data ?? null
  const setStatus = read.replace
  const [busy, setBusy] = useState(false)
  const [said, setError] = useState("")
  const error = said || (read.status === "failed" ? failureCode(read.error) : "")
  const waiting = status?.connection?.phase === "waiting"
  // While a connection waits for approval, its status is read two seconds after
  // it started waiting and two seconds after each answer; each answer replaces
  // the status and clears the error, and a failure says why.
  const connection = useRead(waiting ? "native-pairing-connection-status" : null, readConnection, { delayMs: CONNECTION_READ_MS, everyMs: CONNECTION_READ_MS })
  useEffect(() => {
    if (connection.error !== undefined) setError(failureCode(connection.error))
    else if (connection.data !== undefined) { setStatus(connection.data); setError("") }
  }, [connection.data, connection.error, setStatus])
  if (!available) return children ?? null
  if (!status) return error ? <div role="region" aria-label={word("connect")}>
    <p role="status">{word("connectFailed")} ({error})</p>
    <button type="button" className="chip" disabled={busy} onClick={() => {
      setBusy(true)
      void nativePairing({ kind: "status" }).then(value => { setStatus(value); setError("") },
        reason => setError(String(reason?.code || "connection_failed"))).finally(() => setBusy(false))
    }}>{word("retry")}</button>
  </div> : null
  if (!status.native_setup) return children ?? null
  const ready = !!status.configured && !!status.enabled && !!status.machine_id
  async function connect() {
    if (busy) return
    setBusy(true)
    setError("")
    try { setStatus(await nativePairing({ kind: "connect" })) }
    catch (reason) { setError(String((reason as { code?: string })?.code || "connection_failed")) }
    finally { setBusy(false) }
  }
  return <div role="region" className="cloud-local-setup" aria-label={word("connect")}>
    <p className="fine">{word(ready ? "connected" : "connectIntro")}</p>
    {waiting ? <>
      <p role="status">{word("approve")}</p>
      {status.connection?.user_code && <p><code>{status.connection.user_code}</code></p>}
      {status.connection?.verification_url && <a className="go chip" href={status.connection.verification_url} target="_blank" rel="noreferrer">{word("approvalPage")}</a>}
      <button type="button" className="chip" onClick={() => {
        void nativePairing({ kind: "connection-cancel" }).then(value => { setStatus(value); setError("") },
          reason => setError(String(reason?.code || "connection_failed")))
      }}>{word("stopConnecting")}</button>
    </> : !ready ? <button className="go chip" type="button" disabled={busy} onClick={() => void connect()}>{word("connect")}</button> : <>
      <p>{status.machine_name}</p>
      {onPair && <button className="go chip" type="button" onClick={() => onPair({ id: status.machine_id!, name: status.machine_name || status.machine_id! })}>{word("pairApp")}</button>}
      {children && <details><summary>{word("otherWays")}</summary>{children}</details>}
    </>}
    {status.connection?.phase === "failed" && <p role="status">{word("connectFailed")} ({status.connection.code})</p>}
    {error && <p role="status">{word("connectFailed")} ({error})</p>}
  </div>
}
