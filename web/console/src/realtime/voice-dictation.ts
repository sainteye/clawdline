// Dictation's stateless half, and the one place it borrows from `legacy/`.
//
// `voice-runtime.ts` owns the recording: one microphone, one state, the row.
// Everything here can be read without it — whether this browser can record at
// all, what a refusal means in words, turning the recorder's bytes into the
// 16 kHz PCM whisper.cpp reads, the one `/v1/voice` request, the level meter
// drawn while the microphone is open, and the small controls the row is built
// from. The meter keeps a little state of its own because it lives exactly as
// long as the audio context it reads; nothing else here does.
//
// The `legacy/js/core/` imports below have no equivalent under `lib/` or
// `realtime/` yet (string table, reduced motion, spinner, haptics, the
// composer's join rule, the idempotency key). They are gathered here so the
// runtime takes none of its own; they go when those modules move.
import { nextWord } from "../next-strings.js"
import { failureSentence } from "../lib/failure-text.js"
import { LiveDictationError, writeDictationEngine, type DictationConnection, type DictationEngine } from "../session/live-dictation.js"
import { T, fill } from "../legacy/js/core/i18n.js"
import { reduced } from "../legacy/js/core/env.js"
import { drawSpinner, setVoiceSpin, spinPhase } from "../legacy/js/core/pixels.js"
import { done, tap } from "../legacy/js/core/buzz.js"
import { appendGap as appendGapOriginal, appendedText as appendedTextOriginal } from "../legacy/js/core/compose-text.js"
import { uuid } from "../legacy/js/core/util.js"

export const S = T as Record<string, string>
export const fillWords = fill as (s: string, holes: Record<string, unknown>) => string
const sentenceFor = failureSentence as (error: unknown, options: { sentence?: string; fallback: string }) => string
/** The session list's turning mark, drawn on its shared clock. */
export function paintSpin(canvas: HTMLCanvasElement): void {
  ;(drawSpinner as (canvas: HTMLCanvasElement, phase: number) => void)(canvas, spinPhase as number)
}
export const holdSpin = setVoiceSpin as (canvas: HTMLCanvasElement | null) => void
export const knock = tap as () => void
export const knockTwice = done as () => void
export const freshKey = uuid as () => string


/**
 * What goes on the end of what is already in the box (`core/compose-text.js`,
 * copied). One rule, because dictation is not the only thing that writes into
 * the composer: no gap in front of the first word, no second space where the
 * writer already put one, one space otherwise.
 */
export const appendGap = appendGapOriginal as (existing: string) => string
export const appendedText = appendedTextOriginal as (existing: string, addition: string) => string

export const RATE = 16000
export const MAX_SECONDS = 180
/// Under a quarter of a second is a mis-tap. The daemon drops these silently
/// for the same reason, and spinning up a 600MB model to read a button press
/// is worse than saying nothing happened.
const MIN_SECONDS = 0.25
/// When the count starts saying it is nearly out of room, rather than only
/// finding out.
export const NEAR_SECONDS = 30
/// How long a transcription has to run before the row explains itself. The
/// first one after a reboot spends twelve seconds reading the model off disk
/// before it hears a word, and eight is comfortably past every ordinary one
/// and comfortably short of that.
export const SLOW_SECONDS = 8
/// Where the meter's floor and ceiling sit, in dBFS. A phone held at arm's
/// length hears ordinary speech somewhere around -30 and a room that has gone
/// quiet around -55, and the numbers are picked so the first fills most of the
/// mark and the second none of it.
const QUIET_DB = -50
const LOUD_DB = -20
/// How wide the disc around the dot is drawn, at the two ends of what a room
/// can be, as multiples of the 26px square the stylesheet draws. **The dot in
/// the middle is a fixed size and stays one**: it says "this is listening",
/// which is a yes or a no rather than a quantity. Neither end reaches zero — a
/// quiet room draws a small disc rather than none, or "heard nothing" and "not
/// running" become the same picture.
const NARROW = 14 / 26
const WIDE = 1
/// How fast the dot follows what it hears, as time constants in milliseconds —
/// and there are two of them, which is the whole difference between a pulse
/// and a twitch. It rises almost as fast as the voice does and falls back over
/// about a quarter of a second: long enough to carry across the hole between
/// two syllables, short enough that the end of a sentence is visibly one. Time
/// constants and not per-frame fractions, because a phone that draws at 120Hz
/// would otherwise smooth twice as hard as one that draws at 60.
const ATTACK_MS = 45
const RELEASE_MS = 260

// Mirrored by capacity/voice_recording.go and checked against its register.
export const VOICE_RECORDING_BYTES = 16777216
export const VOICE_STOP_MS = 5000
export const VOICE_PREPARE_MS = 15000
export const VOICE_READ_MS = 120000

/* The meter. `heard` is an audio context of its own, held open only while the
   microphone is. `level` is where the disc currently is between its two ends,
   which is not what the microphone just said — see `paint`. */
let heard: AudioContext | null = null
let ears: AnalyserNode | null = null
// Allocated once rather than sixty times a second, and typed against its
// own buffer because `getByteTimeDomainData` will not take a view over a
// shared one.
let samples: Uint8Array<ArrayBuffer> | null = null
let pip: HTMLElement | null = null
let frame: number | null = null
let level = 0
let last = 0

/* ---- can this happen at all -------------------------------------------- */

/**
 * Why not, in the reader's own language, or "" for no reason at all.
 *
 * **Over plain http `navigator.mediaDevices` does not exist.** Not "fails",
 * not "asks and is refused" — the object is absent, so a page that only
 * checked for the function would report a browser too old to record when what
 * is actually wrong is the address it was opened from. That is a sentence
 * somebody can act on and the other one is not, so the protocol is asked about
 * first.
 */
export function why(): string {
  const secure = window.isSecureContext !== false
  if (!secure) return S.webVoiceInsecure
  if (!navigator.mediaDevices || !navigator.mediaDevices.getUserMedia) return S.webVoiceUnsupported
  if (typeof window.MediaRecorder === "undefined") return S.webVoiceUnsupported
  if (!audioContextClass()) return S.webVoiceUnsupported
  if (!offlineContextClass()) return S.webVoiceUnsupported
  return ""
}

type AudioContextClass = typeof AudioContext
type OfflineContextClass = typeof OfflineAudioContext
const legacyAudio = window as unknown as {
  webkitAudioContext?: AudioContextClass
  webkitOfflineAudioContext?: OfflineContextClass
}
export function audioContextClass(): AudioContextClass | undefined {
  return window.AudioContext || legacyAudio.webkitAudioContext
}
function offlineContextClass(): OfflineContextClass | undefined {
  return window.OfflineAudioContext || legacyAudio.webkitOfflineAudioContext
}

/// What the browser refused with. The names are the ones in the spec; the
/// older WebKit and Firefox spellings are there because a device with no
/// microphone at all is one of the four states this has to be able to tell
/// apart, and it is the one that predates the rename.
export function refused(e: unknown): string {
  const name = (e as { name?: string } | null)?.name || ""
  if (name === "NotAllowedError" || name === "PermissionDeniedError" || name === "SecurityError") {
    return S.webVoiceDenied
  }
  if (name === "NotFoundError" || name === "DevicesNotFoundError") return S.webVoiceNoMic
  if (name === "NotReadableError" || name === "TrackStartError") return S.webVoiceInUse
  return S.webVoiceFailed
}

/** A failure carrying the daemon's code, as `net/fetch.js` hands one on. */
export type VoiceFailure = Error & { code?: string; reason?: string }

/// What the daemon refused with. `reason` is carried for this one route:
/// "install Whisper" and "Whisper is here but has no model" are two different
/// afternoons.
export function complain(e: VoiceFailure | null): string {
  const code = e?.code
  let own = ""
  if (code === "busy") own = S.webVoiceBusy
  // refusal-ok: `no_whisper` carries exactly two reasons, so the other arm is the other one and not a catch-all
  else if (code === "no_whisper") own = e?.reason === "no_model" ? S.webVoiceNoModel : S.webVoiceNoBinary
  // `bad_request` from this route means the audio was not what the server
  // would take, and the audio was built here — so it is this page's fault and
  // this page's sentence, not a server message to pass along untranslated.
  else if (code === "bad_request") own = S.webVoiceFailed
  else if (code === "no_resampler") own = S.webVoiceUnsupported
  // A recording too short to send is not a failure of anything, so it is said
  // without a code; everything else — this page's own refusals included — says
  // its code and ref.
  if (code === "too_short") return S.webVoiceTooShort
  return sentenceFor(e, { sentence: own, fallback: S.webVoiceFailed })
}

/// An error with words somebody can read and a code this file can branch on.
/// The browser's own `DOMException` messages are English and are about codecs;
/// neither is any use here.
function fresh(said: string, code: string): VoiceFailure {
  const e: VoiceFailure = new Error(said)
  e.code = code
  return e
}

export function liveFailure(error: unknown): string {
  if (error instanceof LiveDictationError) {
    if (error.code === "copilot_key_missing") return nextWord("voiceEngineKeyMissing")
    if (error.code === "copilot_key_rejected") return nextWord("voiceRealtimeKeyRejected")
    if (error.code === "voice_realtime_disabled") return nextWord("voiceRealtimeSettingChanged")
    if (error.code === "voice_realtime_unsupported") return nextWord("voiceRealtimeUnsupported")
  }
  return nextWord("voiceRealtimeFailed")
}

export function silence(got: MediaStream | null): void {
  if (!got || !got.getTracks) return
  got.getTracks().forEach((track) => {
    try {
      track.stop()
    } catch {
      /* already gone */
    }
  })
}

/* ---- what the microphone is hearing ------------------------------------- */

/**
 * Listen to the stream that is being recorded, so the row can draw it.
 *
 * A mark that pulses on a clock says the page is doing something. It does not
 * say the microphone is hearing anything, and those are two different facts to
 * somebody holding a phone at arm's length in a room with other people talking
 * — the first question of a dictation that came back empty is always "was it
 * even picking me up". So the size is read off the stream itself, and a disc
 * that sits still means a quiet room rather than broken.
 *
 * **The context is opened here, in the same turn the recording starts.** iOS
 * gives a page that asks inside a gesture a context that is already running
 * and a page that asks afterwards one that is suspended — and a suspended
 * analyser reads silence, which is exactly the picture a microphone hearing
 * nothing would draw. The failure would look like an answer.
 *
 * Nothing is connected to the destination: an analyser is pulled by the graph
 * on its own, and a path to the speakers would be this page playing the room
 * back into the room.
 */
export function listen(got: MediaStream): void {
  // Reduced motion is honoured by never building any of this. There is then
  // nothing to animate, and no audio session held open for the sake of
  // something nobody asked to see.
  if (reduced) return
  const Ctx = audioContextClass()
  if (!Ctx) return
  try {
    heard = new Ctx()
    // Belt and braces for the browser that hands one back suspended anyway.
    // The promise is not waited on: the meter starts a frame late and nothing
    // else notices.
    if (heard.state === "suspended" && heard.resume) void heard.resume()
    ears = heard.createAnalyser()
    ears.fftSize = 1024
    heard.createMediaStreamSource(got).connect(ears)
    samples = new Uint8Array(ears.fftSize)
  } catch {
    // All of this is decoration over a recording that is already running. A
    // browser that will not build the graph gets the still dot instead and
    // loses not one word.
    deaf()
  }
}

/**
 * One frame.
 *
 * **Read and drawn every frame, at whatever rate this screen runs.** The
 * analyser only ever holds the last twenty milliseconds or so, so anything
 * slower than the display would be throwing away most of what was said.
 * `requestAnimationFrame` rather than a timer because a page in the background
 * stops being given frames, and a meter still measuring a room nobody can see
 * is a phone warming in a pocket for nothing.
 */
function paint(): void {
  frame = requestAnimationFrame(paint)
  if (!ears || !pip || !samples) return
  ears.getByteTimeDomainData(samples)
  let sum = 0
  for (let i = 0; i < samples.length; i += 1) {
    // 128 is silence in the byte form; what is wanted is the distance from it.
    const d = (samples[i] - 128) / 128
    sum += d * d
  }
  const want = loud(Math.sqrt(sum / samples.length))
  const now = clock()
  let step = last ? now - last : 16
  last = now
  // A tab that has been in the background comes back holding a gap of seconds,
  // and an exponential handed that lands exactly on the target in one frame —
  // which is a jump.
  if (step > 100) step = 100
  const tau = want > level ? ATTACK_MS : RELEASE_MS
  level += (want - level) * (1 - Math.exp(-step / tau))
  swell()
}

/// The disc, as wide as `level` currently says.
///
/// **A transform, and deliberately nothing else.** It is the one property a
/// browser can hand to the compositor: changing it scales an already-painted
/// layer, without laying the row out again and without repainting a pixel of
/// it. The row is a flex line with buttons in it, so a mark that changed its
/// own box would push the count and the two ways out sideways on every frame.
function swell(): void {
  if (!pip) return
  pip.style.transform = "scale(" + (NARROW + level * (WIDE - NARROW)).toFixed(3) + ")"
}

/// A root-mean-square in [0, 1] as a place between the floor and the ceiling.
/// **In decibels**, because the linear number spends its entire life in the
/// bottom tenth — ordinary speech a phone's length away sits around 0.03 — and
/// a disc driven straight from it barely moves except for an occasional twitch.
function loud(rms: number): number {
  const db = 20 * Math.log10(rms || 1e-6)
  const t = (db - QUIET_DB) / (LOUD_DB - QUIET_DB)
  if (t < 0) return 0
  if (t > 1) return 1
  return t
}

/// A monotonic millisecond where there is one. `Date.now` steps when the clock
/// is set and would hand the smoothing a negative interval.
function clock(): number {
  return window.performance && performance.now ? performance.now() : Date.now()
}

/** Whether the row has an analyser to draw, rather than the stylesheet's still dot. */
export function meterHears(): boolean {
  return ears !== null
}

/** Drive `ring` from what the microphone hears, opening on a disc at rest. */
export function startMeter(ring: HTMLElement): void {
  pip = ring
  level = 0
  last = 0
  // Drawn once before the first frame, so the row opens on a disc at rest.
  swell()
  frame = requestAnimationFrame(paint)
}

/// Stop driving the disc, because the row it lives in is being rebuilt
/// underneath it. The microphone may still be open — this says nothing about
/// that.
export function still(): void {
  if (frame !== null) cancelAnimationFrame(frame)
  frame = null
  pip = null
}

/// Stop driving it and give the audio session back.
export function deaf(): void {
  still()
  ears = null
  samples = null
  level = 0
  last = 0
  const ctx = heard
  heard = null
  shut(ctx)
}

/* ---- turning a recording into something whisper.cpp can read ------------ */

/** What audio preparation needs from the recording it is preparing. */
export interface PreparedTake {
  discarded?: boolean
  closeDecoder?: () => void
}

export function prepare(blob: Blob, take: PreparedTake): Promise<string> {
  if (!blob.size) return Promise.reject(fresh(S.webVoiceTooShort, "too_short"))
  return bytesOf(blob)
    .then((buffer) => {
      if (take.discarded) throw fresh(S.webVoiceFailed, "cancelled")
      return decode(buffer, take)
    })
    .then((audio) => {
      if (take.discarded) throw fresh(S.webVoiceFailed, "cancelled")
      if (audio.duration < MIN_SECONDS) throw fresh(S.webVoiceTooShort, "too_short")
      return resample(audio)
    })
    .then((mono) => base64(pcm16(mono)))
}

/// `Blob.arrayBuffer` is the modern spelling and `FileReader` is the one every
/// browser that can record at all already had.
function bytesOf(blob: Blob): Promise<ArrayBuffer> {
  if (blob.arrayBuffer) return blob.arrayBuffer()
  return new Promise((ready, fail) => {
    const reader = new FileReader()
    reader.onload = () => ready(reader.result as ArrayBuffer)
    reader.onerror = () => fail(fresh(S.webVoiceFailed, "unreadable"))
    reader.readAsArrayBuffer(blob)
  })
}

/**
 * The bytes this browser just wrote, decoded by the same browser.
 *
 * Which is the entire trick: nobody has to know whether that was aac in an mp4
 * or opus in a webm, because the only thing being asked is "what did you
 * record", and it is being asked of the recorder.
 *
 * Both spellings of `decodeAudioData` are wired. Safari answered it with
 * callbacks for years before it answered with a promise, and the callback form
 * returns `undefined` — so a page that only used the promise would hang on it
 * forever with a counter running.
 */
function decode(buffer: ArrayBuffer, take: PreparedTake): Promise<AudioBuffer> {
  const Ctx = audioContextClass()
  let ctx: AudioContext
  try {
    ctx = new Ctx!()
  } catch {
    return Promise.reject(fresh(S.webVoiceFailed, "no_audio"))
  }
  const close = () => shut(ctx)
  take.closeDecoder = close
  return new Promise<AudioBuffer>((ready, fail) => {
    let maybe: Promise<AudioBuffer> | undefined
    try {
      maybe = ctx.decodeAudioData(buffer, ready, fail)
    } catch (e) {
      fail(e)
      return
    }
    if (maybe && typeof maybe.then === "function") maybe.then(ready, fail)
  }).then(
    (audio) => {
      if (take.closeDecoder === close) take.closeDecoder = undefined
      shut(ctx)
      return audio
    },
    () => {
      if (take.closeDecoder === close) take.closeDecoder = undefined
      shut(ctx)
      throw fresh(S.webVoiceFailed, "undecodable")
    },
  )
}

export function shut(ctx: AudioContext | null): void {
  try {
    if (ctx && ctx.close) void ctx.close().catch(() => {})
  } catch {
    /* it was closing anyway */
  }
}

/**
 * Whatever rate the microphone ran at, at 16 kHz and in one channel.
 *
 * The graph does both jobs and neither is written out by hand: the destination
 * of a one-channel context downmixes a stereo source the way a browser
 * downmixes anything, and rendering into a 16 kHz context resamples with the
 * filter that comes with it. The alternative — reading every third sample — is
 * four lines and produces speech with an audible warble folded into it, and
 * worse, one that still transcribes, slightly wrong.
 */
function resample(audio: AudioBuffer): Promise<Float32Array> {
  const Off = offlineContextClass()
  const frames = Math.max(1, Math.ceil(audio.duration * RATE))
  let off: OfflineAudioContext
  try {
    off = new Off!(1, frames, RATE)
  } catch {
    return Promise.reject(fresh(S.webVoiceUnsupported, "no_resampler"))
  }
  const source = off.createBufferSource()
  source.buffer = audio
  source.connect(off.destination)
  source.start(0)
  return new Promise<AudioBuffer>((ready, fail) => {
    off.oncomplete = (ev) => ready(ev.renderedBuffer)
    let maybe: Promise<AudioBuffer> | undefined
    try {
      maybe = off.startRendering()
    } catch (e) {
      fail(e)
      return
    }
    if (maybe && typeof maybe.then === "function") maybe.then(ready, fail)
  }).then(
    (out) => out.getChannelData(0),
    () => {
      throw fresh(S.webVoiceFailed, "no_render")
    },
  )
}

/// Float32 in [-1, 1] to little-endian Int16. **Clamped before it is scaled**:
/// a sample can come back a hair outside the range after resampling, and
/// 1.0001 × 32767 wraps around to a large negative number — which is a click in
/// the audio at exactly the loudest moment.
function pcm16(input: Float32Array): Uint8Array {
  const out = new Uint8Array(input.length * 2)
  const view = new DataView(out.buffer)
  for (let i = 0; i < input.length; i += 1) {
    let s = input[i]
    s = s < -1 ? -1 : s > 1 ? 1 : s
    view.setInt16(i * 2, Math.round(s * 32767), true)
  }
  return out
}

/// Base64, a block at a time. `String.fromCharCode.apply(null, bytes)` puts
/// every byte on the argument stack, and three minutes of this is 5.7 million
/// of them — which is not slow, it is a `RangeError`. The blocks are joined
/// before `btoa` rather than encoded separately, because base64 is only
/// splittable on multiples of three and getting that subtly wrong produces a
/// body the server decodes into noise rather than one it refuses.
export function base64(bytes: Uint8Array): string {
  const BLOCK = 0x8000
  const parts: string[] = []
  for (let i = 0; i < bytes.length; i += BLOCK) {
    parts.push(String.fromCharCode.apply(null, Array.from(bytes.subarray(i, i + BLOCK))))
  }
  return btoa(parts.join(""))
}

/* ---- the one request ---------------------------------------------------- */

/**
 * `net/live.js`'s `voice`: the samples up, the words back.
 *
 * **Not a session route, and not a send.** The machine transcribes and answers
 * with the text; what happens to it afterwards is the composer's business.
 * Nothing on this path can reach a terminal, which is what makes a dictation
 * that heard the wrong thing a typo rather than an incident.
 *
 * Its own `fetch` rather than the shared client, for the reason
 * `waiting-bridge.ts` has its own: the refusal carries `reason`, which the
 * generated refusal does not, and the client's ten-second timeout is shorter
 * than the first transcription after a reboot.
 *
 * One key per submitted request. Recovery shares an outstanding promise; a
 * fresh manual request is made only after the earlier one has settled.
 */
export async function postVoice(audio: string, rate: number): Promise<VoiceAnswer> {
  let res: Response
  try {
    res = await fetch("/v1/voice", {
      method: "POST",
      headers: { "Content-Type": "application/json", "Idempotency-Key": freshKey() },
      body: JSON.stringify({ audio, rate }),
    })
  } catch {
    const dead: VoiceFailure = new Error(S.webOffline)
    dead.code = "offline"
    throw dead
  }
  const text = await res.text()
  let data: Record<string, unknown> | null = null
  try {
    data = text ? (JSON.parse(text) as Record<string, unknown>) : null
  } catch {
    /* below */
  }
  if (!res.ok) {
    const raw = data?.error
    const envelope: { code?: string; message?: string; reason?: string } =
      typeof raw === "string"
        ? {
            code: raw,
            message: typeof data?.detail === "string" ? data.detail : raw,
            reason: typeof data?.reason === "string" ? data.reason : undefined,
          }
        : raw && typeof raw === "object"
          ? (raw as { code?: string; message?: string; reason?: string })
          : { code: "http_" + res.status, message: res.statusText || S.webRequestFailed }
    const failure: VoiceFailure = new Error(envelope.message || envelope.code)
    failure.code = envelope.code
    failure.reason = envelope.reason
    throw failure
  }
  if (!data) throw new Error(S.webNotJSON)
  return data as VoiceAnswer
}

/** What `/v1/voice` answers. `raw` and `polish` come only from a daemon with cleanup. */
export type VoiceAnswer = { text?: string; ms?: number; raw?: string; polish?: { status?: string } }

/** The cleanup's outcome as the composer shows it, or nothing when cleanup was off. */
export type VoicePolishOutcome = { status: string; raw?: string }

export function polishOutcome(answer: VoiceAnswer): VoicePolishOutcome | undefined {
  const status = typeof answer.polish?.status === "string" ? answer.polish.status : ""
  if (!status) return undefined
  const raw = typeof answer.raw === "string" && answer.raw.trim() ? answer.raw.trim() : undefined
  if (status === "applied" && !raw) return undefined
  return raw ? { status, raw } : { status }
}

/** The engine choice a recording offers for next time, on the machine it was opened against. */
export type EnginePicker = { connection: DictationConnection; selected: DictationEngine }

/**
 * Change the settings machine's preference without touching the active take.
 * `sayer` is asked at the moment of the change who should hear the outcome.
 */
export function engineSelect(picker: EnginePicker, sayer: () => (text: string, bad?: boolean) => void): HTMLLabelElement {
  const control = document.createElement("label")
  control.className = "voice-engine-control"
  const caption = document.createElement("span")
  caption.textContent = nextWord("voiceEngineNextCaption")
  caption.setAttribute("aria-hidden", "true")
  const select = document.createElement("select")
  select.className = "voice-engine-picker"
  const label = nextWord("voiceEngineNext")
  select.setAttribute("aria-label", label)
  select.title = label
  for (const [value, caption] of [
    ["whisper", nextWord("voiceEngineWhisper")], ["openai_realtime", nextWord("voiceEngineRealtime")],
  ]) {
    const option = document.createElement("option")
    option.value = value
    option.textContent = caption
    select.appendChild(option)
  }
  select.value = picker.selected
  select.addEventListener("change", () => {
    const selected = select.value
    if (selected !== "whisper" && selected !== "openai_realtime") return
    select.disabled = true
    const say = sayer()
    void saveVoiceEngine(picker.connection, selected).then((saved) => {
      if (saved) picker.selected = selected
      select.value = picker.selected
      select.disabled = false
      if (picker.connection.current()) say(nextWord(saved ? "voiceEngineNextSaved" : "voiceEngineChangeFailed"), !saved)
    })
  })
  control.appendChild(caption)
  control.appendChild(select)
  return control
}

async function saveVoiceEngine(connection: DictationConnection, selected: DictationEngine): Promise<boolean> {
  const controller = new AbortController()
  const expiry = setTimeout(() => controller.abort(), VOICE_PREPARE_MS)
  try {
    return await writeDictationEngine(connection, selected, freshKey(), controller.signal)
  } finally {
    clearTimeout(expiry)
  }
}

/// One of them. The `mousedown` is the one Send and the attachment carry for
/// the same reason: pressing this must not close the keyboard of somebody who
/// was typing while they dictated.
///
/// **One word on the one that keeps the recording, and a sentence on the
/// microphone.** They are the same action and this used to say the same thing
/// twice — but "Stop and transcribe" is eighteen characters sitting next to
/// Cancel, describing a mechanism to somebody who has just stopped talking and
/// only wants to know which button keeps it.
export function way(words: string, kind: string, go: () => void): HTMLButtonElement {
  const b = document.createElement("button")
  b.type = "button"
  b.className = kind
  b.textContent = words
  b.addEventListener("mousedown", (ev) => ev.preventDefault())
  b.addEventListener("click", go)
  return b
}

/// Send, with the paper plane Send carries elsewhere beside the word.
export function sendWay(go: () => void): HTMLButtonElement {
  const b = way(S.webSend, "go send-now", go)
  b.textContent = ""
  const ns = "http://www.w3.org/2000/svg"
  const icon = document.createElementNS(ns, "svg")
  icon.setAttribute("class", "ico")
  icon.setAttribute("viewBox", "0 0 24 24")
  icon.setAttribute("aria-hidden", "true")
  icon.setAttribute("focusable", "false")
  const plane = document.createElementNS(ns, "path")
  plane.setAttribute("d", "M3.5 20.5 21 12 3.5 3.5l.02 6.6L15 12 3.52 13.9z")
  plane.setAttribute("fill", "currentColor")
  icon.appendChild(plane)
  b.appendChild(icon)
  const word = document.createElement("span")
  word.textContent = S.webSend
  b.appendChild(word)
  b.title = nextWord("voiceSendNow")
  return b
}

export function mmss(n: number): string {
  const m = Math.floor(n / 60)
  const s = n % 60
  return m + ":" + (s < 10 ? "0" : "") + s
}
