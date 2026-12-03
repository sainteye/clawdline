import type { SettingsSection } from "./navigation.ts"

/** One 16px line drawing per Settings area, drawn in currentColor beside its name. */
const PATHS: Record<SettingsSection, string> = {
  appearance: "M8 2.5a5.5 5.5 0 100 11c.8 0 1.2-.5 1.2-1.1 0-.7-.5-1-.5-1.6 0-.6.5-1 1.1-1H11a2.5 2.5 0 002.5-2.5C13.5 4.6 11 2.5 8 2.5zM5 7.2h.01M6.8 5h.01M9.6 5h.01",
  session: "M2.5 3.5h11a1 1 0 011 1v7a1 1 0 01-1 1h-11a1 1 0 01-1-1v-7a1 1 0 011-1zM4.5 7l2 1.5-2 1.5M8.5 10.5h3",
  permissions: "M8 1.8l5 2v4c0 3-2.2 5.1-5 6.2-2.8-1.1-5-3.2-5-6.2v-4zM5.8 8l1.5 1.5 3-3",
  dispatch: "M4 8a2 2 0 100-.01M12 4a2 2 0 100-.01M12 12a2 2 0 100-.01M5.8 7.1l4.4-2.2M5.8 8.9l4.4 2.2",
  board: "M2.5 3h3v10h-3zM6.5 3h3v7h-3zM10.5 3h3v5h-3z",
  chrome: "M8 2.5a5.5 5.5 0 100 11 5.5 5.5 0 000-11zM8 6a2 2 0 100 4 2 2 0 000-4zM8 6h5.2M6.3 9l-2.6 4.4M9.7 9l2.6-4.4",
  computer: "M2.5 3h11a1 1 0 011 1v6a1 1 0 01-1 1h-11a1 1 0 01-1-1V4a1 1 0 011-1zM6 14h4M8 11v3",
  voice: "M8 2a2 2 0 012 2v4a2 2 0 01-4 0V4a2 2 0 012-2zM4 8a4 4 0 008 0M8 12v2",
  remote: "M2 7a8.5 8.5 0 0112 0M4.2 9.4a5.3 5.3 0 017.6 0M6.4 11.7a2.2 2.2 0 013.2 0M8 13.8h.01",
  updates: "M13 8a5 5 0 01-8.8 3.2M3 8a5 5 0 018.8-3.2M12 2v3H9M4 14v-3h3",
  advanced: "M3 4.5h6M12 4.5h1M3 11.5h1M7 11.5h6M10.5 3v3M5.5 10v3",
}

export function SettingsNavIcon({ section }: { section: SettingsSection }) {
  return (
    <svg className="settings-nav-icon" viewBox="0 0 16 16" aria-hidden="true" focusable="false">
      <path d={PATHS[section]} />
    </svg>
  )
}
