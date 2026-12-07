// What the settings page needs from the copied modules, typed.
//
// `input/settings.js` is not copied: it binds listeners to elements it looks up
// at load, and here the elements are React's. Its rules are ported beside the
// page (pages/settings.tsx) and everything it reads or writes in the copied
// state goes through this file, so the one object both halves share has one
// way in. Root re-exports this from bridge.ts; until then the page imports it
// directly.
import { S, storeBool } from "../../legacy/js/core/state.js"
import { Diagnostics } from "../../legacy/js/core/layout-diagnostics.js"

type SettingsState = { assistantIcons: boolean; newestFirst: boolean; version: string }
const state = S as unknown as SettingsState

/** `S.assistantIcons`: this browser's own preference, read at load from storage. */
export const settingsAssistantIcons = (): boolean => !!state.assistantIcons

/** The Settings row's press: flip it and keep it for this browser (`clawdline.assistant-icons`). */
export function setSettingsAssistantIcons(on: boolean): void {
  state.assistantIcons = on
  storeBool("clawdline.assistant-icons", on)
}

/** `S.newestFirst`: which end the transcript reads from. Not stored, as there. */
export const settingsNewestFirst = (): boolean => !!state.newestFirst

/** `toggleOrder`'s state half (`input/keys.js`). */
export function setSettingsNewestFirst(on: boolean): void {
  state.newestFirst = on
}

/*
 * Who is told when `S.assistantIcons` or `S.newestFirst` changes.
 *
 * The original's presses redraw the transcript themselves (`renderTranscript()`
 * right after the write). Here the transcript is React's and the press belongs
 * to another page, so the two values are watched where they are kept instead:
 * the first subscription turns both into accessors over the same value, and
 * every write — the setters above, `toggleOrder`, any copied module — tells
 * whoever listens. Writing the value it already has tells nobody.
 */
const settingsListeners = new Set<() => void>()
let settingsWatched = false

function watchSettings(): void {
  if (settingsWatched) return
  settingsWatched = true
  for (const name of ["assistantIcons", "newestFirst"] as const) {
    let value = state[name]
    Object.defineProperty(state, name, {
      configurable: true,
      enumerable: true,
      get: () => value,
      set: (next: boolean) => {
        if (next === value) return
        value = next
        settingsListeners.forEach((listener) => listener())
      },
    })
  }
}

/** Subscribe to both values, in the shape `useSyncExternalStore` takes; answers the unsubscribe. */
export function subscribeSettings(listener: () => void): () => void {
  watchSettings()
  settingsListeners.add(listener)
  return () => {
    settingsListeners.delete(listener)
  }
}

/** `S.version`, the Mac's version as `/v1/health` carries it; empty when it does not. */
export const settingsMacVersion = (): string => String(state.version || "")

/**
 * `settingsBuildVersion` (`input/settings.js`): the Mac version is friendlier; the
 * immutable Cloud build keeps the line real before its first snapshot arrives.
 */
export function settingsBuildVersion(macVersion: string, cloud?: { build?: string } | null): string {
  return String(macVersion || (cloud && cloud.build) || "")
}

/**
 * `Diagnostics.reveal` (`core/layout-diagnostics.js`): the recorder's panel,
 * behind five presses on the version line.
 */
export const revealSettingsDiagnostics = (): void => {
  ;(Diagnostics as { reveal: () => void }).reveal()
  const panel = document.getElementById("layout-debug")
  if (!panel || panel.dataset.machineCopyAdapted) return
  panel.dataset.machineCopyAdapted = "true"
  const adapt = () => {
    const button = [...panel.querySelectorAll("button")].find((node) => /^Send to Mac$/.test(node.textContent ?? ""))
    if (button) button.textContent = "Send to machine"
    const said = panel.querySelector(".layout-debug-said")
    if (!said?.textContent) return
    const value = said.textContent
    const wording = value
      .replace(/Sending to the Mac over Cloud/g, "Sending to the machine over Cloud")
      .replace(/the Mac answered without a path/g, "the machine answered without a path")
      .replace(/Sending to this Mac/g, "Sending to this machine")
      .replace(/Could not reach this Mac/g, "Could not reach this machine")
    if (wording !== value) said.textContent = wording
  }
  adapt()
  new MutationObserver(adapt).observe(panel, { childList: true, characterData: true, subtree: true })
}
