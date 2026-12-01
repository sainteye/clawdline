import type { StartPlacesAnswer } from "../legacy/start-bridge.js"

export function startProjectCatalog(answer: StartPlacesAnswer) {
  const recent = answer?.places ?? []
  const catalog = answer?.project_catalog
  // Older daemons have only the recent list. On current daemons it supplies
  // artwork for matching entries, while the registry owns membership and names.
  if (!catalog) return { recent, registered: recent, unavailable: false }
  if (catalog.unavailable) return { recent, registered: [], unavailable: true }
  const recentByID = new Map(recent.map(place => [place.id, place]))
  const registered = catalog.places.map(place => ({ ...recentByID.get(place.id), ...place }))
  return { recent, registered, unavailable: false }
}
