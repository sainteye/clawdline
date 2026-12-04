import type {FindingType} from "./discovery-model"

// One stroke drawing per finding type; the colour comes from the row's data-type.
const paths:Record<FindingType,string>={
  ui:"M3 4.5h12v9H3zM3 7.5h12",
  efficiency:"M9.8 2.5 4.5 10h4l-.8 5.5L13.5 8h-4z",
  capability:"M9 2.8v3M9 12.2v3M2.8 9h3M12.2 9h3M5 5l1.9 1.9M11.1 11.1 13 13M13 5l-1.9 1.9M6.9 11.1 5 13",
  clarity:"M9 15a6 6 0 1 0 0-12 6 6 0 0 0 0 12zM7.2 7.3a1.9 1.9 0 1 1 2.6 1.7c-.5.2-.8.6-.8 1.1M9 12.3v.1",
  workflow:"M4.5 10.8a1.8 1.8 0 1 0 0-3.6 1.8 1.8 0 0 0 0 3.6zM13.5 6.8a1.8 1.8 0 1 0 0-3.6 1.8 1.8 0 0 0 0 3.6zM13.5 14.8a1.8 1.8 0 1 0 0-3.6 1.8 1.8 0 0 0 0 3.6zM6.2 8.2l5.6-2.4M6.2 9.8l5.6 2.4",
}

export function FindingTypeIcon({type}:{type:FindingType}) {
  return <span className="pa-discovery-type-icon" aria-hidden="true">
    <svg viewBox="0 0 18 18" width="18" height="18"><path d={paths[type]??paths.ui} fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round"/></svg>
  </span>
}
