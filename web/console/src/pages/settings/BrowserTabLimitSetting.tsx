import { useState } from "react"
import { catalogWord } from "../../catalog.js"

type Props = {
  limit: number | undefined
  busy: boolean
  onSave: (limit: number) => Promise<boolean>
}

const maximumTabLimit = 2147483647

export function BrowserTabLimitSetting({ limit, busy, onSave }: Props) {
  const [draft, setDraft] = useState<string | null>(null)
  if (limit === undefined) return null

  const proposed = Number(draft)
  const canSave = proposed !== limit && Number.isInteger(proposed) && proposed >= 1 && proposed <= maximumTabLimit
  const save = async () => {
    if (canSave && await onSave(proposed)) setDraft(null)
  }

  return <div className="workflow-setting">
    <div className="workflow-setting-row">
      <label className="workflow-setting-label browser-setting-label" htmlFor="browser-open-tab-limit">
        <strong>{catalogWord("next", "browserSettingsTabLimit")}</strong>
        <span id="browser-open-tab-limit-help">{catalogWord("next", "browserSettingsTabLimitHelp")}</span>
      </label>
      <div className="browser-tab-limit-controls">
        <input id="browser-open-tab-limit" type="number" inputMode="numeric" min={1} max={maximumTabLimit}
          aria-describedby="browser-open-tab-limit-help" value={draft ?? String(limit)}
          disabled={busy} onChange={event => setDraft(event.currentTarget.value)} />
        <button type="button" className="chip" disabled={busy || !canSave} onClick={() => void save()}>
          {catalogWord("next", "browserSettingsTabLimitSave")}
        </button>
      </div>
    </div>
  </div>
}
