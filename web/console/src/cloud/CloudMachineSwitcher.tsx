import type { RefObject } from "react"
import type { ConnectionLight } from "../connection-state.js"
import { nextWord } from "../next-strings.js"
import { catalogWord } from "../catalog.js"
import type { CloudMachine } from "./copied.js"
import { machineIdentityFacts } from "./unpaired-rows.js"
import type { PairTarget } from "./PairPanel.js"
import { CarrierDot } from "./CarrierDot.js"
import { machineLight, type CarrierReading } from "./carrier-state.js"
import { platformWord } from "./cloud-gate-helpers.js"

export function CloudMachineSwitcher({
  named,
  light,
  fleetScope,
  reading,
  switcherOpen,
  dashboardPicker,
  quickMachines,
  quickUnpaired,
  switcherRef,
  switchButtonRef,
  carrierOf,
  onToggleSwitcher,
  onCloseSwitcher,
  onOpenAllSessions,
  onSwitchMachine,
  onOpenPairing,
  onManageMachines,
}: {
  named: CloudMachine
  light: ConnectionLight
  fleetScope: boolean
  reading: string | null
  switcherOpen: boolean
  dashboardPicker: boolean
  quickMachines: readonly CloudMachine[]
  quickUnpaired: readonly CloudMachine[]
  switcherRef: RefObject<HTMLDivElement | null>
  switchButtonRef: RefObject<HTMLButtonElement | null>
  carrierOf: (machine: string) => CarrierReading | null
  onToggleSwitcher: () => void
  onCloseSwitcher: () => void
  onOpenAllSessions: () => void
  onSwitchMachine: (machine: CloudMachine) => void
  onOpenPairing: (target: PairTarget | null) => void
  onManageMachines: () => void
}) {
  return (
    <div className="cloud-switcher" ref={switcherRef}>
      <button
        className="cloud-switch"
        id="cloud-switch"
        type="button"
        data-state={fleetScope ? "unknown" : light.state}
        title={
          (fleetScope ? nextWord("cloudAllMachines") : named.label || named.id) +
          " · " +
          (fleetScope ? nextWord("cloudMachinesLede") : light.label) +
          (!fleetScope && light.state === "live" ? " — " + light.tip : "") +
          " · " +
          nextWord("cloudSwitch")
        }
        aria-haspopup="dialog"
        aria-expanded={switcherOpen}
        aria-controls="cloud-quick-machines"
        ref={switchButtonRef}
        onClick={onToggleSwitcher}
      >
        <span className="dot" aria-hidden="true" />
        <span className="cloud-switch-name">{fleetScope ? nextWord("cloudAllMachines") : named.name || named.label || named.id}</span>
        <svg className="cloud-switch-chevron" viewBox="0 0 12 12" aria-hidden="true" focusable="false">
          <path d="m3 4.5 3 3 3-3" />
        </svg>
      </button>
      <div
        data-open={switcherOpen}
        inert={!switcherOpen}
        aria-hidden={!switcherOpen}
        className="cloud-switch-menu"
        id="cloud-quick-machines"
        role="dialog"
        aria-label={dashboardPicker ? catalogWord("literal", "b9fcf1d5c799") : nextWord("cloudSwitch")}
      >
        <div className="cloud-switch-conn" data-state={fleetScope ? "unknown" : light.state}>
          <span className="dot" aria-hidden="true" />
          <span className="cloud-switch-conn-word">{fleetScope ? nextWord("cloudAllMachines") : light.label}</span>
          {fleetScope ? null : light.state === "live" ? (
            <span className="cloud-switch-conn-tip">{light.tip}</span>
          ) : (
            <button type="button" className="cloud-switch-retry" onClick={light.onRetry}>
              {nextWord("cloudConnRetry")}
            </button>
          )}
        </div>
        <p className="cloud-switch-title">{nextWord("cloudMachinesLede")}</p>
        <div className="cloud-switch-options">
          {!dashboardPicker && quickMachines.length >= 2 && (
            <button
              type="button"
              className="cloud-switch-option"
              data-current={fleetScope ? "true" : undefined}
              onClick={onOpenAllSessions}
            >
              {nextWord("cloudAllMachines")}
            </button>
          )}
          {quickMachines.map((machine) => {
            const current = !fleetScope && machine.id === reading
            const identity = machineIdentityFacts(machine)
            const carrier = machineLight(machine.freshness, carrierOf(machine.id))
            return (
              <button
                type="button"
                className="cloud-switch-option"
                data-current={current ? "true" : undefined}
                data-machine={machine.id}
                key={machine.id}
                onClick={() => onSwitchMachine(machine)}
              >
                <span className="cloud-switch-option-name">
                  {carrier && <CarrierDot reading={carrier} machine={machine.name || machine.label || machine.id} spoken />}
                  {machine.name || machine.label || machine.id}
                </span>
                <span className="cloud-switch-option-platform">{platformWord(identity.platform)}</span>
                {current && <span className="cloud-switch-current">{nextWord("cloudCurrentMachine")}</span>}
              </button>
            )
          })}
        </div>
        {quickUnpaired.length > 0 && (
          <>
            <p className="cloud-switch-title">{nextWord("cloudSwitchUnpaired")}</p>
            <div className="cloud-switch-options" id="cloud-quick-unpaired">
              {quickUnpaired.map((machine) => {
                const name = machine.name || machine.label || machine.id
                const identity = machineIdentityFacts(machine)
                return (
                  <div className="cloud-switch-option" data-unpaired="true" data-machine={machine.id} key={machine.id}>
                    <span className="cloud-switch-option-name">{name}</span>
                    <button
                      type="button"
                      className="cloud-pair cloud-switch-pair"
                      data-pair={machine.id}
                      title={nextWord("cloudPairOne", { machine: name })}
                      aria-label={nextWord("cloudPairOne", { machine: name })}
                      onClick={() => {
                        onCloseSwitcher()
                        onOpenPairing({ id: machine.id, name })
                      }}
                    >
                      {nextWord("cloudPair")}
                    </button>
                    <span className="cloud-switch-option-platform">{platformWord(identity.platform)}</span>
                  </div>
                )
              })}
            </div>
          </>
        )}
        <button
          type="button"
          className="cloud-switch-manage"
          onClick={() => {
            onCloseSwitcher()
            onManageMachines()
          }}
        >
          {nextWord("cloudManageMachines")}
        </button>
      </div>
    </div>
  )
}
