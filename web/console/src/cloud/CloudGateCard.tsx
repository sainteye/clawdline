import { useLayoutEffect, useRef, useState, type ReactNode } from "react"
import { useModalBackdrop } from "../modal-backdrop.js"
import { NAVIGATION_MARK } from "../brand-mark.js"
import * as L from "../session/fleet-bridge.js"
import { nextWord } from "../next-strings.js"
import { focusModalContainer } from "../modal-focus.js"
import { catalogWord } from "../catalog.js"
import { ControlIcon } from "../ui/ControlIcon.js"
import type { CloudClientHandle, CloudMachine, RecoverableCloudSession } from "./copied.js"
import { honestyIsOurs, type ForgetOutcome } from "./forget.js"
import { NAME_MAX, type RenameOutcome } from "./rename.js"
import { machineIdentityFacts, sessionsFact } from "./unpaired-rows.js"
import { machineSeenWord } from "./machine-seen.js"
import { MachinePlatformIcon } from "./MachinePlatformIcon.js"
import type { PairTarget } from "./PairPanel.js"
import { FleetUpdateRow } from "./FleetUpdateRow.js"
import { DeviceLimitPanel } from "./DeviceLimitPanel.js"
import { nativePairingAvailable } from "./native-pairing.js"
import { LocalMachineSetup } from "./LocalMachineSetup.js"
import { needsMachinePairing } from "./machine-access.js"
import { machineApp } from "./relay-reader.js"
import type { AccessProblem, MachineListState } from "./state.js"
import { machineAccessFacts, platformWord, type Screen } from "./cloud-gate-helpers.js"

export interface GateCardProps {
  screen: Screen
  who: { account: string; device: string } | null
  machineList: MachineListState
  updateClient: CloudClientHandle | null
  onRetryMachineList: () => void
  onSignIn: () => void
  problem: AccessProblem | null
  onChoose: (machine: CloudMachine) => void
  onRetry: () => void
  /** The session that met the device limit, whose login ticket may still free a slot. */
  recovery: RecoverableCloudSession | null
  asking: CloudMachine | null
  forgetting: boolean
  forgotten: readonly string[]
  told: { machine: string; outcome: ForgetOutcome } | null
  reading: string | null
  onAsk: (machine: CloudMachine | null) => void
  onForget: (machine: CloudMachine) => void
  onLeave: () => void
  onCloseMachinePicker: () => void
  naming: CloudMachine | null
  renaming: boolean
  renamed: { machine: string; outcome: RenameOutcome } | null
  onName: (machine: CloudMachine | null) => void
  onRename: (machine: CloudMachine, name: string) => void
  pairingProgress?: ReactNode
  onPair: (machine: PairTarget | null) => void
}

export function GateCard(props: GateCardProps) {
  const { screen, asking, forgetting, forgotten, reading, onAsk, onForget, onCloseMachinePicker } = props
  const { naming, renaming, onName, onRename, pairingProgress } = props
  const mark = useRef<HTMLCanvasElement>(null)
  const card = useRef<HTMLDivElement>(null)
  const [moreFor, setMoreFor] = useState<string | null>(null)
  const [typed, setTyped] = useState("")

  useLayoutEffect(() => {
    L.paintIcon(mark.current, NAVIGATION_MARK, 3)
  }, [])
  useLayoutEffect(() => {
    if (asking) focusModalContainer(card.current)
  }, [asking])
  useLayoutEffect(() => {
    if (!naming) return
    setTyped(naming.name || "")
    focusModalContainer(card.current)
  }, [naming])

  const question = asking && screen.at === "machines" ? asking : null
  const nameQuestion = !question && naming && screen.at === "machines" ? naming : null
  const open = question ? "forget" : nameQuestion ? "rename" : screen.at
  const backdrop = useModalBackdrop(() => {
    if (open === "machines" && reading && !forgotten.includes(reading)) onCloseMachinePicker()
  })

  return (
    <div className="door" data-step="cloud" data-cloud-screen={open} {...backdrop}>
      <div
        className="door-card"
        ref={card}
        role={question || nameQuestion ? "alertdialog" : "dialog"}
        aria-modal="true"
        aria-label="clawdline"
        aria-busy={forgetting || renaming ? "true" : undefined}
        aria-describedby={question ? "cloud-forget-say" : nameQuestion ? "cloud-rename-say" : undefined}
      >
        <div className="door-head">
          <canvas ref={mark} />
          <b>clawdline</b>
          {pairingProgress}
        </div>
        <section data-step="cloud">
          {question ? (
            <ForgetMachineDialog machine={question} forgetting={forgetting} onAsk={onAsk} onForget={onForget} />
          ) : nameQuestion ? (
            <RenameMachineDialog machine={nameQuestion} renaming={renaming} typed={typed} setTyped={setTyped} onName={onName} onRename={onRename} />
          ) : (
            <GateScreenBody props={props} moreFor={moreFor} setMoreFor={setMoreFor} />
          )}
        </section>
      </div>
    </div>
  )
}

function ForgetMachineDialog({
  machine,
  forgetting,
  onAsk,
  onForget,
}: {
  machine: CloudMachine
  forgetting: boolean
  onAsk: (machine: CloudMachine | null) => void
  onForget: (machine: CloudMachine) => void
}) {
  const cancel = useRef<HTMLButtonElement>(null)
  const go = useRef<HTMLButtonElement>(null)
  const T = L.strings
  const name = machine.name || machine.label || machine.id
  return (
    <div
      className="cloud-forget-ask"
      onKeyDown={(event) => {
        if (event.key === "Escape") {
          event.preventDefault()
          if (!forgetting) onAsk(null)
          return
        }
        if (event.key !== "Tab") return
        const ends = [cancel.current, go.current].filter(Boolean) as HTMLButtonElement[]
        if (ends.length < 2) return
        const edge = event.shiftKey ? ends[0] : ends[ends.length - 1]
        if (document.activeElement !== edge) return
        event.preventDefault()
        ;(event.shiftKey ? ends[ends.length - 1] : ends[0]).focus({ preventScroll: true })
      }}
    >
      <p className="lede">{nextWord("cloudForgetTitleShort", { machine: name })}</p>
      <p className="say" id="cloud-forget-say">{nextWord("cloudForgetAskShort")}</p>
      <details className="cloud-detail">
        <summary>{nextWord("cloudForgetDetails")}</summary>
        <p>
          {nextWord("cloudForgetAsk", { machine: name })}
          {"\n"}
          {machine.freshness === "current"
            ? nextWord("cloudForgetAskCurrent")
            : machine.freshness === "stale"
              ? nextWord("cloudForgetAskStale")
              : nextWord("cloudForgetAskUnknown")}
          {"\n"}
          {nextWord("cloudForgetHonest")}
        </p>
      </details>
      <div className="buttons">
        <button
          className="chip"
          id="cloud-forget-cancel"
          type="button"
          ref={cancel}
          disabled={forgetting}
          onClick={() => onAsk(null)}
        >
          {T.webCancel}
        </button>
        <button
          className="chip confirm-go"
          id="cloud-forget-go"
          type="button"
          ref={go}
          disabled={forgetting}
          onClick={() => onForget(machine)}
        >
          {forgetting ? nextWord("cloudForgetting", { machine: name }) : nextWord("cloudForgetGoShort")}
        </button>
      </div>
    </div>
  )
}

function RenameMachineDialog({
  machine,
  renaming,
  typed,
  setTyped,
  onName,
  onRename,
}: {
  machine: CloudMachine
  renaming: boolean
  typed: string
  setTyped: (value: string) => void
  onName: (machine: CloudMachine | null) => void
  onRename: (machine: CloudMachine, name: string) => void
}) {
  const nameCancel = useRef<HTMLButtonElement>(null)
  const nameGo = useRef<HTMLButtonElement>(null)
  const T = L.strings
  const name = machine.name || machine.label || machine.id
  return (
    <form
      className="cloud-rename-ask"
      onSubmit={(event) => {
        event.preventDefault()
        if (!renaming) onRename(machine, typed)
      }}
      onKeyDown={(event) => {
        if (event.key === "Escape") {
          event.preventDefault()
          if (!renaming) onName(null)
        }
      }}
    >
      <p className="lede">{nextWord("cloudRenameTitle", { machine: name })}</p>
      <p className="say" id="cloud-rename-say">
        {nextWord("cloudRenameAsk", { machine: name })}
        {"\n"}
        {nextWord("cloudRenameLater")}
      </p>
      <label htmlFor="cloud-rename-name">{nextWord("cloudRenameField")}</label>
      <input
        id="cloud-rename-name"
        type="text"
        value={typed}
        maxLength={NAME_MAX}
        disabled={renaming}
        autoComplete="off"
        onChange={(event) => setTyped(event.target.value)}
      />
      <div className="buttons">
        <button
          className="chip"
          id="cloud-rename-cancel"
          type="button"
          ref={nameCancel}
          disabled={renaming}
          onClick={() => onName(null)}
        >
          {T.webCancel}
        </button>
        <button
          className="chip"
          id="cloud-rename-go"
          type="submit"
          ref={nameGo}
          disabled={renaming || !typed.trim() || typed.trim() === (machine.name || "")}
        >
          {renaming ? nextWord("cloudRenaming", { machine: name }) : nextWord("cloudRename")}
        </button>
      </div>
    </form>
  )
}

function RenameOutcomeNotice({ renamed }: { renamed: { machine: string; outcome: RenameOutcome } | null }) {
  if (!renamed) return null
  const { machine, outcome } = renamed
  if (outcome.kind === "renamed") {
    return (
      <p className="say" id="cloud-rename-told" data-rename-outcome="renamed">
        {nextWord("cloudRenamed", { machine, name: outcome.name })}
        {"\n"}
        {nextWord("cloudRenameLater")}
      </p>
    )
  }
  if (outcome.kind === "blank") return null
  if (outcome.kind === "too_long") {
    return (
      <p className="say" id="cloud-rename-told" data-rename-outcome="too_long">
        {nextWord("cloudRenameTooLong", { max: outcome.max })}
      </p>
    )
  }
  const word = outcome.kind === "refused"
    ? "cloudRenameRefused"
    : outcome.kind === "absent"
      ? "cloudRenameAbsent"
      : "cloudRenameUnreadable"
  return (
    <p className="say" id="cloud-rename-told" data-rename-outcome={outcome.kind}>
      {nextWord(word, { machine, code: outcome.code })}
    </p>
  )
}

function ForgetOutcomeNotice({ told }: { told: { machine: string; outcome: ForgetOutcome } | null }) {
  if (!told) return null
  const { machine, outcome } = told
  if (outcome.kind === "forgotten") {
    return (
      <div className="cloud-forget-told" data-forget-outcome="forgotten">
        <p className="say calm" id="cloud-forget-told" role="status">{nextWord("cloudForgottenShort", { machine })}</p>
        <details className="cloud-detail">
          <summary>{nextWord("cloudForgetDetails")}</summary>
          <p>
            {honestyIsOurs(outcome)
              ? nextWord("cloudForgetHonest")
              : outcome.note
                ? nextWord("cloudForgetSaid", { note: outcome.note })
                : nextWord("cloudForgetHonestUnread")}
          </p>
        </details>
      </div>
    )
  }
  const word = outcome.kind === "refused"
    ? "cloudForgetRefused"
    : outcome.kind === "absent"
      ? "cloudForgetAbsent"
      : "cloudForgetUnreadable"
  return (
    <p className="say" id="cloud-forget-told" data-forget-outcome={outcome.kind}>
      {nextWord(word, { machine, code: outcome.code })}
    </p>
  )
}

function MachineListRow({
  m,
  open,
  forgetting,
  renaming,
  updateClient,
  onChoose,
  onPair,
  onToggleMore,
  onCloseMore,
  onName,
  onAsk,
}: {
  m: CloudMachine
  open: boolean
  forgetting: boolean
  renaming: boolean
  updateClient: CloudClientHandle | null
  onChoose: (machine: CloudMachine) => void
  onPair: (machine: PairTarget | null) => void
  onToggleMore: () => void
  onCloseMore: () => void
  onName: (machine: CloudMachine | null) => void
  onAsk: (machine: CloudMachine | null) => void
}) {
  const T = L.strings
  const count = sessionsFact(m)
  const name = m.name || m.label || m.id
  const identity = machineIdentityFacts(m)
  const pairable = needsMachinePairing(m.pairing)
  const status = m.pairing === "not_paired"
    ? { kind: "pair", text: nextWord("cloudMachineNeedsPair") }
    : m.freshness === "current"
      ? {
        kind: "online",
        text: typeof count === "object"
          ? nextWord("cloudMachineOnlineSessions", { count: count.count })
          : nextWord("cloudMachineOnline"),
      }
      : m.freshness === "stale"
        ? { kind: "offline", text: nextWord("cloudMachineOffline", { seen: machineSeenWord(identity.seenAt) }) }
        : { kind: "unknown", text: T.webCoordUnknown }

  return (
    <li data-pairable={pairable ? "true" : undefined} data-more={open ? "open" : undefined}>
      <div className="cloud-machine-row">
        <button
          className="cloud-machine-open"
          type="button"
          data-machine={m.id}
          disabled={!m.selectable}
          onClick={() => onChoose(m)}
        >
          <MachinePlatformIcon platform={platformWord(identity.platform)} />
          <span className="cloud-machine-text">
            <span className="cloud-machine-name">{name}</span>
            <span className="cloud-machine-status" data-status={status.kind}>{status.text}</span>
          </span>
          {m.selectable && <svg className="cloud-machine-chevron" viewBox="0 0 24 24" aria-hidden="true" focusable="false"><path d="M9 6l6 6-6 6" /></svg>}
        </button>
        <div
          className="cloud-machine-actions"
          role="group"
          aria-label={nextWord("cloudMachineActions", { machine: name })}
        >
          {pairable && (
            <button
              className="cloud-pair"
              type="button"
              data-pair={m.id}
              disabled={forgetting || renaming}
              title={nextWord("cloudPairOne", { machine: name })}
              aria-label={nextWord("cloudPairOne", { machine: name })}
              onClick={() => onPair({ id: m.id, name })}
            >
              {nextWord("cloudPair")}
            </button>
          )}
          <button
            className="cloud-more"
            type="button"
            aria-expanded={open}
            aria-controls={"cloud-more-" + m.id}
            title={nextWord("cloudMachineMore", { machine: name })}
            aria-label={nextWord("cloudMachineMore", { machine: name })}
            onClick={onToggleMore}
          >
            <span aria-hidden="true"><ControlIcon name="more" /></span>
          </button>
        </div>
      </div>
      {/* Kept mounted while folded, so the version row keeps reading. */}
      <div className="cloud-machine-more" id={"cloud-more-" + m.id} hidden={!open}>
        <p className="cloud-machine-more-title">{nextWord("cloudMachineInfo")}</p>
        <dl className="cloud-machine-details">
          <div>
            <dt>{nextWord("cloudMachineIdentityLabel")}</dt>
            <dd className="cloud-machine-identity">
              <span>{platformWord(identity.platform)}</span>
              <span>{nextWord("cloudMachineID", { id: identity.shortID })}</span>
            </dd>
          </div>
          <div>
            <dt>{nextWord("cloudMachineActivityLabel")}</dt>
            <dd>
              <span>{machineSeenWord(identity.seenAt)}</span>
              <span>{typeof count === "object"
                ? nextWord("cloudMachineSessions", { count: count.count })
                : count === "unread"
                  ? nextWord("cloudMachineSessionsUnread")
                  : nextWord("cloudMachineSessionsUnknown")}</span>
            </dd>
          </div>
          <div>
            <dt>{nextWord("cloudMachineAccessLabel")}</dt>
            <dd className="cloud-machine-access">
              {machineAccessFacts(m).map((fact, index) => <span key={index}>{fact}</span>)}
            </dd>
          </div>
        </dl>
        <FleetUpdateRow
          client={updateClient}
          machine={m}
          appVersion={updateClient ? machineApp(updateClient, m.id).version : undefined}
        />
        <div className="cloud-machine-more-actions">
          <button
            className="cloud-pair"
            type="button"
            data-repair-pair={m.id}
            disabled={forgetting || renaming}
            title={nextWord("cloudPairOne", { machine: name })}
            aria-label={nextWord("cloudPairOne", { machine: name })}
            onClick={() => { onCloseMore(); onPair({ id: m.id, name }) }}
          >
            {nextWord("cloudPair")}
          </button>
          <button
            className="cloud-rename"
            type="button"
            data-rename={m.id}
            disabled={forgetting || renaming}
            title={nextWord("cloudRenameOne", { machine: name })}
            aria-label={nextWord("cloudRenameOne", { machine: name })}
            onClick={() => { onCloseMore(); onName(m) }}
          >
            {nextWord("cloudRename")}
          </button>
          <button
            className="cloud-forget"
            type="button"
            data-forget={m.id}
            disabled={forgetting}
            title={nextWord("cloudForgetOne", { machine: name })}
            aria-label={nextWord("cloudForgetOne", { machine: name })}
            onClick={() => { onCloseMore(); onAsk(m) }}
          >
            {nextWord("cloudMachineForgetShort")}
          </button>
        </div>
      </div>
    </li>
  )
}

function MachineListSection({
  props,
  moreFor,
  setMoreFor,
}: {
  props: GateCardProps
  moreFor: string | null
  setMoreFor: (id: string | null) => void
}) {
  const { who, machineList, updateClient, onRetryMachineList, onSignIn, onChoose, forgetting, forgotten, told, reading, onAsk, onLeave, onCloseMachinePicker, renaming, renamed, onName, onPair } = props
  const T = L.strings
  const machines = machineList.phase === "ready" ? machineList.machines : null
  return (
    <>
      <p className="lede">{nextWord(machineList.phase === "empty_authoritative" ? "cloudConnectLede" : "cloudMachinesLede")}</p>
      {who && machineList.phase !== "empty_authoritative" &&
        <p className="fine">{nextWord("cloudMachinesAccount", { account: who.account })}</p>}
      {machines ? (
        <ul className="cloud-machines" id="cloud-machines">
          {machines.map((m) => (
            <MachineListRow
              key={m.id}
              m={m}
              open={moreFor === m.id}
              forgetting={forgetting}
              renaming={renaming}
              updateClient={updateClient}
              onChoose={onChoose}
              onPair={onPair}
              onToggleMore={() => setMoreFor(moreFor === m.id ? null : m.id)}
              onCloseMore={() => setMoreFor(null)}
              onName={onName}
              onAsk={onAsk}
            />
          ))}
        </ul>
      ) : (
        <p className="say calm" data-machine-list-state={machineList.phase}>
          {machineList.phase === "loading"
            ? nextWord("cloudMachinesWaiting")
            : machineList.phase === "refused"
              ? nextWord(
                machineList.next === "sign_in"
                  ? "cloudMachinesRefusedSignInPlain"
                  : machineList.next === "pair"
                    ? "cloudMachinesRefusedPairPlain"
                    : "cloudMachinesRefusedRetryPlain",
              )
              : null}
        </p>
      )}
      {machineList.phase === "empty_authoritative" && (
        <>
          <p className="fine">{nativePairingAvailable() ? catalogWord("browserPairing", "appSignInHint") : nextWord("cloudConnectFine")}</p>
          <LocalMachineSetup onPair={onPair}>
            <button className="go" type="button" id="cloud-machines-pair" onClick={() => onPair(null)}>
              {catalogWord("browserPairing", nativePairingAvailable() ? "pairApp" : "startBrowser")}
            </button>
          </LocalMachineSetup>
          <a className="cloud-install-link" href="https://clawdline.com" target="_blank" rel="noreferrer">
            {nextWord("cloudConnectInstall")}
          </a>
          {who && <p className="fine cloud-account-line">{nextWord("cloudMachinesAccount", { account: who.account })}</p>}
        </>
      )}
      {machineList.phase === "refused" && (
        <div className="buttons" role="group" aria-label={nextWord("cloudMachinesRecovery")}>
          {machineList.next === "sign_in" && (
            <button className="go" type="button" id="cloud-machines-sign-in" onClick={onSignIn}>
              {T.webPlanSignIn}
            </button>
          )}
          {machineList.next === "pair" && (
            <button className="go" type="button" id="cloud-machines-pair" onClick={() => onPair(null)}>
              {nextWord("cloudPairStart")}
            </button>
          )}
          <button className="chip" type="button" id="cloud-machines-retry" onClick={onRetryMachineList}>
            {nextWord("cloudRetry")}
          </button>
        </div>
      )}
      {machineList.phase === "refused" && (
        <details className="cloud-detail">
          <summary>{nextWord("cloudErrorDetails")}</summary>
          <span className="cloud-detail-code">{machineList.code}</span>
        </details>
      )}
      <ForgetOutcomeNotice told={told} />
      <RenameOutcomeNotice renamed={renamed} />
      {reading && !forgotten.includes(reading) && (
        <button className="go" type="button" id="cloud-switch-cancel" onClick={onCloseMachinePicker}>
          {T.webCancel}
        </button>
      )}
      {reading && forgotten.includes(reading) && (
        <button className="go" type="button" id="cloud-forget-leave" onClick={onLeave}>
          {nextWord("cloudSwitch")}
        </button>
      )}
    </>
  )
}

function GateScreenBody({
  props,
  moreFor,
  setMoreFor,
}: {
  props: GateCardProps
  moreFor: string | null
  setMoreFor: (id: string | null) => void
}) {
  const { screen, onRetry, recovery, onPair } = props
  const T = L.strings
  switch (screen.at) {
    case "checking":
      return (
        <div className="cloud-opening" role="status" aria-live="polite">
          <span className="cloud-opening-ring" aria-hidden="true" />
          <p>{nextWord("cloudChecking")}</p>
        </div>
      )
    case "install":
      return (
        <>
          <p className="lede">{nextWord("cloudInstallTitle")}</p>
          <p className="fine">{nextWord("cloudInstallBenefit")}</p>
          <ol className="cloud-home-steps">
            <li>
              <b aria-hidden="true">1</b>
              <span>{nextWord("cloudInstallStep1")}</span>
              <svg viewBox="0 0 24 24" aria-hidden="true" focusable="false"><path d="M12 3v12M8 7l4-4 4 4" /><rect x="5" y="10" width="14" height="11" rx="2" /></svg>
            </li>
            <li>
              <b aria-hidden="true">2</b>
              <span>{nextWord("cloudInstallStep2")}</span>
              <svg viewBox="0 0 24 24" aria-hidden="true" focusable="false"><rect x="4" y="4" width="16" height="16" rx="3" /><path d="M12 8v8M8 12h8" /></svg>
            </li>
            <li><b aria-hidden="true">3</b><span>{nextWord("cloudInstallStep3")}</span></li>
          </ol>
          <details className="cloud-detail">
            <summary>{nextWord("cloudInstallWhy")}</summary>
            <p>{nextWord("cloudInstallWhyBody")}</p>
          </details>
        </>
      )
    case "sign_in":
      return (
        <>
          <p className="lede">{nativePairingAvailable() ? catalogWord("browserPairing", "appSignInTitle") : nextWord("cloudSignInLede")}</p>
          <p className="fine">{nativePairingAvailable() ? catalogWord("browserPairing", "appSignInHint") : nextWord("cloudSignInFine")}</p>
          <button className="go" type="button" id="cloud-sign-in" onClick={() => location.assign(screen.url)}>
            {T.webPlanSignIn}
          </button>
        </>
      )
    case "revoked":
      return (
        <>
          <p className="fine">{nextWord("cloudRevoked")}</p>
          <button className="go" type="button" onClick={() => location.assign(screen.url)}>
            {T.webPlanSignIn}
          </button>
        </>
      )
    case "pairing":
      return (
        <>
          <p className="lede">{nativePairingAvailable() ? catalogWord("browserPairing", "appAccessTitle") : nextWord("cloudConnectLede")}</p>
          <p className="fine">{nativePairingAvailable() ? catalogWord("browserPairing", "appSignInHint") : nextWord("cloudConnectFine")}</p>
          <LocalMachineSetup onPair={onPair}>
            <button className="go" type="button" id="cloud-pair-start" onClick={() => onPair(null)}>
              {catalogWord("browserPairing", nativePairingAvailable() ? "pairApp" : "startBrowser")}
            </button>
          </LocalMachineSetup>
          <p className="fine cloud-account-line">{nextWord("cloudMachinesAccount", { account: screen.account })}</p>
        </>
      )
    case "device_limit":
      return (
        <DeviceLimitPanel
          session={recovery}
          tier={screen.tier}
          limit={screen.limit}
          onContinue={onRetry}
          signInLabel={T.webPlanSignIn}
        />
      )
    case "retrying":
      return (
        <>
          <p className="lede cloud-retrying-lede">
            <span className="cloud-opening-ring" aria-hidden="true" />
            {nextWord("cloudRetryingPlain")}
          </p>
          <p className="say calm" role="status">
            {screen.reason.kind === "browser_offline"
              ? nextWord("cloudRetryingBrowserOffline", { seconds: screen.seconds })
              : nextWord("cloudRetryingIn", { seconds: screen.seconds })}
          </p>
          <button className="chip cloud-retry-now" type="button" onClick={onRetry}>
            {nextWord("cloudRetryNow")}
          </button>
          {screen.reason.kind === "named" && (
            <details className="cloud-detail">
              <summary>{nextWord("cloudErrorDetails")}</summary>
              <span className="cloud-detail-code">{screen.reason.code}</span>
            </details>
          )}
        </>
      )
    case "failed":
      return (
        <>
          <p className="say">{nextWord("cloudFailedPlain")}</p>
          <button className="go" type="button" onClick={onRetry}>
            {nextWord("cloudRetry")}
          </button>
          <details className="cloud-detail">
            <summary>{nextWord("cloudErrorDetails")}</summary>
            <span className="cloud-detail-code">{screen.code}</span>
          </details>
        </>
      )
    case "roster_failed":
      return (
        <>
          <p className="say">{nextWord("cloudRosterFailed")}</p>
          <button className="go" type="button" onClick={onRetry}>
            {nextWord("cloudRetry")}
          </button>
        </>
      )
    case "blocked":
      return <p className="say">{nextWord("cloudBlocked", { origin: screen.origin, here: location.origin })}</p>
    case "misdeclared":
      return <p className="say">{nextWord("cloudMisdeclared", { reason: screen.reason })}</p>
    case "machines":
      return <MachineListSection props={props} moreFor={moreFor} setMoreFor={setMoreFor} />
    case "console":
      return null
  }
}
