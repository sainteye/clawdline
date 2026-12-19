import type { SettingsSnapshot } from "@clawdline/contract"
import { CATALOG_TAGS, catalogWord } from "../../../catalog.js"
import { shellHasBackgroundService, type ShellState } from "./bridge.js"
import { COMPACT_MAX, COMPACT_MIN, compactWindowText, compactWindowValue } from "./compact.js"
import { MemoField, PopUp, Row, Switch } from "./controls.js"
import { ASSISTANT_LABEL, W, fill } from "./copy.js"
import { reading, supportsITermIntegration, type DEFAULTS, type SettingKey } from "./defaults.js"

/**
 * Rows of the machine's settings that the website Settings page shows apart,
 * each in the area it belongs to, and that the panes also draw. A row writes
 * through the `change` it is given, the same write the pane's rows make.
 */
export type RowContext = {
  now: <K extends SettingKey>(key: K) => (typeof DEFAULTS)[K]
  pick: (key: SettingKey) => (value: string) => void
  flip: (key: SettingKey) => (on: boolean) => void
  change: (keys: Record<string, string | number | boolean | readonly string[]>) => Promise<unknown>
  shell: ShellState | null
  snapshot: SettingsSnapshot | null
  snapshotRef: { readonly current: SettingsSnapshot | null }
  setSaid: (said: string) => void
}

/** The rows the website Settings page shows in one of its areas, apart from the panes. */
export type SettingsPart = "appearance" | "session" | "permissions" | "dispatch" | "advanced"

export function agentLanguageRows(c: RowContext, first = false) {
  return <>
        <Row label={catalogWord("ui", "agentLanguage")} hint={catalogWord("ui", "agentLanguageHint")} first={first}>
          <PopUp
            label={catalogWord("ui", "agentLanguage")}
            value={String(c.now("language"))}
            options={languages()}
            onPick={c.pick("language")}
          />
        </Row>
        {String(c.now("language")) !== "auto" && !CATALOG_TAGS.includes(String(c.now("language")) as (typeof CATALOG_TAGS)[number]) ? (
          <p className="sw-said" role="status">{catalogWord("ui", "unsupportedAgentHint")}</p>
        ) : null}
  </>
}

export function mascotRow(c: RowContext, first = false) {
  return <>
        <Row label={W.menuMascot} first={first}>
          <PopUp
            label={W.menuMascot}
            value={String(c.now("mascot"))}
            options={(c.shell?.mascots?.length ? c.shell.mascots : window.__clawdlineShell?.settings?.mascots?.length ? window.__clawdlineShell.settings.mascots : [String(c.now("mascot"))]).map((name) => ({
              label: name,
              value: name,
            }))}
            onPick={c.pick("mascot")}
          />
        </Row>
  </>
}

export function terminalRow(c: RowContext, first = false) {
  return <>
        <Row label={W.settingsSessionTerminal} hint={supportsITermIntegration(c.snapshot) ? W.settingsSessionTerminalConsentHint : W.settingsSessionTerminalHint} first={first}>
          <PopUp
            label={W.settingsSessionTerminal}
            value={String(c.now("terminal"))}
            options={[
              { label: W.settingsAuto, value: "auto" },
              { label: "iTerm2", value: "iterm" },
              { label: W.settingsITermNative, value: "iterm_native" },
              { label: catalogWord("workflowSettings", "terminalOption_tmux"), value: "tmux" },
            ]}
            onPick={c.pick("terminal")}
          />
        </Row>
  </>
}

export function autoNameRow(c: RowContext, first = false) {
  const naming = c.now("codex_auto_name")
    ? String(c.now("auto_name_assistant"))
    : "off"
  return <>
        <Row label={W.settingsCodexAutoName} hint={W.settingsCodexAutoNameHint} first={first}>
          <PopUp
            label={W.settingsCodexAutoName}
            value={naming}
            options={[
              { label: W.settingsOff, value: "off" },
              { label: W.settingsAutoNameSession, value: "session" },
              { label: ASSISTANT_LABEL.codex, value: "codex" },
              { label: ASSISTANT_LABEL.claude, value: "claude" },
              { label: ASSISTANT_LABEL.antigravity, value: "antigravity" },
              { label: W.settingsAutoNameAuto, value: "auto" },
            ]}
            onPick={(value) => {
              // One control, three states, and no impossible pair of an off
              // switch beside a still-selected provider: off remembers who it
              // was, so turning it back on does not change whose quota it spends.
              if (value === "off") void c.change({ codex_auto_name: false })
              else void c.change({ codex_auto_name: true, auto_name_assistant: value })
            }}
          />
        </Row>
  </>
}

export function notchRow(c: RowContext, first = false) {
  return <>
        <Row label={W.settingsNotch} hint={W.settingsNotchHint} first={first}>
          <Switch label={W.settingsNotch} on={!!c.now("notch")} onChange={c.flip("notch")} />
        </Row>
  </>
}

export function keepRunningInBackgroundRow(c: RowContext, first = false) {
  if (!shellHasBackgroundService()) return null
  return <>
        <Row label={W.settingsKeepRunningInBackground} hint={W.settingsKeepRunningInBackgroundHint} first={first}>
          <Switch
            label={W.settingsKeepRunningInBackground}
            on={!!c.now("keep_running_in_background")}
            onChange={c.flip("keep_running_in_background")}
          />
        </Row>
  </>
}

export function orchestratorEnabledRow(c: RowContext, first = true) {
  return <>
        <Row label={W.settingsOrchestratorEnabled} hint={W.settingsOrchestratorEnabledHint} first={first}>
          <Switch
            label={W.settingsOrchestratorEnabled}
            on={!!c.now("orchestrator_enabled")}
            onChange={c.flip("orchestrator_enabled")}
          />
        </Row>
  </>
}

export function botsRow(c: RowContext, first = false) {
  return <>
        <Row label={W.settingsBots} hint={W.settingsBotsHint} first={first}>
          <Switch label={W.settingsBots} on={!!c.now("project_assistants_enabled")} onChange={c.flip("project_assistants_enabled")} />
        </Row>
  </>
}

export function orchestratorMaxRow(c: RowContext, first = false) {
  return <>
        <Row label={W.settingsOrchestratorMax} hint={W.settingsOrchestratorMaxHint} first={first}>
          <PopUp
            label={W.settingsOrchestratorMax}
            value={String(c.now("orchestrator_max_children"))}
            options={Array.from({ length: 10 }, (_, i) => ({ label: String(i + 1), value: String(i + 1) }))}
            onPick={(value) => void c.change({ orchestrator_max_children: Number(value) })}
          />
        </Row>
  </>
}

export function orchestratorPermissionRow(c: RowContext, first = false) {
  return <>
        <Row label={W.settingsOrchestratorPermission} hint={W.settingsOrchestratorPermissionHint} first={first}>
          <PopUp
            label={W.settingsOrchestratorPermission}
            value={String(c.now("orchestrator_permission"))}
            options={[
              { label: W.settingsOrchestratorPermissionAsk, value: "ask" },
              { label: W.settingsOrchestratorPermissionEdits, value: "edits" },
              { label: W.settingsOrchestratorPermissionFull, value: "full" },
            ]}
            onPick={c.pick("orchestrator_permission")}
          />
        </Row>
  </>
}

export function orchestratorNotifyRow(c: RowContext, first = false) {
  return <>
        <Row label={W.settingsOrchestratorNotify} hint={W.settingsOrchestratorNotifyHint} first={first}>
          <Switch
            label={W.settingsOrchestratorNotify}
            on={!!c.now("orchestrator_notify_root")}
            onChange={c.flip("orchestrator_notify_root")}
          />
        </Row>
  </>
}

export function orchestratorCloseRow(c: RowContext, first = false) {
  const linger = Number(c.now("orchestrator_child_linger"))
  return <>
        <Row label={W.settingsOrchestratorClose} hint={W.settingsOrchestratorCloseHint} first={first}>
          <PopUp
            label={W.settingsOrchestratorClose}
            // A hand-edited value between the stops shows as the nearest one
            // and is left alone until this control is touched.
            value={linger < 0 ? "-1" : linger === 0 ? "0" : "180"}
            options={[
              { label: W.settingsOrchestratorCloseNow, value: "0" },
              { label: W.settingsOrchestratorCloseLinger, value: "180" },
              { label: W.settingsOrchestratorCloseKeep, value: "-1" },
            ]}
            onPick={(value) => void c.change({ orchestrator_child_linger: Number(value) })}
          />
        </Row>
  </>
}

export function compactWindowRow(c: RowContext, first = false) {
  return <>
        <Row label={W.settingsCompactWindow} hint={W.settingsCompactWindowHint} first={first}>
          <MemoField
            label={W.settingsCompactWindow}
            value={compactWindowText(Number(c.now("claude_auto_compact_window")))}
            example="200000"
            onCommit={(text) => {
              const asked = compactWindowValue(text)
              if (!("value" in asked)) {
                c.setSaid(
                  fill(W.settingsCompactWindowInvalid, { min: String(COMPACT_MIN), max: String(COMPACT_MAX) }),
                )
                return
              }
              if (asked.value === Number(reading(c.snapshotRef.current, "claude_auto_compact_window"))) return
              void c.change({ claude_auto_compact_window: asked.value })
            }}
          />
        </Row>
  </>
}

/**
 * One area's share of these rows, for the website Settings page, which shows
 * each row in the area it belongs to. The rows write as the panes' rows do.
 */
export function partPane(c: RowContext, which: SettingsPart) {
  switch (which) {
    case "appearance":
      return <div className="sw-column">{mascotRow(c, true)}{notchRow(c)}{keepRunningInBackgroundRow(c)}</div>
    case "session":
      return <div className="sw-column">{agentLanguageRows(c, true)}{autoNameRow(c)}</div>
    case "permissions":
      return <div className="sw-column">{orchestratorPermissionRow(c, true)}</div>
    case "dispatch":
      return <div className="sw-column">{orchestratorEnabledRow(c, true)}{botsRow(c)}{orchestratorMaxRow(c)}{orchestratorNotifyRow(c)}{orchestratorCloseRow(c)}</div>
    case "advanced":
      return <div className="sw-column">{compactWindowRow(c, true)}</div>
  }
}

/**
 * `languagePopUp` (`Settings.swift`): the tags the catalog resolves, each shown
 * in its own language, because a list of languages written in a language you do
 * not read is not a list you can pick from. The names come from the platform's
 * own table, as they do there — `Locale.localizedString(forIdentifier:)` on that
 * side, `Intl.DisplayNames` on this one — rather than being written out here,
 * where they would be fourteen strings nobody in this repository can proofread.
 */
const LANGUAGE_TAGS = ["en", "zh-Hant", "zh-Hans", "ja", "ko", "es", "pt", "fr", "de", "ru", "it", "hi", "id", "tr"]

function languages() {
  return [
    { label: W.settingsAuto, value: "auto" },
    ...LANGUAGE_TAGS.map((tag) => {
      let name = tag
      try {
        name = new Intl.DisplayNames([tag], { type: "language" }).of(tag) ?? tag
      } catch {
        /* a runtime without the table shows the tag, which is still a thing you can pick */
      }
      return { label: name.charAt(0).toUpperCase() + name.slice(1), value: tag }
    }),
  ]
}
