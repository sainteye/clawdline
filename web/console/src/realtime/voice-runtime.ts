// Dictation: the recording, its state and the row that shows it.
//
// `input/voice.js` is not copied, for the reason `view/composer.js` is not
// (see `waiting-bridge.ts`): its last two lines bind a click handler to
// `els.mic` at import, through `core/dom.js`, which looks every id up once
// before React has drawn any of them — and it reaches for `api.voice`,
// `renderComposer` and `appendMsg`, none of which exist on this side. So the
// recording path is owned here. The row retains the original markup while
// capture release, finalization and recoverable processing have independent
// lifetimes. `session/Composer.tsx` supplies the row, sink and mic attributes.
// The stateless parts — capability checks, audio preparation, the request,
// the meter and the row's controls — are in `voice-dictation.ts`.
//
// **The row is built here and not in JSX**, which is the original's
// arrangement rather than a shortcut: `show()` builds it once per state and
// then leaves it alone, because rebuilding it on every tick would take the
// buttons out from under a thumb four times a second. Only the count is
// written afterwards, into a text node already on screen, and the meter is a
// disc whose `transform` the compositor can change without laying the row out
// again.
//
// The one thing that had to be arranged differently is the toast and
// `renderComposer`: this module does not import the app, so the host hands
// this module those two calls once (`attachVoice`).
import { borrowAudioSession } from "./chime.js"
import { nextWord } from "../next-strings.js"
import { captureMachineFetch } from "../cloud/install.js"
import { connectLiveDictation, LiveDictationError, readDictationEngine } from "../session/live-dictation.js"
import { traditionalDictation } from "../session/traditional-dictation.generated.js"
import { startWhisperPreview, type WhisperPreview } from "../session/whisper-preview.js"
import { recordVoiceDiagnostic, type VoiceDiagnostic } from "./voice-events.js"
import {
  MAX_SECONDS, NEAR_SECONDS, RATE, S, SLOW_SECONDS, VOICE_PREPARE_MS, VOICE_READ_MS, VOICE_RECORDING_BYTES, VOICE_STOP_MS,
  appendedText, audioContextClass, base64, complain, deaf, engineSelect, fillWords, freshKey, holdSpin, knock, knockTwice,
  listen, liveFailure, meterHears, mmss, paintSpin, polishOutcome, postVoice, prepare, refused, sendWay, shut, silence,
  startMeter, still, way, why,
  type EnginePicker, type VoiceAnswer, type VoiceFailure, type VoicePolishOutcome,
} from "./voice-dictation.js"

/** The composer's join rule, for the components that write dictated words into a box. */
export { appendGap, appendedText } from "./voice-dictation.js"

export type VoiceState = "off" | "opening" | "connecting" | "recording" | "stopping" | "preparing" | "reading" | "recoverable"

/** Where a recording goes, and who is holding the button that started it. */
export interface VoiceJob {
  /** The `.voice` row this draws into. */
  host: HTMLElement
  /**
   * The `form.composer` whose `data-voice` follows the state, or null for a
   * microphone that is not the composer's. `composer.css` keys the icon swap
   * off that attribute on `.composer` itself, not off the row.
   */
  composer: HTMLElement | null
  /** What the words are for, with what the optional cleanup did to them. Nothing on this path sends. */
  sink: (said: string, polish?: VoicePolishOutcome) => void
  /**
   * Where the words go when the person ended the recording with the send
   * control (`pressSend`) instead of Done: straight to the Session, unread.
   * Called after the composer may already have gone, so it must not depend
   * on anything that went with it.
   */
  send?: (said: string) => void
  /**
   * Run in the same gesture as the send control, before the recording stops:
   * whatever the page has to capture while it still can (the machine the
   * words go to, an audio unlock for the chime).
   */
  beforeSend?: () => void; /** What the row says while a sent take is read, where the Session's sentence does not fit. */ willSend?: string
  /** A Cloud composer can use the account's existing voice host. Dictation never sends to a Session. */
  transcribe?: (audio: string, rate: number) => Promise<VoiceAnswer>
  /** Message composers can use the machine's selected transcription engine. */
  pickEngine?: boolean
  /** The machine whose Whisper will receive this recording. Display-only. */
  source?: () => Promise<{ label: string; description: string }>
  /** This job's own reason to give up early — the composer gone, a sheet shut. */
  guard: () => boolean
  /** A non-composer microphone can own its own icon and messages. */
  changed?: (state: VoiceState) => void
  say?: (text: string, bad?: boolean) => void
  /** A missing local engine needs an installation choice, not a transient toast. */
  missingWhisper?: (failure: VoiceFailure) => void
}

/** What this module needs from the page it is drawn on. */
export interface VoiceHost {
  /** `core/util.js`'s toast, which lives in the app rather than in here. */
  say: (text: string, bad?: boolean) => void
  /** `renderComposer`: the state changed, so the buttons around it should. */
  changed: (state: VoiceState) => void
}

let host: VoiceHost = { say: () => {}, changed: () => {} }

/** Attach the page. Called once, by the component that owns the composer. */
export function attachVoice(next: VoiceHost): void {
  host = next
}

let state: VoiceState = "off"
let stream: MediaStream | null = null
let recorder: MediaRecorder | null = null
let opening: AbortController | null = null
interface Recording {
  chunks: Blob[]
  bytes: number
  complete: boolean
  finished: boolean
  limited: boolean
  mime: string
  revision: number
  discarded?: boolean
  /** Ended with the send control: deliver the words instead of writing them into the box. */
  send?: boolean
  prepared?: { revision: number; promise: Promise<string> }
  closeDecoder?: () => void
  live?: Awaited<ReturnType<typeof connectLiveDictation>>
  enginePicker?: EnginePicker
  traditional?: boolean
  whisperPreview?: WhisperPreview
  whisperPreviewUnavailable?: boolean
  liveAnswer?: Promise<string>
  retryWithWhisper?: boolean
  // A cancelled wait may still be executing on the host. Reuse that request
  // until it settles; manual Retry must not amplify a stalled transcription.
  reading?: { revision: number; promise: Promise<VoiceAnswer> }
}
let recording: Recording | null = null
let releaseAudioSession: (() => void) | undefined
let stageTimer: ReturnType<typeof setTimeout> | null = null
let attempt = 0
let recoveryCode: VoiceDiagnostic["code"] = "paused"
/** When the *current* count started, which is not when the recording began. */
let since = 0
let ticker: ReturnType<typeof setInterval> | null = null
/** The state the row was built for. */
let drawn = ""
/**
 * Which recording this is.
 *
 * Everything below is asynchronous — a permission prompt, a decode, a request
 * that can take twelve seconds — and Cancel has to be able to mean it while
 * any of them is outstanding. Rather than trying to abort each one, the number
 * moves on and every callback checks whether it still belongs to the recording
 * that is happening. A cancelled transcription still arrives; it simply
 * arrives for nobody.
 */
let token = 0
/**
 * The daemon's answer to "there is no Whisper here", kept for exactly one more
 * press. Without this, the second attempt costs another minute of talking to
 * be told the same thing; kept forever, somebody who installs Whisper while
 * the page is open could never use it.
 */
let whisperless: VoiceFailure | null = null
/** The quiet source label for this recording; its lookup never gates audio. */
let source: { label: string; description: string } | null = null
let sourceToken = 0

/** The composer's own microphone. Set by `attachComposerVoice`. */
let defaultJob: VoiceJob | null = null
let activeJob: VoiceJob | null = null

/** The job a bare `press()` belongs to, as `DEFAULT_JOB` is in the original. */
export function attachComposerVoice(job: VoiceJob | null): void {
  defaultJob = job
  if (!job && state === "off") activeJob = null
}

/* ---- the recording ------------------------------------------------------ */

/**
 * **One recorder, so one job.** A press that lands while another is already
 * recording does not queue behind it or start a second stream — it stops
 * whichever one is running, the same as pressing the same button twice always
 * has. Two microphones open at once was never a thing this page could do.
 */
export function press(job?: VoiceJob): void {
  const want = job || defaultJob
  if (!want) return
  if (state === "recording") {
    stop()
    return
  }
  // Mid-transcription the button is not the way out — the row's Cancel is,
  // and it says so.
  if (state !== "off") return
  activeJob = want
  source = null
  const lookup = ++sourceToken
  void want.source?.().then((answer) => {
    if (activeJob !== want || state === "off" || lookup !== sourceToken) return
    source = answer
    showSource()
  }).catch(() => { /* A missing label must never prevent dictation. */ })
  if (whisperless && !want.pickEngine) {
    const failure = whisperless
    whisperless = null
    if (want.missingWhisper) want.missingWhisper(failure)
    else speak(complain(failure), true)
    return
  }
  const no = why()
  if (no) {
    speak(no, true)
    return
  }
  open(want)
}

/**
 * The send control: end this recording and deliver what it heard without
 * showing it first. Anything other than a recording that can be sent is an
 * ordinary press, so the same control still starts one.
 */
export function pressSend(job?: VoiceJob): void {
  if (state === "recording" && recording && activeJob?.send && (!job || job === activeJob)) {
    activeJob.beforeSend?.()
    recording.send = true
    stop()
    return
  }
  press(job)
}

/** True while a finished recording is on its way to a Session rather than into the box. */
export function sending(): boolean {
  return state !== "off" && !!recording?.send
}

function speak(text: string, bad?: boolean): void {
  ;(activeJob?.say ?? host.say)(text, bad)
}

function changed(): void {
  const job = activeJob
  ;(job?.changed ?? host.changed)(state)
  // A recording being sent outlives its composer. The one that mounted since
  // has to see it finish, or its microphone stays disabled for good.
  if (job?.changed && job.changed !== host.changed && job.guard()) host.changed(state)
}

/**
 * Ask for the microphone.
 *
 * Called straight out of the click, with nothing awaited in between:
 * `getUserMedia` is only allowed to prompt from inside a gesture, and a
 * permission prompt that never appears is indistinguishable from a button that
 * does nothing.
 */
function open(job: VoiceJob): void {
  const mine = ++token
  const controller = new AbortController()
  opening = controller
  state = "opening"
  show()
  if (job.pickEngine) releaseAudioSession = borrowAudioSession("play-and-record")
  const microphone = navigator.mediaDevices.getUserMedia({ audio: true })
  const connection = job.pickEngine ? captureMachineFetch() : null
  let expiry: ReturnType<typeof setTimeout> | undefined
  const dictationEngine = connection ? readDictationEngine(connection, controller.signal) : null
  let previewContext: AudioContext | undefined
  if (connection && typeof AudioWorkletNode === "function") {
    try {
      const Context = audioContextClass()
      if (Context) {
        previewContext = new Context()
        void previewContext.resume().catch(() => undefined)
      }
    } catch { /* The ordinary full recording can still be captured. */ }
  }

  const closeUnusedContext = () => {
    if (!previewContext) return
    shut(previewContext)
    previewContext = undefined
  }
  controller.signal.addEventListener("abort", closeUnusedContext, { once: true })

  void microphone.then(async (got) => {
    if (mine !== token || job.guard()) {
      silence(got)
      if (mine === token) cancel()
      return
    }
    stream = got
    expiry = setTimeout(() => controller.abort(), VOICE_PREPARE_MS)
    const selected = await dictationEngine
    const whisper = connection && selected !== "openai_realtime"
    const enginePicker = connection && selected ? { connection, selected } : undefined
    if (selected !== "openai_realtime" || !connection) {
      if (mine !== token) return
      if (job.guard() || (connection && !connection.current())) { cancel(); return }
      if (whisperless) {
        const failure = whisperless
        whisperless = null
        cancel()
        if (job.missingWhisper) job.missingWhisper(failure)
        else speak(complain(failure), true)
        return
      }
      begin(got, mine, undefined, enginePicker)
      if (whisper && startPreview(job, got, mine, connection, previewContext)) previewContext = undefined
      return
    }
    if (mine !== token || job.guard()) { if (mine === token) cancel(); return }
    closeUnusedContext()
    await connectRealtime(job, got, mine, connection, controller.signal, enginePicker)
  }, (error) => {
    if (mine !== token) return
    cancel()
    speak(refused(error), true)
  }).catch((error: unknown) => {
    if (mine !== token) return
    cancel()
    speak(liveFailure(error), true)
  }).finally(() => {
    closeUnusedContext()
    clearTimeout(expiry)
    if (opening === controller) opening = null
  })
}

type MachineConnection = NonNullable<ReturnType<typeof captureMachineFetch>>

/**
 * A Whisper take's words as they are heard, on the machine that will read
 * the whole take. Answers whether it took `previewContext`; without one, the
 * row says the preview is unavailable rather than staying blank.
 */
function startPreview(job: VoiceJob, got: MediaStream, mine: number, connection: MachineConnection, previewContext: AudioContext | undefined): boolean {
  const take = recording
  if (!take) return false
  let used = false
  if (previewContext) {
    let words = ""
    const current = () => mine === token && recording === take && state === "recording"
    take.whisperPreview = startWhisperPreview(previewContext, got, connection, freshKey, base64, (segment) => {
      if (!current()) return
      words = appendedText(words, segment)
      setLivePreview(job, words)
    }, () => {
      if (!current() || words) return
      take.whisperPreviewUnavailable = true
      setLivePreview(job, nextWord("voiceWhisperPreviewUnavailable"))
    }, recordVoiceDiagnostic)
    used = true
  } else {
    take.whisperPreviewUnavailable = true
    recordVoiceDiagnostic({ stage: "preview", code: "preview_no_pcm", bytes: 0, complete: false, elapsedMs: 0 })
  }
  drawn = ""
  show()
  return used
}

/** The realtime engine: connect with the tracks muted, then record once it answers. */
async function connectRealtime(
  job: VoiceJob, got: MediaStream, mine: number, connection: MachineConnection, signal: AbortSignal, enginePicker?: EnginePicker,
): Promise<void> {
  sourceToken += 1
  source = { label: nextWord("voiceEngineRealtime"), description: nextWord("voiceEngineRealtime") }
  state = "connecting"
  show()
  document.addEventListener("visibilitychange", backgrounded)
  window.addEventListener("pagehide", cancelWhileConnecting)
  const traditional = document.documentElement.lang === "zh-Hant"
  for (const track of got.getAudioTracks()) track.enabled = false
  const live = await connectLiveDictation(connection, got, freshKey(), signal, (text) => {
    if (mine !== token) return
    setLivePreview(job, traditional ? traditionalDictation(text) : text)
  })
  if (mine !== token || job.guard() || !connection.current()) {
    live.close()
    if (mine === token) cancel()
    return
  }
  window.removeEventListener("pagehide", cancelWhileConnecting)
  for (const track of got.getAudioTracks()) track.enabled = true
  begin(got, mine, live, enginePicker, traditional)
}

function setLivePreview(job: VoiceJob, text: string): void {
  const preview = job.host.querySelector<HTMLElement>(".voice-live-preview")
  if (!preview) return
  const atBottom = preview.scrollHeight - preview.clientHeight - preview.scrollTop <= 2
  preview.textContent = text
  if (atBottom) preview.scrollTop = preview.scrollHeight
}

function begin(
  got: MediaStream, mine: number, live?: Recording["live"], enginePicker?: Recording["enginePicker"], traditional = false,
): void {
  stream = got
  const take: Recording = {
    chunks: [], bytes: 0, complete: false, finished: false, limited: false, mime: "", revision: 0,
    live, enginePicker, traditional, retryWithWhisper: !!live,
  }
  recording = take
  try {
    const current = new MediaRecorder(got)
    recorder = current
    current.ondataavailable = (ev) => {
      if (mine !== token || recording !== take || !ev.data?.size) return
      if (take.bytes + ev.data.size > VOICE_RECORDING_BYTES) {
        take.limited = true
        stop()
        recover("recording_limit")
        return
      }
      take.chunks.push(ev.data)
      take.bytes += ev.data.size
      take.mime = ev.data.type || current.mimeType || take.mime
      take.revision += 1
      if (state === "recoverable") { drawn = ""; show() }
    }
    current.onstop = () => landed(mine)
    // A recorder that falls over mid-sentence: whatever it managed to collect
    // is still worth reading, so this ends the same way the button does rather
    // than throwing the words away and complaining.
    current.onerror = () => {
      if (mine !== token || recording !== take) return
      recordVoiceDiagnostic({ stage: "stopping", code: "recorder_error", bytes: take.bytes, complete: take.complete })
      stop()
    }
    // Ask for periodic checkpoints, keeping all chunks in order. Individual
    // chunks need not be playable; a browser may delay them despite timeslice.
    current.start(1000)
  } catch {
    // A browser that has `MediaRecorder` and will not build one for this
    // stream. Rare, and reported rather than swallowed: the microphone was
    // granted, so nothing else on screen would explain why the count never
    // started.
    live?.close()
    release()
    recording = null
    state = "off"
    show()
    // refusal-ok: a MediaRecorder the browser will not build throws a DOMException, which has no daemon code to name
    speak(S.webVoiceUnsupported, true)
    return
  }
  // Before the row is drawn, and still in the turn the recording started in.
  // See `listen`: the whole reason this is here is the gesture.
  listen(got)
  since = Date.now()
  state = "recording"
  show()
  // **The one moment somebody is not looking at the screen.** A press that
  // opens a microphone is followed by a person raising the phone and starting
  // to talk, and until something confirms it the honest reading of a screen
  // they cannot see is that the press missed. Best-effort by construction:
  // nothing here waits on it or reads its answer.
  knock()
  // Four times a second. The count is in whole seconds, and a one-second timer
  // drawing a one-second number lands visibly late about half the time.
  // effect-exception(timer): A 250 ms audio level beat in the non-React voice bridge.
  ticker = setInterval(() => beat(mine), 250)
  document.addEventListener("visibilitychange", backgrounded)
  window.addEventListener("pagehide", stop)
}

function cancelWhileConnecting(): void {
  if (state === "connecting") cancel()
}

function backgrounded(): void {
  if (document.visibilityState !== "hidden") return
  cancelWhileConnecting()
  stop()
}

function beat(mine: number): void {
  if (mine !== token) return
  // Whatever this job's own reason to give up early is. Nothing is lost that
  // was not already only a moment old. A recording the person already sent is
  // not given up on: leaving the Session is exactly what sending lets them do.
  if (activeJob?.guard() && !recording?.send) {
    cancel()
    return
  }
  if (state === "recording" && elapsed() >= MAX_SECONDS) {
    speak(fillWords(S.webVoiceLimit, { n: Math.round(MAX_SECONDS / 60) }))
    stop()
    return
  }
  say()
}

function elapsed(): number {
  return since ? (Date.now() - since) / 1000 : 0
}

/**
 * Stop capture immediately, then wait for encoded final data.
 *
 * The count restarts here rather than carrying on, because it stops being the
 * same number: up to this point it was how long you have been talking, and
 * after it, it is how long the machine has been thinking. One counter that
 * meant both would mean neither.
 */
function stop(): void {
  if (state !== "recording") return
  state = "stopping"
  since = Date.now()
  deadline(VOICE_STOP_MS, "stop_timeout")
  try {
    if (recorder?.state !== "inactive") recorder?.stop()
  } catch {
    // A refusal is not evidence that final bytes have been delivered. Keep
    // the callbacks and collected chunks until the bounded recovery path.
  } finally {
    const take = recording
    if (take?.live) {
      // Commit while the sender still has a live track. Do not wait for a
      // reply or for MediaRecorder to deliver its final bytes.
      take.liveAnswer = take.live.finish()
      void take.liveAnswer.catch(() => undefined)
    }
    stopCapture()
  }
  show()
}

function stopCapture(): void {
  recording?.whisperPreview?.close()
  silence(stream)
  stream = null
  deaf()
  releaseAudioSession?.()
  releaseAudioSession = undefined
}

function clearDeadline(): void {
  if (stageTimer !== null) clearTimeout(stageTimer)
  stageTimer = null
}

function deadline(ms: number, code: VoiceDiagnostic["code"]): void {
  clearDeadline()
  const mine = token, operation = attempt
  stageTimer = setTimeout(() => {
    stageTimer = null
    if (mine === token && operation === attempt) recover(code)
  }, ms)
}

function recover(code: VoiceDiagnostic["code"]): void {
  if (!recording) return
  const stage = state === "stopping" || state === "preparing" || state === "reading" ? state : "recoverable"
  clearDeadline()
  attempt += 1
  stopCapture()
  recording.live?.close()
  recoveryCode = code
  state = "recoverable"
  drawn = ""
  recordVoiceDiagnostic({ stage, code, bytes: recording.bytes, complete: recording.complete })
  // A sent recording whose composer has gone has no row left to offer Retry
  // in. Say it did not go, and free the microphone for the page that is open.
  if (recording.send && activeJob?.guard()) {
    speak(nextWord("voiceSendFailed"), true)
    cancel()
    return
  }
  show()
}

/** The browser may still finish after the recovery row appeared. Keep it. */
function landed(mine: number): void {
  if (mine !== token || !recording) return
  recording.complete = !recording.limited
  recording.finished = true
  release()
  if (state === "preparing" || state === "reading") {
    // A partial attempt must not consume the recording just completed by
    // the browser. Fence its answer and offer the full bytes for retry.
    recover("stop_timeout")
    return
  }
  clearDeadline()
  if (state === "recoverable" || recording.limited) { drawn = ""; show(); return }
  if (recording.liveAnswer) finishLive(recording, recording.liveAnswer)
  else processRecording()
}

function retry(): void {
  const take = recording
  if (!take || state !== "recoverable") return
  if (!take.bytes && !take.finished) {
    // There may be no checkpoint yet. Ask the existing recorder once more;
    // never open another microphone and overwrite what the person said.
    state = "stopping"
    since = Date.now()
    deadline(VOICE_STOP_MS, "stop_timeout")
    try {
      if (recorder && recorder.state !== "inactive") {
        recorder.requestData()
        recorder.stop()
      }
    } catch { /* the deadline offers recovery again */ }
    show()
    return
  }
  if (take.retryWithWhisper) {
    take.retryWithWhisper = false
    source = null
    const job = activeJob
    const mine = token
    void job?.source?.().then((answer) => {
      if (mine !== token) return
      source = answer
      showSource()
    }).catch(() => undefined)
  }
  processRecording()
}

function finishLive(take: Recording, answer: Promise<string>): void {
  const mine = token, operation = ++attempt, job = activeJob
  const current = () => mine === token && operation === attempt && recording === take
  state = "reading"
  since = Date.now()
  deadline(VOICE_PREPARE_MS, "read_timeout")
  show()
  void answer.then((text) => {
    if (!current()) return
    const said = (take.traditional ? traditionalDictation(text) : text).trim()
    if (!said) { recover("processing_failed"); speak(S.webVoiceEmpty); return }
    cancel()
    knockTwice()
    if (take.send && job?.send) job.send(said)
    else job?.sink(said)
  }, (error: unknown) => {
    if (!current()) return
    recover(error instanceof LiveDictationError && error.code === "voice_realtime_audio_empty"
      ? "realtime_audio_empty" : "processing_failed")
    speak(liveFailure(error), true)
  })
}

function processRecording(): void {
  const take = recording, job = activeJob
  if (!take) return
  clearDeadline()
  const mine = token, operation = ++attempt
  const current = () => mine === token && operation === attempt && recording === take
  state = "preparing"
  since = Date.now()
  deadline(VOICE_PREPARE_MS, "prepare_timeout")
  show()
  const revision = take.revision
  if (!take.prepared || take.prepared.revision !== revision) {
    take.closeDecoder?.()
    take.closeDecoder = undefined
    const promise = prepare(new Blob(take.chunks, { type: take.mime }), take)
    take.prepared = { revision, promise }
    void promise.catch(() => {
      if (take.prepared?.promise === promise) take.prepared = undefined
    })
  }
  take.prepared.promise.then((audio) => {
    if (!current()) return null
    clearDeadline()
    state = "reading"
    since = Date.now()
    deadline(VOICE_READ_MS, "read_timeout")
    show()
    if (!take.reading || take.reading.revision !== revision) {
      const prior = take.reading?.promise
      // If final bytes arrived during a partial attempt, wait for that host
      // request to settle before starting the manually requested full one.
      const request: Promise<VoiceAnswer> = Promise.resolve(prior).catch(() => null).then(() => {
        if (!current()) return {}
        return job?.transcribe ? job.transcribe(audio, RATE) : postVoice(audio, RATE)
      })
      take.reading = { revision, promise: request }
      void request.then((answer) => {
        if (!String(answer.text || "").trim() && take.reading?.promise === request) take.reading = undefined
      }, () => { if (take.reading?.promise === request) take.reading = undefined })
    }
    return take.reading.promise
  }).then((answer) => {
    if (!current() || !answer) return
    const said = String(answer.text || "").trim()
    // Empty recognition is retryable too: keep the original rather than
    // silently throwing away a recording that might contain speech.
    if (!said) { recover("processing_failed"); speak(S.webVoiceEmpty); return }
    cancel()
    knockTwice()
    if (take.send && job?.send) job.send(said)
    else job?.sink(said, polishOutcome(answer))
  }).catch((e: VoiceFailure) => {
    if (!current()) return
    recover("processing_failed")
    if (e?.code === "no_whisper" && job?.missingWhisper) {
      job.missingWhisper(e)
      return
    }
    speak(complain(e), !e || e.code !== "too_short")
  })
}

/// Back to nothing, with the microphone already handed back or never taken.
function quit(): void {
  if (ticker) clearInterval(ticker)
  ticker = null
  since = 0
  state = "off"
  show()
}

/**
 * Changed your mind.
 *
 * Offered while it is reading as well as while it is listening, because that
 * wait is the long one: the first transcription after a reboot is twelve
 * seconds, and somebody who has decided to type it instead should not have to
 * watch the rest of them go by. The request carries on at the daemon and its
 * answer is dropped when it lands — there is no way to recall a transcription
 * that is already running, and pretending otherwise would mean waiting for it
 * to confirm before the button appeared to work.
 */
export function cancel(): void {
  token += 1
  attempt += 1
  clearDeadline()
  opening?.abort()
  opening = null
  if (recording) recording.discarded = true
  recording?.live?.close()
  recording?.whisperPreview?.close()
  recording?.closeDecoder?.()
  recording = null
  if (recorder && recorder.state !== "inactive") {
    try {
      recorder.stop()
    } catch {
      /* it is going either way */
    }
  }
  release()
  quit()
}

function release(): void {
  document.removeEventListener("visibilitychange", backgrounded)
  window.removeEventListener("pagehide", stop)
  window.removeEventListener("pagehide", cancelWhileConnecting)
  if (recorder) {
    recorder.ondataavailable = null
    recorder.onstop = null
    recorder.onerror = null
  }
  recorder = null
  stopCapture()
}

/* ---- what it looks like ------------------------------------------------- */

/**
 * The row, built once per state and then left alone.
 *
 * Rebuilding it on every tick would take the buttons out from under a thumb
 * four times a second. So only the count is written after this, into a text
 * node that is already on screen — and the meter is a dot that is also already
 * on screen, around which a disc widens and narrows while the box either of
 * them occupies does not change at all.
 */
function show(): void {
  const job = activeJob
  if (!job) {
    changed()
    return
  }
  // **Only the composer's own microphone reads this.** `composer.css` keys the
  // icon swap off this attribute on `.composer` itself, not off the row the
  // way everything else here is job-relative. React never renders it, so this
  // is the only writer.
  if (job.composer) job.composer.dataset.voice = state

  const box = job.host
  // `opening` is the browser's own permission sheet, which is on top of the
  // page and says more than this row could. A row that appears for the length
  // of a prompt is a flicker.
  if (state === "off" || state === "opening") {
    if (drawn) {
      drawn = ""
      holdSpin(null)
      still()
      box.textContent = ""
      box.hidden = true
      box.removeAttribute("data-near")
      box.removeAttribute("data-slow")
    }
    changed()
    return
  }
  if (drawn !== state) {
    // Whatever the last state was drawing into, it is about to stop existing.
    still()
    drawn = state
    box.textContent = ""
    box.removeAttribute("data-near")
    box.removeAttribute("data-slow")
    if (state !== "recording" && state !== "recoverable") {
      // The same turning mark the session list draws, on the same clock — this
      // page has one way of saying "something is happening over there".
      const spin = document.createElement("canvas")
      spin.className = "spin"
      box.appendChild(spin)
      holdSpin(spin)
      paintSpin(spin)
    } else if (state === "recoverable") {
      holdSpin(null)
    } else if (meterHears()) {
      // The dot this row has always drawn, now with a disc around it that
      // answers to the room instead of to a clock. `data-live` is what takes
      // the CSS animation off the dot: two things writing to one element
      // fight, and the one that knows what is being heard should win. The disc
      // is an element of its own rather than a pseudo of the dot's, because
      // the property it lives on is written from here.
      //
      // Decoration, and only decoration: the seconds beside it are the
      // substance of this row and are what a screen reader is given.
      holdSpin(null)
      const meter = document.createElement("span")
      meter.className = "dot"
      meter.setAttribute("data-live", "1")
      const ring = document.createElement("span")
      ring.className = "disc"
      meter.appendChild(ring)
      box.appendChild(meter)
      startMeter(ring)
    } else {
      // No analyser: reduced motion, or a browser that would not build the
      // graph. The same dot, left to the stylesheet.
      holdSpin(null)
      const dot = document.createElement("span")
      dot.className = "dot"
      box.appendChild(dot)
    }
    const what = document.createElement("span")
    what.className = "what"
    const said = document.createElement("span")
    said.className = "said"
    const note = document.createElement("span")
    note.className = "note"
    note.textContent = state === "recoverable" ? nextWord(recording?.bytes ? "voiceRecoveryKept"
      : recording?.finished ? "voiceRecoveryEmpty" : "voiceRecoveryNoBytes")
      : recording?.send ? (job.willSend ?? nextWord("voiceWillSend"))
      : state === "reading" ? S.webVoiceSlow : nextWord("voiceMicStopped")
    what.appendChild(said)
    what.appendChild(note)
    box.appendChild(what)

    const enginePicker = state === "recording" ? recording?.enginePicker : undefined
    if (enginePicker) {
      box.appendChild(engineSelect(enginePicker, () => activeJob?.say ?? host.say))
    } else {
      const sourceLabel = document.createElement("span")
      sourceLabel.className = "source"
      sourceLabel.hidden = true
      box.appendChild(sourceLabel)
      showSource()
    }

    /**
     * The ways out, in the order this page puts every pair — the one that
     * undoes on the left, the one that goes on with it on the right.
     *
     * **Two of them while it is listening.** Ending a recording used to live
     * only on the microphone beside the box, which meant the row that says a
     * recording is happening was not the row you could end one from. The
     * microphone still stops it; it simply stopped being the only way, and
     * this is the one place somebody is already looking.
     *
     * Processing can be paused without discarding the audio. Recovery offers
     * separate retry and explicit discard controls.
     */
    const acts = document.createElement("div")
    acts.className = "acts"
    if (state === "recording") {
      acts.appendChild(way(S.webCancel, "drop", cancel))
      // A job that can send puts Send here, with the paper plane, and the
      // microphone beside the box becomes Stop, which writes the words into
      // the box. The row is where the eye already is, so it carries the
      // action that finishes the message; the smaller control keeps it.
      const job = activeJob
      if (job?.send) acts.appendChild(sendWay(() => pressSend(job)))
      else acts.appendChild(way(S.webVoiceDone, "go", stop))
    } else if (state === "connecting") {
      acts.appendChild(way(S.webCancel, "drop", cancel))
    } else if (state === "recoverable") {
      acts.appendChild(way(nextWord("voiceDiscard"), "drop", cancel))
      if (recording?.bytes || !recording?.finished) {
        const label = !recording?.bytes ? "voiceWaitForAudio" : recording.retryWithWhisper ? "voiceRetryWithWhisper"
          : recording.complete ? "voiceRetry" : "voiceTryPartial"
        acts.appendChild(way(nextWord(label), "go", retry))
      }
    } else {
      acts.appendChild(way(nextWord("voicePause"), "drop", () => recover("paused")))
    }
    box.appendChild(acts)
    if (state === "recording" && (recording?.live || recording?.whisperPreview || recording?.whisperPreviewUnavailable)) {
      const preview = document.createElement("div")
      preview.className = "voice-live-preview"
      preview.tabIndex = 0
      preview.setAttribute("role", "region")
      preview.setAttribute("aria-label", nextWord(recording.live ? "voiceEngineRealtime" : "voiceEngineWhisper"))
      if (recording.whisperPreviewUnavailable) preview.textContent = nextWord("voiceWhisperPreviewUnavailable")
      box.appendChild(preview)
    }

    box.hidden = false
  }
  say()
  changed()
}

/** Update the already-drawn source without rebuilding buttons under a thumb. */
function showSource(): void {
  const label = activeJob?.host.querySelector<HTMLElement>(".source")
  if (!label) return
  label.hidden = !source
  label.textContent = source?.label ?? ""
  label.title = source?.description ?? ""
  label.setAttribute("aria-label", source?.description ?? "")
}

/// The count, and only the count.
function say(): void {
  const box = activeJob?.host
  const said = box?.querySelector(".said")
  if (!box || !said) return
  const n = Math.floor(elapsed())
  if (state === "connecting") {
    said.textContent = nextWord("voiceRealtimeConnecting")
    return
  }
  if (state === "recoverable") {
    const key = recoveryCode === "recording_limit" ? "voiceRecordingLimit"
      : recording?.finished && !recording.bytes ? "voiceNoAudioFinished"
      : !recording?.complete ? (recording?.bytes ? "voiceIncomplete" : "voiceNoAudioYet")
      : recoveryCode === "stop_timeout" ? "voiceRecoveredLate"
      : recoveryCode === "paused" ? "voicePaused" : "voiceRetryNeeded"
    said.textContent = nextWord(key)
    box.setAttribute("data-slow", "1")
    return
  }
  if (state === "stopping" || state === "preparing") {
    said.textContent = fillWords(nextWord(state === "stopping" ? "voiceStopping" : "voicePreparing"), { n })
    box.setAttribute("data-slow", "1")
    return
  }
  if (state === "reading") {
    said.textContent = fillWords(S.webVoiceReading, { n })
    const note = box.querySelector(".note")
    if (note) note.textContent = recording && !recording.complete ? nextWord("voicePartialWarning")
      : recording?.send ? (activeJob?.willSend ?? nextWord("voiceWillSend")) : recording?.live && recording.retryWithWhisper ? "" : S.webVoiceSlow
    if (recording && !recording.complete) box.setAttribute("data-slow", "1")
    // Twelve seconds of nothing has an explanation and it is worth giving.
    // Anything shorter does not, and a permanent line of it would be an
    // apology for a wait that usually is not one.
    if (n >= SLOW_SECONDS) box.setAttribute("data-slow", "1")
    return
  }
  said.textContent = fillWords(S.webVoiceListening, { t: mmss(n) })
  // Running out of room, said before it happens rather than announced
  // afterwards.
  if (MAX_SECONDS - n <= NEAR_SECONDS) box.setAttribute("data-near", "1")
}

/**
 * Whether the microphone is open.
 *
 * The one reason the button stays alive when the rest of the composer has gone
 * dead — a session closing underneath a recording must not leave it with
 * nothing to stop it.
 */
export function live(): boolean {
  return state === "recording"
}

/** Part of a message that has not arrived yet, the way a picture still shrinking is. */
export function busy(): boolean {
  return state !== "off"
}

/** What the row is doing now, for a component drawing itself for the first time. */
export function voiceState(): VoiceState {
  return state
}