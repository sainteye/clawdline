import { publish } from "../bus/bus.ts"
import { COMPOSE_APPEND, MENU_FOLLOW } from "../bus/channels.ts"
import { useChannel } from "../bus/use-channel.ts"
import { decodeToolDraft, encodeToolDraft, toolMessage, type ToolAttachment, type ToolDraft } from "../tool-library/model.js"
import { shortcutAria } from "../shortcuts.js"
import type { AssistantFactsReading } from "./assistant-facts.js"
import { useEffect, useLayoutEffect, useRef, useState, useSyncExternalStore } from "react"
import type { ReactNode, RefObject } from "react"
import type { AssistantSkill, SessionRow } from "@clawdline/contract"
import { antigravitySlashDraft, assistantComposeAdmits, assistantProtocolOwned, assistantLabel, assistantUnavailable, assistantStateCurrent, type AssistantFacts } from "./antigravity-ui.js"
import { currentCatalogTag, catalogWord } from "../catalog.js"
import { RefusalError } from "@clawdline/core"
import { client, followsRelay } from "../client.js"
import { captureMachineFetch } from "../cloud/install.js"
import { primeChime } from "../realtime/chime.js"
import { showModalWithoutChoice } from "../modal-focus.js"
import * as L from "../legacy/bridge.js"
import { createShots, carriesFiles, carriesPicture } from "../legacy/shots-bridge.js"
import { composerDraftKey, composerDrafts } from "./composer-drafts.js"
import * as V from "../legacy/voice-bridge.js"
import { dictatedFrom, dictationPictures, polishWord, swapDictation, type Dictated } from "./voice-polish.js"
import { interventionTarget, sameInterventionTarget, type InterventionTarget } from "./intervention-composer.js"
import {
  clampSkillPickerIndex,
  filterSkills,
  heldSkills,
  loadSkills,
  selectedSkill,
  commandInvocation,
  commandDescription,
  skillQuery,
} from "../legacy/skills-bridge.js"
import { toast } from "../overlays/toast.js"
import { nextWord } from "../next-strings.js"
import { canOpenMachinePairing, openMachinePairing } from "../legacy/devices-bridge.js"
import { watchMachinePaired } from "../cloud/pairing-completion.js"
import { writeIsOff } from "./outcome.js"
import { deliverUntilSeen, pendingSends, nextMessages, queueSessionInputInBrowser } from "./send.js"
import { Waiting } from "./Waiting.js"
import { ImageMarkup } from "./ImageMarkup.js"
import { usePromptSuggestion } from "./prompt-suggestions.js"
import "./prompt-suggestions.css"
import { ComposerBox } from "./ComposerBox.js"
import { voiceSource } from "./voice-source.js"
import "./voice-source.css"
import "./voice-polish.css"
import "./drop-target.css"
import { RemotePermissions } from "./RemotePermissions.js"
import { Start } from "./Start.js"
import { commandCatalog } from "../legacy/command-catalog.js"
import { nativeTerminalAvailable, nativeTerminalCommand } from "./native-terminal-command.js"
import { droppedFiles, droppedReferences, nativeDroppedPaths } from "./file-drop.js"
import { resumeCommandQuery } from "./resume-command.js"
import { composerBoxClass, createComposerCompositionHandlers, shouldRefreshKeyboardBar } from "./composer-ime.js"

/**
 * The composer, as the original's `form#composer` is built.
 *
 * Same seven children in the same order — `.waiting`, `.shots`, `.voice`,
 * `.skill-menu`, `.box`, `input#pick`, `.why` — and inside the box the same four:
 * `button.attach`, `button.mic`, `div#msg.msg` and `button.send`. The message box
 * is a `contenteditable` div, as it is there; `legacy/composer.css` sizes it by
 * that element and nothing else (see the note on `.composer .msg` there).
 *
 * What this daemon cannot do is still drawn, switched off, rather than left out:
 * a row that is missing reads as something the reader misremembered.
 *
 * - `.waiting` is its own component (`Waiting.tsx`), filled from the row's
 *   parsed `menu` and answered through `POST /key`, as the original's is.
 * - `.shots`, `input#pick` and `button.attach` are `input/shots.js`
 *   (`legacy/shots-bridge.ts`): a picture is picked, pasted or dropped on the
 *   detail pane, shrunk here, drawn as a thumbnail and sent beside the words
 *   as a `data:` URL. The listeners that file binds at its foot are bound
 *   below, on the same elements.
 * - `.voice` and `button.mic`: dictation, through `POST /v1/voice`. The row is
 *   built by `legacy/voice-bridge.ts` exactly as `input/voice.js` builds it —
 *   once per state, so a tick does not take the buttons out from under a thumb
 *   — and this component owns only the microphone's three attributes, the
 *   element the row is drawn into, and where the words land.
 * - `.skill-menu` is `SkillPicker` (`legacy/skills-bridge.ts`): typing `/`
 *   (or Codex's `$`) as the whole box asks `GET /v1/sessions/<id>/skills`
 *   once and draws every match in a scrollable list; ↑↓ move, Tab or Return choose,
 *   Esc closes, and choosing writes the invocation into the box — it never
 *   sends.
 *
 * Two things differ from the original and are said here rather than hidden:
 * the original reports a failed send in a toast and the words are gone, and
 * here a message that did not go stays on its card at the end of the
 * transcript, saying so, with a way to send it again (`pending.ts`) — only a
 * failed quit line, which has no card, is written on the `.why` line; and the
 * original's `write` flag comes from `/v1/health`, which this daemon's health
 * does not carry. A write refusal closes this machine's box with its actual
 * reason; a completed pairing or an explicit retry opens it again.
 *
 * `hasKeyboard` and `words` come from the copied modules through the bridge.
 * `useKeyboardBar` below is still a local rendering of `input/edges.js`, which
 * is not among the copied modules.
 */
export function Composer({
  row,
  active = true,
  onDid,
  onSent,
  onNativeTerminal,
  onScreen,
  suggestedDraft,
  toolDraft,
  toolIdentity = "",
  remote,
  assistantFacts,
  assistantQueues = false,
  assistantReadiness,
}: {
  /** Fresh readiness for the selected machine's provider, supplied by the Session host. */
  assistantFacts?: AssistantFacts
  assistantReadiness?: AssistantFactsReading["kind"]
  /** The machine takes a message sent during an owned turn (`capabilities.queue`), as last read. */
  assistantQueues?: boolean
  row: SessionRow | null
  active?: boolean
  onDid: () => void
  /** After a delivered send; nothing when left out (`Detail`'s `onSent`). */
  onSent?: () => void
  onNativeTerminal?: () => void
  onScreen?: () => void
  toolDraft?: ToolDraft | null
  toolIdentity?: string
  suggestedDraft?: { target: InterventionTarget; text: string; id: number } | null
  /** A fixed remote destination uses this same editor and picture path. */
  remote?: { key: string; machineID: string; assistant?: string; canSend: boolean; allowPictures: boolean;
    assistantFacts?: AssistantFacts; state?: string; hasMenu?: boolean;
    transcribe?: (audio: string, rate: number) => Promise<{ text?: string; ms?: number }>;
    loadSkills?: () => Promise<AssistantSkill[]>;
    restoreDraft?: { id: number; text: string; images: readonly string[] } | null;
    onSend(text: string, pictures: readonly string[]): Promise<void> }
}) {
  const T = L.strings
  const allowPictures = !remote || remote.allowPictures
  const msg = useRef<HTMLDivElement>(null)
  const send = useRef<HTMLButtonElement>(null)
  const [text, setText] = useState("")
  const [tool, setTool] = useState<ToolAttachment | null>(null)
  const toolAttachment = useRef<ToolAttachment | null>(null)
  const appliedTool = useRef("")
  const draftKey = remote ? JSON.stringify([remote.machineID, remote.key]) : composerDraftKey(row)
  const [draftReady, setDraftReady] = useState(false)
  const alive = useRef(false)
  const draftWarningShown = useRef(false)
  const warnDraft = () => {
    if (draftWarningShown.current) return
    draftWarningShown.current = true
    toast(catalogWord("composerDraft", "storageUnavailable"), true)
  }
  const [{ Shots, shotsHTML, subscribeShots, shotsVersion }] = useState(() => createShots())
  // effect-exception(edited-state): A layout effect on every Session page that writes the stored draft into the editable box before paint and owns the pagehide/visibility flush; moving the read into useRead's passive effect would change when the draft appears and when the request starts.
  useLayoutEffect(() => {
    alive.current = true
    let current = true
    void composerDrafts.read(draftKey).then(draft => {
      if (!current || !msg.current) return
      if (!draft.durable) warnDraft()
      const decoded = decodeToolDraft(draft.text)
      toolAttachment.current = decoded.attachment; setTool(decoded.attachment)
      msg.current.textContent = decoded.text
      setText(decoded.text)
      setDraftReady(true)
    }).catch(() => {
      if (current) { setDraftReady(true); warnDraft() }
    })
    const flush = () => { if (draftKey) void composerDrafts.flushText(draftKey).catch(warnDraft) }
    const hidden = () => { if (document.visibilityState === "hidden") flush() }
    window.addEventListener("pagehide", flush)
    document.addEventListener("visibilitychange", hidden)
    return () => {
      current = false
      alive.current = false
      flush()
      window.removeEventListener("pagehide", flush)
      document.removeEventListener("visibilitychange", hidden)
    }
  }, [draftKey, Shots])
  const saveText = (value: string) => {
    composerDrafts.stageText(draftKey, encodeToolDraft(value, toolAttachment.current))
    // Clearing must delete the durable copy immediately, including a submitted draft.
    if (!value && draftKey) void composerDrafts.flushText(draftKey).catch(warnDraft)
  }

  // True from the moment a send starts until its answer comes back. A ref as
  // well as state, because Return does not go through the disabled button and a
  // second Return inside the same render would otherwise send a second request.
  const [sending, setSending] = useState(false)
  const inFlight = useRef(false)
  const [blocked, setBlocked] = useState<{ machine: string; code: string } | null>(null)
  const [failure, setFailure] = useState("")
  const [editingShot, setEditingShot] = useState<ReturnType<typeof Shots.shot>>(null)
  const sendWidth = useRef({ word: "", px: 0 })
  const pick = useRef<HTMLInputElement>(null)
  // `renderComposer` reads the pictures on every draw; a change to them is a draw.
  useSyncExternalStore(subscribeShots, shotsVersion)
  const shotsBusy = Shots.busy()
  const voiceRow = useRef<HTMLDivElement>(null)
  const voiceJob = useRef<V.VoiceJob | null>(null)
  // The machine on screen when the send control was pressed. Its words go
  // there or nowhere: the page may have moved to another machine since.
  const voiceTarget = useRef<ReturnType<typeof captureMachineFetch> | null>(null)
  // The voice copilot's done chime, opened in the send tap so iOS lets it
  // sound later, and played only once the machine has the message.
  const voiceChime = useRef<ReturnType<typeof primeChime> | null>(null)
  const voiceInstallDialog = useRef<HTMLDialogElement>(null)
  const [voiceInstall, setVoiceInstall] = useState<{ reason?: string; help: boolean } | null>(null)
  const form = useRef<HTMLFormElement>(null)
  // What the microphone is doing, which is the whole of what `renderComposer`
  // reads back from `Voice`: `voiceBusy` for the two waits, `voiceLive` for
  // the one control that must stay alive through them.
  const [voice, setVoice] = useState<V.VoiceState>(V.voiceState)
  // What the optional cleanup did to the words dictated last: replaced them
  // (with Whisper's own text kept to offer back), or kept them and why.
  const [dictated, setDictated] = useState<Dictated | null>(null)
  // `SkillPicker`'s three fields: the rows drawn, the highlighted one, and
  // whether the menu is up. The catalog itself is held by the bridge.
  const [skills, setSkills] = useState<{ shown: boolean; matches: AssistantSkill[]; selected: number }>({
    shown: false,
    matches: [],
    selected: 0,
  })
  // Retain only the last displayed rows for the exit picture. Selection logic
  // still uses `skills`, which is cleared immediately when the picker closes.
  const skillPicture = useRef(skills)
  if (skills.shown) skillPicture.current = skills
  const skillMenu = useRef<HTMLDivElement>(null)
  // The session a catalog that arrives late is compared against.
  const rowRef = useRef(row)
  rowRef.current = row

  const composing = useRef(false)
  useKeyboardBar(msg, composing)

  useEffect(() => {
    const dialog = voiceInstallDialog.current
    if (!dialog) return
    if (voiceInstall) showModalWithoutChoice(dialog)
    if (!voiceInstall && dialog.open) dialog.close()
  }, [voiceInstall])

  const machine = remote?.machineID ?? (row ? L.machineFor(row).id : "")
  const blockedCode = !remote && blocked?.machine === machine ? blocked.code : ""
  const remoteControl = row?.backend === "claude_remote"
  const write = remote ? remote.canSend : !blockedCode
  const protocolOwned = !remote && assistantProtocolOwned(row)
  const providerOn = assistantComposeAdmits(remote?.assistant ?? row?.assistant, remote?.assistantFacts ?? assistantFacts,
    remote ? remote.state : row?.state, remote ? !!remote.hasMenu : !!row?.menu, protocolOwned)
  const on = draftReady && write && (remote ? remote.canSend : !!row) && providerOn
  const promptSuggestion = usePromptSuggestion(row, on && !remote, active)
  const modifiedSpace = useRef(false)
  const ghost = !composing.current && !text && !shotsBusy && voice === "off" && !sending && !skills.shown && !Shots.count()
    ? promptSuggestion.candidate : null
  const cardsVersion = useSyncExternalStore(pendingSends.subscribe, pendingSends.getVersion)
  const terminalShortcut = !remote && row && onNativeTerminal && nativeTerminalCommand("/help", row.assistant, row.backend) &&
    (text.trimStart().startsWith("/") || pendingSends.of(row.id).some(card => nativeTerminalCommand(card.text, row.assistant, row.backend, card.pictures.length)))
  // effect-exception(write): It delivers a queued protocol-owned message card.
  useEffect(() => {
    if (!protocolOwned || !row) return
    const observation = row.source?.freshness === "current" && row.source.observed_at
      ? `${row.execution_generation}:${row.source.observed_at}` : ""
    const card = nextMessages.take(row.id, row.state === "idle" && !row.menu, observation, on, Date.now())
    if (!card) return
    void deliverUntilSeen(card).then(code => {
      if (writeIsOff(code)) setBlocked({ machine, code })
      onDid()
    })
  }, [row, protocolOwned, on, machine, cardsVersion, onDid])
  const dropEditor = useRef({ draftKey, append: (value: string) => {} })
  dropEditor.current = { draftKey, append: (value: string) => {
    const el = msg.current
    if (!el) return
    el.focus({ preventScroll: true })
    caretToEnd()
    insertText((rawText() && !/\s$/.test(rawText()) ? " " : "") + value + " ")
    setText(rawText())
    saveText(rawText())
  } }
  // The picture listeners are bound once, and ask what is open when they fire.
  const open = useRef({ on, allowPictures })
  open.current = { on, allowPictures }

  // effect-exception(write): It restores a returned draft into the editor and saves it.
  useEffect(() => {
    const draft = remote?.restoreDraft
    if (!draftReady || !draft || !msg.current) return
    msg.current.textContent = draft.text
    setText(draft.text)
    saveText(draft.text)
    if (allowPictures) Shots.restore(draft.images)
    msg.current.focus({ preventScroll: true })
    caretToEnd()
  }, [remote?.restoreDraft?.id, draftReady])

  useEffect(() => watchMachinePaired((pairedMachine) => {
    setBlocked((was) => was?.machine === pairedMachine ? null : was)
    setFailure("")
  }), [])

  // `input/shots.js`, the foot of the file: a paste anywhere on the page, and
  // a drag onto the whole detail pane.
  // effect-exception(other): Paste and drag listeners that add pictures; the async work starts in event handlers, not as a read.
  useEffect(() => {
    const say = (text: string, bad: boolean) => toast(text, bad)
    // Paste, because copying a screenshot and pressing paste is how this is
    // done everywhere else. Not while the filter box has the focus.
    const paste = (ev: ClipboardEvent) => {
      if (!open.current.on || !open.current.allowPictures) return
      if (document.activeElement === document.getElementById("filter")) return
      // The box runs first and takes anything with words in it; a paste
      // already spoken for is left alone.
      if (ev.defaultPrevented) return
      if (!carriesPicture(ev.clipboardData)) return
      ev.preventDefault()
      Shots.add(ev.clipboardData?.files, say)
    }
    // The whole pane is the target, and the document swallows the drops that
    // miss, because the browser's own answer to those is to leave the page.
    const over = (ev: DragEvent) => {
      if (carriesFiles(ev.dataTransfer)) ev.preventDefault()
    }
    const pane = document.getElementById("pane-detail")
    let depth = 0
    const enter = (ev: DragEvent) => {
      if (!carriesFiles(ev.dataTransfer) || !open.current.on) return
      depth += 1
      pane?.classList.add("dropping")
    }
    const leave = () => {
      depth = Math.max(0, depth - 1)
      if (!depth) pane?.classList.remove("dropping")
    }
    const drop = (ev: DragEvent) => {
      depth = 0
      pane?.classList.remove("dropping")
      if (!carriesFiles(ev.dataTransfer)) return
      ev.preventDefault()
      if (!open.current.on) {
        say(T.webShotNeedsSession, true)
        return
      }
      if (!ev.dataTransfer) return
      const dropped = droppedFiles(ev.dataTransfer)
      const target = dropEditor.current
      void nativeDroppedPaths().then(paths => {
        if (dropEditor.current.draftKey !== target.draftKey) return
        const references = droppedReferences(dropped, paths)
        if (references.text) dropEditor.current.append(references.text)
        if (references.namesOnly) say(nextWord("dropNamesOnly"), false)
      })
      if (dropped.pictures.length && open.current.allowPictures) Shots.add(dropped.pictures, say)
    }
    document.addEventListener("paste", paste)
    document.addEventListener("dragover", over)
    document.addEventListener("drop", over)
    pane?.addEventListener("dragenter", enter)
    pane?.addEventListener("dragleave", leave)
    pane?.addEventListener("drop", drop)
    return () => {
      document.removeEventListener("paste", paste)
      document.removeEventListener("dragover", over)
      document.removeEventListener("drop", over)
      pane?.removeEventListener("dragenter", enter)
      pane?.removeEventListener("dragleave", leave)
      pane?.removeEventListener("drop", drop)
      pane?.classList.remove("dropping")
    }
  }, [T])
  const voiceBusy = voice !== "off"
  const voiceLive = voice === "recording"
  let placeholder = (remote?.assistant ?? row?.assistant) === "grok" ? catalogWord("grok", "placeholder") : T.placeholder
  if ((remote?.assistant ?? row?.assistant) === "antigravity") placeholder = catalogWord("antigravity", "placeholder")
  else if ((remote?.assistant ?? row?.assistant) === "codex") {
    const name = assistantLabel(remote?.assistant ?? row?.assistant)
    placeholder = placeholder.replace("Claude Code", name).replace("Claude", name)
    if (placeholder === T.placeholder) placeholder = name + "…"
  }
  const keyboard = L.keyboard()

  // **The width is pinned before the word changes**, as `renderComposer` does:
  // measured while the button says the shorter word and held while it says the
  // longer one, so a press does not move the box under it.
  useLayoutEffect(() => {
    const button = send.current
    if (!button || sending) return
    if (sendWidth.current.word !== T.webSend) sendWidth.current = { word: T.webSend, px: 0 }
    if (!sendWidth.current.px) sendWidth.current.px = button.offsetWidth
  })

  /** What is in the box, as text. `innerText`, so line breaks survive; a non-breaking space becomes an ordinary one. */
  const rawText = () => msg.current?.textContent
    ? String(msg.current.innerText || "").replace(/\u00A0/g, " ") : ""
  const changed = () => {
    promptSuggestion.dismiss()
    setText(rawText())
    saveText(rawText())
    setFailure("")
    skillsChanged()
  }
  const ime = createComposerCompositionHandlers({ composing, element: () => msg.current, readText: rawText, onChanged: changed, onStart: promptSuggestion.dismiss })

  const acceptPromptSuggestion = (): boolean => {
    const el = msg.current
    if (!ghost || !el || composing.current || (el.textContent ?? "") !== "" || !on || inFlight.current) return false
    const accepted = promptSuggestion.take(ghost.id ?? "")
    if (!accepted) return false
    el.focus({ preventScroll: true })
    caretToEnd()
    insertText(accepted.text ?? "")
    changed()
    caretToEnd()
    return true
  }

  const promptAcceptor = useRef(acceptPromptSuggestion)
  promptAcceptor.current = acceptPromptSuggestion
  useEffect(() => {
    const el = msg.current
    if (!el) return
    const beforeInput = (event: InputEvent) => {
      if (!composing.current && !modifiedSpace.current && !event.isComposing && event.cancelable && event.inputType === "insertText" && event.data === " " && promptAcceptor.current()) event.preventDefault()
    }
    el.addEventListener("beforeinput", beforeInput)
    return () => el.removeEventListener("beforeinput", beforeInput)
  }, [])

  /** `SkillPicker.hide()`. */
  const hideSkills = () => setSkills((was) => (was.shown || was.matches.length ? { shown: false, matches: [], selected: 0 } : was))

  /**
   * `SkillPicker.changed()`: what the box says now decides whether the menu is
   * up. A catalog not yet held is asked for once, and the menu is drawn when it
   * arrives — if the box still asks for it and the same session is open.
   */
  const skillsChanged = () => {
    const at = rowRef.current
    const assistant = remote?.assistant ?? at?.assistant
    const target = remote?.key ?? at?.id
    const q = target ? skillQuery(rawText(), assistant) : null
    if (q === null || !target) {
      hideSkills()
      return
    }
    const held = heldSkills(target, assistant)
    if (held) {
      const matches = filterSkills(held, q, rawText()[0])
      setSkills((was) =>
        matches.length
          ? { shown: true, matches, selected: clampSkillPickerIndex(was.selected, matches.length) }
          : { shown: false, matches: [], selected: 0 },
      )
      return
    }
    const fallback = filterSkills(commandCatalog(assistant, []), q, rawText()[0])
    setSkills({ shown: fallback.length > 0, matches: fallback, selected: 0 })
    void loadSkills(target, remote?.loadSkills, assistant).then(() => {
      if ((remote?.key ?? rowRef.current?.id) === target && heldSkills(target, assistant)) skillsChanged()
    })
  }

  /** `SkillPicker.move(delta)`: false when there is no menu to move in. */
  const moveSkill = (delta: number): boolean => {
    if (!skills.shown || !skills.matches.length) return false
    setSkills((was) => ({ ...was, selected: Math.max(0, Math.min(was.matches.length - 1, was.selected + delta)) }))
    return true
  }

  /**
   * `SkillPicker.accept()`: complete, do not execute. The box becomes the
   * invocation and a space, so the next Return sends the finished line through
   * the ordinary path — many skills take arguments.
   */
  const acceptSkill = (at = skills.selected): boolean => {
    const skill = skills.shown ? selectedSkill(skills.matches, at) : null
    const el = msg.current
    if (!skill || !el) return false
    el.textContent = commandInvocation(skill, remote?.assistant ?? row?.assistant) + " "
    setText(rawText())
    saveText(rawText())
    setFailure("")
    setSkills({ shown: false, matches: [], selected: 0 })
    caretToEnd()
    return true
  }

  // The highlighted row stays in view as the arrows walk past the menu's edge.
  useEffect(() => {
    const el = skillMenu.current?.children[skills.selected] as HTMLElement | undefined
    el?.scrollIntoView?.({ block: "nearest" })
  }, [skills.selected, skills.shown])

  const caretToEnd = () => {
    const el = msg.current
    const selection = window.getSelection()
    if (!el || !selection) return
    const range = document.createRange()
    range.selectNodeContents(el)
    range.collapse(false)
    selection.removeAllRanges()
    selection.addRange(range)
  }

  /** Text in at the caret through the browser's own edit, so Undo knows about it; the range is the fallback. */
  const insertText = (value: string) => {
    const el = msg.current
    if (!el || !value) return
    const selection = window.getSelection()
    const plain = !!selection && selection.isCollapsed && value.indexOf("\n") < 0
    const before = plain ? (el.textContent ?? "").length : -1
    try {
      if (document.execCommand?.("insertText", false, value) && (!plain || (el.textContent ?? "").length !== before)) return
    } catch {
      /* the range, then */
    }
    if (!selection || !selection.rangeCount) return
    const range = selection.getRangeAt(0)
    if (!el.contains(range.commonAncestorContainer)) return
    range.deleteContents()
    const node = document.createTextNode(value)
    range.insertNode(node)
    range.setStartAfter(node)
    range.collapse(true)
    selection.removeAllRanges()
    selection.addRange(range)
  }

  /**
   * `input/composer.js`'s `appendMsg`: what dictation does with the words.
   *
   * **It stops here.** Done on the voice row never sends — a dictation that
   * heard the wrong thing is then a typo rather than an incident. Only the
   * separate send control (`sendDictation`) delivers words unread, because
   * the person chose that for this message. The join rule is the
   * copied `core/compose-text.js`, so a sentence dictated after a typed one is
   * a sentence and not one long word, and a box holding the `<br>` a browser
   * left behind does not get a leading space.
   */
  const appendMsg = (said: string) => {
    const el = msg.current
    if (!el || !said) return
    // Whitespace only is nothing.
    const had = rawText().trim() ? rawText() : ""
    if (document.activeElement === el) {
      caretToEnd()
      insertText(V.appendGap(had) + said)
    } else {
      el.textContent = V.appendedText(had, said)
    }
    changed()
    // The box scrolls at 140px and a dictated paragraph is longer than that.
    // The end is the part worth seeing: it is what just arrived, and it is
    // where the next word would go.
    el.scrollTop = el.scrollHeight
  }
  const sink = useRef(appendMsg)
  sink.current = appendMsg

  /**
   * A recording ended with the send control: the words go to this Session
   * unread, by the path `submit` uses, with the pictures already in the box;
   * the box's typed text is left as it was. It runs
   * after the transcription, by which time this composer may have unmounted —
   * so it reads only the last render's values and module-level stores, and
   * what cannot be sent is kept rather than dropped: in the box when it is
   * still here, in the Session's saved draft when it is not.
   */
  const sendDictation = (said: string) => {
    const target = voiceTarget.current
    voiceTarget.current = null
    const chime = voiceChime.current
    voiceChime.current = null
    const at = rowRef.current
    const keep = () => {
      chime?.drop()
      toast(nextWord("voiceSendKept"), true)
      if (alive.current) { sink.current(said); return }
      void composerDrafts.read(draftKey).then((draft) => {
        const held = decodeToolDraft(draft.text)
        return composerDrafts.text(draftKey, encodeToolDraft(V.appendedText(held.text.trim() ? held.text : "", said), held.attachment))
      }).catch(() => { /* the toast already said it did not go */ })
    }
    if (!on || (target && !target.current())) return keep()
    // The pictures in the box go with the words, as the send button sends
    // them, and leave the box with them.
    const { pictures, hold } = dictationPictures({ here: alive.current, allowed: allowPictures, busy: Shots.busy(), urls: Shots.urls() })
    if (hold) return keep()
    if (remote) {
      if (pictures.length) Shots.clear()
      void remote.onSend(said, pictures).then(() => chime?.play(), (err) => {
        chime?.drop()
        // Nothing reached the Session, so the pictures go back where they were.
        if (pictures.length && alive.current && !Shots.count()) Shots.restore(pictures)
        toast(L.failureSentence(err, T.sendFailed), true)
      })
      return
    }
    if (!at) return keep()
    const conversation = typeof at.sessionId === "string" ? at.sessionId : undefined
    if (queueSessionInputInBrowser(at, !!assistantQueues)) {
      // Held in this browser until the turn ends: not sent yet, so no chime.
      if (!nextMessages.add(at.id, said, pictures, Date.now(), conversation)) keep()
      else { chime?.drop(); if (pictures.length) Shots.clear() }
      return
    }
    // The card keeps the pictures from here, as it does for the send button.
    if (pictures.length) Shots.clear()
    void deliverUntilSeen(pendingSends.add(at.id, said, pictures, Date.now(), false, conversation)).then((code) => {
      if (code) chime?.drop()
      else chime?.play()
      if (alive.current && writeIsOff(code)) setBlocked({ machine, code })
      if (code && !alive.current) toast(L.failureSentence({ code }, T.sendFailed), true)
      if (!code && alive.current) onSent?.()
    })
  }
  const dictationSender = useRef(sendDictation)
  dictationSender.current = sendDictation
  const interventionDestination = useRef(interventionTarget(row))
  interventionDestination.current = interventionTarget(row)

  // The other thing that writes into the box: a snippet somebody pressed
  // (`session/Snippets.tsx`). Same function dictation uses, through the same
  // `sink`, so the two cannot join their text to what is there by two rules —
  // and like dictation it stops here, because nothing but the send button sends.
  useChannel(COMPOSE_APPEND, (detail: { text?: unknown } | undefined) => {
    const text = detail?.text
    if (typeof text === "string" && text) sink.current(text)
  })

  useEffect(() => {
    if (!draftReady || !suggestedDraft || !sameInterventionTarget(suggestedDraft.target, interventionDestination.current) || !msg.current) return
    sink.current(suggestedDraft.text)
    msg.current.focus({ preventScroll: true })
  }, [suggestedDraft, draftReady])

  useEffect(() => {
    if (!draftReady || !toolDraft || toolDraft.attachment.id === appliedTool.current || toolDraft.attachment.target !== toolIdentity) return
    appliedTool.current = toolDraft.attachment.id
    toolAttachment.current = toolDraft.attachment; setTool(toolDraft.attachment)
    sink.current(toolDraft.text); msg.current?.focus({preventScroll:true})
  }, [draftReady, toolDraft, toolIdentity])

  // The microphone, attached once. `Voice` is a module rather than a hook for
  // the reason the original is one object: there is one recorder on the page,
  // so there is one of these at a time, and a second composer mounting must
  // not open a second stream.
  useEffect(() => {
    const host = voiceRow.current
    if (!host) return
    V.attachVoice({ say: toast, changed: setVoice })
    const job: V.VoiceJob = {
      host,
      composer: form.current,
      sink: (said, polish) => {
        if (!alive.current) return
        sink.current(said)
        setDictated(dictatedFrom(said, polish))
      },
      send: (said) => dictationSender.current(said),
      // The row's Send runs this in its own tap, before the recording stops.
      beforeSend: () => {
        voiceTarget.current = remote ? null : captureMachineFetch()
        voiceChime.current?.drop()
        voiceChime.current = primeChime()
      },
      transcribe: remote?.transcribe,
      pickEngine: !remote,
      source: voiceSource,
      missingWhisper: (failure) => setVoiceInstall({ reason: failure.reason, help: false }),
      changed: setVoice,
      say: toast,
      // **The composer has gone**, which is the original's `els.composer.hidden`:
      // a microphone left open behind a row that is no longer on the page is
      // one with no button left to shut it. Asked of the element rather than
      // of React, because by then React has already let go of it.
      guard: () => !host.isConnected,
    }
    voiceJob.current = job
    V.attachComposerVoice(job)
    return () => { if (voiceJob.current === job) voiceJob.current = null; V.attachComposerVoice(null) }
  }, [remote?.key, remote?.transcribe])

  const submit = async () => {
    // A picture still shrinking is part of this message and has not arrived
    // yet; Return comes through here as well as the button.
    if (inFlight.current || Shots.busy()) return
    if (!remote && row?.assistant === "antigravity" && !protocolOwned && !assistantStateCurrent(row)) return
    const resumeQuery = toolAttachment.current ? null : resumeCommandQuery(rawText(), remote?.assistant ?? row?.assistant, Shots.urls().length)
    if (resumeQuery !== null && (row || remote)) {
      const owner = row ? L.machineFor(row) : null
      Start.openResume({
        assistant: (remote?.assistant ?? row?.assistant)!, cwd: row?.cwd, query: resumeQuery,
        ...(followsRelay() && (remote?.machineID || owner?.id) ? {
          machine: { id: remote?.machineID || owner!.id, name: owner?.label || remote!.machineID },
        } : {}),
      })
      if (msg.current) msg.current.textContent = ""
      toolAttachment.current = null; setTool(null)
      setText("")
      saveText("")
      hideSkills()
      setFailure("")
      return
    }
    // With the menu up, Return and the button choose the highlighted skill.
    if (acceptSkill()) return
    if (toolAttachment.current && (!toolIdentity || toolAttachment.current.target !== toolIdentity)) {
      setFailure(nextWord("toolLibraryStale"))
      return
    }
    const input = toolMessage(rawText().trim(), toolAttachment.current, toolIdentity)
    const pictures = Shots.urls().slice()
    if (pictures.length && !allowPictures) return
    if (antigravitySlashDraft(remote?.assistant ?? row?.assistant, input, protocolOwned)) {
      setFailure(catalogWord((remote?.assistant ?? row?.assistant) === "grok" ? "grok" : "antigravity", "slashDraft"))
      return
    }
    if ((!input && !pictures.length) || (!row && !remote) || !on ||
      (remote && (!remote.canSend || pictures.length && !remote.allowPictures))) return
    const said = input
    promptSuggestion.dismiss()
    // A machine that queues a running conversation's input itself takes the
    // message now, as Claude Code and Codex do; an older one leaves it in
    // this browser until the turn ends.
    if (!remote && row && queueSessionInputInBrowser(row, !!assistantQueues)) {
      if (!nextMessages.add(row.id, said, pictures, Date.now(),typeof row.sessionId==="string"?row.sessionId:undefined)) {
        setFailure(nextWord("sendQueueFull"))
        return
      }
      if (msg.current) msg.current.textContent = ""
      toolAttachment.current = null; setTool(null)
      setText("")
      saveText("")
      setFailure("")
      Shots.clear()
      onSent?.()
      return
    }
    // A quit line is not a message: the original ends the session instead, while
    // its terminal is still known. Exact and per assistant, so a sentence that
    // mentions `/exit` is still an ordinary prompt.
    const quit = !remote && !!row && !pictures.length &&
      (row.assistant === "codex" && said === "/quit" || row.assistant === "claude" && said === "/exit")
    // **The box empties here, before the request exists**, and nothing puts the
    // words or the pictures back: a send that fails at this end may already
    // have been delivered. They move to a card at the end of the transcript
    // instead (`pending.ts`), which says it is sending, that the Mac has it, or
    // that it did not go — and then keeps them, with a way to send them again.
    if (msg.current) msg.current.textContent = ""
    if (document.activeElement === msg.current) caretToEnd()
    toolAttachment.current = null; setTool(null)
    setText("")
    saveText("")
    setFailure("")
    setDictated(null)
    Shots.clear()
    inFlight.current = true
    setSending(true)
    try {
      if (remote) {
        await remote.onSend(said, pictures)
        return
      }
      if (!row) return
      if (quit) {
        await client.close(row.id)
        onDid()
        return
      }
      // A resolved send means the bytes reached the tty, not that the assistant
      // read them. The card says the first; the turn appearing in the
      // transcript, which takes the card's place, is the second — and is
      // enough on its own to free the box when the first never arrives.
      const code = await deliverUntilSeen(pendingSends.add(row.id, said, pictures, Date.now(),false,typeof row.sessionId==="string"?row.sessionId:undefined))
      if (writeIsOff(code)) setBlocked({ machine, code })
      if (!code) {
        if (/^\/[^\s/]+(?:\s|$)/.test(said) && !pictures.length && (row.assistant === "codex" || row.assistant === "claude"))
          publish(MENU_FOLLOW, row.id)
        onSent?.()
        if (nativeTerminalCommand(said,row.assistant,row.backend,pictures.length)) onNativeTerminal?.()
      }
    } catch (err) {
      const code = err instanceof RefusalError ? err.code : "unexpected_error"
      if (writeIsOff(code)) setBlocked({ machine, code })
      // This used to build `webFailWithTag` by hand: the tag was the code and
      // the sentence was always `sendFailed`, so the half of
      // `core/failure-text.js` that chooses words by code was skipped and
      // `write_disabled`, `rate_limited` and `machine_offline` all read as
      // "送不出去". The formatter builds the same line and picks the sentence.
      if (!writeIsOff(code)) setFailure(L.failureSentence(err, T.sendFailed))
    } finally {
      inFlight.current = false
      setSending(false)
    }
  }

  const providerReason = assistantReadiness && assistantReadiness !== "ready" ? assistantReadiness
    : assistantUnavailable(remote?.assistantFacts ?? assistantFacts, "send")
  const providerWords = protocolOwned || providerReason === "loading" ? "" : providerReason ? catalogWord("antigravity", providerReason).replace("{assistant}", assistantLabel(remote?.assistant ?? row?.assistant))
    : catalogWord((remote?.assistant ?? row?.assistant) === "grok" ? "grok" : "antigravity", "sendUnavailable")
  const why: ReactNode = failure || (!providerOn ? providerWords : "") || (!remote && blockedCode
    ? L.failureSentence({ code: blockedCode }, blockedCode === "write_disabled" ? nextWord("sessionWriteDisabled") : T.sendFailed)
    : "") || (remoteControl ? nextWord("claudeRemoteReadOnly") : "")
  const pinned = sending && sendWidth.current.px ? { minWidth: `${sendWidth.current.px}px` } : undefined

  return (
    <>
    <form
      ref={form}
      className="composer"
      id="composer"
      data-write={write ? "on" : "off"}
      data-sending={sending ? "on" : "off"}
      data-closing="off"
      onSubmit={(e) => {
        e.preventDefault()
        void submit()
      }}
    >
      {tool && <div className="tl-attachment" aria-label={nextWord("toolLibraryAttachment")}><div><span><b>{tool.title}</b><small>{nextWord("toolLibraryPrepared")}</small><small>{tool.revision || nextWord("toolLibraryResolveRevision")}</small></span><button type="button" aria-label={nextWord("toolLibraryRemoveAttachment")} onClick={() => {toolAttachment.current=null;setTool(null);saveText(rawText())}}>×</button></div><details><summary>{nextWord("toolLibraryReadPrompt")}</summary><pre>{tool.prompt}</pre></details>{tool.target !== toolIdentity && <p role="alert">{nextWord("toolLibraryStale")}</p>}</div>}
      {remoteControl && row && <RemotePermissions row={row} write={!!write} />}
      {!remote && <Waiting row={row} assistantFacts={assistantFacts} write={write} onScreen={row && nativeTerminalAvailable(row.assistant,row.backend) ? onNativeTerminal ?? onScreen : onScreen} />}
      <div
        className="shots"
        id="shots"
        onClick={(ev) => {
          const target = ev.target as Element
          const drop = target.closest?.("[data-shot]")
          if (drop) {
            Shots.remove(drop.getAttribute("data-shot") ?? "")
            return
          }
          const preview = target.closest?.("[data-preview-shot]")
          if (preview) setEditingShot(Shots.shot(preview.getAttribute("data-preview-shot") ?? ""))
        }}
        dangerouslySetInnerHTML={{ __html: shotsHTML() }}
      ></div>
      {/* Empty here and built in `voice-bridge.ts`, as the original builds it
          in `voice.js`: React renders no children into this row, so it never
          diffs away the meter, the count or the two ways out. `opening` is the
          browser's own permission sheet, which is on top of the page and says
          more than this row could, so the row stays hidden for it. */}
      {dictated && <div className="voice-polish" data-status={dictated.status === "applied" ? "applied" : "fallback"} role="status">
        <span className="voice-polish-tag">{polishWord(dictated)}</span>
        {dictated.raw && <button type="button" onClick={() => {
          // Read and written the way appendMsg writes dictation in: as
          // innerText, so the line breaks of a multi-line draft survive.
          const el = msg.current
          const next = el ? swapDictation(rawText(), dictated) : null
          if (!el || !next) { setDictated(null); return }
          el.textContent = next.text
          changed()
          setDictated(next.dictated)
        }}>{dictated.showing === "polished" ? catalogWord("voicePolish", "showRaw") : catalogWord("voicePolish", "showPolished")}</button>}
        <button type="button" className="voice-polish-dismiss" aria-label={catalogWord("voicePolish", "dismiss")} onClick={() => setDictated(null)}>×</button>
      </div>}
      <div className="voice" id="voice" role="status" hidden={voice === "off" || voice === "opening"} ref={voiceRow}></div>
      {terminalShortcut &&
        <div className="native-terminal-shortcut">
          <button type="button" onClick={onNativeTerminal}>{catalogWord("nativeTerminal", "open")}</button>
        </div>}
      <small hidden={!skills.shown}>{catalogWord("slashCommands", "availability")}</small>
      <div
        ref={skillMenu}
        className="skill-menu"
        data-motion-id="AN-009"
        id="skill-menu"
        role="listbox"
        aria-label={catalogWord("slashCommands", "label")}
        hidden={!skills.shown}
        inert={!skills.shown}
      >
        {skillPicture.current.matches.map((skill, i) => (
            <button
              key={commandInvocation(skill, remote?.assistant ?? row?.assistant)}
              type="button"
              className="skill-option"
              role="option"
              aria-selected={i === skillPicture.current.selected ? "true" : "false"}
              // Keep the soft keyboard open: the click still arrives, only the focus stays.
              onMouseDown={(e) => e.preventDefault()}
              onClick={() => acceptSkill(i)}
            >
              <span className="command">{commandInvocation(skill, remote?.assistant ?? row?.assistant)}</span>
              <span className="description">{commandDescription(skill, currentCatalogTag()) || ""}</span>
            </button>
          ))}
      </div>
      <ComposerBox>
        <button
          className="attach"
          id="attach"
          type="button"
          aria-label={T.webAttach}
          title={T.webAttach}
          disabled={!on || sending || !allowPictures}
          onMouseDown={(e) => e.preventDefault()}
          onClick={() => pick.current?.click()}
        >
          +
        </button>
        {/* Two icons and never a label — the words are the `aria-label`, which
            is swapped for "stop" while it records so that a screen reader is
            told what the second press will do: stop and put the words in the
            box. Sending without reading lives on the row's Send.

            **Except while it is recording, it goes dead for the two waits.**
            The microphone takes the same permission as the attachment beside
            it, and during a transcription it is not the control that does
            anything — the row above carries the Cancel for exactly that
            stretch. But a session that closes under an open microphone must
            not disable the only control that can shut it: the light would stay
            on with nothing left on screen to press. */}
        <button
          className="mic"
          id="mic"
          type="button"
          aria-label={voiceLive ? T.webVoiceStop : T.webVoiceStart}
          title={voiceLive ? T.webVoiceStop : T.webVoiceStart}
          aria-pressed={voiceLive ? "true" : "false"}
          disabled={voiceLive ? false : !on || sending || voiceBusy}
          onClick={() => {
            const job = voiceJob.current
            if (!job) return
            // While it records this is Stop: the words go into the box for
            // reading first. The row's Send delivers them unread.
            V.press(job)
          }}
          // Pressing it must not take the focus off the box somebody is typing
          // in; the click still lands.
          onMouseDown={(e) => e.preventDefault()}
        >
          <svg className="ico ico-mic" viewBox="0 0 24 24" aria-hidden="true" focusable="false">
            <rect x="9" y="3" width="6" height="11" rx="3" fill="currentColor"></rect>
            <path
              d="M5.75 11.75v0.5a6.25 6.25 0 0 0 12.5 0v-0.5M12 18.5V21"
              fill="none"
              stroke="currentColor"
              strokeWidth="1.8"
              strokeLinecap="round"
            ></path>
          </svg>
          {/* `ico-stop` is the class `composer.css` shows while recording. */}
          <svg className="ico ico-stop" viewBox="0 0 24 24" aria-hidden="true" focusable="false">
            <rect x="7" y="7" width="10" height="10" rx="2.5" fill="currentColor"></rect>
          </svg>
        </button>
        {/* Uncontrolled: React renders no children here, so it never rewrites
            what is being typed. Only the attributes follow state, and React
            writes an attribute only when it changes — the same reason the
            original compares before it writes (`setAttr`). */}
        <div
          ref={msg}
          className={composerBoxClass(text, composing.current)}
          id="msg"
          aria-keyshortcuts={shortcutAria("compose")}
          role="textbox"
          aria-multiline="true"
          autoCapitalize="none"
          spellCheck={false}
          enterKeyHint={keyboard ? "send" : "enter"}
          data-placeholder={ghost?.text ?? placeholder}
          data-prompt-suggestion={ghost?.id ?? undefined}
          aria-autocomplete="inline"
          aria-description={ghost ? catalogWord("promptSuggestion", "acceptHint") + " " + ghost.text : undefined}
          aria-label={placeholder}
          contentEditable={on ? (PLAINTEXT_ONLY ? "plaintext-only" : "true") : "false"}
          suppressContentEditableWarning
          onInput={(e) => ime.onInput(e.nativeEvent as InputEvent)}
          onCompositionStart={ime.onCompositionStart} onCompositionEnd={ime.onCompositionEnd} onBlur={ime.onBlur}
          onPaste={(e) => {
            const pasted = e.clipboardData?.getData("text/plain") || ""
            // A picture goes to the document's handler; anything else with
            // words in it stays here.
            if (carriesPicture(e.clipboardData) || !pasted) return
            e.preventDefault()
            insertText(pasted)
            changed()
          }}
          onKeyUp={e => { if (e.key === " ") modifiedSpace.current = false }}
          onKeyDown={(e) => {
            modifiedSpace.current = e.key === " " && (e.shiftKey || e.altKey || e.ctrlKey || e.metaKey)
            // Not while an input method is mid-word: Return there accepts the candidate.
            if (composing.current || e.nativeEvent.isComposing || e.keyCode === 229) return
            // The menu's keys, before anything else sees them (`SkillPicker`).
            if (e.key === "ArrowDown" && moveSkill(1)) return e.preventDefault()
            if (e.key === "ArrowUp" && moveSkill(-1)) return e.preventDefault()
            if (e.key === "Tab" && !e.shiftKey && !e.altKey && !e.ctrlKey && !e.metaKey && acceptSkill()) return e.preventDefault()
            if (!e.shiftKey && !e.altKey && !e.ctrlKey && !e.metaKey &&
              (e.key === "Tab" || e.key === " ") && acceptPromptSuggestion()) return e.preventDefault()
            if (e.key === "Escape" && ghost) {
              e.preventDefault(); promptSuggestion.dismiss(); return
            }
            if (e.key === "Escape" && skills.shown) {
              e.preventDefault()
              hideSkills()
              return
            }
            if (e.key !== "Enter" || e.shiftKey) return
            if (resumeCommandQuery(rawText(), remote?.assistant ?? row?.assistant, Shots.urls().length) !== null) {
              e.preventDefault()
              void submit()
              return
            }
            // Return chooses on every keyboard, a touch screen's included.
            if (acceptSkill()) return e.preventDefault()
            // On a touch screen Return is a new line and the button is how you send.
            if (!L.keyboard()) return
            e.preventDefault()
            void submit()
          }}
        ></div>
        <button
          ref={send}
          className="send"
          id="send"
          type="submit"
          disabled={!on || sending || shotsBusy || voiceBusy || (!text.trim() && !Shots.count())}
          title={keyboard ? T.webSendTip : ""}
          style={pinned}
          onMouseDown={(e) => e.preventDefault()}
        >
          {sending ? T.webSending : T.webSend}
        </button>
      </ComposerBox>
      <input
        ref={pick}
        id="pick"
        type="file"
        accept="image/*"
        multiple
        hidden
        tabIndex={-1}
        onChange={(e) => {
          if (allowPictures) Shots.add(e.currentTarget.files, (words, bad) => toast(words, bad))
          // Cleared so that picking the same file twice in a row still counts as a change.
          e.currentTarget.value = ""
        }}
      />
      <div className="why" id="why" role="status" aria-live="polite">
        {why}
        {blockedCode === "unknown_sender" && canOpenMachinePairing() && (
          <button type="button" onClick={() => openMachinePairing(machine)}>{nextWord("sessionPairToSend")}</button>
        )}
        {blockedCode && blockedCode !== "unknown_sender" && (
          <button type="button" onClick={() => { setBlocked(null); setFailure("") }}>{nextWord("sessionTrySendingAgain")}</button>
        )}
      </div>
      {editingShot ? (
        <ImageMarkup
          shot={editingShot}
          onCancel={() => setEditingShot(null)}
          onSave={(canvas) => Shots.replace(String(editingShot.id), canvas, (words, bad) => toast(words, bad))}
        />
      ) : null}
    </form>
    <dialog data-modal-dismiss="true"
      ref={voiceInstallDialog}
      className="voice-install-dialog"
      aria-labelledby="voice-install-title"
      aria-describedby="voice-install-description"
      onCancel={(event) => { event.preventDefault(); setVoiceInstall(null) }}
      onClose={() => setVoiceInstall(null)}
    >
      {voiceInstall && (
        <>
          <h2 id="voice-install-title">{nextWord("voiceInstallPromptTitle")}</h2>
          <p id="voice-install-description">
            {voiceInstall.help
              ? nextWord("voiceInstallPromptRemoteHelp")
              : nextWord(voiceInstall.reason === "no_model"
                ? "voiceInstallPromptNoModel"
                : "voiceInstallPromptNoBinary")}
          </p>
          <div className="voice-install-actions">
            {voiceInstall.help ? (
              <button type="button" className="chip" onClick={() => setVoiceInstall(null)}>
                {nextWord("voiceInstallPromptDone")}
              </button>
            ) : (
              <>
                <button type="button" className="chip" onClick={() => setVoiceInstall(null)}>
                  {nextWord("voiceInstallPromptLater")}
                </button>
                <button type="button" className="chip primary" onClick={() => {
                  if (followsRelay()) {
                    setVoiceInstall({ ...voiceInstall, help: true })
                    return
                  }
                  window.open("/#page=settings", "_blank", "noopener")
                  setVoiceInstall(null)
                }}>
                  {nextWord("voiceInstallPromptSetUp")}
                </button>
              </>
            )}
          </div>
        </>
      )}
    </dialog>
    </>
  )
}

/**
 * `input/edges.js` `keyboardBar`: while the box has the focus, nothing else on
 * the page is in the tab order, so the `^ v` arrows iOS draws over the keyboard
 * cannot jump the writer out of their message. Every tab stop gets
 * `tabindex="-1"` on focus and its own value back on blur. The original repeats
 * the pass after each render; here that is a watch on the document's children
 * for as long as the focus stays, since other components render on their own.
 */
function useKeyboardBar(msg: RefObject<HTMLDivElement | null>, composing: RefObject<boolean>) {
  useEffect(() => {
    const box = msg.current
    if (!box) return
    let moved: [Element, string | null][] | null = null
    let watch: MutationObserver | null = null
    const offstage = () => {
      moved = moved ? moved.filter(([el]) => document.contains(el)) : []
      for (const el of document.querySelectorAll("a[href], button, input, select, textarea, [tabindex]")) {
        if (el === box || el.getAttribute("tabindex") === "-1") continue
        moved.push([el, el.getAttribute("tabindex")])
        el.setAttribute("tabindex", "-1")
      }
    }
    const onstage = () => {
      watch?.disconnect()
      watch = null
      for (const [el, was] of moved ?? []) {
        if (was === null) el.removeAttribute("tabindex")
        else el.setAttribute("tabindex", was)
      }
      moved = null
    }
    const focus = () => {
      offstage()
      watch ??= new MutationObserver((records) => {
        if (document.activeElement === box && shouldRefreshKeyboardBar(box, records, composing.current)) offstage()
      })
      watch.observe(document.body, { childList: true, subtree: true })
    }
    box.addEventListener("focus", focus)
    box.addEventListener("blur", onstage)
    return () => {
      box.removeEventListener("focus", focus)
      box.removeEventListener("blur", onstage)
      onstage()
    }
  }, [msg, composing])
}

/** Whether this browser takes `contenteditable="plaintext-only"`. The property throws where it does not. */
const PLAINTEXT_ONLY = (() => {
  const probe = document.createElement("div")
  try {
    probe.contentEditable = "plaintext-only"
  } catch {
    return false
  }
  return probe.contentEditable === "plaintext-only"
})()
