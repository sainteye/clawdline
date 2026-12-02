import { MACHINE_REPLY_SESSION, readKey } from "../legacy/js/net/cloud-client.js"

export async function refreshSessionStatus(client, machineID, sessionID, signal, timeoutMs) {
  if (!machineID || !sessionID || signal?.aborted) {
    throw Object.assign(new Error("a Session is required"), { code: "execution_target_required" })
  }
  if (client.retired) {
    return client._viaSuccessor(next => refreshSessionStatus(next, machineID, sessionID, signal, timeoutMs))
  }
  const reads = client.sessionRowReads ??= new Map()
  const key = JSON.stringify([machineID, sessionID])
  let read = reads.get(key)
  // The legacy waiter owns the flight. Its removal is synchronous, including
  // when the last caller aborts. A later flight needs its own reply identity.
  if (!read || !client.readWaiters.has(read.waiterKey)) {
    const request = crypto.randomUUID()
    read = { request, waiterKey: readKey({ machine: machineID, session: MACHINE_REPLY_SESSION }, "read:" + request) }
    reads.set(key, read)
  }
  // Each caller keeps its own deadline on the shared transport waiter.
  const deadline = timeoutMs === undefined ? undefined : AbortSignal.timeout(timeoutMs)
  const waiterSignal = signal && deadline ? AbortSignal.any([signal, deadline]) : signal ?? deadline
  try {
    return await client._machineRequestAs(read.request, machineID, "sessions.row", { row: sessionID }, "read",
      undefined, { signal: waiterSignal })
  } finally {
    if (reads.get(key) === read && !client.readWaiters.has(read.waiterKey)) reads.delete(key)
  }
}
