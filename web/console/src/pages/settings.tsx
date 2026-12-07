import { useLocalOwner } from "../machine/use-local-owner.js"
import { QuotaSetting } from "../provider-quota/QuotaSetting.js"
import { DisplayPrefsBlock } from "./settings/DisplayPrefsBlock.js"
import { SurveySettingsLink } from "../onboarding/Survey.js"
import { catalogWord } from "../catalog.js"
import { useEffect, useLayoutEffect, useRef, useState, useSyncExternalStore } from "react"
import type { PageModule } from "./types.js"
import * as L from "../session/fleet-bridge.js"
import {
  revealSettingsDiagnostics,
  setSettingsAssistantIcons,
  setSettingsNewestFirst,
  settingsAssistantIcons,
  settingsBuildVersion,
  settingsMacVersion,
  settingsNewestFirst,
} from "./settings/settings-model.js"
import { pushShape, sendPushTest, startPush, subscribePush, togglePush } from "../push/push.js"
import { legacyState } from "../overlays/overlay-bridge.js"
import { apiClient } from "../api-client.js"
import { SettingsWindow } from "./settings/window/SettingsWindow.js"
import { addressedSection, sectionScope, type SettingsSection } from "./settings/navigation.js"
import { SettingsAreas, SettingsNav, areaTitle, navWord } from "./settings/SettingsAreas.js"
import "./settings/window/window.css"
import "./settings/page.css"
import { asksForUpdatePanel } from "../machine/update-model.js"
import { nextWord } from "../next-strings.js"
import { BrowserLanguageControl } from "../ui-language/BrowserLanguageControl.js"
import { Switch } from "./settings/Switch.js"
import {
  DEFAULT_FONT_SCALE,
  FONT_SCALE_STEPS,
  applyFontScale,
  readFontScale,
  rememberFontScale,
  stepFontScale,
} from "../font-scale.js"
import { ControlIcon } from "../ui/ControlIcon.js"

/**
 * The settings page, `section#settings` in `index.html` and `input/settings.js`.
 *
 * Same elements, ids, classes and words as there, so `sheets.css` and
 * `pages.css` style it as they style the original. What each block shows is
 * what the original shows against this daemon, which differs from the Swift
 * app's in what it owns:
 *
 * - **Notifications**: `Settings.drawNotify` and `Settings.test`, drawn from
 *   the state `push/push.ts` worked out. Four states and only one of them is
 *   "on", so the block says which; the test button appears only where there is
 *   something subscribed for it to reach.
 * - **Assistant icons** and **Transcript** are this browser's own, as there.
 * - **Project Board**: `BoardBlock` (settings/BoardBlock.tsx) is
 *   `BoardControls`: drawn from the last board answer that says whether the
 *   board is on, and its toggle sends `set_enabled`.
 * - **Capacity**: `CapacityBlock` (settings/CapacityBlock.tsx), this app's own
 *   block and not the original's: the register's rows and the dead letters from
 *   `/v1/capacity`. Every capacity push names it, so it reads through Clawdline
 *   Cloud as well.
 * - **Version**: the Mac's version from `/v1/health`, which this daemon's does
 *   not carry, so the line is empty and hidden by `.foot span:empty`.
 *
 * The machine controls are embedded only for a browser served by the local
 * daemon. Cloud transports expose their narrower settings through dedicated
 * routes, so a hosted browser never mounts the local settings window.
 */

/** `Pages.go` through the drawer's own row, so a move from here is the move the drawer makes. */
function goToPage(name: string): void {
  const row = document.querySelector<HTMLButtonElement>(`#sidebar [data-page-to="${name}"]`)
  if (row && !row.disabled) row.click()
}

/** `Settings.drawNotify`'s sentence: one per state, and "" for a state with none. */
function notifySay(T: Record<string, string>, state: string): string {
  switch (state) {
    case "homescreen":
      return T.webNotifyHomeScreen
    case "unsupported":
      return T.webNotifyUnsupported
    case "blocked":
      return T.webNotifyBlocked
    case "on":
      return T.webNotifyOn
    case "off":
      return T.webNotifySheetOff
    default:
      return ""
  }
}

function SettingsPage({ shown }: { shown: boolean }) {
  const T = L.strings
  const cloud = apiClient.isCloud()
  const owner = useLocalOwner() === true
  // The area on screen. On a phone the page first lists the areas (`listing`)
  // and opens one when it is picked; an address that names an area opens it.
  const [section, setSection] = useState<SettingsSection>(() => addressedSection(location.hash, asksForUpdatePanel) ?? "appearance")
  const [listing, setListing] = useState(() => addressedSection(location.hash, asksForUpdatePanel) === null)
  const open = (next: SettingsSection) => {
    setSection(next)
    setListing(false)
  }
  // On a phone the list and the area replace each other, so the keyboard moves
  // with them instead of staying on a control that just disappeared.
  const pick = (next: SettingsSection) => {
    open(next)
    requestAnimationFrame(() => {
      const back = document.querySelector<HTMLElement>("#settings .settings-back")
      if (back && back.offsetParent !== null) back.focus({ preventScroll: true })
    })
  }
  const backToList = () => {
    setListing(true)
    requestAnimationFrame(() => document.getElementById(`settings-nav-${section}`)?.focus({ preventScroll: true }))
  }
  // `enter` has not run until the page has been shown once; before that the
  // blocks it draws are as the markup has them.
  const [entered, setEntered] = useState(false)
  const [icons, setIcons] = useState(settingsAssistantIcons)
  const [newest, setNewest] = useState(settingsNewestFirst)
  const [fontScale, setFontScale] = useState(readFontScale)
  const [version, setVersion] = useState("")
  const closeRef = useRef<HTMLButtonElement>(null)
  // `Push.redraw()` from `Settings.enter`: the notifications block is drawn
  // from the one state the module worked out, wherever it changed.
  const push = useSyncExternalStore(subscribePush, pushShape)
  const presses = useRef(0)
  const idle = useRef<ReturnType<typeof setTimeout> | null>(null)

  // `Settings.enter`, on every arrival however it happened.
  useEffect(() => {
    if (!shown) return
    setEntered(true)
    // `Push.start()` is the page's, not boot's, for the same reason the
    // original's is: registering a worker is a thing this browser is asked to
    // do, and nothing should ask before a reader has opened the place where
    // the answer is shown. The footer calls it too, and the second call is a
    // no-op.
    startPush()
    setIcons(settingsAssistantIcons())
    setNewest(settingsNewestFirst())
    const v = settingsBuildVersion(
      settingsMacVersion(),
      (window as { __clawdlineCloud?: { build?: string } }).__clawdlineCloud,
    )
    setVersion(v ? L.fillString(T.webSettingsVersion, { v }) : "")
  }, [shown])

  useEffect(() => {
    if (!shown) return
    const openUpdate = () => {
      const named = addressedSection(location.hash, asksForUpdatePanel)
      if (named) open(named)
    }
    openUpdate()
    window.addEventListener("hashchange", openUpdate)
    return () => window.removeEventListener("hashchange", openUpdate)
  }, [shown])

  // `Pages.go` lands the keyboard on the page's own control, `settings-close`.
  // A page the address asked for on arrival is reached while the document is
  // still hidden for its words, and nothing hidden takes focus; then the
  // landing waits for the words, as the shell's does for the wordmark.
  useLayoutEffect(() => {
    if (!shown) return
    // An address that asks for the update panel lands there instead
    // (`landOnUpdatePanel`), and a landing it already made is not taken back.
    const land = () => {
      if (asksForUpdatePanel(location.hash) || document.activeElement?.id === "settings-update-title") return
      closeRef.current?.focus({ preventScroll: true })
    }
    const root = document.documentElement
    if (!root.classList.contains("booting")) {
      land()
      return
    }
    const watch = new MutationObserver(() => {
      if (root.classList.contains("booting")) return
      watch.disconnect()
      land()
    })
    watch.observe(root, { attributes: true, attributeFilter: ["class"] })
    return () => watch.disconnect()
  }, [shown])

  useEffect(
    () => () => {
      if (idle.current) clearTimeout(idle.current)
    },
    [],
  )

  // The door to the recorder: five presses on the version line, forgotten
  // after two seconds without one.
  const pressVersion = () => {
    presses.current += 1
    if (idle.current) clearTimeout(idle.current)
    idle.current = setTimeout(() => {
      presses.current = 0
    }, 2000)
    if (presses.current < 5) return
    presses.current = 0
    try {
      revealSettingsDiagnostics()
    } catch {
      /* the recorder is a door for diagnosis; a panel that will not open is not the page's failure */
    }
  }

  /**
   * `Settings.test`: the session on screen, and **failing that the one the list
   * is pointing at** — because on a phone the first of those is never true when
   * this button can be pressed. `.pane-detail` is `position: fixed; inset: 0;
   * z-index: 40` there, so an open transcript covers the header this page is
   * reached through: `S.openId` and "the reader can see this control" are
   * mutually exclusive on the one device the whole lever exists for.
   *
   * `S.selectedId` survives `closeDetail`, is set by opening a session and by
   * the first list highlighting its top row, and the list clears it the moment
   * that session leaves. So it names something live or it names nothing, and
   * the daemon checks it again before promising an address. `openId` still wins
   * when both are set: on a desktop the pane and the header are on screen
   * together, and there the transcript in front of the reader is the better
   * answer.
   */
  const pressTest = () => {
    sendPushTest(legacyState.openId || legacyState.selectedId || null)
  }

  const toggleIcons = () => {
    const on = !settingsAssistantIcons()
    setSettingsAssistantIcons(on)
    setIcons(on)
  }

  // `toggleOrder` (`input/keys.js`): the state, this button, and the
  // transcript back to its top.
  const toggleOrder = () => {
    const on = !settingsNewestFirst()
    setSettingsNewestFirst(on)
    setNewest(on)
    const tx = document.getElementById("tx-scroll")
    if (tx) tx.scrollTop = 0
  }

  const chooseFontScale = (percent: number) => {
    applyFontScale(percent)
    setFontScale({ percent, storageAvailable: rememberFontScale(percent) })
  }

  const adjustFontScale = (direction: -1 | 1) => {
    setFontScale((current) => {
      const percent = stepFontScale(current.percent, direction)
      applyFontScale(percent)
      return { percent, storageAvailable: rememberFontScale(percent) }
    })
  }

  const appearance = <>
          <div className="settings-grid">
            <div className="settings-column">

        <div className="block" id="settings-ui-language">
          <SurveySettingsLink />
          <BrowserLanguageControl id="settings-ui-language-select" />
        </div>

        <div className="block">
          <div className="settings-control-heading">
            <b id="settings-notify-title">{T.webSettingsNotify}</b>
            <div className="row">
              {(push.state === "off" || push.state === "on") && <Switch
                id="settings-notify-go"
                labelledBy="settings-notify-title"
                describedBy="settings-notify-say"
                on={push.state === "on"}
                stateText={push.state === "on" ? catalogWord("literal", "09b410f51b19") : catalogWord("literal", "862364ba6811")}
                disabled={push.busy}
                onToggle={togglePush}
              />}
              {/* Only offered where there is something subscribed for it to reach. */}
              <button
                className="chip"
                id="settings-notify-test"
                type="button"
                hidden={push.state !== "on"}
                disabled={push.testing}
                onClick={pressTest}
              >
                {push.testing ? T.webSending : T.webNotifyTest}
              </button>
            </div>
          </div>
          <p className="say" id="settings-notify-say">
            {notifySay(T, push.state)}
          </p>
          <p
            className={push.saidCalm ? "said calm" : "said"}
            id="settings-notify-said"
            role="status"
            aria-live="polite"
          >
            {push.said}
          </p>
        </div>

        <QuotaSetting />

        <div className="block" id="settings-font-scale">
          <div className="settings-control-heading">
            <b id="settings-font-scale-title">{nextWord("fontScaleTitle")}</b>
            <div className="row font-scale-row" role="group" aria-labelledby="settings-font-scale-title">
              <button
                className="chip font-scale-button"
                id="settings-font-scale-smaller"
                type="button"
                aria-label={nextWord("fontScaleSmaller")}
                title={nextWord("fontScaleSmaller")}
                disabled={fontScale.percent === FONT_SCALE_STEPS[0]}
                onClick={() => adjustFontScale(-1)}
              >
                <ControlIcon name="minus"/>
              </button>
              <output className="font-scale-value" aria-live="polite" aria-atomic="true">
                {Math.round(fontScale.percent * 100 / DEFAULT_FONT_SCALE)}%
              </output>
              <button
                className="chip font-scale-button"
                id="settings-font-scale-larger"
                type="button"
                aria-label={nextWord("fontScaleLarger")}
                title={nextWord("fontScaleLarger")}
                disabled={fontScale.percent === FONT_SCALE_STEPS[FONT_SCALE_STEPS.length - 1]}
                onClick={() => adjustFontScale(1)}
              >
                <ControlIcon name="plus"/>
              </button>
              <button
                className="chip font-scale-reset"
                id="settings-font-scale-reset"
                type="button"
                disabled={fontScale.percent === DEFAULT_FONT_SCALE}
                onClick={() => chooseFontScale(DEFAULT_FONT_SCALE)}
              >
                {nextWord("fontScaleReset")}
              </button>
            </div>
          </div>
          <p className="say" id="settings-font-scale-say">
            {nextWord("fontScaleHint")}
          </p>
          <p className="said" role="status" aria-live="polite">
            {fontScale.storageAvailable ? "" : nextWord("fontScaleNotRemembered")}
          </p>
        </div>

        <DisplayPrefsBlock />

            </div>
            <div className="settings-column">

        <div className="block">
          <div className="settings-control-heading">
            <b id="settings-assistant-icons-title">{T.webSettingsAssistantIcons}</b>
            <div className="row">
              <button
                className={entered && icons ? "chip assistant-icon-setting on" : "chip assistant-icon-setting"}
                id="settings-assistant-icons"
                type="button"
                aria-pressed={entered ? (icons ? "true" : "false") : "true"}
                onClick={toggleIcons}
              >
                <span
                  className="marks"
                  id="settings-assistant-icons-marks"
                  aria-hidden="true"
                  dangerouslySetInnerHTML={{
                    __html: entered ? L.assistantLogoHTML("claude") + L.assistantLogoHTML("codex") : "",
                  }}
                />
                <span id="settings-assistant-icons-label">{T.webSettingsAssistantIconsShow}</span>
              </button>
            </div>
          </div>
          <p
            className="say"
            id="settings-assistant-icons-say"
            dangerouslySetInnerHTML={{ __html: L.wordsHTML(T.webSettingsAssistantIconsSay) }}
          />
        </div>

        <div className="block">
          <div className="settings-control-heading">
            <b id="settings-order-title">{T.webSettingsOrder}</b>
            <div className="row">
              <button
                className={entered && newest ? "chip on" : "chip"}
                id="settings-order"
                type="button"
                title={T.webOrderTip}
                onClick={toggleOrder}
              >
                <svg className="ico arrow" viewBox="0 0 14 14" aria-hidden="true" focusable="false">
                  <path
                    d="M7 2.4v9.2M3.6 8.2 7 11.6l3.4-3.4"
                    fill="none"
                    stroke="currentColor"
                    strokeWidth="1.4"
                    strokeLinecap="round"
                    strokeLinejoin="round"
                  ></path>
                </svg>
                <span id="settings-order-label">
                  {entered ? (newest ? T.webOrderNewest : T.webOrderOldest) : ""}
                </span>
              </button>
            </div>
          </div>
          <p className="say" id="settings-order-say" dangerouslySetInnerHTML={{ __html: L.wordsHTML(T.webSettingsOrderSay) }} />
        </div>

            </div>
          </div>
          {!cloud && <div className="block settings-subsection">
            <b>{navWord("desktopApp")}</b>
            {shown && section === "appearance" && <SettingsWindow embedded hideNavigation hidePath part="appearance" />}
          </div>}
  </>

  return (
    <section
      className="page page-settings"
      id="settings"
      data-page-view="settings"
      aria-labelledby="settings-title"
      hidden={!shown}
    >
      <div className="sheet" id="settings-sheet">
        <h2 id="settings-title">{T.webSettings}</h2>

        <div className="settings-layout" data-view={listing ? "list" : "area"}>
          <SettingsNav section={section} onPick={pick} />

          <div className="settings-content">
            <button className="settings-back" type="button" onClick={backToList}>
              <svg viewBox="0 0 16 16" aria-hidden="true" focusable="false"><path d="M10 3 5 8l5 5" /></svg>
              {T.webSettings}
            </button>
            <header className="settings-area-head">
              <div className="settings-area-title">
                <h3 id="settings-area-title">{areaTitle(section)}</h3>
                <span className={`settings-scope settings-scope-${sectionScope(section)}`}>
                  {navWord(sectionScope(section) === "browser" ? "scopeBrowser" : "scopeMachine")}
                </span>
              </div>
              <p className="say">{navWord(section + "Desc")}</p>
            </header>
            <SettingsAreas section={section} shown={shown} cloud={cloud} owner={owner} appearance={appearance} goToPage={goToPage} />
          </div>
        </div>

        <div className="foot">
          <span id="settings-version" style={entered ? { cursor: "pointer" } : undefined} onClick={pressVersion}>
            {version}
          </span>
        </div>
        <button
          className="chip wide"
          id="settings-close"
          type="button"
          data-page-to="sessions"
          ref={closeRef}
          onClick={() => goToPage("sessions")}
        >
          {T.webClose}
        </button>
      </div>
    </section>
  )
}

export const page: PageModule = { id: "settings", Component: SettingsPage }
