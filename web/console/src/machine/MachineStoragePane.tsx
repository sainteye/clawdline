import { useState } from "react"
import type { MachineStorageBreakdown } from "@clawdline/contract"
import { asMachineNeedsUpdate } from "@clawdline/core"
import { byteWords, nextWord } from "../next-strings.js"
import { client } from "../client.js"
import { identityOf, useEvery, useRead } from "../reads/hooks.js"
import { NeedsUpdate } from "./NeedsUpdate.js"
import { failureWords, failureWordsLanguage } from "./read.js"
import { storageWord } from "./storage-words.js"
import {
  readMachineStorageBreakdown,
  reclaimReasonWord,
  storageBreakdownPath,
  storageCategoryWord,
  storageManagedByWord,
  storageSharePercent,
} from "./storage.js"

const POLL_WHILE_REFRESHING_MS = 1200

function chinese(): boolean {
  const lang = typeof document === "undefined" ? "" : document.documentElement.lang
  const nav = typeof navigator === "undefined" ? "" : navigator.language
  return /^zh/i.test(lang || nav || "")
}

function formatMeasuredAt(unixSeconds: number): string {
  if (!unixSeconds) return "—"
  return new Date(unixSeconds * 1000).toLocaleString(undefined, { hour12: false })
}

function formatBoundBytes(bytes: number, isLowerBound: boolean): string {
  const formatted = byteWords(bytes)
  return isLowerBound ? storageWord("atLeast", { size: formatted }) : formatted
}

export function MachineStoragePane({ get = globalThis.fetch }: { get?: typeof fetch }) {
  const zh = chinese()
  const [manualBusy, setManualBusy] = useState(false)
  const [manualError, setManualError] = useState<unknown>(null)
  const read = useRead<MachineStorageBreakdown>(
    `machine-storage:${identityOf(get)}`,
    (signal) => readMachineStorageBreakdown(client.url(storageBreakdownPath(false)), get, signal),
    { keep: true },
  )
  const data = read.data ?? null
  useEvery(POLL_WHILE_REFRESHING_MS, () => { void read.refresh() }, !!data?.refreshing)

  const onRefresh = async () => {
    setManualBusy(true)
    setManualError(null)
    try {
      const next = await readMachineStorageBreakdown(client.url(storageBreakdownPath(true)), get)
      read.replace(next)
    } catch (err) {
      setManualError(err)
    } finally {
      setManualBusy(false)
    }
  }

  const loading = read.status === "loading" || read.reading
  const error = manualError ?? (read.status === "failed" ? read.error : null)
  const busy = manualBusy || loading || !!data?.refreshing

  return (
    <div className="machine-storage-pane">
      <div className="machine-storage-head">
        <div className="machine-storage-summary">
          <div>
            <span className="machine-label">{nextWord("machineDiskFree")}</span>
            <strong>
              {data?.disk?.known && data.disk.free_bytes !== undefined
                ? byteWords(data.disk.free_bytes)
                : nextWord("machineStorageUnknown")}
            </strong>
          </div>
          <div>
            <span className="machine-label">{storageWord("total")}</span>
            <strong>
              {data?.known
                ? formatBoundBytes(data.total_bytes, data.is_lower_bound)
                : nextWord("machineStorageUnknown")}
            </strong>
          </div>
          <div>
            <span className="machine-label">{storageWord("measuredAt")}</span>
            <strong>{data ? formatMeasuredAt(data.measured_at) : "—"}</strong>
          </div>
        </div>
        <button
          type="button"
          className="machine-storage-refresh"
          disabled={busy}
          onClick={() => { void onRefresh() }}
        >
          {busy ? storageWord("refreshing") : storageWord("refresh")}
        </button>
      </div>

      {error ? (
        asMachineNeedsUpdate(error)
          ? <NeedsUpdate update={asMachineNeedsUpdate(error)} className="machine-verdict" />
          : <p className="machine-verdict" data-level="warn" lang={failureWordsLanguage(error)}>{failureWords(error, zh)}</p>
      ) : null}

      {!data && loading ? <p className="machine-note" role="status">{storageWord("loading")}</p> : null}

      {data && data.known ? (
        <ul className="machine-storage-buckets">
          {data.buckets.map((bucket) => {
            const share = storageSharePercent(bucket.bytes, data.total_bytes)
            return (
              <li key={bucket.category} className="machine-storage-bucket">
                <div className="machine-storage-bucket-top">
                  <div className="machine-storage-bucket-name">
                    <span>{storageCategoryWord(bucket.category)}</span>
                    <span className="machine-storage-badge" data-managed={bucket.managed_by}>
                      {storageManagedByWord(bucket.managed_by)}
                    </span>
                    {bucket.item_count > 0 ? (
                      <small className="machine-detail">{storageWord("items", { count: bucket.item_count })}</small>
                    ) : null}
                  </div>
                  <strong className="machine-mem">
                    {bucket.known
                      ? formatBoundBytes(bucket.bytes, bucket.is_lower_bound)
                      : nextWord("machineStorageUnknown")}
                  </strong>
                </div>
                <div className="machine-storage-bar" aria-hidden="true">
                  <i style={{ width: `${share}%` }} />
                </div>
              </li>
            )
          })}
        </ul>
      ) : null}

      {data?.reclaim?.known ? (
        <section className="machine-section machine-storage" aria-label={nextWord("machineReclaimTitle")}>
          <h3>{nextWord("machineReclaimTitle")}</h3>
          <p className="machine-storage-counts">
            <span>{nextWord("machineReclaimKept")}: <b>{data.reclaim.kept}</b></span>
            <span>{nextWord("machineReclaimFailures")}: <b>{data.reclaim.failures}</b></span>
            {data.reclaim.removing > 0 ? <span>{nextWord("machineReclaimRemoving")}: <b>{data.reclaim.removing}</b></span> : null}
            {data.reclaim.last_sweep_at !== undefined && data.reclaim.deferred > 0
              ? <span>{nextWord("machineReclaimDeferred")}: <b>{data.reclaim.deferred}</b></span> : null}
          </p>
          {data.reclaim.reasons.length > 0 ? (
            <div className="machine-storage-reasons">
              <span className="machine-label">{nextWord("machineReclaimReasons")}</span>
              <ul>
                {data.reclaim.reasons.map((reason) => (
                  <li key={reason.code}><span>{reclaimReasonWord(reason.code)}</span><b>{reason.count}</b></li>
                ))}
              </ul>
            </div>
          ) : data.reclaim.kept === 0 && data.reclaim.removing === 0
            ? <p className="machine-note">{nextWord("machineReclaimNone")}</p> : null}
        </section>
      ) : null}

      <p className="machine-note machine-storage-cli">{storageWord("cliHint")}</p>
    </div>
  )
}
