/*
 * Browser address/focus helpers and the shell's single global keydown handler
 * extracted from App.tsx. Contains only a synchronous keydown listener effect.
 */
import { useEffect, useRef } from "react"
import { sessionAddressChanged } from "./overlays/events.js"
import { ActionConfirm, Info, RoleDetail, closeKeys, shown, toggleKeys } from "./overlays/index.js"
import { openNewWorkItem } from "./pages/work/new-item.js"
import { toggleOrder } from "./session/Transcript.js"
import { macKeyboard, matchShortcut, type Shortcut } from "./shortcuts.js"
import { detailHistoryAction, type Page } from "./shell-navigation.ts"

/** `writeHash` (`main.js`): with `replaceState`, because a page is where you are. */
export function writeHash(hash: string): void {
  try {
    history.replaceState(history.state, "", hash)
  } catch {
    location.hash = hash
  }
  sessionAddressChanged()
}

/** The address of the list: the page's own, with no fragment. */
export function listAddress(): string {
  return location.pathname + location.search
}

/** Back to the list's address, in place: no Back step is added. */
export function leaveAddress(state: unknown): void {
  try {
    history.replaceState(state, "", listAddress())
  } catch {
    try {
      location.hash = ""
    } catch {
      /* nothing more to do */
    }
  }
  sessionAddressChanged()
}

/** Phone detail sits one history step above the list so Back returns to the list. */
export function stepIntoDetail(
  id: string,
  address: string,
  arrived: boolean,
  established: { current: boolean },
): void {
  const detail = { view: "detail", id }
  try {
    const wasDetail = (history.state as { view?: unknown } | null)?.view === "detail"
    const action = detailHistoryAction(wasDetail, established.current, arrived)
    if (action === "replace_detail") {
      history.replaceState(detail, "", address)
    } else if (action === "replace_list_then_push") {
      history.replaceState({ view: "list" }, "", listAddress())
      history.pushState(detail, "", address)
    } else {
      history.pushState(detail, "", address)
    }
    established.current = true
  } catch {
    /* the address stays as it was */
  }
  sessionAddressChanged()
}

export const isPhoneViewport = () => window.matchMedia("(max-width: 899px)").matches
export const prefersReducedMotion = !!window.matchMedia?.("(prefers-reduced-motion: reduce)").matches

export function releaseKeyboardFocus(): void {
  const el = document.activeElement as HTMLElement | null
  if (el && el !== document.body && typeof el.blur === "function") el.blur()
}

export function isTypingElement(el: Element | null): el is HTMLElement {
  return !!el && (el.tagName === "INPUT" || el.tagName === "TEXTAREA" || (el as HTMLElement).isContentEditable)
}

export function isInteractiveElement(el: Element | null): boolean {
  return !!el?.closest("button, a[href], input, textarea, select, summary, [contenteditable=true], [role=button], [role=radio], [role=tab], [role=switch]")
}

export function sessionRowNode(id: string): HTMLElement | null {
  for (const node of document.querySelectorAll<HTMLElement>('#rows li.row[role="option"]')) {
    if (node.dataset.id === id) return node
  }
  return null
}

export interface ShellKeyboardDeps {
  assistantsOpenedRef: { current: boolean }
  pluginsOpenedRef: { current: boolean }
  menuRef: { current: boolean }
  pageRef: { current: Page }
  openRef: { current: string | null }
  selectedRef: { current: string | null }
  viewRef: { current: "list" | "detail" }
  paneRef: { current: boolean }
  filterRef: { current: string }
  hasCloudSessions: boolean
  hasFleetList: boolean
  offered: (id: string) => boolean
  go: (to: Page, options?: { hash?: boolean }) => boolean
  openMenu: () => void
  closeMenu: () => void
  setView: (to: "list" | "detail") => void
  setPane: (on: boolean) => void
  setFilter: (q: string) => void
  move: (delta: number) => void
  select: (id: string) => void
  openSession: (id: string) => void
  closeDetail: () => void
}

function handleGlobalShortcut(shortcut: Shortcut, deps: ShellKeyboardDeps): void {
  if (shortcut === "help") { deps.closeMenu(); toggleKeys(); return }
  if (shortcut === "sidebar") { if (deps.menuRef.current) deps.closeMenu(); else deps.openMenu(); return }
  if (shortcut === "board") { if (deps.offered("work")) { deps.go("work"); deps.closeMenu() }; return }
  if (shortcut === "task") { if (deps.offered("work")) { deps.closeMenu(); openNewWorkItem() }; return }
  if (shortcut === "compose" || shortcut === "attention") {
    if (deps.pageRef.current !== "sessions" || !deps.openRef.current) return
    deps.setPane(true)
    if (isPhoneViewport()) deps.setView("detail")
    requestAnimationFrame(() => {
      if (shortcut === "compose") document.getElementById("msg")?.focus()
      else document.querySelector<HTMLButtonElement>(".human-interventions-head")?.click()
    })
    return
  }
  if (deps.pageRef.current !== "sessions" && !deps.go("sessions")) return
  deps.closeMenu()
  if (isPhoneViewport()) deps.setView("list")
  requestAnimationFrame(() => {
    if (shortcut === "sessions") {
      const list = document.getElementById("rows")
      if (!deps.hasFleetList && !deps.hasCloudSessions && list?.getClientRects().length) {
        list.focus()
        if (!deps.selectedRef.current) deps.move(1)
        else deps.select(deps.selectedRef.current)
      } else {
        document.getElementById("filter")?.focus()
      }
      return
    }
    const button = document.getElementById(shortcut === "start" ? "start-go" : "voice-go") as HTMLButtonElement | null
    if (button && !button.disabled && button.getClientRects().length) button.click()
  })
}

function handleEscapeKey(
  ev: KeyboardEvent,
  deps: ShellKeyboardDeps,
  rowsEl: HTMLElement | null,
  filterEl: HTMLInputElement | null,
): void {
  if (RoleDetail.isOpen()) { ev.preventDefault(); RoleDetail.close(); return }
  if (Info.isOpen()) { ev.preventDefault(); Info.close(); return }
  if (deps.menuRef.current) { ev.preventDefault(); deps.closeMenu(); return }
  if (shown("keys")) { ev.preventDefault(); closeKeys(); return }
  if (deps.pageRef.current !== "sessions") {
    if (document.querySelector('dialog[open], [role="dialog"][aria-modal="true"]')) return
    deps.go("sessions")
    return
  }
  const active = document.activeElement
  if (filterEl && active === filterEl) {
    ev.preventDefault()
    if (deps.filterRef.current) { filterEl.value = ""; deps.setFilter("") }
    else { filterEl.blur(); rowsEl?.focus() }
    return
  }
  if (isTypingElement(active)) { ev.preventDefault(); active.blur(); return }
  if (deps.openRef.current) deps.closeDetail()
}

function handleListKey(ev: KeyboardEvent, deps: ShellKeyboardDeps): void {
  switch (ev.key) {
    case "ArrowDown":
    case "j":
      ev.preventDefault()
      deps.move(1)
      break
    case "ArrowUp":
    case "k":
      ev.preventDefault()
      deps.move(-1)
      break
    case "Enter":
      if (!deps.hasFleetList && deps.selectedRef.current) {
        ev.preventDefault()
        deps.openSession(deps.selectedRef.current)
      }
      break
    case "g": {
      ev.preventDefault()
      const tx = document.getElementById("tx-scroll")
      if (tx) tx.scrollTop = 0
      break
    }
    case "G": {
      ev.preventDefault()
      const tx = document.getElementById("tx-scroll")
      if (tx) tx.scrollTop = tx.scrollHeight
      break
    }
    case "r":
      ev.preventDefault()
      toggleOrder()
      break
    default:
      break
  }
}

function dispatchShellKey(ev: KeyboardEvent, deps: ShellKeyboardDeps): void {
  if (deps.assistantsOpenedRef.current || deps.pluginsOpenedRef.current) return
  if (ev.defaultPrevented || ev.isComposing || ev.keyCode === 229) return
  if (document.querySelector("#session-state-filter[open]")) return
  const key = ev.key
  const meta = ev.metaKey || ev.ctrlKey
  const rowsEl = document.getElementById("rows")
  const filterEl = document.getElementById("filter") as HTMLInputElement | null

  if (ActionConfirm.isOpen()) {
    if (key === "Escape") { ev.preventDefault(); ActionConfirm.close(true) }
    return
  }

  const shortcut = matchShortcut(
    ev,
    macKeyboard(),
    isTypingElement(document.activeElement),
    !!document.activeElement?.closest('select, summary, [role="combobox"], [role="menu"], [role="menuitem"], [role="tree"], [role="grid"], [role="slider"], [role="spinbutton"]'),
  )
  const modal = [...document.querySelectorAll<HTMLElement>('dialog[open], [role="dialog"][aria-modal="true"], [role="alertdialog"][aria-modal="true"]')]
    .some((node) => !node.closest("#keys") && node.getClientRects().length > 0)
  if (shown("keys")) {
    if (shortcut === "help" || key === "Escape") {
      ev.preventDefault()
      if (!ev.repeat) closeKeys()
    }
    return
  }
  if (shortcut && !modal) {
    ev.preventDefault()
    if (!ev.repeat) handleGlobalShortcut(shortcut, deps)
    return
  }
  if (modal && key !== "Escape" && !(meta && key.toLowerCase() === "i" && (Info.isOpen() || RoleDetail.isOpen()))) return

  if (deps.hasCloudSessions && deps.pageRef.current === "sessions") {
    if (key === "Escape" && deps.menuRef.current) { ev.preventDefault(); deps.closeMenu() }
    return
  }
  if (meta && (key === "j" || key === "J")) {
    ev.preventDefault()
    if (isPhoneViewport()) deps.setView(deps.viewRef.current === "detail" ? "list" : "detail")
    else deps.setPane(!deps.paneRef.current)
    return
  }
  if (meta && (key === "i" || key === "I")) {
    ev.preventDefault()
    if (RoleDetail.isOpen()) { RoleDetail.close(); return }
    if (Info.isOpen()) { Info.close(); return }
    if (!deps.menuRef.current && !shown("keys")) Info.open()
    return
  }
  if (key === "Escape") { handleEscapeKey(ev, deps, rowsEl, filterEl); return }
  if (key === "/" && !isTypingElement(document.activeElement) && deps.pageRef.current === "sessions" && !meta && !ev.altKey) {
    ev.preventDefault()
    requestAnimationFrame(() => { filterEl?.focus(); filterEl?.select() })
    return
  }
  if (isTypingElement(document.activeElement) || isInteractiveElement(document.activeElement)) return
  if (meta || ev.altKey) return
  if (deps.menuRef.current || deps.pageRef.current !== "sessions" || shown("info") || shown("role-detail")) return
  handleListKey(ev, deps)
}

export function useShellKeyboard(deps: ShellKeyboardDeps): void {
  const ref = useRef(deps)
  ref.current = deps
  useEffect(() => {
    const listener = (ev: KeyboardEvent) => dispatchShellKey(ev, ref.current)
    document.addEventListener("keydown", listener)
    return () => document.removeEventListener("keydown", listener)
  }, [])
}
