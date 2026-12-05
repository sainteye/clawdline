import assert from "node:assert/strict"
import test from "node:test"
import {
  base64Bytes,
  bytesBase64,
  importMasterSecret,
  openEnvelope,
  parseEnvelopeChannel,
  sealEnvelope,
  validateEnvelope,
  verifyEnvelope,
} from "./crypto.ts"
import { READ_PLAINTEXT_BYTES_LIMIT, unpackReadPayload } from "./read-compression.ts"

async function gzipFramed(text: string): Promise<Uint8Array> {
  const stream = new Blob([text]).stream().pipeThrough(new CompressionStream("gzip"))
  const compressed = new Uint8Array(await new Response(stream).arrayBuffer())
  const framed = new Uint8Array(4 + compressed.length)
  framed.set([103, 122, 49, 0], 0)
  framed.set(compressed, 4)
  return framed
}

test("sealEnvelope and openEnvelope round-trip typed JSON payloads and reject tampered envelopes", async () => {
  const secret = crypto.getRandomValues(new Uint8Array(32))
  const key = await importMasterSecret(secret)
  const pair = await crypto.subtle.generateKey({ name: "Ed25519" }, true, ["sign", "verify"])

  const sealed = await sealEnvelope(
    {
      sender: "m-alpha",
      ch: "s/m-alpha/sess-1",
      seq: 7,
      ts: 1_700_000_000_000,
      class: "stream",
      key_id: "k-1",
    },
    JSON.stringify({ hello: "world", count: 42 }),
    key,
    pair.privateKey,
  )

  validateEnvelope(sealed)
  const opened = await openEnvelope(sealed, key, pair.publicKey)
  assert.deepEqual(JSON.parse(new TextDecoder().decode(opened)), { hello: "world", count: 42 })

  // Tampering with ciphertext fails signature/decryption verification.
  const ct = base64Bytes(sealed.ct)
  ct[0] = (ct[0]! ^ 0xff) & 0xff
  await assert.rejects(() => openEnvelope({ ...sealed, ct: bytesBase64(ct) }, key, pair.publicKey))

  // Passing a non-verify key (AES-GCM key) propagates WebCrypto's rejection, matching legacy behavior.
  await assert.rejects(() => verifyEnvelope(sealed, key))
})

test("parseEnvelopeChannel accepts valid channels and rejects reserved or unknown namespaces", () => {
  assert.deepEqual(parseEnvelopeChannel("s/mac-1/sess-9"), { kind: "session", machine: "mac-1", session: "sess-9" })
  assert.deepEqual(parseEnvelopeChannel("t/mac-1/sess-9"), { kind: "transcript", machine: "mac-1", session: "sess-9" })
  assert.deepEqual(parseEnvelopeChannel("orch/mac-1"), { kind: "orch", machine: "mac-1" })
  assert.deepEqual(parseEnvelopeChannel("ctl/mac-1"), { kind: "ctl", machine: "mac-1" })
  assert.throws(() => parseEnvelopeChannel("wh/mac-1"), TypeError)
  assert.throws(() => parseEnvelopeChannel("unknown/mac-1"), TypeError)
  assert.throws(() => parseEnvelopeChannel("s/bad|seg/sess"), TypeError)
})

test("unpackReadPayload decodes gz1-framed payloads and rejects unknown framing or corrupt gzip", async () => {
  const framed = await gzipFramed(JSON.stringify({ items: [1, 2, 3] }))
  const unpacked = await unpackReadPayload(framed)
  assert.deepEqual(JSON.parse(new TextDecoder().decode(unpacked)), { items: [1, 2, 3] })

  // Plain JSON bytes pass through unchanged.
  const plain = new TextEncoder().encode(JSON.stringify({ plain: true }))
  assert.deepEqual(await unpackReadPayload(plain), plain)

  // Unsupported gz version and corrupt stream fail closed with typed codes.
  await assert.rejects(() => unpackReadPayload(new Uint8Array([103, 122, 50, 0, 1, 2])), {
    code: "read_encoding_unsupported",
  })
  await assert.rejects(() => unpackReadPayload(new Uint8Array([103, 122, 49, 0, 0, 1, 2, 3])), {
    code: "read_payload_corrupt",
  })
  assert.equal(READ_PLAINTEXT_BYTES_LIMIT, 8 * 1024 * 1024)
})
