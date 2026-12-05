// This framing is inside authenticated ciphertext. Old plaintext remains JSON.
export const READ_PLAINTEXT_BYTES_LIMIT = 8 * 1024 * 1024

export interface CodedError extends Error {
  code?: string
}

function codedError(message: string, code: string, options?: ErrorOptions): CodedError {
  return Object.assign(new Error(message, options), { code })
}

export async function unpackReadPayload(value: Uint8Array | ArrayBuffer | ArrayLike<number>): Promise<Uint8Array> {
  const bytes = value instanceof Uint8Array ? value : new Uint8Array(value as ArrayBuffer)
  if (bytes[0] !== 103 || bytes[1] !== 122) return bytes
  if (bytes[2] !== 49 || bytes[3] !== 0) {
    throw codedError("Unknown compressed read format", "read_encoding_unsupported")
  }
  if (typeof DecompressionStream !== "function") {
    throw codedError("Compressed reads are unavailable", "read_compression_unavailable")
  }
  const reader = new Blob([bytes.slice(4)]).stream().pipeThrough(new DecompressionStream("gzip")).getReader()
  const chunks: Uint8Array[] = []
  let length = 0
  try {
    for (;;) {
      const row = await reader.read()
      if (row.done) break
      length += row.value.length
      if (length > READ_PLAINTEXT_BYTES_LIMIT) {
        throw codedError("Compressed read exceeds its byte budget", "read_payload_too_large")
      }
      chunks.push(row.value)
    }
  } catch (error) {
    await reader.cancel().catch(() => undefined)
    if ((error as CodedError | null)?.code === "read_payload_too_large") throw error
    throw codedError("Compressed read is corrupt", "read_payload_corrupt", { cause: error })
  }
  const result = new Uint8Array(length)
  let at = 0
  for (const chunk of chunks) {
    result.set(chunk, at)
    at += chunk.length
  }
  return result
}
