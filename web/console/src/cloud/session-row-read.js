export function refreshSessionStatus(client, machineID, sessionID, signal, timeoutMs) {
  if (!machineID || !sessionID || signal?.aborted) {
    return Promise.reject(Object.assign(new Error("a Session is required"), { code: "execution_target_required" }))
  }
  const reads = client.sessionRowReads ??= new Map()
  const key = JSON.stringify([machineID, sessionID])
  let read = reads.get(key)
  if (!read) {
    read = { request: crypto.randomUUID(), callers: 0 }
    reads.set(key, read)
  }
  read.callers++
  // The legacy read waiter joins calls using the same request ID and
  // detaches their abort signals independently.
  return client._machineRequestAs(read.request, machineID, "sessions.row", { row: sessionID }, "read",
    timeoutMs, { signal }).finally(() => {
      if (--read.callers === 0) reads.delete(key)
    })
}
