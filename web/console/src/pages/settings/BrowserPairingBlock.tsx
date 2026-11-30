import "./workflow-settings.css"
import "./window/window.css"
import { useEffect, useRef, useState } from "react"
import { useEvery, useRead } from "../../reads/hooks.js"
import { catalogWord } from "../../catalog.js"
import { failureSentence } from "../../refusals/refusal-text.js"
import { nativePairing, nativePairingAvailable, type NativePairingReply } from "../../cloud/native-pairing.js"
import { localPairing } from "../../cloud/pair-agent.js"
import { PairingQr } from "./window/PairingQr.js"
import type { CloudPairing } from "./cloud.js"

const word = (key: string) => catalogWord("browserPairing", key)

const readStatus = () => nativePairing({ kind: "status" })

/** A website entry to the local handover, still confirmed by the owning Mac. */
export function BrowserPairingBlock({ shown, onPair }: { shown: boolean; onPair?: () => void }) {
  const available = nativePairingAvailable()
  // Read on every arrival; the last answer stays drawn while hidden and while it is read again.
  const statusRead = useRead<NativePairingReply>(shown && available ? "native-pairing-status" : null, readStatus, { keep: true })
  const machine = statusRead.data ?? null
  const [pairing, setPairing] = useState<CloudPairing | null>(null)
  const [code, setCode] = useState("")
  const [busy, setBusy] = useState(false)
  const [said, setSaid] = useState("")
  useEffect(() => {
    if (statusRead.status === "failed") setSaid(failureSentence(statusRead.error, word("failed")))
  }, [statusRead.status, statusRead.error])
  const pairingPace = useRef(() => {})
  const pairingWaits = shown && !!pairing && (pairing.phase === "waiting" || pairing.phase === "sealing")
  // effect-exception(needs-hook): The invitation poll's answer changes pairing.phase, which is part of its own trigger, and invite() writes the same state; useEvery's fixed clock would become a pace counted from each answer under useRead.
  useEffect(() => {
    if (!pairingWaits) return
    let live = true
    let pending = false
    pairingPace.current = () => {
      if (pending) return
      pending = true
      void nativePairing({ kind: "invitation-status" }).then(value => {
        if (live && value.pairing) setPairing(value.pairing)
      }, error => { if (live) setSaid(failureSentence(error, word("failed"))) }).finally(() => { pending = false })
    }
    return () => { live = false; pairingPace.current = () => {} }
  }, [pairingWaits, pairing?.phase])
  useEvery(2000, () => pairingPace.current(), pairingWaits)
  const run = async (work: () => Promise<void>) => {
    if (busy) return
    setBusy(true)
    setSaid("")
    try { await work() }
    catch (error) { setSaid(failureSentence(error, word("failed"))) }
    finally { setBusy(false) }
  }
  const invite = () => void run(async () => {
    const result = await nativePairing({ kind: "invitation", machine_id: machine?.machine_id })
    if (result.pairing) setPairing(result.pairing)
  })
  return <div className="block settings-browser-pairing">
    <b>{word("title")}</b>
    <p className="say">{word("intro")}</p>
    {!available ? <>
      {onPair && <button type="button" className="go chip" onClick={onPair}>{word("pairBrowser")}</button>}
      <details><summary>{word("otherWays")}</summary>
      <p className="say">{word("localOnly")}</p>
      <a className="chip" href="clawdline-next://setup">{word("openSetup")}</a>
      <p className="say">{word("terminal")}</p>
      <p><code>clawdline cloud pair</code></p>
      <button type="button" className="chip" onClick={() => void run(async () => {
        await navigator.clipboard.writeText("clawdline cloud pair")
        setSaid(word("copied"))
      })}>{word("copyCommand")}</button>
      </details>
    </> : <>
      <p className="say">{machine?.machine_name}</p>
      {machine?.pairing_invitation ? <button type="button" className="go chip" disabled={busy} onClick={invite}>{word("qr")}</button>
        : machine && <p className="say">{word("update")}</p>}
      {(pairing?.machine_fingerprint || machine?.fingerprint) && <p>{word("machineFingerprint")}: <code>{pairing?.machine_fingerprint || machine?.fingerprint}</code></p>}
      {pairing?.viewer_fingerprint && <p>{word("viewerFingerprint")}: <code>{pairing.viewer_fingerprint}</code></p>}
      {pairing && <PairingQr pairing={pairing} busy={busy} onRenew={invite} automaticRenew={false} />}
      {pairing?.phase === "paired" && <p role="status">{word("paired")}</p>}
      <details><summary>{word("useCode")}</summary>
      <label htmlFor="settings-browser-pairing-code">{word("code")}</label>
      <textarea id="settings-browser-pairing-code" rows={3} value={code} disabled={busy}
        spellCheck={false} autoCapitalize="off" autoCorrect="off" onChange={event => setCode(event.currentTarget.value)} />
      <button type="button" className="chip" disabled={busy || !machine?.machine_id || !code.trim()}
        onClick={() => void run(async () => {
          const result = await localPairing({ machineID: machine?.machine_id, offer: code.trim() })
          if (!result.ok) throw Object.assign(new Error(result.error), { code: result.error })
          setCode("")
          setSaid(word("paired"))
        })}>{word("submit")}</button>
      </details>
    </>}
    <p className="said" role="status">{said}</p>
  </div>
}
