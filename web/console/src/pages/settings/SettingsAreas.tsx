import type { ReactNode } from "react"
import { SettingsNavIcon } from "./nav-icons.js"
import { catalogWord } from "../../catalog.js"
import { nextWord } from "../../next-strings.js"
import { IssueTrackersBlock } from "../work/IssueSync.js"
import { DoctorBlock } from "../../doctor/DoctorBlock.js"
import { UpdatePanel } from "../../machine/UpdatePanel.js"
import { openMachineDashboard } from "../../machine/dashboard-trigger.js"
import { storageWord } from "../../machine/storage-words.js"
import { BoardBlock } from "./BoardBlock.js"
import { BrowserSettingsBlock } from "./BrowserSettingsBlock.js"
import { CapacityBlock } from "./CapacityBlock.js"
import { ComputerSettingsBlock } from "./ComputerSettingsBlock.js"
import { DefaultModelsBlock } from "./DefaultModelsBlock.js"
import { GateSettingsBlock } from "./GateSettingsBlock.js"
import { IntegrationSettingsBlock } from "./IntegrationSettingsBlock.js"
import { RemotePairingBlock } from "./RemotePairingBlock.js"
import { WorkflowSettingsBlock } from "./WorkflowSettingsBlock.js"
import { SETTINGS_GROUPS, type SettingsGroup, type SettingsPane, type SettingsSection } from "./navigation.js"
import { SettingsWindow, type SettingsPart } from "./window/SettingsWindow.js"
import { VoiceSettingsCards } from "./window/VoiceSettingsCards.js"
import { W } from "./window/copy.js"

/**
 * The Settings page's list of areas and what each area holds. Every block is
 * the one the page showed before the areas existed; only where it sits moved.
 * A hidden area keeps its blocks mounted, as a hidden tab did, and the blocks
 * that read on their own are told whether their area is on screen.
 */
export const navWord = (key: string) => catalogWord("settingsNav", key)

function groupTitle(group: SettingsGroup): string {
  return navWord("group" + group[0].toUpperCase() + group.slice(1))
}

/** An area's name; the ones that already had a name elsewhere keep it. */
export function areaTitle(section: SettingsSection): string {
  if (section === "chrome") return nextWord("settingsChromeTab")
  if (section === "computer") return catalogWord("computer", "title")
  if (section === "voice") return W.settingsVoice
  return navWord(section)
}

/** The areas, grouped by what a change reaches. */
export function SettingsNav({ section, onPick }: { section: SettingsSection; onPick: (section: SettingsSection) => void }) {
  return (
    <nav className="settings-nav" aria-label={navWord("navLabel")}>
      {SETTINGS_GROUPS.map(({ group, sections }) => (
        <div className="settings-nav-group" key={group}>
          {/* The browser group holds one area whose own page names its scope;
              a heading over a single row only repeated that. */}
          {group !== "browser" && <h3 className="settings-nav-heading" id={`settings-nav-group-${group}`}>{groupTitle(group)}</h3>}
          <ul aria-labelledby={group !== "browser" ? `settings-nav-group-${group}` : undefined} aria-label={group === "browser" ? groupTitle(group) : undefined}>
            {sections.map((id) => (
              <li key={id}>
                <button
                  className="settings-nav-item"
                  id={`settings-nav-${id}`}
                  type="button"
                  data-section={id}
                  aria-current={section === id ? "page" : undefined}
                  aria-controls={`settings-section-${id}`}
                  onClick={() => onPick(id)}
                >
                  <SettingsNavIcon section={id} />
                  <span className="settings-nav-text">
                    <span className="settings-nav-label">{areaTitle(id)}</span>
                    <span className="settings-nav-desc">{navWord(id + "Desc")}</span>
                  </span>
                  <svg className="settings-nav-chevron" viewBox="0 0 16 16" aria-hidden="true" focusable="false"><path d="M6 3l5 5-5 5" /></svg>
                </button>
              </li>
            ))}
          </ul>
        </div>
      ))}
    </nav>
  )
}

export function SettingsAreas({ section, shown, cloud, owner, appearance, goToPage }: {
  section: SettingsSection
  shown: boolean
  cloud: boolean
  owner: boolean
  appearance: ReactNode
  goToPage: (name: string) => void
}) {
  const machinePart = (part: SettingsPart, area: SettingsSection, path = false) =>
    !cloud && shown && section === area && <SettingsWindow embedded hideNavigation hidePath={!path} part={part} />
  const machinePane = (pane: SettingsPane, area: SettingsSection, path = false) =>
    !cloud && shown && section === area && <SettingsWindow embedded hideNavigation hidePath={!path} pane={pane} />
  const areas: Record<SettingsSection, ReactNode> = {
    appearance,
    session: <div className="settings-grid">
      <div className="settings-column">
        <DefaultModelsBlock shown={shown && section === "session"} />
        {machinePart("session", "session")}
      </div>
      <div className="settings-column">
        <WorkflowSettingsBlock shown={shown && section === "session"} title={navWord("sessionBehavior")}
          rows={["iterm_integration", "warm_shells", "gemini_step_explanations", "prompt_suggestions", "tool_suggestions"]} />
      </div>
    </div>,
    permissions: <div className="settings-grid">
      <div className="settings-column">
        <WorkflowSettingsBlock shown={shown && section === "permissions"} title={navWord("agentPermissions")}
          rows={["codex_permission", "dispatch_full_permission", "grok_full_permission"]} />
        {machinePart("permissions", "permissions")}
      </div>
      <div className="settings-column">
        <GateSettingsBlock shown={shown && section === "permissions"} />
      </div>
    </div>,
    dispatch: <div className="settings-grid">
      <div className="settings-column">
        {machinePart("dispatch", "dispatch")}
      </div>
      <div className="settings-column">
        <WorkflowSettingsBlock shown={shown && section === "dispatch"} title={navWord("otherSessions")}
          rows={["session_auto_discovery"]} />
      </div>
    </div>,
    board: <div className="settings-grid">
      <div className="settings-column">
        <BoardBlock shown={shown} goToPage={goToPage} />
        <WorkflowSettingsBlock shown={shown && section === "board"} title={navWord("boardAutomation")}
          rows={["session_todo_auto_take", "bot_decision_items"]} />
      </div>
      <div className="settings-column">
        <IssueTrackersBlock shown={shown && section === "board"} />
      </div>
    </div>,
    // Chrome has its own area (2026-11-14): the order agents try browsers in,
    // new-site notifications, the record and the emergency stop.
    chrome: <BrowserSettingsBlock shown={shown && section === "chrome"} />,
    // Computer control is not a browser setting (2026-12-02).
    computer: <ComputerSettingsBlock shown={shown && section === "computer"} />,
    // The voice cards travel over Cloud on their own narrow route; the rest of
    // the machine's voice controls (language, model) stay local.
    voice: cloud
      ? shown && section === "voice" && <div className="sw-window embedded"><div className="sw-column sw-voice"><VoiceSettingsCards shown /></div></div>
      : machinePane("voice", "voice"),
    remote: cloud ? shown && section === "remote" && <RemotePairingBlock /> : machinePane("remote", "remote"),
    updates: <UpdatePanel shown={shown && section === "updates"} />,
    advanced: <>
      <div className="settings-grid">
        <div className="settings-column">
          {shown && section === "advanced" && <DoctorBlock />}
          <IntegrationSettingsBlock shown={shown && section === "advanced"} />
        </div>
        <div className="settings-column">
          {!cloud && (
            <div className="block settings-storage-shortcut" id="settings-storage-breakdown">
              <b>{storageWord("tab")}</b>
              <p className="machine-note">{storageWord("settingsDesc")}</p>
              <button type="button" className="settings-storage-btn" onClick={() => openMachineDashboard("storage")}>
                {storageWord("openBreakdown")}
              </button>
            </div>
          )}
          <CapacityBlock shown={shown} />
        </div>
      </div>
      {!cloud && <div className="settings-subsection">{machinePart("advanced", "advanced", true)}</div>}
      {!cloud && owner && <div className="settings-subsection">{machinePane("dispatch-policy", "advanced")}</div>}
    </>,
  }
  return <>
    {SETTINGS_GROUPS.flatMap(({ sections }) => sections).map((id) => (
      <div
        className="settings-pane settings-area"
        key={id}
        id={`settings-section-${id}`}
        role="region"
        aria-labelledby="settings-area-title"
        hidden={section !== id}
      >
        {areas[id]}
      </div>
    ))}
  </>
}
