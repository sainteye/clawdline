/*
 * Header, navigation sidebar drawer, session counts pill, and connection light
 * pill extracted from App.tsx.
 */
import type { ReactNode, RefObject } from "react"
import type { SessionsSnapshot } from "@clawdline/contract"
import { BRAND_IMAGE } from "./brand-mark.js"
import { catalogWord, catalogWordLanguage } from "./catalog.js"
import { AdministratorSection } from "./cloud/admin/OperationsDashboardLink.js"
import type { Attention } from "./cloud/admin/health/attention.js"
import type { ConnectionLight } from "./connection-state.js"
import * as L from "./session/fleet-bridge.js"
import { nextWord } from "./next-strings.js"
import { toggleKeys } from "./overlays/index.js"
import { PAGE_MODULES } from "./pages/catalog.js"
import { sidebarPageTitle } from "./pages/refusal-stats/context.js"
import { drawerEntries } from "./pages/registry.js"
import { transparencyURL } from "./pages/transparency/public-url.js"
import { workWord } from "./pages/work/words.js"
import { PROJECT_ASSISTANTS_FIRST_RUN_API_LEVEL } from "./cloud/project-assistants.js"
import { scanRecovering, sessionCountState, totalSessionWords } from "./session-reading.js"
import type { MachineOffline } from "./session/machine-offline.js"
import { conversationNotStarted } from "./session/readiness.js"
import { SessionStateFilterControl } from "./session/SessionStateFilter.js"
import { matchesLocalStateFilter, stateFilterCounts, type SessionStateFilter } from "./session/state-filter.js"
import { SetupGuide } from "./setup/SetupGuide.js"
import { PAGES, type Page, type ShellPageEntry } from "./shell-navigation.ts"
import { shortcutAria, shortcutLabel } from "./shortcuts.js"
import { SidebarIcon } from "./SidebarIcon.js"
import { supportWord } from "./support/words.js"
import { ViewPluginIcon } from "./view-plugins/Artwork.js"

export function AppHeader(props: {
  menu: boolean
  brandRef: RefObject<HTMLButtonElement | null>
  onToggleMenu: () => void
  onOpenDashboard: () => void
  hasFleetList: boolean
  hideSessionCounts: boolean
  statusFilter: SessionStateFilter
  onStatusFilter: (next: SessionStateFilter) => void
  fleet: { snapshot: SessionsSnapshot | null; loaded: boolean; live: boolean; error: string | null; refresh: () => void }
  cloudMachineOffline: MachineOffline | null
  cloudPairingProgress?: ReactNode
  aside?: ReactNode | ((light: ConnectionLight) => ReactNode)
  light: ConnectionLight
  apiLevel: number | undefined
}) {
  return (
    <header className="top">
      <button
        className="brand"
        id="brand"
        type="button"
        aria-label={nextWord(props.menu ? "sidebarHide" : "sidebarShow")}
        aria-controls="sidebar"
        aria-keyshortcuts={shortcutAria("sidebar")}
        aria-expanded={props.menu}
        ref={props.brandRef}
        onClick={props.onToggleMenu}
      >
        <span className="brand-handle" aria-hidden="true">
          <canvas id="brand-mark" width={0} height={0} />
          <img className="brand-image" src={BRAND_IMAGE} width={24} height={16.5} alt="" draggable={false} />
          <svg className="brand-chevron" viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.75" strokeLinecap="round" strokeLinejoin="round" focusable="false">
            <path d="m10 4-4 4 4 4" />
          </svg>
          <svg className="brand-chevron brand-chevron-open" viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.75" strokeLinecap="round" strokeLinejoin="round" focusable="false">
            <path d="m6 4 4 4-4 4" />
          </svg>
        </span>
        <span className="brand-tooltip" aria-hidden="true">{nextWord(props.menu ? "sidebarHide" : "sidebarShow")}</span>
      </button>
      <button
        type="button"
        className="brand-wordmark"
        id="machine-dashboard-open"
        title={catalogWord("literal", "b9fcf1d5c799")}
        aria-label={catalogWord("literal", "b9fcf1d5c799")}
        aria-haspopup="dialog"
        onClick={props.onOpenDashboard}
      >
        <b>clawdline</b>
      </button>
      {props.hasFleetList ? (
        <div className="counts session-state-slot" id="session-state-filter-slot" />
      ) : (
        !props.hideSessionCounts && (
          <SessionStateFilterControl
            value={props.statusFilter}
            onChange={props.onStatusFilter}
            counts={stateFilterCounts(props.fleet.snapshot?.sessions ?? [], matchesLocalStateFilter)}
            incomplete={!props.fleet.snapshot || !props.fleet.snapshot.scan.complete}
            onRefresh={props.fleet.refresh}
            summary={
              <Counts
                reading={sessionCountState(props.fleet)}
                recovering={!!props.fleet.snapshot && scanRecovering(props.fleet.snapshot.scan)}
                partialCloudList={
                  props.fleet.snapshot?.scan.provenance === "cloud" &&
                  !props.fleet.snapshot.scan.complete &&
                  props.fleet.snapshot.sessions.length > 0
                }
                offline={!!props.cloudMachineOffline}
              />
            }
          />
        )
      )}
      {props.cloudPairingProgress}
      {typeof props.aside === "function" ? (
        props.aside(props.light)
      ) : (
        <>
          {props.aside}
          <SetupGuide autoOpen={props.apiLevel === undefined ? undefined : props.apiLevel < PROJECT_ASSISTANTS_FIRST_RUN_API_LEVEL} />
          <Conn light={props.light} />
        </>
      )}
    </header>
  )
}

export function AppSidebar(props: {
  page: Page
  menu: boolean
  sidebarRef: RefObject<HTMLElement | null>
  brandRef: RefObject<HTMLButtonElement | null>
  closeMenu: () => void
  go: (to: Page) => void
  offered: (id: string) => boolean
  tooOld: (id: string) => boolean
  onOpenDashboard: () => void
  pluginsManagerLabel: string
  onOpenPluginsManager: (opener: HTMLElement) => void
  hasCloudPeerAccess: boolean
  hasSurveyAccount: boolean
  cloudOperationsAccess: boolean
  cloudOperationsAttention: Attention | null
  localStatsOwner: boolean
  focusCloudSessions: boolean
  machineVersion: { version?: string | null; pending?: boolean }
  stagedAppVersion: string | null
}) {
  const T = L.strings
  const tooOldTitle = (id: string) => (props.tooOld(id) ? nextWord("machineNeedsUpdate") : undefined)
  const tooOldMark = (id: string) =>
    props.tooOld(id) ? <small className="sidebar-needs-update"> · {nextWord("machineNeedsUpdateShort")}</small> : null

  const sidebarPage = (p: ShellPageEntry) =>
    p.id === "transparency" ? (
      <a key={p.id} className="sidebar-item" id={p.nav} href={transparencyURL(catalogWordLanguage("transparency", "title"))}>
        <SidebarIcon name={p.icon} />
        {catalogWord("transparency", "title")}
      </a>
    ) : (
      <button
        key={p.id}
        className="sidebar-item"
        id={p.nav}
        type="button"
        data-page-to={p.id}
        aria-current={props.page === p.id ? "page" : undefined}
        disabled={!props.offered(p.id)}
        onClick={() => props.go(p.id)}
        title={tooOldTitle(p.id)}
        aria-keyshortcuts={p.id === "sessions" ? shortcutAria("sessions") : undefined}
      >
        <SidebarIcon name={p.icon} />
        {sidebarPageTitle(p, T)}
        {tooOldMark(p.id)}
        {p.id === "sessions" && <kbd className="sidebar-shortcut" aria-hidden="true">{shortcutLabel("sessions")}</kbd>}
      </button>
    )

  const sidebarPages = drawerEntries(PAGES, PAGE_MODULES)

  return (
    <nav
      className="sidebar"
      id="sidebar"
      hidden={!props.menu}
      aria-label={T.webPages}
      ref={props.sidebarRef}
      onClick={(ev) => {
        if (ev.target === ev.currentTarget) props.closeMenu()
      }}
      onPointerDownCapture={(ev) => {
        if ((ev.target as Element).closest?.("button:disabled")) ev.preventDefault()
      }}
    >
      <div className="sidebar-panel" id="sidebar-panel">
        <div className="sidebar-sessions-pin">
          {sidebarPages.filter((p) => p.id === "sessions").map(sidebarPage)}
        </div>
        <section className="sidebar-group" aria-label={nextWord("sidebarMain")}>
          <h2>{nextWord("sidebarMain")}</h2>
          {sidebarPages.filter((p) => p.id === "voice-assistant" || p.id === "projects" || p.id === "usage").map(sidebarPage)}
          <button
            className="sidebar-item"
            id="nav-archive"
            type="button"
            data-page-to="archive"
            aria-current={props.page === "archive" ? "page" : undefined}
            disabled={!props.offered("archive")}
            onClick={() => props.go("archive")}
            title={tooOldTitle("archive")}
          >
            <SidebarIcon name="archive" />
            {nextWord("archiveNav")}
            {tooOldMark("archive")}
          </button>
        </section>
        <section className="sidebar-group" aria-label={nextWord("sidebarWork")}>
          <h2>{nextWord("sidebarWork")}</h2>
          <button
            className="sidebar-item"
            id="nav-work"
            type="button"
            data-page-to="work"
            aria-current={props.page === "work" ? "page" : undefined}
            disabled={!props.offered("work")}
            onClick={() => props.go("work")}
            title={tooOldTitle("work")}
            aria-keyshortcuts={shortcutAria("board")}
          >
            <SidebarIcon name="work" />
            {workWord("nav")}
            {tooOldMark("work")}
            <kbd className="sidebar-shortcut" aria-hidden="true">{shortcutLabel("board")}</kbd>
          </button>
          {sidebarPages.filter((p) => p.id === "playbook" || p.id === "ops").map(sidebarPage)}
          <button
            className="sidebar-item"
            id="nav-squad"
            type="button"
            data-page-to="squad"
            aria-current={props.page === "squad" ? "page" : undefined}
            disabled={!props.offered("squad")}
            onClick={() => props.go("squad")}
            title={tooOldTitle("squad")}
          >
            <SidebarIcon name="squad" />
            {catalogWord("inline", "a6971f01832f")}
            {tooOldMark("squad")}
          </button>
        </section>
        <section className="sidebar-group" aria-label={nextWord("sidebarManage")}>
          <h2>{nextWord("sidebarManage")}</h2>
          <button
            className="sidebar-item"
            id="nav-machine-monitoring"
            type="button"
            aria-haspopup="dialog"
            onClick={() => { props.closeMenu(); props.onOpenDashboard() }}
          >
            <SidebarIcon name="usage" />
            {nextWord("machineMonitoringNav")}
          </button>
          <button
            className="sidebar-item"
            id="nav-view-plugins"
            type="button"
            aria-haspopup="dialog"
            onClick={(event) => { props.closeMenu(); props.onOpenPluginsManager(props.brandRef.current ?? event.currentTarget) }}
          >
            <ViewPluginIcon className="sidebar-icon" />
            {props.pluginsManagerLabel}
          </button>
          {sidebarPages.filter((p) => p.id === "devices").map(sidebarPage)}
          {props.hasCloudPeerAccess && (
            <button
              className="sidebar-item"
              id="nav-peer-access"
              type="button"
              data-page-to="peer-access"
              aria-current={props.page === "peer-access" ? "page" : undefined}
              onClick={() => props.go("peer-access")}
            >
              <SidebarIcon name="access" />
              {nextWord("cloudPeerAccessNav")}
            </button>
          )}
          {sidebarPages.filter((p) => p.id === "notifications").map(sidebarPage)}
          {props.hasSurveyAccount ? (
            <a className="sidebar-item" id="nav-my-questions" href="/community/mine">
              <SidebarIcon name="questions" />
              {supportWord("communityMine")}
            </a>
          ) : null}
          {sidebarPages
            .filter((p) => p.id === "plan" || ((p.id === "refusal-stats" || p.id === "slow-requests") && props.localStatsOwner) || p.id === "settings")
            .map(sidebarPage)}
        </section>
        <AdministratorSection allowed={props.cloudOperationsAccess} attention={props.cloudOperationsAttention}>
          {sidebarPages.filter((p) => p.id === "refusal-stats" || p.id === "slow-requests" || p.id === "transparency").map(sidebarPage)}
        </AdministratorSection>
        <div className="sidebar-shortcuts-entry">
          <button
            className="sidebar-item"
            id="nav-shortcuts"
            type="button"
            aria-haspopup="dialog"
            aria-keyshortcuts={shortcutAria("help") + " ?"}
            onClick={() => { props.closeMenu(); toggleKeys() }}
          >
            <span className="sidebar-help-mark" aria-hidden="true">?</span>
            {nextWord("shortcutTitle")}
            <kbd className="sidebar-shortcut" aria-hidden="true">{shortcutLabel("help")}</kbd>
          </button>
        </div>
        <div className="sidebar-version" role="status">
          {props.focusCloudSessions
            ? nextWord("sidebarChooseMachineVersion")
            : props.machineVersion.version
              ? nextWord("sidebarServiceVersion", { version: props.machineVersion.version.replace(/^v/i, "") })
              : props.machineVersion.pending
                ? nextWord("sidebarVersionReading")
                : nextWord("sidebarVersionUnknown")}
          {!props.focusCloudSessions && props.stagedAppVersion ? (
            <span>{nextWord("sidebarAppStaged", { version: props.stagedAppVersion.replace(/^v/i, "") })}</span>
          ) : null}
        </div>
      </div>
    </nav>
  )
}

function Counts({
  reading,
  recovering,
  partialCloudList,
  offline,
}: {
  reading: ReturnType<typeof sessionCountState>
  recovering: boolean
  partialCloudList: boolean
  offline: boolean
}) {
  const T = L.strings
  const rows = reading.phase === "ready" ? reading.value : []
  let working = 0
  let waiting = 0
  let notStarted = 0
  let unknown = 0
  let shells = 0
  for (const s of rows) {
    if (matchesLocalStateFilter(s, "working")) working++
    else if (s.state === "waiting") waiting++
    else if (conversationNotStarted(s)) notStarted++
    else if (s.state === "unknown") unknown++
    shells += (s.shells ?? []).length
  }
  const bits: { cls: string; text: string }[] = []
  if (offline) bits.push({ cls: "part quiet", text: nextWord("sessionsMachineOfflineTitle") })
  else if (reading.phase === "ready") bits.push({ cls: "part quiet", text: totalSessionWords(reading.value.length) })
  else if (reading.phase === "empty_authoritative") bits.push({ cls: "part quiet", text: totalSessionWords(0) })
  else if (reading.phase === "refused") {
    bits.push({ cls: "part quiet", text: L.failureSentence(reading.error, nextWord("sessionsListUnansweredTitle")) })
  } else if (reading.phase === "unanswered") {
    bits.push({ cls: "part quiet", text: nextWord("sessionsListUnansweredTitle") })
  } else {
    bits.push({ cls: "part quiet", text: nextWord("sessionsListWaitTitle") })
  }
  if (working) bits.push({ cls: "part", text: L.fillString(T.webCountWorking, { n: working }) })
  if (waiting) bits.push({ cls: "part waiting", text: L.fillString(T.webCountWaiting, { n: waiting }) })
  if (notStarted) bits.push({ cls: "part quiet", text: nextWord("sessionCountNotStarted", { n: notStarted }) })
  if (shells) {
    bits.push({
      cls: "part quiet",
      text: shells === 1 ? T.sessionShellOne : L.fillString(T.sessionShellMany, { n: shells }),
    })
  }
  if (unknown) bits.push({ cls: "part quiet", text: L.fillString(T.webCountUnreadable, { n: unknown }) })
  if (partialCloudList && reading.phase === "ready") {
    bits.push({ cls: "part quiet", text: nextWord("sessionsListIncompleteTitle") })
  } else if (recovering && reading.phase === "ready" && !offline) {
    bits.push({ cls: "part quiet", text: nextWord("sessionsListWaitTitle") })
  }
  if (rows.length > 0 && !working && !waiting && !unknown && !shells && !recovering) {
    bits.push({ cls: "part quiet", text: catalogWord("literal", "1b40e6344265") })
  }
  return (
    <span
      className="counts"
      id="counts"
      data-waiting={waiting > 0 ? "true" : undefined}
      aria-label={bits.map((bit) => bit.text).join(" · ")}
    >
      {bits.map((b, i) => (
        <span key={i} className={b.cls}>
          {b.text}
        </span>
      ))}
    </span>
  )
}

function Conn({ light }: { light: ConnectionLight }) {
  return (
    <button className="conn" id="conn" data-state={light.state} title={light.tip} onClick={light.onRetry}>
      <span className="dot" />
      <span id="conn-label">{light.label}</span>
    </button>
  )
}
